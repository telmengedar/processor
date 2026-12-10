#!/usr/bin/env python3
"""Private Graph-input suitability adapter; credentials enter through stdin or Python objects."""

import argparse
import base64
import copy
import hashlib
import ipaddress
import json
import math
import os
import re
import secrets
import select
import stat
import sys
import time
import zlib
from datetime import date, datetime, timezone
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener

import suitability_runner as runner


def fields(value, expected, code):
    runner.require(isinstance(value, dict) and set(value) == set(expected.split()), code)


def sha(value, length=64):
    return isinstance(value, str) and re.fullmatch(r"[0-9a-f]{%d}" % length, value) is not None


def timestamp(value):
    runner.require(isinstance(value, str), "timestamp")
    parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    runner.require(parsed.tzinfo is not None and parsed.utcoffset().total_seconds() == 0, "timestamp_utc")
    return parsed.timestamp()


def prod_value(value):
    fields(value, "verdict lastscreenedat", "prod_shape")
    runner.verdict(value["verdict"])
    day = value["lastscreenedat"]
    runner.require(day is None or isinstance(day, str) and re.fullmatch(
        r"\d{4}-\d{2}-\d{2}(?:[T ][0-9:.+Z-]+)?", day), "prod_timestamp")


def strings(value):
    return isinstance(value, list) and all(isinstance(s, str) for s in value)


def arguments_value(value):
    fields(value, "jobRef exclude caseRefs case", "arguments_shape")
    ref = value["jobRef"]
    fields(ref, "jobNode customerNode title occupation customer", "anchor_shape")
    runner.require(all(ref[k] is None or runner.integer(ref[k], 1)
                       for k in ("jobNode", "customerNode")), "anchor_ids")
    runner.require(all(isinstance(ref[k], str) for k in ("title", "occupation", "customer")), "anchor_text")
    exclude = value["exclude"]
    runner.require(isinstance(exclude, list) and all(runner.integer(n, 1) for n in exclude)
                   and len(set(exclude)) == len(exclude), "holdout_shape")
    case = value["case"]
    fields(case, "job applicant distance today", "case_shape")
    runner.require(runner.integer(case["distance"]), "distance")
    runner.require(isinstance(case["today"], str) and date.fromisoformat(case["today"]).isoformat()
                   == case["today"], "projection_date")
    job = case["job"]
    fields(job, "title language description facts requirements", "job_shape")
    runner.require(all(isinstance(job[k], str) for k in ("title", "language", "description"))
                   and strings(job["facts"]), "job_text")
    runner.require(isinstance(job["requirements"], list) and job["requirements"], "requirements")
    refs = []
    for i, row in enumerate(job["requirements"]):
        fields(row, "ref section category text", "requirement_shape")
        runner.require(all(isinstance(v, str) for v in row.values()) and row["ref"] == f"R{i}"
                       and row["section"] in {"location", "required", "beneficial", "feedback", "condition"}
                       and (row["section"] == "location") == (i == 0), "requirement_ref")
        refs.append(row["ref"])
    fields(case["applicant"], "entries", "applicant_shape")
    entries = case["applicant"]["entries"]
    runner.require(isinstance(entries, list), "entries")
    for i, row in enumerate(entries, 1):
        fields(row, "ref category source text", "entry_shape")
        runner.require(all(isinstance(v, str) for v in row.values()) and row["ref"] == f"P{i}"
                       and row["source"] in {"Cv", "Profile", "Form"}, "entry_ref")
        refs.append(row["ref"])
    runner.require(value["caseRefs"] == refs, "case_refs")


def prepare_packets(raw_manifest, packets, label_field, expected_hash=runner.MANIFEST_SHA256):
    rows = {}

    def case_map(manifest):
        runner.require(isinstance(manifest["cases"], list), "manifest_cases")
        runner.require(all(isinstance(row, dict) for row in manifest["cases"]), "manifest_case_shape")
        for row in manifest["cases"]:
            runner.require(isinstance(row.get(label_field), str) and row[label_field] in runner.LABELS,
                           "manifest_label_field")
            key = runner.digest(row)
            runner.require(key not in rows, "manifest_duplicate_row")
            rows[key] = row
        mapped = {label: rows.get(item["manifestRowSha256"])
                  for packet in packets for label, item in packet["cases"].items()}
        runner.require(all(isinstance(row, dict) and row[label_field] == label
                           for label, row in mapped.items()), "manifest_label_binding")
        return mapped

    prepared, messages = {}, {}
    frozen_day = None
    for packet in packets:
        fields(packet, "schemaVersion manifestSha256 projectionSha256 preparedAt cases", "packet_shape")
        runner.require(type(packet["schemaVersion"]) is int and packet["schemaVersion"] == 1,
                       "packet_version")
        runner.require(packet["manifestSha256"] == expected_hash and sha(packet["projectionSha256"]),
                       "packet_hash")
        timestamp(packet["preparedAt"])
        runner.require(isinstance(packet["cases"], dict) and packet["cases"], "packet_cases")
        for label, item in packet["cases"].items():
            runner.require(label in runner.LABELS and label not in prepared, "packet_labels")
            fields(item, "manifestRowSha256 arguments prod prodMessages", "packet_case_shape")
            runner.require(sha(item["manifestRowSha256"]), "manifest_row_hash")
            arguments_value(item["arguments"])
            prod_value(item["prod"])
            runner.require(strings(item["prodMessages"]), "prod_messages")
            day = item["arguments"]["case"]["today"]
            frozen_day = day if frozen_day is None else frozen_day
            runner.require(day == frozen_day, "projection_date_changed")
            if label.startswith("C"):
                runner.require(all(e["source"] != "Form" for e in
                                   item["arguments"]["case"]["applicant"]["entries"]), "spread_form")
            prepared[label] = (copy.deepcopy(item["arguments"]), copy.deepcopy(item["prod"]))
            messages[label] = copy.deepcopy(item["prodMessages"])
    mapped = runner.load_manifest_bytes(raw_manifest, case_map, expected_hash)
    bindings = [item["manifestRowSha256"] for p in packets for item in p["cases"].values()]
    runner.require(len(set(bindings)) == len(runner.LABELS) and len(rows) == len(runner.LABELS),
                   "manifest_row_bindings")
    runner.require(set(prepared) == set(mapped), "prepared_labels")
    return prepared, messages


def report_result(result, scrub, glossary_context=None, glossary_sources=None):
    runner.require(isinstance(result, dict), "report_result_shape")

    def leaf(value):
        if isinstance(value, str):
            return scrub(value)
        if isinstance(value, list):
            runner.require(all(not isinstance(v, (dict, list)) for v in value), "report_leaf")
            return [leaf(v) for v in value]
        runner.require(value is None or type(value) in (bool, int, float), "report_leaf")
        return value

    def pick(value, keys):
        runner.require(isinstance(value, dict), "report_object")
        return {key: leaf(value[key]) for key in keys.split() if key in value}

    def rows(value, keys):
        runner.require(isinstance(value, list), "report_rows")
        return [pick(row, keys) for row in value]

    out = pick(result, "status stop uncovered")
    for key in ("earlyVerdict", "verdict"):
        if key in result:
            value = result[key]
            out[key] = None if value is None else pick(value, "verdict deciding")
            if value is not None and "messages" in value:
                out[key]["messages"] = rows(value["messages"], "Message Scope Level")
    for key, keys in (("findings", "id direction level statement refs origin"),
                      ("memory", "ref scope node cited"),
                      ("contractFailures", "step round attempt reason")):
        if key in result:
            out[key] = rows(result[key], keys)
    if "rounds" in result:
        out["rounds"] = pick(result["rounds"], "count stop")
        if "log" in result["rounds"]:
            out["rounds"]["log"] = rows(result["rounds"]["log"], "round uncoveredBefore proposed accepted "
                                         "duplicates examinedCovers uncoveredAfter contractFailure")
    if "memoryStatus" in result:
        value = result["memoryStatus"]
        out["memoryStatus"] = pick(value, "duplicates droppedForBudget unresolvedScope")
        if "sourceIdentity" in value:
            out["memoryStatus"]["sourceIdentity"] = pick(value["sourceIdentity"], "job customer conflict")
        for key in ("job", "customer", "analog"):
            if key in value:
                out["memoryStatus"][key] = pick(value[key], "ok error returned admitted excludedForBytes")
        if "glossary" in value:
            out["memoryStatus"]["glossary"] = glossary_evidence(value["glossary"], scrub,
                                                               glossary_context, glossary_sources)
    return out


def glossary_evidence(value, scrub, context=None, sources=None):
    runner.require(isinstance(value, dict), "glossary_evidence_shape")

    def selected(row, names):
        runner.require(isinstance(row, dict), "glossary_evidence_row")
        return {key: copy.deepcopy(row[key]) for key in names.split() if key in row}

    out = selected(value, "status error planSha256 contextSha256 ledgerSha256 index scope instruction lookupCount lookupsZlib")
    out["entries"] = [selected(row, "term aliases relevantRefs status fallback scope source definition recognition")
                      for row in value.get("entries", [])]
    for row in out["entries"]:
        if "source" in row:
            row["source"] = selected(row["source"], "id sha256")
    if value.get("status") == "ready":
        runner.require(isinstance(context, dict) and runner.digest(context) == value["contextSha256"],
                       "glossary_context_sidecar")
        out["instruction"] = copy.deepcopy(context["instruction"])
        out["entries"] = copy.deepcopy(context["entries"])
    lookups = []
    if "lookupsZlib" in value:
        decoder = zlib.decompressobj()
        raw = decoder.decompress(base64.b64decode(value["lookupsZlib"], validate=True), 65537)
        runner.require(decoder.eof and len(raw) <= 65536 and not decoder.unused_data,
                       "glossary_snapshot_bound")
        lookups = json.loads(raw)
        runner.require(len(lookups) == value["lookupCount"], "glossary_snapshot_count")
        if "ledgerSha256" in value:
            runner.require(hashlib.sha256(raw).hexdigest() == value["ledgerSha256"], "glossary_snapshot_hash")
    out["lookups"] = []
    for row in lookups:
        item = selected(row, "term scope query ordinal status source")
        if "source" in item:
            item["source"] = selected(item["source"], "id sha256")
        query = item["query"]
        item["query"] = selected(query, "query maxBytes")
        item["query"]["filter"] = selected(query["filter"], "type name linkedto")
        observation = row["observation"]
        item["observation"] = selected(observation, "ok error admission")
        if isinstance(observation.get("error"), dict):
            item["observation"]["error"] = selected(observation["error"], "code")
        if "admission" in observation:
            item["observation"]["admission"] = selected(observation["admission"],
                "returned admitted excludedForBytes maxBytes")
        if "value" in observation:
            item["observation"]["value"] = [selected(candidate,
                "RootNodeID DirectSubjectID ID Type Name Similarity Content ContentSha256 Substance Created")
                for candidate in observation["value"]]
            for candidate in item["observation"]["value"]:
                if "ContentSha256" in candidate:
                    key = str(candidate["ID"])
                    runner.require(isinstance(sources, dict) and key in sources, "glossary_source_sidecar")
                    raw = sources[key]
                    runner.require(isinstance(raw, str) and hashlib.sha256(raw.encode()).hexdigest()
                                   == candidate["ContentSha256"], "glossary_source_sidecar_hash")
                    candidate["Content"] = raw
        out["lookups"].append(item)
    raw = runner.compact(out)
    runner.require(scrub(raw) == raw, "glossary_private_source_redaction")
    return out


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise runner.GateError("redirect_forbidden")


def local_origin(value):
    runner.require(isinstance(value, str), "endpoint")
    url = urlsplit(value)
    runner.require(url.scheme == "http" and url.hostname is not None and
                   ipaddress.ip_address(url.hostname).is_loopback and url.port is not None and
                   not url.username and not url.password and url.path in ("", "/") and
                   not url.query and not url.fragment, "endpoint")
    return value.rstrip("/")


class HTTP:
    def __init__(self, timeout):
        self.timeout = timeout
        self.opener = build_opener(ProxyHandler({}), NoRedirect())

    def __call__(self, method, url, token, body=None):
        headers = {"Accept": "application/json", "Cache-Control": "no-cache"}
        if token:
            headers["Authorization"] = "Bearer " + token
        data = None if body is None else runner.compact(body).encode()
        if data is not None:
            headers["Content-Type"] = "application/json"
        request = Request(url, data=data, headers=headers, method=method)
        try:
            response = self.opener.open(request, timeout=self.timeout)
        except HTTPError as error:
            response = error
        with response:
            return response.code, response.read()


class Adapter:
    def __init__(self, config, control, transport=None, clock=time.time,
                 monotonic=time.monotonic, sleep=time.sleep, evidence_sink=None):
        fields(config, "graphOrigin processorOrigin canonicalOrigin readKey workflowToken manifestNode "
               "packetNodes checkNode manifestLabelField qualification artifactSourceRevision observedFlags "
               "qualificationReceipts httpTimeout pollSeconds checkDeadlineSeconds clockSkewSeconds",
               "config_shape")
        self.config = copy.deepcopy(config)
        self.origins = {k: local_origin(config[k + "Origin"])
                        for k in ("graph", "processor", "canonical")}
        runner.require(self.origins["processor"] != self.origins["canonical"], "isolated_route")
        runner.require(all(isinstance(config[k], str) and config[k].strip() and
                           "\r" not in config[k] and "\n" not in config[k]
                           for k in ("readKey", "workflowToken")), "authorization_missing")
        for key in ("httpTimeout", "pollSeconds", "checkDeadlineSeconds"):
            runner.require(type(config[key]) in (int, float) and math.isfinite(config[key])
                           and config[key] > 0, "deadline_setting")
        runner.require(type(config["clockSkewSeconds"]) in (int, float) and
                       math.isfinite(config["clockSkewSeconds"]) and config["clockSkewSeconds"] >= 0,
                       "clock_skew_setting")
        runner.require(runner.integer(config["manifestNode"], 1) and
                       runner.integer(config["checkNode"], 1), "node_ids")
        runner.require(isinstance(config["manifestLabelField"], str) and config["manifestLabelField"],
                       "manifest_label_field")
        runner.require(isinstance(config["packetNodes"], list) and config["packetNodes"], "packet_nodes")
        for item in config["packetNodes"]:
            fields(item, "id sha256", "packet_node")
            runner.require(runner.integer(item["id"], 1) and sha(item["sha256"]), "packet_node")
        self.control, self.clock, self.monotonic, self.sleep = control, clock, monotonic, sleep
        self.http = transport or HTTP(config["httpTimeout"])
        self.records, self.messages, self.prepared = [], {}, None
        self.evidence, self.evidence_sink = [], evidence_sink
        self.used_challenges = set()
        self.qualification = runner.qualify(self)

    def qualify(self):
        evidence = self.config["qualification"]
        runner.require(evidence.get("isolatedPublication") is False, "publication_unavailable")
        runner.require(sha(self.config["artifactSourceRevision"], 40), "artifact_revision")
        fields(self.config["observedFlags"], "recordingOff graphReadOnly", "flags_shape")
        runner.require(all(v is True for v in self.config["observedFlags"].values()), "runtime_flags")
        receipts = self.config["qualificationReceipts"]
        runner.require(isinstance(receipts, dict) and set(receipts) == runner.CHECKS and
                       all(isinstance(v, str) and v.strip() for v in receipts.values()), "qualification_receipts")
        return copy.deepcopy(evidence)

    def fetch(self, service, path, method="GET", body=None):
        token = self.config["readKey"] if service == "graph" else self.config["workflowToken"]
        return self.http(method, self.origins[service] + path, token, body)

    def node(self, node_id):
        code, raw = self.fetch("graph", f"/api/nodes/{node_id}/content")
        runner.require(code == 200 and isinstance(raw, bytes), "graph_read")
        return raw

    def health(self):
        for service in ("processor", "canonical"):
            code, raw = self.fetch(service, "/health")
            value = json.loads(raw)
            runner.require(code == 200 and isinstance(value, dict) and value.get("status") == "ok"
                           and value.get("build") == self.qualification["revisions"]["engine"], "health_revision")
        code, raw = self.fetch("processor", "/workflow/catalogue")
        runner.require(code == 200 and isinstance(json.loads(raw), dict), "workflow_authorization")
        raw = self.node(self.qualification["processId"])
        runner.require(hashlib.sha256(raw).hexdigest() == self.qualification["revisions"]["process"],
                       "process_revision")
        return True

    def prepare(self):
        runner.require(self.prepared is None, "already_prepared")
        self.health()
        manifest = self.node(self.config["manifestNode"])
        packets = []
        for item in self.config["packetNodes"]:
            raw = self.node(item["id"])
            runner.require(hashlib.sha256(raw).hexdigest() == item["sha256"], "packet_content_hash")
            packet = json.loads(raw)
            runner.require(packet.get("projectionSha256") == self.qualification["revisions"]["projection"],
                           "projection_revision")
            packets.append(packet)
        self.prepared, self.messages = prepare_packets(manifest, packets, self.config["manifestLabelField"],
                                                       runner.MANIFEST_SHA256)

    def read_prod(self, label, repeat):
        challenge = secrets.token_hex(24)
        runner.require(challenge not in self.used_challenges, "challenge_reused")
        self.used_challenges.add(challenge)
        issued = self.clock()
        deadline = self.monotonic() + self.config["checkDeadlineSeconds"]
        expected_hash = self.control({"label": label, "repeat": repeat, "challenge": challenge}, deadline)
        runner.require(sha(expected_hash), "check_owner_hash")
        while self.monotonic() < deadline:
            raw = self.node(self.config["checkNode"])
            value = json.loads(raw)
            if isinstance(value, dict) and value.get("challenge") == challenge:
                fields(value, "schemaVersion manifestSha256 label repeat challenge observedAt prod", "check_shape")
                runner.require(hashlib.sha256(raw).hexdigest() == expected_hash, "check_content_hash")
                runner.require(type(value["schemaVersion"]) is int and value["schemaVersion"] == 1 and
                               value["manifestSha256"] == runner.MANIFEST_SHA256 and
                               value["label"] == label and type(value["repeat"]) is int and
                               value["repeat"] == repeat, "check_binding")
                observed = timestamp(value["observedAt"])
                skew = self.config["clockSkewSeconds"]
                runner.require(math.floor(issued) - skew <= observed <= self.clock() + skew,
                               "check_timestamp")
                runner.require(self.monotonic() < deadline, "check_deadline")
                prod_value(value["prod"])
                return value["prod"]
            self.sleep(min(self.config["pollSeconds"], max(0, deadline - self.monotonic())))
        raise runner.GateError("check_deadline")

    def request(self, service, method, path, body, headers):
        runner.require((service, method, path) == ("processor", "POST", "/process-runs") and
                       not headers, "inference_route")
        code, raw = self.fetch(service, path, method, body)
        return code, json.loads(raw)

    def capture(self, record, response):
        redact = runner.redactor([])

        def scrub(value):
            for key in ("readKey", "workflowToken"):
                value = value.replace(self.config[key], "[redacted]")
            return redact(value)

        result = response.get("output", {}).get("result", {})
        context = getattr(self, "glossary_contexts", {}).get(record["case"])
        evidence = {"record": copy.deepcopy(record), "result": report_result(result, scrub, context,
                    getattr(self, "glossary_sources", None)),
                    "prodMessages": [scrub(v) for v in self.messages[record["case"]]],
                    "attemptMetrics": copy.deepcopy(record["attemptMetrics"]), "isolatedPublication": False}
        self.evidence.append(evidence)
        if self.evidence_sink is not None:
            self.evidence_sink(copy.deepcopy(evidence))

    def run(self):
        runner.require(self.prepared is not None and not hasattr(self, "started"), "campaign_state")
        self.started = True

        def emit(record):
            record["artifactSourceRevision"] = self.config["artifactSourceRevision"]
            record["adapterSha256"] = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
            record["runtimeFlags"] = copy.deepcopy(self.config["observedFlags"])
            record["isolatedPublication"] = False
            self.records.append(copy.deepcopy(record))

        return runner.run_prepared_campaign(self, self.prepared, self.qualification, emit, self.read_prod,
                                             capture=self.capture)


def main(argv=None, evidence_sink=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--qualify-only", action="store_true")
    parser.add_argument("--evidence-fd", type=int)
    parser.add_argument("--glossary-bindings-node", type=int)
    parser.add_argument("--glossary-bindings-sha256")
    args = parser.parse_args(argv)
    adapter = None
    try:
        config = json.loads(read_line())

        def control(value, deadline):
            print(runner.compact(value), flush=True)
            ack = json.loads(read_line(deadline))
            fields(ack, "label repeat challenge contentSha256", "owner_ack_shape")
            runner.require(all(ack[k] == value[k] and type(ack[k]) is type(value[k])
                               for k in value), "owner_ack_binding")
            return ack["contentSha256"]

        if args.evidence_fd is not None:
            runner.require(args.evidence_fd > 2, "private_evidence_fd")
            target = os.fstat(args.evidence_fd)
            runner.require(stat.S_ISREG(target.st_mode) or stat.S_ISFIFO(target.st_mode), "private_evidence_fd")
            runner.require(all((target.st_dev, target.st_ino) != (s.st_dev, s.st_ino)
                               for s in (os.fstat(1), os.fstat(2))), "public_evidence_fd")

            def evidence_sink(value):
                raw = memoryview((runner.compact(value) + "\n").encode())
                while raw:
                    count = os.write(args.evidence_fd, raw)
                    runner.require(count > 0, "private_evidence_write")
                    raw = raw[count:]

        runner.require(args.qualify_only or evidence_sink is not None, "private_evidence_sink_required")
        adapter = Adapter(config, control, evidence_sink=evidence_sink)
        adapter.prepare()
        binding_packet = None
        runner.require((args.glossary_bindings_node is None) == (args.glossary_bindings_sha256 is None),
                       "glossary_bindings_pin")
        if args.glossary_bindings_node is not None:
            runner.require(runner.integer(args.glossary_bindings_node, 1)
                           and sha(args.glossary_bindings_sha256), "glossary_bindings_pin")
            raw = adapter.node(args.glossary_bindings_node)
            runner.require(hashlib.sha256(raw).hexdigest() == args.glossary_bindings_sha256,
                           "glossary_bindings_hash")
            binding_packet = json.loads(raw)
            import suitability_glossary
            suitability_glossary.prepare(adapter, binding_packet)
        if args.qualify_only:
            print('{"qualified":true,"campaignStarted":false,"isolatedPublication":false}')
            return 0
        if binding_packet is None:
            adapter.run()
        else:
            suitability_glossary.run(adapter, binding_packet)
        print(runner.compact(public_status(adapter.records)), flush=True)
        return 0
    except (Exception, KeyboardInterrupt):
        records = [] if adapter is None else adapter.records
        print(runner.compact(dict(public_status(records), stopped=True,
                                 details="unqualified_or_interrupted_no_automatic_replay")), flush=True)
        return 1


def public_status(records):
    return {"recorded": len(records), "completed": sum(r.get("converged") is True for r in records),
            "incomplete": sum(r.get("converged") is not True for r in records),
            "isolatedPublication": False}


def read_line(deadline=None):
    raw = bytearray()
    while True:
        if deadline is not None:
            remaining = deadline - time.monotonic()
            runner.require(remaining > 0 and bool(select.select([sys.stdin], [], [], remaining)[0]),
                           "owner_ack_deadline")
        byte = os.read(sys.stdin.fileno(), 1)
        runner.require(bool(byte), "private_input_closed")
        if byte == b"\n":
            return bytes(raw)
        raw.extend(byte)


if __name__ == "__main__":
    raise SystemExit(main())

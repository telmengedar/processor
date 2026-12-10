#!/usr/bin/env python3
"""Serial suitability campaign driver; private host adapter supplies qualified reads/transport."""

import argparse
import copy
import hashlib
import importlib.util
import json
import math
import re
import sys
import time
from datetime import date
from pathlib import Path
from urllib.parse import urlsplit


MANIFEST_SHA256 = "8d9fb427930c1f7a9103385d183b7dabb8765235baf9cc1254631331862273d2"
LABELS = [f"C{i:02}" for i in range(1, 11)] + [f"X{i:02}" for i in range(1, 7)]
SCHEDULE = [(label, 1) for label in LABELS] + [("C08", 2), ("C09", 2)]
CHECKS = {"hostRoute", "dataSchema", "n2", "n3", "definition", "projection",
          "redaction", "anchors", "holdouts", "health"}
REVISIONS = {"engine", "process", "prompts", "memory", "model", "projection"}
STATUSES = {"completed", "failed"}
STOPS = {"nothing_new", "budget_exhausted", "visit_limit", "judgement_limit",
         "dispatch_limit", "contract_failure", "incomplete", "no_answer", "cap"}
ERRORS = {"no_answer", "visit_limit", "judgement_limit", "dispatch_limit",
          "invalid_decision", "context_bound", "model_timeout", "timeout",
          "cancelled", "model_error", "invalid_definition"}
IDENTITY_LABEL = re.compile(
    r"name|geburt|birth|national|citizen|staats|e.?mail|telefon|phone|mobile|"
    r"kontakt|contact|straße|strasse|street|address|adresse|photo|foto|postcode|postleitzahl", re.I)
EMAIL = re.compile(r"\b[^\s@]+@[^\s@]+\.[^\s@]+\b")
PHONE = re.compile(r"(?<!\w)\+\d[\d ()/.-]{6,}\d(?!\w)")


class GateError(Exception):
    pass


def require(condition, code):
    if not condition:
        raise GateError(code)


def compact(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False)


def digest(value):
    return hashlib.sha256(compact(value).encode()).hexdigest()


def integer(value, minimum=0):
    return type(value) is int and value >= minimum


def verdict(value):
    require(value is None or (integer(value) and value <= 4), "invalid_verdict")
    return value


def graph_verdict(value):
    require(value is None or isinstance(value, dict), "graph_verdict_shape")
    return None if value is None else verdict(value.get("verdict"))


def load_manifest(path, case_map, expected_hash=MANIFEST_SHA256):
    return load_manifest_bytes(Path(path).read_bytes(), case_map, expected_hash)


def load_manifest_bytes(raw, case_map, expected_hash=MANIFEST_SHA256):
    require(hashlib.sha256(raw).hexdigest() == expected_hash, "manifest_hash")
    manifest = json.loads(raw)
    require(set(manifest) == {"cases", "contradiction_stats", "seed", "spread_rule"},
            "manifest_shape")
    cases = case_map(manifest)
    require(isinstance(cases, dict) and set(cases) == set(LABELS), "manifest_labels")
    require(all(isinstance(row, dict) for row in cases.values()), "manifest_case_shape")
    return cases


def qualify(adapter):
    evidence = adapter.qualify()
    require(isinstance(evidence, dict), "qualification_shape")
    require(evidence.get("checks") == {key: True for key in CHECKS}, "qualification_checks")
    require(integer(evidence.get("processId"), 1), "qualification_process")
    revisions = evidence.get("revisions", {})
    require(set(revisions) == REVISIONS and all(
        isinstance(v, str) and re.fullmatch(r"[0-9a-f]{40}" if k == "engine" else r"[0-9a-f]{64}", v)
        for k, v in revisions.items()),
        "qualification_revisions")
    require(integer(evidence.get("numCtx"), 1), "qualification_context")
    require(evidence.get("exactOldInputs") is False, "unqualified_input_comparability")
    require(type(evidence.get("isolatedPublication")) is bool, "qualification_publication")
    return {key: evidence[key] for key in ("processId", "revisions", "numCtx",
                                          "exactOldInputs", "isolatedPublication")}


def prod_reader(adapter):
    def get(path, limit=1):
        url = urlsplit(path)
        require(not url.scheme and not url.netloc and not url.fragment and
                re.fullmatch(r"/v1/(database/[a-z][a-z0-9_]*|ats/applications/history/[1-9][0-9]*)",
                             url.path), "prod_route")
        require(integer(limit, 1) and limit <= 12, "prod_read_bound")
        status, body = adapter.request("prod", "GET", path, None, {"X-LIMIT": str(limit)})
        require(status == 200, "prod_read_failed")
        return body
    return get


def redactor(tokens):
    require(isinstance(tokens, list) and all(isinstance(t, str) and len(t.strip()) >= 2
                                            for t in tokens), "guard_tokens")
    patterns = [re.compile(r"(?<!\w)" + re.escape(t.strip()) + r"(?!\w)", re.I)
                for t in sorted(set(tokens), key=len, reverse=True)]

    def scrub(value):
        text = str(value)
        for pattern in patterns:
            text = pattern.sub("[redacted]", text)
        return PHONE.sub("[redacted]", EMAIL.sub("[redacted]", text))
    return scrub


def distance_km(origin, destination):
    for pair in (origin, destination):
        require(isinstance(pair, list) and len(pair) == 2 and all(
            type(v) in (int, float) and math.isfinite(v) for v in pair) and
            -90 <= pair[0] <= 90 and -180 <= pair[1] <= 180, "coordinates")
    lat1, lon1, lat2, lon2 = map(math.radians, origin + destination)
    a = math.sin((lat2 - lat1) / 2) ** 2 + math.cos(lat1) * math.cos(lat2) * math.sin((lon2 - lon1) / 2) ** 2
    return math.floor(6371 * 2 * math.asin(math.sqrt(min(1, a))))


def build_arguments(bundle, private_case):
    source = bundle["source"]
    scrub = redactor(bundle["guardTokens"])
    require(bundle["guardTokens"], "guard_tokens_empty")
    job, applicant, target = source["job"], source["applicant"], source["target"]
    day = source["today"]
    require(date.fromisoformat(day).isoformat() == day, "projection_date")
    distance = distance_km(applicant["coordinates"], job["coordinates"])
    location = {key: scrub(job["location"][key]) for key in ("country", "state", "city")}
    requirements = [{"ref": "R0", "section": "location", "category": "location",
                     "text": scrub(compact(location) + f"; about {distance}km (coordinate estimate, floored)")}]
    for section in ("required", "beneficial", "feedback"):
        for item in target[section]:
            require(set(item) == {"category", "text"}, "requirement_shape")
            requirements.append({"ref": f"R{len(requirements)}", "section": section,
                                 "category": scrub(item["category"]), "text": scrub(item["text"])})
    for key in ("remote", "careerjumpers"):
        require(type(target[key]) in (str, bool, int) or target[key] is None, "condition_shape")
        if target[key] is not None:
            requirements.append({"ref": f"R{len(requirements)}", "section": "condition",
                                 "category": key, "text": scrub(compact(target[key]))})
    entries = []

    def add_entry(category, origin, text):
        entries.append({"ref": f"P{len(entries) + 1}", "category": scrub(category),
                        "source": origin, "text": scrub(text)})

    for entry in applicant["entries"]:
        require(set(entry) <= {"category", "text", "hidden"} and
                {"category", "text"} <= set(entry), "profile_entry_shape")
        add_entry(entry["category"], "Cv", entry["text"])
    for field in applicant["scalars"]:
        require(set(field) == {"category", "text"}, "profile_scalar_shape")
        add_entry(field["category"], "Profile", field["text"])
    require(type(source["applicationMatchesJob"]) is bool, "application_scope")
    require(private_case["label"].startswith("X") or not source["applicationMatchesJob"],
            "spread_application_deviation")
    if source["applicationMatchesJob"]:
        for answer in source["form"]:
            require(set(answer) == {"label", "value"}, "form_shape")
            if not IDENTITY_LABEL.search(answer["label"]):
                add_entry("form", "Form", f"{answer['label']}: {answer['value']}")
    job_ref = bundle["jobRef"]
    require(set(job_ref) == {"jobNode", "customerNode", "title", "occupation", "customer"},
            "anchor_shape")
    require(all(job_ref[k] is None or integer(job_ref[k], 1) for k in ("jobNode", "customerNode")),
            "anchor_ids")
    exclude = bundle["exclude"]
    require(isinstance(exclude, list) and all(integer(v, 1) for v in exclude), "holdout_shape")
    case = {"job": {key: scrub(job[key]) for key in ("title", "language", "description")},
            "applicant": {"entries": entries}, "distance": distance, "today": day}
    case["job"]["facts"] = [scrub(v) for v in job["facts"]]
    case["job"]["requirements"] = requirements
    refs = [row["ref"] for row in requirements + entries]
    safe_ref = {k: v if k.endswith("Node") else scrub(v) for k, v in job_ref.items()}
    return {"jobRef": safe_ref, "exclude": exclude, "caseRefs": refs, "case": case}


def numeric_metrics(value):
    require(isinstance(value, dict), "metric_shape")
    result = {}
    for key in ("inTokens", "outTokens", "reasoningBytes", "elapsedMs"):
        if key in value:
            require(integer(value[key]), "metric_value")
            result[key] = value[key]
    for key in ("temperature", "frequencyPenalty"):
        if key in value:
            require(type(value[key]) in (int, float) and math.isfinite(value[key]), "metric_value")
            result[key] = value[key]
    return result


def safe_attempt(value):
    result = numeric_metrics(value)
    result["usage"] = numeric_metrics(value.get("usage", {}))
    for key, allowed in (("thinking", {"xhigh", "medium", "low", "high", "off", "on"}),
                         ("outcome", {"completed", "failed", "no_answer", "ok"}),
                         ("finishReason", {"stop", "length", "tool_calls", "error"})):
        if key in value:
            result[key] = value[key] if isinstance(value[key], str) and value[key] in allowed else "unrecognized"
    return result


def make_record(label, repeat, http_status, response, prod, qualification, elapsed_ms):
    require((label in LABELS and repeat in (1, 2)) or
            (isinstance(label, str) and re.fullmatch(r"S0[1-9]", label) and repeat == 1), "record_label")
    require(isinstance(response, dict), "response_shape")
    status = response.get("status")
    require(isinstance(status, str) and status in STATUSES, "response_status")
    process = response.get("process")
    require(isinstance(process, dict) and process.get("hash") == qualification["revisions"]["process"],
            "response_revision")
    error = response.get("error")
    if status == "completed":
        require(error is None, "completed_with_error")
        expected_http = 200
    else:
        require(isinstance(error, dict) and isinstance(error.get("code"), str)
                and error["code"] in ERRORS, "error_unqualified")
        expected_http = 400 if error["code"] == "invalid_definition" else 422
    require(type(http_status) is int and http_status == expected_http, "http_status")
    output = response.get("output", {})
    require(isinstance(output, dict), "output_shape")
    require(status == "failed" or "result" in output, "missing_result")
    require(not output or "result" in output, "unknown_output")
    result = output.get("result", {})
    require(isinstance(result, dict), "result_shape")
    result_status = result.get("status")
    if "result" in output:
        require(isinstance(result_status, str) and result_status in
                {"completed", "incomplete", "contract_failure"}, "result_status")
        require(status != "failed" or result_status != "completed", "failed_with_completed_result")
    rounds = result.get("rounds", {})
    require(isinstance(rounds, dict), "rounds_shape")
    logs = rounds.get("log", [])
    require(isinstance(logs, list), "round_log_shape")
    new_counts = []
    coverage = []
    for row in logs:
        require(isinstance(row, dict), "round_shape")
        require(integer(row.get("accepted")), "accepted_count_unqualified")
        require(row.get("examinedCovers") is None or type(row["examinedCovers"]) is bool,
                "coverage_unqualified")
        new_counts.append(row["accepted"])
        coverage.append(row.get("examinedCovers"))
    stop = rounds.get("stop", result.get("stop"))
    require(stop is None or isinstance(stop, str) and stop in STOPS, "stop_unqualified")
    require("stop" not in rounds or "stop" not in result or rounds["stop"] == result["stop"],
            "conflicting_stops")
    if "result" in output:
        require(stop is not None, "missing_stop")
        require(result_status != "completed" or stop == "nothing_new", "completed_without_convergence")
        require(result_status != "incomplete" or stop != "nothing_new", "incomplete_with_convergence")
        require(status != "failed" or stop != "nothing_new", "failed_with_convergence")
        require(status != "failed" or (error["code"] in
                {"visit_limit", "judgement_limit", "dispatch_limit"}
                and result_status == "incomplete" and stop == "budget_exhausted"),
                "error_result_mismatch")
    converged = status == "completed" and result_status == "completed"
    require(not converged or (new_counts and new_counts[-1] == 0 and all(coverage)
                              and all(n > 0 for n in new_counts[:-1])),
            "false_convergence")
    attempts = []
    trace = response.get("trace", [])
    require(isinstance(trace, list), "trace_shape")
    for step in trace:
        require(isinstance(step, dict), "trace_step_shape")
        if step.get("kind") != "judgement":
            continue
        attempt_list = step.get("attempts")
        require(attempt_list is None or isinstance(attempt_list, list), "attempts_shape")
        attempts.append({"step": step.get("key") if step.get("key") in
                         {"criteria", "early_verdict", "seek_new", "verdict"} else "unrecognized",
                         "total": safe_attempt(step),
                         "attempts": None if attempt_list is None else [safe_attempt(a) for a in attempt_list]})
    last_screened = prod.get("lastscreenedat")
    require(last_screened is None or (isinstance(last_screened, str) and re.fullmatch(
        r"\d{4}-\d{2}-\d{2}(?:[T ][0-9:.+Z-]+)?", last_screened)), "prod_timestamp")
    final = graph_verdict(result.get("verdict"))
    early = graph_verdict(result.get("earlyVerdict"))
    require(not converged or (early is not None and final is not None), "missing_completed_verdict")
    return {"schemaVersion": 1, "case": label, "repeat": repeat,
            "group": "spread" if label.startswith("C") else "contradiction",
            "httpStatus": http_status, "status": status,
            "resultStatus": result_status if result_status is not None else "incomplete",
            "error": error["code"] if error is not None else None,
            "prod": verdict(prod["verdict"]), "lastscreenedat": last_screened,
            "early": early, "final": final, "newCounts": new_counts,
            "examinedCovers": coverage, "stop": stop, "converged": converged,
            "attemptMetrics": attempts, "elapsedMs": elapsed_ms,
            "revisions": qualification["revisions"], "numCtx": qualification["numCtx"],
            "uncertainty": {"exactOldInputs": False, "semanticFixedPointProven": False,
                            "attemptsAvailable": bool(attempts) and all(
                                a["attempts"] is not None for a in attempts)}}


def run_campaign(adapter, cases, qualification, emit):
    read_prod = prod_reader(adapter)
    prepared = {}
    for label in LABELS:
        private_case = dict(cases[label], label=label)
        bundle = adapter.read_case(private_case, read_prod)
        arguments = build_arguments(bundle, private_case)
        prepared[label] = (arguments, bundle["prod"])
    return run_prepared_campaign(adapter, prepared, qualification, emit,
                                 lambda label, repeat: adapter.read_prod(
                                     dict(cases[label], label=label), read_prod))


def run_prepared_campaign(adapter, prepared, qualification, emit, read_prod, capture=None, schedule=None):
    schedule = SCHEDULE if schedule is None else schedule
    require(isinstance(prepared, dict) and set(prepared) == {label for label, _ in schedule}, "prepared_labels")
    prepared = copy.deepcopy(prepared)
    consecutive_failures = 0
    records = []
    for label, repeat in schedule:
        require(adapter.health() is True, "host_health_pause")
        arguments, prod = prepared[label]
        current_prod = read_prod(label, repeat)
        require(current_prod == prod, "prod_changed_since_freeze")
        require(adapter.health() is True, "host_health_pause")
        start = time.monotonic()
        status, response = adapter.request("processor", "POST", "/process-runs",
                                           {"processId": qualification["processId"],
                                            "arguments": copy.deepcopy(arguments)}, {})
        record = make_record(label, repeat, status, response, prod, qualification,
                             round((time.monotonic() - start) * 1000))
        record["inputSha256"] = digest(arguments)
        record["runnerSha256"] = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
        emit(record)
        if capture is not None:
            capture(record, response)
        records.append(record)
        consecutive_failures = consecutive_failures + 1 if record["status"] == "failed" else 0
        require(consecutive_failures < 3, "consecutive_engine_failures")
    return records


def comparable(record):
    return (record["httpStatus"] == 200 and record["error"] is None
            and record["status"] == "completed" and record["resultStatus"] == "completed"
            and record["converged"] is True and record["stop"] == "nothing_new"
            and bool(record["newCounts"]) and record["newCounts"][-1] == 0
            and all(n > 0 for n in record["newCounts"][:-1])
            and len(record["newCounts"]) == len(record["examinedCovers"])
            and all(c is True for c in record["examinedCovers"])
            and record["final"] is not None)


def summarize(records):
    summary = {"requested": 18, "recorded": len(records), "groups": {}, "repeats": {}}
    for group in ("spread", "contradiction"):
        first = [r for r in records if r["repeat"] == 1 and r["group"] == group]
        paired = [r for r in first if comparable(r) and r["prod"] is not None]
        n = len(paired)
        k = sum(r["prod"] == r["final"] for r in paired)
        interval = None
        if n:
            z = 1.96
            center = (k / n + z * z / (2 * n)) / (1 + z * z / n)
            half = z * math.sqrt(k / n * (1 - k / n) / n + z * z / (4 * n * n)) / (1 + z * z / n)
            interval = [round(center - half, 4), round(center + half, 4)]
        summary["groups"][group] = {"recorded": len(first), "pairedN": n, "exact": k,
                                    "wilson95Descriptive": interval}
    for label in ("C08", "C09"):
        pair = [r for r in records if r["case"] == label]
        valid = len(pair) == 2 and all(comparable(r) for r in pair)
        summary["repeats"][label] = {"pairedN": 1 if valid else 0,
                                     "finalEqual": pair[0]["final"] == pair[1]["final"] if valid else None}
    return summary


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--adapter", required=True, type=Path)
    parser.add_argument("--cases", required=True, type=Path)
    parser.add_argument("--records", type=Path)
    parser.add_argument("--qualify-only", action="store_true")
    args = parser.parse_args(argv)
    try:
        sys.dont_write_bytecode = True
        spec = importlib.util.spec_from_file_location("suitx_private_host", args.adapter)
        adapter = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(adapter)
        qualification = qualify(adapter)
        cases = load_manifest(args.cases, adapter.case_map)
        if args.qualify_only:
            print('{"qualified":true,"campaignStarted":false,"exactOldInputs":false}')
            return 0
        require(args.records is not None, "records_required")
        with args.records.open("x", encoding="utf-8") as output:
            def emit(record):
                output.write(compact(record) + "\n")
                output.flush()
            records = run_campaign(adapter, cases, qualification, emit)
        print(compact(summarize(records)))
        return 0
    except (Exception, KeyboardInterrupt):
        print('{"stopped":true,"details":"unqualified_or_interrupted_no_automatic_replay"}', file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())

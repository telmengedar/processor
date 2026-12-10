import copy
import hashlib
import io
import json
import os
import time
import unittest
from datetime import datetime, timezone
from unittest.mock import patch

import suitability_adapter as adapter
import suitability_runner as runner
import test_suitability_runner as fixtures


def wire(value):
    return runner.compact(value).encode()


def fixture():
    manifest = {"cases": [{"label": label, "privatePair": i} for i, label in enumerate(runner.LABELS)],
                "seed": 1, "contradiction_stats": {}, "spread_rule": "synthetic"}
    manifest_raw = wire(manifest)
    manifest_hash = hashlib.sha256(manifest_raw).hexdigest()
    packet = {"schemaVersion": 1, "manifestSha256": manifest_hash,
              "projectionSha256": "a" * 64, "preparedAt": "2026-12-10T12:00:00Z", "cases": {}}
    for row in manifest["cases"]:
        value = fixtures.bundle()
        value["source"]["applicationMatchesJob"] = row["label"].startswith("X")
        packet["cases"][row["label"]] = {
            "manifestRowSha256": runner.digest(row),
            "arguments": runner.build_arguments(value, row),
            "prod": value["prod"], "prodMessages": ["private comparison text"]}
    return manifest_raw, packet


class Host:
    def __init__(self):
        self.manifest, self.packet = fixture()
        self.now = 1796904000.0
        self.requests, self.controls, self.posts = [], [], []
        self.fresh = wire({"challenge": "old"})
        self.process = b"synthetic process root"
        self.config = {
            "graphOrigin": "http://127.0.0.1:8094", "processorOrigin": "http://127.0.0.1:8083",
            "canonicalOrigin": "http://127.0.0.1:8080", "readKey": "synthetic-read",
            "workflowToken": "synthetic-workflow", "manifestNode": 10,
            "packetNodes": [{"id": 11, "sha256": hashlib.sha256(wire(self.packet)).hexdigest()}],
            "checkNode": 12, "manifestLabelField": "label", "qualification": fixtures.qualification(),
            "artifactSourceRevision": "b" * 40, "observedFlags": {"recordingOff": True, "graphReadOnly": True},
            "qualificationReceipts": dict.fromkeys(runner.CHECKS, "synthetic owner receipt"),
            "httpTimeout": 30, "pollSeconds": 1, "checkDeadlineSeconds": 10, "clockSkewSeconds": 0}
        self.config["qualification"]["revisions"]["process"] = hashlib.sha256(self.process).hexdigest()
        self.config["qualification"]["processId"] = 13
        self.mode = None

    def control(self, value, deadline):
        self.controls.append(copy.deepcopy(value))
        fresh = {"schemaVersion": 1, "manifestSha256": runner.MANIFEST_SHA256,
                 **value, "observedAt": datetime.fromtimestamp(self.now, timezone.utc).isoformat(),
                 "prod": copy.deepcopy(self.packet["cases"][value["label"]]["prod"])}
        if self.mode == "changed":
            fresh["prod"]["verdict"] = 0
        elif self.mode == "stale":
            fresh["observedAt"] = "2020-01-01T00:00:00Z"
        elif self.mode == "future":
            fresh["observedAt"] = "2099-01-01T00:00:00Z"
        elif self.mode == "label":
            fresh["label"] = "X06"
        elif self.mode == "repeat":
            fresh["repeat"] = 2
        elif self.mode == "manifest":
            fresh["manifestSha256"] = "f" * 64
        elif self.mode == "unknown":
            fresh["unknown"] = "private"
        elif self.mode == "replayed":
            fresh["challenge"] = "old"
        self.fresh = wire(fresh)
        return "0" * 64 if self.mode == "hash" else hashlib.sha256(self.fresh).hexdigest()

    def http(self, method, url, token, body):
        self.requests.append((method, url, token))
        if url.endswith("/health"):
            build = "f" * 40 if self.mode == "engine" else "a" * 40
            return 200, wire({"status": "ok", "build": build})
        if url.endswith("/workflow/catalogue"):
            return (401 if self.mode == "auth" else 200), b'{}'
        if method == "POST":
            self.posts.append(copy.deepcopy(body))
            if self.mode == "transport":
                raise TimeoutError("private token must not escape")
            reply = fixtures.response()
            reply["process"]["hash"] = self.config["qualification"]["revisions"]["process"]
            code = 200
            if self.mode == "invalid":
                code = 500
            if self.mode == "failure":
                code = 422
                reply.update(status="failed", output={}, error={"code": "no_answer"})
            if self.mode == "mutate":
                body["arguments"]["case"]["today"] = "1900-01-01"
            return code, wire(reply)
        node_id = int(url.split("/")[-2])
        raw = {10: self.manifest, 11: wire(self.packet), 12: self.fresh,
               13: b"changed" if self.mode == "process" else self.process}[node_id]
        return 200, raw

    def sleep(self, seconds):
        self.now += seconds

    def make(self):
        return adapter.Adapter(self.config, self.control, self.http, clock=lambda: self.now,
                               monotonic=lambda: self.now, sleep=self.sleep)


class AdapterTests(unittest.TestCase):
    def setUp(self):
        self.host = Host()
        self.hash_patch = patch.object(runner, "MANIFEST_SHA256", hashlib.sha256(self.host.manifest).hexdigest())
        self.hash_patch.start()
        self.addCleanup(self.hash_patch.stop)

    def test_prepare_qualifies_without_inference_or_control_and_freezes_messages(self):
        value = self.host.make()
        value.prepare()
        self.assertEqual(len(value.prepared), 16)
        self.assertEqual(self.host.controls, [])
        self.assertEqual(self.host.posts, [])
        self.assertEqual(value.messages["C01"], ["private comparison text"])
        self.host.packet["cases"]["C01"]["prodMessages"].append("later")
        self.assertEqual(len(value.messages["C01"]), 1)

    def test_serial_campaign_repeats_are_immutable_and_records_staged_without_ids(self):
        value = self.host.make()
        value.prepare()
        self.host.mode = "mutate"
        value.run()
        self.assertEqual(len(self.host.posts), 18)
        self.assertEqual([(v["label"], v["repeat"]) for v in self.host.controls], runner.SCHEDULE)
        self.assertEqual(len({v["challenge"] for v in self.host.controls}), 18)
        self.assertTrue(all(set(v) == {"label", "repeat", "challenge"} for v in self.host.controls))
        self.assertEqual(self.host.posts[7], self.host.posts[16])
        self.assertEqual(self.host.posts[8], self.host.posts[17])
        self.assertEqual(value.records[7]["inputSha256"], value.records[16]["inputSha256"])
        self.assertTrue(all(v["isolatedPublication"] is False and
                            v["artifactSourceRevision"] == "b" * 40 and
                            v["revisions"]["engine"] == "a" * 40 for v in value.records))
        rendered = runner.compact(value.records)
        for forbidden in ("private comparison", "privatePair", "synthetic-read", "synthetic-workflow", "graphId"):
            self.assertNotIn(forbidden, rendered)
        with self.assertRaisesRegex(runner.GateError, "campaign_state"):
            value.run()
        self.assertEqual(len(self.host.posts), 18)

    def test_fresh_binding_timestamp_hash_and_prod_changes_stop_before_post(self):
        for mode in ("changed", "stale", "future", "label", "repeat", "manifest", "unknown", "hash", "replayed"):
            with self.subTest(mode=mode):
                host = Host()
                value = host.make()
                value.prepare()
                host.mode = mode
                with self.assertRaises(runner.GateError):
                    value.run()
                self.assertEqual(host.posts, [])
                self.assertEqual(value.records, [])

    def test_old_check_is_polled_until_current_challenge_body_arrives(self):
        value = self.host.make()
        value.prepare()
        original = self.host.http
        reads = 0

        def delayed(*args):
            nonlocal reads
            if args[1].endswith("/12/content"):
                reads += 1
                if reads == 1:
                    return 200, b'{"challenge":"old"}'
            return original(*args)

        value.http = delayed
        prod = value.read_prod("C01", 1)
        self.assertEqual(prod, self.host.packet["cases"]["C01"]["prod"])
        self.assertEqual(reads, 2)
        self.assertEqual(len(self.host.controls), 1)

    def test_health_and_revision_and_auth_failure_are_pre_inference(self):
        for mode in ("engine", "auth", "process"):
            with self.subTest(mode=mode):
                host = Host()
                value = host.make()
                value.prepare()
                host.mode = mode
                with self.assertRaises(runner.GateError):
                    value.run()
                self.assertEqual(host.posts, [])

    def test_health_rechecked_after_fresh_owner_wait(self):
        value = self.host.make()
        value.prepare()
        old = value.control

        def control(*args):
            result = old(*args)
            self.host.mode = "engine"
            return result

        value.control = control
        with self.assertRaisesRegex(runner.GateError, "health_revision"):
            value.run()
        self.assertEqual(self.host.posts, [])

    def test_invalid_or_unknown_transport_stops_once_and_never_replays(self):
        for mode, exception in (("invalid", runner.GateError), ("transport", TimeoutError)):
            with self.subTest(mode=mode):
                host = Host()
                value = host.make()
                value.prepare()
                host.mode = mode
                with self.assertRaises(exception):
                    value.run()
                self.assertEqual(len(host.posts), 1)
                self.assertEqual(value.records, [])
                with self.assertRaisesRegex(runner.GateError, "campaign_state"):
                    value.run()
                self.assertEqual(len(host.posts), 1)

    def test_three_engine_failures_are_distinct_scheduled_cases(self):
        value = self.host.make()
        value.prepare()
        self.host.mode = "failure"
        with self.assertRaisesRegex(runner.GateError, "consecutive_engine_failures"):
            value.run()
        self.assertEqual(len(self.host.posts), 3)
        self.assertEqual([r["case"] for r in value.records], ["C01", "C02", "C03"])
        self.assertEqual(runner.summarize(value.records)["groups"]["spread"]["pairedN"], 0)

    def test_packet_hash_and_strict_shapes_and_row_binding_rejected(self):
        raw, original = fixture()
        modes = ("extra", "missing", "row", "swap", "refs", "anchor", "exclude", "version", "form", "day")
        for mode in modes:
            with self.subTest(mode=mode):
                value = copy.deepcopy(original)
                case = value["cases"]["C01"]
                if mode == "extra":
                    value["extra"] = True
                elif mode == "missing":
                    del case["prodMessages"]
                elif mode == "row":
                    case["manifestRowSha256"] = "0" * 64
                elif mode == "swap":
                    value["cases"]["C01"], value["cases"]["C02"] = value["cases"]["C02"], case
                elif mode == "refs":
                    case["arguments"]["caseRefs"].append("P999")
                elif mode == "anchor":
                    case["arguments"]["jobRef"]["jobNode"] = True
                elif mode == "exclude":
                    case["arguments"]["exclude"] = [1, 1]
                elif mode == "version":
                    value["schemaVersion"] = True
                elif mode == "form":
                    case["arguments"]["case"]["applicant"]["entries"][0]["source"] = "Form"
                else:
                    case["arguments"]["case"]["today"] = "2026-12-09"
                with self.assertRaises((runner.GateError, ValueError)):
                    adapter.prepare_packets(raw, [value], "label", runner.MANIFEST_SHA256)
        self.host.packet["preparedAt"] = "2026-12-10T11:00:00Z"
        with self.assertRaisesRegex(runner.GateError, "packet_content_hash"):
            self.host.make().prepare()

    def test_config_auth_endpoint_receipts_and_flags_fail_closed_without_http(self):
        for key, changed in (("readKey", ""), ("workflowToken", ""),
                             ("graphOrigin", "http://example.test:8094"),
                             ("processorOrigin", "http://user:pass@127.0.0.1:8083"),
                             ("pollSeconds", 0), ("checkDeadlineSeconds", float("inf")),
                             ("qualificationReceipts", {}), ("observedFlags", {"recordingOff": False, "graphReadOnly": True})):
            with self.subTest(key=key):
                host = Host()
                host.config[key] = changed
                with self.assertRaises((runner.GateError, ValueError)):
                    host.make()
                self.assertEqual(host.requests, [])

    def test_partial_packets_require_every_label_and_preserve_projected_scalars(self):
        raw, packet = fixture()
        first, second = copy.deepcopy(packet), copy.deepcopy(packet)
        first["cases"] = {k: v for k, v in first["cases"].items() if k.startswith("C")}
        second["cases"] = {k: v for k, v in second["cases"].items() if k.startswith("X")}
        prepared, _ = adapter.prepare_packets(raw, [first, second], "label", runner.MANIFEST_SHA256)
        self.assertEqual(len(prepared), 16)
        rendered = runner.compact(prepared)
        self.assertIn('"text":"false"', rendered)
        self.assertIn("Hidden testing", rendered)
        with self.assertRaises(runner.GateError):
            adapter.prepare_packets(raw, [first], "label", runner.MANIFEST_SHA256)
        with self.assertRaises(runner.GateError):
            adapter.prepare_packets(raw + b" ", [packet], "label", runner.MANIFEST_SHA256)

    def test_cli_qualify_only_and_stop_output_never_dump_exception_or_messages(self):
        value = self.host.make()
        value.prepare()
        with patch.object(adapter, "Adapter", return_value=value), patch.object(adapter, "read_line", return_value=b'{}'):
            out = io.StringIO()
            value.prepare = lambda: None
            with patch("sys.stdout", out):
                self.assertEqual(adapter.main(["--qualify-only"]), 0)
            self.assertEqual(self.host.posts, [])
            self.assertIn('"campaignStarted":false', out.getvalue())
            self.host.mode = "transport"
            out = io.StringIO()
            with patch("sys.stdout", out):
                self.assertEqual(adapter.main([], evidence_sink=lambda value: None), 1)
            self.assertEqual(len(self.host.posts), 1)
            for forbidden in ("private token", "comparison text", "synthetic-read"):
                self.assertNotIn(forbidden, out.getvalue())

    def test_http_has_no_proxy_redirect_or_inference_retry(self):
        transport = adapter.HTTP(5)
        self.assertFalse(any(type(h).__name__ == "ProxyHandler" and h.proxies for h in transport.opener.handlers))
        with self.assertRaisesRegex(runner.GateError, "redirect_forbidden"):
            adapter.NoRedirect().redirect_request(None, None, 307, "", {}, "http://example.test/")
        reply = io.BytesIO(b'{"synthetic":true}')
        reply.code = 200
        with patch.object(transport.opener, "open", return_value=reply) as opened:
            self.assertEqual(transport("POST", "http://127.0.0.1:8083/process-runs", "test", {}),
                             (200, b'{"synthetic":true}'))
        self.assertEqual(opened.call_count, 1)
        self.assertEqual(opened.call_args.args[0].get_header("Authorization"), "Bearer test")

    def test_cli_complete_private_control_ack_loop_uses_real_adapter(self):
        out = io.StringIO()
        evidence = []
        self.host.now = time.time()

        def private_input(deadline=None):
            if deadline is None:
                return wire(self.host.config)
            request = json.loads(out.getvalue().splitlines()[-1])
            content_hash = self.host.control(request, deadline)
            return wire({**request, "contentSha256": content_hash})

        with patch.object(adapter, "HTTP", return_value=self.host.http), \
                patch.object(adapter, "read_line", side_effect=private_input), patch("sys.stdout", out):
            self.assertEqual(adapter.main([], evidence_sink=evidence.append), 0)
        lines = [json.loads(line) for line in out.getvalue().splitlines()]
        self.assertEqual(len(lines), 19)
        self.assertTrue(all(set(line) == {"label", "repeat", "challenge"} for line in lines[:-1]))
        self.assertEqual(len(self.host.posts), 18)
        self.assertEqual(lines[-1]["recorded"], 18)
        self.assertNotIn("records", lines[-1])
        self.assertNotIn("lastscreenedat", out.getvalue())
        self.assertEqual(len(evidence), 18)
        self.assertNotIn("findings", out.getvalue())
        self.assertIs(lines[-1]["isolatedPublication"], False)
        self.assertNotIn("private comparison text", out.getvalue())
        self.assertNotIn("synthetic-read", out.getvalue())

    def test_private_input_pipe_has_no_prefetch_loss_and_honors_deadline(self):
        read_fd, write_fd = os.pipe()
        try:
            os.write(write_fd, b'first\nsecond\n')
            with os.fdopen(read_fd, "rb", buffering=0) as source, patch("sys.stdin", source):
                self.assertEqual(adapter.read_line(), b"first")
                self.assertEqual(adapter.read_line(time.monotonic() + 1), b"second")
                with self.assertRaisesRegex(runner.GateError, "owner_ack_deadline"):
                    adapter.read_line(time.monotonic() - 1)
        finally:
            os.close(write_fd)

    def test_report_capture_retains_decisions_findings_scopes_and_rounds_privately(self):
        value = self.host.make()
        value.prepare()
        original = value.http

        def result_with_evidence(*args):
            code, raw = original(*args)
            if args[0] == "POST":
                response = json.loads(raw)
                result = response["output"]["result"]
                result["findings"] = [{"id": "F1", "direction": "negative", "level": "medium",
                                       "statement": "Qualification not evidenced", "refs": ["R1", "M1"],
                                       "origin": "criteria", "reasoning": "hidden private chain"}]
                result["verdict"].update(deciding=["F1"], messages=[{
                    "Message": "Evidence gap; synthetic-read; contact@example.test", "Scope": "Detrimental",
                    "Level": "Medium", "arguments": {"private": "do not retain"}}])
                result["memory"] = [{"ref": "M1", "scope": "job", "node": 123, "cited": True}]
                result["memoryStatus"] = {"duplicates": 1, "job": {"ok": True, "admitted": 1},
                                          "sourceIdentity": {"job": 3, "customer": 4, "conflict": False}}
                result["uncovered"] = ["P2"]
                result["contractFailures"] = []
                result["arguments"] = {"raw": "input replay"}
                result["reasoning"] = "hidden private chain"
                raw = wire(response)
            return code, raw

        value.http = result_with_evidence
        value.run()
        self.assertEqual(len(value.evidence), 18)
        evidence = value.evidence[0]
        result = evidence["result"]
        self.assertEqual(result["findings"][0]["statement"], "Qualification not evidenced")
        self.assertEqual(result["findings"][0]["refs"], ["R1", "M1"])
        self.assertEqual(result["verdict"]["deciding"], ["F1"])
        self.assertEqual(result["memory"][0]["scope"], "job")
        self.assertEqual(result["rounds"]["log"][-1]["accepted"], 0)
        self.assertEqual(evidence["prodMessages"], ["private comparison text"])
        self.assertTrue(evidence["attemptMetrics"])
        rendered = runner.compact(evidence)
        for token in ("hidden private chain", "input replay", "synthetic-read", "contact@example.test", '"arguments"'):
            self.assertNotIn(token, rendered)
        self.assertNotIn("Qualification not evidenced", runner.compact(value.records))
        self.assertIs(evidence["isolatedPublication"], False)

    def test_unqualified_response_has_no_report_evidence_and_sink_failure_never_replays(self):
        value = self.host.make()
        value.prepare()
        self.host.mode = "invalid"
        with self.assertRaises(runner.GateError):
            value.run()
        self.assertEqual(value.evidence, [])
        host = Host()
        value = host.make()
        value.prepare()

        def unavailable_sink(evidence):
            raise OSError("private publication unavailable")

        value.evidence_sink = unavailable_sink
        with self.assertRaises(OSError):
            value.run()
        self.assertEqual(len(host.posts), 1)
        self.assertEqual(len(value.evidence), 1)
        self.assertEqual(len(value.records), 1)
        self.assertIs(value.evidence[0]["isolatedPublication"], False)
        with self.assertRaisesRegex(runner.GateError, "campaign_state"):
            value.run()
        self.assertEqual(len(host.posts), 1)

    def test_cli_campaign_without_private_evidence_sink_stops_before_http(self):
        with patch.object(adapter, "read_line", return_value=wire(self.host.config)), \
                patch.object(adapter, "HTTP") as http, patch("sys.stdout", io.StringIO()) as out:
            self.assertEqual(adapter.main([]), 1)
        self.assertFalse(http.called)
        self.assertTrue(json.loads(out.getvalue())["stopped"])


if __name__ == "__main__":
    unittest.main()

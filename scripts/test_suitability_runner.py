import copy
import hashlib
import json
import tempfile
import unittest
from pathlib import Path

import suitability_runner as runner


def qualification():
    return {"checks": dict.fromkeys(runner.CHECKS, True), "processId": 1123,
            "revisions": {key: "a" * (40 if key == "engine" else 64) for key in runner.REVISIONS}, "numCtx": 131072,
            "exactOldInputs": False, "isolatedPublication": False}


def bundle():
    return {"guardTokens": ["Ada Example", "Ada", "Example", "987654321", "Synthetic Street 10"],
            "jobRef": {"jobNode": 17, "customerNode": 7, "title": "Fictional role",
                       "occupation": "testing", "customer": "Synthetic employer"},
            "exclude": [123, 124], "prod": {"verdict": 3, "lastscreenedat": "2026-12-01T10:00:00Z"},
            "source": {"today": "2026-12-10", "applicationMatchesJob": True,
                       "job": {"title": "Fictional role", "language": "de", "description": "Synthetic only",
                               "facts": ["Ada Example has record 987654321"],
                               "location": {"country": "DE", "state": "Test", "city": "Fiction"},
                               "coordinates": [0, 0.02], "street": "Synthetic Street 10"},
                       "target": {"required": [{"category": "skills", "text": "Test design"}],
                                  "beneficial": [{"category": "skills", "text": "Review"}],
                                  "feedback": [{"category": "skills", "text": "Scope-qualified feedback"}],
                                  "remote": False, "careerjumpers": True},
                       "applicant": {"coordinates": [0, 0], "firstName": "Ada",
                                     "entries": [{"category": "skills", "text": "Visible testing"},
                                                 {"category": "skills", "text": "Hidden testing", "hidden": True}],
                                     "scalars": [{"category": "commute", "text": "40 km"},
                                                 {"category": "shift", "text": "false"}]},
                       "form": [{"label": "Full name", "value": "Ada Example"},
                                {"label": "Nationality", "value": "Fiction"},
                                {"label": "Test experience", "value": "Ada: 2 years; ada@example.test; +49 123 456789"}]}}


def response(stop="nothing_new", accepted=None):
    return {"process": {"hash": "a" * 64}, "status": "completed",
            "output": {"result": {"status": "completed", "earlyVerdict": {"verdict": 2}, "verdict": {"verdict": 3},
                                  "rounds": {"stop": stop, "log": [
                                      {"accepted": n, "examinedCovers": True}
                                      for n in (accepted if accepted is not None else [2, 1, 1, 1, 0])]},
                                  "findings": [{"statement": "Ada Example secret reasoning", "refs": ["P1"]}]}},
            "trace": [{"kind": "judgement", "key": "criteria", "outcome": "completed",
                       "usage": {"inTokens": 20, "outTokens": 30}, "reasoning": "never serialize",
                       "attempts": [{"outcome": "no_answer", "thinking": "xhigh", "temperature": 0,
                                     "reasoningBytes": 100, "usage": {"inTokens": 10, "outTokens": 20},
                                     "finishReason": "stop", "reasoning": "private"},
                                    {"outcome": "completed", "thinking": "medium", "temperature": 0,
                                     "reasoningBytes": 50, "usage": {"inTokens": 10, "outTokens": 10},
                                     "finishReason": "stop"}]}]}


class FakeHost:
    def __init__(self):
        self.calls = []
        self.reads = []
        self.failures = 0
        self.token_present = True

    def qualify(self):
        if not self.token_present:
            raise runner.GateError("authorization_missing")
        return qualification()

    def case_map(self, manifest):
        return {row["fixtureLabel"]: row for row in manifest["cases"]}

    def health(self):
        return True

    def read_case(self, private_case, read_prod):
        self.reads.append(private_case["label"])
        read_prod("/v1/database/job?id=1")
        value = bundle()
        value["source"]["applicationMatchesJob"] = private_case["label"].startswith("X")
        return value

    def read_prod(self, private_case, read_prod):
        read_prod("/v1/database/applicantsuitability?applicantid=987654321&jobid=1")
        return bundle()["prod"]

    def request(self, service, method, path, body, headers):
        if not self.token_present:
            raise runner.GateError("authorization_missing")
        self.calls.append((service, method, path, copy.deepcopy(body), headers))
        if service == "prod":
            return 200, {"columns": ["id"], "data": [[1]]}
        if self.failures:
            self.failures -= 1
            value = response()
            value.update(status="failed", output={}, error={"code": "no_answer", "message": "private"})
            return 422, value
        return 200, response()


class SuitabilityRunnerTests(unittest.TestCase):
    def test_exact_manifest_bytes_and_private_row_normalization(self):
        manifest = {"cases": [{"fixtureLabel": label, "privateId": 987654321} for label in runner.LABELS],
                    "seed": 20261209, "spread_rule": "fixture", "contradiction_stats": {}}
        raw = json.dumps(manifest).encode()
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "synthetic.json"
            path.write_bytes(raw)
            cases = runner.load_manifest(path, FakeHost().case_map, hashlib.sha256(raw).hexdigest())
            self.assertEqual(list(cases), runner.LABELS)
            with self.assertRaisesRegex(runner.GateError, "manifest_hash"):
                runner.load_manifest(path, FakeHost().case_map)
            with self.assertRaisesRegex(runner.GateError, "manifest_labels"):
                runner.load_manifest(path, lambda _: {"C01": {}}, hashlib.sha256(raw).hexdigest())

    def test_runtime_qualification_and_missing_auth_fail_closed(self):
        host = FakeHost()
        self.assertEqual(runner.qualify(host)["numCtx"], 131072)
        for field in ("n2", "n3", "projection", "hostRoute"):
            evidence = qualification()
            evidence["checks"][field] = False
            host.qualify = lambda: evidence
            with self.assertRaisesRegex(runner.GateError, "qualification_checks"):
                runner.qualify(host)
        host = FakeHost()
        host.token_present = False
        with self.assertRaisesRegex(runner.GateError, "authorization_missing"):
            runner.qualify(host)
        self.assertEqual(host.calls, [])

    def test_prod_reads_have_narrow_get_route_and_bounded_headers(self):
        host = FakeHost()
        read = runner.prod_reader(host)
        read("/v1/database/job?id=1", 2)
        self.assertEqual(host.calls[-1][:3], ("prod", "GET", "/v1/database/job?id=1"))
        self.assertEqual(host.calls[-1][4], {"X-LIMIT": "2"})
        for path in ("https://evil.test/v1/database/job", "/api/v1/database/job", "/v1/database",
                     "/v1/database/job/../applicant", "/v1/ats/applications/history?Query=1",
                     "/api/chat", "//evil.test/v1/database/job", "/v1/database/job#fragment"):
            with self.assertRaises(runner.GateError):
                read(path)
        with self.assertRaises(runner.GateError):
            read("/v1/database/applicant", 13)
        self.assertEqual(len(host.calls), 1)

    def test_projection_expands_requirements_hidden_scalar_and_own_form(self):
        value = runner.build_arguments(bundle(), {"label": "X01"})
        case = value["case"]
        self.assertEqual(case["distance"], 2)
        self.assertEqual([r["ref"] for r in case["job"]["requirements"]], [f"R{i}" for i in range(6)])
        self.assertEqual(len(case["applicant"]["entries"]), 5)
        self.assertIn("Hidden testing", runner.compact(case))
        self.assertIn('"text":"false"', runner.compact(case))
        self.assertEqual(value["exclude"], [123, 124])
        self.assertEqual(value["caseRefs"], [f"R{i}" for i in range(6)] + [f"P{i}" for i in range(1, 6)])
        for token in ("Ada", "Example", "987654321", "Synthetic Street", "ada@example.test", "+49", "Nationality"):
            self.assertNotIn(token, runner.compact(value))
        other = bundle()
        other["source"]["applicationMatchesJob"] = False
        projected = runner.build_arguments(other, {"label": "C01"})
        self.assertFalse(any(e["source"] == "Form" for e in projected["case"]["applicant"]["entries"]))
        with self.assertRaisesRegex(runner.GateError, "spread_application_deviation"):
            runner.build_arguments(bundle(), {"label": "C01"})

    def test_projection_rejects_bad_coordinates_and_ambiguous_anchors(self):
        for origin in ([91, 0], [0, float("nan")], [0], [True, 1]):
            with self.assertRaises(runner.GateError):
                runner.distance_km(origin, [0, 0])
        value = bundle()
        value["jobRef"]["jobNode"] = 0
        with self.assertRaisesRegex(runner.GateError, "anchor_ids"):
            runner.build_arguments(value, {"label": "X01"})
        value["jobRef"]["jobNode"] = None
        self.assertIsNone(runner.build_arguments(value, {"label": "X01"})["jobRef"]["jobNode"])

    def test_records_are_allowlisted_and_keep_attempt_metrics_only(self):
        value = response()
        value["trace"][0]["attempts"][0]["finishReason"] = "Ada Example leaked value"
        value["trace"][0]["attempts"][0]["usage"]["raw"] = "secret"
        record = runner.make_record("C01", 1, 200, value, bundle()["prod"], qualification(), 100)
        rendered = runner.compact(record)
        for token in ("Ada", "Example", "private", "reasoning\"", "secret", "statement"):
            self.assertNotIn(token, rendered)
        self.assertEqual(record["newCounts"], [2, 1, 1, 1, 0])
        self.assertTrue(record["converged"])
        self.assertEqual(record["attemptMetrics"][0]["attempts"][0]["reasoningBytes"], 100)
        self.assertEqual(record["attemptMetrics"][0]["attempts"][1]["thinking"], "medium")
        self.assertEqual(record["attemptMetrics"][0]["total"]["usage"], {"inTokens": 20, "outTokens": 30})

    def test_zero_new_requires_valid_coverage_and_no_budget_exhaustion(self):
        for counts, covers in (([1], True), ([0], False), ([], True)):
            value = response(accepted=counts)
            if value["output"]["result"]["rounds"]["log"]:
                value["output"]["result"]["rounds"]["log"][-1]["examinedCovers"] = covers
            with self.assertRaisesRegex(runner.GateError, "false_convergence"):
                runner.make_record("C01", 1, 200, value, bundle()["prod"], qualification(), 1)
        value = response(stop="budget_exhausted", accepted=[3, 2, 1, 1])
        value["output"]["result"]["status"] = "incomplete"
        record = runner.make_record("C01", 1, 200, value, bundle()["prod"], qualification(), 1)
        self.assertFalse(record["converged"])
        self.assertFalse(record["uncertainty"]["semanticFixedPointProven"])

    def test_graph_contract_failure_and_limit_remain_incomplete(self):
        value = response(stop="contract_failure", accepted=[0])
        result = value["output"]["result"]
        result["status"] = "incomplete"
        del result["rounds"]["log"][0]["examinedCovers"]
        record = runner.make_record("C01", 1, 200, value, bundle()["prod"], qualification(), 1)
        self.assertEqual(record["examinedCovers"], [None])
        self.assertFalse(record["converged"])
        value["output"]["result"] = {"status": "incomplete", "stop": "budget_exhausted",
                                     "transport": {"profile": "must not serialize"}}
        record = runner.make_record("C01", 1, 200, value, bundle()["prod"], qualification(), 1)
        self.assertEqual(record["stop"], "budget_exhausted")
        self.assertIsNone(record["final"])
        self.assertNotIn("profile", runner.compact(record))

    def test_cf1_unqualified_responses_pause_after_one_submission(self):
        for mode in ("http500", "missing_result", "unknown_error", "inconsistent_stop"):
            with self.subTest(mode=mode):
                host = FakeHost()
                request = host.request
                observed = []

                def perturb(*args):
                    code, value = request(*args)
                    if args[0] == "processor":
                        if mode == "http500":
                            code = 500
                        elif mode == "missing_result":
                            value["output"] = {}
                        elif mode == "unknown_error":
                            code = 422
                            value.update(status="failed", output={}, error={"code": "foreign_schema"})
                        else:
                            value["output"]["result"]["rounds"]["stop"] = "budget_exhausted"
                        observed.append((code, copy.deepcopy(value)))
                    return code, value

                host.request = perturb
                records = []
                stopped = False
                try:
                    runner.run_campaign(host, dict.fromkeys(runner.LABELS, {}), qualification(), records.append)
                except runner.GateError:
                    stopped = True
                self.assertTrue(observed)
                if mode == "http500":
                    self.assertEqual(observed[0][0], 500)
                elif mode == "missing_result":
                    self.assertEqual(observed[0][1]["output"], {})
                elif mode == "unknown_error":
                    self.assertEqual(observed[0][1]["error"]["code"], "foreign_schema")
                else:
                    self.assertEqual(observed[0][1]["output"]["result"]["rounds"]["stop"], "budget_exhausted")
                self.assertEqual(len([c for c in host.calls if c[1] == "POST"]), 1)
                self.assertTrue(stopped)
                self.assertEqual(records, [])
                self.assertEqual(runner.summarize(records)["groups"]["spread"]["pairedN"], 0)

    def test_response_gate_rejects_neighbouring_schema_and_status_inconsistencies(self):
        changes = [
            (201, response()), (422, response()), (True, response()),
            (200, []), (200, dict(response(), output=None)),
            (200, dict(response(), process=[])),
            (200, dict(response(), error={"code": "no_answer"})),
            (200, dict(response(), error={})),
            (200, dict(response(), error="private unknown error")),
        ]
        for field, value in (("status", "foreign"), ("status", None),
                             ("rounds", []), ("rounds", {"stop": "nothing_new", "log": {}}),
                             ("rounds", {"stop": "nothing_new", "log": [None]})):
            reply = response()
            reply["output"]["result"][field] = value
            changes.append((200, reply))
        reply = response()
        reply["output"]["result"]["stop"] = "budget_exhausted"
        changes.append((200, reply))
        for code, reply in changes:
            with self.subTest(code=code, reply=reply):
                with self.assertRaises(runner.GateError):
                    runner.make_record("C01", 1, code, reply, bundle()["prod"], qualification(), 1)

    def test_qualified_failures_keep_separate_records_without_retries_or_agreement(self):
        for code in ("no_answer", "visit_limit", "judgement_limit", "dispatch_limit"):
            with self.subTest(code=code):
                value = response()
                value.update(status="failed", error={"code": code, "message": "private"})
                del value["output"]
                record = runner.make_record("C01", 1, 422, value, bundle()["prod"], qualification(), 1)
                self.assertEqual(record["error"], code)
                self.assertEqual(record["status"], "failed")
                self.assertIsNone(record["final"])
                self.assertFalse(record["converged"])
                self.assertEqual(runner.summarize([record])["groups"]["spread"]["pairedN"], 0)
                for bad_code in (200, 400, 500):
                    with self.assertRaises(runner.GateError):
                        runner.make_record("C01", 1, bad_code, value, bundle()["prod"], qualification(), 1)
                value["output"] = response()["output"]
                with self.assertRaises(runner.GateError):
                    runner.make_record("C01", 1, 422, value, bundle()["prod"], qualification(), 1)
        value = response(stop="budget_exhausted", accepted=[2])
        value["output"]["result"]["status"] = "incomplete"
        value.update(status="failed", error={"code": "visit_limit"})
        record = runner.make_record("C01", 1, 422, value, bundle()["prod"], qualification(), 1)
        self.assertEqual((record["error"], record["stop"], record["final"]), ("visit_limit", "budget_exhausted", 3))
        value = response()
        value["output"]["result"].update(status="contract_failure", verdict=None)
        record = runner.make_record("C01", 1, 200, value, bundle()["prod"], qualification(), 1)
        self.assertEqual(record["resultStatus"], "contract_failure")
        self.assertFalse(record["converged"])

    def test_summary_excludes_unqualified_completed_records_and_repeats(self):
        original = runner.make_record("C08", 1, 200, response(), bundle()["prod"], qualification(), 1)
        for patch in ({"httpStatus": 500}, {"error": "no_answer"}, {"stop": "budget_exhausted"},
                      {"converged": False}, {"newCounts": [2]}, {"examinedCovers": [False]}):
            with self.subTest(patch=patch):
                bad = dict(original, **patch)
                summary = runner.summarize([bad, dict(original, repeat=2)])
                self.assertEqual(summary["groups"]["spread"]["recorded"], 1)
                self.assertEqual(summary["groups"]["spread"]["pairedN"], 0)
                self.assertEqual(summary["repeats"]["C08"], {"pairedN": 0, "finalEqual": None})

    def test_failed_error_and_graph_result_must_agree(self):
        for error, stop, result_status in (("no_answer", "budget_exhausted", "incomplete"),
                                           ("visit_limit", "contract_failure", "incomplete"),
                                           ("visit_limit", "budget_exhausted", "contract_failure"),
                                           ("nothing_new", "budget_exhausted", "incomplete")):
            with self.subTest(error=error, stop=stop, result_status=result_status):
                value = response(stop=stop, accepted=[1])
                value.update(status="failed", error={"code": error})
                value["output"]["result"]["status"] = result_status
                with self.assertRaises(runner.GateError):
                    runner.make_record("C01", 1, 422, value, bundle()["prod"], qualification(), 1)

    def test_incomplete_campaign_records_provisional_verdicts_but_no_comparisons(self):
        host = FakeHost()
        request = host.request

        def incomplete(*args):
            code, value = request(*args)
            if args[0] == "processor":
                result = value["output"]["result"]
                result["status"] = "incomplete"
                result["rounds"].update(stop="budget_exhausted", log=[{"accepted": 2, "examinedCovers": True}])
            return code, value

        host.request = incomplete
        records = []
        runner.run_campaign(host, dict.fromkeys(runner.LABELS, {}), qualification(), records.append)
        self.assertEqual(len([c for c in host.calls if c[1] == "POST"]), 18)
        self.assertEqual(len(records), 18)
        self.assertTrue(all(r["resultStatus"] == "incomplete" and r["final"] == 3 for r in records))
        summary = runner.summarize(records)
        self.assertTrue(all(g["pairedN"] == 0 for g in summary["groups"].values()))
        self.assertTrue(all(g["pairedN"] == 0 for g in summary["repeats"].values()))

    def test_qualified_engine_failure_streak_resets_after_success(self):
        host = FakeHost()
        request = host.request
        posts = 0

        def sometimes_fails(*args):
            nonlocal posts
            code, value = request(*args)
            if args[0] == "processor":
                posts += 1
                if posts in (1, 2, 4, 5):
                    value.update(status="failed", error={"code": "no_answer"}, output={})
                    code = 422
            return code, value

        host.request = sometimes_fails
        records = []
        runner.run_campaign(host, dict.fromkeys(runner.LABELS, {}), qualification(), records.append)
        self.assertEqual(posts, 18)
        self.assertEqual([r["case"] for r in records if r["status"] == "failed"], ["C01", "C02", "C04", "C05"])
        self.assertEqual(runner.summarize(records)["groups"]["spread"]["pairedN"], 6)

    def test_serial_originals_then_two_repeats_reuse_frozen_projection(self):
        host = FakeHost()
        records = []
        runner.run_campaign(host, dict.fromkeys(runner.LABELS, {}), qualification(), records.append)
        posts = [c for c in host.calls if c[1] == "POST"]
        self.assertEqual(host.reads, runner.LABELS)
        self.assertEqual(len(posts), 18)
        self.assertEqual([(r["case"], r["repeat"]) for r in records], runner.SCHEDULE)
        self.assertEqual(posts[7][3], posts[16][3])
        self.assertEqual(posts[8][3], posts[17][3])
        self.assertEqual(records[7]["inputSha256"], records[16]["inputSha256"])
        summary = runner.summarize(records)
        self.assertEqual(summary["groups"]["spread"]["pairedN"], 10)
        self.assertEqual(summary["groups"]["contradiction"]["exact"], 6)
        self.assertEqual(summary["repeats"]["C08"], {"pairedN": 1, "finalEqual": True})

    def test_engine_failure_is_recorded_once_and_three_failures_stop(self):
        host = FakeHost()
        host.failures = 3
        records = []
        with self.assertRaisesRegex(runner.GateError, "consecutive_engine_failures"):
            runner.run_campaign(host, dict.fromkeys(runner.LABELS, {}), qualification(), records.append)
        self.assertEqual([r["case"] for r in records], ["C01", "C02", "C03"])
        self.assertEqual(len([c for c in host.calls if c[1] == "POST"]), 3)
        self.assertTrue(all(r["status"] == "failed" and r["error"] == "no_answer" for r in records))
        self.assertEqual(runner.summarize(records)["groups"]["spread"]["pairedN"], 0)

    def test_changed_prod_or_health_pauses_before_any_run(self):
        for mode in ("health", "prod"):
            host = FakeHost()
            if mode == "health":
                host.health = lambda: False
            else:
                host.read_prod = lambda *_: {"verdict": 1, "lastscreenedat": None}
            with self.assertRaises(runner.GateError):
                runner.run_campaign(host, dict.fromkeys(runner.LABELS, {}), qualification(), lambda _: None)
            self.assertEqual([c for c in host.calls if c[1] == "POST"], [])


if __name__ == "__main__":
    unittest.main()

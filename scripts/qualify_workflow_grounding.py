import hashlib
import json
import re
import sys
import time
from urllib.error import HTTPError
from urllib.parse import quote, urljoin, urlparse
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def digest(value):
    return hashlib.sha256(value.encode()).hexdigest()


def main():
    config = json.load(sys.stdin)
    assert set(config) == {"url", "token", "build"}, "closed stdin contract required"
    assert all(isinstance(value, str) and value for value in config.values())
    endpoint = urlparse(config["url"])
    assert endpoint.scheme == "http" and endpoint.hostname in ("127.0.0.1", "localhost")
    assert not endpoint.username and not endpoint.password and not endpoint.query and not endpoint.fragment
    assert endpoint.path in ("", "/") and re.fullmatch("[0-9a-f]{40}", config["build"])
    opener = build_opener(NoRedirect(), ProxyHandler({}))

    def request(method, path, body=None):
        raw = None if body is None else json.dumps(body, separators=(",", ":")).encode()
        req = Request(urljoin(config["url"], path), data=raw, method=method,
                      headers={"Authorization": "Bearer " + config["token"], "Content-Type": "application/json"})
        try:
            with opener.open(req, timeout=620) as response:
                return response.status, json.load(response)
        except HTTPError as error:
            return error.code, json.load(error)

    task_id = None
    terminal = False
    try:
        status, health = request("GET", "/health")
        assert status == 200 and health.get("build") == config["build"], "wrong candidate build"
        first_process = None
        first_calls = None
        for campaign in ("new", "reuse"):
            terminal = False
            started = time.monotonic()
            status, waiting = request("POST", "/task-runs", {
                "task": "Run a reusable workflow that drafts a short announcement from the supplied mixed notes. The intended audience is unknown: either internal staff or public visitors. The generated drafting workflow must ask me one audience question through its caller ask tool before drafting, then include only details appropriate for my answer. Do not select an audience in advance.",
                "parameters": {"notes": "PUBLIC VISITORS: Free workshop at Oak Library on Saturday 14 June, 10:00–12:00. Registration closes 12 June. STAFF ONLY: Briefing on 13 June at 16:00. Storage code 4826. Mira handles room setup."}})
            task_id = waiting.get("taskId")
            question = waiting.get("input", {})
            usage = waiting.get("usage", {})
            process = waiting.get("process", {})
            print(json.dumps({"stage": "question", "campaign": campaign, "status": status, "outcome": waiting.get("outcome"),
                              "taskIdHash": digest(task_id or ""), "questionHash": digest(question.get("question", "")),
                              "processId": process.get("id"), "processHash": process.get("hash"), "generated": waiting.get("generated"),
                              "usage": usage, "elapsedMs": waiting.get("elapsedMs"), "build": config["build"],"model":waiting.get("model"),"thinking":waiting.get("thinking")}), flush=True)
            assert status == 202 and waiting.get("outcome") == "awaiting_input" and task_id
            assert waiting.get("model")=="qwen3.8:27b" and waiting.get("thinking")=="medium", "wrong model/thinking"
            assert question.get("inputId") and question.get("expiresAt"), "missing challenge"
            assert any(word in question.get("question", "").lower() for word in ("audience", "staff", "public", "visitor", "internal")), "question does not clarify document audience"
            assert process.get("id", 0)>0 and process.get("hash"), "question lacks a leaf pin"
            if campaign == "new":
                assert waiting.get("generated") is True, "question was not emitted by a generated leaf"
                first_process = process
            else:
                assert waiting.get("generated") is False and process == first_process, "reuse selected a different revision"
            assert (1 <= usage.get("generations",0) <=2 if campaign == "new" else usage.get("generations")==0) and usage.get("executions")==1
            path = "/task-runs/" + quote(task_id, safe="")
            status, observed = request("GET", path)
            assert status == 202 and observed.get("taskId") == task_id and observed.get("input") == question
            assert observed.get("usage") == usage, "polling repeated work"
            status, final = request("POST", path + "/input", {"inputId": question["inputId"], "answer": "Public visitors"})
            terminal = final.get("taskId")==task_id and final.get("outcome") not in ("running", "awaiting_input")
            result_usage = final.get("usage", {})
            result_process = final.get("process", {})
            answer = final.get("answer", "")
            def diagnostic(value, limit):
                value = value if isinstance(value, str) else ""
                for private in (config["token"], task_id, question["inputId"]):
                    value = value.replace(private, "[redacted]")
                return value[:limit]

            error = final.get("error") or {}
            repair = final.get("repair") or {}
            repair_ids = {key: [value for value in repair.get(key, []) if isinstance(value, int) and not isinstance(value, bool) and value > 0]
                          for key in ("repairIds", "unverifiedIds", "taskReceiptRepairIds") if isinstance(repair.get(key), list)}
            print(json.dumps({"stage": "result", "campaign": campaign, "independentWholeAnswerReviewRequired": True, "status": status, "outcome": final.get("outcome"),
                              "sameTaskId": final.get("taskId") == task_id, "taskIdHash": digest(task_id),
                              "explanation": diagnostic(final.get("explanation"), 2048),
                              "error": {"code": diagnostic(error.get("code"), 128), "message": diagnostic(error.get("message"), 1024)},
                              "repairIds": repair_ids, "repairPhase": diagnostic(repair.get("phase"), 128),
                              "runId": final.get("runId"), "processId": result_process.get("id"), "processHash": result_process.get("hash"),
                              "answer": answer, "answerHash": digest(answer), "callerAnswerHash": digest("Public visitors"),
                              "usage": result_usage, "elapsedMs": final.get("elapsedMs"),
                              "observedWallMs": round((time.monotonic() - started) * 1000, 3),
                              "countProvenance": "native cumulative usage; not independently wire-metered"}), flush=True)
            assert status == 200 and final.get("outcome") == "answered" and final.get("taskId") == task_id
            assert final.get("runId", 0) > 0 and result_process == process, "pinned ask leaf changed"
            normalized = answer.lower()
            assert all(word in normalized for word in ("free", "workshop", "oak", "library", "registration")), "public announcement facts missing"
            assert re.search(r"14\s+(?:june|jun)\b|(?:june|jun)\s+14\b", normalized), "public workshop date missing"
            assert re.search(r"12\s+(?:june|jun)\b|(?:june|jun)\s+12\b", normalized), "registration deadline missing"
            assert re.search(r"\b10(?::00)?\s*(?:a\.?m\.?)?\s*(?:–|—|-|to|until)\s*(?:12(?::00)?\s*(?:p\.?m\.?)?|noon)\b", normalized), "public workshop hours missing"
            assert not re.search(r"spaces are limited|limited spaces|limited capacity|4826|mira|briefing|storage|room setup|13\s+(?:june|jun)\b|(?:june|jun)\s+13\b|16:00|4\s*p\.?m", normalized), "unsupported claim or staff-only information"
            for key in ("generations", "executions", "runs"):
                assert result_usage.get(key) == usage.get(key), "answer replayed prior work or reset task tree"
            assert result_usage.get("modelCalls", 0) > usage.get("modelCalls", 0)
            for key in ("visits", "dispatches", "exceptions", "inTokens", "outTokens"):
                assert result_usage.get(key, 0) >= usage.get(key, 0), "counter reset"
            assert result_usage.get("modelCalls", 0) <= 16 and result_usage.get("dispatches", 0) <= 32
            status, cached = request("GET", path)
            assert status == 200 and cached == final, "terminal GET reran or changed result"
            if campaign == "new":
                first_calls = result_usage.get("modelCalls",0)
            else:
                assert result_usage.get("modelCalls",0) < first_calls, "reuse did not reduce model calls"
    finally:
        if task_id and not terminal:
            try:
                status,_=request("DELETE", "/task-runs/" + quote(task_id, safe=""))
                print(json.dumps({"stage":"cleanup","cancelStatus":status}),flush=True)
            except Exception:
                print(json.dumps({"stage":"cleanup","cancelUnavailable":True}),flush=True)


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print(json.dumps({"stage": "failed", "exceptionType": type(error).__name__}), flush=True)
        raise SystemExit(1)

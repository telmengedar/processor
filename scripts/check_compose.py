"""Check packaging contracts without starting services or printing resolved configuration."""

import ast
import json
import os
from pathlib import Path
import re
import subprocess


ROOT = Path(__file__).resolve().parents[1]
STOP_MARGIN_S = 5
CLIENT_ENV = {key: os.environ[key] for key in (
    "PATH", "DOCKER_CONFIG", "DOCKER_HOST", "BUILDX_CONFIG"
) if key in os.environ}


def config(extra=(), overrides=None):
    command = ["docker", "compose", "--project-directory", str(ROOT),
               "--env-file", os.devnull, "-p", "processor-packaging-check", "-f", str(ROOT / "compose.yaml")]
    for file in extra:
        command.extend(["-f", str(ROOT / file)])
    result = subprocess.run(command + ["config", "--format", "json"],
                            env=CLIENT_ENV | (overrides or {}), capture_output=True, text=True)
    assert result.returncode == 0, "Compose configuration failed"
    return json.loads(result.stdout)["services"]


def mounts(service):
    return {entry["source"]: (entry["target"], entry.get("read_only", False))
            for entry in service.get("volumes", [])}


def duration(value):
    parts = re.findall(r"(\d+)(h|m|s)", value)
    assert "".join(number + unit for number, unit in parts) == value, "Unsupported duration syntax"
    return sum(int(number) * {"h": 3600, "m": 60, "s": 1}[unit] for number, unit in parts)


def literal_duration(source, name):
    match = re.search(r"\b" + name + r"\s*=\s*(\d+)\s*\*\s*time\.(Second|Minute|Hour)\b", source)
    assert match, "Review changed Go duration declaration: " + name
    return int(match[1]) * {"Second": 1, "Minute": 60, "Hour": 3600}[match[2]]


def arithmetic(node):
    if isinstance(node, ast.Constant) and type(node.value) is int:
        return node.value
    assert isinstance(node, ast.BinOp), "Review changed Go grace expression"
    left, right = arithmetic(node.left), arithmetic(node.right)
    if isinstance(node.op, ast.Add):
        return left + right
    assert isinstance(node.op, ast.Mult), "Review changed Go grace operator"
    return left * right


def minimum_grace():
    server = (ROOT / "internal/server/server.go").read_text()
    graph = (ROOT / "internal/divoid/client.go").read_text()
    expression = re.search(r"const MinShutdownGrace = ([^\n]+)", server).group(1)
    substitutions = {"RunBound": literal_duration(server, "RunBound"),
                     "divoid.DefaultTimeout": literal_duration(graph, "DefaultTimeout")}
    margin = re.search(r"const shutdownMargin = ([^\n]+)", server).group(1)
    expression = expression.replace("shutdownMargin", "(" + margin + ")")
    for name, value in substitutions.items():
        expression = expression.replace(name, str(value))
    return arithmetic(ast.parse(expression, mode="eval").body)


def shutdown_tail():
    server = (ROOT / "internal/server/server.go").read_text()
    command = (ROOT / "cmd/processor/main.go").read_text()
    return literal_duration(server, "shutdownSettle") + literal_duration(command, "runDrainBound")


def check_stop_period(service):
    grace = duration(service["environment"]["PROCESSOR_SHUTDOWN_GRACE"])
    assert duration(service["stop_grace_period"]) == grace + shutdown_tail() + STOP_MARGIN_S, \
        "Compose stop period must be the grace plus the time to settle and record cancelled runs"


def main():
    services = config()
    app = services["processor"]
    owner_source = "https://github.com/telmengedar/DiVoid.git#4a18b65b96f834a1031d2ae875493bd8b589c1a9"
    assert services["divoid"]["build"]["context"] == owner_source, "Unqualified default DiVoid source"
    assert services["divoid"]["entrypoint"] == ["/processor-runtime/processor"]
    assert services["divoid"]["command"] == ["setup", "divoid"]
    assert services["divoid"]["environment"]["Auth__Enabled"] == "true"
    ignore = (ROOT / ".dockerignore").read_text().splitlines()
    assert ".codex" in ignore and "scripts/*" in ignore
    assert "!scripts/package_workflow_runtime.py" in ignore
    phases = ("prepare", "graph-ready", "model-ready", "processor")
    assert len({services[name]["image"] for name in phases}) == 1, "Processor phases use different images"
    assert all(services[name]["build"]["args"]["PROCESSOR_BUILD"] == "local-compose" for name in phases)
    assert services["prepare"]["user"] == "0:0"
    assert all(services[name]["user"] == "65532:65532" for name in phases[1:])
    assert mounts(services["prepare"]) == {
        "processor-state": ("/var/lib/processor-setup", False),
        "database-secret": ("/var/lib/processor-setup-db", False),
        "divoid-state": ("/var/lib/processor-setup-divoid", False),
        "runtime-bin": ("/processor-runtime", False),
    }, "Prepare mount boundaries changed"
    assert mounts(services["graph-ready"]) == {"processor-state": ("/var/lib/processor-setup", False)}
    assert mounts(app) == {"processor-state": ("/var/lib/processor-setup", True),
                           "workspace": ("/data/workspace", False)}
    assert mounts(services["divoid"]) == {
        "database-secret": ("/var/lib/processor-setup-db", True),
        "divoid-state": ("/var/lib/processor-setup-divoid", False),
        "runtime-bin": ("/processor-runtime", True), "divoid-data": ("/data", False),
    }, "DiVoid mount boundaries changed"
    assert mounts(services["database"]) == {
        "database-secret": ("/run/processor-database", True),
        "database-data": ("/var/lib/postgresql/data", False),
    }
    assert services["database"]["user"] == "0:0" and services["database"].get("entrypoint") is None
    assert services["database"]["environment"]["POSTGRES_PASSWORD_FILE"] == "/run/processor-database/db-password"
    assert "POSTGRES_PASSWORD" not in services["database"]["environment"]
    for name, service in services.items():
        assert not service.get("container_name") and not service.get("privileged")
        assert not service.get("devices") and not service.get("gpus") and not service.get("network_mode")
        assert all(mount["type"] == "volume" for mount in service.get("volumes", []))
        assert not service.get("ports") or name == "processor"
    assert len(app["ports"]) == 1 and app["ports"][0]["host_ip"] == "127.0.0.1"
    for name in ("processor", "model-ready"):
        env = services[name]["environment"]
        assert all(env.get(key) is None for key in ("PROCESSOR_MODEL_KEY", "PROCESSOR_MODEL_KEY_FILE",
                                                   "PROCESSOR_MODEL_URL", "PROCESSOR_MODEL_ID", "PROCESSOR_MODEL_PROTOCOL"))
    check_stop_period(app)
    assert duration(app["environment"]["PROCESSOR_SHUTDOWN_GRACE"]) >= minimum_grace(), \
        "Compose configures less than server.MinShutdownGrace"
    assert services["divoid"]["healthcheck"]["test"] == ["CMD", "/processor-runtime/processor", "setup", "divoid-health"]
    assert duration(app["healthcheck"]["timeout"]) > 10
    external = config(("compose.external-db.yaml", "compose.external-model.yaml"), {
        "Database__Host": "external-db.example", "Database__Instance": "external_fixture",
        "PROCESSOR_MODEL_URL": "http://fake-model:9000/v1", "PROCESSOR_MODEL_ID": "fixture",
        "PROCESSOR_SHUTDOWN_GRACE": "20m", "PROCESSOR_BUILD": "a" * 40,
        "PROCESSOR_PORT": "18080",
    })
    assert "database" not in external and "ollama" not in external
    assert set(external["divoid"]["depends_on"]) == {"prepare"}
    assert not external["model-ready"].get("depends_on")
    assert external["divoid"]["environment"]["Database__Host"] == "external-db.example"
    for name in ("processor", "model-ready"):
        assert external[name]["environment"]["PROCESSOR_MODEL_ID"] == "fixture"
        assert external[name]["environment"].get("PROCESSOR_MODEL_KEY") is None
    check_stop_period(external["processor"])
    assert external["processor"]["environment"]["PROCESSOR_SHUTDOWN_GRACE"] == "20m"
    assert external["processor"]["environment"]["PROCESSOR_SETUP_ORIGIN"] == "http://localhost:18080"
    assert external["processor"]["build"]["args"]["PROCESSOR_BUILD"] == "a" * 40
    empty = config(overrides={"PROCESSOR_MODEL_KEY": "", "Database__Host": ""})
    assert empty["processor"]["environment"]["PROCESSOR_MODEL_KEY"] == ""
    assert empty["divoid"]["environment"]["Database__Host"] == ""
    print("Compose packaging contracts: PASS (default, external services, explicit-empty preservation, Go minimum grace, stop period past the drain, qualified DiVoid pin, directory context)")


if __name__ == "__main__":
    main()

# Processor

Processor is a Go HTTP service that runs a small, explicit task context against a model and a
[DiVoid](https://github.com/telmengedar/DiVoid) graph: memory-backed turns, and graph workflows whose
steps, prompts, tools and transitions are published as graph nodes. The direction is in `VISION.md`.

All technical documentation lives in DiVoid. Start at the project node **#10422**.

## Prerequisites

- Go 1.27 or later.
- For a running service: a DiVoid graph with an API key, and a model endpoint (OpenAI-compatible or Ollama).
- For the integration tests and the scripts: Python 3.
- For containers: Docker with BuildKit; the Compose setup needs Compose 2.24.4 and Buildx 0.17 or newer.

## Build

```sh
go build ./...
```

## Run

Required configuration, read from the environment at startup:

| Variable | Meaning |
|---|---|
| `PROCESSOR_DIVOID_URL` | Graph origin, without a trailing `/api` |
| `PROCESSOR_DIVOID_KEY` | Graph API key |
| `PROCESSOR_MODEL_URL` | Base URL of the model endpoint |
| `PROCESSOR_MODEL_ID` | Model id |

`PROCESSOR_MODEL_PROTOCOL` is `openai-compat` (the default) or `ollama`. The full table is in DiVoid.

Some models refuse sampling parameters. With `"sampling":"none"` in `PROCESSOR_MODEL_OPENAI_PROFILE`, for
example `{"version":1,"sampling":"none"}`, no request to that model carries `temperature`, `top_p` or
`top_k`, whatever a step, a retry, a config or `PROCESSOR_MODEL_TEMPERATURE` and `PROCESSOR_MODEL_TOP_P`
say, and the run record shows no temperature or `top_p` as sent; a config's `temperature` stays listed
as what the config asked for. Frequency and presence penalties are not sampling parameters here and are
sent as before. `none` is the only value. A condense model takes the same member in
`PROCESSOR_CONDENSE_MODEL_OPENAI_PROFILE`.

Under a profile a reply with `finish_reason` `content_filter` is not retried and is reported as a refusal
by the model, `model_refused` on `/process-runs`.

`PROCESSOR_RUNS_ADDR` (optional, `host:port`, wildcard allowed) opens a further listener for callers on
other hosts. It serves only `POST /workflow/runs`, `GET /workflow/runs`, `GET /workflow/runs/{runId}` and
`DELETE /workflow/runs/{runId}`, each only with `Authorization: Bearer <workflow token>`; host name,
origin and cookies are not looked at.
It needs `PROCESSOR_WORKFLOW_TOKEN` and `PROCESSOR_WORKFLOW_ROOT`, and the service does not start when the
address cannot be bound. It speaks plain HTTP, so limit who can connect to it.

A run started over `POST /workflow/runs` does not end when its caller disconnects. From then on it has
1 hour, or less where `PROCESSOR_RUN_BOUND` leaves less. At most 8 runs go on without a caller; a caller
that leaves while they do has its run stopped. To stop a run, send `DELETE /workflow/runs/{runId}`:
hanging up no longer does. It answers 202 while the service is executing the run and otherwise with the
run's record. A stopped run ends with `process_cancelled`; what it has written stays written. Shutdown
waits for a run without a caller like for any other. `/process-runs` and `/runs` still end with their
caller.

With `PROCESSOR_WORKFLOW_ROOT` set, every run over `/workflow/runs` and `/process-runs` leaves a record in
the graph. Without `PROCESSOR_RUN_RETENTION` the records are kept. Set to a duration of at least `48h`,
such as `336h` (14 days), it makes the service delete, at start and then every hour, the records under
that root created longer ago, including those written before it was set; a run the service is still
executing or writing is kept, and a deleted record does not come back.
The sweep does not reach database backups, dumps, Processor's memory or stored model answers.

Python steps and Python tools run in a sandbox that needs the image's Python runtime and Linux with
seccomp filters on x86_64 or aarch64. `PROCESSOR_SCRIPT_SANDBOX` chooses the sandbox:

- `landlock` (the default when unset) needs a kernel with Landlock ABI 3 to 11. A script reads the Python
  library and its imports, no other file.
- `sealed` needs no Landlock. It loads a fixed list of computing and text modules (`MODULES` in
  `internal/process/script.py`) and then refuses every file operation. A script that imports a module
  outside the list fails with `script_module_unavailable`, naming the module; one that asks for a text
  encoding that is not loaded fails with `script_encoding_unavailable`, naming the encoding. Here one mechanism, the
  system call filter, guards both files and network.

The service never changes the mode by itself, and any other value is a start error. The mode is in the
start log, in `GET /health` as `sandbox` (`unavailable` when the check at start failed) and on every Python
phase of a run record and on each code tool in a task receipt. At start the service runs an empty script
in the sandbox. When that fails, it logs `python steps cannot run on this host` at error level with the reason and keeps serving.
From then on, creating a loop, publishing a revision or adopting a process that carries Python runs the
empty script again and is refused with `script_sandbox_unavailable` if it fails again, so one failure at
start does not last. A run that reaches Python on a host without the sandbox fails with the same code. A
run of `cmd/process-import` is not checked.

```sh
go run ./cmd/processor
```

The service listens on `127.0.0.1:8080`; check it with `curl http://127.0.0.1:8080/health`.

## Test

```sh
# unit lane, run by CI
go test ./...

# integration lane, run locally: adds the tests that start a process or take 5 s or more
go test -tags integration ./...
```

## Container

The Compose setup brings its own graph, database and local model. `docker compose down` keeps its
data; `docker compose down -v` deletes it.

```sh
docker compose up --build --wait
```

Then open `http://localhost:8080/ui/`.

To run the image alone, build it and pass the four required variables from your environment. The URLs
must be reachable from inside the container. After the drain grace, `PROCESSOR_SHUTDOWN_GRACE` (11m15s
unless set), the service still cancels the runs left and writes their records, so make the stop timeout
at least 25 s longer than the grace; Compose does that itself.

```sh
docker build --build-arg PROCESSOR_BUILD="$(git rev-parse HEAD)" -t processor .

docker run -d --name processor -p 127.0.0.1:8080:8080 --stop-timeout 700 \
  -e PROCESSOR_DIVOID_URL -e PROCESSOR_DIVOID_KEY \
  -e PROCESSOR_MODEL_URL -e PROCESSOR_MODEL_ID \
  processor
```

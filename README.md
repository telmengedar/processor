# Processor

Processor runs memory-backed turns and explicitly authored graph workflows against a DiVoid graph.
The original memory-harness direction is in `VISION.md`; current workflow contracts live in DiVoid.

## Portable setup

Processor integrates DiVoid's
replay-safe `ensure-key` CLI from public source pin
`465c9d4d8cc85351f965f300060ea42b3b7f4699` (DiVoid task **#42847**, Processor **#42843**).
The wrapper supplies the persisted application key through a private file and verifies the returned
principal receipt before starting DiVoid. Authentication stays enabled; the application principal
has read/write permissions. Never use `create-admin` as an automatic retry workaround.
Isolated Linux AMD64 qualification covers ordinary directory and public-source builds, real
PostgreSQL and DiVoid with local embeddings, and a supplied fake OpenAI endpoint. Browser authoring,
publication, explicit execution and durable record readback passed. Restart, full recreation and
stop/remove/start cycles preserved private identity, definitions and records; read-only projected
state also passed. These checks cover the application and packaging at `affceba942b49ebec12c5f81269ca7d9708bb9d0`.
Default Ollama/Qwen download, real generation and inference quality, ARM runtime and production
operation remain unverified.

Start the stack with:

```sh
docker compose up --build --wait
```

Then open `http://localhost:8080/ui/`. Setup mode establishes an HttpOnly, SameSite=Strict browser
session on the configured loopback origin, so the UI needs no token copy. Ordinary deployments keep
their existing Bearer authentication. Setup rejects foreign Host/Origin and cross-site writes; keep
the default loopback binding and use the exact configured origin.

Use Docker Engine with BuildKit, the Compose plugin **2.24.4 or newer**, and Buildx **0.17 or newer**;
Docker Desktop includes these client tools. The current qualification route is Compose5.8.1,
Buildx0.39.1 and Engine29.8 on Linux AMD64. Image indexes also list other architectures; their actual
server operation is not yet qualified. A remote engine builds/runs on its host: loopback ports and
named volumes belong to that host. Use an SSH tunnel to reach its loopback UI; do not broaden the
published address to reach a remote test instance.

The stack builds one Processor image for every Processor setup phase and the normal service, plus
DiVoid from immutable public source; PostgreSQL/pgvector and CPU Ollama use pinned public image
digests. No cloud account, paid model key, Docker socket or GPU is required. First boot needs network
access, build tools within the build images, and sufficient CPU, memory and disk for the images and
models. The managed `qwen3:0.6b` model downloads about523MB; DiVoid's local embedding assets add
about346MB. Both caches persist in named volumes. DiVoid's embedding download and readiness were
verified; the Qwen download remains unverified. Full-stack sizing and inference quality remain
unverified. Setup, health checks and opening the
UI never call chat/generate. Workflows run only when explicitly invoked; startup creates the workflow
root but publishes no sample workflow.

The default image stamp is the honest opaque label `local-compose`. For an immutable release, build
from a clean checkout of that exact commit with `PROCESSOR_BUILD=<full40-characterSHA>` in the
environment. Every phase then uses that same stamped Processor image. `PROCESSOR_BUILD` remains
required for a direct Dockerfile build.

| Environment input | Compose/setup behavior |
|---|---|
| `PROCESSOR_PORT` | Published loopback port, default8080; also selects the default browser origin's port. |
| `PROCESSOR_SETUP_ORIGIN` | Exact loopback browser origin, default `http://localhost:<PROCESSOR_PORT>`. |
| `PROCESSOR_MODEL_URL`, `PROCESSOR_MODEL_ID`, `PROCESSOR_MODEL_PROTOCOL` | All absent selects `http://ollama:11434`, `qwen3:0.6b`, native `ollama`. Supply URL and ID together for an external model; absent protocol then keeps ordinary `openai-compat` behavior. Explicit empty values are invalid. |
| `PROCESSOR_MODEL_KEY` / `PROCESSOR_MODEL_KEY_FILE` | Optional external provider credential. Keep both unset for the local default; never set an empty value. A file must be private, regular and mounted into its consumer. Value plus file is an error. |
| `PROCESSOR_SHUTDOWN_GRACE` | Sets both service drain grace and Compose stop grace. The configuration check compares its default against `server.MinShutdownGrace`; the server refuses a shorter configured value. |
| `PROCESSOR_SETUP_WAIT` | Bounded dependency-readiness wait, default10m, positive and at most1h. Only safe reads are retried; uncertain writes are not replayed. |
| `Database__Type`, `Database__Host`, `Database__Port`, `Database__Instance`, `Database__User` | Default `PostgreSQL`, `database`, `5432`, `processor`, `processor`; explicit values reach the DiVoid child. |
| `PROCESSOR_DIVOID_URL`, `PROCESSOR_DIVOID_KEY[_FILE]`, `PROCESSOR_WORKFLOW_TOKEN[_FILE]`, `PROCESSOR_WORKFLOW_ROOT` | Explicit effective runtime overrides. Graph identity/principal/root must validate; generated files are not rotated. A valid same-principal replacement key is allowed. |

The remaining model sampling/profile, condense-model and runtime budget inputs in the ordinary
configuration table are forwarded when set. Optional environment entries have no empty-string
defaults: an unset key remains unset in the container. Generated credentials never enter Compose
interpolation, container environment configuration or command arguments. Prefer the supported
`*_FILE` inputs with a private read-only mount for supplied secrets; do not print resolved Compose
configuration or container environments when supplied credentials are present. A custom mount or
an advanced operator deployment can use a small Compose override; setup does not interpret host
paths on a remote daemon as client files.

For an external PostgreSQL instance, set the native `Database__*` values and supply its password
through `PROCESSOR_SETUP_DB_PASSWORD_FILE` mounted privately into `prepare` (or the explicit
`Database__Password` environment input), then use:

```sh
docker compose -f compose.yaml -f compose.external-db.yaml up --build --wait
```

That override excludes the bundled database and removes its startup dependency. The selected
database still needs the ordinary DiVoid schema/pgvector prerequisites and matching private state;
this setup does not adopt arbitrary existing data. The override uses Compose `!override`, requiring
the declared minimum version. For an external model, set URL/ID and use
`-f compose.yaml -f compose.external-model.yaml`; this excludes local Ollama and its dependency.
The model-ready phase then skips local model download. Both overrides can be combined.

Setup uses three separate private volumes: `processor-state` holds the generated application
key/token/instance/root manifest, `database-secret` only the database password, and `divoid-state`
the pepper, copied application identity and upstream bootstrap receipt. Prepare runs as root to
initialise only those volumes and the read-only shared executable; graph preparation runs as65532
with only application state writable. Processor runs as65532 with application state read-only and
has no database password or pepper mount. PostgreSQL uses its original entrypoint to read its
read-only password file before dropping to PostgreSQL UID999; this first-start behavior passed
isolated qualification. DiVoid's root wrapper receives its own state, database secret and executable, and
cannot access the workflow token.

`docker compose down` stops the stack and keeps data, credentials and model caches. Recreate/up
must reuse the same identity/root. **`docker compose down -v` deletes the instance and its data**;
back up/restore all private state and database volumes together. Missing or mismatched state fails
closed with a nonsecret error; setup never silently resets the database or issues a new principal.

GKE and other orchestrators reuse the same image and noninteractive modes: `setup prepare`,
`setup divoid-init`, `setup graph` and optional managed `setup model-ready` are one-shot init/Job
phases; `setup divoid` and `setup serve` are server wrappers. External PostgreSQL needs no bundled
service. `PROCESSOR_SETUP_DIR`, `PROCESSOR_SETUP_DATABASE_DIR`, `PROCESSOR_SETUP_DIVOID_DIR` and
`PROCESSOR_SETUP_BIN_DIR` select mounted paths. Generate state on writable private PVCs first;
runtime may later consume equivalent authorised Secret projections read-only by explicitly setting
`PROCESSOR_SETUP_STATE_MODE=projected` in the consuming phase. Projected files must resolve within
the mounted store and have mode0600; use a readable UID and matching persisted state. Ordinary
mode continues to require regular private files. No phase writes
Kubernetes Secrets or requires a TTY, manual admin, copied token or root-ID lookup. Infrastructure
owns its Jobs, mounts, secret materialisation and deployment. The same replay-safe upstream bootstrap is used by these init modes. Real init/fresh-stack
acceptance still requires runtime qualification in the chosen orchestrator.

Run the packaging checks without starting services:

```sh
python3 scripts/check_compose.py
```

## Status

**Available in source.** `POST /runs` runs the established memory-backed conversation loop.
`POST /process-runs` executes a published process selected by exact name or ID, with declared inputs,
outputs, tools and bounded execution traces. Both paths remain available.

Version 2 graph workflows support explicit context transport, native tool actions, model judgements
and return steps. Optional hash-pinned Python `execute(context)` and `traversal(context)` hooks add
deterministic work, counters and named edge selection without requiring inference. Data reaches the
next step only through declared exports. A process may declare one final diagnostic exception step and
sets its own budgets with the definition options `maxVisits`, `maxJudgements` and `maxDispatches`: each
is a positive integer with no upper bound, and an absent option takes its default of 32 visits, 8
judgement calls and 16 tool dispatches. The defaults are what ends a cyclic graph that never reaches a
return step, so a process that needs more states a larger number; reaching a budget still returns a
failed run. A definition has no limit on its member or transition count beyond the one-mebibyte
definition size.

The controlled Linux image includes a private Python runtime for these hooks. It requires working
Landlock and seccomp support and fails closed when isolation cannot be installed. A tool definition
that carries a `python` field is refused at load. Standalone Go builds need the same private runtime
to execute the new hooks.

A version 2 tool without a `builtin` may instead carry `code`, the id of a hash-pinned
`process-tool-code` member of the process. The member holds Python source with a `run(args)` function;
the tool calls it with the validated arguments inside the same private sandbox and observes the
returned JSON value, or `script_sandbox_unavailable`, `script_timeout`, `script_output_bound` or
`script_failed`. Each call adds one `tool` entry carrying the member's hash to the step's trace.

With an operator profile, an administrator registers a tool for generated processes with
`process-import -register-tool` (one JSON object `{"tool": ..., "source": ...}` on stdin) and retires it
with `process-import -retire-tool <id>`. The operator offers each active registration like a catalogue
tool, inserts the registered source into the generated process, and re-checks it before every child call.

For current behavior, limits and authoring syntax, read DiVoid **#34774** (engine overview),
**#34997** (authoring guide), **#38921** (tool reference) and **#38922** (process registry). The
`process-import` CLI publishes one blueprint read as JSON from stdin. Source availability,
independent review, image qualification and deployment are separate stages; the running build's
identity and deployment evidence determine which revision is installed.

**Workflow API.** Optional authenticated `GET /workflow/catalogue`, `GET /workflow/processes` and
`GET /workflow/processes/{id}` expose the engine's facts and let a client read any process revision as an
editable Blueprint with a symbol-to-member map and an integrity verdict from the executor's own loader. The
routes require `Authorization: Bearer` with the credential in `PROCESSOR_WORKFLOW_TOKEN` and answer `503` while
it is unset; they never change a revision's content, and `/process-runs` and `/runs` are unaffected.
The catalogue also states what a client may author: member types and their body kinds, reference rules with their counts, transition rules per step kind, field shapes with descriptions, step-kind descriptions, and for each binding source a one-sentence meaning and the fields, scripted steps and exception handler it is legal in, the defaults the engine applies when a definition leaves `maxVisits`, `maxJudgements` or `maxDispatches` out (`defaults`, reported as defaults and not as limits), and for each builtin tool the tool-body fields it requires and forbids (`memory` is required on `memorize` and forbidden on every other builtin); `POST /workflow/validate` lints references and those tool fields from the same tables.
A revision that belongs to a loop is read together with that loop's id, its predecessor revision and the revisions
built on it (`loop`, `predecessor`, `successors`); the process list carries `loop` and `successors` per row and
`GET /workflow/processes?loop=<id>` lists exactly one loop's revisions, newest first, as the same rows the unfiltered
list shows (the `name` filter still applies; `continue` is an offset into the loop's revisions) and answers `404` for
a loop the API does not list. These come from the bodies of the loops under the workflow root, read once per request,
not from the graph's `supersedes` or `revision` links; a revision outside every loop carries none, and without
`PROCESSOR_WORKFLOW_ROOT` no revision has a loop.

`POST /workflow/validate` dry-runs a version 2 Blueprint through the same staged import and loader a publication
would use, writing nothing: it answers whether the Blueprint is valid, the loader's error when it is not, lint
findings that name the offending symbol, and warnings for tools that need a caller, run only in the operator scope
or write to the graph. Lint also flags a return step whose object output names an output the Blueprint does not declare
(`undeclared_output`) or leaves one out (`missing_output`): the loader admits such a draft, and every run reaching the
step fails with `invalid_output`. The answer carries `uses` whatever the verdict: `uses.inputs` maps each input name to
the steps (by symbol, in node order) that select it through an `argument` binding in their input, output, exports or
context values, and `uses.outputs` maps each output name to the return steps whose object output names it. Names the
Blueprint no longer declares are listed too, so a renamed or removed declaration keeps its steps; a return output that is
a binding rather than an object lists nothing.
When the loader refuses a version 2 draft while checking one member or declaration, the answer also carries
`location` beside `error`; a version 1 draft answers `unsupported_version` without one. The location holds the
`symbol` of the node it was checking, the body `field` when it knows it (every refusal of a `memory` on a tool names
`memory`; an unknown input names the step's `input`, `output`, `exports` or `context`), and the `declaration` name when the
refusal concerns one. Members are checked in node order, so one draft always draws the same located refusal. An unreachable
step is located on that step; refusals about the draft as a whole (bounds, entry) carry no `location`; the error's code
and message are the same either way.

**Layout.** A revision's layout is where its members sit on the workflow canvas, kept in one `process-layout` node linked to the
revision's root, never in the members themselves, so it changes no content, hash or edge, and the graph's own node placement has no effect on it.
A Blueprint node may carry an optional `position` (`{"x": …, "y": …}`): publishing a revision from a loop route stores the positions it carries,
`GET /workflow/processes/{id}` returns `position` on exactly the nodes the layout holds an entry for (`0, 0` is a place like any other), and
positions only reach a new revision when the client sends them back in the published Blueprint. `PUT /workflow/processes/{id}/layout` takes
`{"positions": {"<symbol>": {"x": …, "y": …}}}`, replaces the whole layout in a single write (a symbol left out becomes unplaced and an empty map clears it)
and answers the stored layout; it needs `PROCESSOR_WORKFLOW_ROOT` and answers `503` without it. A symbol the revision does not have answers `400 invalid_request`
and nothing is stored, a revision of the task operator answers `409 operator_managed`, and the last write wins.

**Loops.** With `PROCESSOR_WORKFLOW_ROOT` set, a loop is a stable handle over immutable process revisions: `POST /workflow/loops`
creates one from a version 2 Blueprint or by adopting an existing process, `GET /workflow/loops` and `GET /workflow/loops/{id}` list loops and
read one with its history and the loader's verdict on its current revision, and `PATCH /workflow/loops/{id}` changes its name and description.
`POST /workflow/loops/{id}/revisions` publishes an edit as a new revision through the same staged import and loader, and
`PUT /workflow/loops/{id}/current` points the loop back at an earlier revision. Both writes carry the `baseRevision` they were made from
and answer `409 revision_conflict` with the loop's actual current revision when it has moved; a Blueprint that does not validate answers `422`
with the validation result, and a publication that stops part-way answers `502` naming the nodes it left behind; the loop stays unchanged unless its final write landed unanswered, which a retry on the old base reveals as `409 revision_conflict`.
Publishing never changes a revision a caller already runs by `processId`, revisions of the task operator cannot be adopted, a revision another loop already lists answers `409 revision_in_loop`, and without the root these routes answer `503`.

With `PROCESSOR_WORKFLOW_ROOT` set to a graph node id, every top-level `POST /process-runs` run is recorded under that
node as a `process-run` node linked to the process revision that ran, written by one background writer after the
reply, so recording never delays or changes a run; a full queue or an unreachable graph drops the record, so a
missing record does not prove that no run happened. A record holds the revision identity and content hash, status,
error, step trace and the arguments and output, each stored truncated beyond 16 KiB. `POST /workflow/runs` takes
the same request as `/process-runs` and answers `{runId, response}`; `GET /workflow/runs` lists run summaries
(filters `process`, `status` (`completed`, `failed` or `unknown`), `from`, `to`, `count`, `continue`) and `GET /workflow/runs/{runId}` returns one
record; a run node whose graph status is missing reads as `unknown`. Without the root these routes answer `503` and nothing is recorded; operator task runs and `/runs` are
never recorded.

**Configured task operator.** Optional authenticated `POST /task-runs` and `/task-feedback` routes
serve one configured principal and private namespace. The graph-authored operator reuses an eligible
workflow or generates an inbound-only composition of approved tools; feedback can disable an exact
revision. This is not a public multi-tenant identity service. Ordinary
`/process-runs` calls cannot acquire the operator's publication or child-execution privileges.
Among otherwise equally suitable eligible workflows, validated positive experience breaks a tie.
Actual suitability and sticky negative rejection take priority; feedback comments grant no authority.

Activation requires `PROCESSOR_OPERATOR_PROFILE` plus a separate `PROCESSOR_OPERATOR_TOKEN`.
The profile pins the Graph realm/principal, private roots, operator/generator revisions, model,
thinking setting, tool catalogue and an approved handbook release materialized in that same realm.
Operator/handbook contract2 checks required paths such as `task`, `parameters` and `parameters.text`
against the same `{task, parameters}` object passed to the child. Missing data requests input before
publication/execution; R1 profiles are not silently reinterpreted. Ordinary process versions remain unchanged.
An explicitly pinned contract3 profile adds `clarifications:object` and the step-scoped caller tool `ask`.
Its authenticated task API returns `202/awaiting_input` with a stable `taskId` and single-use input challenge;
`GET /task-runs/{taskId}`, `POST /task-runs/{taskId}/input` and `DELETE /task-runs/{taskId}` inspect, answer or cancel it.
The original worker, pins and budgets continue for at most ten minutes including caller wait. Continuations
are volatile across restart, one task per profile; replies are data, never approval. R2 stays synchronous,
and contract3 adoption requires fresh private library/profile/release bindings; existing libraries are not migrated.
A successor contract3 manifest may pin `assessmentContract:"grounding-v1"` with the matching
`task-operator-grounded` / `task-generator-grounded` assets. This variant checks every new or reused
answer against caller data, accepted clarifications and a private native tool-evidence bundle before delivery.
Evidence is capped at4096 bytes within the existing8192-byte child result and32KiB rendered context bounds.
Unsupported answers exclude that exact revision and may receive a bounded replacement; verification
uncertainty suppresses the draft without semantic rejection. Existing R2/R3 releases retain their behavior.
This establishes source provenance and a model judgement, not universal factual truth.
Missing configuration leaves the new routes unavailable. Online documentation IDs are not local
runtime IDs; no cross-realm fetch or built-in handbook fallback occurs. Source review, handbook
release qualification and runtime activation remain separate delivery stages tracked in DiVoid
**#38898** / design **#38987**. External effects and critical writes are not enabled by this path.

**Tool generation (optional).** A profile may pin a second generator as `toolGenerator` (`id` and
`sha256`, like `generator`). Without it a capability gap is only recorded. The pinned process takes the
generator's task inputs plus `gap:object` (the gap's explanation and the offered tool contracts),
returns `submission:object`, and may use only `select` and `execute_selected_tool`; a different
signature, another builtin or a model override refuses the boot. After a `missing_capability` gap is
recorded, the same task runs it once. It either declines, or submits a tool contract, cases with exact
expected results and Python `code`. A case without a stated expected result fails the submission;
`null` counts as stated. The engine runs every case in the sandbox, without the expected
result, and registers the tool as active only if all results are equal and at least two expected results
differ. A registered tool is offered to the next request like an administrator's tool, and an
administrator retires it the same way. The task ends as `missing_capability` in every case.

Negative feedback on a task run rejects its process and also retires every active generated tool whose
code the run's receipt names, whether or not the call returned a value. A tool is generated when a
`tool-attempt` record is linked to its registration. A tool that an administrator registered stays
active, even with the same source as a generated one. A tool that ran only in an earlier execution of
the task stays active, and so does every tool when the grounding assessor rejects an answer or the
feedback is positive. A withdrawal is attempted only on negative feedback for a receipt that names a
code tool. If it cannot read the tool registry or a `tool-attempt` record, or a retirement is not
confirmed, the feedback request fails; sending the same feedback again completes it. A later gap can
generate a withdrawn tool again.

After a gap, an administrator can read at most one private `tool-attempt` record under the control
root, linked to the gap. It has an `outcome` (`skipped`, `declined`, `failed` or `qualified`), a `reason`
unless neither the engine nor the model gives one, and the zero-based index of the `case` at which the
check or the test stopped, if it stopped at one. `submission` is what the generator returned. A
`skipped` or `declined` record has none; a `failed` record has none when the generator returned nothing
or when what it returned is too large for the record. A `qualified` record is also linked to the
registration, whose status says whether the tool is active. Where the time window closes during the
generator, a registry read or a case, the record is `failed` with reason `the time window closed`; a
registry read that fails otherwise gives `failed` with reason `registry_unavailable` and sets no note of
its own. The `repair` field of the answer and the task receipt carries `phase: "tool_generation"`, a
`reason` and any `repairIds` already written in two cases: the task had three minutes or less left, so
that no record is written; or a write of the record, the registration or the activation was not
confirmed. Generation is
skipped when the task's remaining budget does not cover the limits the pinned process declares.
A rollback to a build without this part needs the profile without `toolGenerator`.

## What's here

- `cmd/processor` — the process entry point: loads the boot configuration, binds the listener, wires
  OS signals, constructs the graph adapter, the model adapter the configured protocol selects, and
  the loop, owns the exit code.
- `cmd/eval` — the retrieval sweep: loads a corpus file (`-corpus`) and, optionally, a sidecar of
  pinned per-row queries (`-derivations`), and per row does what a real run does from the anchor
  onwards — fetch the anchor, merge the row's input with its pinned queries through the same
  `loop.MergeQueries` the turn uses, call the loop's own `Retrieve`, `Assemble` — then stops before the
  model. It reads its query set from the sidecar rather than deriving one, so a full sweep costs no model
  call at all, on either arm. Without the sidecar every row is swept on its
  own input alone when that input is a phrase, and on no query when it is not; the result names the arm it ran and the sha256 of the sidecar it read, so two
  readings taken minutes apart can be told apart. Writes the measurement as JSON to stdout and the
  human summary to stderr, and exits non-zero when retrieval could not be verified against the control
  stratum. A control node the byte budget merely cut exits zero under a named budget alarm — that is the
  assembler being measured, not the instrument failing. Needs the graph half of the boot configuration
  only.
- `scripts/smoke.py` — the live smoke run, and the opposite instrument to the sweep: `python
  scripts/smoke.py` builds `cmd/processor`, starts it on a free port and posts the **same input twice**,
  printing per turn how many candidates were admitted out of how many, the block that was actually sent
  to the model verbatim, the model's answer verbatim, and whether the supplementary lookup was used —
  then the diff between the two turns on admitted count, rank-1 candidate and block size. **Two turns
  and not one**, because a turn writes its record into the same graph the next turn recalls from: the
  first turn is clean by construction, so only the second can show whether the first's record, which the
  graph does not embed and recall leaves out by name, stays out of the candidates. It takes
  the graph credential from `PROCESSOR_DIVOID_URL`/`PROCESSOR_DIVOID_KEY` when those are set and
  otherwise from the ambient `DIVOID_URL`/`DIVOID_RAZIEL_KEY`, naming both pairs when neither is there.
  It costs **four model calls at minimum and fourteen at most** — two per turn, the query derivation and
  one judgement, and up to the loop's own judgement cap of six per turn when the model asks for
  supplementary recall — writes two run records and names
  them on exit; it deletes nothing. Its default input and subject match no corpus row. Exits non-zero when a turn admits zero candidates, and also
  when turn 1 never stored its record, which voids the two-turn premise. Python 3, standard library
  only.
- `scripts/chat.py` — an interactive chat with a running service: `python scripts/chat.py --subject 901`
  (`--url` defaults to `http://127.0.0.1:8080`) reads a line, posts it to `/runs` with the exchanges it
  holds as `history`, prints the reply and keeps the exchange. The conversation lives in the script and
  ends with it; how many exchanges a turn uses is the service's decision. A refused turn is kept as an
  input without a reply. Ctrl-D (Ctrl-Z then Enter on Windows) or Ctrl-C ends the chat. Python 3, standard library only.
- `internal/boot` — the boot configuration: the module's one environment read site, split into the
  listen address, a graph half and a model half, so a caller that needs only graph configuration is
  never asked for model configuration.
- `internal/server` — the HTTP route table and the serve/drain lifecycle
  (DiVoid **#10437**).
- `internal/loop` — the turn: mechanical context assembly (`Assemble`, a pure function — no I/O, no
  clock, no randomness) and its sequencing (`Turn.Run`): fetch the subject, derive the query set
  from the input, retrieve, assemble, judge — dispatching the two tools as the model
  asks for them, up to a call cap — then write the record back. The tools are
  supplementary recall and one file write; both go through the same round, so a run record carries them
  in one `toolCalls` list, each entry naming which tool it was. See
  DiVoid **#10532** §9.
- `internal/workspace` — the working directory a run writes into: one fresh directory per run
  beneath a root the operator names (`PROCESSOR_WORKSPACE_DIR`). Two layers keep a write inside it.
  First, **shape rules on the path the model asked for**, each refused with the rule that refused it:
  no empty path, no null byte, no absolute or root-anchored path, no colon, no `..` that leaves the
  directory. A path that *contains* `..` but normalises back inside is accepted — the rule is on where
  the write lands, not on how it is spelled. The normalising step is load-bearing rather than cosmetic,
  but not for safety: without it the traversal rule cannot see a `..` spelled with intermediate
  components (`site/../../../x`) or with the other platform's separator, and such a path falls through
  to the second layer — still refused, but with a generic reason in place of the specific rule.
  Second, **the write itself goes through `os.Root`** (`openat`-style
  confinement), so anything that resolves outside the run directory is refused by construction rather
  than by a check that has to enumerate the ways out: symbolic links, **NTFS junctions** — which Go
  reports as `ModeIrregular`, not `ModeSymlink`, and which need no administrator rights to create —
  and, on Windows, reserved device names such as `NUL`, which would otherwise swallow the bytes and
  report success. Because the resolution and the write are one confined operation, there is no
  inspect-then-write window for the filesystem to change under: the code contains no separate
  inspection step to race. A refusal is recorded on the round, reserves the following call for
  answering without being fed back to it, and never fails the run; a filesystem failure carries
  its own cause onto the round too, bounded, and is named in full in the operator's log, and
  unlike a refusal it does not reserve the following call, because a repeat may succeed. The two are still told apart structurally — a
  confinement refusal is not a `syscall.Errno` and every real filesystem failure is — so the split
  does not depend on matching an error message; what differs is which sentence each carries, not
  whether one of them carries a sentence at all. The guard is exercised on **both** host platforms:
  `link_integration_windows_test.go` plants a junction, `symlink_linux_test.go` plants a symlink, and each
  asserts the escape is refused *and* that nothing appeared outside.
- `internal/divoid` — the graph adapter: reads the subject node, the semantic recall query and the
  edges incident to a node, and writes the run record back as one node linked to its subject.
- `internal/openaicompat` — a model adapter: one OpenAI-compatible chat-completions client. Named for
  the protocol, not a vendor — it will mostly point at things that are not OpenAI. Provider-agnostic by
  ruling (design **#10521**): a local runtime works with no credential and no per-token spend.
- `internal/ollama` — a model adapter: one client for ollama's own `/api/chat`, selected by
  `PROCESSOR_MODEL_PROTOCOL=ollama`. The native surface differs from the OpenAI-compatible one in three
  ways that are the whole of the adapter's job: the response carries a single `message` rather than a
  `choices` array; a tool call's arguments arrive as a **JSON object**, not as a string holding encoded
  JSON; and sampling lives under `options`, where the output cap is spelled `num_predict`. Which adapter
  and which endpoint served a run is recorded on the run record, so a trace can name its own transport.
- `internal/eval` — the corpus and the scorer: the row type with its validating loader, the pure scoring
  of a row's required nodes against what assembly did with them, and the reporter. **Two** rates, not
  one — *retrieved* (did retrieval surface the node at all) and *admitted* (did it survive the
  byte budget) — because they fail differently and imply opposite fixes
  (DiVoid **#10926**).
- `GET /health` — returns `200` with `Content-Type: application/json` and body `{"status":"ok","build":"<build>"}` on a stamped binary (see "Container" below) and
  `{"status":"ok"}` on an unstamped one, where the `build` key is omitted.
- `POST /runs` — assembles context for one input against one subject node, judges it against the
  configured model (dispatching the recall and file-write tools as needed), writes the run record to the
  graph, and returns the reply, or the record with `?verbose=true` (see "`POST /runs`" below).
- `Dockerfile` — builds `cmd/processor` into a `gcr.io/distroless/static-debian12:nonroot` image; no
  secret is ever baked in (see "Container" below).

No third-party dependencies. Standard library only.

## Prerequisites

Go 1.27 or later, on `PATH`.

## Build

```sh
go build ./...
```

A clean build prints nothing and exits `0`.

## Run

```sh
go build -o processor.exe ./cmd/processor
./processor.exe
```

This logs a line like `level=INFO msg=listening addr=127.0.0.1:8080` to stderr. Open
`http://127.0.0.1:8080/health` in a browser, or:

```sh
curl -i http://127.0.0.1:8080/health
```

which returns:

```
HTTP/1.1 200 OK
Content-Type: application/json

{"status":"ok"}
```

A binary stamped with a build (see "Container" below) adds it: `{"status":"ok","build":"<build>"}`.

**Shutdown on `Ctrl+C`:** in an interactive terminal, pressing `Ctrl+C` sends `os.Interrupt`, the same
signal exercised by the automated test described under "What is and isn't verified here" below, which
measured the process logging `shutdown started` then `shutdown complete` and exiting `0`.

**A shutdown drains an in-flight run first, then cancels what is left.** The legacy bound is a constant; the drain grace is a deployment setting with a default, and independent of any run deadline:

| Constant | Value | What it bounds |
|---|---|---|
| Legacy run bound | **10 minutes** | The `/runs` and task routes only: everything from the handler's entry up to and including the answer. Exceeding it is `504 run_deadline_exceeded`. `/process-runs` and `/workflow/runs` carry no such deadline |
| Drain grace | **11 min 15 s**, or `PROCESSOR_SHUTDOWN_GRACE` | How long `Shutdown` is willing to wait for connections to go idle. When it expires, every run still in flight is cancelled and answered `503` with the error code `shutdown` (and recorded with it), and the server then waits at most a further 10 s for those answers to be written |

An **idle** shutdown still returns immediately — the grace is a ceiling, not a wait — so the longer number
costs nothing when there is no run to protect.

**The drain guarantee is conditional on the supervisor.** `docker stop` sends `SIGTERM` and then `SIGKILL`
after **10 seconds** by default, which is long before the grace. A container expected to finish its run
needs the kill timeout raised to at least the grace:

```sh
docker stop -t 675 <container>
```

Without that, a run in flight at shutdown is still killed — the process offers the ceiling, the supervisor
decides how much of it is honoured.

### Configuration

Environment variables, including the `PROCESSOR_CONDENSE_MODEL_*` settings described below, read once — still the module's one environment read site
(`internal/boot/config.go`). `cmd/processor` calls every loader at startup and stops at the first one that
refuses, so a startup error names the variable that caused it:

| Variable | Default | Behaviour |
|---|---|---|
| `PROCESSOR_HTTP_ADDR` | `127.0.0.1:8080` | Listen address, used verbatim when set and non-empty. Set but empty is a startup error (an explicitly-emptied variable is treated as an operator mistake, not a request for the default). |
| `PROCESSOR_LAN_ADDR` | *(none — optional, no second listener)* | A second listen address, `host:port`, for reaching the UI from the LAN: `http://<host>:<port>/ui/`. It serves only `/ui/` (static files) and `/workflow/` (still behind the workflow token); every other path, including `/health`, `/runs`, `/process-runs` and `/task-*`, answers 404 there and stays on the main listener. Absent means no second listener. Set but empty, equal to `PROCESSOR_HTTP_ADDR`, without a port, or a wildcard host (`0.0.0.0`, `::`, no host) is a startup error. Name the one LAN address: a wildcard bind conflicts with a loopback main listener, and so does a main listener on `0.0.0.0` (the image default) with the same port. If the address cannot be bound (for example a changed DHCP lease), the service logs an error and keeps serving the main listener. The workflow token crosses the LAN in plain HTTP. |
| `PROCESSOR_DIVOID_URL` | *(none — required)* | The DiVoid API **origin only** — the graph client (`internal/divoid`) appends `/api/nodes` itself. Absent or present-but-empty is a startup error: there is no defensible default for a base URL. Leading or trailing whitespace is also a startup error naming the variable. A value whose path already ends in `/api` (or already contains `/api/nodes`) is also a startup error naming the supplied value and suggesting the corrected origin — that shape is what `~/.claude/secrets/.divoid-online`'s `Url=` line holds for direct REST calls, and pasting it here would double the path to `.../api/api/nodes`. Caught at boot because the value is wrong regardless of what the graph does with the doubled path, not because that downstream behaviour has been measured. This variable is not validated to exclude userinfo — use `PROCESSOR_DIVOID_KEY` for the credential, never a `user:pass@` prefix here. If one is present anyway, it is redacted before reaching a returned error; it is never rejected at boot. |
| `PROCESSOR_DIVOID_KEY` | *(none — required)* | The DiVoid API bearer key, used verbatim. Absent or present-but-empty is a startup error. Never logged, never echoed in an error, never written to the graph. |
| `PROCESSOR_MODEL_PROTOCOL` | `openai-compat` | Which model adapter to build. `openai-compat` is the OpenAI-compatible chat-completions client; `ollama` is the client for ollama's own `/api/chat`. **Absent means `openai-compat`** — the adapter the service had before there was a second one, so an existing deployment is unaffected by the variable existing. Present-but-empty is a startup error, and so is any other value: the error quotes what was supplied and names both accepted values, because a protocol this binary has no adapter for has no safe default to fall back to. |
| `PROCESSOR_MODEL_URL` | *(none — required)* | The model endpoint's **base URL**, used verbatim; the adapter appends its own route (`/chat/completions` under `openai-compat`, `/api/chat` under `ollama`), so set the origin the route hangs off, not the route. Absent or present-but-empty is a startup error: a local runtime and a hosted gateway serve different addresses, so there is no defensible default. Leading or trailing whitespace is also a startup error naming the variable. Without an OpenAI profile, this variable is not validated to exclude userinfo — use `PROCESSOR_MODEL_KEY` for the credential, never a `user:pass@` prefix here. If one is present anyway, it is redacted out of the run record, its substance, and the log; it is never rejected at boot. |
| `PROCESSOR_MODEL_ID` | *(none — required)* | The model id sent with every request, and the value recorded in the run record's `model` field. Absent or present-but-empty is a startup error. |
| `PROCESSOR_MODEL_KEY` | *(none — optional)* | The model endpoint's bearer key, sent the same way under both protocols. **Absent means no `Authorization` header is sent at all** — the point of the ruling, not an edge of it: a local runtime commonly needs none. **Present-but-empty is still a startup error**, exactly like every required member — an empty value is a mistake, never a way to spell "no auth", and treating it as absent would be a silent auth downgrade. Never logged, never echoed in an error, never written to the graph. |
| `PROCESSOR_MODEL_TEMPERATURE` | `0.2` | The sampling temperature sent with every model call, unless a run config sets the temperature of that run's judgement calls (the `temperature` key of a config, below), which replaces it for those calls and no others: query derivation always sends this value, and the fill sends it unless a `PROCESSOR_CONDENSE_MODEL_*` block is configured, in which case the fill sends that block's temperature. Absent means `0.2` — a little sampling range, not greedy decoding — so the sampler is a small, deliberate source of run-to-run variation. **Present-but-empty is a startup error**, and so is a non-numeric value; both name the variable. **The default is a trade, not a free win, and it costs exact run-to-run reproducibility**: the same request can now return a different completion on a retry, where at `temperature: 0` it would return the same one (approximately — GPU batching and reduction order admit some variance even at `0`; DiVoid #14154). What the trade buys is structural rather than measured: at `0`, a completion that comes back malformed for a given prompt comes back malformed *every* time that prompt is asked, because the request is otherwise a pure function of its inputs — a human re-asking gets the identical failure, and the retry fallback the service leans on elsewhere cannot cover it. At `0.2` a bad draw is no longer permanent for that prompt. **Nothing measured separates `0` from `0.2`: the bands actually sampled were `1.0`, `0.6` and `0.0`, and `0.0` and `0.6` both came back clean — `0.2` sits between them but was never itself a sampled point, so this is a decision about the *shape* a failure takes, not a demonstrated drop in how often one happens; it remains possible that `0.2` produces the same errors and they simply have not been seen yet (DiVoid #14154).** Set the variable to opt into more of the endpoint's own sampling, or back down to `0` for exact-as-possible reproducibility. |
| `PROCESSOR_WORKSPACE_DIR` | *(none — optional, the file tool is not offered)* | The directory beneath which each run's own working directory is created. The service creates the root if it does not exist, and one fresh directory per run, lazily — a run that never asks to write a file leaves nothing behind. **Absent means the file tool is not offered to the model**, so no write is attempted. If the model calls it anyway, neither shipped adapter honours the call: it is never dispatched, so nothing is written, no round is recorded and no call is reserved. Present-but-empty is a startup error naming the variable. Nothing constrains what a run writes inside its own directory, so point this at a directory whose contents are disposable. |
| `PROCESSOR_MODEL_FLOOR_TOKENS_PER_SECOND` | `10` | **What this deployment asserts its model endpoint generates at, in output tokens per second.** It is a *declaration*, not a measurement: nothing probes the endpoint, and boot says so in the line that reports it. Processor sends no output limit on any model call, so generation is priced only where a call site carries one, and boot reports such a site as `budget=unlimited`; a site that carries one is checked against its bound — `budget ÷ this floor + prompt ÷ the prompt floor < bound × 0.8`, where a judgement site's bound is the longest silence `PROCESSOR_MODEL_TIMEOUT` allows and never a call's total duration, except with `PROCESSOR_MODEL_OPENAI_PROFILE` set, where that bound is the wait for the whole reply. A site the declared floors cannot afford is reported as a warning naming **the rate this host would have to deliver**, which is the number the service could never state before. Boot does not refuse on it: a pessimistic declaration is a wrong guess, not a reason to take the service down, and the substance step waits for the creations it starts at most one `FillWait` (90 s), clipped so one judgement call stays affordable. Absent means `10` — a round number below every generation rate this product has been observed at, chosen so a host that fails it is genuinely pathological rather than merely slow. Present-but-empty is a startup error, so is a non-numeric value, and so is zero or less: a rate of zero asserts an endpoint that never finishes. |
| `PROCESSOR_MODEL_FLOOR_PROMPT_BYTES_PER_SECOND` | `3000` | **What this deployment asserts its model endpoint reads a prompt at, in bytes per second**, on the same terms as the generation floor above: a declaration, reported at boot, never probed. Each call site's prompt allowance is its own declared prompt ceiling divided by this rate — the judgement site is priced at the assembly byte budget plus one supplementary round, which is the largest prompt one call can carry. Absent means `3000`. Present-but-empty, non-numeric, zero or negative are all startup errors. |
| `PROCESSOR_RUN_BOUND` | *(none — optional, no deadline)* | The deadline a deployment sets on one `POST /process-runs` or `POST /workflow/runs` run, as a Go duration (`90s`, `1h30m`). **Absent means no deadline**: such a run ends on completion, its budgets, the client disconnecting, or shutdown. Present-but-empty, unparsable, zero or negative is a startup error naming the variable. It does not move the deadline of `/runs` or the task routes, nor the shutdown grace, which has its own setting. |
| `PROCESSOR_SHUTDOWN_GRACE` | `11m15s` | How long a shutdown waits for in-flight runs to finish before it cancels them (each is then answered `503` with the error code `shutdown` and recorded with it), as a Go duration. Independent of `PROCESSOR_RUN_BOUND`. It may be raised but not set below **11 min 15 s**, which is also the default (the legacy run bound, plus the four graph calls of a write-back, plus one graph call of margin), so a `/runs` or task-route run in flight at shutdown is always drained and filed rather than cancelled; a lower value is a startup error naming the variable and that minimum. A supervisor's stop timeout must be at least this long. Present-but-empty, unparsable, zero or negative is a startup error naming the variable. |
| `PROCESSOR_MODEL_TIMEOUT` | `5m` | The longest silence one call to the judgement model tolerates, as a Go duration, under both protocols. Without an OpenAI profile (ollama, or openai-compat with `PROCESSOR_MODEL_OPENAI_PROFILE` unset) every call is streamed, so it fails only when the endpoint sends nothing for this long, before its first byte (prompt evaluation, model load) or between two chunks, and a generation that keeps producing output is never cut, however long it runs. **With `PROCESSOR_MODEL_OPENAI_PROFILE` set, calls are not streamed**: a profiled endpoint answers with one whole reply and sends nothing before it is done, so this value is the longest wait for the whole reply and **does cap how long one generation may take**; set it above the endpoint's own limit for one call (for an endpoint that retries internally, the total of its attempts). In both cases the failure is `model_unavailable` with a cause naming the silence. The boot report of call-site affordability prices the prompt against it. Absent means five minutes. The fill and the condense model keep their own bound, five minutes, and the same exception applies when `PROCESSOR_CONDENSE_MODEL_OPENAI_PROFILE` is set or the fill model inherits the judgement profile. Present-but-empty, unparsable, zero or negative is a startup error naming the variable. |
| `PROCESSOR_CONTEXT_BYTES` | `32768` | The byte ceiling on one version-2 judgement — its rendered messages plus all incoming transport — and on the transport a step hands on, as a whole number of bytes. Absent means 32768. Version-1 definitions and the judgement of an operator task keep 32768, while the transport a version-2 step of an operator task hands on takes the configured ceiling. Present-but-empty, unparsable, zero or negative is a startup error naming the variable. |
| `PROCESSOR_MODEL_TOP_P` | *(none — optional, nothing is sent)* | The nucleus-sampling mass sent with every model call. **Absent means the parameter is omitted from the request entirely**, not sent as `0`: `temperature: 0` is the conventional spelling of greedy decoding, but `top_p: 0` is *endpoint-dependent* — the OpenAI-compatible protocol does not specify what a runtime must do with it, and runtimes differ — so there is no value that spells "unset" and none is invented. Asserting `1.0` instead would claim knowledge of an endpoint this service deliberately does not have. Present-but-empty is a startup error, and so is a non-numeric value; both name the variable. |
| `PROCESSOR_OLLAMA_CONTEXT_TOKENS` | *(none — optional, nothing is sent)* | JSON object mapping exact Ollama model IDs to positive integer context token counts. Shared by judgement and condense model profiles, including run/step model selections, tools, retries and derivation. An absent model entry omits `options.num_ctx`; it never inherits another model's count. Unset or `{}` preserves endpoint defaults. Present blank/null/non-object, duplicate or invalid model IDs, trailing JSON and values other than positive JSON integers representable as Go `int` are startup errors. No token count is hardcoded and OpenAI-compatible requests are unchanged. |

```sh
PROCESSOR_HTTP_ADDR=:9090 \
PROCESSOR_DIVOID_URL=https://divoid.example \
PROCESSOR_DIVOID_KEY=xxxxxxxx \
PROCESSOR_MODEL_URL=http://127.0.0.1:11434/v1 \
PROCESSOR_MODEL_ID=llama-3.1-8b-instruct \
./processor.exe
```

`PROCESSOR_MODEL_KEY` is omitted above deliberately — that is the ruling's own target case: a local
runtime with no credential, no spend, and no terms-of-service exposure. Set it when the endpoint requires
one.

**The condense model.** Condensing writes each node's substance, the form of a node that a turn sees unless
its config selects the content form (below). The service, `cmd/measure` and the offline `cmd/condense` all configure it the same way, by a second
set of variables, `PROCESSOR_CONDENSE_MODEL_URL`, `_ID`, `_PROTOCOL`, `_KEY`, `_TEMPERATURE` and `_TOP_P`,
which mean what their `PROCESSOR_MODEL_*` counterparts mean, a URL padded with whitespace being a startup error here too. Without `PROCESSOR_CONDENSE_MODEL_URL` each of
them condenses with the judgement model's configuration, and says so once at startup. That keeps a small
deployment to one model, but **a capable condense model is strongly recommended**: nothing checks a
substance mechanically, and a written substance stays until the node's content changes, so a weak one
stands in for its node for every later run on the substance form. In one audit, `gemma4:latest` without thinking kept the
facts of short nodes but often lost their reasons and caveats, and on a 271 KB node it looped and silently
dropped about 40% of it.

### Optional OpenAI transport profiles

`PROCESSOR_MODEL_OPENAI_PROFILE` and `PROCESSOR_CONDENSE_MODEL_OPENAI_PROFILE`
are optional JSON strings, read once at startup for `openai-compat` only. Without a
profile, existing request, error and thinking behavior stays unchanged. For example:

```json
{"version":1,"auth":"none","metadata":{"prompt":"experiment","revision":"v1"},"correlationKey":"correlation","reasoningEffort":"none","refusals":[{"status":429,"code":"spend_exhausted","class":"budget_refused"},{"status":429,"code":"busy","class":"rate_limited"}]}
```

The configured base URL still supplies the whole route prefix; the client appends
`/chat/completions`. Profiled URLs must be HTTP(S), without userinfo, query or fragment.
`auth` may be `none` (key must be absent) or `bearer` (key required). Omission keeps
the existing absent-key/no-header or nonempty-key/Bearer behavior. Keys stay in the
existing `_KEY` input, never in the JSON profile. Present-but-empty keys remain errors.
Profiles refuse every redirect, preserving the client's transport and timeout.

`metadata` maps nonempty keys to literal strings, including template-looking text;
it is not an expression language. `correlationKey` optionally adds a fresh opaque ID
on every HTTP call and must not collide with a static metadata key. This ID is not
an archive ID or idempotency key. No dynamic process, step or template identity is
forwarded. Configure only nonsecret operator labels, never credentials or user data.

`reasoningEffort` is an exact nonblank, unpadded control-free string. Omitted or null
means the wire field is omitted. Even `none` does not attest thinking off: effective
provider reasoning is unqualified, the native result stays unknown, and every explicit
native thinking selector (including false) is refused before HTTP. Legacy true is
also unsupported; legacy false selects the default request path without an off guarantee.

`refusals` matches exact HTTP status (400–599) plus OpenAI `error.code` to
`budget_refused` or `rate_limited`. Codes belong to deployment configuration.
Malformed, ambiguous, oversized or unmatched errors and transport failures return
fixed safe errors, without upstream text. Native runs return `model_budget_refused`
or `model_rate_limited` with HTTP 429; each attempted completion counts once and
neither refusal triggers no-answer recovery. The legacy API keeps its existing mapping.

All OpenAI call paths use the profile: native completion, legacy judgement, query
derivation and condensation. Fill fallback inherits the entire judgement configuration;
explicit condense configuration inherits none of its profile. A condense profile without
`PROCESSOR_CONDENSE_MODEL_URL` is an error. Empty, null, duplicate/unknown fields,
wrong types, conflicting credentials and versions other than integer 1 fail startup.

Profiled requests explicitly send `stream:false`. Success envelopes are bounded to
1 MiB and error envelopes to 4096 bytes; filtered or unknown finishes fail safely,
while `length` remains truncation. Missing/partial usage stays unknown. Plain JSON
text stays text and existing tool carriers are unchanged. Explicit native model
selection remains unsupported; the configured opaque model ID is used.

There is no automatic retry, endpoint/model fallback, schema forcing or signature
extension. Standard-codec tests do not qualify a provider's opaque tool-signature
replay. Real model/effort support, endpoint reachability, priced models and a correctly
configured provider cost fuse still require separate rollout evidence. Processor call
bounds do not constitute a monetary reservation or a hard spending ceiling.

### `POST /runs`

Request:

```json
{"input": "free text", "subject": 12345}
```

`input` must be non-empty; `subject` is the id of the node the run is about. The turn fetches that
subject first — so an unreachable graph and a subject that resolves to nothing both fail before any model
call and cost **none**. It then asks the model once, under its own 30-second bound, for up to five
further queries derived from `input` with the selected conversation as context.
That call is not charged to the run's six-call judgement budget, and any outcome which is not a usable
query set leaves the run asking `input` alone when it is a phrase, and nothing otherwise, and records why on the record's `derivationError`. A
derived line that starts with `DATES:` is dropped and never becomes a query; the run derives no time bound of its own.
A query is a phrase: at most 256 bytes of UTF-8. `input` is the first query when it is one; a longer `input` is content
for the model and never a query, so the graph is then asked the derived phrases alone, or nothing when none were derived (the
block is then the subject alone and the model may ask), and the turn does not fail for it. A derived line longer than a
phrase is dropped, and a model recall query longer than one is refused without a graph call. All the queries go to the graph in one request, which ranks every
node by the mean of its similarities to them — against the whole graph, or against the nodes the run's config filter admits — and returns the top six, with the subject and every
run record this system wrote left out before the count. That is the turn's only retrieval request: every
one of the six slots goes to it, and the subject's position in the graph chooses none of them. The six rows are
ordered by similarity, each is shown to the model with its similarity, and none is cut for being weak.

**A conversation is carried by the caller.** The request may also carry `history`: the conversation's
earlier exchanges, oldest first, each `{"input": "…", "reply": "…"}` with a non-blank `input` and an
optional `reply` (an exchange without one stands for a line the bot did not answer). The service keeps no
conversation state and has no conversation id. The turn is shown the newest **four** exchanges
(`limits.historyExchangeLimit`) in **every** judgement call, the reserved answering call included:
each historical input is a native `user` message, and each nonempty reply is a native `assistant`
message. Unanswered inputs have no assistant placeholder. The current user message follows the
history and carries the current request and loop context without repeating the historical transcript.
The system text also says a conversation is present; empty selected history preserves the no-history
provider payload. History charges the working-memory prompt ceiling by the greater of its rendered
transcript bytes and its native role framing plus content bytes; this is content-byte accounting,
not a tokenizer or exact escaped-JSON measurement. A safety limit of 8,000 rendered bytes
(`limits.historySafetyLimit`) can cut further: it drops the oldest whole exchanges, never truncates one,
and logs a warning. The record keeps the exchanges the turn used (`history`) and how many it did not
(`historyCut`); both are absent when there is nothing to report, and a request without `history` produces
the same prompts as before. Query derivation receives the same selected section before its final request, with guidance to resolve references while prioritizing explicit current topics. The transcript is model context, never mechanically appended to graph queries. A malformed `history` — not an
array, an element that is not an object, a missing, blank or non-string `input`, a `reply` that is neither a string nor `null` —
is a `400 invalid_request`. A `null` `reply` is read as absent, as a `null` `history` is.

**A run can be held to a filter by a config node.** The request may also carry `config`: the id of a node of
type `processor-config`, whose content is a JSON object with seven optional keys, `filter`, `silence`, `identity`, `note`, `temperature`, `form` and `responseMode`:
`{"filter": {"type": ["thought", "knowledge"]}, "silence": true}`. The service reads that node, filtered to its type by
the graph, once per request and caches nothing. The filter is forwarded to the graph on every read that can put a node in front
of the model: the first recall, the model's own recall, and the addressed read (which also sends the node's id and
never `minSimilarity`, because the graph answers 400 to that without a query). The graph applies it before it counts,
so the top six are not starved, and a node outside it reads as a missing id. The anchor is read without it: the caller
names the subject itself. Each key is a graph listing filter name from a closed list (`type`, `name`, `status`,
`nostatus`, `linkedto`, `path`, `bounds`, `minSimilarity`, `excludeId`, `excludeName`, `updatedFrom`, `updatedTo`,
`createdFrom`, `createdTo`, `severity`, `severityMin`, `severityMax`, `noSeverity`, `refinement`, `norefinement`,
`rootNodeId`, `noRootNodeId`), matched exactly and case-sensitively, because the graph ignores a name it does not know
and a misspelt one would silently show the whole graph. A value is a string, a number or a boolean, or a non-empty
array of them (one repeated key per element). A blank value (empty or whitespace only, scalar or element) is refused, because the graph ignores `type=` and the run would silently see the whole graph; the service checks no other value, the graph does. The service sets
`query`, `queries`, `count`, `continue`, `sort`, `descending`, `fields` and `id` itself, so a config naming one (in any
case) is refused. The config's `excludeId` and `excludeName` are added to the service's own; a bound the config sets in
`updatedFrom` or `updatedTo` bounds the nodes by their last update on every read the filter reaches, as the config wrote it. A run without `config` is unchanged,
and the record of a configured run carries `perspective`: the config id, the filter it forwarded, `silence` when set,
the identity it used, the note type when notes are enabled, the `temperature` when the config asked for one, the `form` when the config set one and, when the config node is rooted, that root. The run's node in the graph is created under the same
root; a run without a config, or whose config has no root, is stored unrooted.

**A config can opt into structured reads.** `"responseMode":"structuredRead"` requests one strict JSON decision from each existing judgement call: `answer`, `read` or `recall`. The loop dispatches retrieval through the existing filters, working memory and limits, and returns only decoded `answer.text` to the caller. Native tools are not offered in this mode. Recall is withdrawn after its existing yield bound closes it; a reserved final call permits only `answer`. Invalid decisions fail through the existing model-error path without dispatching a tool. The mode cannot be combined with `note`. Omit `responseMode` to retain native behavior; other values are rejected. Caller identity is preserved verbatim. Structured framework and schema overhead count within the existing 80,000-byte working-memory ceiling. See [the design](docs/architecture/structured-read-decisions.md) for the exact contract.

**A config can give the run an identity.** `identity` is a string the caller writes, of any length and
never blank. Processor puts it first in the system text of every judgement call, followed by a blank line, and forwards
it as written without reading it; derivation and condensation never see it.

**A config can set the temperature of the model's own calls.** `temperature` is a JSON number, finite and not
negative, absent meaning the deployment's `PROCESSOR_MODEL_TEMPERATURE`. It is sent with every judgement call of the
run: each call that can dispatch a tool and the reserved answering call alike, so the reply is never sampled under a
different regime from the rounds before it. `0` is a temperature (greedy decoding, chosen) and is not the same as
absent. Anything that is not a number (a string, a boolean, `null`, an array, an object), a negative number and a
number that does not fit a double is a `400 invalid_config` naming `temperature`, before any model call. There is no
upper bound: the endpoint is the authority on its own range, and one that refuses the value ends the run as
`502 model_unavailable` carrying the endpoint's own message. A negative value is refused as a domain check, not as
a bound: endpoints disagree on what a negative temperature means, and the record would state a value the endpoint did
not apply. Query derivation and the fill never take the config's temperature. Derivation is processor's own step and
keeps the recall that precedes the model's reply as stable as the deployment makes it; the fill writes a substance into
the graph that every later run on the substance form reads. Only the temperature is configurable: `top_p` stays whatever the deployment
configured, and a `temperature` on the request body is ignored like any unknown body field. A run whose config does
not set `temperature` is unchanged.

**A config can let the model decline to reply.** `silence` is a JSON boolean, absent meaning false; anything else is a
`400 invalid_config` before any model call. When it is `true`, the system text of every judgement call, the reserved
answering call included, tells the model it may choose not to reply by writing the marker `NOREPLY` as its whole answer.
An answer on such a run that contains the marker, in any case and with anything around it, is a chosen silence: the
record carries `silent: true`, its outcome carries `silent: true`, `produced: false` and the verdict `silent` (a curtailed
turn keeps the verdict `curtailed` beside `silent: true`), and the run record is filed as for any run. A blank answer is
never a silence; it is the failure it always was. A run whose config does not set `silence` is unchanged byte for byte.

**A config can select the content form.** `form` is a JSON string, exactly `"content"` or `"substance"`, absent meaning
`"substance"`; any other value (another case, blank, a number, a boolean, `null`) is a `400 invalid_config` naming `form`,
before any model call. On a run held to `"content"` every part the model is shown (the subject, the candidates, the rows
of a recall and the part of a read) is the node's stored content, and the run never reaches the substance step: no
substance is created, none is waited for and none is deferred, so `fills` is empty. A part with no content is shown as
its header alone, never as `substance: unavailable`. The byte budgets are unchanged and count the content bytes; a
content over a budget is cut from the block, or refused on a read with its size, and is never truncated or replaced by
its substance. The system text tells the model its parts are content, and the record carries `limits.form: "content"`
(absent on a substance run) beside `perspective.form`; the summary's `limits` line ends in ` form=content`. A config
that does not set `form` renders and records byte for byte as before. One that sets `"substance"` renders and records
as a config without the key does, except that `perspective.form` echoes `"substance"`. The one change both forms
see is the read tool's description in the model request, which no longer names a form (`Read one part of memory. Takes
one argument: …`); the system text carries the form. Whether answers on the content form are as good as on the substance
form is not measured.

**A reply is never processor's own syntax.** A model that writes its retrieval call as the opening of its answer
(`recall: <phrase>`, `recall{query: <phrase>}`, `read_node: <id>`) has used the wrong channel for an unambiguous,
side-effect-free request, so processor honours it as if it were a native call, and the record's `source` says `textual`.
No other tool is ever honoured from text. An answer that is only the id of a part shown in that call, bare or after an
`id:` label (`71`, `id: 71`), is routed through the read path: on a call that offered `read_node` the loop reads it, with the
round's `source` saying `reference`, so a part already shown, as its substance or as its content, is refused as such (a part held as `unavailable` is read again and its substance retried: it is served if a substance now exists, and refused as already shown if it is still unavailable) and the turn's last call is reserved for
answering. A number that was not shown, or a shown id with any other text around it, is a reply. The description the recall clause asks for is read the same way: on a call that carried the clause, an answer that is one line and a phrase and is
unfinished (no closing character other than a letter or a digit, at least three words), or is a run of at least two words of one input line, or is one of the turn's derived queries,
is read as the recall the clause asked for, with the round's `source` saying `echo`; the next call answers as after any recall. A final answer that is not a
reply is withheld: one that came from a call asking for a tool (`toolRequest`), one that opens with a tool call processor
did not honour (`toolText`), one that opens with processor's own framing, a `===== NAME =====` line, an `id:` line followed
by a `type:` line, or a conversation label (`blockText`), or one that is only the id of a part shown in its call on a call
that offered no read (`partReference`), or one that has the shape of a query in a turn that already read such an answer as a
recall (`queryEcho`), or one that carries the model's own tool-call markup anywhere in it, such as `<tool_call`, `tool_call|>` or `<function=`, which the adapter did not turn into a call (`callMarkup`). The record keeps the text verbatim and carries `nonReply` with the kind, and `produced` is `false`, so `/runs`
answers with the fallback reply. The outcome's verdict is `withheld`, except that a curtailed turn keeps `curtailed` and
a silent one keeps `silent`. Nothing is fed back to the model and nothing is retried.

**A config can request a private note decision.** Set `"note":{"type":"thought","mode":"decision"}` for one private write-or-skip judgement through `/runs`. The response always has an empty `reply`, `produced:false`, and `noteDecision` with `state` (`abstained`, `stored`, `unlinked`, `notStored`, or `rejected`). Only `stored` and `unlinked` carry a positive `created` ID; `unlinked` means content persisted but placement is incomplete. Verbose responses also include the usual run evidence. No native tools or follow-up answering call are offered. The caller owns selection policy and evidence; valid JSON or a receipt does not establish useful learning. Model or transport failure remains an error, not an abstention. This mode cannot be combined with `responseMode:"structuredRead"`. Omit `mode` for the native behavior below; other values are rejected.

**A config can let the model write one note.** `note` is an object with required member `type` and optional `mode`: the graph node type
every note of the run is filed as, non-blank. Absent, the tool does not exist for the run, and a
deployment cannot switch it on; only the config does. With it, each judgement call that can still dispatch a tool also
offers `write_note`, whose arguments are `text`, the whole note, and optionally `about`, the id of one part of memory
the model was shown in this turn. The model chooses nothing else: processor files the note as a node of the config's
`type`, named from the first non-blank line of the text, its whitespace collapsed (cut to 80 runes), rooted at the config's root, with the text as its
content, and links it to the request's subject and, when `about` was shown this turn, to that part; an `about` that was
not shown is dropped and the note is still filed. The text must be valid UTF-8 and non-blank, with no size limit of processor's own, and
its derived name may not begin `processor-run`, which is checked ignoring case; a note that fails this is refused and nothing is filed. A turn takes at
most one note: the tool is withdrawn for the rest of the turn after any note round, whatever became of it, so no second note is offered or filed.
No tool round is replayed to the model: what a recall or read_node round retrieved joins its working memory and appears in the
context block, and of the rounds themselves it is told only a search's query and whether it brought anything and, after a note
round, one acknowledgement. Every later call of the turn, the one reserved for answering included, ends with that
acknowledgement paragraph, directly after the barren-search line when the call has one; the recall paragraph, when the call carries it, sits earlier, ahead of the conversation section or, without one, ahead of the repeated request. After a note that was filed
(`stored` or `unlinked`) it reads `You stored this note in this request: "<the note's text>". Now write your answer to the request.`;
after any other outcome it reads `Your note in this request was not stored. Now write your answer to the request.`, which names no
cause, quotes no text and does not name the tool. A note that fails does not by itself reserve the next call: that call is
reserved only when the call cap or another condition reserves it, and otherwise it is an ordinary call. The note tool is never
offered on the call reserved for answering. A note that
could not be filed does not fail the run. The types `processor-config` and `session-log` are refused as the note type,
and when the config's `filter` has a `type` key the note type must be one of its values, so a run can recall what its
config lets it write; either violation is a `400 invalid_config`. Every note round appears in the run record's
`toolCalls` with its `text`, the `about` it asked for, `aboutDropped`, the `created` node id and where it landed
(`written`: `stored`, `unlinked` or `notStored`). The system text names the tool in one neutral sentence and says
nothing about when to write or in what voice; that belongs in the config's `identity`.

The turn: fetch the subject, derive the query set described above, recall candidates against
them, assemble a byte-budgeted context block (anchor first,
then admitted candidates sorted by node id ascending, never by score), judge it against the configured
model, dispatch a tool each time the model asks for one (up to a **judgement**-call cap of 6, so at most 5
tool dispatches per run — the sixth call is reserved for answering and is issued with no tool list at all,
because the loop already knows it would not dispatch what that call asked for; the derivation call
above is not charged to this cap, so a turn makes up to **seven** model calls in all), then write the
record back to the graph as one `session-log` node linked to the subject, created with `skipEmbedding` so the graph never embeds it and no semantic search returns it (a listing, a path or a link still finds it; a note is not flagged). The node's content is
`text/markdown; charset=utf-8`: the run's own account first (the same prose `RenderSummary` renders, in
`internal/loop/summary.go`), then a blank line, a line reading exactly `---`, then the complete record as
one fenced ` ```json ` block. The record — described next — is recovered by taking the content's last
fenced `json` block and parsing it.

Up to four tools are offered on every call the loop is still willing to dispatch one from: `recall`,
which searches the same graph, `read_node`, which returns one part of memory by id (as its substance, or as its content on a run whose config selects the content form),
`write_file`, which writes one file into the run's working directory — only when a working
directory is configured — and `write_note`, which files one note of the model's own — only when the run's
config enables it, and once per turn. The system text names each in one sentence and still asks for prose, so whether a
run reaches for the file tool is a property of the model and the task, not of the prompt. `recall` alone is
urged, once, ahead of the conversation section (ahead of the repeated request when the turn has no conversation): while no search has run in the turn, a paragraph
tells the model that when none of the parts above states what the request asks for it is not to say the
information is missing but to call `recall`; after a search that brought rows it is given no
paragraph at all, because the paragraph made it search again, mostly with the same query; after one that
brought nothing new it is told so, by the query it ran, and is not given the paragraph. The paragraph is not the last
thing in the message because, placed last after the conversation, it made the model in use far more likely to
repeat one of its own earlier replies instead of answering the request; moving it reduces that repetition but does
not remove it. The barren line and the acknowledgement stay at the end. The record names
in `trailers` the search state each call was made in (`clause`, `found`, `barren`, or `none` where recall
was not offered), in `offered` the tools each call offered and in `noteAcks` which acknowledgement each call carried (`none`, `stored` or `notStored`). **A call's context is memory, not a transcript.** Every judgement call sends exactly two messages:
a system text and one user message. The system text is composed per call from the tools that call offers and from whether the turn carries a conversation section,
so a tool the call does not offer is not mentioned in it; and no tool call, error or write
confirmation is ever replayed to the model (a note round is the one exception, described above, and only as that acknowledgement), the one thing it is told of a search being its query and whether it brought anything. What a retrieval round *found* joins the turn's working memory
and is rendered into the next call's context block, once per row and never beyond the prompt ceiling (the
assembly byte budget plus one supplementary round). A row a later round returns again, unchanged, is
recorded as included with `held: true` and charged nothing. What the model *did* stays on the run
record. The
turn's **last** call offers no tool: where the call budget is spent, where recall has closed on consecutive
barren rounds, or where the loop has just **refused** a request (a part already shown, the
request's own subject, an id the graph does not hold, a part too large for one read, a recall query that is blank or longer than a phrase, a file write the working directory rejected, or a malformed call),
it reserves the next call for answering, declares no tool list and composes a system text that describes
answering alone (plus the conversation paragraph when the turn carries a conversation section), so prose is the only terminal the call can reach. A graph failure, a barren served recall and
a file write that failed on the filesystem do not reserve. Nothing about a refusal is fed back to the following call: the loop acts on it instead. No adapter may return a
tool-wanting terminal from such a call, not from a native tool field and not by recovering one from the
response text.

Response (`200`) is chat-shaped by default:

```json
{"reply": "…", "produced": true}
```

The reply is sent, complete and with a `Content-Length`, **before** the run is filed: you do not wait for the write-back, and a slow or failed write-back cannot change or delay this body. The default body therefore never carries `written`: a response carries `written` only when the filing it reports has finished, and the service never sends a predicted or pending fate. The fate of the filing goes to the operator's log (`run finished` with the receipt state and node id; `write-back failed`, `repairable orphan` or `uncollected shell` on failure). A shutdown drains a filing that is still running. `run finished` reports the wall clock of the reply **plus** the filing, so it is longer than what the caller waited.

`reply` is the model's answer verbatim when the run produced one, and is never empty except on a chosen silence (below): when the run produced
no answer — an empty or whitespace-only one, a reserved answering call that failed, a turn stopped for want
of time — it is the fixed sentence `Sorry — I couldn't put an answer together for that just now. Could you
say a bit more, or ask it another way?`, which is product text and is never sent to the model.
Every JSON body this route sends — the `200` bodies and the error envelopes — declares `Content-Type: application/json; charset=utf-8`, because Windows PowerShell 5.1's `Invoke-RestMethod` decodes a body with no declared charset as a legacy code page and garbles the dash in that sentence.
On a chosen silence the body is `{"reply": "", "produced": false, "silent": true}`: a `200` with an empty
`reply`, which tells a model that chose not to reply from a run that failed to produce one (`produced: false` and no
`silent` key, with the fallback sentence); the `silent` key is present only when it is `true`.
Whether the fallback was served is readable from the stored record's `outcome.produced`, and the stored
record is unchanged. Errors stay errors (the table below); an outage is never turned into a reply.

`POST /runs?verbose=true` returns the record described next, plus `reply`, and **waits for the filing** so that it can carry the completed receipt. A bare `?verbose` means true;
`verbose=false` or `verbose=0` is the default body; a value that is not a boolean is a `400`
`invalid_request` before any run is made.

With `?verbose=true`, the response (`200`) is the run record: the input, the instant the prompt stated (`now`, absent when it
stated none), the query and the full query set the derivation produced (`queries`, with `input` first
when it is a phrase) together with `derivationError` when that derivation failed, `inputNotPhrase` when the input was
not a phrase and so was not sent to the graph (`query` is then empty), the anchor summary, **every** candidate
retrieval returned — not only the ones kept — each with its rank, similarity, size, content hash, and
whether it was included or cut and why, the assembled block itself, the model's answer, the model id, the `build` the binary was
stamped with (absent for an unstamped binary), which adapter and endpoint served the
run's model calls (`provider`: `adapter` and `endpoint`, as the adapter itself reported them rather than as
the environment was set — with two protocols live a trace that cannot name its own transport cannot be
compared against another), every
tool round in call order (`tool`, naming which tool it was — `recall` or `writeFile`; `source`, naming how
the adapter obtained the call — `native` where the endpoint reported it in its own tool-call field,
`content` where the endpoint reported none and the adapter recovered the call from the response text,
`textual` where the answer itself opened with the name of an offered read-only retrieval tool followed by `:` or `{`,
`reference` where the answer was only the id of a part shown in that call and the loop read it as a request for that part;
absent on a round no adapter produced; for a recall round the
query and, for every row it returned — not only the admitted ones — the same
rank/id/type/name/similarity/size/content-hash/included/cut-reason columns the candidates carry; for a write
round the `path` the model asked for and the `bytes` it offered; and on either an `error` if the round was
malformed, refused or failed — no round can be *capped*, because the call that would have carried the request
is issued with no tool list at all), the run's `workspace` directory when one was opened — absent when the
run attempted no write, and never carrying what was written, which is only on disk — how many model calls were made and whether the turn's last call
was reserved for answering because the call budget was spent (`capReached`), what became of that reserved
call (`reservedCall`, absent on a run that reserved none: `state` is `unmade` where the turn stopped before
issuing it, `completed` where the endpoint answered it — whatever it answered with — and `failed` where the
call did not complete, with `error` carrying the cause on that last one alone; the three are distinguishable
from this field alone, because a run whose reserved call never happened would otherwise read exactly like one
whose reserved call answered with nothing), `offered`, one entry per model call in call order naming the tools that call offered, in the loop's names (`recall`, `readNode`, `writeFile`, `note`) and in offer order — an empty list for a call that offered none, as the reserved answering call does, and absent on a record that predates the member — token usage as one entry per model call, in call order, named for
the direction of travel (`inTokens`/`outTokens` — a `null` entry means that call reported no usage object:
either the endpoint returned none, or the call was the reserved one and failed before reaching an endpoint at
all; absent, never zero-filled), the stop reason (both the loop's own neutral value and the endpoint's raw
string), why the turn stopped where the run's own remaining time could not afford another judgement call
(`timeShortfall`, absent on every run that ended any other way), the constants that governed the run
(`limits`: candidate limit, assembly byte budget, supplementary byte budget, max model calls, and the
output budget per model call site — `derivationBudget`, `judgementBudget` and `answeringBudget`, each key absent when no output limit was sent, which is every run unless a limit was set — and the two history bounds, `historyExchangeLimit` and `historySafetyLimit`), and the sampling the run's judgement calls were made with
(`sampling`: `temperature` and `topP`, each key absent when nothing was sent for it) beside the sampling its derivation call
was made with (`derivationSampling`, the same two keys, present whenever a derivation request was issued, including one that failed or returned nothing usable, and absent on a run whose derivation request was never issued; issued means handed to the HTTP client, so a refused connection counts although no byte reached the endpoint).

**Read that as a description, not as the field list.** `Record` in `internal/loop/types.go` is the field
list; three merges have each added a key that did not reach this paragraph until someone
swept for it. To check it, read the struct's tags rather than trusting the sentence.

**`source` exists because a correct call is not always reported as one.** Against `qwen3-coder-fixed:30b`
on ollama 0.33.3 the endpoint sometimes returns `done_reason: stop` with no tool call and a complete,
correct `<function=NAME><parameter=KEY>value</parameter></function>` block left sitting in the response
text; the adapter reads that shape when, and only when, the tool-call field is empty. **A round the
fallback carried is not the same event as one the endpoint parsed**, so the record distinguishes them
rather than letting a degraded path look like a working one. A call-shaped block the adapter finds but
cannot complete is recorded as a failed tool round with its `error`, never answered as prose.

**`sampling` reports what was requested, as sent — not what the endpoint applied.** An endpoint that clamps
a value, or ignores it, yields a record that is true about the request and false about the generation. The
record can be honest about only the near side of the wire, and this is that side.

**A run can state more than one temperature, and three fields say which is which.** `perspective.temperature` is what the
config asked for, present only when it asked. `sampling` is what the run's judgement calls were sent with, read back from
the request each adapter built, so it is the config's temperature on a run that asked for one and the deployment's
otherwise. `derivationSampling` is what the derivation call was sent with, read back the same way, and it is always the
deployment's. A reader who wants the temperature of the model's reply reads `sampling`; one who wants the temperature that
produced the run's queries reads `derivationSampling`. **A record written before the field existed has none, and its
derivation was sent with `sampling`**, because before the field one client sent one sampling on every call; a later record
without it is one whose derivation request was never issued. The field is present whether the derivation succeeded, failed or
returned nothing usable. When the two
differ the run's summary line shows both, for example `temp=0.7, derivation temp=0.2`; when they agree it shows the one, as
it always did.

The verbose response carries **two keys more than the record**: `written`, the write receipt, which says
where the record was filed, and `reply`. Neither is a member of the record and neither reaches the stored
copy — a stored record is at the node it would be naming. **The record inside the stored node's last
fenced `json` block is the verbose response body minus those two keys, and nothing else differs** (DiVoid **#10904**
§8.1) — the account and the fence wrapped around the record are additions to the stored body, not a
difference within the record itself.

| `written.state` | `written.nodeId` | Meaning | What the caller does |
|---|---|---|---|
| `stored` | present | The record is at that node, bodied and linked to the subject | nothing — the ordinary outcome |
| `unlinked` | present | The record is at that node and complete; the edge to the subject is missing | nothing; the record is safe, the edge is repairable, and the operator's log names the node |
| `notStored` | absent | No node holds this record — **a `?verbose=true` response is the only copy**; the default body carries neither the record nor this receipt | request `?verbose=true` where the record matters |

A write-back failure does not fail the request: the record already carries everything of value, and the
receipt names what happened. The receipt carries no reason string — every `notStored` cause produces the
same caller decision, and the diagnosis goes to stderr.

Errors use a small closed envelope, `{"error":{"code":"...","message":"..."}}`. `code` is the stable
machine-readable classifier and keeps its meaning below. `message` is prose: for the two 502 codes it
is the class sentence followed by the cause the failure was handed — the endpoint's own sentence, or
the operating system's — bounded to 512 runes. The operator's log carries the same cause unbounded.

| Code | Status | Meaning |
|---|---|---|
| `invalid_request` | 400 | Body unparseable, `input`/`subject` missing or empty, `history` malformed, `config` present but not a positive node id, or `verbose` not a boolean |
| `config_not_found` | 404 | `config` names a node that does not exist or is not of type `processor-config` |
| `invalid_config` | 400 | The config is not the JSON object described above (`message` names the first violation), or the config carries a filter and the graph answered 400 or 414 to the turn's first recall (`message` carries the graph's own words; the filter may be the cause, a long query can be too); no model call was made to judge anything |
| `subject_not_found` | 404 | The subject id resolves to nothing |
| `graph_unavailable` | 502 | The graph could not be read, or a failure the service does not classify; `message` names the cause |
| `model_unavailable` | 502 | The model call did not complete (transport failure, non-2xx status, or an undecodable response). `message` names the model, the endpoint, the assembled request's size in bytes, the elapsed time against the silence bound that was in force, and then the cause |
| `run_deadline_exceeded` | 504 | The run did not produce an answer within the service's own ceiling. Retrying unchanged hits the same ceiling — something must change (a faster endpoint, a smaller subject, a different input) |

```sh
curl -s -X POST http://127.0.0.1:8080/runs \
  -H 'Content-Type: application/json' \
  -d '{"input":"what changed in the assembler","subject":10521}' | jq .

curl -s -X POST 'http://127.0.0.1:8080/runs?verbose=true' \
  -H 'Content-Type: application/json' \
  -d '{"input":"what changed in the assembler","subject":10521}' | jq .
```

A two-turn chat from PowerShell: the second call sends the first exchange back as `history`.

```powershell
$uri = 'http://127.0.0.1:8080/runs'
$first = 'rugenforth is attempting the ice wall in his climbing game again, third try tonight'
$one = Invoke-RestMethod -Method Post -Uri $uri -ContentType 'application/json; charset=utf-8' `
  -Body (@{ input = $first; subject = 901 } | ConvertTo-Json)
$one.reply

$history = @(@{ input = $first; reply = $one.reply })
$two = Invoke-RestMethod -Method Post -Uri $uri -ContentType 'application/json; charset=utf-8' `
  -Body (@{ input = 'So yeah ... obviously he drops instead of holding his grip'; subject = 901; history = $history } | ConvertTo-Json -Depth 4)
$two.reply
```

## Bounded native workflow recall

V2 tools can opt into `"builtin":"recall_bounded"`. Inputs are `query`, optional
`filter` (the existing recall rules), and required integer `maxBytes` of at least 256, with no upper bound. Unknown inputs are rejected before recall. Ordinary `recall` and legacy
`/runs` behavior remain unchanged; old engines reject the new builtin at load.

For example, declare this tool body and link the tool to its action using the
existing inbound `role:"tool"` reference:

```json
{"version":2,"name":"recall_memory_bounded","description":"Recall whole memory records within a byte budget.","builtin":"recall_bounded","schema":{"type":"object","properties":{"query":{"type":"string"},"filter":{"type":"object","additionalProperties":true},"maxBytes":{"type":"integer"}},"required":["query","maxBytes"],"additionalProperties":false}}
```

The action can bind `{"query":{"source":"argument","path":"query"},"maxBytes":4096}`
as its input. The illustrative 4096 budget is not a guarantee of room in the next
step. Success has this shape:

```json
{"ok":true,"value":[],"admission":{"returned":0,"admitted":0,"excludedForBytes":0,"maxBytes":4096}}
```

The bound is the complete compact Go JSON success envelope in UTF-8 bytes,
including escaping, unchanged Candidate fields and admission counters. Whole
candidates are considered in Graph order; a row that does not fit is skipped and
later rows are still considered. No clipping, summaries, score threshold or
reranking is applied. Graph still receives `count=6`; all actually returned rows
are considered. Admission metadata contains aggregate counts only. No matches
(`returned=0`) differs from all matches excluded for size (`returned>0`,
`admitted=0`). Handle these states deliberately, and branch on `ok` before
exporting `value`; Graph/encoding errors return the existing tool-error envelope.

This limits retained results after retrieval, not Graph response/decode memory
or semantic usefulness. Export wrappers and other carried fields still count
against the existing outgoing transport limit. The next judgement also charges
all incoming transport plus rendered messages, so selecting retained memory can
charge it again. Choose a residual budget with room for the actual persona,
history and other fields; the global 32768-byte guards remain unchanged.

## Authored workflow thinking

Native v2 workflows executed by `POST /process-runs` can set `thinking` independently
on each `kind:"judgement"` step. For example, a reasoning step can use
`"thinking":"medium"` while a response step uses `"thinking":false`. Boolean
`true` is also supported when the configured provider/model advertises that exact
boolean. Names are case-sensitive and must have no surrounding whitespace; null,
numbers, objects and arrays are invalid. V1, action and return steps reject the field.

Omitting the field retains the existing `think:false` request and performs no
capability lookup. An explicit Ollama control, including false, first checks the
same effective endpoint/model's `POST /api/show` `thinking.values` and `default`.
The descriptor must be valid and contain the exact requested boolean or string;
missing metadata, unsupported controls or lookup failure stop that completion
before `/api/chat`, without retry or fallback. For example, metadata advertising
`[false,"low","medium","xhigh"]` permits `"medium"` but does not permit boolean
true or the unadvertised name `"high"`. No universal effort scale or model-quality
guarantee follows from these controls. Each explicitly controlled completion adds
one metadata request; provider metadata can change between the check and chat.

The OpenAI-compatible completion adapter retains its existing `reasoning_effort:"none"`
request for omission or explicit false and rejects true or any name before HTTP.
The separate legacy `/runs` boolean config behavior is unchanged. Import and JSON
serialization preserve omission versus explicit false; old binaries reject the
new step field, so install support before publishing workflows that use it.

## Authored workflow sampling

A `kind:"judgement"` step, in a v1 or v2 definition, can set `temperature` and
`frequencyPenalty` for its own calls. Both are optional JSON numbers. `temperature`
must be at least 0 and has no upper bound in the product; `frequencyPenalty` has no
range at all, and a value the endpoint refuses surfaces as the usual completion
failure. A zero is a value, not an omission. Action, code and return steps reject
both fields.

Omitting `temperature` leaves the deployment's `PROCESSOR_MODEL_TEMPERATURE` in
force exactly as before. Omitting `frequencyPenalty` sends nothing, so the
endpoint's or modelfile's default applies. On Ollama the penalty travels as
`options.frequency_penalty`, on OpenAI-compatible endpoints as top-level
`frequency_penalty`.

Judgement trace entries carry `temperature` and `frequencyPenalty` as the adapter
put them on the wire, so a deployment default is visible too; each is absent when
none was sent. Definitions that name neither field behave as before.

A high frequency penalty can keep a model from ever stopping. The product adds no
token, time or output bound against that: the author's choice is on the trace, and
only a client disconnect, shutdown or a deployment run bound ends such a run.

## Judgement ending without an answer

A v1 or v2 judgement whose call succeeds but returns no tool call, blank content and a finish
reason other than `length` fails the run with code `no_answer` (HTTP 422, as `invalid_decision`
was). The message names the evidence and never text: `model ended its turn without an answer
(finish stop, reasoning 12827 bytes)`. A `length` finish, more than one tool call and a call
without an id stay `invalid_decision`. The engine adds no cap on tokens, time or output and
does not retry unless the judgement authors a `noAnswerRetry` policy.

Every judgement entry in the trace, successful or not, carries `finishReason` (the endpoint's
raw stop reason, `done_reason` or `finish_reason`), `reasoningBytes` (the size of the reasoning
channel the endpoint returned, `0` when none: `message.thinking` for Ollama, `message.reasoning`
for OpenAI-compatible endpoints) and `temperature` (the value sent on that call, absent when
none was sent) and `frequencyPenalty` (absent when none was sent). Other step kinds carry
none of these diagnostics or sampling values.

A `no_answer` entry also carries `reasoningRepeat`, `{"unit": 3, "count": 3950}`: the byte length
of the shortest unit (up to 256 bytes) that repeats back to back at the very end of the
reasoning, and how many times, reported from five repeats upward and absent otherwise. It is a
measurement of a degenerate repetition loop and never stops or shortens a call.

The reasoning text is measured and dropped. It is in no trace, run record, HTTP response, error
message or log line.

## Authored no-answer recovery

A judgement in v1 or v2 can set `noAnswerRetry: {"attempts": 1, "thinking": "medium"}`.
`attempts` is a positive integer with no product ceiling. At least one of
`temperature`, `frequencyPenalty` and `thinking` is required. Temperature is finite
and at least zero, frequency penalty is any finite number, and thinking is a boolean
or exact nonblank level name. The adapter checks supported thinking controls as usual.
Other step kinds reject the policy. Omitting it leaves a `no_answer` unretried.

Only `no_answer` triggers another call, up to `attempts` further calls. The engine
keeps the same messages, tools and model, overrides only the settings named in the
policy, and charges every call to the existing judgement and operator budgets.
It adds no time, token or retry ceiling. Exhausting the judgement budget ends with
`judgement_limit`; exhausting unsuccessful retries ends with `no_answer`. Other
failures are never retried. For example, an xhigh judgement can retry once at medium
without changing its temperature or penalty.

When more than one call was made, the trace has an ordered `attempts` list with each
call's outcome (`completed` or its error code), usage, effective temperature,
frequency penalty, thinking control, finish reason, reasoning byte count and, only
on `no_answer`, repetition signature. A transport failure has no reported wire
settings or response diagnostics. Top-level usage sums the reported usages;
top-level diagnostics describe the last call with a response (or are absent if the
last call failed before returning one). One call keeps the ordinary trace shape.
Reasoning text is never retained. Ollama reports the existing `think:false` wire
value when thinking is omitted; explicit controls keep their metadata validation.
Unprofiled OpenAI-compatible calls report false for their fixed `reasoning_effort:"none"`.
Profiled calls leave thinking unknown; the configured effort is not proof of suppression.
Validation warns about unchanged greedy retry sampling at temperature zero; an
omitted initial temperature makes that warning conditional on the deployment default.
The catalogue exposes the policy through the editor's existing JSON field control.

## Per-model Ollama context tokens

Set the startup registry explicitly when qwen4 should request 65,536 tokens:

```sh
PROCESSOR_OLLAMA_CONTEXT_TOKENS='{"qwen4:35b-a3b-q4_K_M":65536,"another-model:tag":32768}'
```

The second entry illustrates an independent setting. Keys match the exact selected
model ID, including case and tag; aliases need their own entries. This applies to
every Ollama `/api/chat` call from both model profiles. Native judgement/run/model
selection keeps its existing precedence; there is no per-run or per-step token-window
override. The registry is read at startup and copied into each configured client.

An unlisted model sends no `num_ctx` and uses the endpoint/modelfile behavior. The
example is configuration, not a built-in qwen4 default or evidence of active GPU
allocation. `num_ctx` counts tokens; `PROCESSOR_CONTEXT_BYTES` separately controls
Processor's rendered context bytes. Neither setting is converted into the other.

## Native workflow model selection

`POST /process-runs` accepts an optional invocation default, for example
`{"processId":123,"model":"qwen3.8:27b","arguments":{...}}`. A v2 judgement
can override it with `"model":"gemma4:latest"`. Precedence is judgement, invocation,
then configured model. Omitted or null invocation model keeps the configured default;
authored null is invalid. Present identifiers must be nonempty exact strings with
no surrounding whitespace or control characters. Authored overrides are rejected
on v1, action and return steps; an invocation default works with v1 and v2.

Explicit selection currently supports Ollama within the configured endpoint and
retains authentication, sampling and transport settings. OpenAI-compatible and
other adapters reject explicit native selection. Each run preflights its distinct
effective explicit model IDs in step-ID order using bounded `POST /api/show`
responses before any workflow action or completion, including choices on branches
that may not execute. A shadowed invocation default and a workflow without
judgements need no model lookup. Missing models or unsupported adapters return
`invalid_model`/400; metadata failures return `model_unavailable`/502; cancellation
returns `process_cancelled`/504. Selection never downloads a model or retries or
falls back to the configured model. Availability may change after preflight.

Clients and selections are local to the run. Repairs and tool continuations use
their own judgement's model choice. Explicit thinking controls are checked against
that effective model immediately before its completion; model preflight and
thinking validation are separate metadata requests. Omitting both controls adds no
HTTP requests. The legacy `/runs` model and fill behavior is unchanged.

Judgement traces add `model` and `modelSource` (`step`, `run`, or `configured`) for
the effective completion attempt, including a failed attempt. These fields describe
the requested selection, not attested weights, provider effort or successful
inference. Preflight failures have no execution trace rows. Import, stored loading
and JSON export retain authored selectors; older strict loaders reject the new
step field, so install support before publishing workflows that use it.

## Container

```sh
BUILD=$(git rev-parse HEAD)
CTX=$(mktemp -d) && git archive "$BUILD" | tar -x -C "$CTX"
docker build --build-arg PROCESSOR_BUILD="$BUILD" -t processor "$CTX"
```

Build from a `git archive` of the commit you stamp, as above, so the image holds exactly what the stamp names: a build
from a working tree with uncommitted changes would carry a commit that does not describe it.

`PROCESSOR_BUILD` is required: the image build refuses an empty value. It is stamped into the binary
and appears as the run record's `build` member (next to `model`, and so in the stored record and the
`?verbose=true` response, never in the default body), as the `build` member of `GET /health`, and on
the first line the process logs. The value is an opaque string. A binary built without it, such as
one from `go build` or `go test`, records no `build` member, leaves it out of `/health`, and logs
`build=unstamped`; an absent member means no build identity was
known, never a default.

The build stage is `golang:1.27` (matching the version pinned everywhere else in this file); the
final image is `gcr.io/distroless/static-debian12:nonroot` — no shell, no package manager, CA
certificates present for the outbound HTTPS calls to the graph and the model endpoint, running as
uid/gid 65532 rather than root. `go.mod` declares no external dependencies, so the build downloads
nothing and needs no credential.

**The image sets one default that bare-metal does not need:** `PROCESSOR_HTTP_ADDR=0.0.0.0:8080`.
The service's own default (`127.0.0.1:8080`, see the configuration table above) is correct for a
process sharing the host's network namespace and silently unreachable from outside a container — a
loopback bind never sees traffic arriving on a published port. This is not a secret and is still
overridable with `-e PROCESSOR_HTTP_ADDR=...` if the port itself needs to change.

```sh
# Linux / macOS
docker volume create processor-workspace

docker run -d --name processor \
  -p 8080:8080 \
  -e PROCESSOR_DIVOID_URL=https://divoid.example \
  -e PROCESSOR_DIVOID_KEY=xxxxxxxx \
  -e PROCESSOR_MODEL_URL=http://127.0.0.1:11434/v1 \
  -e PROCESSOR_MODEL_ID=llama-3.1-8b-instruct \
  -v processor-workspace:/data/workspace \
  -e PROCESSOR_WORKSPACE_DIR=/data/workspace \
  processor

# PowerShell
docker volume create processor-workspace

docker run -d --name processor `
  -p 8080:8080 `
  -e PROCESSOR_DIVOID_URL=https://divoid.example `
  -e PROCESSOR_DIVOID_KEY=xxxxxxxx `
  -e PROCESSOR_MODEL_URL=http://127.0.0.1:11434/v1 `
  -e PROCESSOR_MODEL_ID=llama-3.1-8b-instruct `
  -v processor-workspace:/data/workspace `
  -e PROCESSOR_WORKSPACE_DIR=/data/workspace `
  processor

# Git Bash
docker volume create processor-workspace

MSYS_NO_PATHCONV=1 docker run -d --name processor \
  -p 8080:8080 \
  -e PROCESSOR_DIVOID_URL=https://divoid.example \
  -e PROCESSOR_DIVOID_KEY=xxxxxxxx \
  -e PROCESSOR_MODEL_URL=http://127.0.0.1:11434/v1 \
  -e PROCESSOR_MODEL_ID=llama-3.1-8b-instruct \
  -v processor-workspace:/data/workspace \
  -e PROCESSOR_WORKSPACE_DIR=/data/workspace \
  processor
```

**On Windows, use the variant that matches your shell.** MSYS2's path conversion (the layer
underneath Git Bash) rewrites any argument that looks like an absolute Unix path — including the
`-e PROCESSOR_WORKSPACE_DIR=/data/workspace` value above — into a Windows path rooted at Git's own
install directory, silently: the container starts, the request still returns `200`, and the file
lands at a path like `/home/nonroot/C:/Program Files/Git/data/workspace/...` inside the container
rather than on the named volume. `MSYS_NO_PATHCONV=1` disables that rewrite for the whole command —
the same fix used for the same reason under "The Linux gate" below — or run the PowerShell variant
instead, which is not subject to MSYS path conversion at all.

**Neither secret goes in the image, in a layer, or in a default. In this bare-container example,
both arrive at `docker run` time.** Portable setup instead reads its generated private volumes.
`PROCESSOR_MODEL_KEY` is omitted deliberately, same as in the
bare-metal example: no credential, no spend. If your `PROCESSOR_DIVOID_URL` comes from
`~/.claude/secrets/.divoid-online`'s `Url=` line, strip its trailing `/api` first — that line is
shaped for direct REST calls and the boot check above rejects it verbatim for the reason given
there.

**Set `PROCESSOR_WORKSPACE_DIR` without a matching `-v`, and the image's own `VOLUME` declaration
still gives you a volume** — an anonymous one, named by hash rather than `processor-workspace`,
which survives `docker rm` unless the container was run with `--rm -v` (or removed with
`docker rm -v`) — so an omitted `-v` is *harder* to notice and recover from than it would be without
the `VOLUME` instruction, not safer. Always pair the environment variable with an explicit `-v`
naming a volume you can find again.

**The workspace is a named volume, not a bind mount, because a bind mount's host path is resolved
by whichever machine actually runs the Docker daemon, not by the machine issuing `docker run`** —
if your `docker` CLI talks to a remote or SSH-based context (`docker context ls` shows more than
`default`, or `DOCKER_HOST` is set), `-v "$(pwd)/workspace:/data/workspace"` names a path on *your*
filesystem and Docker looks for it on the *daemon's* — measured on this project's own Docker
context: it does not merely get the ownership wrong, the path does not exist at all. A named volume
has no such ambiguity: it lives entirely inside Docker's own storage on whichever host the daemon
runs, and `docker cp` (or a throwaway container) is how you look inside it regardless of where your
shell is. **If your daemon and your shell are the same machine**, a bind mount to a directory you
own is also fine and slightly more convenient to browse — just chown it to `65532:65532` first.

The same client/daemon split applies to `-p 8080:8080` above: it publishes the port on the
**daemon's** network interfaces, not the client's, so `curl http://127.0.0.1:8080/health` (the
bare-metal example earlier in this file) only reaches the containerized service when your shell and
the daemon are the same machine — against a remote or SSH `docker context`, curl the daemon host's
own address instead, on the port you gave `-p`.

The container still runs as uid/gid 65532, and a named volume Docker creates fresh (nothing by that
name existed before) is seeded from the image's `/data/workspace` directory, ownership included —
so a first-ever `docker volume create processor-workspace` above followed by `docker run` needs no
further step; **verified**: a brand-new volume mounted over that path came up owned by 65532 and
accepted a write from a `--user 65532:65532` container with no extra command. That seeding is
one-time, though — it does **not** reach a volume that already exists, so if you (like Toni) already
ran an earlier version of this image and have a `processor-workspace` volume that came up
root-owned, fix that one existing volume once:

```sh
docker run --rm -v processor-workspace:/data/workspace busybox \
  chown -R 65532:65532 /data/workspace
```

**Verified the other direction too**: re-mounting an already-existing, already-root-owned volume
into the corrected image left it root-owned and still denied the write — chowning the image's own
copy of the directory has no effect on a volume that already exists, only on one Docker is creating
for the first time. The one-line fix above works either way (freshly created or already broken) and
does not depend on that seeding behaviour at all, so it is the one command worth remembering; the
seeding is a bonus for a clean start, not the mechanism to rely on.

**The stop timeout must cover the service's configured drain grace.** For a bare container using
the default grace, use:

```sh
docker stop -t 675 <container>
```

Substitute your container's name and raise the timeout when raising the server grace. The Compose
setup uses the same `PROCESSOR_SHUTDOWN_GRACE` input for `stop_grace_period` and the server; its
packaging check guards the default against the Go minimum. There is no Dockerfile instruction for
a default stop timeout. A bare `docker stop` without an explicit timeout can kill an in-flight run
before it drains.

## Test

```sh
# unit lane, run by CI: starts no OS process, every test under 5 s
go test -count=1 -v ./...

# integration lane, run locally: adds every test that starts a process or takes 5 s or more
go test -tags integration -count=1 -v ./...
```

`-count=1` disables Go's test cache; without it a re-run can print `(cached)` and execute nothing.
A passing run prints one `ok` line per package — **thirteen at `bdd5fea`**: `cmd/condense`, `cmd/eval`,
`cmd/processor`, `internal/boot`, `internal/condense`, `internal/divoid`, `internal/eval`,
`internal/loop`, `internal/ollama`, `internal/openaicompat`, `internal/redacturl`, `internal/server`,
`internal/workspace`. **`go list ./...` owns that number, not this sentence** — run it rather than
counting the names here, which have been one short since `internal/redacturl` arrived. And
every `--- PASS:` line for each test. A `?` line is the one to watch for: it means a package shipped with
no test at all. The default suite is fully offline and hermetic: no network call, no credential, no live
graph, no live model, no spend — every
graph-facing and model-facing test runs against a local `httptest.Server`, deliberately (design §9.3): a
live model is nondeterministic, so it can never be what a per-change suite asserts against. This is also
why there is no automated model gate at any tier — see "What is and isn't verified here" below.

## Format and vet

```sh
gofmt -l .
go vet -tags integration ./...
```

Both print nothing when clean. If `gofmt -l .` lists files after a fresh checkout on Windows, check
that `.gitattributes` was honoured — it pins `*.go` and `*.md` to LF line endings regardless of the
local `core.autocrlf` setting, because a CRLF Go file compiles and tests fine while `gofmt -l` still
flags it.

## What is and isn't verified here

- **Start, serve, shut down cleanly:** proven by an automated test over a real socket
  (`internal/server/server_test.go`), and confirmed manually on this machine (build, run, `curl`
  `/health`, `200` returned).
- **Signal-triggered shutdown (`Ctrl+C` / `SIGTERM`) is covered**, by an automated test, for both
  `os.Interrupt` and `SIGTERM`, which runs in a Linux container
  (`cmd/processor/process_linux_test.go`). It builds the real binary and launches two independent child
  processes in parallel, one signal per process (`os.Interrupt` and `SIGTERM` respectively), and asserts
  exit code `0` plus the ordered `listening` / `shutdown started` / `shutdown complete` records on
  stderr for each.
- **The exit codes for the configuration-error and bind-error branches are covered by the same file**:
  a set-but-empty `PROCESSOR_HTTP_ADDR` exits `1` naming the variable, and a second instance pointed at
  an already-bound address exits `1` naming that address.
- **On a non-Linux host, the default `go test ./...` does not run these** — the file is named
  `process_linux_test.go`, so Go's toolchain excludes it at the `GOOS` level, not behind a runtime skip.
  On a Linux host the default run *does* include it. Either way, run the container command below for the
  full, host-independent certification.
- **The Linux gate:**

  ```sh
  # PowerShell
  $env:DOCKER_HOST=''
  docker run --rm -v "${PWD}:/src:ro" -w /src golang:1.27 sh -c 'go vet -tags integration ./... && go test -tags integration -count=1 ./...'

  # Git Bash
  MSYS_NO_PATHCONV=1 DOCKER_HOST= docker run --rm -v "$PWD":/src:ro -w /src golang:1.27 \
    sh -c 'go vet -tags integration ./... && go test -tags integration -count=1 ./...'
  ```

  Expects the same one-`ok`-line-per-package output as the host run under "Test" above — the package set
  is identical, the container simply also runs the Linux-only file — with no `?` and exit `0`. One
  1.32 GB `golang:1.27` image pull, once.
- **The drain is covered by an automated process-level test** (`cmd/processor/process_linux_test.go`):
  the real binary is launched against local graph and model test servers, the model endpoint is made
  slow, `SIGTERM` is sent while a run is genuinely in flight (the model server signals when it has been
  reached), and the test asserts that the caller still receives the run's reply, that the graph still
  receives the run node before the process exits, and that the process exits `0` with the ordered shutdown records. **What it does
  not establish:** that the process survives `SIGKILL` (nothing can), that a container supervisor honours
  the grace (that is a deployment flag — see "Run" above), or the grace's *value* — the run it drives is
  seconds long, and the 11 min 15 s literal is pinned by the arithmetic assertion in
  `internal/server/server_test.go` instead.
- **The run's own ceiling is covered at the handler**: a request that carries no deadline of its own
  still reaches the loop on a context bounded at ten minutes, and that ceiling stops at the answer —
  the write-back runs on a context with no deadline at all. Both are observed from a graph double
  reading `ctx.Deadline()`, so neither the bound's existence nor its value depends on waiting for it.
  Separately, the `504` path and its ordering obligation (the handler tests the run context's expiry
  *before* it classifies the error, so a deadline is never reported as an upstream `502`) are pinned
  with a caller-supplied deadline.
- **The per-run log pair is covered at both levels**: that `run started` precedes `run finished`, carries
  the input's **length** and never its text, and that `run finished` carries the receipt state and the
  wall clock. A `run started` with no matching `run finished` is the only trace a process killed mid-run
  can leave.
- **What is still not covered:** `run()`'s serve-error exit branch and a second interrupt arriving
  during the shutdown drain — both are structurally unreachable from outside the process without adding
  a slow route or a delay knob to shipping code, which is declined (design
  DiVoid **#10488** §2.4) — and the remaining drain-failure axis
  (`ReadHeaderTimeout` and shutdown-error propagation at the process level), which is a different
  instrument tracked separately as DiVoid **#10489**.
- **Mechanical context assembly (`POST /runs`, unit A):** `Assemble` is byte-pinned by an offline golden
  test (fixed candidate rows in, one exact block out), and separately: admission skips rather than
  stops, so a candidate that does not fit cuts only itself; a candidate this system wrote is cut
  before the byte test and charges nothing; every candidate is hashed and sized including the cut
  ones; the render order is by node id — a score reshuffle does not move a byte; and a run that
  admits nothing from a non-empty candidate set raises a warning on the operator log. `internal/divoid`'s three read
  operations are pinned at the wire level against a local test server, including the C30 empty-result
  discrimination (a missing subject is a `200` with an empty result, never a `404`). **Since verified live** against
  `divoid.mamgo.io`: every decode assumption held, including that the `fields` projection populates
  `content` inline rather than needing a second fetch, and that `Recall` must not re-sort what the graph
  already returned in rank order (**#10883**). A config's `updatedFrom`/`updatedTo` are pinned at the same wire level:
  they are sent as the config wrote them, and a recall with no filter sends an encoded query string
  with neither, so an unfiltered run cannot silently acquire a bound. The wire spelling is established **both** by the suite and by a
  filtered-versus-unfiltered control run against `divoid.mamgo.io`, recorded in **PR #77's body**. That
  control exists because **#13721** measured the hazard it guards against: of nine parameter names probed
  on 2026-09-12, **five were silently ignored**, each returning rows and a `total` identical to the
  unfiltered control, so each looked exactly like a filter that worked. **#13721 is the source of the
  hazard, not of PR #77's table** — they are separate probes of a moving graph taken three days apart,
  and their control totals differ accordingly. **What has not been
  done** is running *this project's own client* against the live graph under that control: the probe was
  raw REST, so the suite is the only thing coupling the spelling to `internal/divoid`.
- **The judgement step and write-back (`POST /runs`, unit B):** `internal/openaicompat` is pinned at the
  wire level against a local test server — the exact request shape (model, messages, no `max_tokens`, the one
  tool declaration), the `Authorization` header sent only when a key is configured, decoding of a
  text-only answer, a tool call, a truncated response, a refused response, and an unrecognised finish
  reason with the raw value preserved, and that a missing usage object decodes as absent rather than
  zero. `internal/loop`'s tool cycle, call cap, and every design §6.5 failure-path row (including that a
  recall failure produces no **judgement** call — since `3489a2d` the derivation call precedes retrieval and has
  already completed, so the property pinned is that `Judge` is never reached — and that a write-back failure
  does not fail the request)
  are pinned at the port level against canned graph and model doubles. `internal/divoid`'s write side (the
  three-POST sequence, the content-type header on the body POST, the bare-id body on the link POST, and
  that the adapter alone supplies the written node's type, name and edge) is pinned at the wire level,
  including every partial-failure branch: a failed create stores nothing and discards nothing, a failed
  body write discards the bodyless shell it just created and no other node, a failed link keeps the
  complete record and issues no `DELETE`, and a discard that itself fails still reports `notStored` while
  naming the surviving node on stderr. The two-artifact relationship (`cmd/processor/artifacts_test.go`)
  is asserted end-to-end: one turn through the real handler and the real graph adapter, both byte
  sequences taken, the record extracted from the stored body's last fenced `json` block, and that
  record compared key-for-key against the verbose response minus `written` and `reply`.
  **Since verified live, which the suite structurally could not do** — every success fixture was written
  from the same reading of the protocol that produced the decoder, so a misreading would be reproduced on
  both sides: two real turns against a real OpenAI-compatible endpoint, in a container, covering the
  answer path (**#10897**) and the tool path (**#10898**), where the model composed its own recall query,
  received the rows and answered out of them. Every decode assumption in `internal/openaicompat/wire.go`
  held, the endpoint's extra fields were ignored (the safe direction), and the write path landed all three
  POSTs with UTF-8 intact. It found one defect — the stored record's receipt was empty where the
  response's was not (**#10899**), since fixed by the record-fate design above. It stays a **manual**
  check rather than a gate (design §10.6): a live model is nondeterministic and cannot be what a
  per-change assertion runs against.
- **The native ollama adapter (`internal/ollama`):** pinned at the wire level against a local test
  server, from fixtures **captured off the live endpoint rather than written from a reading of the
  protocol** — the route, `stream: false` sent explicitly (omitted, the endpoint streams and the
  single-object decode fails), sampling under `options` with nothing at the request top level, no
  `num_predict` key unless a client gave a limit (then sent verbatim), the `Authorization` header sent only when a key is configured, a tool call
  whose arguments arrive as a **JSON object** rather than a string holding encoded JSON, a call read even
  though `done_reason` says `stop`, usage read off `prompt_eval_count`/`eval_count`, and the error body
  that is a bare string rather than an object.
- **The content fallback is verified by unit test and has not fired in a live harness run.** The failing
  shape is real and was reproduced here against `qwen3-coder-fixed:30b` — `done_reason: stop`, no tool
  call, and a complete `<function=…><parameter=…>` block left in the response text — and the fixtures are
  those exact bytes. But it reproduces at **short** prompts: a bare user message with one tool. The
  harness's own request, which carries the full system text and both tool schemas, parsed natively on
  every call of the live trace below. **So the fallback is a guard against a measured endpoint behaviour
  that the harness's own request shape did not provoke**, and the run record's `source` field is what will
  say if that changes — a round it carries reads `content`, never `native`.
- **The retrieval eval harness (`cmd/eval`, M2):** the corpus loader's validation is pinned rule by rule
  (a required set naming its own subject, one over the cap of three, an empty one, a missing reason or
  hash, a duplicate row id, a stratum outside the closed set), the scorer's four verdicts are pinned
  — including that *cut* and *not retrieved* are distinguished on otherwise identical rows, and that a
  moved content hash raises a stale flag rather than a verdict — and the reporter is pinned over
  hand-built results. The sweep is pinned at the port level against a graph double: that it recalls with
  the raw input verbatim, together with every pinned derivation, in one whole-graph request at the loop's own
  candidate limit and asks no second time, and that it gives every candidate slot to that one recall,
  that its dispositions equal the ones a real run produces for the same anchor and candidates, that it reads the graph and never writes to it, that a
  row whose required node no longer resolves leaves both denominators instead of scoring as a miss, and
  that a control node the retriever never surfaced exits non-zero while a control node the byte budget
  cut exits zero under a budget alarm — the pair over otherwise identical fixtures, so neither is
  satisfied by an implementation that reads the two verdicts alike. **Not verified here — and not
  verifiable by any test:** that the numbers mean anything. No corpus exists yet, and a green build
  proves the instrument works while proving nothing about what it measures (design **#10926** §15).

# Portable suitability runner

Owner brief: #40259/#40402/#40447; original measurements/projection: #40293 §2 and
#40335 Setup/Notes for U9. This replacement does **not** reproduce the lost builder
exactly. Raw-source merging, old distance semantics and historical inputs remain
unqualified. It preserves the original 16 labels and C08/C09 repeats, without
shipping their private mapping. Python 3.10+; standard library only.

Offline check (no network, model, credentials or private cases):

```sh
cd scripts
python3 -B -m unittest -v test_suitability_runner
```

## First Windows host step: read-only qualification

After root review, the host owner implements the small private adapter described
below using the existing mamgo-data/mamgo-token and authorized host-loopback
transport. This repository does not contain a qualified production adapter.
Keep it, the original case file and all credentials on Windows. Do not copy them
to Linux or DiVoid. Qualification must use actual runtime/data observations and
review receipts; saved settings or a dictionary of `True` values are insufficient.

```powershell
python -B scripts/suitability_runner.py --adapter <private-host-adapter.py> --cases <original-private-cases.json> --qualify-only
```

This command calls `qualify()` first, checks the original manifest SHA-256
`8d9fb427930c1f7a9103385d183b7dabb8765235baf9cc1254631331862273d2`, then
normalizes its labels in memory. It does not submit a process run or write results.
Original top-level keys must be `cases/contradiction_stats/seed/spread_rule`.
Do not rewrite the case file to fit the adapter. Missing tokens must raise before
any request; never print them, credential files, API responses or exceptions.
Capture mamgo-token stdout in memory; no token in argv or an interactive command.

## Private adapter interface

Implement these ordinary functions; `FakeHost` in the tests is an executable
synthetic example of the interface, not a production adapter or qualification.

- `qualify()`: read-only observations, then return `processId`, `numCtx`,
  `exactOldInputs: False`, `isolatedPublication: bool`, and `checks` with exactly
  `hostRoute/dataSchema/n2/n3/definition/projection/redaction/anchors/holdouts/health`
  all true. N2/N3 and definition checks require independent QA and the exact
  observed deployed revision. Return `revisions` keys `engine` (full Git SHA),
  `process` (live process root SHA-256), `prompts/memory/model/projection` (SHA-256
  of frozen owner-qualified artifacts/snapshots). Record actual model context.
  Hashes describe observed artifacts, not arbitrary labels or assumed settings.
- `case_map(manifest)`: return `{C01: private_row, ..., X06: private_row}` from the
  unchanged private file. The runner injects the label when calling the reader.
- `request(service, method, path, body, headers)`: return `(HTTP_status, decoded_JSON)`.
  `prod` is **GET only** through mamgo-data; `processor` is the approved Gangolf
  `processor-suitx` host-loopback relay. Its sole inference request is
  `POST /process-runs`, with `{processId, arguments}`. No raw model endpoint,
  model selection, retry or automatic resubmission. Honor the supplied X-LIMIT.
  Keep tokens, payloads and responses in memory and disable payload logging.
- `read_case(private_row, prod_get)`: use the supplied restricted GET callback;
  return `{source, jobRef, exclude, prod, guardTokens}`. Discover actual schemas
  and qualify the raw-to-normalized mapping on the host. Do not guess table
  fields, permissions, target merges, provenance, source scope or graph IDs.
- `read_prod(private_row, prod_get)`: return only `{verdict, lastscreenedat}` for
  the exact same pair. The runner checks it against the frozen baseline before
  every run, including repeats. A change pauses execution.
- `health()`: check both isolated and canonical health through existing authorized
  routes; return exactly `True` only while the host is suitable for the next run.
  No container/session restarts or installation are part of this adapter.

`prod_get(path, limit=1)` accepts only `/v1/database/<table>` or the exact
`/v1/ats/applications/history/<id>` route, at most 12 rows, and returns responses
in memory. It does not provide SQL, arbitrary URLs, write routes or permission
fallbacks. Mint/refresh auth only through the host-approved token skill.

Normalized `source` shape (all keys required; see `bundle()` in tests):

- `today`: ISO date, frozen for the campaign.
- `job`: `title/language/description`, `facts` string list, `location` with
  `country/state/city` only, and `coordinates: [lat, lon]`.
- `target`: `required/beneficial/feedback` lists of `{category,text}`, plus
  `remote/careerjumpers` scalar conditions (null means absent; false is retained).
  Resolve campaign matching profile excluding feedback, merged job profile and
  applicable feedback through the qualified host mapping. No other-job form.
- `applicant`: `entries: [{category,text,hidden?}]` including hidden entries,
  `scalars: [{category,text}]` including commute/shift/availability/etc., and
  `coordinates`. Do not normalize scalars by dropping false/zero values.
- `applicationMatchesJob`: boolean; `form: [{label,value}]`. Spread cases require
  false; matching contradiction forms only. Identity-labelled answers are removed.

The runner adds expanded requirements and R0 location/distance, numbers R/P refs,
uses floor great-circle kilometres (radius 6371 km), and redacts identifiers from
allowed text. This formula/rendering is a disclosed reconstruction, not proven
equal to the old builder or prod distance service. `guardTokens` must include
all identity spellings, contacts, below-city address components, birthdays,
nationality and private IDs found in raw inputs; strings of at least two
characters. Host qualification must remove/resolve anything this guard cannot
reliably scrub, including unusual form labels or unstructured PII. No anonymous
projection is presumed safe merely because a few known tokens were removed.

`jobRef` stays exactly `{jobNode,customerNode,title,occupation,customer}`;
nullable graph anchors and integer `exclude` IDs must be owner-qualified and
frozen. The runner never equates graph and prod IDs. #40447 scope resolution is
the graph owner's work. `prod` contains only verdict 0–4/null and lastscreenedat.

## Campaign and records: later, after host/root gates

Only after reviewed artifacts, N2/N3/native graph QA, observed isolated deployment,
and Toni's host-start instruction:

```powershell
python -B scripts/suitability_runner.py --adapter <private-host-adapter.py> --cases <original-private-cases.json> --records <new-private-run-records.jsonl>
```

Inputs for all 16 cases are frozen in memory before inference; repeats reuse the
same projection. Execution is serial: C01–C10, X01–X06, C08, C09. Three consecutive
engine failures pause; failures are recorded once, never retried by this runner.
New output files are exclusive-create; no resume/replay mechanism. Any transport,
schema or record error stops the driver. If a submission's outcome is unknown,
resolve it through the host owner before deciding anything about another attempt.
Only qualified records are emitted. Unknown error codes, HTTP/envelope mismatches,
missing successful results and contradictory completion/stop data pause after
that submission, before another inference. Successful envelopes require HTTP200
and no error; recognized failed envelopes require HTTP422 (HTTP400 for
`invalid_definition`). No-answer and engine-limit failures may omit output;
an engine-limit handler result must remain incomplete/budget-exhausted. These
failures retain their error code and never enter agreement or repeat counts.

Record parsing matches graph candidate `48be44f`/PR265: nested
`earlyVerdict.verdict` and `verdict.verdict`, result status
`completed/incomplete/contract_failure`,
`rounds.log[].accepted`, optional `examinedCovers`, and limit-result `stop`.
Convergence requires a completed result with a final valid coverage-checked zero.
Budget/contract failures stay incomplete; a provisional verdict is not completion.
The graph's `contract_failure` status is retained explicitly. Agreement and
repeat selection require qualified, error-free HTTP200 completed records with
`nothing_new`, a final coverage-checked zero and a final verdict.
These are static interface checks, not native graph/N3 acceptance.

Only numeric metrics, fixed enums, dates, labels and revision hashes are written.
No statements, messages, profiles, mapping, error text or reasoning text survive
record projection. Ordered engine attempts retain usage/effort/sampling/finish
reason/reasoning byte counts where present; missing metadata stays unavailable,
never reconstructed. Stdout gives aggregate n, exact agreement by group,
descriptive Wilson intervals and repeats. The purposive tiny sample is not an
accuracy estimate; empty xhigh vs successful medium is recovery, not a quality
comparison. Semantic fixed-point proof and exact-old-input comparability remain
false. No isolated publication is performed by this runner: the host may publish
guarded records only after separately qualifying the isolated write route.

Remaining gates: private host adapter/schema/redaction/anchor/holdout qualification;
independent runner QA; independent graph/N3 QA and deployed revision observation;
Toni host-start instruction. Artifacts and synthetic checks complete no campaign.

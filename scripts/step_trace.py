#!/usr/bin/env python3
"""Run ONE task through the built binary and print an ordered, numbered step trace of what the
turn did, reconstructed from its run record: each step with its own input and its own output.

    python scripts/step_trace.py --input "Generate a new barebones webpage and a repo for it." --subject <node-id>
    python scripts/step_trace.py --input "..." --subject <node-id> --model-url http://gangolf:12434/engines/v1 --model-id ai/qwen3-coder

One POST /runs (with ?verbose=true) is one turn and returns one record. Every step is reconstructed
from that record after the fact, so step order is inferred from the record's own structure: usage
is one entry per model call and toolCalls one entry per call that asked for a tool, both in call
order. Where the inference could be wrong, the trace says so.

Tool rounds. A round's `tool` is "recall", "writeFile", "readNode" or "note", each with its own
renderer. A round with no `tool` key is read as a recall. A round with any other `tool`, the empty
string included, is printed as UNRECOGNISED with its fields verbatim. An `error` that is one of the
loop's own refusal sentences is printed as that sentence; any other non-empty `error` is
UNRECOGNISED. Whether a refused round reached the graph is not stated. Causes the current binary no
longer writes are printed with ARCHIVE SHAPE.

Recall ranking. A current record comes from one recall over the whole graph (or the derived update
window), ranked by mean query similarity, with the anchor and every run record left out; each row's
`sources` carries its 1-based rank. Records of the earlier two-recall and fused shapes are narrated
in their own terms, including which recall returned each row; which fusion pass placed a row is
never claimed. A supplementary round carries no sources.

Budget. The anchor is charged against assemblyByteBudget before any candidate and is never cut; the
trace tests candidate admissibility against the remainder. A supplementary round's real room is not
in the record, so the trace prints supplementaryByteBudget as its most.

What the record cannot tell, and this trace therefore does not print:
  - the content of a file the run wrote (it is on disk under the run's `workspace` directory, which
    the trace names);
  - per-step timing;
  - the raw content of the anchor or of any candidate, beyond the assembled block and the answer;
  - the system prompt, and the exact bytes of any call after the first;
  - whether a refused round reached the graph;
  - whether the endpoint honoured the sampling the record reports: the SAMPLING line is what was
    requested, as sent. --temperature sets PROCESSOR_MODEL_TEMPERATURE for the traced run.

Server lifecycle (build, free port, health wait, post, drain, stop) is imported from compare.py.
Every run writes one run record to the graph, and this script names it as soon as the run completes,
before rendering, and never deletes it.

Exit 0 the run produced a record (whatever it says); 1 the run could not be made at all.
"""

import argparse
import os
import sys
import tempfile
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(Path(__file__).resolve().parent))
import compare as harness  # noqa: E402

DEFAULT_MODEL_URL = "http://gangolf:12434/engines/v1"
DEFAULT_MODEL_ID = "ai/qwen3-coder"
DEFAULT_SUBJECT = 10422

ERR_CALL_CAP_REACHED = "call cap reached"
ERR_SUPPLEMENTARY_RECALL_FAILED = "supplementary recall failed"
ERR_FILE_WRITE_FAILED = "file write failed"

ERR_NO_WORKING_DIRECTORY = "no working directory is configured"

REFUSAL_RESERVED_CALL = "the turn's last call was reserved for answering, so it offered no tool and dispatched none"
REFUSAL_RECALL_CLOSED = "recall is closed for this turn: two consecutive rounds returned nothing you had not already been shown"
REFUSAL_NO_SUCH_NODE = "no part of memory has that id"
REFUSAL_READ_OF_SUBJECT = "that id is this request's own subject, and the context block already carries it"
REFUSAL_ALREADY_SHOWN_THIS_TURN = "that part has already been shown to you in this turn"
REFUSAL_NODE_TOO_LARGE_MIDDLE = " bytes and one read carries at most "

LOOP_REFUSALS = (
    REFUSAL_RESERVED_CALL,
    REFUSAL_RECALL_CLOSED,
    REFUSAL_NO_SUCH_NODE,
    REFUSAL_READ_OF_SUBJECT,
    REFUSAL_ALREADY_SHOWN_THIS_TURN,
)

TOOL_RECALL = "recall"
TOOL_WRITE_FILE = "writeFile"
TOOL_READ_NODE = "readNode"
TOOL_NOTE = "note"

KNOWN_TOOLS = (TOOL_RECALL, TOOL_WRITE_FILE, TOOL_READ_NODE, TOOL_NOTE)

NOTE_STORED = "stored"
NOTE_UNLINKED = "unlinked"

WRITE_REJECTED_PREFIX = "write rejected: "
CUT_SELF_PRODUCED = "self-produced"
CUT_BYTE_BUDGET = "byte budget exceeded"

RECALL_SCOPE_RESERVE = 3

ENV_MODEL_TEMPERATURE = "PROCESSOR_MODEL_TEMPERATURE"

ENV_WORKSPACE_DIR = "PROCESSOR_WORKSPACE_DIR"

ROUND_DISPATCHED = "dispatched"
ROUND_REFUSED = "refused"
ROUND_CAPPED = "capped"
ROUND_DISPATCH_FAILED = "dispatch-failed"
ROUND_UNRECOGNISED = "unrecognised"

WRITE_ACCEPTED = "write-accepted"
WRITE_REFUSED = "write-refused"
WRITE_UNCONFIGURED = "write-unconfigured"
WRITE_CAPPED = "write-capped"
WRITE_FAILED = "write-failed"
WRITE_UNRECOGNISED = "write-unrecognised"

RULE = "=" * 92
THIN = "-" * 92


class TraceFailure(Exception):
    pass


def fmt_bytes(n):
    return f"{n:,} B"


def one_line(value, width):
    text = " ".join(str(value).split())
    return text if len(text) <= width else text[: width - 1] + "…"


def loop_refusal(tool_call):
    """The loop's own refusal sentence for a round it declined, on any tool, or "" when the error is
    not one of them."""
    error = tool_call.get("error") or ""
    if error in LOOP_REFUSALS:
        return error
    if REFUSAL_NODE_TOO_LARGE_MIDDLE in error:
        return error
    return ""


def classify_round(tool_call):
    """One of the ROUND_* constants for a single recall round; ROUND_UNRECOGNISED for any cause this
    script cannot name."""
    error = tool_call.get("error") or ""
    if error == "":
        return ROUND_DISPATCHED
    if loop_refusal(tool_call):
        return ROUND_REFUSED
    if error == ERR_CALL_CAP_REACHED:
        return ROUND_CAPPED
    if error == ERR_SUPPLEMENTARY_RECALL_FAILED:
        return ROUND_DISPATCH_FAILED
    return ROUND_UNRECOGNISED


def round_tool(tool_call):
    """Which tool a toolCalls[i] entry is for, as the record spells it.

    An absent `tool` field (`is None`) is a recall. A present field is returned as it stands,
    including "" and any tool this script does not know.
    """
    tool = tool_call.get("tool")
    return TOOL_RECALL if tool is None else tool


def known_tool(tool_call):
    """Whether this round's tool is one this script can narrate."""
    return round_tool(tool_call) in KNOWN_TOOLS


def round_wanted(tool_call):
    """What the round asked for, in the record's own terms, for any tool including an unknown one; a
    field the record does not carry is said to be missing, never spelled `None`."""
    tool = round_tool(tool_call)
    if tool == TOOL_RECALL:
        query = tool_call.get("query")
        if not query:
            return "wants recall, and the record carries no query for the round"
        return f"wants recall (query={query!r})"
    if tool == TOOL_READ_NODE:
        node_id = tool_call.get("nodeId")
        if node_id is None:
            return "wants to read a part, and the record carries no id for the round"
        return f"wants to read part #{node_id}"
    if tool == TOOL_WRITE_FILE:
        path = tool_call.get("path")
        if not path:
            return "wants to write, and the record carries no path for the round"
        return f"wants to write {path!r} ({fmt_bytes(tool_call.get('bytes', 0))})"
    if tool == TOOL_NOTE:
        return f"wants to file a note ({fmt_bytes(tool_call.get('bytes', 0))})"
    return f"wants the tool the record names {tool!r}"


def classify_write_round(tool_call):
    """One of the WRITE_* constants for a single write round, decided by the exact `error` string."""
    error = tool_call.get("error") or ""
    if error == "":
        return WRITE_ACCEPTED
    if error == ERR_CALL_CAP_REACHED:
        return WRITE_CAPPED
    if error == ERR_FILE_WRITE_FAILED:
        return WRITE_FAILED
    if error == ERR_NO_WORKING_DIRECTORY:
        return WRITE_UNCONFIGURED
    if error.startswith(WRITE_REJECTED_PREFIX):
        return WRITE_REFUSED
    return WRITE_UNRECOGNISED


def recall_is_single(candidates, limits):
    """True when a record was filed by a turn that asked the graph once: the sources lack the `query`
    key, none is scoped, and the limits carry no scope reserve. Any scoped source or any reserve
    dial is the two-recall shape, whichever of the two the record shows first."""
    if not recall_is_one_request(candidates):
        return False
    if "recallScopeReserve" in (limits or {}):
        return False
    return not any(source.get("scoped") for d in candidates for source in (d.get("sources") or []))


def recall_is_one_request(candidates):
    """True when a record's candidates came from the one-request recall: some source lacks the
    `query` key, which every earlier source carried. A record whose candidates carry no sources at
    all is read as the earlier shape, and a record with no candidates is not described as either."""
    return any("query" not in source for d in candidates for source in (d.get("sources") or []))


def format_sources(sources, name_query):
    """One row's `Disposition.sources` spelled as "which recall returned this, and at what rank".

    Every source the row carries is printed, in the record's order. `name_query` prints the query
    index, wanted only when the record carries more than one query.
    """
    parts = []
    for source in sources:
        rank = source.get("rank")
        if "query" not in source:
            parts.append(f"{'scoped' if source.get('scoped') else 'global'} r{rank}")
        elif source.get("scoped"):
            parts.append(f"scoped r{rank}")
        elif name_query:
            parts.append(f"unscoped q{source.get('query')} r{rank}")
        else:
            parts.append(f"unscoped r{rank}")
    return ", ".join(parts)


def render_candidate_table(dispositions, budget, attributed=False, name_query=False, reserve_from=None):
    """Render one round's candidates.

    `budget` is the cumulative ceiling the round was measured against: assemblyByteBudget less the
    anchor's size (floored at zero) for the initial round, supplementaryByteBudget for a
    supplementary round. `attributed` says whether the round records sources at all; on an
    attributed round a missing `sources` key prints as "not recorded". `reserve_from` is the first
    rank inside the slots reserved for the scoped recall, or None when it cannot be computed.
    """
    lines = []
    for d in dispositions:
        mark = "held" if d.get("held") else ("IN " if d.get("included") else "cut")
        reason = f"  ({d.get('cutReason')})" if not d.get("included") and d.get("cutReason") else ""
        sources = d.get("sources") or []
        if not attributed:
            src = ""
        elif sources:
            src = f"  src {format_sources(sources, name_query)}"
        else:
            src = "  src not recorded"
        lines.append(
            f"      {mark} rank {d.get('rank'):>2}  #{d.get('id'):<7} "
            f"{one_line(d.get('type'), 12):<12} sim {d.get('similarity', 0):.4f}  "
            f"size {d.get('size', 0):>7}  {one_line(d.get('name'), 46):<46}{src}{reason}"
        )
        if (
            attributed
            and sources
            and reserve_from is not None
            and isinstance(d.get("rank"), int)
            and d["rank"] >= reserve_from
            and not any(s.get("scoped") for s in sources)
        ):
            lines.append(
                f"           RESERVED SLOT, NOT A NEIGHBOURHOOD HIT: rank {d['rank']} is inside the "
                f"range held for the scoped recall, and the scoped recall did not return this row -- "
                f"only the unscoped one did"
            )
        if not d.get("included") and d.get("cutReason") == CUT_SELF_PRODUCED:
            lines.append(
                f"           self-produced: a run record this system wrote earlier -- the assembly that "
                f"wrote this archived record cut it before the byte budget was consulted"
            )
        if not d.get("included") and d.get("cutReason") == CUT_BYTE_BUDGET and budget is not None:
            if d.get("renderedSize", d.get("size", 0)) > budget:
                lines.append(
                    f"           UNADMITTABLE: {d.get('renderedSize', d.get('size'))} bytes alone exceeds the "
                    f"{budget}-byte budget this round was measured against; no run can ever admit "
                    f"this row regardless of rank"
                )
    return lines


def attribution_note(dispositions, single=False):
    """How STEP 2 introduces the `src` column: sources on every row, on none, or on some; "" for an
    empty candidate set."""
    if not dispositions:
        return ""

    attributed = sum(1 for d in dispositions if d.get("sources"))

    if single and attributed == len(dispositions):
        return (
            "Which recall returned each row IS recorded: the src column below is that row's "
            "Disposition.sources -- its position in the one recall's list. There is no per-query "
            "rank to print: the recall is one request over every query and the graph reports only "
            "the mean."
        )
    if attributed == len(dispositions) and recall_is_one_request(dispositions):
        return (
            "Which recall returned each row IS recorded: the src column below is that row's "
            "Disposition.sources -- the global recall, the scoped recall or both, each with the "
            "row's position in its own list. There is no per-query rank to print: each recall is "
            "one request over every query and the graph reports only the mean."
        )
    if attributed == len(dispositions):
        return (
            "Which recall returned each row IS recorded: the src column below is that row's "
            "Disposition.sources -- every recall that returned it, and at what rank -- so a row in "
            "the reserved range that the scoped recall never returned is called out as such. What "
            "sources does not say is which of fuse's three passes PLACED a row, and this trace does "
            "not claim it: a row returned by both recalls carries a scoped source wherever it sits, "
            "the slots above the reserve included."
        )
    if attributed == 0:
        return (
            "No row below carries Disposition.sources, so which recall returned each row cannot be "
            "read off this record -- it predates the field. That silence is a fact about the "
            "record's age and not about the rows: nothing here says any of them is or is not a "
            "neighbourhood hit."
        )
    return (
        f"{attributed} of {len(dispositions)} rows below carry Disposition.sources and the rest do "
        f"not -- a shape the loop does not produce, since Retrieve attributes every row it returns. "
        f"The src column reports each row exactly as the record has it, and 'not recorded' is the "
        f"record's silence about that row, never a claim that no recall returned it."
    )


def round_added(dispositions):
    """(bytes the round added to memory, rows it already held) over a round's included dispositions,
    the same two figures the Go summary prints: a held row is charged nothing."""
    added = held = 0
    for d in dispositions:
        if not d.get("included"):
            continue
        if d.get("held"):
            held += 1
            continue
        added += d.get("renderedSize", d.get("size", 0))
    return added, held


def added_phrase(dispositions):
    added, held = round_added(dispositions)
    return fmt_bytes(added) + " new" + (f", {held} already held" if held else "")


def admitted_bytes(dispositions):
    return sum(d.get("renderedSize", d.get("size", 0)) for d in dispositions if d.get("included"))


def anchor_charge_phrase(anchor_size, assembly_budget, remaining_budget):
    """Text for how much of the assembly budget the anchor consumes, or a statement that it cannot
    be said when `limits.assemblyByteBudget` is missing."""
    if assembly_budget is None:
        return "the record carries no limits.assemblyByteBudget, so the anchor's charge against it cannot be computed"
    return (
        f"this anchor consumes {fmt_bytes(anchor_size)} of the {fmt_bytes(assembly_budget)} budget, "
        f"leaving {fmt_bytes(remaining_budget)} for every candidate below -- see STEP 3"
    )


def fmt_sampling(value):
    """The number the record carries, spelled exactly as decoded: `repr`, with no conversion and no
    rounding."""
    return repr(value)


def sampling_lines(record, temperature_requested):
    """The SAMPLING block: what the record says was put on the wire.

    A record with no `sampling` object, a `sampling` object with neither member set, and a member
    with a value are three different statements, and a missing field never prints as 0.
    """
    sampling = record.get("sampling")
    if sampling is None:
        lines = [
            "SAMPLING: this record carries no sampling object at all -- it was written before the "
            "run record had the field. What that run sent for temperature or top_p cannot be read "
            "off it, and this trace does not invent it."
        ]
        temperature = None
    else:
        temperature = sampling.get("temperature")
        top_p = sampling.get("topP")
        if temperature is None and top_p is None:
            lines = [
                "SAMPLING: nothing sent -- the record's sampling object carries neither temperature "
                "nor top_p, so both were left to whatever the endpoint's own default is. What that "
                "default is, the record cannot say: it reports the near side of the wire only."
            ]
        else:
            temp_text = (
                f"temperature {fmt_sampling(temperature)}" if temperature is not None
                else "temperature not sent"
            )
            top_p_text = (
                f"top_p {fmt_sampling(top_p)}" if top_p is not None
                else "top_p not sent (omitted from the request entirely, never sent as 0)"
            )
            lines = [
                f"SAMPLING: {temp_text}, {top_p_text}. This is what was REQUESTED, AS SENT -- not "
                f"what the endpoint applied. An endpoint that clamps a value, or ignores it, yields "
                f"a record true about the request and false about the generation, and nothing on "
                f"this side of the wire can see which happened."
            ]
        if temperature == 0:
            lines.append(
                "          temperature 0 is greedy decoding: IF the endpoint honours it, the sampler "
                "stops being a source of run-to-run variation. That is the whole of the claim -- it "
                "is not a claim that this run repeats."
            )

    if temperature_requested is not None:
        lines.append(
            f"          --temperature {temperature_requested} was passed to this script, which set "
            f"{ENV_MODEL_TEMPERATURE} for this run; the SAMPLING line above is the record's own "
            f"account of what the client sent, read back rather than restated from the flag."
        )
        if sampling is not None and temperature != temperature_requested:
            lines.append(
                f"          MISMATCH: the record reports {temperature!r}, not the "
                f"{temperature_requested!r} this script asked for. The request did not reach the "
                f"client the way this script assumes it does -- trust the record, not the flag."
            )
    return lines


def provider_lines(record):
    """The PROVIDER block: which adapter and which endpoint the record says served this run, read off
    the record, never off argv; a record without `provider` says so."""
    provider = record.get("provider") or {}
    adapter = provider.get("adapter")
    endpoint = provider.get("endpoint")
    if not adapter and not endpoint:
        return [
            "PROVIDER  not recorded -- this record predates run attribution, so which adapter and "
            "endpoint produced it cannot be read off the record and must not be inferred."
        ]
    return [f"PROVIDER  adapter {adapter!r}  endpoint {endpoint!r}  (as the adapter reported them)"]


def source_lines(tool_call):
    """How the adapter came by this round's tool call, when the record says.

    `native`: the endpoint's own tool-call field. `content`: recovered from the response text
    because the endpoint reported none. `textual`: written as the opening of the answer text and
    dispatched because it named an offered read-only retrieval tool. `reference`: an answer that was
    only the id of a part shown in that call, read as a request for that part. `echo`: an answer to
    the recall clause shaped like a query, read as that recall. `structured`: an answer that was only
    a JSON object matching the response contract (a read, the recall, or the note decision). Absent
    means the record predates the field; an unknown value is stated as unknown.
    """
    source = (tool_call or {}).get("source")
    if source == "native":
        return []
    if source == "content":
        return [
            f"{'':<24} note: this call was NOT reported by the endpoint. It was recovered from the "
            f"response TEXT by the adapter's fallback. The run acted, but the endpoint's own tool "
            f"parsing did not fire -- read this as a degraded path, not a working one."
        ]
    if source == "textual":
        return [
            f"{'':<24} note: this call was written as the opening of the model's answer text, not "
            f"reported by the endpoint. The adapter recovered it and the loop dispatched it because it "
            f"named an offered read-only retrieval tool."
        ]
    if source == "reference":
        return [
            f"{'':<24} note: the model wrote no call. Its answer was only the id of a part shown in "
            f"that call, and the loop read it as a request for that part."
        ]
    if source == "echo":
        return [
            f"{'':<24} note: the model wrote no call. Its answer to the recall clause had the shape of a "
            f"query rather than a reply, and the loop read it as the recall the clause asked for."
        ]
    if source == "structured":
        return [
            f"{'':<24} note: the model wrote no call. Its whole answer was a JSON object matching the "
            f"response contract, and the loop validated it and took its decision from it."
        ]
    if source:
        return [
            f"{'':<24} note: this round records the call source {source!r}, which this script does not "
            f"know how to read."
        ]
    return [
        f"{'':<24} note: this round records no call source; the record predates the field, so "
        f"whether the endpoint reported the call cannot be told from it."
    ]


def render_trace(record, model_url, model_id, temperature_requested):
    """Pure function: every value comes from `record`, plus display-only context the record cannot
    carry (the endpoint address and the --temperature this script was asked for)."""
    task_text = record.get("input", "")
    subject = record.get("subject")

    step = [0]

    def head(label):
        step[0] += 1
        return f"STEP {step[0]:<2} {label:<15}"

    out = []
    out.append(RULE)
    out.append(f"TRACE  subject #{subject}  model {model_id} @ {model_url}")
    out.extend(provider_lines(record))
    out.append(RULE)
    out.append("TASK (verbatim, this is exactly what the record's own Input field carries):")
    out.append(THIN)
    out.append(task_text)
    out.append(THIN)
    out.extend(sampling_lines(record, temperature_requested))
    out.append("")

    anchor = record.get("anchor") or {}
    anchor_size = anchor.get("renderedSize", anchor.get("size", 0))
    limits = record.get("limits") or {}
    assembly_budget = limits.get("assemblyByteBudget")
    remaining_budget = None if assembly_budget is None else max(assembly_budget - anchor_size, 0)

    out.append(f"{head('anchor')} input: subject id #{subject}")
    out.append(
        f"{'':<24} output: #{anchor.get('id')} {anchor.get('type')} "
        f"{anchor.get('name')!r}  {fmt_bytes(anchor_size)}  "
        f"hash {one_line(anchor.get('contentHash'), 16)}"
    )
    out.append(
        f"{'':<24} note: the anchor is never CUT -- its substance (or the unavailable line when it has "
        f"none) always reaches the model (internal/loop/assemble.go's renderBlock writes it first, "
        f"unconditionally) -- but it IS CHARGED against the assembly budget before any candidate is "
        f"considered (remaining := budget - len(anchor.Substance), floored at zero). "
        f"{anchor_charge_phrase(anchor_size, assembly_budget, remaining_budget)}. Its raw text is "
        f"not itself in the record -- only this summary and, indirectly, whatever of it survives "
        f"inside the block below."
    )
    out.append("")

    candidates = record.get("candidates") or []
    candidate_limit = limits.get("candidateLimit")
    admitted_count = sum(1 for c in candidates if c.get("included"))
    name_query = len(record.get("queries") or []) > 1
    out.append(f"{head('recall')} input: query={record.get('query')!r} (the task input, verbatim -- no rewrite, no model in the path)")
    single = recall_is_single(candidates, limits)
    sources_note = attribution_note(candidates, single)
    if not candidates:
        reserve_from = None
        rank_note = (
            "no candidate came back, so there is no ranking to describe and this record does not say "
            "which retrieval shape asked for one."
        )
    elif single:
        reserve_from = None
        rank_note = (
            f"one recall, one request over every query against the whole graph or the derived "
            f"window, and every slot of the candidate limit goes to it. The graph ranked the "
            f"nodes by mean similarity and left out the anchor and the run records before counting. "
            f"The rows below are ordered by similarity, and sim is the mean over the queries."
            + (f" {sources_note}" if sources_note else "")
        )
    elif recall_is_one_request(candidates):
        reserve_from = None
        reserve = limits.get("recallScopeReserve")
        reserve_note = f" Up to {reserve} slots go to rows only the scoped list holds." if reserve is not None else ""
        rank_note = (
            f"two recalls, each one request over every query: the global one over the whole graph and "
            f"the scoped one inside the subject's two-hop neighbourhood. The graph ranked each by mean "
            f"similarity and left out the anchor and the run records before counting.{reserve_note} The rows "
            f"below are then ordered by similarity, so a row's position does not say which recall placed "
            f"it -- the src column does, and sim is the mean over the queries."
            + (f" {sources_note}" if sources_note else "")
        )
    elif candidate_limit is not None:
        fused_slots = max(candidate_limit - RECALL_SCOPE_RESERVE, 0)
        reserve_from = fused_slots + 1
        rank_note = (
            f"a turn always issues exactly one query, so the reciprocal-rank fusion step "
            f"(internal/loop/retrieve.go's fuse/fuseByReciprocalRank) is a no-op over it -- rows 1-"
            f"{fused_slots} below are that one UNSCOPED recall's own plain-similarity order, minus "
            f"the anchor, which fuse excludes from its own candidate set. The last "
            f"{RECALL_SCOPE_RESERVE} slots ({reserve_from}-{candidate_limit}) "
            f"are RESERVED FOR a second recall scoped to the anchor's two-hop neighbourhood (subject "
            f"+ its linked nodes) -- which is not the same as filled from it: fuse takes unseen "
            f"scoped rows up to the reserve and then fills whatever the scope left over from the "
            f"unscoped list AGAIN, continuing its plain-similarity order."
            + (f" {sources_note}" if sources_note else "")
            + f" Fusion across multiple queries only does real work in cmd/eval, which passes more "
            f"than one -- it never touches the order here"
        )
    else:
        reserve_from = None
        rank_note = (
            f"the record carries no limits.candidateLimit, so the fused/scoped split point cannot be "
            f"computed; see the module docstring's RECALL RANKING section for the mechanism."
            + (f" {sources_note}" if sources_note else "")
        )
    out.append(
        f"{'':<24} output: {len(candidates)} candidate(s) returned (limit {candidate_limit}); {rank_note}"
    )
    out.extend(
        render_candidate_table(
            candidates, remaining_budget, attributed=True, name_query=name_query, reserve_from=reserve_from
        )
    )
    out.append("")

    block = record.get("block", "")
    block_size = len(block.encode("utf-8"))
    cand_bytes = admitted_bytes(candidates)
    framing = block_size - anchor_size - cand_bytes
    cut_tally = {}
    for c in candidates:
        if not c.get("included"):
            reason = c.get("cutReason") or "(no reason given)"
            cut_tally[reason] = cut_tally.get(reason, 0) + 1
    out.append(
        f"{head('assemble')} input: anchor ({fmt_bytes(anchor_size)}, charged at its rendered size) + "
        f"{len(candidates)} candidate(s); "
        f"{anchor_charge_phrase(anchor_size, assembly_budget, remaining_budget)}"
    )
    out.append(
        f"{'':<24} output: {admitted_count} of {len(candidates)} admitted, block {fmt_bytes(block_size)} "
        f"(anchor {fmt_bytes(anchor_size)} + candidates {fmt_bytes(cand_bytes)} + framing {fmt_bytes(framing)})"
    )
    if cut_tally:
        tally_text = ", ".join(f"{count}x {reason}" for reason, count in sorted(cut_tally.items(), key=lambda kv: -kv[1]))
        out.append(f"{'':<24} cut reasons: {tally_text}")
    if candidates and admitted_count == 0:
        out.append(
            f"{'':<24} SHUTOUT: assembly admitted nothing from a non-empty candidate set -- the block "
            f"below carries the anchor alone. internal/loop/turn.go logs this as a WARN to stderr "
            f"(not visible in the record itself; the record shows it only via this arithmetic)."
        )
    out.append("")
    out.append(f"{'':<24} BLOCK SENT TO THE MODEL, {fmt_bytes(block_size)}, verbatim:")
    out.append(THIN)
    out.append(block)
    out.append(THIN)
    out.append("")

    tool_calls = record.get("toolCalls") or []
    usage = record.get("usage") or []
    model_calls = record.get("modelCalls") or 0
    cap_reached = bool(record.get("capReached"))
    stop_reason = record.get("stopReason") or {}
    supplementary_budget = limits.get("supplementaryByteBudget")

    if model_calls == 0 and tool_calls:
        out.append(
            f"NOTE: modelCalls is 0 but the record carries {len(tool_calls)} toolCalls entr"
            f"{'y' if len(tool_calls) == 1 else 'ies'} -- a shape the loop should not be able to "
            f"produce (every recall round is dispatched from inside the model-call loop). Printed "
            f"here explicitly rather than silently iterating zero times, which would otherwise drop "
            f"these rounds from the trace with no trace of the drop itself."
        )
        out.append("")

    for i in range(model_calls):
        call_no = i + 1
        u = usage[i] if i < len(usage) else None
        prompt_desc = f"{u['inTokens']} tok in" if u else "usage not reported"
        wanted_tool = i < len(tool_calls)
        tc = tool_calls[i] if wanted_tool else None
        out_tok = f"{u['outTokens']} tok" if u else "? tok"

        if i == 0:
            block_desc = f"block ({fmt_bytes(block_size)})"
        else:
            block_desc = f"block (the {fmt_bytes(block_size)} block plus the rows earlier rounds found)"
        out.append(
            f"{head('model call ' + str(call_no))} input: system + {block_desc} + "
            f"task input [{prompt_desc}]"
        )

        if not wanted_tool:
            out.append(
                f"{'':<24} output: {stop_reason.get('reason')!r} (endpoint raw={stop_reason.get('raw')!r}). "
                f"out={out_tok}"
            )
            out.append("")
            continue

        out.extend(source_lines(tc))
        out.extend(round_lines(head, tc, out_tok, limits, candidate_limit, supplementary_budget))

    out.extend(workspace_lines(record))
    answer = record.get("answer", "")
    answer_bytes = len(answer.encode("utf-8"))
    written = record.get("written") or {}
    out.append(RULE)
    out.append(
        f"RESULT  answer {fmt_bytes(answer_bytes)}, {model_calls} model call(s), "
        f"capReached={cap_reached}, {reserved_call_phrase(record)}, "
        f"stopReason={stop_reason.get('reason')!r}, receipt={written.get('state')!r}"
        + (f", node #{written.get('nodeId')}" if written.get("nodeId") else "")
    )
    out.append(RULE)
    out.append("ANSWER, full text, verbatim:")
    out.append(THIN)
    out.append(answer)
    out.append(THIN)

    return "\n".join(out)


def round_lines(head, tool_call, out_tok, limits, candidate_limit, supplementary_budget):
    """Every line for one tool round: the loop's refusal sentences first, then the narrated tools by
    name, then the unrecognised arm. Nothing falls through into another tool's renderer."""
    refusal = loop_refusal(tool_call)
    if refusal:
        return refused_round_lines(tool_call, out_tok, refusal)

    tool = round_tool(tool_call)
    if tool == TOOL_WRITE_FILE:
        return write_round_lines(head, tool_call, out_tok, limits)
    if tool == TOOL_READ_NODE:
        return read_round_lines(head, tool_call, out_tok, supplementary_budget)
    if tool == TOOL_NOTE:
        return note_round_lines(head, tool_call, out_tok)
    if tool == TOOL_RECALL:
        return recall_round_lines(head, tool_call, out_tok, limits, candidate_limit, supplementary_budget)
    return unrecognised_round_lines(tool_call, out_tok)


def refused_round_lines(tool_call, out_tok, refusal):
    """A round the loop declined, printed as its own sentence; no tool-call step follows."""
    return [
        f"{'':<24} output: {round_wanted(tool_call)}, and the LOOP refused the round in its own "
        f"words -- {refusal!r}. That sentence is what the record carries for the call it spent, "
        f"and it is the whole of what the record says about the refusal. out={out_tok}",
        "",
    ]


def unrecognised_round_lines(tool_call, out_tok, reason=None):
    """A round this script cannot narrate, printed as the record's fields as they stand.

    `reason` names a field a known tool's renderer needs and the round lacks, such as a read with
    no id or a write with no path.
    """
    results = tool_call.get("results") or []
    fields = {key: value for key, value in tool_call.items() if key != "results"}
    if reason is None:
        reason = (
            f"the tool is not one of {', '.join(repr(t) for t in KNOWN_TOOLS)}"
            if not known_tool(tool_call)
            else "the cause is not one this file knows"
        )
    return [
        f"{'':<24} output: {round_wanted(tool_call)}. THIS SCRIPT CANNOT NARRATE THIS ROUND -- "
        f"{reason}. out={out_tok}",
        f"{'':<24} the record's own fields for it, verbatim: {fields!r}",
        f"{'':<24} it carries {len(results)} result row(s). Nothing is claimed here about what the "
        f"round did or whether it reached the graph: the record does not say and this script will "
        f"not guess. Read internal/loop/turn.go and teach this file the tool and the cause.",
        "",
    ]


def note_round_lines(head, tool_call, out_tok):
    """The model-call output line and, where a note was filed, the tool-call step for a note round.

    A non-empty `error` is printed as the record's own cause and the round is said to have filed
    nothing.
    """
    wanted = round_wanted(tool_call)
    error = tool_call.get("error") or ""
    if error:
        return [
            f"{'':<24} output: {wanted}, and NO NOTE WAS FILED -- the record's cause, verbatim: "
            f"{error!r}. out={out_tok}",
            "",
        ]

    written = tool_call.get("written")
    created = tool_call.get("created")
    if written not in (NOTE_STORED, NOTE_UNLINKED) or created is None:
        return unrecognised_round_lines(
            tool_call,
            out_tok,
            reason="the tool is the note tool but the record carries no filed state and node id for "
            "a round with no error, and a note round cannot be narrated as filed without them",
        )

    about = tool_call.get("about")
    if about is None:
        link_phrase = "linked to the subject"
    elif tool_call.get("aboutDropped"):
        link_phrase = (
            f"linked to the subject only: the model named part #{about}, which had not been shown "
            f"in this turn, so that link was dropped"
        )
    else:
        link_phrase = f"linked to the subject and to part #{about}"

    lines = [
        f"{'':<24} output: {wanted}. out={out_tok}",
        "",
        f"{head('tool call')} input: write_note(text={fmt_bytes(tool_call.get('bytes', 0))}) -- "
        f"one note of the model's own, not a search",
    ]
    if written == NOTE_STORED:
        lines.append(f"{'':<24} output: filed as node #{created}, {link_phrase}")
    else:
        lines.append(
            f"{'':<24} output: filed as node #{created} with its text, but at least one link FAILED "
            f"({link_phrase} was the intent): a repairable orphan, kept"
        )
    lines.append(
        f"{'':<24} note: a note round returns no rows and adds nothing to what the model is shown; "
        f"the loop withdraws the note tool for the rest of the turn."
    )
    lines.append(f"{'':<24} text: {one_line(tool_call.get('text', ''), 200)!r}")
    lines.append("")
    return lines


def read_round_lines(head, tool_call, out_tok, supplementary_budget):
    """The model-call output line and the tool-call step for a served addressed read, a fetch by id;
    any error still present goes to the unrecognised arm."""
    if tool_call.get("error"):
        return unrecognised_round_lines(tool_call, out_tok)

    node_id = tool_call.get("nodeId")
    if node_id is None:
        return unrecognised_round_lines(
            tool_call,
            out_tok,
            reason="the tool is the addressed read but the record carries no id for the round, and "
            "a read with no id cannot be narrated as a fetch of anything",
        )

    results = tool_call.get("results") or []
    kept = sum(1 for r in results if r.get("included"))
    lines = [
        f"{'':<24} output: {round_wanted(tool_call)}. out={out_tok}",
        "",
        f"{head('tool call')} input: read_node(id={node_id}) -- one part fetched by "
        f"the id the model named, not a search",
    ]
    lines.append(
        f"{'':<24} output: {len(results)} row(s) returned, {kept} admitted ({added_phrase(results)}), "
        f"within at most {fmt_bytes(supplementary_budget or 0)}"
    )
    if results:
        lines.append(
            f"{'':<24} note: an addressed read is ONE Graph.Node handed straight to admit (turn.go's "
            f"dispatchRead) -- no query, no ranking and no fusion, so "
            f"the row is here because the model named its id, not because it scored. It carries no "
            f"recall sources and none is shown for it."
        )
    lines.extend(render_candidate_table(results, supplementary_budget))
    lines.append("")
    return lines


def recall_round_lines(head, tool_call, out_tok, limits, candidate_limit, supplementary_budget):
    """The model-call output line and, where one happened, the tool-call step for a recall round."""
    category = classify_round(tool_call)
    if category == ROUND_REFUSED:
        return refused_round_lines(tool_call, out_tok, loop_refusal(tool_call))
    if category == ROUND_UNRECOGNISED:
        return unrecognised_round_lines(tool_call, out_tok)

    lines = []
    if category == ROUND_CAPPED:
        lines.append(
            f"{'':<24} output: {round_wanted(tool_call)}, but the model-call cap "
            f"(MaxModelCalls={limits.get('maxModelCalls')}) was reached -- NOT dispatched, counted "
            f"only. ARCHIVE SHAPE: the cause this reads is one turn.go no longer writes. out={out_tok}"
        )
    elif category == ROUND_DISPATCH_FAILED:
        lines.append(
            f"{'':<24} output: {round_wanted(tool_call)}, dispatched, but the supplementary recall "
            f"call itself FAILED with its reason scrubbed off this surface. ARCHIVE SHAPE: the cause "
            f"this reads is one turn.go no longer writes. out={out_tok}"
        )
    else:
        lines.append(f"{'':<24} output: {round_wanted(tool_call)}. out={out_tok}")
    lines.append("")

    if category != ROUND_DISPATCHED:
        return lines

    results = tool_call.get("results") or []
    kept = sum(1 for r in results if r.get("included"))
    lines.append(
        f"{head('tool call')} input: recall(query={tool_call.get('query')!r}, "
        f"limit={candidate_limit}, scope=nil -- whole graph, deliberately unscoped)"
    )
    lines.append(
        f"{'':<24} output: {len(results)} candidate(s) returned, {kept} admitted "
        f"({added_phrase(results)}), within at most {fmt_bytes(supplementary_budget or 0)}"
    )
    if results:
        lines.append(
            f"{'':<24} note: a supplementary round is ONE unscoped Graph.Recall handed "
            f"straight to admit (turn.go's dispatchRecall) -- no second query, no scope, no "
            f"reserve and no fusion -- so these rows carry no recall sources and none is "
            f"shown for them. That is the round's construction, not a gap in this record."
        )
    lines.extend(render_candidate_table(results, supplementary_budget))
    lines.append("")
    return lines


def reserved_call_phrase(record):
    """The turn's reserved answering call, as the record spells its state; absent means the record
    predates the field."""
    reserved = record.get("reservedCall")
    if not isinstance(reserved, dict):
        return "reservedCall absent -- the record predates the field"
    state = reserved.get("state")
    error = reserved.get("error")
    return f"reservedCall={state!r}" + (f" ({error!r})" if error else "")


def write_round_lines(head, tool_call, out_tok, limits):
    """The model-call output line and, where one happened, the tool-call step for a write round."""
    path = tool_call.get("path")
    size = tool_call.get("bytes", 0)
    category = classify_write_round(tool_call)
    lines = []

    if category == WRITE_UNRECOGNISED:
        return unrecognised_round_lines(tool_call, out_tok)

    if category != WRITE_CAPPED and not path:
        return unrecognised_round_lines(
            tool_call,
            out_tok,
            reason="the tool is the file write but the record carries no path for the round, and a "
            "write with no path cannot be narrated as a file",
        )

    if category == WRITE_CAPPED:
        lines.append(
            f"{'':<24} output: {round_wanted(tool_call)}, but the model-call cap "
            f"(MaxModelCalls={limits.get('maxModelCalls')}) was reached -- NOT dispatched, counted "
            f"only. Nothing was written. ARCHIVE SHAPE: the cause this reads is one turn.go no "
            f"longer writes. out={out_tok}"
        )
        lines.append("")
        return lines

    lines.append(f"{'':<24} output: {round_wanted(tool_call)}. out={out_tok}")
    lines.append("")
    lines.append(f"{head('tool call')} input: write_file(path={path!r}, {fmt_bytes(size)})")

    if category == WRITE_ACCEPTED:
        lines.append(
            f"{'':<24} output: ACCEPTED -- {fmt_bytes(size)} written to {path!r} inside the run's "
            f"working directory. A FILE NOW EXISTS ON DISK."
        )
    elif category == WRITE_REFUSED:
        lines.append(
            f"{'':<24} output: REFUSED by the path rules -- {tool_call.get('error')!r}. Nothing was "
            f"written. The sentence is recorded on the round; the loop does not feed it back to the model."
        )
    elif category == WRITE_UNCONFIGURED:
        lines.append(
            f"{'':<24} output: REFUSED -- {tool_call.get('error')!r}. The service was started "
            f"without PROCESSOR_WORKSPACE_DIR, so no run can write anything; this is an operator "
            f"condition, not the model's."
        )
    else:
        lines.append(
            f"{'':<24} output: the write reached the working directory and FAILED, with its reason "
            f"scrubbed off this surface and left in the server's stderr log. Nothing was written. "
            f"ARCHIVE SHAPE: the cause this reads is one turn.go no longer writes."
        )

    lines.append("")
    return lines


def workspace_lines(record):
    """What the run did to disk, named once, where a reader looking for the file will find it."""
    workspace = record.get("workspace")
    writes = [tc for tc in (record.get("toolCalls") or []) if round_tool(tc) == TOOL_WRITE_FILE]
    if not writes and not workspace:
        return []

    accepted = [tc for tc in writes if classify_write_round(tc) == WRITE_ACCEPTED]
    lines = [RULE]
    if workspace:
        lines.append(f"WORKSPACE  {workspace}")
    else:
        lines.append("WORKSPACE  none -- no working directory was ever opened for this run")
    lines.append(
        f"           {len(writes)} write attempt(s), {len(accepted)} accepted. "
        + (
            "Files on disk: " + ", ".join(repr(tc.get("path")) for tc in accepted)
            if accepted
            else "NO FILE WAS WRITTEN."
        )
    )
    return lines


def apply_temperature(env, temperature):
    """Set PROCESSOR_MODEL_TEMPERATURE in `env` from --temperature, mutating and returning `env`;
    absent the flag, `env` is returned unchanged."""
    if temperature is None:
        return env
    env[ENV_MODEL_TEMPERATURE] = repr(float(temperature))
    return env


def announce_written(record):
    """Print what this run wrote to the graph, before the trace is rendered and unconditionally."""
    written = record.get("written") or {}
    if written.get("nodeId"):
        print(
            f"GRAPH: wrote run record #{written['nodeId']} ({written.get('state')!r}) -- named here "
            f"in case rendering below fails; this script never deletes it."
        )
    else:
        print(f"GRAPH: no run record stored (state={written.get('state')!r})")


def run_one(model_url, model_id, model_key, divoid_url, divoid_key, task_text, subject, temperature, workspace):
    env = apply_temperature(
        harness.child_env(model_url, model_id, model_key, divoid_url, divoid_key), temperature
    )
    env[ENV_WORKSPACE_DIR] = workspace
    print(f"workspace {workspace} (created here, never deleted -- look in it for what the run wrote)")

    with tempfile.TemporaryDirectory(prefix="processor-trace-", ignore_cleanup_errors=True) as tmp:
        binary = Path(tmp) / ("processor.exe" if os.name == "nt" else "processor")
        log_path = Path(tmp) / "server.log"
        log = None
        proc = None
        in_flight = False
        try:
            harness.build(binary)
            port = harness.free_port()
            env["PROCESSOR_HTTP_ADDR"] = f"127.0.0.1:{port}"
            print(f"model {model_id} at {model_url}, graph {divoid_url}, server on 127.0.0.1:{port}")

            log = open(log_path, "wb")
            proc = harness.start_server(binary, env, log)
            harness.wait_for_health(proc, port, log_path)

            in_flight = True
            record = harness.post_run(port, task_text, subject)
            in_flight = False

            announce_written(record)
            return render_trace(record, model_url, model_id, temperature)
        finally:
            if proc is not None:
                harness.stop_server(proc, log_path, in_flight)
            if log is not None:
                log.close()


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--input", required=True, help="the task text, sent verbatim as the run's input")
    parser.add_argument("--subject", type=int, default=DEFAULT_SUBJECT, help=f"subject node id (default {DEFAULT_SUBJECT})")
    parser.add_argument("--model-url", default=os.environ.get("PROCESSOR_MODEL_URL", DEFAULT_MODEL_URL))
    parser.add_argument("--model-id", default=os.environ.get("PROCESSOR_MODEL_ID", DEFAULT_MODEL_ID))
    parser.add_argument("--model-key", default=os.environ.get("PROCESSOR_MODEL_KEY", ""))
    parser.add_argument(
        "--workspace", default=None,
        help="root the run's working directory is created beneath; defaults to a fresh directory "
             "this script creates and never deletes. Whatever the run writes lands under it and "
             "survives the process, which is what makes 'did a file appear?' answerable",
    )
    parser.add_argument(
        "--temperature", type=float, default=None,
        help=f"sets {ENV_MODEL_TEMPERATURE} for this run; omit to leave the environment alone and "
             f"take the binary's own default (0). The trace reports the sampling the record says was "
             f"sent, not this flag -- and says what that can and cannot claim",
    )
    return parser.parse_args()


def main():
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    args = parse_args()

    try:
        divoid_url, divoid_key = harness.graph_credentials()
    except harness.CompareFailure as err:
        print(f"FAIL: {err}")
        return 1

    try:
        workspace = args.workspace or tempfile.mkdtemp(prefix="processor-workspace-")
        trace = run_one(
            args.model_url, args.model_id, args.model_key,
            divoid_url, divoid_key, args.input, args.subject, args.temperature, workspace,
        )
    except harness.CompareFailure as err:
        print(f"FAIL: {err}")
        return 1
    except KeyboardInterrupt:
        print("FAIL: interrupted")
        return 1

    print(trace)
    return 0


if __name__ == "__main__":
    sys.exit(main())

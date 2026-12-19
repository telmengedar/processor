#!/usr/bin/env python3
"""Unit tests for the pure functions in step_trace.py -- classify_round, render_candidate_table,
render_trace, announce_written -- run offline, over plain dicts, no build/server/model/graph.

    python scripts/test_step_trace.py
    python -m unittest scripts.test_step_trace -v

Prose this script prints is tested by reading the printed output. Where a test pins a formatting
or predicate decision, its fixture is chosen to discriminate the shipped implementation from its
most likely wrong neighbour. These tests run over hand-written dicts shaped to the Go types, not
over the binary; MirroredConstantTests is the one class that reads the Go source in this tree.
"""

import contextlib
import io
import pathlib
import re
import unittest

import step_trace


ABSENT = object()

LIMITS = {
    "candidateLimit": 20,
    "assemblyByteBudget": 60_000,
    "supplementaryByteBudget": 20_000,
    "maxModelCalls": 3,
    "derivationBudget": 1_024,
    "judgementBudget": 4_096,
}


def record(
    input_text="does not matter",
    subject=999,
    queries=None,
    anchor=None,
    candidates=None,
    tool_calls=None,
    model_calls=1,
    cap_reached=False,
    usage=None,
    stop_reason=None,
    limits=None,
    written=None,
    answer="the answer",
    block="x" * 10,
    sampling=ABSENT,
    workspace=None,
):
    rec = {
        "input": input_text,
        "subject": subject,
        "query": input_text,
        "queries": queries if queries is not None else [input_text],
        "anchor": anchor if anchor is not None else {"id": 1, "type": "documentation", "name": "anchor node", "size": 10, "contentHash": "abc123"},
        "candidates": candidates if candidates is not None else [],
        "block": block,
        "answer": answer,
        "model": "test-model",
        "toolCalls": tool_calls if tool_calls is not None else [],
        "modelCalls": model_calls,
        "capReached": cap_reached,
        "usage": usage if usage is not None else [{"inTokens": 100, "outTokens": 10}] * model_calls,
        "stopReason": stop_reason if stop_reason is not None else {"reason": "answered", "raw": "stop"},
        "limits": limits if limits is not None else dict(LIMITS),
        "written": written if written is not None else {"state": "stored", "nodeId": 12345},
    }
    if sampling is ABSENT:
        sampling = {"temperature": 0}
    if sampling is not None:
        rec["sampling"] = sampling
    if workspace is not None:
        rec["workspace"] = workspace
    return rec


def render(rec, temperature=None):
    return step_trace.render_trace(rec, "http://model.example/v1", "test-model", temperature)


def capture(fn, *args, **kwargs):
    buf = io.StringIO()
    with contextlib.redirect_stdout(buf):
        fn(*args, **kwargs)
    return buf.getvalue()


def candidate(rank, node_id, sources=ABSENT, name=None, size=100, included=True):
    """One Disposition. `sources=ABSENT` omits the key entirely."""
    row = {
        "rank": rank,
        "id": node_id,
        "type": "documentation",
        "name": name if name is not None else f"row {rank}",
        "similarity": 0.5,
        "size": size,
        "contentHash": "hash",
        "included": included,
    }
    if sources is not ABSENT:
        row["sources"] = sources
    return row


def unscoped(rank, query=0):
    """One entry of Disposition.sources for an unscoped recall: query index and 1-based rank."""
    return {"query": query, "rank": rank}


def scoped(rank):
    """One entry for the two-hop-scoped recall; `query` is always 0."""
    return {"query": 0, "scoped": True, "rank": rank}


def globally(rank):
    """One entry of Disposition.sources as the one-request recall writes it for the global list:
    only the rank, no `query` key."""
    return {"rank": rank}


def within_scope(rank):
    """The same for the scoped list."""
    return {"rank": rank, "scoped": True}


def earlier_shape_record(**kwargs):
    """A record whose one candidate carries a scoped source, the earlier two-recall shape."""
    return record(candidates=[candidate(1, 101, [unscoped(1), scoped(2)])], **kwargs)


def row_for(out, node_id):
    """The one rendered table line for a node id."""
    matches = [line for line in out.splitlines() if f"#{node_id}" in line]
    assert len(matches) == 1, f"expected exactly one line for #{node_id}, got {len(matches)}"
    return matches[0]


class ClassifyRoundTests(unittest.TestCase):
    """classify_round dispatches on the exact `error` string, and every other value, empty included,
    has a defined answer."""

    def test_empty_error_is_dispatched(self):
        self.assertEqual(step_trace.classify_round({"error": "", "results": []}), step_trace.ROUND_DISPATCHED)

    def test_missing_error_key_is_dispatched(self):
        self.assertEqual(step_trace.classify_round({"results": []}), step_trace.ROUND_DISPATCHED)

    def test_call_cap_reached_is_capped(self):
        self.assertEqual(
            step_trace.classify_round({"query": "q", "error": "call cap reached"}), step_trace.ROUND_CAPPED
        )

    def test_supplementary_recall_failed_is_dispatch_failed(self):
        self.assertEqual(
            step_trace.classify_round({"query": "q", "error": "supplementary recall failed"}),
            step_trace.ROUND_DISPATCH_FAILED,
        )

    def test_recall_error_message_is_unrecognised(self):
        """A ToolError string is neither known literal and resolves to ROUND_UNRECOGNISED."""
        self.assertEqual(
            step_trace.classify_round({"error": "tool arguments could not be parsed: unexpected EOF"}),
            step_trace.ROUND_UNRECOGNISED,
        )

    def test_empty_query_recall_error_is_unrecognised(self):
        self.assertEqual(
            step_trace.classify_round({"error": "tool arguments had an empty query"}),
            step_trace.ROUND_UNRECOGNISED,
        )

    def test_unrecognised_future_error_string_is_unrecognised(self):
        """An error string this script has never seen resolves to the arm that claims nothing."""
        self.assertEqual(
            step_trace.classify_round({"error": "some future error nobody has written yet"}),
            step_trace.ROUND_UNRECOGNISED,
        )

    def test_a_loop_refusal_sentence_is_refused_and_not_unrecognised(self):
        """The reserved-call sentence on a recall round is a refusal this script can name."""
        self.assertEqual(
            step_trace.classify_round({"query": "q", "error": step_trace.REFUSAL_RESERVED_CALL}),
            step_trace.ROUND_REFUSED,
        )

    def test_a_closed_recall_is_refused_not_unrecognised(self):
        self.assertEqual(
            step_trace.classify_round({"query": "q", "error": step_trace.REFUSAL_RECALL_CLOSED}),
            step_trace.ROUND_REFUSED,
        )


class LoopRefusalTests(unittest.TestCase):
    """loop_refusal recognises every refusal sentence the loop authors and nothing else; the too-large
    refusal is matched on its stable middle."""

    def test_every_fixed_sentence_is_recognised(self):
        for sentence in step_trace.LOOP_REFUSALS:
            self.assertEqual(step_trace.loop_refusal({"error": sentence}), sentence)

    def test_the_too_large_refusal_is_recognised_at_any_byte_count(self):
        for size in (1, 20_001, 987_654):
            sentence = f"that part's substance is {size} bytes and one read carries at most 20000, so it cannot be shown"
            self.assertEqual(step_trace.loop_refusal({"error": sentence}), sentence)

    def test_an_adapter_tool_error_is_not_a_loop_refusal(self):
        self.assertEqual(step_trace.loop_refusal({"error": "tool arguments could not be parsed"}), "")

    def test_a_served_round_is_not_a_loop_refusal(self):
        self.assertEqual(step_trace.loop_refusal({"error": ""}), "")


class UnrecognisedToolRoundTests(unittest.TestCase):
    """A `tool` the loop does not have renders as unrecognised, not through another tool's renderer."""

    def test_an_unknown_tool_is_named_and_nothing_is_narrated(self):
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "grepRepo", "pattern": "func main", "error": "", "results": []}],
        )
        out = render(rec)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("the tool is not one of", out)
        self.assertIn("'grepRepo'", out)
        self.assertIn("'pattern': 'func main'", out)

    def test_an_unknown_tool_never_borrows_the_recall_narration(self):
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "grepRepo", "error": "", "results": []}],
        )
        out = render(rec)
        self.assertNotIn("wants recall", out.split("STEP 4")[1])
        self.assertNotIn("scope=nil", out.split("STEP 4")[1])
        self.assertNotIn("STEP 5  tool call", out)

    def test_an_empty_tool_name_is_present_and_unrecognised_not_absent_and_a_recall(self):
        """An empty `tool` is present and unrecognised, never an absent key read as a recall."""
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "", "nodeId": 42, "error": "", "results": []}],
        )
        out = render(rec)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("the tool is not one of", out)
        self.assertNotIn("scope=nil", out)
        self.assertNotIn("recall(query=None", out)
        self.assertNotIn("STEP 5  tool call", out)

    def test_an_absent_tool_key_is_still_read_as_a_recall(self):
        """A round with no `tool` key is still read as a recall."""
        self.assertEqual(step_trace.round_tool({"query": "q"}), step_trace.TOOL_RECALL)
        self.assertEqual(step_trace.round_tool({"tool": ""}), "")

    def test_an_unknown_cause_on_a_known_tool_is_also_unrecognised(self):
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "readNode", "nodeId": 71, "error": "a cause written after this file", "results": []}],
        )
        out = render(rec)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("the cause is not one this file knows", out)
        self.assertIn("wants to read part #71", out)
        self.assertNotIn("STEP 5  tool call", out)


class MalformedToolRequestUncappedTests(unittest.TestCase):
    """A malformed non-final round gets no fabricated tool-call step, no fabricated query and no claim
    about whether the graph was reached."""

    def test_no_tool_call_step_is_fabricated(self):
        rec = record(
            model_calls=2,
            tool_calls=[{"error": "tool arguments could not be parsed: unexpected end of JSON input"}],
            stop_reason={"reason": "answered", "raw": "stop"},
        )
        out = render(rec)
        self.assertNotIn("STEP 5  tool call", out)
        self.assertNotIn("query=None", out)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("tool arguments could not be parsed: unexpected end of JSON input", out)
        self.assertIn("the record carries no query for the round", out)

    def test_it_no_longer_claims_the_graph_was_never_reached(self):
        """No line claims a refused round never reached the graph."""
        rec = record(
            model_calls=2,
            tool_calls=[{"error": "tool arguments had an empty query"}],
        )
        self.assertNotIn("NEVER reached the graph", render(rec))

    def test_no_ambiguous_cap_note_when_not_the_final_call(self):
        rec = record(
            model_calls=2,
            tool_calls=[{"error": "tool arguments had an empty query"}],
            cap_reached=False,
        )
        out = render(rec)
        self.assertNotIn("malformed-request reason wins", out)


class MalformedToolRequestCappedTests(unittest.TestCase):
    """A final call with an unnameable cause and capReached true prints the flag as the record spells
    it and no note about the cap."""

    def test_still_no_fabricated_dispatch_and_no_invented_cap_story(self):
        rec = record(
            model_calls=1,
            tool_calls=[{"error": "tool arguments had an empty query"}],
            cap_reached=True,
        )
        out = render(rec)
        self.assertNotIn("STEP 5  tool call", out)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("tool arguments had an empty query", out)
        self.assertNotIn("malformed-request reason wins over the cap reason", out)
        self.assertIn("capReached=True", out)


class ReservedCallRoundTests(unittest.TestCase):
    """The reserved-call refusal is recognised on every tool's round."""

    def test_a_reserved_read_prints_the_loops_sentence(self):
        rec = record(
            model_calls=1,
            tool_calls=[{"tool": "readNode", "nodeId": 105, "error": step_trace.REFUSAL_RESERVED_CALL, "results": []}],
            cap_reached=True,
        )
        out = render(rec)
        self.assertIn("the LOOP refused the round in its own words", out)
        self.assertIn(step_trace.REFUSAL_RESERVED_CALL, out)
        self.assertIn("wants to read part #105", out)
        self.assertNotIn("malformed", out)
        self.assertNotIn("NEVER reached the graph", out)

    def test_a_reserved_recall_prints_the_loops_sentence(self):
        rec = record(
            model_calls=1,
            tool_calls=[{"tool": "recall", "query": "q", "error": step_trace.REFUSAL_RESERVED_CALL, "results": []}],
            cap_reached=True,
        )
        out = render(rec)
        self.assertIn("the LOOP refused the round in its own words", out)
        self.assertNotIn("the model-call cap", out)

    def test_a_reserved_write_prints_the_loops_sentence(self):
        rec = record(
            model_calls=1,
            tool_calls=[{"tool": "writeFile", "path": "a.txt", "bytes": 3, "error": step_trace.REFUSAL_RESERVED_CALL, "results": []}],
            cap_reached=True,
        )
        out = render(rec)
        self.assertIn("the LOOP refused the round in its own words", out)
        self.assertNotIn("NEVER reached the working directory", out)

    def test_the_reserved_call_state_is_printed_as_the_record_spells_it(self):
        rec = record(model_calls=1, cap_reached=True)
        rec["reservedCall"] = {"state": "completed"}
        self.assertIn("reservedCall='completed'", render(rec))

    def test_a_record_without_the_field_says_so_rather_than_inventing_a_state(self):
        self.assertIn("reservedCall absent", render(record(model_calls=1)))


class ReadRoundRenderingTests(unittest.TestCase):
    """An addressed read renders as a fetch by id, never as a recall."""

    def test_a_served_read_names_the_id_and_no_recall(self):
        rec = record(
            model_calls=2,
            tool_calls=[{
                "tool": "readNode",
                "nodeId": 71,
                "error": "",
                "results": [{"rank": 1, "id": 71, "type": "documentation", "name": "Read me", "size": 780, "included": True}],
            }],
        )
        out = render(rec)
        self.assertIn("read_node(id=71)", out)
        self.assertIn("wants to read part #71", out)
        self.assertNotIn("wants recall", out.split("STEP 4")[1])
        self.assertNotIn("scope=nil", out)
        self.assertNotIn("query=None", out)

    def test_a_served_read_with_no_id_is_unrecognised_rather_than_a_fetch_of_None(self):
        """A served read with no id says the id is missing and never prints `read_node(id=None)`."""
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "readNode", "error": "", "results": []}],
        )
        out = render(rec)
        self.assertNotIn("read_node(id=None)", out)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("the record carries no id for the round", out)

    def test_each_of_the_loops_four_read_refusals_prints_its_own_sentence(self):
        for sentence in (
            step_trace.REFUSAL_NO_SUCH_NODE,
            step_trace.REFUSAL_READ_OF_SUBJECT,
            step_trace.REFUSAL_ALREADY_SHOWN_THIS_TURN,
            "that part's substance is 20001 bytes and one read carries at most 20000, so it cannot be shown",
        ):
            rec = record(
                model_calls=2,
                tool_calls=[{"tool": "readNode", "nodeId": 72, "error": sentence, "results": []}],
            )
            out = render(rec)
            self.assertIn(sentence, out)
            self.assertIn("the LOOP refused the round in its own words", out)
            self.assertNotIn("STEP 5  tool call", out)
            self.assertNotIn("NEVER reached the graph", out)


class NoteRoundRenderingTests(unittest.TestCase):
    """A note round renders as a note, neither as a retrieval nor as unrecognised."""

    NOTE = {
        "tool": "note",
        "bytes": 41,
        "text": "a thought of the model's own, verbatim",
        "created": 900,
        "written": "stored",
        "error": "",
        "results": [],
    }

    def note_round(self, **changes):
        round_ = dict(self.NOTE)
        round_.update(changes)
        return round_

    def test_a_filed_note_traces_as_a_note_and_not_as_a_recall_or_a_read(self):
        out = render(record(model_calls=2, tool_calls=[self.note_round()]))
        self.assertIn("wants to file a note (41 B)", out)
        self.assertIn("write_note(text=41 B)", out)
        self.assertIn("filed as node #900, linked to the subject", out)
        self.assertIn("a thought of the model's own, verbatim", out)
        self.assertNotIn("wants recall", out)
        self.assertNotIn("scope=nil", out)
        self.assertNotIn("read_node(", out)
        self.assertNotIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)

    def test_an_about_is_named_when_linked_and_the_drop_is_named_when_it_was_not(self):
        linked = render(record(model_calls=2, tool_calls=[self.note_round(about=7)]))
        self.assertIn("linked to the subject and to part #7", linked)
        self.assertNotIn("dropped", linked)

        dropped = render(record(model_calls=2, tool_calls=[self.note_round(about=7, aboutDropped=True)]))
        self.assertIn("part #7, which had not been shown in this turn, so that link was dropped", dropped)
        self.assertNotIn("subject and to part #7", dropped)

    def test_an_unlinked_note_says_the_node_exists_and_a_link_failed(self):
        out = render(record(model_calls=2, tool_calls=[self.note_round(written="unlinked")]))
        self.assertIn("filed as node #900 with its text, but at least one link FAILED", out)
        self.assertIn("repairable orphan", out)

    def test_a_note_the_loop_did_not_file_prints_its_cause_verbatim_and_no_tool_call(self):
        for cause in ("that note is blank: nothing was stored", "the note could not be stored", "tool arguments carried no text to store"):
            out = render(record(model_calls=2, tool_calls=[self.note_round(error=cause, written="", created=None)]))
            self.assertIn("NO NOTE WAS FILED", out)
            self.assertIn(repr(cause), out)
            self.assertNotIn("write_note(", out)
            self.assertNotIn("filed as node", out)

    def test_a_note_round_without_a_filed_state_is_unrecognised_rather_than_narrated_as_filed(self):
        rec = record(model_calls=2, tool_calls=[{"tool": "note", "bytes": 3, "error": "", "results": []}])
        out = render(rec)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("the record carries no filed state and node id", out)
        self.assertNotIn("filed as node", out)

    def test_the_reserved_call_refusal_stamped_on_a_note_round_is_the_loops_own_sentence(self):
        rec = record(model_calls=2, tool_calls=[self.note_round(error=step_trace.REFUSAL_RESERVED_CALL, written="", created=None)])
        out = render(rec)
        self.assertIn(step_trace.REFUSAL_RESERVED_CALL, out)
        self.assertIn("the LOOP refused the round in its own words", out)

    def test_the_record_spelling_of_the_note_tool_is_known(self):
        self.assertEqual(step_trace.round_tool({"tool": "note"}), step_trace.TOOL_NOTE)
        self.assertIn(step_trace.TOOL_NOTE, step_trace.KNOWN_TOOLS)
        self.assertNotEqual(step_trace.TOOL_NOTE, "write_note")


class CleanCapReachedTests(unittest.TestCase):
    """error exactly 'call cap reached' with the query intact renders as an archive-shape cap."""

    def test_cap_reached_with_real_query_and_no_tool_call_step(self):
        rec = record(
            model_calls=1,
            tool_calls=[{"query": "Pooshit organization ID", "error": "call cap reached"}],
            cap_reached=True,
        )
        out = render(rec)
        self.assertNotIn("STEP 5  tool call", out)
        self.assertIn("wants recall (query='Pooshit organization ID')", out)
        self.assertIn("NOT dispatched, counted only", out)
        self.assertNotIn("malformed", out)


class DispatchedRoundStillRendersTests(unittest.TestCase):
    """A dispatched round (error == "") still gets its tool-call step with the candidate table."""

    def test_real_dispatch_gets_a_tool_call_step(self):
        rec = record(
            model_calls=2,
            tool_calls=[{
                "query": "second provider",
                "results": [{"rank": 1, "id": 42, "type": "documentation", "name": "hit", "similarity": 0.8, "size": 100, "included": True}],
            }],
        )
        out = render(rec)
        self.assertIn("tool call", out)
        self.assertIn("recall(query='second provider'", out)
        self.assertIn("1 candidate(s) returned, 1 admitted", out)


class ShutoutOversizedAnchorTests(unittest.TestCase):
    """An anchor bigger than the whole budget floors the remaining budget to zero, is never called
    exempt, and every candidate reads as unadmittable."""

    def test_remaining_budget_floors_to_zero_and_shutout_fires(self):
        rec = record(
            anchor={"id": 1, "type": "documentation", "name": "huge", "size": 70_660, "contentHash": "deadbeef"},
            candidates=[
                {"rank": 1, "id": 2, "type": "task", "name": "a", "similarity": 0.9, "size": 500, "included": False, "cutReason": "byte budget exceeded"},
                {"rank": 2, "id": 3, "type": "task", "name": "b", "similarity": 0.8, "size": 300, "included": False, "cutReason": "byte budget exceeded"},
            ],
            block="x" * 70_700,
        )
        out = render(rec)
        self.assertNotIn("anchor exempt", out)
        self.assertIn("CHARGED", out)
        self.assertIn("leaving 0 B for every candidate", out)
        self.assertIn("SHUTOUT", out)
        self.assertEqual(out.count("UNADMITTABLE"), 2)


class UnadmittableUsesRemainingBudgetTests(unittest.TestCase):
    """A candidate under the raw budget but over the anchor-adjusted remainder is UNADMITTABLE."""

    def test_candidate_under_full_budget_but_over_remaining_is_flagged(self):
        rec = record(
            anchor={"id": 1, "type": "documentation", "name": "big", "size": 59_500, "contentHash": "cafe"},
            candidates=[
                {"rank": 1, "id": 2, "type": "task", "name": "a", "similarity": 0.9, "size": 5_000, "included": False, "cutReason": "byte budget exceeded"},
            ],
            block="x" * 59_600,
        )
        out = render(rec)
        self.assertIn("leaving 500 B for every candidate", out)
        self.assertIn("UNADMITTABLE: 5000 bytes alone exceeds the 500-byte budget", out)


class MissingLimitsDoesNotFabricateNumbersTests(unittest.TestCase):
    """With `limits` absent the anchor and assemble lines print no fabricated number."""

    def test_anchor_note_admits_it_cannot_compute_the_charge(self):
        rec = record(
            anchor={"id": 1, "type": "documentation", "name": "a", "size": 4_000, "contentHash": "x"},
            limits={},
            block="x" * 4_100,
        )
        out = render(rec)
        self.assertIn("the anchor's charge against it cannot be computed", out)
        self.assertNotIn("of the 0 B budget", out)
        self.assertNotIn("leaving 0 B", out)


class ModelCallsZeroWithToolCallsTests(unittest.TestCase):
    """A modelCalls=0 record carrying a toolCalls entry is flagged rather than silently dropped."""

    def test_inconsistency_is_reported_not_swallowed(self):
        rec = record(model_calls=0, tool_calls=[{"query": "q", "results": []}], usage=[])
        out = render(rec)
        self.assertIn("modelCalls is 0 but the record carries 1 toolCalls entry", out)


class RenderTraceUsesRecordFieldsTests(unittest.TestCase):
    """The header comes from the record's own input and subject."""

    def test_task_text_and_subject_come_from_the_record(self):
        rec = record(input_text="THIS EXACT TEXT CAME FROM THE RECORD", subject=555)
        out = render(rec)
        self.assertIn("THIS EXACT TEXT CAME FROM THE RECORD", out)
        self.assertIn("subject #555", out)


class AnnounceWrittenTests(unittest.TestCase):
    """The written node id, or its absence, is printable from the record alone."""

    def test_prints_node_id_when_stored(self):
        rec = record(written={"state": "stored", "nodeId": 999})
        out = capture(step_trace.announce_written, rec)
        self.assertIn("#999", out)
        self.assertIn("stored", out)

    def test_prints_not_stored_when_absent(self):
        rec = record(written={"state": "notStored"})
        out = capture(step_trace.announce_written, rec)
        self.assertIn("no run record stored", out)
        self.assertIn("notStored", out)


class ScopeReserveLineTests(unittest.TestCase):
    """STEP 2's rank note for the earlier fused shape, read from the printed output."""

    def test_reserved_slots_are_not_claimed_to_come_from_the_scoped_recall(self):
        out = render(earlier_shape_record())
        self.assertIn("RESERVED FOR a second recall scoped to the anchor's two-hop neighbourhood", out)
        self.assertIn("which is not the same as filled from it", out)
        self.assertIn("from the unscoped list AGAIN", out)
        self.assertNotIn("reserved for and backfilled from", out)

    def test_the_decline_the_record_no_longer_justifies_is_gone(self):
        """The note no longer declines to say which recall returned a row."""
        out = render(earlier_shape_record())
        self.assertNotIn("no candidate records which recall returned it", out)
        self.assertNotIn("may be a neighbourhood hit or a similarity continuation", out)
        self.assertNotIn("this trace will not guess which", out)

    def test_the_fused_order_is_the_unscoped_order_minus_the_anchor(self):
        """The head rows are described as the unscoped order minus the anchor."""
        out = render(earlier_shape_record())
        self.assertIn("minus the anchor, which fuse excludes from its own candidate set", out)
        self.assertNotIn("plain-similarity order, verbatim", out)

    def test_split_point_is_computed_from_the_record_not_hardcoded(self):
        """The reserved-range boundary is computed from limits.candidateLimit."""
        out = render(earlier_shape_record(limits=dict(LIMITS, candidateLimit=10)))
        self.assertIn("rows 1-7 below", out)
        self.assertIn("The last 3 slots (8-10)", out)

    def test_absent_candidate_limit_computes_nothing_and_claims_nothing(self):
        """With no limits.candidateLimit no boundary is named and no tail origin is claimed."""
        out = render(earlier_shape_record(limits={}))
        self.assertIn("the fused/scoped split point cannot be computed", out)
        self.assertNotIn("RESERVED FOR", out)
        self.assertNotIn("neighbourhood", out)


class SourceColumnTests(unittest.TestCase):
    """The src column: which recall returned each row, and at what rank.

    The four rows are a head row with one unscoped source, a head row returned by both recalls, a
    reserved-slot row the scoped recall returned, and one it did not; the two ranks inside one row's
    pair differ.
    """

    def rows(self):
        return [
            candidate(1, 101, [unscoped(1)], name="head, unscoped only"),
            candidate(4, 104, [unscoped(4), scoped(2)], name="head, returned by both recalls"),
            candidate(18, 118, [scoped(1)], name="reserved slot, neighbourhood hit"),
            candidate(19, 119, [unscoped(9)], name="reserved slot, scope did not return it"),
        ]

    def render_rows(self, **kwargs):
        return render(record(candidates=self.rows(), block="x" * 900, **kwargs))

    def test_every_source_prints_with_its_recall_and_its_own_rank(self):
        out = self.render_rows()
        self.assertIn("src unscoped r1", row_for(out, 101))
        self.assertIn("src scoped r1", row_for(out, 118))
        self.assertIn("src unscoped r9", row_for(out, 119))

    def test_a_row_returned_by_both_recalls_names_both(self):
        out = self.render_rows()
        self.assertIn("src unscoped r4, scoped r2", row_for(out, 104))

    def test_only_a_reserved_row_the_scoped_recall_missed_is_called_out(self):
        out = self.render_rows()
        self.assertEqual(out.count("RESERVED SLOT, NOT A NEIGHBOURHOOD HIT"), 1)
        self.assertIn("rank 19 is inside the range held for the scoped recall", out)

    def test_a_scoped_source_above_the_reserve_is_not_read_as_the_reserve_placing_it(self):
        """A scoped source above the reserve is not read as the reserve placing the row."""
        out = self.render_rows()
        self.assertNotIn("rank 4 is inside", out)
        self.assertNotIn("rank 1 is inside", out)
        self.assertNotIn("rank 18 is inside", out)

    def test_the_callout_boundary_moves_with_the_records_own_candidate_limit(self):
        """Same two rows at limit 20 and limit 10: the callout boundary moves with the limit."""
        rows = [candidate(7, 107, [unscoped(7)]), candidate(8, 108, [unscoped(8)])]
        wide = render(record(candidates=rows, block="x" * 900))
        self.assertNotIn("RESERVED SLOT", wide)
        narrow = render(record(candidates=rows, block="x" * 900, limits=dict(LIMITS, candidateLimit=10)))
        self.assertEqual(narrow.count("RESERVED SLOT"), 1)
        self.assertIn("rank 8 is inside the range held for the scoped recall", narrow)

    def test_a_row_with_no_sources_is_silence_not_an_unscoped_row(self):
        """A reserved-slot row with no sources key is not called out as missed by the scoped recall."""
        out = render(record(candidates=[candidate(19, 119)], block="x" * 900))
        self.assertIn("src not recorded", row_for(out, 119))
        self.assertNotIn("RESERVED SLOT", out)


class SourceQueryIndexTests(unittest.TestCase):
    """The query index is printed only where it separates rows."""

    def test_a_single_query_record_does_not_print_the_constant(self):
        out = render(record(candidates=[candidate(1, 101, [unscoped(1), scoped(2)])], block="x" * 900))
        self.assertIn("src unscoped r1, scoped r2", out)
        self.assertNotIn("unscoped q", out)

    def test_several_queries_index_the_unscoped_sources_but_not_the_scoped_one(self):
        """With several queries the unscoped sources carry their index and the scoped source does not."""
        out = render(record(
            queries=["first", "second"],
            candidates=[
                candidate(1, 101, [unscoped(1, query=0)]),
                candidate(2, 102, [unscoped(3, query=1), scoped(4)]),
            ],
            block="x" * 900,
        ))
        self.assertIn("src unscoped q0 r1", row_for(out, 101))
        self.assertIn("src unscoped q1 r3, scoped r4", row_for(out, 102))
        self.assertNotIn("scoped q0 r4", row_for(out, 102))


class AttributionNoteTests(unittest.TestCase):
    """STEP 2's sentence introducing the src column, for every row attributed, none, and some."""

    def test_every_row_attributed_says_so_and_still_declines_the_pass_question(self):
        out = render(record(candidates=[candidate(1, 101, [unscoped(1)])], block="x" * 900))
        self.assertIn("Which recall returned each row IS recorded", out)
        self.assertIn("does not say is which of fuse's three passes PLACED a row", out)

    def test_a_record_older_than_the_field_reports_silence_not_absence_of_recall(self):
        out = render(record(candidates=[candidate(1, 101), candidate(2, 102)], block="x" * 900))
        self.assertIn("No row below carries Disposition.sources", out)
        self.assertIn("predates the field", out)
        self.assertIn("not about the rows", out)
        self.assertNotIn("Which recall returned each row IS recorded", out)

    def test_a_partially_attributed_record_is_reported_as_neither_of_the_other_two(self):
        out = render(record(
            candidates=[candidate(1, 101, [unscoped(1)]), candidate(2, 102)],
            block="x" * 900,
        ))
        self.assertIn("1 of 2 rows below carry Disposition.sources", out)
        self.assertNotIn("Which recall returned each row IS recorded", out)
        self.assertNotIn("No row below carries Disposition.sources", out)

    def test_an_empty_candidate_set_introduces_no_column(self):
        """An empty candidate set gets no src-column note."""
        out = render(record())
        self.assertNotIn("Disposition.sources", out)
        self.assertNotIn("src column", out)


class SupplementaryRoundSourcesTests(unittest.TestCase):
    """A supplementary round's rows get no src field and the trace says why, never "not recorded"."""

    def dispatched(self, results):
        return record(model_calls=2, candidates=[], block="x" * 900,
                      tool_calls=[{"query": "second provider", "results": results}])

    def test_supplementary_rows_carry_no_src_field_and_the_absence_is_explained(self):
        out = render(self.dispatched([candidate(1, 42, name="hit")]))
        self.assertNotIn("src ", out)
        self.assertIn("no recall sources and none is shown for them", out)
        self.assertIn("That is the round's construction, not a gap in this record.", out)

    def test_an_empty_supplementary_round_explains_nothing_because_there_is_nothing_to_explain(self):
        out = render(self.dispatched([]))
        self.assertIn("0 candidate(s) returned", out)
        self.assertNotIn("no recall sources", out)


class CallInputLineTests(unittest.TestCase):
    """The per-call input line: no call replays tool rounds, and only the first call's block is the
    recorded Block."""

    def two_calls(self):
        return render(record(model_calls=2, candidates=[], block="x" * 900,
                             tool_calls=[{"query": "second provider", "results": []}]))

    def test_no_call_is_described_as_replaying_prior_tool_rounds(self):
        out = self.two_calls()
        self.assertNotIn("replayed", out)
        self.assertNotIn("prior tool round", out)
        self.assertNotIn("tool messages", out)

    def test_only_a_later_calls_block_is_described_as_grown_by_what_earlier_rounds_found(self):
        out = self.two_calls()
        self.assertEqual(out.count("plus the rows earlier rounds found"), 1)
        first = [line for line in out.splitlines() if "model call 1" in line][0]
        self.assertNotIn("earlier rounds", first)


class RoundAddedBytesTests(unittest.TestCase):
    """A round reports the bytes it added and the rows it already held, and its limit is not called
    the supplementary budget."""

    def held_round(self, **extra):
        rows = [dict(candidate(1, 11, size=8000), held=True), candidate(2, 52, size=2000)]
        return render(record(model_calls=2, candidates=[], block="x" * 900,
                             tool_calls=[dict({"query": "again", "results": rows}, **extra)]))

    def test_a_recall_round_states_the_bytes_it_added_and_the_rows_it_already_held(self):
        out = self.held_round()
        self.assertIn("2 candidate(s) returned, 2 admitted (2,000 B new, 1 already held)", out)
        self.assertNotIn("10,000 B", out)

    def test_a_round_no_longer_claims_its_rows_were_admitted_under_the_supplementary_budget(self):
        out = self.held_round()
        self.assertNotIn("under the supplementary budget", out)
        self.assertNotIn("B kept", out)
        self.assertIn("within at most 20,000 B", out)

    def test_a_round_that_held_nothing_prints_no_held_count(self):
        out = render(record(model_calls=2, candidates=[], block="x" * 900,
                            tool_calls=[{"query": "fresh", "results": [candidate(1, 11, size=300)]}]))
        self.assertIn("1 admitted (300 B new)", out)
        self.assertNotIn("already held", out)

    def test_a_held_row_is_marked_held_in_the_candidate_table(self):
        out = self.held_round()
        self.assertEqual(len([line for line in out.splitlines() if line.strip().startswith("held rank")]), 1)

    def test_a_served_read_states_its_added_bytes_the_same_way(self):
        rows = [dict(candidate(1, 71, size=900), held=True)]
        out = render(record(model_calls=2, candidates=[], block="x" * 900,
                            tool_calls=[{"tool": "readNode", "nodeId": 71, "results": rows}]))
        self.assertIn("1 admitted (0 B new, 1 already held)", out)


class SamplingLineTests(unittest.TestCase):
    """The SAMPLING line, one record shape per case, read from the printed output."""

    def test_temperature_zero_prints_its_scope_and_claims_no_repeatability(self):
        out = render(record())
        self.assertIn("SAMPLING: temperature 0,", out)
        self.assertIn("top_p not sent", out)
        self.assertIn("REQUESTED, AS SENT -- not what the endpoint applied", out)
        self.assertIn("stops being a source of run-to-run variation", out)
        self.assertIn("not a claim that this run repeats", out)

    def test_both_values_render_and_greedy_note_is_withheld(self):
        out = render(record(sampling={"temperature": 0.7, "topP": 0.91}))
        self.assertIn("SAMPLING: temperature 0.7, top_p 0.91.", out)
        self.assertNotIn("greedy decoding", out)

    def test_top_p_alone_says_temperature_was_not_sent(self):
        out = render(record(sampling={"topP": 0.5}))
        self.assertIn("SAMPLING: temperature not sent, top_p 0.5.", out)

    def test_empty_sampling_object_says_nothing_was_sent_and_invents_no_value(self):
        """`sampling: {}` says neither parameter was sent and prints no value."""
        out = render(record(sampling={}))
        self.assertIn("SAMPLING: nothing sent", out)
        self.assertNotIn("temperature 0", out)

    def test_record_without_the_field_neither_crashes_nor_fabricates(self):
        """A record without `sampling` renders to its RESULT line and says the value is unavailable."""
        out = render(record(sampling=None))
        self.assertIn("no sampling object at all", out)
        self.assertIn("does not invent it", out)
        self.assertNotIn("temperature 0", out)
        self.assertIn("RESULT", out)


class SamplingNumberFormatTests(unittest.TestCase):
    """The SAMPLING line quotes numbers exactly, with values six-significant-figure rounding would
    change."""

    def test_a_long_decimal_is_quoted_whole_not_rounded_to_six_figures(self):
        out = render(record(sampling={"temperature": 0.123456789}))
        self.assertIn("temperature 0.123456789,", out)
        self.assertNotIn("0.123457,", out)

    def test_a_large_value_is_not_reformatted_into_scientific_notation(self):
        """The integer 1234567 prints as 1234567, not 1.23457e+06 or 1234567.0."""
        out = render(record(sampling={"temperature": 1234567}))
        self.assertIn("temperature 1234567,", out)
        self.assertNotIn("1.23457e+06", out)
        self.assertNotIn("1234567.0", out)

    def test_an_integer_zero_keeps_the_spelling_the_record_carries(self):
        """An integer 0 prints as 0, not 0.0."""
        out = render(record(sampling={"temperature": 0}))
        self.assertIn("SAMPLING: temperature 0,", out)
        self.assertNotIn("temperature 0.0", out)

    def test_a_non_numeric_value_is_not_presented_as_a_number(self):
        """A string value prints quoted, so it never reads as a number that was sent."""
        out = render(record(sampling={"temperature": "0.7"}))
        self.assertIn("temperature '0.7',", out)

    def test_a_float_that_cannot_be_written_exactly_is_printed_honestly(self):
        """0.1 + 0.2 prints as 0.30000000000000004."""
        out = render(record(sampling={"temperature": 0.1 + 0.2}))
        self.assertIn("temperature 0.30000000000000004,", out)


class SamplingFlagTests(unittest.TestCase):
    """--temperature is reported beside the record's own account, never instead of it."""

    def test_flag_is_reported_beside_a_record_that_agrees_with_it(self):
        out = render(record(sampling={"temperature": 0.7}), temperature=0.7)
        self.assertIn("--temperature 0.7 was passed to this script", out)
        self.assertIn("PROCESSOR_MODEL_TEMPERATURE", out)
        self.assertIn("read back rather than restated from the flag", out)
        self.assertNotIn("MISMATCH", out)

    def test_record_disagreeing_with_the_flag_is_flagged(self):
        out = render(record(sampling={"temperature": 0}), temperature=0.7)
        self.assertIn("MISMATCH", out)
        self.assertIn("trust the record, not the flag", out)

    def test_older_record_reports_the_flag_but_diagnoses_no_mismatch(self):
        """A record without `sampling` reports the flag and diagnoses no MISMATCH."""
        out = render(record(sampling=None), temperature=0.7)
        self.assertIn("no sampling object at all", out)
        self.assertIn("--temperature 0.7 was passed to this script", out)
        self.assertNotIn("MISMATCH", out)

    def test_sampling_object_missing_the_temperature_key_is_a_real_mismatch(self):
        """A sampling object without a temperature key, with the flag set, is a MISMATCH."""
        out = render(record(sampling={"topP": 0.9}), temperature=0.7)
        self.assertIn("MISMATCH", out)

    def test_an_empty_sampling_object_with_a_flag_is_still_a_mismatch(self):
        """An empty sampling object with the flag set is a MISMATCH."""
        out = render(record(sampling={}), temperature=0.7)
        self.assertIn("SAMPLING: nothing sent", out)
        self.assertIn("MISMATCH", out)

    def test_no_flag_prints_no_flag_line(self):
        self.assertNotIn("--temperature", render(record()))


class ApplyTemperatureTests(unittest.TestCase):
    """apply_temperature over a plain dict."""

    def test_no_flag_leaves_the_environment_untouched(self):
        self.assertEqual(step_trace.apply_temperature({"PROCESSOR_MODEL_ID": "m"}, None), {"PROCESSOR_MODEL_ID": "m"})

    def test_no_flag_keeps_an_inherited_value(self):
        """Without the flag an inherited value is kept."""
        env = step_trace.apply_temperature({"PROCESSOR_MODEL_TEMPERATURE": "0.9"}, None)
        self.assertEqual(env["PROCESSOR_MODEL_TEMPERATURE"], "0.9")

    def test_flag_sets_the_variable_the_binary_actually_reads(self):
        """The flag sets PROCESSOR_MODEL_TEMPERATURE, asserted by its literal name."""
        env = step_trace.apply_temperature({}, 0.7)
        self.assertEqual(env["PROCESSOR_MODEL_TEMPERATURE"], "0.7")

    def test_flag_overrides_an_inherited_value(self):
        env = step_trace.apply_temperature({"PROCESSOR_MODEL_TEMPERATURE": "0.9"}, 0)
        self.assertEqual(env["PROCESSOR_MODEL_TEMPERATURE"], "0.0")


class RoundToolTests(unittest.TestCase):
    """round_tool: a present `tool` as it stands, an absent one as a recall."""

    def test_a_missing_tool_key_reads_as_recall(self):
        self.assertEqual(step_trace.round_tool({"query": "q"}), step_trace.TOOL_RECALL)

    def test_the_record_spelling_of_the_write_tool_is_not_the_wire_spelling(self):
        self.assertEqual(step_trace.round_tool({"tool": "writeFile"}), step_trace.TOOL_WRITE_FILE)
        self.assertNotEqual(step_trace.TOOL_WRITE_FILE, "write_file")


class ClassifyWriteRoundTests(unittest.TestCase):
    """classify_write_round's six shapes, separated by the exact `error` string."""

    def test_empty_error_is_accepted(self):
        self.assertEqual(step_trace.classify_write_round({"error": ""}), step_trace.WRITE_ACCEPTED)

    def test_the_cap_literal_is_capped(self):
        self.assertEqual(
            step_trace.classify_write_round({"error": "call cap reached"}), step_trace.WRITE_CAPPED
        )

    def test_the_scrubbed_failure_literal_is_a_failed_write(self):
        self.assertEqual(
            step_trace.classify_write_round({"error": "file write failed"}), step_trace.WRITE_FAILED
        )

    def test_the_unconfigured_literal_is_its_own_shape(self):
        self.assertEqual(
            step_trace.classify_write_round({"error": "no working directory is configured"}),
            step_trace.WRITE_UNCONFIGURED,
        )

    def test_a_path_rule_refusal_is_refused(self):
        self.assertEqual(
            step_trace.classify_write_round(
                {"error": "write rejected: path must not leave the working directory"}
            ),
            step_trace.WRITE_REFUSED,
        )

    def test_anything_else_is_a_cause_this_script_cannot_name(self):
        self.assertEqual(
            step_trace.classify_write_round({"error": "tool arguments could not be parsed"}),
            step_trace.WRITE_UNRECOGNISED,
        )


class WriteRoundRenderingTests(unittest.TestCase):
    """A write round renders as a write, never as a recall with query=None."""

    def accepted_record(self):
        return record(
            model_calls=2,
            tool_calls=[{"tool": "writeFile", "path": "index.html", "bytes": 452, "results": []}],
            workspace="/runs/run-1",
        )

    def test_an_accepted_write_is_not_narrated_as_a_recall(self):
        out = render(self.accepted_record())
        self.assertNotIn("wants recall", out)
        self.assertNotIn("recall(query=", out)

    def test_an_accepted_write_names_the_path_the_bytes_and_that_a_file_exists(self):
        out = render(self.accepted_record())
        self.assertIn("write_file(path='index.html'", out)
        self.assertIn("452", out)
        self.assertIn("A FILE NOW EXISTS ON DISK", out)

    def test_a_refusal_is_shown_verbatim_and_says_nothing_was_written(self):
        rec = record(
            model_calls=2,
            tool_calls=[{
                "tool": "writeFile",
                "path": "../escape.html",
                "bytes": 3,
                "error": "write rejected: path must not leave the working directory",
                "results": [],
            }],
            workspace="/runs/run-1",
        )
        out = render(rec)
        self.assertIn("REFUSED by the path rules", out)
        self.assertIn("path must not leave the working directory", out)
        self.assertIn("NO FILE WAS WRITTEN.", out)

    def test_an_unconfigured_service_is_named_as_an_operator_condition(self):
        rec = record(
            model_calls=2,
            tool_calls=[{
                "tool": "writeFile",
                "path": "index.html",
                "bytes": 3,
                "error": "no working directory is configured",
                "results": [],
            }],
        )
        out = render(rec)
        self.assertIn("PROCESSOR_WORKSPACE_DIR", out)
        self.assertIn("WORKSPACE  none", out)

    def test_a_capped_write_round_gets_no_tool_call_step(self):
        rec = record(
            model_calls=3,
            cap_reached=True,
            tool_calls=[
                {"tool": "writeFile", "path": "a.html", "bytes": 3, "results": []},
                {"tool": "writeFile", "path": "b.html", "bytes": 3, "results": []},
                {"tool": "writeFile", "path": "c.html", "bytes": 3, "error": "call cap reached", "results": []},
            ],
            workspace="/runs/run-1",
        )
        out = render(rec)
        self.assertIn("NOT dispatched, counted only", out)
        self.assertEqual(out.count("write_file(path="), 2)

    def test_an_accepted_write_with_no_path_never_claims_a_file_exists(self):
        """An accepted write with no path never claims a file exists on disk."""
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "writeFile", "bytes": 0, "error": "", "results": []}],
            workspace="/runs/run-1",
        )
        out = render(rec)
        self.assertNotIn("A FILE NOW EXISTS ON DISK", out)
        self.assertNotIn("write_file(path=None", out)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("the record carries no path for the round", out)

    def test_a_write_round_with_a_cause_this_script_cannot_name_gets_no_tool_call_step(self):
        rec = record(
            model_calls=2,
            tool_calls=[{
                "tool": "writeFile",
                "error": "tool arguments could not be parsed: unexpected EOF",
                "results": [],
            }],
        )
        out = render(rec)
        self.assertIn("THIS SCRIPT CANNOT NARRATE THIS ROUND", out)
        self.assertIn("tool arguments could not be parsed: unexpected EOF", out)
        self.assertIn("the record carries no path for the round", out)
        self.assertNotIn("write_file(path=", out)
        self.assertNotIn("NEVER reached the working directory", out)


class WorkspaceLineTests(unittest.TestCase):
    """The run's working directory is named once."""

    def test_a_run_with_no_write_round_prints_no_workspace_section(self):
        self.assertNotIn("WORKSPACE", render(record()))

    def test_the_directory_and_the_accepted_paths_are_both_named(self):
        rec = record(
            model_calls=2,
            tool_calls=[{"tool": "writeFile", "path": "index.html", "bytes": 452, "results": []}],
            workspace="/runs/run-1",
        )
        out = render(rec)
        self.assertIn("WORKSPACE  /runs/run-1", out)
        self.assertIn("1 write attempt(s), 1 accepted", out)
        self.assertIn("Files on disk: 'index.html'", out)


class MixedRoundTests(unittest.TestCase):
    """A recall round and a write round in one run are each narrated as themselves."""

    def test_each_round_is_narrated_as_its_own_tool(self):
        rec = record(
            model_calls=3,
            tool_calls=[
                {"tool": "recall", "query": "the missing thing", "bytes": 0, "results": []},
                {"tool": "writeFile", "path": "index.html", "bytes": 452, "results": []},
            ],
            workspace="/runs/run-1",
        )
        out = render(rec)
        self.assertIn("recall(query='the missing thing'", out)
        self.assertIn("write_file(path='index.html'", out)


def go_string_constants(*relative_paths):
    """Every `Ident = "literal"` declaration in the named Go files, as a name -> value map.

    Reads declarations only, grouped or a lone const; a literal used as a call argument is not
    collected.
    """
    pattern = re.compile(r'^\s*(?:const\s+)?(\w+)\s*=\s*"((?:[^"\\]|\\.)*)"', re.MULTILINE)
    found = {}
    for relative in relative_paths:
        path = pathlib.Path(step_trace.REPO) / relative
        found.update(dict(pattern.findall(path.read_text(encoding="utf-8"))))
    return found


def go_int_constants(*relative_paths):
    """Every `Ident = <int>` declaration in the named Go files, as a name -> int map."""
    pattern = re.compile(r"^\s*(\w+)\s*=\s*(\d[\d_]*)\s*$", re.MULTILINE)
    found = {}
    for relative in relative_paths:
        path = pathlib.Path(step_trace.REPO) / relative
        for name, value in pattern.findall(path.read_text(encoding="utf-8")):
            found[name] = int(value.replace("_", ""))
    return found


def go_prefixed_constants(prefix, package_dir):
    """Every `const` spec whose name starts with the prefix, over a Go package's non-test files, as
    a (name -> value, unreadable specs) pair.

    A prefixed spec is either read into the map or named in the unreadable list. It reads text, so a
    `const (` block inside a raw string literal is taken for real source, and a spec gofmt has not put
    on one line reads as unreadable.
    """
    block = re.compile(r"^const\s*\(\s*$(.*?)^\)\s*$", re.MULTILINE | re.DOTALL)
    single = re.compile(r"^const\s+(\S.*)$", re.MULTILINE)
    declaration = re.compile(r'^(\w+)(?:\s+[\w.\[\]*]+)?\s*=\s*"([^"]*)"\s*(?://.*)?$')
    found = {}
    unreadable = []
    for path in sorted((pathlib.Path(step_trace.REPO) / package_dir).glob("*.go")):
        if path.name.endswith("_test.go"):
            continue
        text = path.read_text(encoding="utf-8")
        specs = [line for grouped in block.findall(text) for line in grouped.splitlines()]
        specs.extend(single.findall(text))
        for spec in specs:
            spec = spec.strip()
            if not spec.startswith(prefix):
                continue
            read = declaration.match(spec)
            if read is None:
                unreadable.append(f"{path.name}: {spec}")
                continue
            found[read.group(1)] = read.group(2)
    return found, unreadable


class OneRequestRecallTests(unittest.TestCase):
    """Records told from the earlier shape by sources lacking `query` never print a positional
    reserved tail or a fusion step; a row sits at rank 19, where the earlier reserve began."""

    def rows(self):
        return [
            candidate(1, 101, [globally(1)], name="first"),
            candidate(2, 102, [globally(3), within_scope(2)], name="returned by both recalls"),
            candidate(19, 119, [within_scope(1)], name="a neighbourhood row at the earlier reserve rank"),
            candidate(20, 120, [globally(6)], name="a global-only row past the earlier reserve rank"),
        ]

    def render_rows(self, **kwargs):
        return render(record(candidates=self.rows(), block="x" * 900, **kwargs))

    def test_a_record_whose_sources_lack_query_is_read_as_one_request(self):
        out = self.render_rows()
        self.assertIn("two recalls, each one request over every query", out)
        self.assertNotIn("RESERVED FOR", out)
        self.assertNotIn("src unscoped", out)

    def test_a_row_names_every_recall_that_returned_it_with_its_own_rank(self):
        out = self.render_rows()
        self.assertIn("src global r1", row_for(out, 101))
        self.assertIn("src global r3, scoped r2", row_for(out, 102))
        self.assertIn("src scoped r1", row_for(out, 119))

    def test_no_row_is_called_out_as_sitting_in_a_reserved_slot(self):
        out = self.render_rows()
        self.assertNotIn("RESERVED SLOT", out)

    def test_the_reserve_is_stated_when_the_record_carries_it(self):
        out = self.render_rows(limits=dict(LIMITS, recallScopeReserve=2))
        self.assertIn("Up to 2 slots go to rows only the scoped list holds", out)

    def test_the_reserve_is_not_stated_when_the_record_does_not_carry_it(self):
        out = self.render_rows()
        self.assertNotIn("slots go to rows only the scoped list holds", out)

    def test_the_source_note_says_there_is_no_per_query_rank(self):
        out = self.render_rows()
        self.assertIn("There is no per-query rank to print", out)

    def test_a_record_with_no_candidates_claims_no_retrieval_shape(self):
        out = render(record())
        self.assertIn("this record does not say which retrieval shape asked for one", out)
        self.assertNotIn("RESERVED FOR", out)

    def test_a_source_carrying_query_is_still_read_as_the_earlier_shape(self):
        out = render(record(candidates=[candidate(1, 101, [unscoped(1), scoped(2)])], block="x" * 900))
        self.assertIn("RESERVED FOR a second recall scoped to the anchor's two-hop neighbourhood", out)
        self.assertIn("src unscoped r1, scoped r2", row_for(out, 101))


class SingleRecallTests(unittest.TestCase):
    """Records from one recall print no two-recall narration; a scoped source or a reserve dial still
    selects it."""

    def rows(self):
        return [
            candidate(1, 101, [globally(1)], name="first"),
            candidate(2, 102, [globally(2)], name="second"),
            candidate(19, 119, [globally(19)], name="a row at the earlier reserve rank"),
        ]

    def render_single(self, **kwargs):
        return render(record(candidates=self.rows(), block="x" * 900, **kwargs))

    def test_a_record_with_rank_only_sources_and_no_reserve_is_narrated_as_one_recall(self):
        out = self.render_single()
        self.assertIn("one recall, one request over every query", out)
        self.assertIn("every slot of the candidate limit goes to it", out)

    def test_the_two_recall_mechanism_is_not_narrated_for_it(self):
        out = self.render_single()
        for retired in ("two recalls", "two-hop", "scoped", "RESERVED", "neighbourhood", "Up to"):
            self.assertNotIn(retired, out)

    def test_each_row_shows_its_position_in_the_one_list(self):
        out = self.render_single()
        self.assertIn("src global r1", row_for(out, 101))
        self.assertIn("src global r19", row_for(out, 119))

    def test_the_source_note_names_the_one_recall_and_no_second(self):
        out = self.render_single()
        self.assertIn("its position in the one recall's list", out)
        self.assertNotIn("the global recall, the scoped recall or both", out)

    def test_a_reserve_dial_in_the_limits_selects_the_two_recall_narration(self):
        out = self.render_single(limits=dict(LIMITS, recallScopeReserve=2))
        self.assertIn("two recalls, each one request over every query", out)
        self.assertNotIn("one recall, one request", out)

    def test_a_scoped_source_selects_the_two_recall_narration(self):
        rows = [candidate(1, 101, [globally(1), within_scope(2)])]
        out = render(record(candidates=rows, block="x" * 900))
        self.assertIn("two recalls, each one request over every query", out)
        self.assertNotIn("one recall, one request", out)

    def test_a_record_with_no_candidates_claims_neither_shape(self):
        out = render(record())
        self.assertNotIn("one recall, one request", out)
        self.assertNotIn("two recalls", out)


class MirroredConstantTests(unittest.TestCase):
    """The mirrors this script keeps of internal/loop's vocabulary, pinned against the Go source in
    this tree."""

    TURN = "internal/loop/turn.go"
    TYPES = "internal/loop/types.go"
    ASSEMBLE = "internal/loop/assemble.go"
    LOOP_PACKAGE = "internal/loop"
    TOOL_CONSTANT_PREFIX = "Tool"
    NON_TOOL_CONSTANTS = ("ToolSourceNative", "ToolSourceStructured", "ToolSourceContent", "ToolSourceTextual", "ToolSourceReference", "ToolSourceEcho")

    def test_the_tool_names_are_the_records_own_vocabulary(self):
        go = go_string_constants(self.TYPES)
        for mirrored, name in (
            (step_trace.TOOL_RECALL, "ToolRecall"),
            (step_trace.TOOL_WRITE_FILE, "ToolWriteFile"),
            (step_trace.TOOL_READ_NODE, "ToolReadNode"),
            (step_trace.TOOL_NOTE, "ToolNote"),
        ):
            self.assertEqual(mirrored, go[name], f"{name} has drifted from this script's mirror")

    def test_the_loop_declares_no_tool_this_script_cannot_narrate(self):
        """Every tool-prefixed constant in the loop is a tool this script narrates or a named non-tool."""
        declared, _ = go_prefixed_constants(self.TOOL_CONSTANT_PREFIX, self.LOOP_PACKAGE)
        tools = {
            name: value for name, value in declared.items() if name not in self.NON_TOOL_CONSTANTS
        }
        self.assertEqual(
            sorted(tools.values()),
            sorted(step_trace.KNOWN_TOOLS),
            f"the loop's {self.TOOL_CONSTANT_PREFIX}-prefixed constants classify as the tools {tools} "
            f"and this script narrates {list(step_trace.KNOWN_TOOLS)}; every such constant is either a "
            f"tool this script must narrate or one of the named non-tools "
            f"{list(self.NON_TOOL_CONSTANTS)}, so a new one reds here until it is classified either way"
        )

    def test_no_tool_prefixed_constant_is_declared_in_a_shape_this_guard_reads_past(self):
        """No tool-prefixed constant is declared in a shape the scan cannot read."""
        _, unreadable = go_prefixed_constants(self.TOOL_CONSTANT_PREFIX, self.LOOP_PACKAGE)
        self.assertEqual(
            [],
            unreadable,
            f"these {self.TOOL_CONSTANT_PREFIX}-prefixed constants are declared in a shape this guard "
            f"can neither read nor honestly leave out of what it classifies: {unreadable}"
        )

    def test_the_note_filing_states_are_the_loops_own_write_states(self):
        text = (pathlib.Path(step_trace.REPO) / self.TYPES).read_text(encoding="utf-8")
        for mirrored, name in ((step_trace.NOTE_STORED, "Stored"), (step_trace.NOTE_UNLINKED, "Unlinked")):
            declared = re.search(r'^\s*' + name + r'\s+WriteState\s*=\s*"([^"]*)"', text, re.MULTILINE)
            self.assertIsNotNone(declared, f"{name} is no longer declared where this mirror reads it")
            self.assertEqual(mirrored, declared.group(1))

    def test_every_mirrored_refusal_sentence_is_the_loops_own(self):
        go = go_string_constants(self.TURN)
        for mirrored, name in (
            (step_trace.REFUSAL_RESERVED_CALL, "errReservedCallRefused"),
            (step_trace.REFUSAL_RECALL_CLOSED, "errRecallClosed"),
            (step_trace.REFUSAL_NO_SUCH_NODE, "errNoSuchNode"),
            (step_trace.REFUSAL_READ_OF_SUBJECT, "errReadOfSubject"),
            (step_trace.REFUSAL_ALREADY_SHOWN_THIS_TURN, "errAlreadyShownThisTurn"),
            (step_trace.ERR_NO_WORKING_DIRECTORY, "errNoWorkingDirectory"),
        ):
            self.assertEqual(mirrored, go[name], f"{name} has drifted from this script's mirror")

    def test_the_too_large_refusal_is_matched_on_a_substring_the_format_string_still_carries(self):
        go = go_string_constants(self.TURN)
        self.assertIn(step_trace.REFUSAL_NODE_TOO_LARGE_MIDDLE, go["errNodeTooLargeFormat"])

    def test_the_archive_only_causes_are_no_longer_constants_in_the_loop(self):
        """None of the archive-only causes is still a constant in the loop."""
        declared = set(go_string_constants(self.TURN, self.TYPES).values())
        for archived in (
            step_trace.ERR_CALL_CAP_REACHED,
            step_trace.ERR_SUPPLEMENTARY_RECALL_FAILED,
            step_trace.ERR_FILE_WRITE_FAILED,
        ):
            self.assertNotIn(archived, declared)

    def test_the_byte_budget_cut_reason_is_assembles_own(self):
        go = go_string_constants(self.ASSEMBLE)
        self.assertEqual(step_trace.CUT_BYTE_BUDGET, go["cutReasonByteBudget"])

    def test_the_self_produced_cut_reason_is_archive_only(self):
        self.assertNotIn(step_trace.CUT_SELF_PRODUCED, go_string_constants(self.ASSEMBLE).values())

    def test_the_write_rejection_prefix_is_built_from_the_loops_own_sentinel(self):
        """WRITE_REJECTED_PREFIX matches the loop's own rejection sentinel."""
        text = (pathlib.Path(step_trace.REPO) / self.TURN).read_text(encoding="utf-8")
        sentinel = re.search(r'ErrWriteRejected\s*=\s*errors\.New\("([^"]*)"\)', text)
        self.assertIsNotNone(sentinel, "ErrWriteRejected is no longer declared where this mirror reads it")
        self.assertEqual(step_trace.WRITE_REJECTED_PREFIX, sentinel.group(1) + ": ")


class TextualSourceNoteTests(unittest.TestCase):
    """A round whose call was written as the opening of the answer text is narrated as exactly that."""

    def test_a_textual_round_is_narrated_as_answer_text_and_not_as_a_record_that_predates_the_field(self):
        lines = step_trace.source_lines({"tool": "recall", "source": "textual"})
        text = " ".join(lines)

        self.assertIn("written as the opening of the model's answer text", text)
        self.assertIn("read-only retrieval tool", text)
        self.assertNotIn("predates the field", text)

    def test_a_reference_round_is_narrated_as_an_id_read_as_a_request_and_not_as_a_record_that_predates_the_field(self):
        text = " ".join(step_trace.source_lines({"tool": "readNode", "source": "reference"}))

        self.assertIn("only the id of a part shown", text)
        self.assertIn("wrote no call", text)
        self.assertNotIn("predates the field", text)

    def test_an_echo_round_is_narrated_as_a_query_read_as_the_clauses_recall_and_not_as_a_record_that_predates_the_field(self):
        text = " ".join(step_trace.source_lines({"tool": "recall", "source": "echo"}))

        self.assertIn("shape of a query", text)
        self.assertIn("wrote no call", text)
        self.assertNotIn("predates the field", text)

    def test_a_structured_round_is_narrated_as_a_validated_response_object_and_not_as_a_record_that_predates_the_field(self):
        text = " ".join(step_trace.source_lines({"tool": "readNode", "source": "structured"}))

        self.assertIn("wrote no call", text)
        self.assertIn("JSON object matching the response contract", text)
        self.assertIn("validated it and took its decision from it", text)
        self.assertNotIn("predates the field", text)

    def test_an_unknown_source_value_is_stated_as_unknown_and_not_as_a_record_that_predates_the_field(self):
        text = " ".join(step_trace.source_lines({"tool": "recall", "source": "novel"}))

        self.assertIn("'novel'", text)
        self.assertNotIn("predates the field", text)

    def test_the_other_sources_keep_their_own_notes(self):
        self.assertEqual(step_trace.source_lines({"source": "native"}), [])
        self.assertIn("fallback", " ".join(step_trace.source_lines({"source": "content"})))
        self.assertIn("predates the field", " ".join(step_trace.source_lines({})))
        self.assertIn("predates the field", " ".join(step_trace.source_lines({"tool": "recall"})))


if __name__ == "__main__":
    unittest.main()

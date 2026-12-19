#!/usr/bin/env python3
"""Table-driven unit tests for the pure functions in compare.py.

    python scripts/test_compare.py
    python -m unittest discover -s scripts -v

No network, no model, no graph, no subprocess. Each test asserts the indictment text a
disposition carries, not only the stage constant it compares equal to. The print-layer tests
capture stdout and assert on the printed sentences and table cells.
"""

import contextlib
import copy
import io
import json
import pickle
import tempfile
import unittest
from unittest import mock
from pathlib import Path

import compare


def task(answer_nodes, subject=1):
    return {"id": "t", "task": "does not matter for these tests", "subject": subject, "answerNodes": answer_nodes}


def record(anchor_id=999, candidates=None, tool_calls=None, limits=None):
    return {
        "anchor": {"id": anchor_id, "type": "documentation", "name": "anchor node", "size": 10},
        "candidates": candidates or [],
        "toolCalls": tool_calls or [],
        "limits": limits or {},
        "answer": "substrate answer",
        "modelCalls": 1,
        "block": "x" * 10,
        "stopReason": {"reason": "stop", "raw": "stop"},
    }


def capture(fn, *args, **kwargs):
    """Run fn(*args, **kwargs), returning its stdout as a string."""
    buf = io.StringIO()
    with contextlib.redirect_stdout(buf):
        fn(*args, **kwargs)
    return buf.getvalue()


class RouteTests(unittest.TestCase):
    """route() is one comparison: node == anchor.id."""

    def test_anchor_route(self):
        self.assertEqual(compare.route(100, record(anchor_id=100)), compare.ROUTE_ANCHOR)

    def test_retrieval_route(self):
        self.assertEqual(compare.route(200, record(anchor_id=100)), compare.ROUTE_RETRIEVAL)

    def test_no_anchor_on_record_is_retrieval_route(self):
        rec = record()
        rec["anchor"] = {}
        self.assertEqual(compare.route(200, rec), compare.ROUTE_RETRIEVAL)


class AnswerNodeReportTests(unittest.TestCase):
    def test_primary_admitted(self):
        rec = record(candidates=[{"id": 200, "rank": 1, "included": True}])
        rows = compare.answer_node_report(task([200]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node_route, compare.ROUTE_RETRIEVAL)
        self.assertEqual(stage, compare.ADMITTED_PRIMARY)
        self.assertEqual(rank, 1)
        self.assertIsNone(detail)
        self.assertIn("reached the model in the initial context block", stage.indictment)

    def test_primary_cut_then_supplementary_recovered(self):
        """In the initial candidates but cut, recovered later: the indictment names the budget, not the
        candidate limit, and the detail carries the real cutReason."""
        rec = record(
            candidates=[{"id": 300, "rank": 5, "included": False, "cutReason": "byte budget exceeded"}],
            tool_calls=[{"query": "q", "results": [{"id": 300, "rank": 1, "included": True}]}],
        )
        rows = compare.answer_node_report(task([300]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node_route, compare.ROUTE_RETRIEVAL)
        self.assertEqual(stage, compare.ADMITTED_SUPPLEMENTARY_RECOVERED)
        self.assertEqual(rank, 1)
        self.assertEqual(detail, "initial recall ranked it #5 but assembly cut it (byte budget exceeded)")
        self.assertIn("recall query worked", stage.indictment)
        self.assertIn("never the candidate limit", stage.indictment)

    def test_genuine_supplementary_miss(self):
        """Absent from the initial candidates: the indictment names the query or the candidate limit,
        never only the query."""
        rec = record(
            candidates=[],
            tool_calls=[{"query": "q", "results": [{"id": 400, "rank": 2, "included": True}]}],
        )
        rows = compare.answer_node_report(task([400]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node_route, compare.ROUTE_RETRIEVAL)
        self.assertEqual(stage, compare.ADMITTED_SUPPLEMENTARY)
        self.assertEqual(rank, 2)
        self.assertIsNone(detail)
        self.assertIn("candidate limit", stage.indictment)
        self.assertIn("cannot tell those two apart", stage.indictment)
        self.assertNotIn("missed the answer entirely", stage.indictment)

    def test_supplementary_cut(self):
        """Found and cut only by a supplementary round is RETRIEVED_CUT_SUPPLEMENTARY, not RETRIEVED_CUT."""
        rec = record(
            candidates=[],
            tool_calls=[{"query": "q", "results": [{"id": 500, "rank": 3, "included": False, "cutReason": "byte budget exceeded"}]}],
        )
        rows = compare.answer_node_report(task([500]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node_route, compare.ROUTE_RETRIEVAL)
        self.assertEqual(stage, compare.RETRIEVED_CUT_SUPPLEMENTARY)
        self.assertEqual(rank, 3)
        self.assertEqual(detail, "cut at a supplementary round: byte budget exceeded")
        self.assertIn("SupplementaryByteBudget", stage.indictment)
        self.assertNotEqual(stage, compare.RETRIEVED_CUT)

    def test_self_produced_cut(self):
        """Cut as self-produced and never recovered: RETRIEVED_CUT, with the real cutReason in the detail."""
        rec = record(candidates=[{"id": 600, "rank": 2, "included": False, "cutReason": "self-produced"}])
        rows = compare.answer_node_report(task([600]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node_route, compare.ROUTE_RETRIEVAL)
        self.assertEqual(stage, compare.RETRIEVED_CUT)
        self.assertEqual(rank, 2)
        self.assertEqual(detail, "cut at the initial round: self-produced")
        self.assertIn("no supplementary round on this task recovered it", stage.indictment)

    def test_not_retrieved(self):
        rec = record(candidates=[], tool_calls=[])
        rows = compare.answer_node_report(task([700]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node_route, compare.ROUTE_RETRIEVAL)
        self.assertEqual(stage, compare.NOT_RETRIEVED)
        self.assertIsNone(rank)
        self.assertIsNone(detail)

    def test_no_answer_nodes_named(self):
        self.assertEqual(compare.answer_node_report(task([]), record()), [])
        self.assertEqual(compare.answer_node_report({"id": "t", "task": "x", "subject": 1}, record()), [])


class AnchorAxisTests(unittest.TestCase):
    """The anchor route wins even when the same id is also an admitted candidate, a cut candidate
    or a supplementary hit: route `anchor`, stage None."""

    def test_anchor_also_admitted_candidate(self):
        rec = record(
            anchor_id=100,
            candidates=[{"id": 100, "rank": 1, "included": True}],
        )
        rows = compare.answer_node_report(task([100]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node, 100)
        self.assertEqual(node_route, compare.ROUTE_ANCHOR)
        self.assertIsNone(stage)
        self.assertIsNone(rank)
        self.assertIsNone(detail)

    def test_anchor_also_cut_candidate(self):
        """The anchor's id is also a cut candidate; it must not read as RETRIEVED_CUT."""
        rec = record(
            anchor_id=100,
            candidates=[{"id": 100, "rank": 3, "included": False, "cutReason": "byte budget exceeded"}],
        )
        rows = compare.answer_node_report(task([100]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node, 100)
        self.assertEqual(node_route, compare.ROUTE_ANCHOR)
        self.assertIsNone(stage)
        self.assertIsNone(rank)
        self.assertIsNone(detail)

    def test_anchor_also_supplementary_hit(self):
        rec = record(
            anchor_id=100,
            tool_calls=[{"query": "q", "results": [{"id": 100, "rank": 1, "included": True}]}],
        )
        rows = compare.answer_node_report(task([100]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node, 100)
        self.assertEqual(node_route, compare.ROUTE_ANCHOR)
        self.assertIsNone(stage)
        self.assertIsNone(rank)
        self.assertIsNone(detail)

    def test_anchor_absent_from_both(self):
        """The anchor is named as an answer node and appears nowhere else in the record."""
        rec = record(anchor_id=100, candidates=[], tool_calls=[])
        rows = compare.answer_node_report(task([100]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertEqual(node, 100)
        self.assertEqual(node_route, compare.ROUTE_ANCHOR)
        self.assertIsNone(stage)
        self.assertIsNone(rank)
        self.assertIsNone(detail)


class TaskStageTests(unittest.TestCase):
    def test_unlabelled_when_no_answer_nodes(self):
        self.assertEqual(compare.task_stage(task([]), record()), compare.UNLABELLED)

    def test_precedence_recovered_beats_genuine_miss(self):
        rec = record(
            candidates=[
                {"id": 10, "rank": 1, "included": False, "cutReason": "byte budget exceeded"},
            ],
            tool_calls=[{"query": "q", "results": [
                {"id": 10, "rank": 1, "included": True},
                {"id": 20, "rank": 4, "included": True},
            ]}],
        )
        self.assertEqual(compare.task_stage(task([20, 10]), rec), compare.ADMITTED_SUPPLEMENTARY_RECOVERED)

    def test_precedence_initial_cut_beats_supplementary_cut(self):
        rec = record(
            candidates=[
                {"id": 10, "rank": 1, "included": False, "cutReason": "byte budget exceeded"},
            ],
            tool_calls=[{"query": "q", "results": [
                {"id": 20, "rank": 1, "included": False, "cutReason": "byte budget exceeded"},
            ]}],
        )
        self.assertEqual(compare.task_stage(task([20, 10]), rec), compare.RETRIEVED_CUT)

    def test_precedence_primary_beats_supplementary_and_cuts(self):
        rec = record(
            candidates=[
                {"id": 10, "rank": 1, "included": True},
                {"id": 30, "rank": 2, "included": False, "cutReason": "byte budget exceeded"},
            ],
            tool_calls=[{"query": "q", "results": [{"id": 20, "rank": 1, "included": True}]}],
        )
        self.assertEqual(compare.task_stage(task([20, 30, 10]), rec), compare.ADMITTED_PRIMARY)


class TaskStageAnchorTests(unittest.TestCase):
    """The anchor is not in STAGE_PRECEDENCE: an anchor row carries no stage and wins no precedence."""

    def test_anchor_restored_to_stage_precedence_reddens(self):
        """One node retrieved and cut plus the anchor reports RETRIEVED_CUT, not an anchor stage."""
        rec = record(
            anchor_id=50,
            candidates=[
                {"id": 20, "rank": 2, "included": False, "cutReason": "byte budget exceeded"},
            ],
        )
        self.assertEqual(compare.task_stage(task([20, 50]), rec), compare.RETRIEVED_CUT)

    def test_anchor_counted_in_found_reddens(self):
        """Node 20 admitted, node 50 the anchor: the ratio reads 1/1, never 2/2."""
        rec = record(
            anchor_id=50,
            candidates=[{"id": 20, "rank": 1, "included": True}],
        )
        rows = compare.answer_node_report(task([20, 50]), rec)
        self.assertEqual(compare.node_ratio(rows), (1, 1))

    def test_anchor_admitted_to_attribution_gate_reddens(self):
        """The anchor counts as arrived by route alone; its stage is None, never an admitted stage."""
        rec = record(anchor_id=50)
        rows = compare.answer_node_report(task([50]), rec)
        node, node_route, stage, rank, detail = rows[0]
        self.assertIsNone(stage)
        self.assertNotIn(stage, compare.ADMITTED_STAGES)
        self.assertTrue(compare.arrived(rows[0]))


class AnchorOnlyTaskTests(unittest.TestCase):
    """A task whose answer nodes are all the anchor reports ANCHOR_ONLY, distinct from UNLABELLED."""

    def test_single_anchor_only_task(self):
        rec = record(anchor_id=50)
        self.assertEqual(compare.task_stage(task([50]), rec), compare.ANCHOR_ONLY)

    def test_multiple_answer_nodes_all_anchor(self):
        """The anchor id named more than once still leaves the eligible population empty."""
        rec = record(anchor_id=50)
        self.assertEqual(compare.task_stage(task([50, 50]), rec), compare.ANCHOR_ONLY)

    def test_anchor_only_is_not_unlabelled(self):
        self.assertNotEqual(compare.ANCHOR_ONLY, compare.UNLABELLED)

    def test_anchor_only_node_ratio_is_none(self):
        rec = record(anchor_id=50)
        rows = compare.answer_node_report(task([50]), rec)
        self.assertIsNone(compare.node_ratio(rows))


class NodeRatioTests(unittest.TestCase):
    """Anchor rows leave both halves of the ratio; a zero denominator is None."""

    def test_zero_answer_nodes_is_none(self):
        self.assertIsNone(compare.node_ratio([]))

    def test_t1_shape_zero_of_two(self):
        """Three named nodes, one the anchor and two retrieval-eligible, neither admitted: 0/2."""
        rec = record(
            anchor_id=50,
            candidates=[{"id": 10, "rank": 1, "included": False, "cutReason": "byte budget exceeded"}],
        )
        rows = compare.answer_node_report(task([10, 20, 50]), rec)
        self.assertEqual(compare.node_ratio(rows), (0, 2))

    def test_anchor_never_in_numerator(self):
        """An admitted-looking anchor row never inflates `found`."""
        rec = record(anchor_id=50, candidates=[{"id": 10, "rank": 1, "included": True}])
        rows = compare.answer_node_report(task([10, 50]), rec)
        self.assertEqual(compare.node_ratio(rows), (1, 1))


class ArrivedTests(unittest.TestCase):
    """A row is arrived if its route is anchor or its stage is one of the three admitted stages."""

    def test_anchor_row_arrived(self):
        rec = record(anchor_id=50)
        rows = compare.answer_node_report(task([50]), rec)
        self.assertTrue(compare.arrived(rows[0]))

    def test_admitted_row_arrived(self):
        rec = record(candidates=[{"id": 10, "rank": 1, "included": True}])
        rows = compare.answer_node_report(task([10]), rec)
        self.assertTrue(compare.arrived(rows[0]))

    def test_cut_row_did_not_arrive(self):
        rec = record(candidates=[{"id": 10, "rank": 1, "included": False, "cutReason": "byte budget exceeded"}])
        rows = compare.answer_node_report(task([10]), rec)
        self.assertFalse(compare.arrived(rows[0]))

    def test_not_retrieved_row_did_not_arrive(self):
        rec = record(candidates=[], tool_calls=[])
        rows = compare.answer_node_report(task([10]), rec)
        self.assertFalse(compare.arrived(rows[0]))

    def test_t4_shape_arrival_fires_completion_does_not(self):
        """One node the anchor, the other never retrieved: any() is True, all() is False."""
        rec = record(anchor_id=101, candidates=[], tool_calls=[])
        rows = compare.answer_node_report(task([101, 102], subject=101), rec)
        self.assertTrue(any(compare.arrived(r) for r in rows))
        self.assertFalse(all(compare.arrived(r) for r in rows))

    def test_t2_shape_both_fire(self):
        """One node the anchor, the other admitted: any() and all() are both True."""
        rec = record(anchor_id=201, candidates=[{"id": 202, "rank": 1, "included": True}])
        rows = compare.answer_node_report(task([201, 202], subject=201), rec)
        self.assertTrue(any(compare.arrived(r) for r in rows))
        self.assertTrue(all(compare.arrived(r) for r in rows))

    def test_neither_fires_when_nothing_arrived(self):
        rec = record(candidates=[], tool_calls=[])
        rows = compare.answer_node_report(task([10, 20]), rec)
        self.assertFalse(any(compare.arrived(r) for r in rows))
        self.assertFalse(all(compare.arrived(r) for r in rows))


class DescribeCutTests(unittest.TestCase):
    def test_missing_assembly_byte_budget(self):
        """With remaining_budget None, describe_cut says it cannot tell an oversized row from a
        cumulative overflow."""
        row = {"id": 900, "size": 4096, "cutReason": compare.CUT_BYTE_BUDGET}
        message = compare.describe_cut(row, None)
        self.assertIn("carries no assemblyByteBudget", message)
        self.assertIn("cannot be computed from here", message)

    def test_individually_oversized(self):
        row = {"id": 901, "size": 5000, "cutReason": compare.CUT_BYTE_BUDGET}
        message = compare.describe_cut(row, 4000)
        self.assertIn("exceeds the 4000-byte budget left for candidates", message)
        self.assertIn("regardless of rank", message)

    def test_cumulative_cut(self):
        row = {"id": 902, "size": 100, "cutReason": compare.CUT_BYTE_BUDGET}
        message = compare.describe_cut(row, 4000)
        self.assertIn("fits the 4000-byte budget left for candidates alone but not after", message)

    def test_boundary_size_equals_budget_is_not_oversized(self):
        """size == remaining_budget fits the budget alone and lands in the cumulative-cut branch."""
        row = {"id": 904, "size": 4000, "cutReason": compare.CUT_BYTE_BUDGET}
        message = compare.describe_cut(row, 4000)
        self.assertIn("fits the 4000-byte budget left for candidates alone but not after", message)
        self.assertNotIn("exceeds the", message)

    def test_self_produced(self):
        row = {"id": 903, "size": 10, "cutReason": compare.CUT_SELF_PRODUCED}
        message = compare.describe_cut(row, 4000)
        self.assertIn("self-produced", message)
        self.assertIn("refused it before the byte budget was consulted", message)

    def test_unavailable_row_charged_zero_rendered_bytes_is_not_replaced_by_its_size(self):
        row = {"id": 7, "size": 9000, "renderedSize": 0, "cutReason": compare.CUT_BYTE_BUDGET}
        message = compare.describe_cut(row, 4000)
        self.assertIn("0 bytes fits the 4000-byte budget", message)

    def test_record_without_rendered_size_is_charged_its_size(self):
        row = {"id": 8, "size": 9000, "cutReason": compare.CUT_BYTE_BUDGET}
        message = compare.describe_cut(row, 4000)
        self.assertIn("9000 bytes alone exceeds the 4000-byte budget", message)


class RemainingAfterAnchorTests(unittest.TestCase):
    """remaining_after_anchor is the budget less the anchor's charged bytes, floored at zero."""

    def test_subtracts_anchor_from_budget(self):
        self.assertEqual(compare.remaining_after_anchor(60000, 18208), 41792)

    def test_floors_at_zero_when_anchor_exceeds_budget(self):
        self.assertEqual(compare.remaining_after_anchor(60000, 70660), 0)

    def test_none_when_budget_unknown(self):
        self.assertIsNone(compare.remaining_after_anchor(None, 18208))

    def test_none_when_anchor_size_unknown(self):
        self.assertIsNone(compare.remaining_after_anchor(60000, None))


class TranscriptOutputBudgetTests(unittest.TestCase):
    """transcript_output_budget reads limits.judgementBudget and fails loudly on any limits shape it
    does not recognise."""

    def test_reads_judgement_budget(self):
        self.assertEqual(compare.transcript_output_budget("t1", {"judgementBudget": 4096}), 4096)

    def test_does_not_read_derivation_budget(self):
        """derivationBudget and judgementBudget both present and different: judgementBudget is read."""
        limits = {"derivationBudget": 111, "judgementBudget": 222}
        self.assertEqual(compare.transcript_output_budget("t1", limits), 222)

    def test_raises_when_limits_is_none(self):
        with self.assertRaises(compare.CompareFailure) as ctx:
            compare.transcript_output_budget("t1", None)
        self.assertIn("t1", str(ctx.exception))
        self.assertIn("limits", str(ctx.exception))

    def test_a_limits_object_without_a_judgement_budget_is_unbounded(self):
        """An empty limits object means unbounded; no limits object at all is a different case."""
        self.assertIsNone(compare.transcript_output_budget("t1", {}))
        self.assertIsNone(compare.transcript_output_budget("t1", {"candidateLimit": 20, "maxModelCalls": 6}))

    def test_a_zero_judgement_budget_is_unbounded(self):
        self.assertIsNone(compare.transcript_output_budget("t1", {"judgementBudget": 0}))

    def test_an_unbounded_transcript_request_carries_no_max_tokens(self):
        sent = []

        class Reply:
            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

            def read(self):
                return b'{"choices":[{"message":{"content":"x"},"finish_reason":"stop"}]}'

        def capture(request, timeout):
            sent.append(json.loads(request.data))
            return Reply()

        with mock.patch.object(compare.urllib.request, "urlopen", capture):
            compare.chat("http://m", "model", "", "hello", compare.transcript_output_budget("t1", {}), 5)
            compare.chat("http://m", "model", "", "hello", compare.transcript_output_budget("t1", {"judgementBudget": 300}), 5)

        self.assertNotIn("max_tokens", sent[0])
        self.assertEqual(sent[1]["max_tokens"], 300)

    def test_raises_on_the_pre_split_wire_shape(self):
        """A record with only the retired maxOutputTokens field raises."""
        with self.assertRaises(compare.CompareFailure) as ctx:
            compare.transcript_output_budget("t1", {"maxOutputTokens": 4096})
        self.assertIn("limits", str(ctx.exception))

    def test_failure_message_names_the_task(self):
        with self.assertRaises(compare.CompareFailure) as ctx:
            compare.transcript_output_budget("t3-second-ask-worse", None)
        self.assertIn("t3-second-ask-worse", str(ctx.exception))


class DescribeCutReclassifiesAgainstRemainingBudgetTests(unittest.TestCase):
    """A candidate between the raw budget and the anchor-charged budget is reclassified from a
    cumulative cut to individually oversized."""

    ANCHOR_SIZE = 18208
    ASSEMBLY_BYTE_BUDGET = 60000
    STRADDLING_CANDIDATE = {
        "id": 104, "size": 43273, "cutReason": compare.CUT_BYTE_BUDGET,
    }

    def test_against_raw_budget_reads_as_cumulative_cut(self):
        message = compare.describe_cut(self.STRADDLING_CANDIDATE, self.ASSEMBLY_BYTE_BUDGET)
        self.assertIn("fits the 60000-byte budget left for candidates alone but not after", message)

    def test_against_remaining_budget_reads_as_individually_oversized(self):
        remaining = compare.remaining_after_anchor(self.ASSEMBLY_BYTE_BUDGET, self.ANCHOR_SIZE)
        self.assertEqual(remaining, 41792)
        message = compare.describe_cut(self.STRADDLING_CANDIDATE, remaining)
        self.assertIn("exceeds the 41792-byte budget left for candidates", message)
        self.assertIn("regardless of rank", message)
        self.assertNotIn("fits the", message)


class SupplementaryByIdTests(unittest.TestCase):
    def test_included_wins_across_rounds(self):
        """Round 1 includes node 42 and round 2 cuts it: it stays included."""
        rec = record(tool_calls=[
            {"query": "q1", "results": [{"id": 42, "rank": 1, "included": True}]},
            {"query": "q2", "results": [{"id": 42, "rank": 5, "included": False, "cutReason": "byte budget exceeded"}]},
        ])
        by_id = compare._supplementary_by_id(rec)
        self.assertTrue(by_id[42]["included"])

    def test_cut_then_included_also_ends_up_included(self):
        """Round 1 cuts it and round 2 includes it: it ends up included."""
        rec = record(tool_calls=[
            {"query": "q1", "results": [{"id": 42, "rank": 5, "included": False, "cutReason": "byte budget exceeded"}]},
            {"query": "q2", "results": [{"id": 42, "rank": 1, "included": True}]},
        ])
        by_id = compare._supplementary_by_id(rec)
        self.assertTrue(by_id[42]["included"])


class StagePicklingTests(unittest.TestCase):
    """A Stage survives copy, deepcopy and a pickle round trip with its indictment."""

    def test_copy_preserves_indictment(self):
        copied = copy.copy(compare.ADMITTED_PRIMARY)
        self.assertEqual(copied, compare.ADMITTED_PRIMARY)
        self.assertEqual(copied.indictment, compare.ADMITTED_PRIMARY.indictment)

    def test_pickle_roundtrip_preserves_indictment(self):
        restored = pickle.loads(pickle.dumps(compare.ADMITTED_PRIMARY))
        self.assertEqual(restored, compare.ADMITTED_PRIMARY)
        self.assertEqual(restored.indictment, compare.ADMITTED_PRIMARY.indictment)


class LoadTasksAnswerNodeDedupeTests(unittest.TestCase):
    """A repeated answer node id in the task set file is deduped at load time."""

    def test_duplicate_answer_nodes_are_deduped_in_order(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "tasks.json"
            path.write_text(
                json.dumps([{"id": "t1", "task": "hello", "subject": 1, "answerNodes": [5, 3, 5, 7, 3]}]),
                encoding="utf-8",
            )
            rows = compare.load_tasks(str(path), only=None)
            self.assertEqual(rows[0]["answerNodes"], [5, 3, 7])


class LoadTasksDuplicateTextTests(unittest.TestCase):
    """A task set that names one text twice is an authoring error the loader refuses, and
    --only never runs one id twice."""

    def _write(self, tmp, rows):
        path = Path(tmp) / "tasks.json"
        path.write_text(json.dumps(rows), encoding="utf-8")
        return str(path)

    def test_same_text_differing_only_in_whitespace_is_refused_as_an_authoring_error(self):
        rows = [
            {"id": "t1", "task": "write the   file", "subject": 1},
            {"id": "t2", "task": "write the file\n", "subject": 1},
        ]
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(compare.CompareFailure) as caught:
                compare.load_tasks(self._write(tmp, rows), only=None)
        message = str(caught.exception)
        self.assertIn("authoring error", message)
        self.assertIn("write the file", message)
        self.assertNotRegex(message, r"(?i)\bread\w*\b.*\bback\b")
        self.assertNotIn("run record", message)
        self.assertNotRegex(message, r"#\d")

    def test_distinct_texts_are_accepted(self):
        rows = [
            {"id": "t1", "task": "write the file", "subject": 1},
            {"id": "t2", "task": "read the file", "subject": 1},
        ]
        with tempfile.TemporaryDirectory() as tmp:
            loaded = compare.load_tasks(self._write(tmp, rows), only=None)
        self.assertEqual([row["id"] for row in loaded], ["t1", "t2"])

    def test_only_naming_one_id_twice_runs_it_once(self):
        rows = [
            {"id": "t1", "task": "write the file", "subject": 1},
            {"id": "t2", "task": "read the file", "subject": 1},
        ]
        with tempfile.TemporaryDirectory() as tmp:
            loaded = compare.load_tasks(self._write(tmp, rows), only="t1,t1")
        self.assertEqual([row["id"] for row in loaded], ["t1"])


class LoadTasksSelfReferentialWarningTests(unittest.TestCase):
    """load_tasks warns once on any task whose subject is among its own answerNodes, never refuses."""

    def _load(self, rows, only=None):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "tasks.json"
            path.write_text(json.dumps(rows), encoding="utf-8")
            import contextlib
            import io
            buf = io.StringIO()
            with contextlib.redirect_stdout(buf):
                loaded = compare.load_tasks(str(path), only=only)
            return loaded, buf.getvalue()

    def test_warns_when_subject_is_its_own_answer_node(self):
        rows = [{"id": "t1", "task": "hello", "subject": 203, "answerNodes": [202, 203, 204]}]
        loaded, out = self._load(rows)
        self.assertEqual(len(loaded), 1)
        self.assertIn("WARN", out)
        self.assertIn("t1", out)
        self.assertIn("own subject", out)

    def test_no_warning_when_subject_is_not_named(self):
        rows = [{"id": "t3", "task": "hello", "subject": 204, "answerNodes": [205]}]
        _, out = self._load(rows)
        self.assertEqual(out, "")

    def test_no_warning_when_task_names_no_answer_nodes(self):
        rows = [{"id": "t0", "task": "hello", "subject": 1}]
        _, out = self._load(rows)
        self.assertEqual(out, "")

    def test_warning_reflects_only_filter(self):
        """The warning is about the tasks actually selected to run, not every row in the file --
        a task excluded by --only should not appear in the warning."""
        rows = [
            {"id": "t1", "task": "self-ref", "subject": 203, "answerNodes": [202, 203]},
            {"id": "t3", "task": "clean", "subject": 204, "answerNodes": [205]},
        ]
        _, out = self._load(rows, only="t3")
        self.assertEqual(out, "")


class AdmittedStagesCoverageTests(unittest.TestCase):
    """Every member of ADMITTED_STAGES counts as arrived and found."""

    def test_admitted_primary_is_arrived_and_found(self):
        rec = record(candidates=[{"id": 10, "rank": 1, "included": True}])
        rows = compare.answer_node_report(task([10]), rec)
        self.assertTrue(compare.arrived(rows[0]))
        self.assertEqual(compare.node_ratio(rows), (1, 1))

    def test_admitted_supplementary_is_arrived_and_found(self):
        """Admitted only by a supplementary round: arrived and found."""
        rec = record(candidates=[], tool_calls=[{"query": "q", "results": [{"id": 400, "rank": 2, "included": True}]}])
        rows = compare.answer_node_report(task([400]), rec)
        self.assertTrue(compare.arrived(rows[0]))
        self.assertEqual(compare.node_ratio(rows), (1, 1))

    def test_admitted_supplementary_recovered_is_arrived_and_found(self):
        """Cut initially and recovered by a supplementary round: arrived and found."""
        rec = record(
            candidates=[{"id": 300, "rank": 5, "included": False, "cutReason": "byte budget exceeded"}],
            tool_calls=[{"query": "q", "results": [{"id": 300, "rank": 1, "included": True}]}],
        )
        rows = compare.answer_node_report(task([300]), rec)
        self.assertTrue(compare.arrived(rows[0]))
        self.assertEqual(compare.node_ratio(rows), (1, 1))


class PrintTaskOutputTests(unittest.TestCase):
    """print_task's arrival line, completion line and anchor route note, read from real stdout."""

    ARRIVAL = "At least one named answer node reached the model"
    COMPLETION = "The mechanical attribution stops here"
    ANCHOR_NOTE = "the anchor route:"

    def _run(self, t, rec):
        transcript = {"answer": "transcript answer", "finishReason": "stop"}
        return capture(compare.print_task, t, rec, transcript)

    def test_a_supplementary_round_that_re_returned_held_rows_says_how_many_were_already_held(self):
        rows = [{"id": 11, "rank": 1, "included": True, "held": True}, {"id": 52, "rank": 2, "included": True}]
        out = self._run(task([52]), record(tool_calls=[{"query": "again", "results": rows}]))
        self.assertIn("-> 2 of 2 admitted (1 already held)", out)

    def test_a_round_that_held_nothing_prints_no_held_note(self):
        rows = [{"id": 52, "rank": 1, "included": True}]
        out = self._run(task([52]), record(tool_calls=[{"query": "fresh", "results": rows}]))
        self.assertIn("-> 1 of 1 admitted", out)
        self.assertNotIn("already held", out)

    def test_the_supplementary_cut_stage_no_longer_calls_its_room_the_raw_budget(self):
        self.assertIn("at most SupplementaryByteBudget", compare.RETRIEVED_CUT_SUPPLEMENTARY.indictment)
        self.assertIn("working memory", compare.RETRIEVED_CUT_SUPPLEMENTARY.indictment)

    def test_t4_shape_arrival_present_completion_absent(self):
        """One node the anchor, the other never retrieved: the arrival line prints, the completion line
        does not."""
        rec = record(anchor_id=101, candidates=[], tool_calls=[])
        out = self._run(task([101, 102], subject=101), rec)
        self.assertIn(self.ARRIVAL, out)
        self.assertNotIn(self.COMPLETION, out)
        self.assertIn("answer node #102: not retrieved", out)
        self.assertIn(self.ANCHOR_NOTE, out)

    def test_t2_shape_both_present(self):
        """One node the anchor, the other admitted: both lines print."""
        rec = record(anchor_id=201, candidates=[{"id": 202, "rank": 1, "included": True}])
        out = self._run(task([201, 202], subject=201), rec)
        self.assertIn(self.ARRIVAL, out)
        self.assertIn(self.COMPLETION, out)
        self.assertIn(self.ANCHOR_NOTE, out)

    def test_neither_shape_neither_line_present(self):
        """No anchor row and nothing admitted: neither line prints and no anchor route note appears."""
        rec = record(
            anchor_id=999,
            candidates=[{"id": 10, "rank": 1, "included": False, "cutReason": "byte budget exceeded"}],
        )
        out = self._run(task([10, 20]), rec)
        self.assertNotIn(self.ARRIVAL, out)
        self.assertNotIn(self.COMPLETION, out)
        self.assertNotIn(self.ANCHOR_NOTE, out)

    def test_anchor_only_completion_is_hedged(self):
        """An anchor-only task prints a completion line that says nothing was admitted by retrieval."""
        rec = record(anchor_id=50)
        out = self._run(task([50], subject=50), rec)
        self.assertIn(self.COMPLETION, out)
        self.assertIn("none of them was admitted by retrieval", out)
        self.assertNotIn("an admitted node that the answer ignores indicts the prompt", out)

    def test_call_site_charges_anchor_before_describe_cut(self):
        """print_task passes describe_cut the anchor-charged remaining budget, not the raw
        assemblyByteBudget."""
        rec = record(
            anchor_id=103,
            candidates=[
                {"id": 104, "size": 43273, "cutReason": compare.CUT_BYTE_BUDGET, "rank": 1, "included": False},
            ],
            limits={"assemblyByteBudget": 60000},
        )
        rec["anchor"]["size"] = 18208
        out = self._run(task([]), rec)
        self.assertIn(
            "CUT #104: 43273 bytes alone exceeds the 41792-byte budget left for candidates", out
        )
        self.assertNotIn(
            "fits the 60000-byte budget left for candidates alone but not after", out
        )

    def test_new_shape_record_charges_rendered_bytes_for_anchor_and_row(self):
        rec = record(
            anchor_id=103,
            candidates=[
                {
                    "id": 104, "size": 43273, "renderedSize": 30000,
                    "cutReason": compare.CUT_BYTE_BUDGET, "rank": 1, "included": False,
                },
            ],
            limits={"assemblyByteBudget": 60000},
        )
        rec["anchor"].update({"size": 18208, "renderedSize": 5000})
        out = self._run(task([]), rec)
        self.assertIn("anchor: #103 documentation 5000 bytes", out)
        self.assertIn(
            "CUT #104: 30000 bytes fits the 55000-byte budget left for candidates alone but not after",
            out,
        )


class PrintTableOutputTests(unittest.TestCase):
    """print_table's nodes and anchor columns and footnote, read from real stdout."""

    def _row_tokens(self, out, task_id):
        line = next(l for l in out.splitlines() if l.strip().startswith(task_id))
        return line.split()

    def test_t1_shape_nodes_and_anchor_columns(self):
        """One anchor and two unadmitted retrieval-eligible nodes: nodes reads 0/2, anchor reads 1."""
        rec = record(
            anchor_id=50,
            candidates=[{"id": 10, "rank": 1, "included": False, "cutReason": "byte budget exceeded"}],
        )
        t = task([10, 20, 50], subject=50)
        t["id"] = "t1-shape"
        transcript = {"answer": "x", "finishReason": "stop"}
        out = capture(compare.print_table, [(t, rec, transcript)])
        tokens = self._row_tokens(out, "t1-shape")
        self.assertEqual(tokens[4], "0/2")
        self.assertEqual(tokens[5], "1")

    def test_anchor_column_dash_when_no_anchor_named(self):
        rec = record(anchor_id=999, candidates=[{"id": 10, "rank": 1, "included": True}])
        t = task([10], subject=1)
        t["id"] = "no-anchor-shape"
        transcript = {"answer": "x", "finishReason": "stop"}
        out = capture(compare.print_table, [(t, rec, transcript)])
        tokens = self._row_tokens(out, "no-anchor-shape")
        self.assertEqual(tokens[5], "-")

    def test_anchor_only_task_nodes_cell_is_dash_never_zero_ratio(self):
        """An anchor-only task's nodes cell prints '-', never 0/0 or 0/1."""
        rec = record(anchor_id=50)
        t = task([50], subject=50)
        t["id"] = "anchor-only-shape"
        transcript = {"answer": "x", "finishReason": "stop"}
        out = capture(compare.print_table, [(t, rec, transcript)])
        tokens = self._row_tokens(out, "anchor-only-shape")
        self.assertEqual(tokens[4], "-")
        self.assertEqual(tokens[5], "1")
        self.assertNotEqual(tokens[4], "0/0")
        self.assertNotEqual(tokens[4], "0/1")


if __name__ == "__main__":
    unittest.main()

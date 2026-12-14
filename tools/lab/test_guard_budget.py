#!/usr/bin/env python3
"""Offline tests for the zq3 guard-budget gate (task 725, r35 pre-mortem PM-4).

Each test writes a synthetic bootstrap journal (the real /3 record shape)
and asks the gate for a decision at a chosen time after the launch intent.
The times come from the measured zq3-r28 to zq3-r34 timelines (the run plan's
"Measured timeline" table): a typical run (zq3-r28) and a run at every
measured maximum, under which the be4 order lost T9 to T11.
"""
import contextlib
import datetime
import importlib.util
import io
import json
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("guard_budget", HERE / "guard-budget.py")
GB = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(GB)

LAUNCH = datetime.datetime(2026, 12, 20, 6, 37, 6, 250000, tzinfo=datetime.timezone.utc)
VERSION = "homelabfs-zq3-bootstrap-journal/3"

# Launch-relative seconds from the run plan's measured timeline.
R28_T7_GATE = 1259        # zq3-r28: T6 evidence saved at launch + 1259 s
MEASURED_MAX_T7_GATE = 1934  # every T1-T6 maximum plus the 71 s gap
PREMORTEM_LATE_T9 = 2365  # PM-4's late end: T9 after a worst-case T7


def utc(offset):
    moment = LAUNCH + datetime.timedelta(seconds=offset)
    return moment.strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def records(launches=1, version=VERSION):
    out = [{"kind": "run", "version": version, "seq": 0, "utc": utc(-40)},
           {"kind": "intent", "step": "host-preflight", "version": version, "seq": 1, "utc": utc(-30)},
           {"kind": "result", "step": "host-preflight", "outcome": "ok", "detail": {},
            "version": version, "seq": 2, "utc": utc(-1)}]
    for index in range(launches):
        out.append({"kind": "intent", "step": "launch", "version": version,
                    "seq": len(out), "utc": utc(index * 5)})
    out.append({"kind": "result", "step": "launch", "outcome": "ok", "detail": {},
                "version": version, "seq": len(out), "utc": utc(31)})
    return out


class Journal:
    def __init__(self, test, lines=None, raw=None):
        self.dir = tempfile.TemporaryDirectory()
        test.addCleanup(self.dir.cleanup)
        self.path = Path(self.dir.name) / "journal.jsonl"
        if raw is None:
            raw = "".join(json.dumps(r, sort_keys=True) + "\n" for r in (records() if lines is None else lines))
        self.path.write_text(raw)


def run(journal, step, offset):
    now = (LAUNCH + datetime.timedelta(seconds=offset)).timestamp()
    out = io.StringIO()
    with contextlib.redirect_stdout(out):
        rc = GB.main([str(journal.path)] + ([step] if step else []), now=now)
    text = out.getvalue()
    return rc, (json.loads(text) if text.strip() else None)


class Decisions(unittest.TestCase):
    def test_typical_run_runs_t7_then_t9(self):
        journal = Journal(self)
        rc, report = run(journal, "T7", R28_T7_GATE)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(report["charged"], ["T7", "T9"])
        # A worst-case T7 plus the measured 71 s gap still leaves T9 its own GO.
        rc, report = run(journal, "T9", R28_T7_GATE + GB.STEP_SECONDS["T7"] + GB.T7_T9_GAP_SECONDS)
        self.assertEqual((rc, report["decision"]), (0, "GO"))

    def test_measured_max_run_yields_t7_to_t9(self):
        journal = Journal(self)
        rc, report = run(journal, "T7", MEASURED_MAX_T7_GATE)
        self.assertEqual((rc, report["decision"]), (1, "STOP"))
        self.assertEqual(report["then"], "T9")
        rc, report = run(journal, "T9", MEASURED_MAX_T7_GATE)
        self.assertEqual((rc, report["decision"]), (0, "GO"))

    def test_be4_order_lost_t9_on_the_measured_max_run(self):
        # The old order: T7 alone would say GO at the measured-max gate, and
        # T9 after a worst-case T7 then STOPs. This is the PM-4 failure.
        journal = Journal(self)
        rc, _ = run(journal, "T7run", MEASURED_MAX_T7_GATE)
        self.assertEqual(rc, 0)
        rc, report = run(journal, "T9", MEASURED_MAX_T7_GATE + GB.STEP_SECONDS["T7"])
        self.assertEqual((rc, report["decision"]), (1, "STOP"))
        rc, report = run(journal, "T9", PREMORTEM_LATE_T9)
        self.assertEqual((rc, report["decision"]), (1, "STOP"))
        self.assertEqual(report["then"], "phase11")

    def test_t7_joint_latest_start_is_exact(self):
        journal = Journal(self)
        latest = (GB.GUARD_SECONDS - GB.RESERVE_SECONDS - GB.STEP_SECONDS["T7"]
                  - GB.T7_T9_GAP_SECONDS - GB.STEP_SECONDS["T9"])
        self.assertEqual((GB.T7_T9_GAP_SECONDS, latest), (71, 1624))
        rc, report = run(journal, "T7", latest)
        self.assertEqual(rc, 0)
        self.assertEqual(report["latest_start_offset_s"], 1624)
        rc, _ = run(journal, "T7", latest + 1)
        self.assertEqual(rc, 1)

    def test_t7_in_the_gap_window_yields(self):
        # Review round 1: a T7 started in (+1624, +1695] that uses all 615 s
        # plus the 71 s gap would reach T9 after +2310 and lose T9-T11.
        journal = Journal(self)
        rc, report = run(journal, "T7", 1660)
        self.assertEqual((rc, report["then"]), (1, "T9"))
        self.assertEqual(report["step_s"], 615 + 71 + 990)
        self.assertEqual(run(journal, "T9", 1660 + 615 + 71)[0], 1)

    def test_t7_stop_goes_to_phase11_when_t9_cannot_start_either(self):
        journal = Journal(self)
        rc, report = run(journal, "T7", 2311)
        self.assertEqual((rc, report["then"]), (1, "phase11"))

    def test_be4_step_budgets_are_unchanged(self):
        # Never weaken a stop condition: every be4 worst case stays.
        self.assertEqual(GB.STEP_SECONDS, {"phase9": 215, "T1": 1066, "T2": 1066, "T3": 1066,
                                           "T4": 1101, "T6": 300, "T7": 615, "T7run": 615,
                                           "T9": 990, "T10": 390, "T8": 540})
        self.assertEqual((GB.GUARD_SECONDS, GB.RESERVE_SECONDS), (3600, 300))
        journal = Journal(self)
        for step, latest in (("phase9", 3085), ("T1", 2234), ("T4", 2199), ("T6", 3000),
                             ("T7run", 2685), ("T9", 2310), ("T10", 2910), ("T8", 2760)):
            with self.subTest(step=step):
                self.assertEqual(run(journal, step, latest)[0], 0)
                self.assertEqual(run(journal, step, latest + 1)[0], 1)

    def test_report_names_times(self):
        journal = Journal(self)
        rc, report = run(journal, "phase9", 108)
        self.assertEqual(rc, 0)
        self.assertEqual(report["launch_utc"], utc(0))
        self.assertEqual(report["guard_end_utc"], utc(3600))
        self.assertEqual(report["remaining_s"], 3492)
        self.assertEqual(report["latest_start_utc"]["T7"], utc(1624))
        self.assertEqual(report["latest_start_utc"]["T9"], utc(2310))

    def test_no_step_prints_remaining_seconds(self):
        journal = Journal(self)
        rc, report = run(journal, None, 600)
        self.assertEqual((rc, report["remaining_s"]), (0, 3000))
        self.assertNotIn("decision", report)


class Refusals(unittest.TestCase):
    def assertRefused(self, journal, step="T7"):
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            rc, report = run(journal, step, 100)
        self.assertEqual(rc, 2)
        self.assertIsNone(report)
        self.assertIn("guard-budget: REFUSED", err.getvalue())

    def test_no_launch_intent(self):
        self.assertRefused(Journal(self, records(launches=0)))

    def test_two_launch_intents(self):
        self.assertRefused(Journal(self, records(launches=2)))

    def test_wrong_journal_version(self):
        self.assertRefused(Journal(self, records(version="homelabfs-zq3-bootstrap-journal/2")))

    def test_torn_tail(self):
        raw = "".join(json.dumps(r) + "\n" for r in records())[:-1]
        self.assertRefused(Journal(self, raw=raw))

    def test_malformed_line(self):
        raw = "".join(json.dumps(r) + "\n" for r in records()) + "{not json\n"
        self.assertRefused(Journal(self, raw=raw))

    def test_missing_journal(self):
        journal = Journal(self)
        journal.path.unlink()
        self.assertRefused(journal)

    def test_launch_utc_without_z(self):
        lines = records()
        lines[3]["utc"] = lines[3]["utc"][:-1]
        self.assertRefused(Journal(self, lines))

    def test_unknown_step(self):
        self.assertRefused(Journal(self), step="T5")


if __name__ == "__main__":
    unittest.main()

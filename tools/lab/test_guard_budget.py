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
        self.assertEqual((GB.T7_T9_GAP_SECONDS, latest), (71, 1474))
        rc, report = run(journal, "T7", latest)
        self.assertEqual(rc, 0)
        self.assertEqual(report["latest_start_offset_s"], 1474)
        rc, _ = run(journal, "T7", latest + 1)
        self.assertEqual(rc, 1)

    def test_t7_in_the_gap_window_yields(self):
        # Review round 1: a T7 started in (+1474, +1545] that uses all 765 s
        # (045) plus the 71 s gap would reach T9 after +2310 and lose T9-T11.
        journal = Journal(self)
        rc, report = run(journal, "T7", 1500)
        self.assertEqual((rc, report["then"]), (1, "T9"))
        self.assertEqual(report["step_s"], 765 + 71 + 990)
        self.assertEqual(run(journal, "T9", 1500 + 765 + 71)[0], 1)

    def test_t7_stop_goes_to_phase11_when_t9_cannot_start_either(self):
        journal = Journal(self)
        rc, report = run(journal, "T7", 2311)
        self.assertEqual((rc, report["then"]), (1, "phase11"))

    def test_step_budgets(self):
        # Never weaken a stop condition: every be4 worst case stays or grows
        # (t25 kept them against zq3-r36's real times; T7early and T6late
        # reuse T7's and T6's worst cases). 045 raised T6 to 460 (probe 400
        # + SSH and operator 60) and T7 to 765 (RUN_SECONDS 465 + 300).
        self.assertEqual(GB.STEP_SECONDS, {"phase9": 215, "T1": 1066, "T2": 1066, "T3": 1066,
                                           "T4": 1101, "T6": 460, "T7": 765, "T7run": 765,
                                           "T9": 990, "T10": 390, "T8": 540,
                                           "T7early": 765, "T6late": 460})
        self.assertEqual((GB.GUARD_SECONDS, GB.RESERVE_SECONDS), (3600, 300))
        journal = Journal(self)
        for step, latest in (("phase9", 3085), ("T1", 2234), ("T4", 2199), ("T6", 2840),
                             ("T7run", 2535), ("T9", 2310), ("T10", 2910), ("T8", 2760),
                             ("T7", 1474), ("T7early", 1474), ("T6late", 1779)):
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
        self.assertEqual(report["latest_start_utc"]["T7"], utc(1474))
        self.assertEqual(report["latest_start_utc"]["T9"], utc(2310))

    def test_report_lists_the_t7_early_steps(self):
        journal = Journal(self)
        report = run(journal, None, 600)[1]
        self.assertEqual(report["latest_start_utc"]["T7early"], utc(1474))
        self.assertEqual(report["latest_start_utc"]["T6late"], utc(1779))

    def test_no_step_prints_remaining_seconds(self):
        journal = Journal(self)
        rc, report = run(journal, None, 600)
        self.assertEqual((rc, report["remaining_s"]), (0, 3000))
        self.assertNotIn("decision", report)


def r36(clock):
    """Launch-relative seconds of a zq3-r36 UTC time (t25, R36-1).

    From the private evidence's *-budget.json and RUN-LOG.md: the launch
    intent at 08:35:40.291651Z, the gbudget lines' now_utc and the step ends.
    The repo record has the same times to the second.
    """
    launch = datetime.datetime(2026, 12, 15, 8, 35, 40, 291651, tzinfo=datetime.timezone.utc)
    moment = datetime.datetime.strptime("2026-12-15T" + clock + "+0000", "%Y-%m-%dT%H:%M:%S.%f%z")
    return (moment - launch).total_seconds()


R36_T4_END = r36("08:59:47.0")          # end of T4's block (tick-rate line)
R36_FIRST_AFTER_T4 = r36("09:00:01.702749")  # gbudget T6: the first gate after T4
R36_T6_END = r36("09:03:14.0")
R36_T7_GATE = r36("09:03:19.687475")    # gbudget T7: STOP, then T9 (35 s late)
R36_T9_GATE = r36("09:03:26.853696")
R36_T10_GATE = r36("09:04:34.082668")
R36_T10_END = r36("09:04:59.0")         # RESTART -> FENCED
R36_T8_END = r36("09:05:45.0")          # T11 and T8 need no live runtime after FENCED
R36_GAP = R36_FIRST_AFTER_T4 - R36_T4_END   # 14.7 s, the step-to-step gap r37 is charged by its own gates


class R36Timings(unittest.TestCase):
    """zq3-r36's real times: why T7 was cut, and that the T7-early order (t25) gets it."""

    def test_r36_be4_order_stopped_t7_by_35_seconds(self):
        journal = Journal(self)
        rc, report = run(journal, "T7", R36_T7_GATE)
        self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", "T9"))
        # r36 ran with T7 charged 615 s (latest start + 1624): 35 s late.
        # With 045's 765 s (latest start + 1474) it would be 185 s late.
        self.assertEqual(int(R36_T7_GATE - 1624), 35)
        self.assertEqual(int(R36_T7_GATE - report["latest_start_offset_s"]), 185)
        # T9 to T10 took 92 s of their 990 s charge; T11 and T8 ended 46 s later.
        self.assertLess(R36_T10_END - R36_T9_GATE, 95)
        self.assertGreater(GB.GUARD_SECONDS - R36_T8_END, 1790)  # about 30 min unused

    def test_r37_t7_early_gets_go_with_r36_times(self):
        journal = Journal(self)
        rc, report = run(journal, "T7early", R36_FIRST_AFTER_T4)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(report["charged"], ["T7early", "T9"])
        # 045: 12 s to spare (was 163 s with T7 charged 615 s). A run whose
        # T1-T4 are 13 s slower than r36's loses T7 to T6late or T9.
        self.assertEqual(int(report["latest_start_offset_s"] - R36_FIRST_AFTER_T4), 12)
        # The started T7's run line keeps its own gate.
        self.assertEqual(run(journal, "T7run", R36_FIRST_AFTER_T4 + 30)[0], 0)

    def test_r37_worst_case_t7_yields_t6_and_t9_to_t8_fit_the_guard(self):
        # T7 uses all 765 s: T6late STOPs and hands over to T9, whose worst
        # case still ends before the reserve; T10 and T8 keep their own GO.
        journal = Journal(self)
        t6_gate = R36_FIRST_AFTER_T4 + GB.STEP_SECONDS["T7"] + R36_GAP
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", "T9"))
        t9_gate = t6_gate + (R36_T9_GATE - R36_T7_GATE)
        rc, report = run(journal, "T9", t9_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertLessEqual(t9_gate + GB.STEP_SECONDS["T9"], GB.GUARD_SECONDS - GB.RESERVE_SECONDS)
        self.assertEqual(run(journal, "T10", t9_gate + (R36_T10_GATE - R36_T9_GATE))[0], 0)
        # T8 while the runtime still serves (T10 not FENCED), timed at r36's
        # FENCED T10 end: T8's own gate is the stricter case, so it still fits.
        self.assertEqual(run(journal, "T8", t9_gate + (R36_T10_END - R36_T9_GATE) + R36_GAP)[0], 0)

    def test_r37_bounded_t7_keeps_t6_and_the_rest(self):
        # A T7 that takes r39's 195 s after r36's T1-T4: T6late runs, then
        # T9 at r36's T6 wall time, still with its own GO.
        journal = Journal(self)
        t6_gate = R36_FIRST_AFTER_T4 + 195 + R36_GAP
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(report["charged"], ["T6late", "T9"])
        t9_gate = t6_gate + (R36_T6_END - R36_FIRST_AFTER_T4) + (R36_T9_GATE - R36_T7_GATE)
        self.assertEqual(run(journal, "T9", t9_gate)[0], 0)
        self.assertLessEqual(t9_gate + GB.STEP_SECONDS["T9"], GB.GUARD_SECONDS - GB.RESERVE_SECONDS)

    def test_t7_at_its_full_container_wait_after_r36_t1_t4_costs_t6(self):
        # 045 negative: a T7 that uses all of RUN_SECONDS (465 s) after
        # r36's T1-T4 brings T6late past + 1779: T6 yields to T9.
        journal = Journal(self)
        t6_gate = R36_FIRST_AFTER_T4 + 465 + R36_GAP
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["then"]), (1, "T9"))


def r39(clock):
    """Launch-relative seconds of a zq3-r39 UTC time (045).

    From the r39 record's timeline: the launch intent at 14:12:02.241Z,
    T7 14:33:02-14:36:17 (195 s), T6 unrun at 14:36:28, the T9 precondition
    at 14:36:35, T9 to 14:38:33 (w35 waited 59 s), T8's end at 14:40:05.
    """
    launch = datetime.datetime(2026, 12, 16, 14, 12, 2, 241000, tzinfo=datetime.timezone.utc)
    moment = datetime.datetime.strptime("2026-12-16T" + clock + "+0000", "%Y-%m-%dT%H:%M:%S.%f%z")
    return (moment - launch).total_seconds()


R39_T7_START = r39("14:33:02.0")      # the gbudget T7early line ran just before
R39_T7_END = r39("14:36:17.0")
R39_T6_LINE = r39("14:36:28.0")       # where gbudget T6late would have run
R39_T9_PRE = r39("14:36:35.0")
R39_T9_END = r39("14:38:33.0")
R39_T8_END = r39("14:40:05.0")
R36_T6_SECONDS = R36_T6_END - R36_FIRST_AFTER_T4    # 192 s, gate to end
W35_MAX_EXTRA = 71 - 59                # w35 waits at most 71 s; r39 waited 59 s
PODS_WAIT_WORST = 8 * 30 + 45          # the T9 precondition's pods wait (r39 review: about 285 s)


class R39Matrix(unittest.TestCase):
    """045: the whole matrix at r39's real times plus r36's T6 fits the gates."""

    def test_t7early_and_t6late_say_go(self):
        journal = Journal(self)
        rc, report = run(journal, "T7early", R39_T7_START)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(int(report["latest_start_offset_s"] - R39_T7_START), 214)
        self.assertEqual(run(journal, "T7run", R39_T7_START + 1)[0], 0)
        rc, report = run(journal, "T6late", R39_T6_LINE)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(int(report["latest_start_offset_s"] - R39_T6_LINE), 313)

    def test_t9_keeps_its_go_after_t6_and_the_worst_pods_wait(self):
        journal = Journal(self)
        t6_end = R39_T6_LINE + R36_T6_SECONDS
        t9_pre = t6_end + (R39_T9_PRE - R39_T6_LINE)
        t9_gate = t9_pre + PODS_WAIT_WORST
        rc, report = run(journal, "T9", t9_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(int(report["latest_start_offset_s"] - t9_gate), 359)
        end = t9_gate + (R39_T8_END - R39_T9_PRE) + W35_MAX_EXTRA
        self.assertEqual(int(end), 2172)
        self.assertGreater(GB.GUARD_SECONDS - GB.RESERVE_SECONDS - end, 1100)

    def test_old_limits_were_under_twice_the_records(self):
        # The survey's reason for 045: the T7 charge must cover two r39 T7s
        # and the T6 charge two r36 T6 lines.
        self.assertGreaterEqual(GB.STEP_SECONDS["T7"], 2 * (R39_T7_END - R39_T7_START) + 300)
        self.assertGreaterEqual(GB.STEP_SECONDS["T6"], 2 * 188 + 60)


class T7EarlyStops(unittest.TestCase):
    """Negative cases: the T7-early order never weakens 725's T9 priority."""

    def test_late_t7early_yields_to_t6late_then_t9_then_phase11(self):
        journal = Journal(self)
        for offset, then in ((1475, "T6late"), (1779, "T6late"), (1780, "T9"),
                             (2310, "T9"), (2311, "phase11")):
            with self.subTest(offset=offset):
                rc, report = run(journal, "T7early", offset)
                self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", then))

    def test_t6late_charges_t9_with_the_gap(self):
        journal = Journal(self)
        rc, report = run(journal, "T6late", 1780)
        self.assertEqual((rc, report["then"]), (1, "T9"))
        self.assertEqual(report["step_s"], 460 + 71 + 990)
        # A worst-case T6 started at its latest start plus the gap leaves T9 its GO.
        self.assertEqual(run(journal, "T9", 1779 + 460 + 71)[0], 0)
        self.assertEqual(run(journal, "T9", 1780 + 460 + 71)[0], 1)

    def test_be4_order_t7_still_goes_straight_to_t9(self):
        # The default order is unchanged: T6 already ran, so T7's STOP never names T6late.
        journal = Journal(self)
        self.assertEqual(run(journal, "T7", 1700)[1]["then"], "T9")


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

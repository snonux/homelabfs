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
                                           "T7early": 765, "T6late": 460, "T7alone": 765,
                                           "diag": 425})
        self.assertEqual((GB.GUARD_SECONDS, GB.RESERVE_SECONDS), (3600, 300))
        journal = Journal(self)
        for step, latest in (("phase9", 3085), ("T1", 2234), ("T4", 2199), ("T6", 2840),
                             ("T7run", 2535), ("T9", 2310), ("T10", 2910), ("T8", 2760),
                             ("T7", 1474), ("T7early", 2004), ("T6late", 2840),
                             ("T7alone", 2535)):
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
        self.assertEqual(report["latest_start_utc"]["T7early"], utc(2004))
        self.assertEqual(report["latest_start_utc"]["T6late"], utc(2840))
        self.assertEqual(report["latest_start_utc"]["T7alone"], utc(2535))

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
        self.assertEqual(report["charged"], ["T7early", "T6late"])
        # 145: 542 s to spare (045 had 12 s with T7early charging T9).
        self.assertEqual(int(report["latest_start_offset_s"] - R36_FIRST_AFTER_T4), 542)
        # The started T7's run line keeps its own gate.
        self.assertEqual(run(journal, "T7run", R36_FIRST_AFTER_T4 + 30)[0], 0)

    def test_r37_worst_case_t7_keeps_t6_and_drops_t9_to_t11(self):
        # 145: T7 uses all 765 s: T6late still says GO (T7early reserved its
        # worst case); a worst-case T6 after it leaves T9 a STOP to Phase 11.
        journal = Journal(self)
        t6_gate = R36_FIRST_AFTER_T4 + GB.STEP_SECONDS["T7"] + R36_GAP
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertLessEqual(t6_gate + GB.STEP_SECONDS["T6late"], GB.GUARD_SECONDS - GB.RESERVE_SECONDS)
        t9_gate = t6_gate + GB.STEP_SECONDS["T6late"] + R36_GAP
        rc, report = run(journal, "T9", t9_gate)
        self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", "phase11"))

    def test_r37_bounded_t7_keeps_t6_and_the_rest(self):
        # A T7 that takes r39's 195 s after r36's T1-T4: T6late runs, then
        # T9 at r36's T6 wall time, still with its own GO.
        journal = Journal(self)
        t6_gate = R36_FIRST_AFTER_T4 + 195 + R36_GAP
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(report["charged"], ["T6late"])
        t9_gate = t6_gate + (R36_T6_END - R36_FIRST_AFTER_T4) + (R36_T9_GATE - R36_T7_GATE)
        self.assertEqual(run(journal, "T9", t9_gate)[0], 0)
        self.assertLessEqual(t9_gate + GB.STEP_SECONDS["T9"], GB.GUARD_SECONDS - GB.RESERVE_SECONDS)

    def test_t7_at_its_full_container_wait_after_r36_t1_t4_keeps_t6(self):
        # 145 (045 had T6 yield to T9 here): a T7 that uses all of
        # RUN_SECONDS (465 s) after r36's T1-T4 leaves T6late its GO.
        journal = Journal(self)
        t6_gate = R36_FIRST_AFTER_T4 + 465 + R36_GAP
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))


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
        self.assertEqual(int(report["latest_start_offset_s"] - R39_T7_START), 744)
        self.assertEqual(run(journal, "T7run", R39_T7_START + 1)[0], 0)
        rc, report = run(journal, "T6late", R39_T6_LINE)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        self.assertEqual(int(report["latest_start_offset_s"] - R39_T6_LINE), 1374)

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
    """Negative cases: every T7-early gate still fails closed (145)."""

    def test_late_t7early_yields_to_t7alone_then_t6late_then_phase11(self):
        # 145 round 1: a STOP of T7early first offers T7 alone (+ 2535), then
        # T6late (+ 2840). T9's latest start (2310) is before both, so the
        # chain never names T9.
        journal = Journal(self)
        for offset, then in ((2005, "T7alone"), (2310, "T7alone"), (2535, "T7alone"),
                             (2536, "T6late"), (2840, "T6late"), (2841, "phase11")):
            with self.subTest(offset=offset):
                rc, report = run(journal, "T7early", offset)
                self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", then))

    def test_t7early_charges_t6late_with_the_gap(self):
        journal = Journal(self)
        rc, report = run(journal, "T7early", 2004)
        self.assertEqual((rc, report["charged"]), (0, ["T7early", "T6late"]))
        self.assertEqual(report["step_s"], 765 + 71 + 460)
        # A worst-case T7 started at its latest start plus the gap leaves T6late its GO.
        self.assertEqual(run(journal, "T6late", 2004 + 765 + 71)[0], 0)
        self.assertEqual(run(journal, "T6late", 2005 + 765 + 71)[0], 1)

    def test_t6late_charges_t6_alone_and_fits_before_the_reserve(self):
        journal = Journal(self)
        rc, report = run(journal, "T6late", 2840)
        self.assertEqual((rc, report["charged"], report["step_s"]), (0, ["T6late"], 460))
        self.assertEqual(2840 + 460, GB.GUARD_SECONDS - GB.RESERVE_SECONDS)
        rc, report = run(journal, "T6late", 2841)
        self.assertEqual((rc, report["then"]), (1, "phase11"))
        # T9 keeps its own gate after T6: no T9 after + 2310.
        self.assertEqual(run(journal, "T9", 2311)[0], 1)

    def test_be4_order_t7_still_goes_straight_to_t9(self):
        # The default order is unchanged: T6 already ran, so T7's STOP never names T6late.
        journal = Journal(self)
        self.assertEqual(run(journal, "T7", 1700)[1]["then"], "T9")


# The fill's sheet tool timeouts (045): the T7 pod line's cap and the T6
# lock-probe line's cap ("460 s, never more").
T7_LINE_CAP = 750
T6_LINE_CAP = 460


class GateMargins145(unittest.TestCase):
    """045 review round 2: T6late's latest start is pinned, every margin stated."""

    RESERVE_START = GB.GUARD_SECONDS - GB.RESERVE_SECONDS   # + 3300

    def test_t6late_latest_start_is_pinned(self):
        # Before 145: + 1779, and a T6 line cut at its cap reached T9's
        # latest start with 0 s to spare (1779 + 460 + 71 = 2310).
        journal = Journal(self)
        rc, report = run(journal, "T6late", 2840)
        self.assertEqual((rc, report["latest_start_offset_s"]), (0, 2840))
        self.assertEqual(report["latest_start_utc"]["T6late"], utc(2840))
        self.assertEqual(run(journal, "T6late", 2841)[0], 1)
        # Now a T6 line cut at its cap ends at the reserve, still 0 s spare:
        # no gate follows T6late, so the cap may equal the charge.
        self.assertEqual(2840 + T6_LINE_CAP - self.RESERVE_START, 0)
        self.assertEqual(GB.STEP_SECONDS["T6late"], T6_LINE_CAP)

    def test_t7early_line_cap_leaves_t6late_15_seconds(self):
        self.assertEqual(GB.latest_start(0, "T7early"), 2004)
        end = 2004 + T7_LINE_CAP + GB.T7_T9_GAP_SECONDS
        self.assertEqual(GB.latest_start(0, "T6late") - end, 15)

    def test_every_charge_ends_exactly_at_the_reserve(self):
        # Each gate's latest start plus its whole charge is + 3300: 0 s
        # margin by construction, so one second later is a STOP (fail closed).
        for step in GB.STEP_SECONDS:
            with self.subTest(step=step):
                self.assertEqual(GB.latest_start(0, step) + GB.charged_seconds(step),
                                 self.RESERVE_START)


class Priority145(unittest.TestCase):
    """145: on a slow run the gates drop T9-T11 before T7 and T6.

    The default of 2026-12-16: a complete T7 and T6 come before repeating
    T9-T11. 045's gates (T7early and T6late each charging T9) dropped T7
    first, then T6, then T9-T11.
    """

    SLOW_T7_GATE = R36_FIRST_AFTER_T4 + 200   # T1-T4 200 s slower than r36's

    def test_slow_run_keeps_t7_and_t6_and_drops_t9_to_t11(self):
        journal = Journal(self)
        rc, report = run(journal, "T7early", self.SLOW_T7_GATE)
        # 045's gate (latest start + 1474) said STOP here and skipped T7.
        self.assertGreater(self.SLOW_T7_GATE, 1474)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        # A worst-case T7: T6late still GO (045's + 1779 would STOP to T9).
        t6_gate = self.SLOW_T7_GATE + GB.STEP_SECONDS["T7early"] + R36_GAP
        self.assertGreater(t6_gate, 1779)
        rc, report = run(journal, "T6late", t6_gate)
        self.assertEqual((rc, report["decision"]), (0, "GO"))
        # After a worst-case T6, T9's own gate drops T9-T11 to Phase 11.
        t9_gate = t6_gate + GB.STEP_SECONDS["T6late"] + R36_GAP
        rc, report = run(journal, "T9", t9_gate)
        self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", "phase11"))

    def test_slow_run_with_real_t7_and_t6_still_reaches_t9(self):
        # The same slow start with r39's T7 and r36's T6: T9 still says GO.
        journal = Journal(self)
        t6_gate = self.SLOW_T7_GATE + (R39_T7_END - R39_T7_START) + (R39_T6_LINE - R39_T7_END)
        self.assertEqual(run(journal, "T6late", t6_gate)[0], 0)
        t9_gate = t6_gate + R36_T6_SECONDS + (R39_T9_PRE - R39_T6_LINE)
        self.assertEqual(run(journal, "T9", t9_gate)[0], 0)

    def test_r36_matrix_spares_and_end(self):
        # r36's T1-T4, r39's T7, r36's T6, r39's T9 to T8, w35's 71 s and
        # the worst pods wait: every gate GO, with these seconds to spare.
        journal = Journal(self)
        spares = {}
        t7_gate = R36_FIRST_AFTER_T4
        t6_gate = t7_gate + (R39_T7_END - R39_T7_START) + (R39_T6_LINE - R39_T7_END)
        t9_gate = t6_gate + R36_T6_SECONDS + (R39_T9_PRE - R39_T6_LINE) + PODS_WAIT_WORST
        for step, gate in (("T7early", t7_gate), ("T6late", t6_gate), ("T9", t9_gate)):
            rc, report = run(journal, step, gate)
            self.assertEqual(rc, 0, step)
            spares[step] = int(report["latest_start_offset_s"] - gate)
        self.assertEqual(spares, {"T7early": 542, "T6late": 1172, "T9": 158})
        end = t9_gate + (R39_T8_END - R39_T9_PRE) + W35_MAX_EXTRA
        self.assertEqual(int(end), 2373)
        self.assertEqual(int(GB.GUARD_SECONDS - GB.RESERVE_SECONDS - end), 926)

    def test_drop_order_by_t7early_gate_with_worst_cases(self):
        # Worst-case T7 and T6 after a T7early gate at g: T9-T11 go first
        # (g > 943), then T7 (g > 2004, T6late still GO), then T6 (g > 2840).
        journal = Journal(self)

        def kept(g):
            out = []
            rc, report = run(journal, "T7early", g)
            if rc == 0 or report["then"] == "T7alone":
                out.append("T7")
                g += GB.STEP_SECONDS["T7early"] + GB.T7_T9_GAP_SECONDS
            if run(journal, "T6late", g)[0] == 0:
                out.append("T6")
                g += GB.STEP_SECONDS["T6late"] + GB.T7_T9_GAP_SECONDS
            if run(journal, "T9", g)[0] == 0:
                out.append("T9")
            return out

        self.assertEqual(kept(943), ["T7", "T6", "T9"])
        self.assertEqual(kept(944), ["T7", "T6"])
        self.assertEqual(kept(2004), ["T7", "T6"])
        # 145 round 1: T7 alone, then T6 only once T7 can no longer fit.
        self.assertEqual(kept(2005), ["T7"])
        self.assertEqual(kept(2535), ["T7"])
        self.assertEqual(kept(2536), ["T6"])
        self.assertEqual(kept(2840), ["T6"])
        self.assertEqual(kept(2841), [])


def walk_t7_early_order(journal, g, t7_seconds, t6_seconds, gap):
    """The T7-early sheet from the T7early line at + g: which of T7, T6, T9 start.

    Follows each STOP's `then` as the sheet does; T7early or T7alone GO runs
    T7 for t7_seconds; T6late GO runs T6 for t6_seconds; gap between lines.
    """
    started, now = [], g
    rc, report = run(journal, "T7early", now)
    t7 = rc == 0
    if not t7 and report["then"] == "T7alone":
        t7 = run(journal, "T7alone", now)[0] == 0
    if t7:
        started.append("T7")
        now += t7_seconds + gap
    if run(journal, "T6late", now)[0] == 0:
        started.append("T6")
        now += t6_seconds + gap
    if run(journal, "T9", now)[0] == 0:
        started.append("T9")
    return started


class T7AloneFallback(unittest.TestCase):
    """145 review round 1 (BLOCKED): a T7early STOP must not drop T7 for T9.

    Reproducer: T7early at + 2005 STOPs and named T6late; with r36's real T6
    (192 s) and 15 s gaps, gbudget T9 at + 2227 said GO, so T9-T11 ran and
    T7 never did, although T7 alone fitted (T7run's + 2535).
    """

    def test_reviewers_case_runs_t7_alone(self):
        journal = Journal(self)
        rc, report = run(journal, "T7early", 2005)
        self.assertEqual((rc, report["then"]), (1, "T7alone"))
        rc, report = run(journal, "T7alone", 2005)
        self.assertEqual((rc, report["charged"], report["step_s"]), (0, ["T7alone"], 765))
        self.assertEqual(report["latest_start_offset_s"], 2535)
        # r39's real T7 (195 s) then r36's real T6 (192 s), 15 s gaps:
        # T9 comes after both and STOPs, so T9-T11 are the ones dropped.
        self.assertEqual(walk_t7_early_order(journal, 2005, 195, 192, 15), ["T7", "T6"])

    def test_short_t6_after_a_t7early_stop_never_reaches_t9_without_t7(self):
        # Real (short) T6 times after a T7early STOP: every path that starts
        # T9 has started T7, and T7 starts whenever T7 alone fits.
        journal = Journal(self)
        for g in range(1900, 2900, 5):
            for t7_seconds in (195, 465, 765):
                for t6_seconds in (60, 192, 460):
                    for gap in (15, 71):
                        with self.subTest(g=g, t7=t7_seconds, t6=t6_seconds, gap=gap):
                            started = walk_t7_early_order(journal, g, t7_seconds, t6_seconds, gap)
                            if "T9" in started:
                                self.assertIn("T7", started)
                            self.assertEqual("T7" in started, g <= 2535)

    def test_t7alone_stop_goes_to_t6late_then_phase11(self):
        journal = Journal(self)
        self.assertEqual(run(journal, "T7alone", 2535)[0], 0)
        rc, report = run(journal, "T7alone", 2536)
        self.assertEqual((rc, report["then"]), (1, "T6late"))
        rc, report = run(journal, "T7alone", 2841)
        self.assertEqual((rc, report["then"]), (1, "phase11"))

    def test_a_t6late_or_t7alone_stop_implies_a_t9_stop(self):
        # Kept true by the latest starts: T9 (2310) is before T7alone (2535)
        # and T6late (2840), so no STOP chain reaches T9 after a skipped T7.
        journal = Journal(self)
        self.assertLess(GB.latest_start(0, "T9"), GB.latest_start(0, "T7alone"))
        self.assertLess(GB.latest_start(0, "T7alone"), GB.latest_start(0, "T6late"))
        for offset in range(2000, 3600, 7):
            for step in ("T6late", "T7alone"):
                if run(journal, step, offset)[0] == 1:
                    with self.subTest(step=step, offset=offset):
                        self.assertEqual(run(journal, "T9", offset)[0], 1)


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

    def test_unknown_step_still_refuses_beside_diag(self):
        # h45: adding `diag` opened no general rule; near names still refuse.
        for step in ("Diag", "diag ", "diagnostic", "mapped-dirty-16", "T5diag"):
            with self.subTest(step=step):
                self.assertRefused(Journal(self), step=step)


class Diag45(unittest.TestCase):
    """h45 (d45 plan, 'The harness change'): the diagnostic step's gate."""

    # Latest starts of every step before h45; `diag` must not move any.
    BEFORE_H45 = {"phase9": 3085, "T1": 2234, "T2": 2234, "T3": 2234, "T4": 2199,
                  "T6": 2840, "T7": 1474, "T7run": 2535, "T9": 2310, "T10": 2910,
                  "T8": 2760, "T7early": 2004, "T6late": 2840, "T7alone": 2535}

    def test_diag_charges_425_seconds_alone(self):
        self.assertEqual(GB.STEP_SECONDS["diag"], 425)
        # Dispatch bound 255 s + two OBSERVEs at 55 s (be4) + 60 s for the
        # exporter (timeout 15) and guest (timeout 45) timing-file reads.
        self.assertGreaterEqual(GB.STEP_SECONDS["diag"], 255 + 2 * 55 + 60)
        self.assertEqual(GB.CHARGED["diag"], ("diag",))
        self.assertEqual(GB.charged_seconds("diag"), 425)
        self.assertNotIn("diag", GB.EXTRA_SECONDS)
        self.assertNotIn("diag", GB.ON_STOP)

    def test_diag_go_and_stop_at_its_latest_start(self):
        journal = Journal(self)
        latest = GB.GUARD_SECONDS - GB.RESERVE_SECONDS - 425
        self.assertEqual(latest, 2875)
        rc, report = run(journal, "diag", latest)
        self.assertEqual((rc, report["decision"], report["then"]), (0, "GO", "diag"))
        self.assertEqual((report["charged"], report["step_s"]), (["diag"], 425))
        self.assertEqual(report["latest_start_offset_s"], 2875)
        rc, report = run(journal, "diag", latest + 1)
        self.assertEqual((rc, report["decision"], report["then"]), (1, "STOP", "phase11"))

    def test_no_existing_step_moved(self):
        self.assertEqual({step: GB.latest_start(0, step) for step in self.BEFORE_H45}, self.BEFORE_H45)
        for step in self.BEFORE_H45:
            self.assertNotIn("diag", GB.CHARGED[step])
        self.assertEqual(set(GB.STEP_SECONDS), set(self.BEFORE_H45) | {"diag"})


if __name__ == "__main__":
    unittest.main()

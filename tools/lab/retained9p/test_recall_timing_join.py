#!/usr/bin/env python3
"""Offline tests of recall_timing_join.py, the d45 join tool (task h45).

Fixtures use c45's field names (internal/viewcontrol/recall_history.go and
recall_timings.go: records, `recall_timings` with `omitted`, `oldest_seq` and
per-ACK `arrive_us` ... `read_us`) and f45's text formats (hfs9p.c's
`hfs9p_timing_v1` file and patch 0004's `hfs_recall_timing_v1` file). Each
negative case from the D45 plan's join-tool list produces its class.
"""
import contextlib
import copy
import datetime
import hashlib
import io
import json
import os
from pathlib import Path
import tempfile
import unittest

import recall_timing_join as J

EPOCH = 1797000000 * 1000000  # f3 CLOCK_REALTIME us of the fixture run's start.
THETA = 5000  # Guest clock minus f3 clock (us).
GUEST_BOOT = 1796990000 * 1000000  # Guest realtime minus monotonic (us).
SESSIONS = ["0b1c2d3e-0000-4000-8000-00000000000a", "0b1c2d3e-0000-4000-8000-00000000000b"]
# Per ACK phase (us): A is 0 (the previous reply was read before the phase).
STAGES = {"B": 67000, "C+D": 300000, "transfer": 2000, "entry": 5000, "prepare": 500000,
          "check": 1000, "save": 20000, "rest": 3000}
PHASES = ["RECALL", "DRAIN", "INSTALL_DRAIN", "WAIT_DRAINED", "INSTALL_FINAL", "REOPEN"]
ACKS = [("STOPPED", "RECALL"), ("INSTALLED_DRAIN", "INSTALL_DRAIN"), ("DRAINED", "WAIT_DRAINED"),
        ("INSTALLED_FINAL", "INSTALL_FINAL"), ("REOPENED", "REOPEN")]
GUEST_EVENT = {"STOPPED": "RECALL", "INSTALLED_DRAIN": "INSTALL_DRAIN", "DRAINED": "INSTALL_DRAIN",
               "INSTALLED_FINAL": "INSTALL_FINAL", "REOPENED": "REOPEN"}


def utc(us):
    moment = datetime.datetime.fromtimestamp(us // 1000000, datetime.timezone.utc)
    return moment.strftime("%Y-%m-%dT%H:%M:%S") + ".%06d000Z" % (us % 1000000)


class Recall:
    """One recall with known stage times: its record, timings entry and guest rows."""

    def __init__(self, seq, start_us, kind="CALL_CONFLICT", scope="DOMAIN", participants=None,
                 stages=None, outcome="COMPLETED"):
        self.seq, self.start, self.kind, self.scope = seq, start_us, kind, scope
        self.participants = participants or [SESSIONS[seq % 2]]
        self.stages = dict(STAGES, **(stages or {}))
        self.outcome = outcome
        self.build()

    def build(self):
        s = self.stages
        t, phases, acks, timing_acks, polls, guest, sequence = 0, [], [], [], [], [], self.seq * 10
        for phase in PHASES:
            phases.append({"phase": phase, "at_us": t, **({"issue_us": 1500} if phase != "RECALL" else {})})
            answering = [ack for ack, answers in ACKS if answers == phase]
            if not answering:
                t += 2000
                continue
            ack_name = answering[0]
            latest = t
            if ack_name != "DRAINED":
                sequence += 1
            for domain in self.participants:
                b = 0 if ack_name == "DRAINED" else s["B"]
                gate = t + b
                arrive = gate + s["C+D"]
                start = arrive + s["transfer"]
                recv = start + s["entry"]
                at = recv + s["prepare"] + s["check"] + s["save"] + s["rest"]
                index = len(acks)
                acks.append({"domain": domain, "phase": ack_name, "sequence": sequence, "at_us": at,
                             "check_us": s["check"]})
                timing_acks.append({"ack": index, "save_us": s["save"], "save_encode_us": s["save"] // 4,
                                    "save_write_us": s["save"] // 2, "save_bytes": 4096,
                                    "arrive_us": arrive, "accept_us": arrive, "start_us": start,
                                    "cell": 1000 + self.seq * 20 + index, "poll_index": index + 1,
                                    "recv_us": recv, "prepare_us": s["prepare"], "probe": "PROBE", "probes": 1,
                                    "refresh_wait_us": 10, "probe_at_us": recv + 5, "probe_us": s["prepare"] - 100,
                                    "published_us": at + 100, "read_us": at + 200})
                if ack_name != "DRAINED":
                    polls.append({"domain": domain, "phase": phase, "sequence": sequence, "at_us": gate})
                arrival_f3 = self.start + gate + 1000
                guest.append({"session": domain, "sequence": sequence, "event": GUEST_EVENT[ack_name],
                              "ack": ack_name, "status": "OK", "result": 0,
                              "arrival_real_us": arrival_f3 + THETA, "queue_us": 200,
                              "stop_wait_us": 3000 if ack_name == "STOPPED" else 0,
                              "ack_send_us": s["C+D"] - 1500, "ack_reply_us": s["C+D"] + 1000,
                              "done_us": s["C+D"] + 2000, "attempts": 1})
                latest = max(latest, at)
            t = latest + 1000
        self.end = t
        self.record = {"id": "recall-%d" % self.seq, "seq": self.seq, "kind": self.kind, "opcode": "MKDIR",
                       "scope": self.scope, "participants": list(self.participants),
                       "started_utc": utc(self.start), "end_us": self.end, "outcome": self.outcome,
                       "phases": phases, "acks": acks}
        self.entry = {"id": self.record["id"], "seq": self.seq,
                      "phases": [{"phase": i, "save_us": 900, "save_encode_us": 200, "save_write_us": 600,
                                  "save_bytes": 2048} for i in range(1, len(PHASES))],
                      "acks": timing_acks, "polls": polls}
        self.guest = guest


def reply(recalls, total, sequence, entries=None, records_omitted=0, omitted=None):
    """An OBSERVE reply holding these records and (by default) all their entries."""
    entries = copy.deepcopy([r.entry for r in recalls] if entries is None else entries)
    ring = len(recalls) + records_omitted
    timings = {"omitted": ring - len(entries) if omitted is None else omitted,
               "oldest_seq": entries[0]["seq"] if entries else 0, "records": entries}
    return {"sequence": sequence, "operation": "OBSERVE",
            "evidence": {"controller": {"recalls": {"capacity": 64, "total": total, "advances": 0,
                                                    "omitted": records_omitted,
                                                    "recalls": copy.deepcopy([r.record for r in recalls])},
                                        "recall_timings": timings}}}


def exporter_text(generation=7, end_generation=None, expired=0, started=0, refused=(0, 0), waits=()):
    lines = ["hfs9p_timing_v1 generation=%d realtime_us=%d monotonic_us=%d bytes=32768" %
             (generation, EPOCH, 5000000)]
    counters = {"mutex_refused_send": refused[0], "mutex_refused_fetch": refused[1], "order_hold_started": started,
                "order_hold_end_gap": started - expired, "order_hold_end_expired": expired}
    lines += ["counter %s %d" % item for item in counters.items()]
    zero = ",".join(["0"] * 24)
    for name in ["mutex_hold_worker", "order_hold", "ledger_fsync_file", "ledger_fsync_dir"]:
        lines.append("hist %s count=0 sum_us=0 min_us=0 max_us=0 log2_us=%s" % (name, zero))
    for n, (session, cell, at) in enumerate(waits):
        lines.append("event wait_event n=%d at_us=%d duration_us=60000 session=%d guest_cell=%d native_cell=%d polls=1"
                     % (n, at, session, cell, cell + 1))
    lines.append("end generation=%d" % (generation if end_generation is None else end_generation))
    return "\n".join(lines).ljust(32767) + "\n"


def guest_text(rows, realtime_us, monotonic_us, failed=0, first_n=0, end=None):
    lines = ["hfs_recall_timing_v1 records=%d failed=%d retries=0 realtime_us=%d monotonic_us=%d" %
             (first_n + len(rows), failed, realtime_us, monotonic_us)]
    for name in ["queue", "stop_wait", "ack_rtt", "total"]:
        lines.append("hist %s count=0 sum_us=0 max_us=0 log2_us=%s" % (name, ",".join(["0"] * 24)))
    for n, row in enumerate(rows, first_n):
        lines.append("record n=%d " % n + " ".join("%s=%s" % (key, row[key]) for key in [
            "session", "sequence", "event", "ack", "status", "result", "arrival_real_us", "queue_us",
            "stop_wait_us", "ack_send_us", "ack_reply_us", "done_us", "attempts"]))
    lines.append("end records=%d" % (first_n + len(rows) if end is None else end))
    return "\n".join(lines) + "\n"


def guest_log(w0_ns, w1_ns, last_ns, alarm=False):
    """The diagnostic's guest stdout.log events around W (guest monotonic ns)."""
    events = [{"event": "admission-step", "stage": "identity-checked", "monotonic_ns": w0_ns - 4000000000},
              {"event": "admitted", "monotonic_ns": w0_ns - 3000000000}]
    sequence = 0
    for label, invoke, done in [("mkdir-exclusive", w0_ns - 2000000000, w0_ns - 1900000000),
                                ("open-leaf", w0_ns - 1800000000, w0_ns - 1700000000),
                                ("create-exclusive", w0_ns - 1600000000, w0_ns - 1500000000),
                                ("ftruncate", w0_ns - 1400000000, w0_ns - 1300000000),
                                ("mmap", w0_ns - 1000000, w0_ns),
                                ("MS_SYNC-diagnostic", w1_ns - 1000000, w1_ns),
                                ("fsync-diagnostic", w1_ns + 1000000, w1_ns + 2000000),
                                ("open-cross-domain", w1_ns + 3000000, w1_ns + 400000000),
                                ("pread", w1_ns + 401000000, w1_ns + 900000000)]:
        sequence += 1
        if alarm and label == "MS_SYNC-diagnostic":
            events.append({"event": "invoke", "sequence": sequence, "operation": label, "monotonic_ns": invoke})
            events.append({"event": "reply", "sequence": sequence, "operation": label, "errno": None,
                           "timeout": True, "monotonic_ns": last_ns})
            break
        events.append({"event": "invoke", "sequence": sequence, "operation": label, "monotonic_ns": invoke})
        events.append({"event": "reply", "sequence": sequence, "operation": label, "errno": 0, "monotonic_ns": done})
    events.append({"event": "terminal", "action": "diagnostic", "syscall_success": not alarm,
                   "monotonic_ns": last_ns})
    return "".join(json.dumps(event) + "\n" for event in events).encode()


class Scenario:
    """A complete d45 run: 12 DOMAIN recalls, two reads, the step, two more reads."""

    def __init__(self, test, dirty=4, step_extra=(), drop_after=()):
        self.test = test
        self.dir = Path(tempfile.mkdtemp())
        test.addCleanup(lambda: [p.unlink() for p in self.dir.iterdir()] and None or self.dir.rmdir())
        self.normal = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 13)]
        before_us = EPOCH + 13 * 20000000
        # The step: W in f3 time is [step_w0, step_w1]; recalls placed around it.
        self.w0 = before_us + 10000000
        self.w1 = self.w0 + 8000000
        self.step = [Recall(13, self.w0 - 3000000)]  # The leaf/file create, before W.
        seq = 14
        for index in range(dirty):
            self.step.append(Recall(seq, self.w0 + 500000 + index * 1200000, kind="RELEASE", scope="ALL",
                                    participants=SESSIONS))
            seq += 1
        for kind, scope, offset in step_extra:
            start = self.w0 + offset if offset is not None else self.w1 + 2000000
            self.step.append(Recall(seq, start, kind=kind, scope=scope,
                                    participants=SESSIONS if scope == "ALL" else None))
            seq += 1
        self.step.append(Recall(seq, self.w1 + 1500000))  # m1's read-back, after W.
        self.drop_after = set(drop_after)
        self.windows = {"early": (EPOCH + 1000, EPOCH + 2000),
                        "before": (before_us + 100000, before_us + 1100000)}
        after_us = self.w1 + 20000000
        self.windows["after"] = (after_us, after_us + 1000000)
        self.step_end = self.w1 + 5000000
        self.guest_read_end = after_us + 3000000
        self.f45, self.g45 = True, False
        self.mono_offset = GUEST_BOOT  # guest realtime - monotonic
        self.skew_ppm = 0.0

    def g_mono_ns(self, f3_us):
        """Guest monotonic ns of an f3 time (guest real = f3 + THETA)."""
        return (f3_us + THETA - self.mono_offset) * 1000

    def reads(self):
        early = reply(self.normal[:6], 6, 10)
        before = reply(self.normal, 12, 20)
        held = [r for r in self.normal + self.step if r.seq not in self.drop_after]
        after = reply(held, 12 + len(self.step), 30)
        return {"early": early, "before": before, "after": after}

    def write(self, name, raw):
        path = self.dir / name
        path.write_bytes(raw)
        return {"path": str(path), "sha256": hashlib.sha256(raw).hexdigest()}

    def manifest(self, replies=None, log=None, guest=None, exporter=None):
        replies = replies or self.reads()
        guest_rows = [row for r in self.normal + self.step for row in r.guest]
        header_mono = self.g_mono_ns(self.guest_read_end - 1000000) // 1000
        guest = guest or guest_text(guest_rows, header_mono + self.mono_offset, header_mono)
        reads = []
        for label in ["early", "before", "after"]:
            item = {"label": label, "observe": self.write(label + ".json", json.dumps(replies[label]).encode()),
                    "window": {"start_us": self.windows[label][0], "end_us": self.windows[label][1]},
                    "exporter": None, "guest": None}
            if label == "after" and self.f45:
                item["exporter"] = self.write("exporter", (exporter or exporter_text()).encode())
                item["guest"] = {**self.write("guest", guest.encode()), "read_end_us": self.guest_read_end,
                                 "skew_ppm": self.skew_ppm}
            reads.append(item)
        log = log if log is not None else guest_log(self.g_mono_ns(self.w0), self.g_mono_ns(self.w1),
                                                     self.g_mono_ns(self.step_end - 1000000))
        return {"version": J.INPUTS_VERSION, "run_id": "d45", "f45": self.f45, "g45": self.g45, "reads": reads,
                "step": {"before": "before", "after": "after", "guest_log": self.write("guest.log", log),
                         "end_us": self.step_end, "guest_read": "after"}}

    def build(self, **kwargs):
        return J.build(self.manifest(**kwargs))


def row_classes(record, seq):
    return {row["class"] for row in record["rows"] if row["seq"] == seq}


class ReadTests(unittest.TestCase):
    def summarize(self, value):
        return J.summarize_read("r", json.dumps(value).encode())

    def test_quiet_read_self_checks(self):
        recalls = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 5)]
        summary, records, held = self.summarize(reply(recalls, 4, 1))
        self.assertEqual((summary["self_check"], summary["k_eff"], summary["oldest_seq"]), ("ok", 4, 1))
        self.assertEqual(summary["records_seq"], [1, 4])

    def test_wrong_omitted_is_inconsistent(self):
        recalls = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 5)]
        summary, _, _ = self.summarize(reply(recalls, 4, 1, entries=[r.entry for r in recalls[2:]], omitted=1))
        self.assertEqual(summary["self_check"], "inconsistent")
        self.assertIn("omitted", " ".join(summary["findings"]))

    def test_entry_above_total_is_perturbed(self):
        recalls = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 5)]
        late = Recall(5, EPOCH + 5 * 20000000)
        # c45 copies the timings after the history: the late entry is in the
        # timings ring, so its omitted counts it (0 here), not the records'.
        summary, _, _ = self.summarize(reply(recalls, 4, 1, entries=[r.entry for r in recalls] + [late.entry],
                                             omitted=0))
        self.assertEqual((summary["self_check"], summary["perturbed_seqs"]), ("perturbed", [5]))

    def test_record_evicted_timings_evicted_and_hole(self):
        recalls = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 7)]
        # Read 1: records 2-6 (1 evicted), timings 4-6 (2-3 evicted).
        first = self.summarize(reply(recalls[1:], 6, 1, entries=[r.entry for r in recalls[3:]], records_omitted=1))
        classes, findings = J.gap_classes([first])
        self.assertEqual(classes[1], ("unjoined", "record evicted"))
        self.assertEqual((classes[2], classes[3]), (("unjoined", "timings evicted"),) * 2)
        self.assertNotIn(4, classes)
        # A hole at or above oldest_seq: timings missing, inconsistent, a finding against c45.
        holed = self.summarize(reply(recalls, 6, 1, entries=[recalls[0].entry, recalls[1].entry,
                                                             recalls[3].entry, recalls[4].entry, recalls[5].entry]))
        self.assertEqual(holed[0]["self_check"], "inconsistent")
        classes, findings = J.gap_classes([holed])
        self.assertEqual(classes[3], ("inconsistent", "timings missing"))
        self.assertIn("against c45", findings[0])

    def test_total_going_down_stops_the_interval(self):
        recalls = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 4)]
        reads = [self.summarize(reply(recalls, 3, 1)), self.summarize(reply(recalls[:1], 1, 2))]
        _, findings = J.gap_classes(reads)
        self.assertIn("new controller epoch", findings[0])

    def test_entry_without_its_record_is_unjoined_for_that_seq_only(self):
        recalls = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 7)]
        # The records ring dropped seq 1 (omitted=1); the timings ring still holds it.
        value = reply(recalls[1:], 6, 1, entries=[r.entry for r in recalls], records_omitted=1)
        scenario = Scenario(self)
        raw = json.dumps(value).encode()
        manifest = {"version": J.INPUTS_VERSION, "run_id": "d45", "f45": False, "g45": False, "step": None,
                    "reads": [{"label": "only", "observe": scenario.write("only.json", raw),
                               "window": {"start_us": EPOCH + 1000, "end_us": EPOCH + 2000},
                               "exporter": None, "guest": None}]}
        record = J.build(manifest)
        self.assertEqual(record["reads"][0]["self_check"], "ok")
        self.assertEqual(row_classes(record, 1), set())
        self.assertEqual(record["class_counts"]["seq"]["record evicted"], 1)
        for seq in range(2, 7):
            self.assertEqual(row_classes(record, seq), {"joined"})

    def test_open_record_takes_its_timings_from_the_next_read_only(self):
        # Rule 7 (review 1, J18): a recall still OPEN at read i-1 is taken from read i.
        done = Recall(1, EPOCH + 20000000)
        open_record = copy.deepcopy(done.record)
        open_record.update(outcome="OPEN", acks=open_record["acks"][:2], end_us=0)
        open_entry = copy.deepcopy(done.entry)
        open_entry.update(acks=open_entry["acks"][:2], polls=open_entry["polls"][:2])
        for row in open_entry["acks"]:
            row["save_us"] += 5  # Differs from the final copy: taking it would mark the seq changed.
        first = reply([done], 1, 1)
        first["evidence"]["controller"]["recalls"]["recalls"] = [open_record]
        first["evidence"]["controller"]["recall_timings"]["records"] = [open_entry]
        scenario = Scenario(self)
        reads = [{"label": label, "observe": scenario.write(label + ".json", json.dumps(value).encode()),
                  "window": {"start_us": EPOCH + n, "end_us": EPOCH + n + 1}, "exporter": None, "guest": None}
                 for n, (label, value) in enumerate([("open", first), ("done", reply([done], 1, 2))])]
        record = J.build({"version": J.INPUTS_VERSION, "run_id": "d45", "f45": False, "g45": False,
                          "step": None, "reads": reads})
        rows = [row for row in record["rows"] if row["seq"] == 1]
        self.assertEqual(len(rows), len(done.record["acks"]))
        self.assertEqual({row["class"] for row in rows}, {"joined"})

    def test_fields_changed_between_reads_are_inconsistent(self):
        scenario = Scenario(self)
        replies = scenario.reads()
        changed = replies["after"]["evidence"]["controller"]["recall_timings"]["records"][2]
        changed["acks"][1]["save_us"] += 7
        record = scenario.build(replies=replies)
        self.assertEqual(row_classes(record, 3), {"inconsistent"})
        self.assertEqual(row_classes(record, 4), {"joined"})


class RowTests(unittest.TestCase):
    def row(self, recall, index=1, windows=()):
        return J.ack_row(recall.record, recall.entry, index, list(windows))

    def test_known_stages(self):
        row = self.row(Recall(1, EPOCH))
        self.assertEqual(row["class"], "joined")
        self.assertEqual(row["stages"], {"A": 0, **STAGES})

    def test_each_field_check(self):
        cases = {
            "order": lambda r: r.entry["acks"][1].update(published_us=r.record["acks"][1]["at_us"] - 1),
            "negative stage": lambda r: r.entry["acks"][1].update(arrive_us=r.entry["polls"][1]["at_us"] - 10,
                                                                   accept_us=r.entry["polls"][1]["at_us"] - 10),
            "controller work over its window": lambda r: r.record["acks"][1].update(
                check_us=r.record["acks"][1]["check_us"] + 10 ** 6),
            "negative rest": lambda r: r.entry["acks"][1].update(save_us=r.entry["acks"][1]["save_us"] + 3001),
        }
        for name, change in cases.items():
            recall = Recall(1, EPOCH)
            change(recall)
            row = self.row(recall)
            with self.subTest(name):
                self.assertEqual(row["class"], "inconsistent")
                self.assertIn(name, row["checks_failed"])

    def test_large_positive_rest_stays_joined_and_counts_for_candidate_2(self):
        recall = Recall(1, EPOCH, stages={"rest": 900000})
        row = self.row(recall)
        self.assertEqual((row["class"], row["stages"]["rest"]), ("joined", 900000))
        scenario = Scenario(self)
        scenario.normal = [Recall(seq, EPOCH + seq * 20000000, stages={"rest": 900000}) for seq in range(1, 13)]
        record = scenario.build()
        self.assertEqual(record["candidates"]["2"], "confirmed")
        self.assertEqual(record["class_counts"]["daemon"]["inconsistent"], 0)

    def test_fenced_recall_rows_are_fence(self):
        recall = Recall(1, EPOCH)
        recall.record["fenced"] = [{"domain": SESSIONS[1], "phase": "DRAIN", "at_us": 70000000}]
        self.assertEqual(self.row(recall)["class"], "fence")

    def test_drained_has_no_stage_b_and_early_drained_is_unjoined(self):
        recall = Recall(1, EPOCH)
        drained = [i for i, ack in enumerate(recall.record["acks"]) if ack["phase"] == "DRAINED"][0]
        row = self.row(recall, drained)
        self.assertEqual((row["class"], row["stages"]["B"]), ("joined", 0))
        begin = J.phase_start(recall.record, "DRAINED")
        recall.entry["acks"][drained].update(arrive_us=begin - 10, accept_us=begin - 10)
        row = self.row(recall, drained)
        self.assertEqual(row["class"], "unjoined")
        self.assertIn("before WAIT_DRAINED", row["reason"])

    def test_overlapping_observe_is_perturbed(self):
        recall = Recall(1, EPOCH)
        self.assertEqual(self.row(recall, windows=[{"start_us": EPOCH + 10, "end_us": EPOCH + 20}])["class"],
                         "perturbed")

    def test_missing_transport_times_and_dropped_polls_are_unjoined(self):
        recall = Recall(1, EPOCH)
        del recall.entry["acks"][1]["arrive_us"]
        self.assertEqual(self.row(recall)["class"], "unjoined")
        recall = Recall(1, EPOCH)
        recall.entry["polls_dropped"] = 1
        self.assertEqual(self.row(recall)["class"], "unjoined")


class SourceTests(unittest.TestCase):
    def test_exporter_generation_mismatch_is_torn(self):
        self.assertFalse(J.parse_exporter(exporter_text())["torn"])
        self.assertTrue(J.parse_exporter(exporter_text(7, 8))["torn"])
        merged, info = J.exporter_summary([("a", J.parse_exporter(exporter_text(7, 8)))])
        self.assertIsNone(merged)
        self.assertEqual(info["torn"], ["a"])

    def test_exporter_ring_gap(self):
        text = exporter_text(waits=[(0, 1, EPOCH), (0, 2, EPOCH)]).replace("wait_event n=1", "wait_event n=3")
        self.assertEqual(J.parse_exporter(text)["gaps"]["wait_event"], [1, 2])

    def test_guest_n_gap_and_incomplete_copy(self):
        rows = Recall(1, EPOCH).guest
        copy_one = J.parse_guest(guest_text(rows[:2], 1, 1))
        copy_two = J.parse_guest(guest_text(rows[4:], 1, 1, first_n=4))
        merged, info = J.guest_summary({"a": (copy_one, {}), "b": (copy_two, {})})
        self.assertEqual(info["gaps"], [2, 3])
        bad = J.parse_guest(guest_text(rows, 1, 1, end=99))
        self.assertFalse(bad["complete"])
        failed = J.parse_guest(guest_text(rows, 1, 1, failed=2))
        _, info = J.guest_summary({"c": (failed, {})})
        self.assertIn("failed=2", info["findings"][0])

    def test_empty_theta_interval(self):
        scenario = Scenario(self)
        for recall in scenario.normal + scenario.step:
            for row in recall.guest:
                row["ack_send_us"] += 600000  # Guest says it sent after f3 received.
        record = scenario.build()
        self.assertFalse(record["theta"]["accepted"])
        self.assertIn("empty", record["theta"]["reason"])
        self.assertTrue(record["step"]["inconsistent"])
        self.assertEqual(record["route"]["route"], "none")

    def test_theta_from_the_pairs(self):
        record = Scenario(self).build()
        self.assertTrue(record["theta"]["accepted"])
        self.assertLessEqual(record["theta"]["low_us"], THETA)
        self.assertGreaterEqual(record["theta"]["high_us"], THETA)

    def test_exporter_session_mapping_needs_three_votes(self):
        recall = Recall(2, EPOCH)
        rows = [J.ack_row(recall.record, recall.entry, i, []) for i in range(len(recall.record["acks"]))]
        waits = [{"session": 3, "guest_cell": row["timing"]["cell"],
                  "at_us": row["started_us"] + row["timing"]["arrive_us"]} for row in rows]
        self.assertEqual(J.exporter_sessions(waits[:2], rows)["mapping"], {})
        self.assertEqual(J.exporter_sessions(waits[:3], rows)["mapping"], {"3": SESSIONS[0]})


class StepTests(unittest.TestCase):
    def test_known_stage_times_rank_and_route(self):
        scenario = Scenario(self)
        record = scenario.build()
        self.assertEqual((record["diagnostic"], record["acceptance"], record["zq3"], record["version"]),
                         (True, False, False, "homelabfs-d45-recall-timing/1"))
        self.assertEqual(record["ranking"][:3], ["prepare", "C+D", "C"])
        self.assertAlmostEqual(record["stages"]["prepare"]["median_s"], 0.5)
        sign = {(t["x"], t["y"]): t["result"] for t in record["sign_tests"]}
        self.assertEqual(sign[("B", "prepare")], "below")
        self.assertEqual(record["candidates"]["1"], "confirmed")
        self.assertEqual(record["candidates"]["3"], "excluded")
        self.assertTrue(record["sufficiency"]["sufficient"])
        step = record["step"]
        self.assertEqual((step["k_held"], step["classes"]["excluded"]), (4, [13, 18]))
        w = (scenario.w1 - scenario.w0) / 1e6
        self.assertAlmostEqual(step["w_s"], w)
        self.assertAlmostEqual(step["R_s"], w / 4)
        self.assertAlmostEqual(step["P_s"], 64 * w + 64 * step["r_s"] + step["a_s"])
        self.assertAlmostEqual(step["r_s"], 0.897)
        self.assertAlmostEqual(step["a_s"], 1.0)
        # G = guest C share of the median phase is far over 25 %: guest first.
        self.assertGreaterEqual(record["g_share"], 0.25)
        self.assertEqual(record["route"]["route"], "investigate the guest first")

    def test_without_f45_cd_unresolved_never_a_deadline(self):
        scenario = Scenario(self)
        scenario.f45 = False
        scenario.normal = [Recall(seq, EPOCH + seq * 20000000) for seq in range(1, 13)]
        manifest = scenario.manifest()
        manifest["reads"][2]["guest"] = None
        manifest["step"]["guest_read"] = None
        record = J.build(manifest)
        self.assertEqual(record["route"]["route"], "none")  # No guest header: W mapping unknown.
        self.assertEqual(record["candidates"]["7"], "unknown")

    # Every candidate measured and not confirmed: the baseline the route rows start from.
    QUIET = {name: "excluded" for name in ("1", "2", "2a", "3", "4", "5", "6", "7", "8", "9", "10", "11")}

    def route(self, verdicts=None, step=None, g=0.1, g45=False, table=None, f45=True, sufficient=True):
        base = {"inconsistent": False, "alarm": False, "insufficient": False, "k_held": 4, "P_s": 500.0,
                "g45_outside_share": 0.0}
        table = table or {"C+D": {"median_s": 0.01}, "prepare": {"median_s": 0.5}}
        return J.choose_route({"sufficient": sufficient}, {**base, **(step or {})},
                              {**self.QUIET, "12": "unknown", "13": "unknown", **(verdicts or {})},
                              table, g, f45, g45, None)

    def test_route_rows_from_the_numbers(self):
        route = lambda **kw: self.route(**kw)["route"]
        self.assertEqual(route(verdicts={"1": "confirmed"}), "fix")  # 500 - 256*4*0.5 <= 230
        self.assertEqual(route(), "reviewed T5-only deadline")  # 625 <= 926
        self.assertEqual(route(step={"P_s": 1000.0}), "option D")
        self.assertEqual(route(step={"P_s": 1500.0}), "fix first")
        self.assertEqual(route(g=0.3), "investigate the guest first")
        self.assertEqual(route(step={"g45_outside_share": 0.3}), "fix first")
        self.assertEqual(route(step={"g45_outside_share": 0.3}, g45=True), "reviewed T5-only deadline")
        self.assertEqual(route(step={"alarm": True}), "none")
        self.assertEqual(route(sufficient=False), "none")
        unresolved = self.route(table={"C+D": {"median_s": 0.3}}, f45=False)
        self.assertEqual(unresolved["route"], "none")
        self.assertIn("never a deadline", unresolved["next"])

    def test_any_confirmed_candidate_bars_deadline_and_option_d(self):
        # Review 1 B1: 2-6, 8, 10 and 11 confirmed, with P_fixed still over
        # 230 s, give fix first, at a P that would otherwise be a deadline
        # (625 s) or option D (1250 s).
        for name in ("2", "2a", "3", "4", "5", "6", "8", "10", "11"):
            for p_s in (500.0, 1000.0):
                with self.subTest(candidate=name, P=p_s):
                    route = self.route(verdicts={name: "confirmed"}, step={"P_s": p_s})
                    self.assertEqual(route["route"], "fix first")
                    self.assertIn(name, route["fixable"])
        self.assertIn("BLOCKED resends", self.route(verdicts={"11": "confirmed"})["next"])

    def test_confirmed_guest_candidate_investigates_the_guest_first(self):
        for name in ("7", "9"):
            for p_s in (500.0, 1000.0):
                with self.subTest(candidate=name, P=p_s):
                    route = self.route(verdicts={name: "confirmed"}, step={"P_s": p_s}, g=0.1)
                    self.assertEqual(route["route"], "investigate the guest first")
                    self.assertIn(name, route["why"])

    def test_unknown_exporter_or_guest_candidate_bars_a_deadline(self):
        for name in ("5", "6", "7", "9"):
            for p_s in (500.0, 1000.0):
                with self.subTest(candidate=name, P=p_s):
                    route = self.route(verdicts={name: "unknown"}, step={"P_s": p_s})
                    self.assertEqual(route["route"], "none")
                    self.assertIn("never a deadline", route["next"])
        # 12 and 13 are unknown by construction and bar nothing.
        self.assertEqual(self.route()["route"], "reviewed T5-only deadline")

    def test_excluded_and_counted_recalls_in_w(self):
        scenario = Scenario(self, dirty=2, step_extra=[("CALL_CONFLICT", "DOMAIN", 4000000),
                                                       ("RELEASE", "DOMAIN", 5000000),
                                                       ("RELEASE_RESERVATION", "ALL", 6000000)])
        step = scenario.build()["step"]
        why = {item["seq"]: (item["class"], item["why"]) for item in step["listed"]}
        self.assertEqual(why[13], ("excluded", "before W"))  # The create.
        self.assertEqual(why[16][0], "excluded")  # CALL_CONFLICT in W.
        self.assertEqual(why[17][0], "excluded")  # A DOMAIN recall in W.
        self.assertEqual(why[18][0], "dirty")  # RELEASE_RESERVATION ALL in W counts.
        self.assertEqual(why[19], ("excluded", "after W"))  # m1's read-back.
        self.assertEqual(step["k_held"], 3)
        self.assertTrue(step["complete"])

    def test_edge_recall_is_ambiguous_and_both_r_reported(self):
        scenario = Scenario(self, step_extra=[("RELEASE", "ALL", 5000)])  # 5 ms after W's start.
        step = scenario.build()["step"]
        self.assertEqual(step["classes"]["ambiguous"], [18])
        self.assertEqual(step["k_held"], 4)
        w = (scenario.w1 - scenario.w0) / 1e6
        self.assertAlmostEqual(step["R_s"], w / 4)
        self.assertAlmostEqual(step["R_with_ambiguous_s"], w / 5)

    def test_only_a_would_be_dirty_recall_is_ambiguous_at_the_edge(self):
        scenario = Scenario(self, step_extra=[("CALL_CONFLICT", "DOMAIN", 5000), ("RELEASE", "DOMAIN", -5000)])
        step = scenario.build()["step"]
        why = {item["seq"]: (item["class"], item["why"]) for item in step["listed"]}
        self.assertEqual(why[18], ("excluded", "at W's edge, not a dirty round"))
        self.assertEqual(why[19], ("excluded", "at W's edge, not a dirty round"))
        self.assertEqual(step["classes"]["ambiguous"], [])
        self.assertEqual(step["R_with_ambiguous_s"], step["R_s"])

    def test_slew_widens_the_margin(self):
        offset = 40000  # 40 ms after W's start: inside W without slew.
        plain = Scenario(self, step_extra=[("RELEASE", "ALL", offset)]).build()["step"]
        self.assertEqual(plain["classes"]["ambiguous"], [])
        slewed = Scenario(self, step_extra=[("RELEASE", "ALL", offset)])
        slewed.skew_ppm = 2000.0  # 2000 ppm over ~ 23 s from W's end to the read's end: ~46 ms.
        step = slewed.build()["step"]
        self.assertGreater(step["w_mapping"]["slew_us"], 20000)
        self.assertEqual(step["classes"]["ambiguous"], [18])

    def test_evicted_seqs_unclassified_completeness_holds(self):
        scenario = Scenario(self, dirty=5, drop_after={15, 16})
        step = scenario.build()["step"]
        self.assertEqual(step["classes"]["evicted"], [15, 16])
        self.assertTrue(step["complete"])
        self.assertEqual(step["k_held"], 3)
        w = (scenario.w1 - scenario.w0) / 1e6
        # k_held = 3: P uses k_held (256 W / 3); with the evictions counted, 64 W.
        self.assertAlmostEqual(step["P_s"], 256 * w / 3 + 64 * step["r_s"] + step["a_s"])
        self.assertAlmostEqual(step["P_with_evicted_s"], 64 * w + 64 * step["r_s"] + step["a_s"])

    def test_k_held_four_or_more_p_does_not_depend_on_evictions(self):
        scenario = Scenario(self, dirty=6, drop_after={15})
        step = scenario.build()["step"]
        self.assertEqual((step["k_held"], step["classes"]["evicted"]), (5, [15]))
        w = (scenario.w1 - scenario.w0) / 1e6
        expected = 64 * w + 64 * step["r_s"] + step["a_s"]
        self.assertAlmostEqual(step["P_s"], expected)
        self.assertAlmostEqual(step["P_with_evicted_s"], expected)

    def test_k_held_one_and_zero_are_insufficient(self):
        for dirty in (1, 0):
            with self.subTest(dirty=dirty):
                record = Scenario(self, dirty=dirty).build()
                self.assertTrue(record["step"]["insufficient"])
                self.assertIsNone(record["step"]["R_s"])
                self.assertIsNone(record["step"]["P_s"])
                self.assertEqual(record["route"]["route"], "none")
                self.assertFalse(record["sufficiency"]["sufficient"])

    def test_seq_classified_twice_is_inconsistent(self):
        classes = {"dirty": [14, 15], "excluded": [13, 15], "ambiguous": [], "evicted": [16]}
        self.assertFalse(J.completeness(classes, 12, 16))
        self.assertTrue(J.completeness({"dirty": [14, 15], "excluded": [13], "ambiguous": [], "evicted": [16]}, 12, 16))
        self.assertFalse(J.completeness({"dirty": [14, 15], "excluded": [13], "ambiguous": [], "evicted": [16]},
                                        12, 16, outside=[17]))

    def test_clock_identity_outside_makes_w_unknown(self):
        scenario = Scenario(self)
        guest_rows = [row for r in scenario.normal + scenario.step for row in r.guest]
        # A header from another boot: its monotonic clock is far before the step's stamps.
        header_mono = scenario.g_mono_ns(scenario.w0) // 1000 - 10 ** 9
        record = scenario.build(guest=guest_text(guest_rows, header_mono + scenario.mono_offset, header_mono))
        self.assertEqual(record["step"]["w_mapping"], "unknown")
        self.assertTrue(record["step"]["inconsistent"])
        self.assertEqual(record["route"]["route"], "none")
        # Too late: more than the f3 time from the step's end to the read's end plus 1 s.
        late = scenario.g_mono_ns(scenario.guest_read_end) // 1000 + 3 * 10 ** 6
        record = scenario.build(guest=guest_text(guest_rows, late + scenario.mono_offset, late))
        self.assertEqual(record["step"]["w_mapping"], "unknown")

    def test_alarm_gives_only_a_lower_bound(self):
        scenario = Scenario(self)
        log = guest_log(scenario.g_mono_ns(scenario.w0), scenario.g_mono_ns(scenario.w1),
                        scenario.g_mono_ns(scenario.step_end - 1000000), alarm=True)
        record = scenario.build(log=log)
        step = record["step"]
        self.assertTrue(step["alarm"])
        self.assertIsNone(step["R_s"])
        shortest = min(r.end for r in scenario.step if r.kind == "RELEASE") / 1e6
        self.assertAlmostEqual(step["P_lower_bound_s"], 256 * shortest + 64 * step["r_s"] + step["a_s"])
        self.assertEqual(record["route"]["route"], "none")

    def test_step_log_with_a_second_mmap_label_refuses(self):
        events = [json.loads(line) for line in guest_log(10 ** 12, 2 * 10 ** 12, 3 * 10 ** 12).splitlines()]
        events.insert(3, {"event": "reply", "operation": "mmap", "errno": 0, "monotonic_ns": 5})
        with self.assertRaises(J.Refused):
            J.step_window(events)


class CommandTests(unittest.TestCase):
    def test_writes_exclusive_0600_record_and_table(self):
        scenario = Scenario(self)
        raw = json.dumps(scenario.manifest()).encode()
        inputs = scenario.write("inputs.json", raw)
        record, table = scenario.dir / "record.json", scenario.dir / "table.txt"
        with contextlib.redirect_stdout(io.StringIO()) as printed:
            self.assertEqual(J.main(["--inputs", inputs["path"], "--inputs-sha256", inputs["sha256"],
                                     "--record", str(record), "--table", str(table)]), 0)
        summary = json.loads(printed.getvalue())
        self.assertEqual((summary["diagnostic"], summary["acceptance"]), (True, False))
        self.assertEqual(os.stat(record).st_mode & 0o777, 0o600)
        self.assertIn("not a zq3 run, not T5", table.read_text())
        self.assertEqual(json.loads(record.read_text())["version"], "homelabfs-d45-recall-timing/1")
        with self.assertRaises(FileExistsError), contextlib.redirect_stdout(io.StringIO()):
            J.main(["--inputs", inputs["path"], "--inputs-sha256", inputs["sha256"],
                    "--record", str(record), "--table", str(scenario.dir / "t2.txt")])

    def test_changed_input_refuses(self):
        scenario = Scenario(self)
        manifest = scenario.manifest()
        Path(manifest["reads"][0]["observe"]["path"]).write_text("{}")
        with self.assertRaisesRegex(J.Refused, "pinned input changed"):
            J.build(manifest)


if __name__ == "__main__":
    unittest.main()

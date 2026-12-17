#!/usr/bin/env python3
"""Local tests of the offline host correlator and host snapshot (zq3 G7, G10, G11).

No runtime, f3, Rocky or SSH: lifecycle replies are synthetic records with the
daemon's JSON field names (lifecycle_evidence.go, lost_reply.go), the guest
is a stand-in writing guest-shaped logs, and host snapshots are taken by the
real host_snapshot.py against temporary directories with the prefix patched.
The produced case record is then fed to the real controller `release`.
"""
import contextlib
import copy
import errno
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from test_lifecycle_steps import quiet, step_stdout
from test_preparation import DEFER_T5, batch_fixture, controller, guest, guest_stdout, module

correlate = module("correlate")
host_snapshot = module("host_snapshot")


def uuid(byte):
    return [byte] * 16  # Go marshals fsapi.UUID ([16]byte) as a number array.


# The view controller's ce4 recall history (an additive optional field of
# evidence /2). Every fixture carries it, so every correlation test shows the
# consumers accept it; a completed recall in it is not a recall in the ledger.
# It includes the optional 2h4 "blocked" reasons (absent until the first
# BLOCKED); test_bootstrap's fixture keeps the older shape without them.
RECALLS = {"capacity": 64, "total": 1, "advances": 0, "blocked": {
    "expected_mismatch": 1, "capacity": 0, "omitted": 0, "recent": [{
        "ticket": "f" * 64 + "/7", "domain": "session0", "opcode": "VIEW_ACQUIRE",
        "reason": "EXPECTED_MISMATCH", "at_utc": "2026-11-20T01:02:04Z"}]},
    "omitted": 0, "recalls": [{
    "id": "recall-1", "kind": "RELEASE", "opcode": "VIEW_RELEASE", "domain": "session0", "scope": "DOMAIN",
    "participants": ["session0"], "started_utc": "2026-11-20T01:02:03.000004Z", "end_us": 9000,
    "outcome": "COMPLETED", "phases": [{"phase": "RECALL", "at_us": 0, "issue_us": 40}],
    "acks": [{"domain": "session0", "phase": "STOPPED", "sequence": 1, "at_us": 650, "blocked": 2,
              "blocked_us": 600, "check_us": 30}]}]}


# The guest's dmesg block capture, in the run sheet's usual form
# (`dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind
# a recall" || echo no-hfs-block`). R36_BLOCKS is zq3-r36's t8-block-before.txt
# with the plan's session UUIDs mapped to session0 (m0) and session1 (m1).
NO_BLOCK = "no-hfs-block\n"
R36_BLOCKS = (
    "[ 1679.232804] 9p-hfs: session session0 blocked by uncertain control result on CALL (-71), "
    "exporter ERROR 1; later operations on this mount fail with EACCES or EHOSTDOWN\n"
    "[ 1679.245280] 9p-hfs: session session0 view control worker stopped, error -112, exporter ERROR 1, "
    "at VIEW_WAIT (event -, ack -, host status -, view phase LIVE, recall -); later operations on this "
    "mount fail\n"
    "[ 1751.680913] 9p-hfs: session session1 blocked by uncertain control result on VIEW_WAIT (-112), "
    "exporter ERROR 5; later operations on this mount fail with EACCES or EHOSTDOWN\n"
    "[ 1751.680925] 9p-hfs: session session1 view control worker stopped, error -112, exporter ERROR 5, "
    "at VIEW_WAIT (event -, ack -, host status -, view phase LIVE, recall -); later operations on this "
    "mount fail\n")


def evidence(applied, cut="cut-1", epoch=1, runtime="runtime-1"):
    """One complete SERVING OBSERVE evidence record of the plan's guest."""
    domains = [{"session": "session" + str(i), "phase": "ADMITTED", "revision": applied, "fence": 0}
               for i in range(2)]
    return {"version": correlate.EVIDENCE_VERSION, "runtime": runtime, "epoch": epoch, "cut": cut,
            "stage": "SERVING", "publication": None, "complete": True,
            "supervisor": {"stage": "SERVING", "process": "p", "controller": "c", "endpoint": {}, "live": True},
            "admissions": [{"fenced": False, "boot_id": "boot", "provider_nonce": "provider",
                            "kernel_build_id": "k", "physical": "h", "domains": domains}],
            "service": service(applied),
            "providers": [{"session": "session" + str(i),
                           "ledger": {"Ledger": "l" + str(i), "Digest": "d" + str(applied), "Device": 1,
                                      "Inode": 10 + i, "Bytes": applied}} for i in range(2)],
            "controller": {"ledger": {"Digest": "v", "Bytes": 1, "Matches": True, "Device": 1, "Inode": 20,
                                      "Sources": 1, "Leases": 0, "Reservations": 0, "Domains": 2,
                                      "Tickets": 0, "Terminal": 0, "Recall": False},
                           "recalls": RECALLS},
            "transport": {"controller": "tc", "fuse_session": "fs", "high": applied, "cells": 1,
                          "ordinary": 1, "control": 0, "workspace": False, "terminal": 0, "hellos": 2,
                          "digest": "t" * 64}}


def service(applied):
    return {"state": "SERVING", "journal": "journal-1", "owner": "owner-1", "generation": "gen-1",
            "configuration": "conf-1", "applied": {"Volume": uuid(1), "Generation": uuid(2),
                                                   "Configuration": uuid(3), "Epoch": 1, "Sequence": applied},
            "visibility": "v", "state_hash": "s" * 64, "state_bytes": 10}


def observed(sequence, applied, **changes):
    return {"status": "OBSERVED", "sequence": sequence, "evidence": {**evidence(applied), **changes}}


def armed(sequence, applied, cut="cut-1", epoch=1, session="session0", **exposure):
    return {"status": "ARMED", "sequence": sequence, "lost_reply": {
        "fixture": "fixture-1", "cut": cut, "epoch": epoch, "session": session, "funded_bytes": 65536,
        "baseline": service(applied),
        "exposure": {"state": "ARMED", "session": session, "operation": "CALL", "armed_high": 40,
                     **exposure}}}


def fired(**changes):
    return {"state": "FIRED", "session": "session0", "operation": "CALL", "armed_high": 40, "cell": 41,
            "claim": {"realm": "r", "subject": "s", "anchor": "a", "nonce": "n", "number": 7,
                      "original_hash": "o"},
            "command_hash": "c" * 64, "response_hash": "e" * 64, "response_bytes": 200,
            "wire_bytes": 264, "unread_bytes": 264, "dropped_offset": 0, "dropped_bytes": 264,
            "dropped_hash": "f" * 64, "job_phase": "RESPONDED", "outcome": "UNCERTAIN", **changes}


def case_stdout(request):
    """Guest-shaped case log including the admission event the real guest emits."""
    text = guest_stdout(request)
    if request["version"] == guest.VERSION:
        admitted = {"event": "admitted", "boot_id": request["boot_id"],
                    "provider_nonce": request["provider_nonce"]}
        text = json.dumps(admitted) + "\n" + text
    return text


class CorrelatorBase(unittest.TestCase):
    DEFERRED = None  # The five-case plan; a subclass may declare a z64 deferral.

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.path, self.plan, probe = batch_fixture(self.root, self.DEFERRED)
        self.hash = controller.digest(self.path.read_bytes())
        self.output = self.root / "run"
        self.observations, self.count = {}, 0
        for patcher in [mock.patch.object(controller, "GUEST", probe),
                        mock.patch.object(controller, "bounded_child", side_effect=self.fake_dispatch)]:
            patcher.start()
            self.addCleanup(patcher.stop)

    def fake_dispatch(self, argv, request, folder, seconds):
        if request["version"] == guest.STEP_VERSION:
            text = step_stdout(request, self.observations[request["step"]])
        else:
            text = case_stdout(request)
        (folder / "stdout.log").write_text(text)
        (folder / "stderr.log").write_text("")
        return {"returncode": 0}

    def reply(self, value, raw=None):
        """Write one raw lifecycle reply as the client prints it; return the pinned entry."""
        self.count += 1
        path = self.root / ("reply-" + str(self.count) + ".json")
        path.write_bytes(raw if raw is not None else json.dumps(value).encode() + b"\n")
        return str(path), controller.digest(path.read_bytes())

    def entry(self, value):
        return correlate.load_reply(*self.reply(value))

    def state(self):
        return json.loads((self.output / "state.json").read_bytes())

    def correlate_case(self, case, baseline, retained):
        return correlate.case_record(str(self.output), self.hash, case,
                                     self.entry(baseline), self.entry(retained))

    def write(self, record, name):
        path = self.root / name
        return str(path), correlate.write_record(str(path), record)

    def release(self, case, record):
        path, sha = self.write(record, "correlation-" + case + ".json")
        return quiet(controller.release, self.output, self.hash, path, sha)

    def release_all(self):
        """Every planned case, each correlated by the real correlator and released."""
        quiet(controller.probe, self.path, self.hash, self.output)
        sequence = 0
        for index, case in enumerate(request["case"] for request in self.plan["requests"]):
            if index:
                quiet(controller.next_case, self.output, self.hash)
            base = 2 * index + 1
            record = self.correlate_case(case, observed(sequence + 1, base), observed(sequence + 2, base + 1))
            self.assertEqual(self.release(case, record), 0)
            sequence += 2
        return sequence


class CaseCorrelationTests(CorrelatorBase):
    def test_every_case_record_is_bound_and_accepted_by_release(self):
        self.release_all()
        state = self.state()
        self.assertTrue(state["syscall_batch_success"])
        self.assertFalse(state["zq3_acceptance_complete"])
        record = json.loads((self.output / "sync" / "correlation.json").read_bytes())
        self.assertEqual(record["version"], controller.CORRELATION_VERSION)
        self.assertFalse(record["acceptance"])
        host = record["host_observe"]
        self.assertEqual(host["format"], correlate.OBSERVE_FORMAT)
        self.assertEqual((host["baseline"]["sequence"], host["retained"]["sequence"]), (3, 4))
        self.assertEqual(host["previous_correlation_sha256"], state["cases"][0]["correlation_sha256"])
        self.assertTrue(host["summary"]["advanced"])
        self.assertEqual(record["case_stdout_sha256"], state["cases"][1]["stdout_sha256"])

    def assert_refused(self, message, baseline, retained, case="credentials"):
        with self.assertRaisesRegex(correlate.Refused, message):
            self.correlate_case(case, baseline, retained)

    def test_binding_negatives_refuse_before_any_record(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        good = observed(1, 1)
        fenced = copy.deepcopy(observed(2, 2))
        fenced["evidence"]["admissions"][0]["fenced"] = True
        moved = copy.deepcopy(observed(2, 2))
        moved["evidence"]["providers"][0]["ledger"]["Inode"] = 99
        rotated_journal = copy.deepcopy(observed(2, 2))
        rotated_journal["evidence"]["service"]["journal"] = "journal-2"
        wrong_boot = copy.deepcopy(observed(2, 2))
        wrong_boot["evidence"]["admissions"][0]["boot_id"] = "rebooted"
        foreign = copy.deepcopy(observed(2, 2))
        foreign["evidence"]["admissions"][0]["domains"][1]["session"] = "foreign"
        for message, retained in [
                ("stale or rotated cut/epoch", observed(2, 2, cut="cut-2")),
                ("stale or rotated cut/epoch", observed(2, 2, epoch=2)),
                ("runtime differs", observed(2, 2, runtime="runtime-2")),
                ("did not advance", observed(2, 1)),
                ("sequence must increase", observed(1, 2)),
                ("fenced or refresh", fenced),
                ("provider ledger identity", moved),
                ("journal/owner/generation/configuration changed", rotated_journal),
                ("boot/provider differs", wrong_boot),
                ("domains differ", foreign),
                ("incomplete or not SERVING", observed(2, 2, complete=False)),
                ("incomplete or not SERVING", observed(2, 2, stage="FENCED")),
                ("publication differs", observed(2, 2, publication={"generation": 1})),
                ("follows a RESTART", observed(2, 2, restart={"status": "FENCED"})),
                ("armed lost-reply", observed(2, 2, lost_reply={"fixture": "x"})),
                ("not an OBSERVED", {"status": "REFUSED", "sequence": 2, "reason": "x"})]:
            with self.subTest(message=message):
                self.assert_refused(message, good, retained)
        self.assert_refused("not the retained case", good, observed(2, 2), case="sync")
        self.assertEqual(list(self.root.glob("correlation-*")), [])

    def test_reply_pinning_and_duplicate_keys_refuse(self):
        path, sha = self.reply(None, raw=b'{"status":"OBSERVED","sequence":1,"sequence":2}\n')
        with self.assertRaisesRegex(correlate.Refused, "duplicate JSON key"):
            correlate.load_reply(path, sha)
        path, _ = self.reply(observed(1, 1))
        with self.assertRaisesRegex(correlate.Refused, "pinned input changed"):
            correlate.load_reply(path, "0" * 64)
        with self.assertRaisesRegex(correlate.Refused, "digest required"):
            correlate.load_reply(path, "short")

    def test_changed_case_log_wrong_plan_or_error_state_refuse(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        with self.assertRaisesRegex(correlate.Refused, "plan digest differs"):
            correlate.case_record(str(self.output), "0" * 64, "credentials",
                                  self.entry(observed(1, 1)), self.entry(observed(2, 2)))
        log = self.output / "credentials" / "stdout.log"
        original = log.read_bytes()
        log.write_bytes(original.replace(b'"leaf_ino": 7', b'"leaf_ino": 8'))
        self.assert_refused("evidence changed", observed(1, 1), observed(2, 2))
        log.write_bytes(original)
        state = self.state()
        state["error"] = "Refused: earlier failure"
        (self.output / "state.json").write_text(json.dumps(state))
        self.assert_refused("recorded an error", observed(1, 1), observed(2, 2))

    def test_chain_requires_baseline_after_previous_release(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        record = self.correlate_case("credentials", observed(1, 1), observed(2, 2))
        self.assertEqual(self.release("credentials", record), 0)
        quiet(controller.next_case, self.output, self.hash)
        self.assert_refused("predates the previous", observed(2, 3), observed(3, 4), case="sync")
        self.assert_refused("no applied effect of the previous release", observed(3, 2), observed(4, 4),
                            case="sync")
        self.assert_refused("since the previous case", observed(3, 3, cut="cut-2"),
                            observed(4, 4, cut="cut-2"), case="sync")
        self.assertIsNotNone(self.correlate_case("sync", observed(3, 3), observed(4, 4)))

    def test_mismatched_record_digest_refuses_release_and_record_is_never_overwritten(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        record = self.correlate_case("credentials", observed(1, 1), observed(2, 2))
        path, sha = self.write(record, "correlation.json")
        with self.assertRaisesRegex(controller.Refused, "pinned input changed"):
            controller.release(self.output, self.hash, path, "0" * 64)
        with self.assertRaises(FileExistsError):
            correlate.write_record(path, record)
        self.assertEqual(controller.digest(Path(path).read_bytes()), sha)
        self.assertEqual(quiet(controller.release, self.output, self.hash, path, sha), 0)

    def test_cli_writes_record_and_prints_its_digest(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        baseline, baseline_sha = self.reply(observed(1, 1))
        retained, retained_sha = self.reply(observed(2, 2))
        record = str(self.root / "cli-record.json")
        printed = io.StringIO()
        with contextlib.redirect_stdout(printed):
            self.assertEqual(correlate.main(["case", "--output", str(self.output), "--sha256", self.hash,
                                             "--case", "credentials", "--record", record,
                                             "--baseline", baseline, "--baseline-sha256", baseline_sha,
                                             "--retained", retained, "--retained-sha256", retained_sha]), 0)
        result = json.loads(printed.getvalue())
        self.assertEqual(result["record_sha256"], controller.digest(Path(record).read_bytes()))
        self.assertEqual(Path(record).stat().st_mode & 0o777, 0o600)


# zq3-r27 T1 (R27-1): the admitted domains and recall histories of the real
# baseline (seq 4) and retained (seq 5) OBSERVEs, trimmed to those sections
# (no keys, boot IDs or ledger digests). Four COMPLETED in-case recalls on m0
# raised its fence 1 -> 5; m1 stayed at fence 1. The file itself maps the
# real session UUIDs to the fixture plan's session0/session1 and the recall
# UUIDs to r27-recall-N.
R27 = Path(__file__).with_name("testdata") / "r27" / "observe-domains.json"


def r27_observed(label, sequence, applied):
    part = json.loads(R27.read_text())[label]
    value = observed(sequence, applied)
    value["evidence"]["admissions"][0]["domains"] = part["domains"]
    value["evidence"]["controller"]["recalls"] = part["recalls"]
    return value


class DomainFenceTests(CorrelatorBase):
    """R27-1: a fence rise is accepted only when completed recalls explain it."""

    def setUp(self):
        super().setUp()
        quiet(controller.probe, self.path, self.hash, self.output)
        self.baseline, self.retained = r27_observed("baseline", 1, 1), r27_observed("retained", 2, 2)

    def domains(self, value):
        return value["evidence"]["admissions"][0]["domains"]

    def recalls(self, value):
        return value["evidence"]["controller"]["recalls"]

    def test_r27_in_case_recalls_explain_the_fence_rise(self):
        record = self.correlate_case("credentials", self.baseline, self.retained)
        summary = record["host_observe"]["summary"]
        self.assertEqual(summary["recalls_completed"], {"session0": 4, "session1": 0})
        self.assertEqual(summary["admission_retained"]["domains"],
                         [["session0", "REOPENED", 5], ["session1", "REOPENED", 1]])
        self.assertEqual(self.release("credentials", record), 0)

    def assert_refused(self, message):
        with self.assertRaisesRegex(correlate.Refused, message):
            self.correlate_case("credentials", self.baseline, self.retained)

    def test_c45_record_seq_and_timings_section_are_accepted(self):
        """c45 adds each record's seq and a separate controller.recall_timings
        section (save split, request times, polls); the correlator reads the
        records by key, so the same case correlates and releases unchanged."""
        for value in (self.baseline, self.retained):
            history = self.recalls(value)
            first = history["total"] - len(history["recalls"]) + 1
            entries = []
            for i, row in enumerate(history["recalls"]):
                row["seq"] = first + i
                entries.append({"id": row["id"], "seq": row["seq"],
                                "phases": [{"phase": 1, "save_us": 900, "save_encode_us": 40,
                                            "save_write_us": 700, "save_bytes": 229000}],
                                "acks": [{"ack": 0, "save_us": 800, "arrive_us": 100, "accept_us": 110,
                                          "start_us": 120, "retries": 1, "cell": 7, "recv_us": 130,
                                          "prepare_us": 400, "probe": "PROBE", "probes": 1,
                                          "refresh_wait_us": 5, "probe_at_us": 140, "probe_us": 350,
                                          "published_us": 1700, "read_us": 1800}],
                                "polls": [{"domain": "session0", "phase": "RECALL", "sequence": 1,
                                           "at_us": 60}]})
            value["evidence"]["controller"]["recall_timings"] = {
                "omitted": 0, "oldest_seq": first, "records": entries}
        record = self.correlate_case("credentials", self.baseline, self.retained)
        self.assertEqual(record["host_observe"]["summary"]["recalls_completed"], {"session0": 4, "session1": 0})
        self.assertEqual(self.release("credentials", record), 0)

    def test_fence_rise_larger_than_completed_recalls_refuses(self):
        self.domains(self.retained)[0]["fence"] = 6
        self.assert_refused("fence of session0 changed by 5, not by the 4 recalls")

    def test_fence_rise_on_domain_without_recalls_refuses(self):
        self.domains(self.retained)[1]["fence"] = 2
        self.assert_refused("fence of session1 changed by 1, not by the 0 recalls")

    def test_completed_recall_without_fence_rise_refuses(self):
        self.recalls(self.retained)["recalls"][-1]["participants"] = ["session0", "session1"]
        self.assert_refused("fence of session1 changed by 0, not by the 1 recalls")

    def test_completed_recalls_without_any_domain_change_refuse(self):
        # Review round 1: unchanged admission plus four new COMPLETED recalls
        # on m0 is a stale admission observation, not an unchanged state.
        self.domains(self.retained)[0].update({"fence": 1, "revision": 4})
        self.assert_refused("fence of session0 changed by 0, not by the 4 recalls")

    def test_retained_history_omitting_only_older_records_still_counts(self):
        history = self.recalls(self.retained)
        history.update({"omitted": 1, "recalls": history["recalls"][1:]})
        record = self.correlate_case("credentials", self.baseline, self.retained)
        self.assertEqual(record["host_observe"]["summary"]["recalls_completed"], {"session0": 4, "session1": 0})

    def test_retained_history_omitting_the_anchor_refuses(self):
        history = self.recalls(self.retained)
        history.update({"omitted": 2, "recalls": history["recalls"][2:]})
        self.assert_refused("recall history does not hold every recall")

    def test_fully_omitted_baseline_history_refuses(self):
        self.recalls(self.baseline).update({"omitted": 2, "recalls": []})
        self.assert_refused("recall history does not hold every recall")

    def test_fence_decrease_refuses(self):
        self.domains(self.baseline)[0]["fence"] = 6
        self.assert_refused("fence of session0 went backwards")

    def test_session_change_refuses(self):
        self.domains(self.retained)[1]["session"] = "foreign"
        self.assert_refused("domains differ from the plan sessions")

    def test_phase_change_refuses(self):
        self.domains(self.retained)[0]["phase"] = "INSTALLED_FINAL"
        self.assert_refused("phase of session0 changed")

    def test_fence_rise_outside_reopened_refuses(self):
        for value in [self.baseline, self.retained]:
            self.domains(value)[0]["phase"] = "LIVE"
        self.assert_refused("fence of session0 changed outside REOPENED")

    def test_recall_missing_from_history_refuses(self):
        self.recalls(self.retained)["total"] += 1
        self.assert_refused("recall history does not hold every recall")

    def test_unfinished_or_fenced_recall_refuses(self):
        for change in [{"outcome": "ABANDONED"}, {"outcome": "OPEN"},
                       {"fenced": [{"session": "session0"}]}]:
            with self.subTest(change=change):
                self.retained = r27_observed("retained", 2, 2)
                self.recalls(self.retained)["recalls"][-1].update(change)
                self.assert_refused("did not complete unfenced")

    def test_recall_open_at_baseline_refuses(self):
        self.recalls(self.baseline)["recalls"][-1]["outcome"] = "OPEN"
        self.assert_refused("recall in flight at baseline")

    def test_missing_recall_history_refuses(self):
        del self.retained["evidence"]["controller"]["recalls"]
        self.assert_refused("recall history missing or malformed")


class LostReplyCorrelationTests(CorrelatorBase):
    def setUp(self):
        super().setUp()
        self.sequence = self.release_all()
        self.observations.update({
            "lost-reply-call": {"armed_domain": 0, "leaf": "zq3-test-lost-reply", "mkdir_errno": errno.EIO,
                                "retried": False},
            "lost-reply-reread": {"leaf": "zq3-test-lost-reply", "mkdir_retried": False, "domains": [
                {"index": 1, "present": True, "lstat_errno": 0, "type": "dir", "listing_errno": 0,
                 "listing_matches": 1},
                {"index": 0, "present": True, "lstat_errno": errno.EHOSTDOWN, "type": None,
                 "listing_errno": errno.EHOSTDOWN, "listing_matches": None}]}})

    def steps(self, names=("lost-reply-call", "lost-reply-reread")):
        for name in names:
            self.assertEqual(quiet(controller.lifecycle, self.output, self.hash, name), 0)

    def record(self, before=None, arm=None, after=None):
        s = self.sequence
        return correlate.lost_reply_record(
            str(self.output), self.hash, self.entry(before or observed(s + 1, 11)),
            self.entry(arm or armed(s + 2, 11)),
            self.entry(after or observed(s + 3, 12, lost_reply={**armed(0, 11)["lost_reply"],
                                                               "exposure": fired()})))

    def test_committed_dropped_reply_visible_through_unarmed_domain(self):
        self.steps()
        record = self.record()
        self.assertEqual(record["classification"], "dropped-reply-effect-committed-and-visible")
        self.assertTrue(record["committed_since_arm"])
        self.assertFalse(record["acceptance"])
        self.assertEqual(record["exposure"]["outcome"], "UNCERTAIN")
        self.assertEqual(record["guest"]["call"]["observation"]["mkdir_errno"], errno.EIO)
        path, sha = self.write(record, "lost-reply.json")
        self.assertEqual(controller.digest(Path(path).read_bytes()), sha)
        # A runtime without the d44 filter records neither field.
        self.assertEqual((record["armed_intent"], record["dropped_opcode"]), (None, None))

    def mkdir_fixture(self, **changes):
        """Post-CALL OBSERVE of an ARM with the d44 MKDIR intent filter."""
        post = armed(0, 11, intent="MKDIR")["lost_reply"]
        exposure = fired(**{"intent": "MKDIR", "dropped_opcode": "MKDIR", **changes})
        return observed(self.sequence + 3, 12, lost_reply={**post, "exposure": exposure})

    def test_mkdir_filtered_drop_is_the_committed_mutation(self):
        # Expected T9 shape with the d44 runtime: the MKDIR reply itself is
        # dropped after its effect committed; m1 sees the leaf, m0 is blocked.
        self.steps()
        record = self.record(arm=armed(self.sequence + 2, 11, intent="MKDIR"), after=self.mkdir_fixture())
        self.assertEqual(record["classification"], "dropped-reply-effect-committed-and-visible")
        self.assertEqual((record["armed_intent"], record["dropped_opcode"]), ("MKDIR", "MKDIR"))

    def test_mkdir_filter_mismatch_or_unknown_intent_refuses(self):
        self.steps()
        s = self.sequence
        unfiltered = observed(s + 3, 12, lost_reply={**armed(0, 11)["lost_reply"],
                                                     "exposure": fired(intent="MKDIR")})
        for message, kwargs in [
                ("armed MKDIR filter", {"arm": armed(s + 2, 11, intent="MKDIR"),
                                        "after": self.mkdir_fixture(dropped_opcode="GETATTR")}),
                ("unfiltered fixture names a filter", {"after": unfiltered}),
                ("unfired CALL fixture on m0", {"arm": armed(s + 2, 11, intent="GETATTR")})]:
            with self.subTest(message=message), self.assertRaisesRegex(correlate.Refused, message):
                self.record(**kwargs)

    def reread(self, m1, m0):
        """Re-read rows as the guest emits them: m1 (unarmed) first, then m0.

        Each row is (lstat_errno, listing_errno, listing_matches) or None (unmounted).
        """
        rows = []
        for index, row in [(1, m1), (0, m0)]:
            rows.append({"index": index, "present": False} if row is None else
                        {"index": index, "present": True, "type": None, "lstat_errno": row[0],
                         "listing_errno": row[1], "listing_matches": row[2]})
        self.observations["lost-reply-reread"]["domains"] = rows

    def unchanged_fired(self):
        return observed(self.sequence + 3, 11, lost_reply={**armed(0, 11)["lost_reply"], "exposure": fired()})

    def test_realistic_blocked_m0_is_dropped_before_mutation(self):
        # Expected T9 shape: a GETATTR/LOOKUP reply dropped, m0's session
        # blocked, nothing committed, m1 answers ENOENT.
        self.reread((errno.ENOENT, 0, 0), (errno.EHOSTDOWN, errno.EHOSTDOWN, None))
        self.steps()
        record = self.record(after=self.unchanged_fired())
        self.assertEqual(record["classification"], "dropped-before-mutation")
        self.assertEqual({key: record["effect_seen"][key] for key in
                          ["armed_domain_blocked", "armed_domain_errno", "decided_by_domain"]},
                         {"armed_domain_blocked": True, "armed_domain_errno": errno.EHOSTDOWN,
                          "decided_by_domain": 1})

    def r36_shape(self, mkdir_errno=errno.EPROTO, m0=(errno.EACCES, errno.EACCES, None)):
        """zq3-r36 T9 (R36-2): MKDIR-filtered drop, mkdir EPROTO, m1 sees the
        leaf, m0's re-read refused with EACCES by its blocked guest session."""
        self.observations["lost-reply-call"]["mkdir_errno"] = mkdir_errno
        self.reread((0, 0, 1), m0)
        self.observations["lost-reply-reread"]["domains"][0]["type"] = "dir"
        self.steps()
        return self.record(arm=armed(self.sequence + 2, 11, intent="MKDIR"), after=self.mkdir_fixture())

    def test_r36_eacces_on_blocked_m0_is_armed_domain_blocked(self):
        record = self.r36_shape()
        self.assertEqual(record["classification"], "dropped-reply-effect-committed-and-visible")
        self.assertEqual({key: record["effect_seen"][key] for key in
                          ["armed_domain_blocked", "armed_domain_errno", "decided_by_domain"]},
                         {"armed_domain_blocked": True, "armed_domain_errno": errno.EACCES,
                          "decided_by_domain": 1})
        self.assertEqual(record["errno_findings"], [])

    def test_ehostdown_on_blocked_m0_is_still_expected(self):
        record = self.r36_shape(m0=(errno.EHOSTDOWN, errno.EHOSTDOWN, None))
        self.assertTrue(record["effect_seen"]["armed_domain_blocked"])
        self.assertEqual(record["errno_findings"], [])

    def test_unexpected_errnos_are_findings(self):
        # Fail closed: an errno outside the guest's blocked-session set is
        # neither read as a block nor passed silently.
        for name, kwargs, blocked, finding in [
                ("m0 lstat EIO", {"m0": (errno.EIO, errno.EACCES, None)}, False, "lstat_errno 5"),
                ("m0 listing EIO", {"m0": (errno.EACCES, errno.EIO, None)}, True, "listing_errno 5"),
                ("call EHOSTDOWN", {"mkdir_errno": errno.EHOSTDOWN}, True, "mkdir_errno 112"),
                ("call succeeded", {"mkdir_errno": 0}, True, "mkdir_errno 0")]:
            with self.subTest(name=name):
                self.setUp()
                record = self.r36_shape(**kwargs)
                self.assertEqual(record["effect_seen"]["armed_domain_blocked"], blocked)
                self.assertEqual(len(record["errno_findings"]), 1)
                self.assertIn(finding, record["errno_findings"][0])

    def test_unmounted_m1_with_blocked_m0_is_undetermined(self):
        self.reread(None, (errno.EHOSTDOWN, errno.EHOSTDOWN, None))
        self.steps()
        record = self.record(after=self.unchanged_fired())
        self.assertEqual(record["classification"], "effect-undetermined")
        self.assertIsNone(record["effect_seen"]["decided_by_domain"])

    def test_unmounted_m1_with_answering_m0_decides_from_m0(self):
        self.reread(None, (errno.ENOENT, 0, 0))
        self.steps()
        record = self.record(after=self.unchanged_fired())
        self.assertEqual((record["classification"], record["effect_seen"]["decided_by_domain"]),
                         ("dropped-before-mutation", 0))

    def test_contradicting_shapes_are_inconsistent(self):
        # The source advanced, yet the unarmed m1 does not see the leaf.
        self.reread((errno.ENOENT, 0, 0), (errno.EHOSTDOWN, errno.EHOSTDOWN, None))
        self.steps()
        self.assertEqual(self.record()["classification"], "inconsistent")

    def test_fixture_not_fired_is_an_observation(self):
        self.steps()
        idle = observed(self.sequence + 3, 11, lost_reply=armed(0, 11)["lost_reply"])
        record = self.record(after=idle)
        self.assertEqual(record["classification"], "fixture-not-fired")
        self.assertIsNone(record["exposure"])

    def test_binding_negatives_refuse(self):
        self.steps()
        s = self.sequence
        post = armed(0, 11)["lost_reply"]
        for message, kwargs in [
                ("stale cut/epoch", {"arm": armed(s + 2, 11, cut="cut-0")}),
                ("unfired CALL fixture on m0", {"arm": armed(s + 2, 11, session="session1")}),
                ("follow the pre-arm", {"arm": armed(s + 1, 11)}),
                ("already armed", {"before": observed(s + 1, 11, lost_reply=post)}),
                ("does not carry the armed fixture",
                 {"after": observed(s + 3, 12, lost_reply={**post, "fixture": "other", "exposure": fired()})}),
                ("stale or rotated cut/epoch",
                 {"after": observed(s + 3, 12, cut="cut-2", lost_reply={**post, "exposure": fired()})}),
                ("above the armed high-water",
                 {"after": observed(s + 3, 12, lost_reply={**post, "exposure": fired(cell=40)})}),
                ("above the armed high-water",
                 {"after": observed(s + 3, 12, lost_reply={**post, "exposure": fired(outcome="OK")})}),
                ("must follow the ARM",
                 {"arm": armed(s + 5, 11),
                  "after": observed(s + 3, 12, lost_reply={**post, "exposure": fired()})})]:
            with self.subTest(message=message), self.assertRaisesRegex(correlate.Refused, message):
                self.record(**kwargs)

    def test_missing_reread_step_refuses(self):
        self.steps(["lost-reply-call"])
        with self.assertRaisesRegex(correlate.Refused, "lost-reply-reread"):
            self.record()


class K04CorrelationTests(CorrelatorBase):
    def setUp(self):
        super().setUp()
        self.release_all()
        prefix = self.root / "staging"
        (prefix / "test").mkdir(parents=True)
        self.mountpoint = prefix / "test" / "fuse"
        self.mountpoint.mkdir()
        for target, name in [(host_snapshot, "PREFIX"), (correlate, "STAGING_PREFIX")]:
            patcher = mock.patch.object(target, name, str(prefix) + "/")
            patcher.start()
            self.addCleanup(patcher.stop)
        refused = [{"operation": name, "errno": errno.ENOTCONN}
                   for name in ["lstat-root-after-loss", "listdir-after-loss", "create-after-loss"]]
        self.observations["after-loss"] = {"domain": 1, "marker": "zq3-test-after-loss",
                                           "attempts": refused, "io_refused": True}

    def snapshot(self, label, run_id="test", path=None, dead=False, **changes):
        target = str(path or self.mountpoint)
        real_lstat = os.lstat

        def lstat(name, *args, **kwargs):
            if dead and name == target:
                raise OSError(errno.ENOTCONN, "dead FUSE mount")
            return real_lstat(name, *args, **kwargs)

        with mock.patch.object(host_snapshot.os, "lstat", side_effect=lstat):
            value = host_snapshot.snapshot("test", target, label)
        value["run_id"] = run_id  # A snapshot of another run, relabelled after the fact.
        value.update(changes)
        return self.reply(value)

    def triple(self, dead=False):
        """baseline (raw, before runtime start), then before/after around the probe."""
        return {"baseline": self.snapshot("baseline"), "before": self.snapshot("before", dead=dead),
                "after": self.snapshot("after", dead=dead)}

    def run_steps(self, *names):
        for name in names:
            self.assertEqual(quiet(controller.lifecycle, self.output, self.hash, name), 0)

    def blocks(self, text=NO_BLOCK):
        """The guest's dmesg block capture, taken after the after-loss step, pinned."""
        return self.reply(None, raw=text.encode())

    def k04(self, snapshots, blocks=None):
        self.run_steps("after-loss")
        return correlate.k04_record(str(self.output), self.hash, snapshots, blocks)

    def test_dead_mount_records_refusal_reaching_host(self):
        record = self.k04(self.triple(dead=True), self.blocks())
        self.assertTrue(record["k04_refusal_observed"])
        self.assertEqual(record["probe"], {"domain": 1, "session": "session1", "block_lines": [],
                                           "blocked_evidence": [], "blocked_errno_attempts": [],
                                           "validity": "valid", "probe_reached_host": True})
        self.assertFalse(record["checks"]["raw_directory_reachable"])
        self.assertFalse(record["acceptance"])

    def test_without_a_guest_block_capture_the_probe_is_unproven(self):
        # w25: no signal besides the errnos shows m1 was not blocked locally.
        record = self.k04(self.triple(dead=True))
        self.assertIs(record["k04_refusal_observed"], False)
        self.assertEqual((record["probe"]["validity"], record["probe"]["probe_reached_host"],
                          record["probe"]["block_lines"]), ("unproven", None, None))

    def r36_shape(self, m1_lstat=0):
        """zq3-r36's T9-T11: m0 blocked by T9, m1 answered the re-read and the
        quiesce, then the FENCED RESTART blocked m1 too and the after-loss
        lstat/listdir/create all failed EACCES (the blocked session's capture
        refusal)."""
        self.observations.update({
            "lost-reply-call": {"armed_domain": 0, "leaf": "zq3-test-lost-reply",
                                "mkdir_errno": errno.EPROTO, "retried": False},
            "lost-reply-reread": {"leaf": "zq3-test-lost-reply", "mkdir_retried": False, "domains": [
                {"index": 1, "present": True, "lstat_errno": m1_lstat, "type": "dir", "listing_errno": 0,
                 "listing_matches": 1},
                {"index": 0, "present": True, "lstat_errno": errno.EACCES, "type": None,
                 "listing_errno": errno.EACCES, "listing_matches": None}]},
            "quiesce": {"domains": [{"index": 0, "open_errno": errno.EACCES, "syncfs_errno": None},
                                    {"index": 1, "open_errno": 0, "syncfs_errno": 0}],
                        "drop_caches_errno": [0, 0], "settle_seconds": 2}})
        for attempt in self.observations["after-loss"]["attempts"]:
            attempt["errno"] = errno.EACCES
        self.run_steps("lost-reply-call", "lost-reply-reread", "quiesce")

    def test_r36_shape_data_probe_is_vacuous_but_m1s_exchange_reached_the_host(self):
        # 035: the after-loss lstat/listdir/create were m1's local refusals
        # (vacuous), but m1's own VIEW_WAIT was answered exporter ERROR 5 by
        # the exporter's opcode-independent endpoint check: that exchange
        # reached the host after the loss, so K04 holds on the host side.
        self.r36_shape()
        record = self.k04(self.triple(dead=True), self.blocks(R36_BLOCKS))
        self.assertIs(record["k04_refusal_observed"], True)
        self.assertEqual(record["k04_basis"], "host-exchange")
        self.assertEqual(record["host_exchange"], {
            "validity": "valid", "operation": "VIEW_WAIT", "reached_exporter": True,
            "line": R36_BLOCKS.splitlines()[2]})
        self.assertTrue(record["checks"]["guest_io_refused"])
        probe = record["probe"]
        self.assertEqual((probe["validity"], probe["probe_reached_host"], probe["blocked_evidence"]),
                         ("vacuous", False, ["guest block line"]))
        self.assertEqual(probe["blocked_errno_attempts"],
                         ["lstat-root-after-loss", "listdir-after-loss", "create-after-loss"])
        self.assertEqual(len(probe["block_lines"]), 2)
        self.assertTrue(all("session session1 " in line for line in probe["block_lines"]))

    def test_r36_shape_host_exchange_negatives_fail_closed(self):
        # Anything but exactly one m1 "uncertain control result ... (-112),
        # exporter ERROR 5" block line, with every m1 line on ERROR 5, is not
        # proof that an m1 exchange reached the exporter after the loss.
        m0 = "".join(line + "\n" for line in R36_BLOCKS.splitlines() if "session0" in line)
        m1 = [line for line in R36_BLOCKS.splitlines() if "session1" in line]
        cases = {
            "R28-5's ERROR 2": m0 + "".join(line.replace("ERROR 5", "ERROR 2") + "\n" for line in m1),
            "-71, not -112": m0 + m1[0].replace("(-112)", "(-71)") + "\n" + m1[1] + "\n",
            "worker stop line alone": m0 + m1[1] + "\n",
            "another block reason": m0 + m1[0].replace("uncertain control result", "QUERY timeout") + "\n",
            "worker line on ERROR 1": m0 + m1[0] + "\n" + m1[1].replace("ERROR 5", "ERROR 1") + "\n",
            "two m1 blocked-by lines": m0 + m1[0] + "\n" + m1[0].replace("VIEW_WAIT", "CALL") + "\n",
            "an m1 recall-timeout line": m0 + "".join(line + "\n" for line in m1) +
            "[ 1752.000000] 9p-hfs: session session1 MKDIR committed but its initial attributes timed out "
            "behind a recall (-ETIMEDOUT); result retained unadopted, retirement floor pinned\n"}
        self.r36_shape()
        self.run_steps("after-loss")
        for label, text in cases.items():
            with self.subTest(label):
                record = correlate.k04_record(str(self.output), self.hash, self.triple(dead=True),
                                              self.blocks(text))
                self.assertIs(record["k04_refusal_observed"], False)
                self.assertIsNone(record["k04_basis"])
                self.assertEqual((record["host_exchange"]["validity"],
                                  record["host_exchange"]["reached_exporter"]), ("other", False))

    def test_host_exchange_after_a_pre_loss_m1_block_is_vacuous(self):
        # m1 already refused in the T9 re-read: its block line may predate the loss.
        self.r36_shape(m1_lstat=errno.EACCES)
        record = self.k04(self.triple(dead=True), self.blocks(R36_BLOCKS))
        self.assertIs(record["k04_refusal_observed"], False)
        self.assertEqual((record["host_exchange"]["validity"], record["k04_basis"]), ("vacuous", None))

    def test_host_exchange_never_waives_a_raw_directory_change(self):
        # The stray name lands between baseline and before, so only
        # raw_directory_unchanged fails (nothing changes across the attempt).
        self.r36_shape()
        baseline = self.snapshot("baseline")
        (self.mountpoint / "stray").write_text("")
        record = self.k04({"baseline": baseline, "before": self.snapshot("before"),
                           "after": self.snapshot("after")}, self.blocks(R36_BLOCKS))
        self.assertEqual(record["host_exchange"]["validity"], "valid")
        self.assertEqual({key for key, value in record["checks"].items() if value is False},
                         {"raw_directory_unchanged"})
        self.assertIs(record["k04_refusal_observed"], False)

    def test_r36_shape_without_a_block_capture_is_unproven_never_a_pass(self):
        # zq3-r36 as recorded: correlate.py had no block capture, saw [] and said "not vacuous".
        self.r36_shape()
        record = self.k04(self.triple(dead=True))
        self.assertIs(record["k04_refusal_observed"], False)
        self.assertEqual((record["probe"]["validity"], record["probe"]["probe_reached_host"],
                          record["probe"]["blocked_evidence"]), ("unproven", None, []))
        self.assertEqual((record["host_exchange"]["validity"], record["k04_basis"]), ("unproven", None))

    def test_eacces_with_a_capture_showing_m1_unblocked_counts_as_the_host(self):
        # Only m0's T9 lines: m1 was not blocked, so its EACCES came from the host.
        self.r36_shape()
        m0_only = "".join(line + "\n" for line in R36_BLOCKS.splitlines() if "session0" in line)
        record = self.k04(self.triple(dead=True), self.blocks(m0_only))
        self.assertTrue(record["k04_refusal_observed"])
        self.assertEqual((record["probe"]["validity"], record["probe"]["block_lines"]), ("valid", []))
        self.assertEqual((record["k04_basis"], record["host_exchange"]["validity"]), ("data-probe", "absent"))

    def test_m1_eacces_in_the_reread_is_blocked_evidence(self):
        self.r36_shape(m1_lstat=errno.EACCES)
        record = self.k04(self.triple(dead=True), self.blocks())
        self.assertEqual((record["probe"]["validity"], record["probe"]["blocked_evidence"]),
                         ("vacuous", ["lost-reply-reread"]))

    def test_cli_passes_the_pinned_guest_block_capture(self):
        self.run_steps("after-loss")
        argv = ["k04", "--output", str(self.output), "--sha256", self.hash, "--record", str(self.root / "t11.json")]
        for label, (path, sha) in self.triple(dead=True).items():
            argv += ["--" + label, path, "--" + label + "-sha256", sha]
        path, sha = self.blocks()
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(correlate.main(argv + ["--guest-blocks", path, "--guest-blocks-sha256", sha]), 0)
        record = json.loads((self.root / "t11.json").read_bytes())
        self.assertEqual((record["k04_refusal_observed"], record["guest_blocks"]["sha256"]), (True, sha))

    def test_malformed_guest_block_capture_refuses(self):
        self.run_steps("after-loss")
        for text in ["", "no-hfs-block\nextra\n", "Traceback (most recent call last):\n",
                     "no-hfs-block\n[ 1.0] 9p-hfs: session session1 blocked by x\n"]:
            with self.subTest(text=text), self.assertRaisesRegex(correlate.Refused, "guest block capture"):
                correlate.k04_record(str(self.output), self.hash, self.triple(dead=True), self.blocks(text))
        with self.assertRaisesRegex(correlate.Refused, "pinned input changed"):
            correlate.k04_record(str(self.output), self.hash, self.triple(dead=True),
                                 (self.blocks()[0], "0" * 64))

    def test_locally_blocked_probe_domain_is_vacuous(self):
        # m1 already refused by the guest itself: its refusals never reached the host.
        blocked = {"index": 1, "present": True, "lstat_errno": errno.EHOSTDOWN, "type": None,
                   "listing_errno": errno.EHOSTDOWN, "listing_matches": None}
        self.observations.update({
            "lost-reply-call": {"armed_domain": 0, "leaf": "zq3-test-lost-reply",
                                "mkdir_errno": errno.EIO, "retried": False},
            "lost-reply-reread": {"leaf": "zq3-test-lost-reply", "mkdir_retried": False,
                                  "domains": [blocked, {**blocked, "index": 0}]},
            "quiesce": {"domains": [{"index": 0, "open_errno": errno.EHOSTDOWN, "syncfs_errno": None},
                                    {"index": 1, "open_errno": errno.EHOSTDOWN, "syncfs_errno": None}],
                        "drop_caches_errno": [0, 0], "settle_seconds": 2}})
        self.observations["after-loss"]["attempts"][0]["errno"] = errno.EHOSTDOWN
        self.run_steps("lost-reply-call", "lost-reply-reread", "quiesce")
        record = self.k04(self.triple(dead=True), self.blocks())
        self.assertFalse(record["k04_refusal_observed"])
        self.assertTrue(record["checks"]["guest_io_refused"])
        self.assertEqual(record["probe"]["blocked_evidence"], ["lost-reply-reread", "quiesce"])
        self.assertEqual(record["probe"]["blocked_errno_attempts"], ["lstat-root-after-loss"])
        self.assertEqual(record["probe"]["validity"], "vacuous")

    def test_blocked_m0_alone_does_not_invalidate_the_m1_probe(self):
        self.observations["quiesce"] = {
            "domains": [{"index": 0, "open_errno": errno.EHOSTDOWN, "syncfs_errno": None},
                        {"index": 1, "open_errno": 0, "syncfs_errno": 0}],
            "drop_caches_errno": [0, 0], "settle_seconds": 2}
        self.run_steps("quiesce")
        self.assertTrue(self.k04(self.triple(dead=True), self.blocks())["probe"]["probe_reached_host"])

    def test_raw_directory_with_guest_marker_is_recorded_as_not_holding(self):
        baseline = self.snapshot("baseline")
        before = self.snapshot("before")
        (self.mountpoint / "zq3-test-after-loss").write_text("")
        self.observations["after-loss"]["attempts"][2]["errno"] = 0
        record = self.k04({"baseline": baseline, "before": before, "after": self.snapshot("after")})
        self.assertFalse(record["k04_refusal_observed"])
        self.assertEqual({key: record["checks"][key] for key in
                          ["guest_io_refused", "marker_absent", "raw_directory_reachable",
                           "raw_directory_unchanged"]},
                         {"guest_io_refused": False, "marker_absent": False,
                          "raw_directory_reachable": True, "raw_directory_unchanged": False})

    def test_unchanged_raw_directory_holds_against_baseline(self):
        record = self.k04(self.triple(), self.blocks())
        self.assertTrue(record["k04_refusal_observed"])
        self.assertTrue(record["checks"]["raw_directory_reachable"])

    def test_snapshot_binding_negatives_refuse(self):
        other = self.mountpoint.parent / "other"
        other.mkdir()
        self.run_steps("after-loss")
        good = self.triple()
        for message, snapshots in [
                ("version/run/label", {**good, "before": self.snapshot("after")}),
                ("version/run/label", {**good, "before": self.snapshot("before", run_id="other")}),
                ("different paths", {**good, "before": self.snapshot("before", path=other)}),
                ("pinned input changed", {**good, "before": (good["before"][0], "0" * 64)}),
                ("raw pre-run directory", {**good, "baseline": self.snapshot(
                    "baseline", dead=True, taken_utc="2000-01-01T00:00:00+00:00")}),
                ("needs baseline, before and after", {"before": good["before"], "after": good["after"]}),
                ("out of order", {**good, "before": self.snapshot(
                    "before", taken_utc="2999-01-01T00:00:00+00:00")}),
                ("time malformed", {**good, "after": self.snapshot("after", taken_utc="yesterday")})]:
            with self.subTest(message=message), self.assertRaisesRegex(correlate.Refused, message):
                correlate.k04_record(str(self.output), self.hash, snapshots)
        with mock.patch.object(correlate, "STAGING_PREFIX", "/var/tmp/hfs-validation-xz3/"):
            with self.assertRaisesRegex(correlate.Refused, "path outside"):
                correlate.k04_record(str(self.output), self.hash, good)

    def test_missing_after_loss_step_or_malformed_observation_refuses(self):
        with self.assertRaisesRegex(correlate.Refused, "after-loss"):
            correlate.k04_record(str(self.output), self.hash, self.triple())
        self.observations["after-loss"]["domain"] = 0  # A probe of the blocked m0.
        with self.assertRaisesRegex(correlate.Refused, "observation malformed"):
            self.k04(self.triple())

    def test_staging_prefix_matches_host_snapshot(self):
        self.assertEqual(module("correlate").STAGING_PREFIX, module("host_snapshot").PREFIX)


class CommandTests(CorrelatorBase):
    def command(self, operation, observe, last=None, control="/var/tmp/hfs/owner/control.sock", extra=()):
        path, sha = self.reply(observe)
        argv = ["command", "--output", str(self.output), "--sha256", self.hash, "--operation", operation,
                "--runtime-binary", "/var/tmp/hfs-validation-xz3/test/bin/hfs-controlled-runtime",
                "--control", control, "--observe", path, "--observe-sha256", sha, *extra]
        if last is not None:
            last_path, last_sha = self.reply(last)
            argv += ["--last", last_path, "--last-sha256", last_sha]
        return correlate.client_command(correlate.arguments(argv))

    def test_arm_argv_binds_current_cut_epoch_and_m0_session(self):
        sequence = self.release_all()
        result = self.command("arm-lost-reply", observed(sequence + 1, 11))
        self.assertEqual(result["argv"][1:], [
            "--control", "/var/tmp/hfs/owner/control.sock", "--operation", "arm-lost-reply",
            "--runtime", "runtime-1", "--sequence", str(sequence + 2), "--cut", "cut-1", "--epoch", "1",
            "--session", "session0", "--lost-operation", "CALL"])
        self.assertFalse(result["execution_authorized"])
        self.assertIsNone(result["lost_intent"])

    def test_arm_argv_with_mkdir_intent_filter(self):
        sequence = self.release_all()
        result = self.command("arm-lost-reply", observed(sequence + 1, 11), extra=["--lost-intent", "MKDIR"])
        self.assertEqual(result["argv"][-4:], ["--lost-operation", "CALL", "--lost-intent", "MKDIR"])
        self.assertEqual(result["lost_intent"], "MKDIR")
        with self.assertRaisesRegex(correlate.Refused, "arm-lost-reply only"):
            self.command("observe", observed(sequence + 1, 11), extra=["--lost-intent", "MKDIR"])
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            self.command("arm-lost-reply", observed(sequence + 1, 11), extra=["--lost-intent", "GETATTR"])

    def test_arm_refuses_before_batch_after_steps_or_when_armed(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        with self.assertRaisesRegex(correlate.Refused, "ARM only once"):
            self.command("arm-lost-reply", observed(3, 3))
        self.release_all_from_probe()
        with self.assertRaisesRegex(correlate.Refused, "ARM only once"):
            self.command("arm-lost-reply", observed(20, 11, lost_reply=armed(0, 11)["lost_reply"]))
        self.observations["after-loss"] = {"marker": "zq3-test-after-loss", "attempts": [], "io_refused": True}
        quiet(controller.lifecycle, self.output, self.hash, "after-loss")
        with self.assertRaisesRegex(correlate.Refused, "ARM only once"):
            self.command("arm-lost-reply", observed(21, 11))

    def release_all_from_probe(self):
        """Release the already probed first case and the remaining planned ones."""
        sequence = 0
        for index, case in enumerate(request["case"] for request in self.plan["requests"]):
            if index:
                quiet(controller.next_case, self.output, self.hash)
            base = 2 * index + 1
            record = self.correlate_case(case, observed(sequence + 1, base), observed(sequence + 2, base + 1))
            self.assertEqual(self.release(case, record), 0)
            sequence += 2

    def test_restart_requires_quiesce_step_and_observed_quiesce(self):
        sequence = self.release_all()
        with self.assertRaisesRegex(correlate.Refused, "directly after the guest quiesce"):
            self.command("restart", observed(sequence + 1, 11))
        self.observations["quiesce"] = {"domains": [], "drop_caches_errno": [0, 0], "settle_seconds": 2}
        quiet(controller.lifecycle, self.output, self.hash, "quiesce")
        for field, value in [("Leases", 1), ("Reservations", 2), ("Recall", True), ("Matches", False)]:
            busy = observed(sequence + 1, 11)
            busy["evidence"]["controller"]["ledger"][field] = value
            with self.subTest(field=field), self.assertRaisesRegex(correlate.Refused, "RESTART not issued"):
                self.command("restart", busy)
        # x35: the refusal prints the token-free lease summary (R38-3 shape:
        # m0 blocked with a Targeted DOMAIN READ and a PAGE lease).
        busy = observed(sequence + 1, 11)
        m0 = "00000000-0000-4000-8000-000000000000"
        busy["evidence"]["controller"]["ledger"].update({
            "Leases": 2, "LeaseKinds": {"DOMAIN": 1, "PAGE": 1}, "LeasesOmitted": 0,
            "LeaseRows": [{"Domain": m0, "Kind": "DOMAIN", "Mode": "READ", "Targeted": True, "Active": True},
                          {"Domain": m0, "Kind": "PAGE", "Mode": "READ", "Active": True}]})
        with self.assertRaises(correlate.Refused) as refused:
            self.command("restart", busy)
        self.assertIn('"Kind": "DOMAIN", "Mode": "READ", "Targeted": true', str(refused.exception))
        self.assertIn('"LeaseKinds": {"DOMAIN": 1, "PAGE": 1}', str(refused.exception))
        # An OBSERVE no later than the last one bound by a case correlation
        # cannot have been taken after the quiesce.
        with self.assertRaisesRegex(correlate.Refused, "predates an OBSERVE already bound"):
            self.command("restart", observed(sequence, 11))
        result = self.command("restart", observed(sequence + 1, 11))
        self.assertEqual(result["argv"][3:], ["--operation", "restart", "--runtime", "runtime-1",
                                              "--sequence", str(sequence + 2), "--cut", "cut-1", "--epoch", "1"])
        self.assertEqual(result["quiesce"]["Leases"], 0)
        self.assertEqual(result["quiesce"]["quiesce_completed_utc"], self.state()["lifecycle"][-1]["completed_utc"])

    def test_observe_uses_latest_sequence_and_unsafe_paths_refuse(self):
        sequence = self.release_all()
        result = self.command("observe", observed(sequence + 1, 11), last=armed(sequence + 2, 11))
        self.assertEqual(result["argv"][3:], ["--operation", "observe", "--runtime", "runtime-1",
                                              "--sequence", str(sequence + 3)])
        with self.assertRaisesRegex(correlate.Refused, "predates"):
            self.command("observe", observed(sequence + 3, 11), last=armed(sequence + 2, 11))
        with self.assertRaisesRegex(correlate.Refused, "safe ASCII path"):
            self.command("observe", observed(sequence + 1, 11), control="/var/tmp/$HOME/control.sock")
        with self.assertRaisesRegex(correlate.Refused, "OBSERVED reply"):
            self.command("observe", armed(sequence + 1, 11))


class DeferredCommandTests(CommandTests):
    """Every command test again on a plan declaring T5 deferred (z64, q64):
    the ARM precondition holds after the four planned releases."""
    DEFERRED = DEFER_T5

    def test_arm_after_four_planned_releases_repeats_the_deferral(self):
        sequence = self.release_all()
        self.assertEqual(sequence, 8)
        state = self.state()
        self.assertTrue(state["syscall_batch_success"])
        self.assertFalse(state["zq3_acceptance_complete"])
        result = self.command("arm-lost-reply", observed(sequence + 1, 11))
        self.assertEqual(result["argv"][3:5], ["--operation", "arm-lost-reply"])
        self.assertEqual((result["deferred"], result["acceptance"]), (DEFER_T5, False))

    def test_arm_refuses_with_a_planned_case_unreleased(self):
        quiet(controller.probe, self.path, self.hash, self.output)
        record = self.correlate_case("credentials", observed(1, 1), observed(2, 2))
        self.assertEqual(self.release("credentials", record), 0)
        with self.assertRaisesRegex(correlate.Refused, "ARM only once"):
            self.command("arm-lost-reply", observed(3, 3))


class DeferredLostReplyCorrelationTests(LostReplyCorrelationTests):
    """T9 records of a plan with T5 deferred carry the declaration."""
    DEFERRED = DEFER_T5

    def test_record_repeats_the_deferral(self):
        self.steps()
        record = self.record()
        self.assertEqual((record["deferred"], record["acceptance"]), (DEFER_T5, False))


class DeferredK04CorrelationTests(K04CorrelationTests):
    """T11 records of a plan with T5 deferred carry the declaration."""
    DEFERRED = DEFER_T5

    def test_record_repeats_the_deferral(self):
        record = self.k04(self.triple(dead=True), self.blocks())
        self.assertEqual((record["deferred"], record["acceptance"]), (DEFER_T5, False))


class LeaseSummaryTests(unittest.TestCase):
    """x35: the ledger's lease summary is re-filtered to fixed vocabulary."""

    def test_pre_x35_evidence_gives_empty_summary(self):
        self.assertEqual(correlate.lease_summary({"Leases": 2}),
                         {"LeaseKinds": {}, "LeaseRows": [], "LeasesOmitted": 0})

    def test_free_text_and_unknown_fields_never_pass(self):
        ledger = {"LeaseKinds": {"PAGE": 3, "token-x": 9, "OBJECT": "secret"}, "LeasesOmitted": 0,
                  "LeaseRows": [{"Domain": "/mnt/secret", "Kind": "token-x", "Mode": "secret",
                                 "Targeted": "yes", "Active": 1, "Token": "secret-token", "Path": "/mnt"},
                                "secret"]}
        summary = correlate.lease_summary(ledger)
        self.assertNotIn("secret", json.dumps(summary))
        self.assertNotIn("token", json.dumps(summary))
        self.assertEqual(summary["LeaseKinds"], {"OBJECT": None, "PAGE": 3})
        self.assertEqual(summary["LeaseRows"][0], {"Domain": "INVALID", "Kind": "OTHER", "Mode": "OTHER",
                                                   "Targeted": False, "Active": False})

    def test_rows_bounded(self):
        row = {"Domain": "00000000-0000-4000-8000-000000000000", "Kind": "PAGE", "Mode": "READ",
               "Targeted": False, "Active": True}
        summary = correlate.lease_summary({"LeaseRows": [row] * 20, "LeasesOmitted": 4})
        self.assertEqual(len(summary["LeaseRows"]), correlate.LEASE_ROWS)
        self.assertIsNone(summary["LeasesOmitted"])  # an over-long list is not trusted
        summary = correlate.lease_summary({"LeaseRows": [row], "LeasesOmitted": 4})
        self.assertEqual((summary["LeaseRows"], summary["LeasesOmitted"]), ([row], 4))


class HostSnapshotTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.prefix = Path(temporary.name) / "staging"
        (self.prefix / "test").mkdir(parents=True)
        patcher = mock.patch.object(host_snapshot, "PREFIX", str(self.prefix) + "/")
        patcher.start()
        self.addCleanup(patcher.stop)

    def test_paths_outside_the_run_staging_directory_refuse(self):
        base = str(self.prefix / "test")
        for run_id, path in [("test", base), ("test", base + "/../other"), ("test", "/etc"),
                             ("test", base + "/a b"), ("Test", base + "/fuse"), ("other", base + "/fuse")]:
            with self.subTest(path=path), self.assertRaises(host_snapshot.Refused):
                host_snapshot.snapshot(run_id, path, "before")

    def test_plain_directory_listing_is_bounded_and_symlinks_are_not_followed(self):
        directory = self.prefix / "test" / "fuse"
        directory.mkdir()
        for index in range(host_snapshot.LISTING_LIMIT + 1):
            (directory / ("n" + str(index))).write_text("")
        value = host_snapshot.snapshot("test", str(directory), "after")
        self.assertFalse(value["mountpoint"])
        self.assertTrue(value["listing"]["truncated"])
        self.assertEqual(len(value["listing"]["names"]), host_snapshot.LISTING_LIMIT)
        link = self.prefix / "test" / "link"
        link.symlink_to(directory)
        value = host_snapshot.snapshot("test", str(link), "after")
        self.assertEqual((value["target"]["type"], value["listing"]["errno"]), ("symlink", errno.ENOTDIR))

    def test_deadline_refuses_instead_of_recording_a_dead_mount(self):
        directory = self.prefix / "test" / "fuse"
        directory.mkdir()
        with mock.patch.object(host_snapshot.os, "lstat", side_effect=host_snapshot.deadline):
            with self.assertRaisesRegex(host_snapshot.Deadline, "uncertain"):
                host_snapshot.snapshot("test", str(directory), "after")
        with mock.patch.object(host_snapshot.os, "scandir", side_effect=host_snapshot.deadline):
            with self.assertRaises(host_snapshot.Deadline):
                host_snapshot.snapshot("test", str(directory), "after")
        with mock.patch.object(host_snapshot.os, "lstat", side_effect=OSError("no errno")):
            with self.assertRaisesRegex(OSError, "no errno"):
                host_snapshot.snapshot("test", str(directory), "after")

    def test_main_prints_canonical_snapshot(self):
        directory = self.prefix / "test" / "fuse"
        directory.mkdir()
        printed = io.StringIO()
        with contextlib.redirect_stdout(printed):
            self.assertEqual(host_snapshot.main(["--run-id", "test", "--path", str(directory),
                                                 "--label", "baseline"]), 0)
        value = json.loads(printed.getvalue())
        self.assertEqual((value["version"], value["listing"]["names"]), (correlate.SNAPSHOT_VERSION, []))


if __name__ == "__main__":
    unittest.main()

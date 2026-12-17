#!/usr/bin/env python3
"""Local tests of the x45 T5 fill guard (companion record).

The zq3 sequence after D45-1: a companion run (T1-T4 and T6-T11, T5
deferred, no diagnostic), then a T5 run on the same candidate that credits
T1-T4 through `resumed` and dispatches only T5. If the probe (guest.py),
controller.py's request limits, the fd_attr choice, the candidate or the
installed manifest changed between the two, the credit is void; the T5 plan
must then be refused at fill or `check`, before any window opens. Both runs
are the real controller state machine with test_preparation's guest-shaped
stand-in (test_resume.ResumeCase).
"""
import json
from pathlib import Path
import unittest
from unittest import mock

from test_lifecycle_steps import quiet
from test_preparation import controller, correlation_for, guest, module
from test_resume import NEXT, PLANNED, ResumeCase, run_mounts

fill = module("fill_plan")
T5 = "mapped-pressure"


class CompanionCase(ResumeCase):
    def setUp(self):
        super().setUp()
        # The companion run: T1-T4 released, T5 deferred, then T9-T11.
        self.earlier_run(PLANNED)
        for step in controller.STEPS:
            self.assertEqual(quiet(controller.lifecycle, self.prior_output, self.prior_hash, step), 0)
        self.dispatched.clear()

    def record(self, change=None, name="companion-record.json"):
        """The companion record as fill_plan.py writes it for the companion plan."""
        plan = json.loads((self.prior_output / "plan.json").read_bytes())
        record = fill.companion_record(plan, self.prior_hash)
        if change:
            change(record)
        path = self.root / name
        path.write_text(json.dumps(record, indent=1, sort_keys=True) + "\n")
        return path

    def t5_plan(self, record_change=None, plan_change=None, record_path=None, name="t5-plan.json"):
        """T1-T4 resumed from the companion, only T5 dispatched, the record pinned."""
        record_path = record_path or self.record(record_change)

        def t5(plan):
            plan.pop("deferred")
            plan["requests"] = [
                {"run_id": NEXT, "boot_id": "boot2", "provider_nonce": "provider2",
                 "manifest_sha256": plan["installed_manifest_sha256"], "mounts": run_mounts(NEXT),
                 "version": guest.VERSION, "case": T5, "seconds": 180}]
            plan.pop("session", None)
            plan["companion"] = {"path": str(record_path),
                                 "sha256": controller.digest(Path(record_path).read_bytes())}
            if plan_change:
                plan_change(plan)
        return self.resumed_plan(PLANNED, t5, name)

    def t5_refuses(self, text, record_change=None, plan_change=None, record_path=None):
        path, _, _ = self.t5_plan(record_change, plan_change, record_path)
        with self.assertRaisesRegex(controller.Refused, text):
            controller.plan_snapshot(str(path))


class CompanionSequenceTests(CompanionCase):
    def test_deferred_then_resumed_runs_t5_alone_and_unlocks_the_steps(self):
        """n45: T5 deferred in the companion and T1-T4 resumed in the T5 run fit together."""
        companion = self.state(self.prior_output)
        self.assertEqual(companion["cases_planned"], PLANNED)
        self.assertEqual(companion["deferred"][0]["case"], T5)
        self.assertTrue(companion["syscall_batch_success"])
        self.assertEqual([item["step"] for item in companion["lifecycle"]], controller.STEPS)
        path, plan, sha = self.t5_plan()
        report = self.check(path)
        self.assertEqual(report["cases_planned"], controller.CASES)
        self.assertEqual(report["deferred"], [])
        self.assertEqual([item["case"] for item in report["resumed"]], PLANNED)
        output = self.root / "t5-run"
        self.assertEqual(quiet(controller.probe, path, sha, output), 0)
        self.assertEqual([request["case"] for request in self.dispatched], [T5])
        state = self.state(output)
        self.assertFalse(state["syscall_batch_success"])
        with self.assertRaisesRegex(controller.Refused, "every planned"):
            controller.check_step_order(state, "lost-reply-call")
        correlation, digest = correlation_for(self.root, output, T5, run_id=NEXT)
        self.assertEqual(quiet(controller.release, output, sha, correlation, digest), 0)
        state = self.state(output)
        self.assertTrue(state["syscall_batch_success"])
        self.assertEqual([case["name"] for case in state["cases"]], [T5])
        self.assertEqual([item["run_id"] for item in state["resumed"]], ["test"] * 4)
        self.assertFalse(state["zq3_acceptance_complete"])
        # The record is staged with the run and rechecked on every reopen.
        self.assertEqual((output / "inputs" / controller.COMPANION_INPUT).read_bytes(),
                         Path(plan["companion"]["path"]).read_bytes())
        self.assertEqual(quiet(controller.lifecycle, output, sha, "lost-reply-call"), 0)

    def test_matching_record_passes_and_names_every_compared_field(self):
        path, plan, sha = self.t5_plan()
        controller.plan_snapshot(str(path), sha)
        record = json.loads(Path(plan["companion"]["path"]).read_text())
        self.assertEqual((record["run_id"], record["plan_sha256"], record["diagnostic"], record["fd_attr"]),
                         ("test", self.prior_hash, False, False))
        self.assertEqual(record["request_limits"], controller.request_limits())
        self.assertEqual(record["request_limits"]["REQUEST_SECONDS_MAX"], controller.REQUEST_SECONDS_MAX)
        self.assertEqual(record["request_limits"]["REQUEST_LIMIT"], controller.REQUEST_LIMIT)


class CompanionFieldTests(CompanionCase):
    """One refusal per compared field, each before any window (plan_snapshot)."""

    def test_changed_probe_refuses(self):
        """guest.py changed after the companion fill (s45): the plan's probe differs."""
        probe = self.root / "changed-guest.py"
        probe.write_text("print('s45 probe')\n")
        with mock.patch.object(controller, "GUEST", probe):
            self.t5_refuses("companion run's record in probe_sha256",
                            plan_change=lambda plan: plan.update(
                                probe_sha256=controller.digest(probe.read_bytes())))

    def test_changed_request_limit_refuses(self):
        with mock.patch.object(controller, "REQUEST_SECONDS_MAX", 300):
            self.t5_refuses(r"request_limits \(REQUEST_SECONDS_MAX\)")

    def test_added_t5_only_deadline_refuses(self):
        """A new limit constant (s45's T5-only deadline) is compared by name."""
        with mock.patch.object(controller, "T5_REQUEST_SECONDS_MAX", 420, create=True):
            self.t5_refuses(r"request_limits \(T5_REQUEST_SECONDS_MAX\)")

    def test_changed_fd_attr_choice_refuses(self):
        self.t5_refuses("companion run's record in fd_attr", record_change=lambda r: r.update(fd_attr=True))

    def test_fd_attr_in_the_t5_plan_only_refuses(self):
        def fd_attr(plan):
            plan["fd_attr"] = True
            for request in plan["requests"]:
                request["fd_attr"] = True
        self.t5_refuses("companion run's record in fd_attr", plan_change=fd_attr)

    def test_changed_candidate_refuses(self):
        self.t5_refuses("companion run's record in candidate_manifest_sha256",
                        record_change=lambda r: r.update(candidate_manifest_sha256="c" * 64))

    def test_changed_installed_manifest_refuses(self):
        def installed(plan):
            plan["installed_manifest_sha256"] = "c" * 64
            for request in plan["requests"]:
                request["manifest_sha256"] = "c" * 64
        self.t5_refuses("companion run's record in installed_manifest_sha256", plan_change=installed)


class CompanionRecordRefusalTests(CompanionCase):
    def test_missing_record_refuses(self):
        missing = self.root / "absent-record.json"
        path, _, _ = self.t5_plan(record_path=self.record())
        plan = json.loads(path.read_text())
        plan["companion"]["path"] = str(missing)
        path.write_text(json.dumps(plan))
        with self.assertRaisesRegex(controller.Refused, "companion record missing, unreadable or changed"):
            controller.plan_snapshot(str(path))

    def test_unreadable_or_changed_record_refuses(self):
        record = self.record()
        path, _, _ = self.t5_plan(record_path=record)
        record.write_text(record.read_text() + " ")
        with self.assertRaisesRegex(controller.Refused, "companion record missing, unreadable or changed"):
            controller.plan_snapshot(str(path))
        record.unlink()
        record.mkdir()
        with self.assertRaisesRegex(controller.Refused, "companion record missing, unreadable or changed"):
            controller.plan_snapshot(str(path))

    def test_t5_plan_without_a_record_refuses(self):
        self.t5_refuses("T5 run plan needs the companion run's record",
                        plan_change=lambda plan: plan.pop("companion"))

    def test_record_on_another_plan_refuses(self):
        record = self.record()
        companion = {"path": str(record), "sha256": controller.digest(record.read_bytes())}
        self.refuses("companion record only on a T5 run plan", ["credentials"],
                     lambda plan: plan.update(companion=companion))

    def test_diagnostic_record_refuses(self):
        self.t5_refuses("diagnostic run", record_change=lambda r: r.update(diagnostic=True))

    def test_record_of_another_run_refuses(self):
        self.t5_refuses("not credited from the companion run",
                        record_change=lambda r: r.update(plan_sha256="d" * 64))
        self.t5_refuses("not credited from the companion run",
                        record_change=lambda r: r.update(run_id="other"))

    def test_record_shape_is_closed(self):
        self.t5_refuses("closed input shape", record_change=lambda r: r.update(note="x"))
        self.t5_refuses("companion record version", record_change=lambda r: r.update(version="x/0"))

    def test_writer_refuses_a_plan_that_is_not_a_companion(self):
        plan = json.loads((self.prior_output / "plan.json").read_bytes())
        with self.assertRaisesRegex(fill.Refused, "diagnostic plan is never a companion"):
            fill.companion_record(dict(plan, diagnostic={"name": "mapped-dirty-16", "reason": "d45"}),
                                  self.prior_hash)
        with self.assertRaisesRegex(fill.Refused, "defers T5"):
            fill.companion_record({k: v for k, v in plan.items() if k != "deferred"}, self.prior_hash)
        with self.assertRaisesRegex(fill.Refused, "no resumed"):
            fill.companion_record(dict(plan, resumed=[]), self.prior_hash)


if __name__ == "__main__":
    unittest.main()

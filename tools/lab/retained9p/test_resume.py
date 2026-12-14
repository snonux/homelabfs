#!/usr/bin/env python3
"""Local tests of zq3 run resume (task z15, Direction item 2).

A later run of the same candidate may credit the leading planned cases that an
earlier run already released (`resumed` in the batch plan) and dispatch only
the remaining ones. No guest, SSH or runtime: both runs are the real
controller state machine with test_preparation's guest-shaped stand-in, so the
earlier run's plan.json and state.json have exactly the shape a real run
leaves behind.
"""
import contextlib
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

from test_lifecycle_steps import quiet, step_stdout
from test_preparation import DEFER_T5, batch_fixture, controller, correlation_for, guest, guest_stdout, module

correlate = module("correlate")
PLANNED = controller.CASES[:4]  # T5 stays deferred (q64) in every zq3 plan.
NEXT = "next"  # Run ID of the resuming run; the earlier run is "test".


def run_mounts(run_id):
    return [{"path": "/var/tmp/hfs-zq3-" + run_id + "/m" + str(i), "tag": "hfs" + str(i),
             "mount_id": i + 20, "session": "next-session" + str(i)} for i in range(2)]


def run_stdout(request):
    """guest_stdout with the leaf of the request's own run (the stand-in names run "test")."""
    leaf = "zq3-" + request["run_id"] + "-" + request["case"]
    events = [json.loads(line) for line in guest_stdout(request).splitlines()]
    for event in events:
        if "leaf" in event:
            event["leaf"] = leaf
        if "inventory" in event:
            event["inventory"]["leaf"] = leaf
            event["inventory_sha256"] = controller.digest(guest.canonical(event["inventory"]))
    return "".join(json.dumps(event) + "\n" for event in events)


class ResumeCase(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.prior = self.root / "prior"
        self.prior.mkdir()
        self.prior_path, self.prior_plan, probe = batch_fixture(self.prior, DEFER_T5)
        self.prior_hash = controller.digest(self.prior_path.read_bytes())
        self.prior_output = self.prior / "run"
        self.dispatched, self.fail_case = [], None
        for patcher in [mock.patch.object(controller, "GUEST", probe),
                        mock.patch.object(controller, "bounded_child", side_effect=self.fake_dispatch)]:
            patcher.start()
            self.addCleanup(patcher.stop)

    def fake_dispatch(self, argv, request, folder, seconds):
        self.dispatched.append(request)
        if request["version"] == guest.STEP_VERSION:
            text = step_stdout(request, {"fixture": request["step"]})
        elif request.get("case") == self.fail_case and request["version"] != guest.RELEASE_VERSION:
            # A failed case (zq3-r31's T2): a terminal without syscall success.
            text = json.dumps({"event": "terminal", "action": "case", "syscall_success": False,
                               "payload_retained": False, "payload_released": False,
                               "uncertain_children": [], "acceptance": False, "publication": None}) + "\n"
        else:
            text = run_stdout(request)
        (folder / "stdout.log").write_text(text)
        (folder / "stderr.log").write_text("")
        return {"returncode": 0}

    def earlier_run(self, released, fail=None):
        """The earlier run: `released` cases released in order, then `fail` failed."""
        cases = list(released) + ([fail] if fail else [])
        self.fail_case = fail
        for index, case in enumerate(cases):
            if index == 0:
                code = quiet(controller.probe, self.prior_path, self.prior_hash, self.prior_output)
            else:
                code = quiet(controller.next_case, self.prior_output, self.prior_hash)
            if case == fail:
                self.assertEqual(code, 1)
                break
            correlation, sha = correlation_for(self.prior, self.prior_output, case)
            self.assertEqual(quiet(controller.release, self.prior_output, self.prior_hash, correlation, sha), 0)
        self.fail_case = None
        self.dispatched.clear()

    def entry(self, case, output=None, plan_path=None, run_id="test"):
        output = output or self.prior_output
        plan_path = plan_path or output / "plan.json"
        state = output / "state.json"
        return {"case": case, "run_id": run_id,
                "plan": {"path": str(plan_path), "sha256": controller.digest(Path(plan_path).read_bytes())},
                "state": {"path": str(state), "sha256": controller.digest(state.read_bytes())}}

    def resumed_plan(self, cases, change=None, name="next-plan.json"):
        """The resuming run's plan: same candidate, new run ID and identity."""
        plan = json.loads(self.prior_path.read_text())
        plan["run_id"] = NEXT
        identity = {"run_id": NEXT, "boot_id": "boot2", "provider_nonce": "provider2",
                    "manifest_sha256": plan["installed_manifest_sha256"], "mounts": run_mounts(NEXT)}
        plan["requests"] = [{**identity, "version": guest.VERSION, "case": case, "seconds": 180}
                            for case in PLANNED if case not in cases]
        plan["resumed"] = [self.entry(case) for case in cases]
        if not plan["requests"]:
            plan["session"] = identity
        if change:
            change(plan)
        path = self.root / name
        path.write_text(json.dumps(plan, indent=2) + "\n")
        return path, plan, controller.digest(path.read_bytes())

    def refuses(self, text, cases, change=None):
        path, plan, _ = self.resumed_plan(cases, change)
        with self.assertRaisesRegex(controller.Refused, text):
            controller.plan_snapshot(str(path))

    def state(self, output):
        return json.loads((output / "state.json").read_bytes())

    def check(self, path):
        printed = io.StringIO()
        with mock.patch.object(sys, "argv", ["controller.py", "check", "--plan", str(path)]), \
                contextlib.redirect_stdout(printed):
            self.assertEqual(controller.main(), 0)
        return json.loads(printed.getvalue())


class ResumeRunTests(ResumeCase):
    def test_resume_at_t2_after_t1_released_and_t2_failed_in_the_earlier_run(self):
        """zq3-r31/r33's shape: T1 released, T2 failed; the next run starts at T2."""
        self.earlier_run(["credentials"], fail="sync")
        self.assertIn("error", self.state(self.prior_output))
        path, plan, sha = self.resumed_plan(["credentials"])
        output = self.root / "next-run"
        self.assertEqual(quiet(controller.probe, path, sha, output), 0)
        self.assertEqual([r["case"] for r in self.dispatched], ["sync"])
        for index, case in enumerate(PLANNED[1:]):
            if index:
                self.assertEqual(quiet(controller.next_case, output, sha), 0)
            correlation, digest = correlation_for(self.root, output, case, run_id=NEXT)
            self.assertEqual(quiet(controller.release, output, sha, correlation, digest), 0)
        state = self.state(output)
        self.assertEqual([case["name"] for case in state["cases"]], PLANNED[1:])
        self.assertTrue(state["syscall_batch_success"])
        self.assertFalse(state["zq3_acceptance_complete"])
        self.assertEqual(state["cases_planned"], PLANNED)
        prior = self.state(self.prior_output)
        released = prior["cases"][0]
        self.assertEqual(state["resumed"], [{
            "case": "credentials", "run_id": "test", "plan_sha256": self.prior_hash,
            "state_sha256": plan["resumed"][0]["state"]["sha256"],
            "correlation_sha256": released["correlation_sha256"],
            "release_stdout_sha256": released["release"]["stdout_sha256"]}])
        self.assertNotIn("credentials", [r.get("case") for r in self.dispatched])
        # The earlier run's plan and state are staged with the run's inputs.
        self.assertEqual((output / "inputs" / "resumed-credentials-state.json").read_bytes(),
                         (self.prior_output / "state.json").read_bytes())
        # Lifecycle steps (T9-T11) follow as after a full batch.
        for step in controller.STEPS:
            self.assertEqual(quiet(controller.lifecycle, output, sha, step), 0)
        self.assertEqual(self.dispatched[-1]["boot_id"], "boot2")

    def test_check_reports_which_run_released_each_case(self):
        self.earlier_run(["credentials", "sync"], fail="metadata")
        path, _, sha = self.resumed_plan(["credentials", "sync"])
        report = self.check(path)
        self.assertEqual(report["plan_sha256"], sha)
        self.assertEqual(report["cases_planned"], PLANNED)
        self.assertEqual([(item["case"], item["run_id"]) for item in report["resumed"]],
                         [("credentials", "test"), ("sync", "test")])
        self.assertFalse(report["acceptance"])

    def test_all_planned_cases_resumed_dispatches_no_case_and_unlocks_the_steps(self):
        """A stop at T6 costs no T1-T4 again: the next run starts after T4."""
        self.earlier_run(PLANNED)
        path, plan, sha = self.resumed_plan(PLANNED)
        self.assertEqual(plan["requests"], [])
        output = self.root / "next-run"
        self.assertEqual(quiet(controller.probe, path, sha, output), 0)
        self.assertEqual(self.dispatched, [])
        state = self.state(output)
        self.assertEqual(state["cases"], [])
        self.assertTrue(state["syscall_batch_success"])
        self.assertEqual([item["case"] for item in state["resumed"]], PLANNED)
        with self.assertRaisesRegex(controller.Refused, "remaining case"):
            controller.next_case(output, sha)
        self.assertEqual(quiet(controller.lifecycle, output, sha, "lost-reply-call"), 0)
        request = self.dispatched[-1]
        self.assertEqual((request["run_id"], request["boot_id"], request["mounts"]),
                         (NEXT, "boot2", run_mounts(NEXT)))
        self.assertEqual(correlate.plan_identity(plan)["sessions"], ["next-session0", "next-session1"])
        # T9/T11 records and the command output name the releasing run.
        self.assertEqual(correlate.resumed_of(plan)["resumed"],
                         [{"case": case, "run_id": "test"} for case in PLANNED])

    def test_chained_resume_names_the_run_that_released_each_case(self):
        """A run that resumed T1 and released T2 is the source for T2 only."""
        self.earlier_run(["credentials"], fail="sync")
        path, _, sha = self.resumed_plan(["credentials"])
        middle = self.root / "next-run"
        quiet(controller.probe, path, sha, middle)
        correlation, digest = correlation_for(self.root, middle, "sync", run_id=NEXT)
        self.assertEqual(quiet(controller.release, middle, sha, correlation, digest), 0)

        def third(plan):
            plan["run_id"] = "third"
            for request in plan["requests"]:
                request.update(run_id="third", mounts=run_mounts("third"))
            plan["resumed"][1] = self.entry("sync", middle, run_id=NEXT)
        path, plan, sha = self.resumed_plan(["credentials", "sync"], third, "third-plan.json")
        controller.plan_snapshot(str(path), sha)
        self.assertEqual([(item["case"], item["run_id"]) for item in self.check(path)["resumed"]],
                         [("credentials", "test"), ("sync", NEXT)])

        def wrong_source(plan):
            third(plan)
            plan["resumed"][0] = self.entry("credentials", middle, run_id=NEXT)
        self.refuses("did not dispatch credentials", ["credentials", "sync"], wrong_source)

    def test_plan_without_resumed_keeps_its_shape(self):
        state = controller.new_state("0" * 64, self.prior_plan)
        self.assertNotIn("resumed", state)
        self.assertNotIn("resumed", controller.deferral_record(self.prior_plan))
        self.assertNotIn("resumed", self.check(self.prior_path))
        self.assertEqual(correlate.resumed_of(self.prior_plan), {})


class ResumeRefusalTests(ResumeCase):
    def setUp(self):
        super().setUp()
        self.earlier_run(["credentials"], fail="sync")

    def test_case_not_released_in_the_earlier_run_refuses(self):
        self.refuses("sync was not released in run test", ["credentials", "sync"])

    def test_resumed_cases_must_be_a_leading_prefix(self):
        self.refuses("leading prefix", ["credentials"],
                     lambda plan: plan["resumed"].__setitem__(0, {**plan["resumed"][0], "case": "sync"}) or
                     plan["requests"].__setitem__(0, {**plan["requests"][0], "case": "credentials"}))

    def test_resumed_case_still_requested_refuses(self):
        self.refuses("exact ordered syscall cases|exact five-case", ["credentials"],
                     lambda plan: plan["requests"].insert(0, {**plan["requests"][0], "case": "credentials"}))

    def test_deferred_case_cannot_be_resumed(self):
        def resume_t5(plan):
            plan["resumed"].append({**plan["resumed"][0], "case": "mapped-pressure"})
        self.refuses("leading prefix", ["credentials"], resume_t5)

    def test_empty_or_duplicate_resumed_refuses(self):
        self.refuses("non-empty list", ["credentials"], lambda plan: plan.update(resumed=[]))
        self.refuses("leading prefix", ["credentials"],
                     lambda plan: plan["resumed"].append(dict(plan["resumed"][0])))

    def test_entry_shape_is_closed(self):
        self.refuses("closed input shape", ["credentials"],
                     lambda plan: plan["resumed"][0].update(note="x"))
        self.refuses("resumed run ID", ["credentials"],
                     lambda plan: plan["resumed"][0].update(run_id="Bad ID"))
        self.refuses("resumed run ID", ["credentials"],
                     lambda plan: plan["resumed"][0].update(run_id=NEXT))
        self.refuses("exact plan/state digest", ["credentials"],
                     lambda plan: plan["resumed"][0]["state"].update(sha256="x"))

    def test_another_candidate_probe_or_installed_manifest_refuses(self):
        self.refuses("same candidate", ["credentials"],
                     lambda plan: plan.update(installed_manifest_sha256="c" * 64) or
                     [request.update(manifest_sha256="c" * 64) for request in plan["requests"]])
        probe = self.root / "other-probe.py"
        probe.write_text("print('other probe')\n")
        with mock.patch.object(controller, "GUEST", probe):
            self.refuses("same candidate", ["credentials"],
                         lambda plan: plan.update(probe_sha256=controller.digest(probe.read_bytes())))

    def test_entry_run_id_must_match_the_earlier_plan(self):
        self.refuses("pinned plan is of run test", ["credentials"], lambda plan: plan["resumed"][0].update(run_id="other"))

    def test_state_of_another_plan_refuses(self):
        other = self.root / "other"
        other.mkdir()
        other_path, _, _ = batch_fixture(other, DEFER_T5)
        self.refuses("state is not of the pinned plan", ["credentials"],
                     lambda plan: plan["resumed"].__setitem__(0, self.entry("credentials", plan_path=other_path)))

    def test_changed_earlier_evidence_refuses_and_open_run_rechecks_it(self):
        path, _, sha = self.resumed_plan(["credentials"])
        output = self.root / "next-run"
        self.assertEqual(quiet(controller.probe, path, sha, output), 0)
        staged = output / "inputs" / "resumed-credentials-state.json"
        staged.chmod(0o600)
        staged.write_text("{}")
        with self.assertRaisesRegex(controller.Refused, "pinned input changed"):
            controller.next_case(output, sha)
        state = self.prior_output / "state.json"
        state.write_bytes(state.read_bytes() + b" ")
        with self.assertRaisesRegex(controller.Refused, "pinned input changed"):
            controller.plan_snapshot(str(path))

    def test_session_only_when_every_planned_case_is_resumed(self):
        identity = {key: value for key, value in self.resumed_plan(["credentials"])[1]["requests"][0].items()
                    if key not in {"version", "case", "seconds"}}
        self.refuses("session only", ["credentials"], lambda plan: plan.update(session=identity))
        self.refuses("exact five-case", ["credentials"],
                     lambda plan: plan.update(requests=[], resumed=[], session=identity) or plan.pop("resumed"))

    def test_all_resumed_needs_a_session(self):
        prior = self.state(self.prior_output)
        self.assertEqual(prior["cases"][0]["state"], "released")
        # Without resumed T2-T4 released, an empty request list cannot pass.
        self.refuses("sync was not released", PLANNED)


class FillTests(unittest.TestCase):
    def test_fill_batch_fills_the_session_of_an_all_resumed_template(self):
        fill = module("fill_plan")
        facts = {"run_id": NEXT, "manifest_sha256": "b" * 64, "boot_id": "boot2", "provider_nonce": "nonce2",
                 "mounts": [dict(mount, mount_id=40 + i) for i, mount in enumerate(run_mounts(NEXT))],
                 "fd_attr": False, "fd_attr_candidate": None}
        session = {"run_id": NEXT, "boot_id": fill.BOOT, "provider_nonce": fill.NONCE,
                   "manifest_sha256": fill.MANIFEST,
                   "mounts": [dict(mount, mount_id=fill.MOUNT_IDS[i]) for i, mount in enumerate(run_mounts(NEXT))]}
        template = {"run_id": NEXT, "installed_manifest_sha256": fill.MANIFEST, "requests": [],
                    "session": session, "resumed": [{"case": case} for case in PLANNED]}
        plan = fill.fill_batch(template, facts)
        self.assertEqual((plan["session"]["boot_id"], plan["session"]["provider_nonce"],
                          [m["mount_id"] for m in plan["session"]["mounts"]]), ("boot2", "nonce2", [40, 41]))
        with self.assertRaisesRegex(fill.Refused, "no requests"):
            fill.fill_batch({key: value for key, value in template.items() if key != "session"}, facts)


if __name__ == "__main__":
    unittest.main()

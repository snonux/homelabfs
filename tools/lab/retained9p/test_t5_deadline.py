#!/usr/bin/env python3
"""Local tests of the T5-only deadline (task s45).

T5 mapped-pressure never fit the 240 s request limit (docs/lab/T5-deadline.md).
Only a T5 CASE request may carry up to T5_REQUEST_SECONDS_MAX; every other
case, every release (T5's included), lifecycle step and the d45 diagnostic
keep 240 s, and the controller's plan cap must never cut a dispatch below its
guest deadline. No guest, SSH or runtime.
"""
import hashlib
import json
import unittest
from unittest import mock

from test_lifecycle_steps import MOUNTS, quiet, step_request
from test_preparation import correlation_for, guest
from test_resume import NEXT, PLANNED, ResumeCase, controller

T5 = "mapped-pressure"


def case_request(case=T5, seconds=None, version=None):
    return {"version": version or guest.VERSION, "run_id": "test", "boot_id": "boot",
            "provider_nonce": "provider", "manifest_sha256": hashlib.sha256(b"manifest").hexdigest(),
            "mounts": MOUNTS, "case": case,
            "seconds": guest.T5_REQUEST_SECONDS_MAX if seconds is None else seconds}


def release_request(case=T5, seconds=guest.REQUEST_SECONDS_MAX):
    return {**case_request(case, seconds, guest.RELEASE_VERSION), "token": "a" * 64,
            "inventory_sha256": "b" * 64, "correlation_sha256": "c" * 64}


def diagnostic_request(seconds):
    return {"version": guest.DIAGNOSTIC_VERSION, "run_id": "test", "boot_id": "boot",
            "provider_nonce": "provider", "manifest_sha256": hashlib.sha256(b"manifest").hexdigest(),
            "mounts": MOUNTS, "diagnostic": "mapped-dirty-16", "seconds": seconds}


class GuestDeadlineTests(unittest.TestCase):
    def deadline_refused(self, request):
        """True when admit_identity refused on the deadline bound; any later
        refusal (this host is no admitted guest) means the bound passed."""
        try:
            guest.admit_identity(request)
        except guest.Refused as failure:
            return str(failure) == "case deadline bound"
        return False

    def test_bounds_agree_with_the_controller_and_stay_ordered(self):
        self.assertEqual((guest.T5_CASE, guest.T5_REQUEST_SECONDS_MAX),
                         (controller.T5_CASE, controller.T5_REQUEST_SECONDS_MAX))
        self.assertEqual(guest.T5_REQUEST_SECONDS_MAX, 2400)
        self.assertIn(guest.T5_CASE, guest.CASES)
        self.assertGreater(guest.T5_REQUEST_SECONDS_MAX, guest.REQUEST_SECONDS_MAX)
        # The T5 dispatch bound stays inside the controller's 3600 s run window
        # with the 300 s Phase 11 reserve.
        self.assertLessEqual(controller.T5_PLAN_SECONDS_MAX, controller.RUN_WINDOW - 300)

    def test_t5_case_may_carry_the_t5_deadline(self):
        self.assertEqual(guest.request_seconds_max(case_request()), guest.T5_REQUEST_SECONDS_MAX)
        for seconds in [guest.REQUEST_SECONDS_MIN, guest.REQUEST_SECONDS_MAX,
                        guest.REQUEST_SECONDS_MAX + 1, guest.T5_REQUEST_SECONDS_MAX]:
            with self.subTest(seconds=seconds):
                self.assertFalse(self.deadline_refused(case_request(seconds=seconds)))

    def test_t5_case_above_its_deadline_or_below_the_minimum_refuses(self):
        for seconds in [guest.REQUEST_SECONDS_MIN - 1, guest.T5_REQUEST_SECONDS_MAX + 1, 3600, True, 2400.0]:
            with self.subTest(seconds=seconds):
                self.assertTrue(self.deadline_refused(case_request(seconds=seconds)))

    def test_every_other_request_keeps_240_seconds(self):
        others = [case_request(case) for case in guest.CASES if case != T5]
        others += [release_request(T5, guest.T5_REQUEST_SECONDS_MAX),
                   release_request("sync", guest.REQUEST_SECONDS_MAX + 1),
                   diagnostic_request(guest.REQUEST_SECONDS_MAX + 1),
                   dict(step_request("quiesce"), seconds=guest.REQUEST_SECONDS_MAX + 1),
                   # A shape that matches nothing never gets the longer bound.
                   dict(case_request(), version="homelabfs-retained9p-other/1")]
        for request in others:
            with self.subTest(request=request.get("case") or request.get("step") or request.get("diagnostic")):
                self.assertEqual(guest.request_seconds_max(request), guest.REQUEST_SECONDS_MAX)
                self.assertTrue(self.deadline_refused(request))
        # Within 240 s each still passes the bound, T5's release included.
        self.assertFalse(self.deadline_refused(release_request(T5)))
        self.assertFalse(self.deadline_refused(case_request("sync", guest.REQUEST_SECONDS_MAX)))

    def test_limit_arms_what_is_left_of_the_t5_deadline(self):
        armed = []
        with mock.patch.object(guest.signal, "alarm", armed.append), \
                mock.patch.object(guest.resource, "setrlimit"), \
                mock.patch.object(guest.time, "monotonic", return_value=1000.0):
            ends = guest.limit(case_request(), 1000.0 - 18.5)  # d45's slowest admission.
        self.assertEqual(armed, [guest.T5_REQUEST_SECONDS_MAX - 18])
        self.assertEqual(ends, 1000.0 - 18.5 + guest.T5_REQUEST_SECONDS_MAX)


class ControllerPlanTests(ResumeCase):
    """The T5 run: T1-T4 credited through `resumed`, then T5 alone."""

    def t5_plan(self, seconds=None, cap=None, change=None):
        def t5_only(plan):
            identity = plan.pop("session")
            plan.pop("deferred", None)
            plan["requests"] = [{**identity, "version": guest.VERSION, "case": T5,
                                 "seconds": controller.T5_REQUEST_SECONDS_MAX if seconds is None else seconds}]
            plan["seconds"] = controller.T5_PLAN_SECONDS_MAX if cap is None else cap
            if change:
                change(plan)
        if not (self.prior_output / "state.json").exists():
            self.earlier_run(PLANNED)  # The companion run: T1-T4 released, T5 deferred.
        return self.resumed_plan(PLANNED, t5_only, name="t5-plan.json")

    def test_t5_run_dispatches_t5_with_its_deadline_and_releases_within_240(self):
        bounds = []
        dispatch = self.fake_dispatch

        def recording(argv, request, folder, seconds):
            bounds.append(seconds)
            return dispatch(argv, request, folder, seconds)
        path, _, sha = self.t5_plan()
        output = self.root / "t5-run"
        with mock.patch.object(controller, "bounded_child", side_effect=recording):
            self.assertEqual(quiet(controller.probe, path, sha, output), 0)
            correlation, digest = correlation_for(self.root, output, T5, run_id=NEXT)
            self.assertEqual(quiet(controller.release, output, sha, correlation, digest), 0)
        case, release = self.dispatched
        self.assertEqual((case["case"], case["seconds"]), (T5, controller.T5_REQUEST_SECONDS_MAX))
        self.assertEqual((release["version"], release["case"], release["seconds"]),
                         (guest.RELEASE_VERSION, T5, controller.REQUEST_SECONDS_MAX))
        self.assertEqual(bounds, [controller.T5_PLAN_SECONDS_MAX,
                                  controller.REQUEST_SECONDS_MAX + controller.DISPATCH_MARGIN])
        state = self.state(output)
        self.assertEqual([item["state"] for item in state["cases"]], ["released"])
        self.assertTrue(state["syscall_batch_success"])

    def test_t5_deadline_above_the_bound_refuses(self):
        path, _, _ = self.t5_plan(controller.T5_REQUEST_SECONDS_MAX + 1,
                                  controller.T5_PLAN_SECONDS_MAX)
        with self.assertRaisesRegex(controller.Refused, "case differs from exact batch"):
            controller.plan_snapshot(str(path))

    def test_plan_cap_that_would_cut_the_t5_dispatch_refuses(self):
        for cap in [controller.PLAN_SECONDS_MIN, controller.PLAN_SECONDS_MAX,
                    controller.T5_PLAN_SECONDS_MAX - 1]:
            with self.subTest(cap=cap):
                path, _, _ = self.t5_plan(cap=cap)
                with self.assertRaisesRegex(controller.Refused, "cut a dispatch below its guest deadline"):
                    controller.plan_snapshot(str(path))

    def test_plan_cap_above_the_t5_dispatch_refuses(self):
        path, _, _ = self.t5_plan(seconds=1200, cap=1216)
        with self.assertRaisesRegex(controller.Refused, "needs a planned T5 deadline"):
            controller.plan_snapshot(str(path))
        path, _, _ = self.t5_plan(cap=controller.T5_PLAN_SECONDS_MAX + 1)
        with self.assertRaisesRegex(controller.Refused, "per-dispatch deadline cap"):
            controller.plan_snapshot(str(path))
        # The exact T5 bound plus margin passes.
        path, _, _ = self.t5_plan(seconds=1200, cap=1215)
        controller.plan_snapshot(str(path))

    def test_other_cases_and_plans_without_t5_keep_the_old_bounds(self):
        def longer(case, seconds):
            def change(plan):
                for request in plan["requests"]:
                    if request["case"] == case:
                        request["seconds"] = seconds
            return change
        # A companion-shaped plan (T5 deferred): no case above 240 s and no cap above 600.
        for change, text in [(longer("sync", controller.REQUEST_SECONDS_MAX + 1), "case differs"),
                             (longer("credentials", controller.T5_REQUEST_SECONDS_MAX), "case differs"),
                             (lambda plan: plan.update(seconds=controller.PLAN_SECONDS_MAX + 1),
                              "needs a planned T5 deadline")]:
            with self.subTest(text=text):
                plan = json.loads(self.prior_path.read_text())
                change(plan)
                path = self.root / "changed.json"
                path.write_text(json.dumps(plan))
                with self.assertRaisesRegex(controller.Refused, text):
                    controller.plan_snapshot(str(path))
        plan = json.loads(self.prior_path.read_text())
        plan["seconds"] = controller.PLAN_SECONDS_MAX
        path = self.root / "cap-600.json"
        path.write_text(json.dumps(plan))
        controller.plan_snapshot(str(path))
        # In a five-case plan the T5 cap does not lengthen the other dispatches.
        for request in plan["requests"]:
            self.assertEqual(controller.dispatch_seconds({"seconds": controller.T5_PLAN_SECONDS_MAX}, request),
                             request["seconds"] + controller.DISPATCH_MARGIN)

    def test_diagnostic_keeps_the_case_maximum(self):
        request = controller.diagnostic_request(json.loads(self.prior_path.read_text()), "mapped-dirty-16")
        self.assertEqual(request["seconds"], controller.REQUEST_SECONDS_MAX)


if __name__ == "__main__":
    unittest.main()

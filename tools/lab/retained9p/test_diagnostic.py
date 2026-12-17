#!/usr/bin/env python3
"""Local tests of the d45 recall-timing diagnostic harness change (task h45).

docs/lab/D45-recall-timing-plan.md, "The harness change": the diagnostic step
`mapped-dirty-16` is its own guest request kind, dispatched by `controller.py
diagnose`, and can never be recorded as T5 or as a zq3 pass. Every guard has a
negative test here. No guest, 9p, SSH or runtime: the guest body runs real
local syscalls on a temporary directory standing in for both domains, the
controller dispatch is a guest-shaped stand-in (test_preparation's).
"""
import contextlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import sys
import tempfile
import unittest
from unittest import mock

from test_lifecycle_steps import boundary, captured, mountinfo, quiet, step_stdout
from test_preparation import DEFER_T5, batch_fixture, controller, correlation_for, guest, guest_stdout, module

correlate = module("correlate")
NAME = "mapped-dirty-16"
DIAG = {"name": NAME, "reason": "d45: per-phase recall timing at T5's ledger size; never T5"}
MOUNTS = [{"path": "/var/tmp/hfs-zq3-test/m" + str(i), "tag": "hfs" + str(i),
           "mount_id": i + 10, "session": "session" + str(i)} for i in range(2)]
# The exact labels mapped_dirty_small records, in order: the leaf (Probe.directory),
# then the spec's list (D45 plan, "tools/lab/retained9p/guest.py").
LABELS = ["mkdir-exclusive", "open-leaf", "create-exclusive", "ftruncate", "mmap",
          "MS_SYNC-diagnostic", "fsync-diagnostic", "open-cross-domain", "pread"]


def diagnostic_request(name=NAME, **extra):
    return {"version": guest.DIAGNOSTIC_VERSION, "run_id": "test", "boot_id": "boot",
            "provider_nonce": "provider", "manifest_sha256": controller.digest(b"manifest"),
            "mounts": MOUNTS, "diagnostic": name, "seconds": 240, **extra}


def case_request(case="sync"):
    request = diagnostic_request()
    del request["diagnostic"]
    return {**request, "version": guest.VERSION, "case": case}


def diagnostic_stdout(request, success=True, observation=None, **terminal):
    """Guest-shaped diagnostic evidence for local controller tests."""
    events = [{"event": "admitted", "boot_id": request["boot_id"]}]
    if success:
        events.append({"event": "diagnostic-observed", "diagnostic": request["diagnostic"],
                       "observation": observation or {"match": True}, "acceptance": False,
                       "zq3": False, "publication": None})
    events.append({"event": "terminal", "action": "diagnostic", "diagnostic": request["diagnostic"],
                   "zq3": False, "syscall_success": success, "payload_retained": False,
                   "payload_released": False, "uncertain_children": [],
                   "required_host_correlation": True, "acceptance": False, "publication": None,
                   **terminal})
    return "".join(json.dumps(event) + "\n" for event in events)


def rewrite_plan(path, change):
    """Rewrite the fixture plan file with change(plan) applied; new digest."""
    plan = json.loads(path.read_text())
    change(plan)
    path.write_text(json.dumps(plan, indent=2) + "\n")
    return plan, controller.digest(path.read_bytes())


class GuestShapeTests(unittest.TestCase):
    def test_version_and_closed_field_set_are_pinned(self):
        self.assertEqual(guest.DIAGNOSTIC_VERSION, "homelabfs-retained9p-diagnostic/1")
        self.assertEqual(guest.DIAGNOSTIC_FIELDS, {"version", "run_id", "boot_id", "provider_nonce",
                                                   "manifest_sha256", "mounts", "diagnostic", "seconds"})
        self.assertEqual(guest.DIAG_PAGES, 16)
        self.assertEqual(guest.PAYLOAD, 4 << 20)
        self.assertEqual(controller.DIAGNOSTIC_VERSION, guest.DIAGNOSTIC_VERSION)

    def test_diagnostic_kind_and_fd_attr(self):
        self.assertEqual(guest.request_kind(diagnostic_request()), "diagnostic")
        self.assertEqual(guest.request_kind(diagnostic_request(fd_attr=True)), "diagnostic")
        with self.assertRaises(guest.Refused):
            guest.request_kind(diagnostic_request(fd_attr=False))
        self.assertFalse(guest.is_release(diagnostic_request()))

    def test_mixed_shapes_refuse(self):
        diag = diagnostic_request()
        step = {**{k: v for k, v in diag.items() if k != "diagnostic"},
                "version": guest.STEP_VERSION, "step": "quiesce"}
        release = {**case_request(), "version": guest.RELEASE_VERSION, "token": "a" * 64,
                   "inventory_sha256": "b" * 64, "correlation_sha256": "c" * 64}
        mixed = {
            "diagnostic and case": {**diag, "case": "sync"},
            "diagnostic and step": {**diag, "step": "quiesce"},
            "case version carrying diagnostic": {**case_request(), "diagnostic": NAME},
            "case version with diagnostic instead of case": {**diag, "version": guest.VERSION},
            "step version carrying diagnostic": {**step, "diagnostic": NAME},
            "step version with diagnostic instead of step": {**diag, "version": guest.STEP_VERSION},
            "release version carrying diagnostic": {**release, "diagnostic": NAME},
            "diagnostic version shaped as a case": {**case_request(), "version": guest.DIAGNOSTIC_VERSION},
            "diagnostic version shaped as a step": {**step, "version": guest.DIAGNOSTIC_VERSION},
            "diagnostic without seconds": {k: v for k, v in diag.items() if k != "seconds"},
            "diagnostic with an extra key": {**diag, "token": "a" * 64},
        }
        for label, request in mixed.items():
            with self.subTest(label), self.assertRaisesRegex(guest.Refused, "request shape/version"):
                guest.request_kind(request)

    def test_not_a_case(self):
        self.assertNotIn(NAME, guest.CASES)
        self.assertEqual(set(guest.DIAGNOSTICS), {NAME})
        self.assertIsNot(guest.DIAGNOSTICS, guest.CASES)
        self.assertNotIn(NAME, guest.PAYLOAD_FILES)
        self.assertNotIn(NAME, guest.STEPS)

    def admit_identity(self, request):
        with mock.patch.object(guest, "read", side_effect=lambda path, _: boundary(mountinfo([]))[path]), \
                mock.patch.object(guest.os, "geteuid", return_value=0), \
                contextlib.redirect_stdout(io.StringIO()):
            guest.admit_identity(request)

    def test_identity_admits_known_diagnostic_only(self):
        self.admit_identity(diagnostic_request())
        for name in ["mapped-pressure", "mapped-dirty-17", "", "credentials"]:
            with self.subTest(name=name), self.assertRaisesRegex(guest.Refused, "case/two-domain inventory"):
                self.admit_identity(diagnostic_request(name))

    def test_seconds_bound_stays_180_to_240(self):
        for seconds in [180, 240]:
            self.admit_identity(diagnostic_request(seconds=seconds))
        for seconds in [179, 241, 255, "240"]:
            with self.subTest(seconds=seconds), self.assertRaisesRegex(guest.Refused, "deadline bound"):
                self.admit_identity(diagnostic_request(seconds=seconds))

    def test_step_admission_and_run_case_refuse_a_diagnostic(self):
        with self.assertRaisesRegex(guest.Refused, "step admission requires"):
            guest.admit_step(diagnostic_request())
        with self.assertRaisesRegex(guest.Refused, "case or release request only"):
            guest.run_case(diagnostic_request(), [], 0)
        with self.assertRaisesRegex(guest.Refused, "requires a diagnostic request"):
            guest.run_diagnostic(case_request(), [], 0)

    def test_emit_stamps_with_monotonic_ns(self):
        printed = io.StringIO()
        with mock.patch.object(guest.time, "monotonic_ns", return_value=123456789), \
                contextlib.redirect_stdout(printed):
            guest.emit("invoke", operation="mmap")
        self.assertEqual(json.loads(printed.getvalue())["monotonic_ns"], 123456789)
        self.assertIn("time.monotonic_ns()", Path(guest.__file__).read_text().split("def emit", 1)[1][:400])


class GuestBodyTests(unittest.TestCase):
    """mapped_dirty_small against a temporary directory (both roots on it)."""

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.roots = [os.open(self.root, os.O_RDONLY | os.O_DIRECTORY) for _ in range(2)]
        for fd in self.roots:
            self.addCleanup(os.close, fd)
        self.probe = guest.Probe(diagnostic_request(), self.roots)

    def test_labels_window_and_readback(self):
        observation, events = captured(guest.mapped_dirty_small, self.probe)
        invokes = [event for event in events if event["event"] == "invoke"]
        replies = [event for event in events if event["event"] == "reply"]
        self.assertEqual([event["operation"] for event in invokes], LABELS)
        self.assertEqual([event["operation"] for event in replies], LABELS)
        for label in ["mmap", "MS_SYNC-diagnostic"]:
            self.assertEqual([event["operation"] for event in invokes].count(label), 1)
            self.assertEqual([event["operation"] for event in replies].count(label), 1)
        order = [(event["event"], event["operation"]) for event in events if event.get("operation") in
                 {"mmap", "MS_SYNC-diagnostic"}]
        self.assertEqual(order, [("invoke", "mmap"), ("reply", "mmap"),
                                 ("invoke", "MS_SYNC-diagnostic"), ("reply", "MS_SYNC-diagnostic")])
        stamps = [event["monotonic_ns"] for event in events]
        self.assertEqual(stamps, sorted(stamps))
        pread = [event for event in invokes if event["operation"] == "pread"]
        self.assertEqual(pread[0]["args"]["bytes"], 65536)
        self.assertTrue(observation["match"])
        self.assertEqual(events[-1]["event"], "diagnostic_readback")
        leaf = self.root / "diagnostic-mapped-dirty-16"
        self.assertTrue(leaf.is_dir())
        self.assertEqual(sorted(os.listdir(leaf)), ["dirty"])
        data = (leaf / "dirty").read_bytes()
        self.assertEqual(len(data), 4 << 20)
        self.assertEqual(data[:65536], b"".join(bytes([page % 251]) * 4096 for page in range(16)))
        self.assertEqual(data[65536:], bytes(len(data) - 65536))

    def test_leaf_is_never_a_case_leaf(self):
        self.assertEqual(self.probe.leaf_name(), "diagnostic-mapped-dirty-16")
        self.assertFalse(self.probe.leaf_name().startswith("zq3-"))

    def test_readback_mismatch_is_a_finding_not_a_refusal(self):
        with mock.patch.object(guest.os, "pread", return_value=b"x" * 65536):
            observation, events = captured(guest.mapped_dirty_small, self.probe)
        self.assertFalse(observation["match"])
        self.assertEqual((events[-1]["event"], events[-1]["match"]), ("diagnostic_readback", False))
        with mock.patch.object(guest.os, "pread", return_value=b""):
            observation, _ = captured(guest.mapped_dirty_small, self.fresh_probe())
        self.assertFalse(observation["match"])

    def fresh_probe(self):
        os.unlink(self.root / "diagnostic-mapped-dirty-16" / "dirty")
        os.rmdir(self.root / "diagnostic-mapped-dirty-16")
        return guest.Probe(diagnostic_request(), self.roots)

    def test_no_retention_record_token_or_unlink(self):
        with mock.patch.object(guest, "Retention", side_effect=AssertionError("Retention used")), \
                mock.patch.object(guest, "limit", return_value=10 ** 9):
            probe, events = captured(guest.run_diagnostic, diagnostic_request(), self.roots, 0)
        text = json.dumps(events)
        self.assertNotIn("release_token", text)
        self.assertNotIn("payload-retained", text)
        self.assertEqual(events[-1]["event"], "diagnostic-observed")
        self.assertEqual((events[-1]["acceptance"], events[-1]["zq3"]), (False, False))
        self.assertTrue((self.root / "diagnostic-mapped-dirty-16" / "dirty").exists())


class GuestMainTests(unittest.TestCase):
    def main(self, request, body=None, roots=()):
        stdin = io.TextIOWrapper(io.BytesIO(json.dumps(request).encode()))
        admitted = mock.patch.object(guest, "admit", side_effect=lambda r, fds: fds.extend(
            os.open(path, os.O_RDONLY | os.O_DIRECTORY) for path in roots))
        patches = [admitted, mock.patch.object(guest.resource, "setrlimit"),
                   mock.patch.object(guest, "Retention", side_effect=AssertionError("Retention used")),
                   mock.patch.object(sys, "argv", ["guest"]), mock.patch.object(sys, "stdin", stdin)]
        if body is not None:
            patches.append(mock.patch.dict(guest.DIAGNOSTICS, {NAME: body}))
        with contextlib.ExitStack() as stack:
            for patch in patches:
                stack.enter_context(patch)
            printed = io.StringIO()
            with contextlib.redirect_stdout(printed):
                code = guest.main()
        return code, printed.getvalue(), [json.loads(line) for line in printed.getvalue().splitlines()]

    def test_terminal_fields_and_no_token(self):
        with tempfile.TemporaryDirectory() as directory:
            code, raw, events = self.main(diagnostic_request(), roots=[directory, directory])
            self.assertTrue((Path(directory) / "diagnostic-mapped-dirty-16" / "dirty").exists())
        self.assertEqual(code, 0)
        terminal = events[-1]
        self.assertEqual({key: terminal[key] for key in ["event", "action", "diagnostic", "payload_retained",
                                                         "payload_released", "acceptance", "zq3",
                                                         "syscall_success", "publication"]},
                         {"event": "terminal", "action": "diagnostic", "diagnostic": NAME,
                          "payload_retained": False, "payload_released": False, "acceptance": False,
                          "zq3": False, "syscall_success": True, "publication": None})
        self.assertNotIn("step", terminal)
        self.assertNotIn("release_token", raw)
        self.assertNotIn("payload-retained", raw)
        self.assertEqual([event["event"] for event in events].count("diagnostic-observed"), 1)

    def test_failed_diagnostic_is_a_failed_diagnostic_terminal(self):
        def hung(p):
            p.call("mmap", lambda: guest.deadline())

        code, _, events = self.main(diagnostic_request(), body=hung)
        self.assertEqual(code, 1)
        self.assertEqual((events[-2]["event"], events[-2]["error"]), ("failure", "Deadline"))
        self.assertEqual((events[-1]["action"], events[-1]["syscall_success"], events[-1]["zq3"],
                          events[-1]["payload_retained"]), ("diagnostic", False, False, False))

    def test_mixed_or_unknown_requests_end_without_running(self):
        ran = []
        for request in [{**diagnostic_request(), "case": "sync"},
                        {**case_request(), "diagnostic": NAME}]:
            with self.subTest(request=sorted(request)):
                code, _, events = self.main(request, body=lambda p: ran.append(1))
                self.assertEqual(code, 1)
                self.assertEqual(events[-2]["detail"], "request shape/version")
                self.assertNotEqual(events[-1]["action"], "diagnostic")
        self.assertEqual(ran, [])


class DiagnosticRun(unittest.TestCase):
    """A T5-deferring plan with the diagnostic key and a guest-shaped dispatch."""

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.path, self.plan, probe = batch_fixture(self.root, DEFER_T5)
        self.plan, self.hash = rewrite_plan(self.path, lambda plan: plan.update(diagnostic=dict(DIAG)))
        self.output = self.root / "run"
        self.dispatched, self.diag_success = [], True
        for patcher in [mock.patch.object(controller, "GUEST", probe),
                        mock.patch.object(controller, "bounded_child", side_effect=self.fake_dispatch)]:
            patcher.start()
            self.addCleanup(patcher.stop)

    def fake_dispatch(self, argv, request, folder, seconds):
        self.dispatched.append((request, seconds))
        if request["version"] == guest.DIAGNOSTIC_VERSION:
            text = diagnostic_stdout(request, self.diag_success)
        elif request["version"] == guest.STEP_VERSION:
            text = step_stdout(request, {"fixture": request["step"]})
        else:
            text = guest_stdout(request)
        (folder / "stdout.log").write_text(text)
        (folder / "stderr.log").write_text("")
        return {"returncode": 0 if self.diag_success else 1}

    def state(self):
        return json.loads((self.output / "state.json").read_bytes())

    def release_all(self, path=None, digest=None, count=None):
        path, digest = path or self.path, digest or self.hash
        plan = json.loads(path.read_text())
        quiet(controller.probe, path, digest, self.output)
        cases = [request["case"] for request in plan["requests"]]
        for index, case in enumerate(cases[:count]):
            if index:
                quiet(controller.next_case, self.output, digest)
            correlation, sha = correlation_for(self.root, self.output, case)
            self.assertEqual(quiet(controller.release, self.output, digest, correlation, sha), 0)

    def diagnose(self, digest=None, name=NAME):
        return quiet(controller.diagnose, self.output, digest or self.hash, name)

    def subdir(self, name):
        path = self.root / name
        path.mkdir()
        return path


class DiagnosticControllerTests(DiagnosticRun):
    """controller.py: plan key, diagnose and the refusals around it."""

    def test_names_disjoint_from_cases_and_deferrable(self):
        self.assertEqual(controller.DIAGNOSTICS, ["mapped-dirty-16"])
        self.assertFalse(set(controller.DIAGNOSTICS) & set(controller.CASES))
        self.assertFalse(set(controller.DIAGNOSTICS) & set(controller.DEFERRABLE))
        self.assertEqual(set(controller.DIAGNOSTICS), set(guest.DIAGNOSTICS))
        self.assertIn("diagnostic", controller.OPTIONAL_PLAN_FIELDS)

    def test_plan_without_the_key_keeps_its_exact_outputs(self):
        path, plan, _ = batch_fixture(self.subdir("plain"),
                                      DEFER_T5)
        controller.validate_shape(plan)
        self.assertEqual(controller.deferral_record(plan),
                         {"cases_planned": controller.CASES[:4], "deferred": DEFER_T5})
        state = controller.new_state("a" * 64, plan)
        for key in ["diagnostic", "diagnostic_plan", "zq3_counts"]:
            self.assertNotIn(key, state)

    def test_plan_with_the_key_repeats_it_in_state_and_check(self):
        state = controller.new_state(self.hash, self.plan)
        self.assertEqual((state["diagnostic_plan"], state["zq3_counts"]), (DIAG, False))
        self.assertNotIn("diagnostic", state)
        printed = io.StringIO()
        with mock.patch.object(sys, "argv", ["controller.py", "check", "--plan", str(self.path)]), \
                contextlib.redirect_stdout(printed):
            self.assertEqual(controller.main(), 0)
        check = json.loads(printed.getvalue())
        self.assertEqual(check["diagnostic"], {"name": NAME, "state": "planned"})
        self.assertEqual((check["zq3_counts"], check["deferred"], check["plan_sha256"]),
                         (False, DEFER_T5, self.hash))

    def test_plan_key_refusals(self):
        bad = {
            "unknown diagnostic": {"name": "mapped-pressure", "reason": "x"},
            "unknown diagnostic name": {"name": "mapped-dirty-17", "reason": "x"},
            "closed input shape": {"name": NAME},
            "closed input shape extra": {"name": NAME, "reason": "x", "seconds": 240},
            "printable reason": {"name": NAME, "reason": "line\nbreak"},
            "printable reason empty": {"name": NAME, "reason": " "},
            "printable reason long": {"name": NAME, "reason": "x" * 513},
            "closed input shape list": [NAME],
        }
        for label, value in bad.items():
            plan = {**self.plan, "diagnostic": value}
            with self.subTest(label), self.assertRaisesRegex(controller.Refused, label.split(" ")[0]):
                controller.validate_shape(plan)

    def test_plan_key_without_the_deferral_refuses(self):
        _, five, _ = batch_fixture(self.subdir("five"))
        with self.assertRaisesRegex(controller.Refused, "must defer mapped-pressure"):
            controller.validate_shape({**five, "diagnostic": dict(DIAG)})

    def test_plan_key_with_resume_refuses(self):
        plan = {**self.plan, "requests": self.plan["requests"][1:],
                "resumed": [{"case": "credentials", "run_id": "earlier",
                             "plan": {"path": "/x/plan.json", "sha256": "a" * 64},
                             "state": {"path": "/x/state.json", "sha256": "b" * 64}}]}
        with self.assertRaisesRegex(controller.Refused, "may not resume"):
            controller.validate_shape(plan)
        del plan["diagnostic"]
        controller.validate_shape(plan)  # The same plan resumes without the key.

    def test_plan_requests_may_not_name_a_diagnostic(self):
        request = self.plan["requests"][0]
        for label, changed in [("case", {**request, "case": NAME}),
                               ("key", {**request, "diagnostic": NAME}),
                               ("version", {**request, "version": guest.DIAGNOSTIC_VERSION})]:
            plan = {**self.plan, "requests": [changed] + self.plan["requests"][1:]}
            with self.subTest(label), self.assertRaisesRegex(controller.Refused, "may not name a diagnostic"):
                controller.validate_shape(plan)
        extra = {**self.plan, "requests": self.plan["requests"] + [{**request, "case": NAME}]}
        with self.assertRaisesRegex(controller.Refused, "may not name a diagnostic"):
            controller.validate_shape(extra)

    def test_diagnose_dispatches_once_with_the_case_deadline(self):
        self.release_all()
        self.assertEqual(self.diagnose(), 0)
        request, seconds = self.dispatched[-1]
        identity = {key: value for key, value in self.plan["requests"][0].items()
                    if key not in {"version", "case", "seconds"}}
        self.assertEqual(request, {**identity, "version": guest.DIAGNOSTIC_VERSION, "diagnostic": NAME,
                                   "seconds": 240})
        self.assertEqual(guest.request_kind(request), "diagnostic")
        self.assertEqual(seconds, 255)
        self.assertNotEqual((request["seconds"], seconds),
                            (controller.STEP_SECONDS, controller.STEP_SECONDS + controller.DISPATCH_MARGIN))
        state = self.state()
        self.assertEqual((state["diagnostic"]["name"], state["diagnostic"]["state"]), (NAME, "completed"))
        self.assertEqual((state["diagnostic"]["acceptance"], state["diagnostic"]["zq3"]), (False, False))
        self.assertIs(state["zq3_counts"], False)
        self.assertTrue(state["syscall_batch_success"])
        self.assertEqual([case["name"] for case in state["cases"]], controller.CASES[:4])
        self.assertEqual(state["deferred"], DEFER_T5)
        self.assertIn("deferred case not run: mapped-pressure (" + DEFER_T5[0]["reason"] + ")", state["missing"])
        self.assertFalse(state["zq3_acceptance_complete"])
        self.assertTrue((self.output / "diagnostic-mapped-dirty-16" / "stdout.log").exists())
        printed = io.StringIO()
        with mock.patch.object(sys, "argv", ["controller.py", "status", "--output", str(self.output)]), \
                contextlib.redirect_stdout(printed):
            self.assertEqual(controller.main(), 0)
        status = json.loads(printed.getvalue())
        self.assertEqual((status["diagnostic"]["name"], status["diagnostic"]["state"], status["zq3_counts"]),
                         (NAME, "completed", False))

    def test_diagnose_in_a_plan_without_the_key_refuses(self):
        path, _, _ = batch_fixture(self.subdir("plain"),
                                   DEFER_T5)
        digest = controller.digest(path.read_bytes())
        self.release_all(path, digest)
        with self.assertRaisesRegex(controller.Refused, "plan's diagnostic key"):
            self.diagnose(digest)
        self.assertNotIn("diagnostic", self.state())

    def test_diagnose_without_the_deferral_refuses(self):
        # validate_shape already refuses such a plan; check_diagnose refuses too.
        self.release_all()
        plan = {**self.plan}
        del plan["deferred"]
        with self.assertRaisesRegex(controller.Refused, "mapped-pressure deferred"):
            controller.check_diagnose(plan, self.state(), NAME)
        other = {**self.plan, "deferred": [{"case": "sync", "reason": "x"}]}
        with self.assertRaisesRegex(controller.Refused, "mapped-pressure deferred"):
            controller.check_diagnose(other, self.state(), NAME)

    def test_diagnose_names_only_the_plans_diagnostic(self):
        self.release_all()
        for name in ["mapped-pressure", "mapped-dirty-17"]:
            with self.subTest(name=name), self.assertRaisesRegex(controller.Refused, "unknown diagnostic"):
                self.diagnose(name=name)
        with mock.patch.object(controller, "DIAGNOSTICS", [NAME, "other"]), \
                self.assertRaisesRegex(controller.Refused, "plan's diagnostic key naming other"):
            self.diagnose(name="other")
        with mock.patch.object(sys, "argv", ["controller.py", "diagnose", "--sha256", self.hash,
                                             "--output", str(self.output), "--name", "mapped-pressure"]), \
                contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            controller.main()

    def test_diagnose_before_t4_release_refuses(self):
        for count in range(4):
            with self.subTest(released=count):
                if self.output.exists():
                    shutil.rmtree(self.output)
                self.release_all(count=count)
                with self.assertRaisesRegex(controller.Refused, "every planned case released"):
                    self.diagnose()
                self.assertNotIn("diagnostic", self.state())
        # T4 dispatched and retained but not yet released.
        quiet(controller.next_case, self.output, self.hash)
        with self.assertRaisesRegex(controller.Refused, "every planned case released"):
            self.diagnose()

    def test_lifecycle_refuses_on_a_diagnostic_plan_before_the_diagnostic(self):
        self.release_all()
        for step in controller.STEPS:
            with self.subTest(step=step), \
                    self.assertRaisesRegex(controller.Refused, "diagnostic plan: no lifecycle steps"):
                quiet(controller.lifecycle, self.output, self.hash, step)
        self.assertNotIn("lifecycle", self.state())
        self.assertEqual([r for r, _ in self.dispatched if "step" in r], [])
        self.assertEqual(self.diagnose(), 0)  # The diagnostic itself still runs.

    def test_diagnose_after_a_lifecycle_intent_refuses(self):
        # lifecycle now refuses on this plan, so the intent is put in the
        # state directly: diagnose's own guard still holds.
        self.release_all()
        state = {**self.state(), "lifecycle": [{"step": "lost-reply-call", "state": "dispatching-uncertain"}]}
        with self.assertRaisesRegex(controller.Refused, "after a lifecycle step intent"):
            controller.check_diagnose(self.plan, state, "mapped-dirty-16")

    def test_diagnose_a_second_time_refuses(self):
        self.release_all()
        self.assertEqual(self.diagnose(), 0)
        with self.assertRaisesRegex(controller.Refused, "already dispatched"):
            self.diagnose()
        self.assertEqual(sum(1 for request, _ in self.dispatched
                             if request["version"] == guest.DIAGNOSTIC_VERSION), 1)

    def test_uncertain_diagnostic_is_never_replayed(self):
        self.release_all()
        self.diag_success = False
        self.assertEqual(self.diagnose(), 1)
        state = self.state()
        self.assertEqual(state["diagnostic"]["state"], "dispatching-uncertain")
        self.assertIn("did not complete", state["error"])
        self.diag_success = True
        with self.assertRaisesRegex(controller.Refused, "never replay"):
            self.diagnose()

    def test_next_and_lifecycle_refuse_after_the_diagnostic(self):
        self.release_all()
        self.assertEqual(self.diagnose(), 0)
        with self.assertRaisesRegex(controller.Refused, "diagnostic run: no further cases or lifecycle steps"):
            quiet(controller.next_case, self.output, self.hash)
        for step in controller.STEPS:
            with self.subTest(step=step), \
                    self.assertRaisesRegex(controller.Refused, "no lifecycle steps"):
                quiet(controller.lifecycle, self.output, self.hash, step)
            # The run-state guard behind it, for a state with a diagnostic intent.
            with self.subTest(step=step, guard="state"), \
                    self.assertRaisesRegex(controller.Refused, "diagnostic run: no further cases"):
                controller.check_step_order(self.state(), step)
        self.assertNotIn("lifecycle", self.state())

    def test_diagnostic_terminal_negatives(self):
        path = self.root / "stdout.log"
        request = diagnostic_request()
        path.write_text(diagnostic_stdout(request))
        self.assertEqual(controller.check_diagnostic_terminal(path, NAME)["zq3"], False)
        events = [json.loads(line) for line in diagnostic_stdout(request).splitlines()]
        for index, changes in [(-1, {"action": "case"}), (-1, {"action": "step"}),
                               (-1, {"diagnostic": "other"}), (-1, {"zq3": True}),
                               (-1, {"zq3": None}), (-1, {"acceptance": True}),
                               (-1, {"publication": {}}), (-1, {"payload_retained": True}),
                               (-1, {"payload_released": True}), (-1, {"syscall_success": False}),
                               (-1, {"uncertain_children": [7]}),
                               (-1, {"root_close_errors": [{"domain": 0, "error": "OSError", "errno": 5}]}),
                               (-2, {"diagnostic": "other"}), (-2, {"acceptance": True}),
                               (-2, {"zq3": True}), (-2, {"observation": "text"}),
                               (-2, {"event": "step-observed"}), (0, {"release_token": "a" * 64}),
                               (0, {"event": "payload-retained"})]:
            changed = [dict(event) for event in events]
            changed[index].update(changes)
            if "zq3" in changes and changes["zq3"] is None:
                del changed[index]["zq3"]
            path.write_text("".join(json.dumps(event) + "\n" for event in changed))
            with self.subTest(index=index, changes=changes), self.assertRaises(controller.Refused):
                controller.check_diagnostic_terminal(path, NAME)
        path.write_text("".join(json.dumps(event) + "\n" for event in [events[0], events[1], events[1], events[2]]))
        with self.assertRaisesRegex(controller.Refused, "exactly one observation"):
            controller.check_diagnostic_terminal(path, NAME)
        # A case terminal is never a diagnostic, nor a diagnostic a case.
        path.write_text(guest_stdout({**case_request(), "case": "sync"}))
        with self.assertRaises(controller.Refused):
            controller.check_diagnostic_terminal(path, NAME)
        path.write_text(diagnostic_stdout(request))
        with self.assertRaises(controller.Refused):
            controller.check_terminal(path, "sync")

    def test_resume_credit_from_a_diagnostic_run_refuses(self):
        self.release_all()
        self.assertEqual(self.diagnose(), 0)
        later = {**self.plan, "run_id": "later"}
        del later["diagnostic"]
        item = {"case": "credentials", "run_id": "test",
                "plan": {"path": str(self.output / "plan.json"), "sha256": self.hash},
                "state": {"path": str(self.output / "state.json"),
                          "sha256": controller.digest((self.output / "state.json").read_bytes())}}
        plan_raw = (self.output / "plan.json").read_bytes()
        state_raw = (self.output / "state.json").read_bytes()
        with self.assertRaisesRegex(controller.Refused, "diagnostic run"):
            controller.check_resumed(later, item, plan_raw, state_raw)
        # The same state without the diagnostic entry, but still of a plan
        # that opted in (the diagnostic never dispatched): still refused.
        state = json.loads(state_raw)
        del state["diagnostic"]
        with self.assertRaisesRegex(controller.Refused, "diagnostic run"):
            controller.check_resumed(later, item, plan_raw, json.dumps(state).encode())

    def test_resume_credit_from_a_plain_run_still_works(self):
        # Control for the test above: the same evidence without the diagnostic.
        path, _, _ = batch_fixture(self.subdir("plain"),
                                   DEFER_T5)
        digest = controller.digest(path.read_bytes())
        self.release_all(path, digest)
        later = {**json.loads(path.read_text()), "run_id": "later"}
        item = {"case": "credentials", "run_id": "test",
                "plan": {"path": str(self.output / "plan.json"), "sha256": digest},
                "state": {"path": str(self.output / "state.json"),
                          "sha256": controller.digest((self.output / "state.json").read_bytes())}}
        credit = controller.check_resumed(later, item, (self.output / "plan.json").read_bytes(),
                                          (self.output / "state.json").read_bytes())
        self.assertEqual(credit["case"], "credentials")

    def test_resume_refuses_a_state_with_a_diagnostic_entry_alone(self):
        # The plan opted out, but its state holds a diagnostic entry: refused
        # on the state half of check_resumed alone (review 1, C9b).
        path, _, _ = batch_fixture(self.subdir("plain"), DEFER_T5)
        digest = controller.digest(path.read_bytes())
        self.release_all(path, digest)
        state = json.loads((self.output / "state.json").read_bytes())
        state["diagnostic"] = {"name": "mapped-dirty-16", "state": "completed"}
        later = {**json.loads(path.read_text()), "run_id": "later"}
        item = {"case": "credentials", "run_id": "test",
                "plan": {"path": str(self.output / "plan.json"), "sha256": digest}}
        plan_raw = (self.output / "plan.json").read_bytes()
        self.assertNotIn("diagnostic", json.loads(plan_raw))
        with self.assertRaisesRegex(controller.Refused, "diagnostic run"):
            controller.check_resumed(later, item, plan_raw, json.dumps(state).encode())


class DiagnosticCorrelateTests(DiagnosticRun):
    """correlate.py never correlates the diagnostic (as a case, T9 or T11)."""

    def test_case_refuses_a_name_outside_cases(self):
        self.release_all(count=0)
        for name in [NAME, "diagnostic-mapped-dirty-16"]:
            with self.subTest(name=name), self.assertRaisesRegex(correlate.Refused,
                                                                 "diagnostic output is not correlatable"):
                correlate.case_record(self.output, self.hash, name, None, None)
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            correlate.arguments(["case", "--output", str(self.output), "--sha256", self.hash,
                                 "--record", str(self.root / "r.json"), "--case", NAME,
                                 "--baseline", "b", "--baseline-sha256", "b", "--retained", "r",
                                 "--retained-sha256", "r"])

    def test_case_refuses_a_diagnostic_terminal(self):
        self.release_all(count=0)  # credentials retained, awaiting correlation
        log = self.output / "credentials" / "stdout.log"
        events = [json.loads(line) for line in log.read_text().splitlines()]
        for label, change in [("terminal", lambda e: e[-1].update(action="diagnostic", diagnostic=NAME)),
                              ("observed", lambda e: e.insert(0, {"event": "diagnostic-observed",
                                                                 "diagnostic": NAME}))]:
            changed = [dict(event) for event in events]
            change(changed)
            log.write_text("".join(json.dumps(event) + "\n" for event in changed))
            state = self.state()
            state["cases"][-1]["stdout_sha256"] = controller.digest(log.read_bytes())
            (self.output / "state.json").write_text(json.dumps(state))
            with self.subTest(label), self.assertRaisesRegex(correlate.Refused,
                                                             "diagnostic output is not correlatable"):
                correlate.case_record(self.output, self.hash, "credentials", None, None)

    def test_lost_reply_and_k04_refuse_a_diagnostic_run(self):
        self.release_all()
        for label in ["plan key only", "dispatched"]:
            if label == "dispatched":
                self.assertEqual(self.diagnose(), 0)
            with self.subTest(label):
                with self.assertRaisesRegex(correlate.Refused, "diagnostic output is not correlatable"):
                    correlate.lost_reply_record(self.output, self.hash, None, None, None)
                with self.assertRaisesRegex(correlate.Refused, "diagnostic output is not correlatable"):
                    correlate.k04_record(self.output, self.hash, {})

    def test_state_entry_alone_refuses_too(self):
        plan = {key: value for key, value in self.plan.items() if key != "diagnostic"}
        with self.assertRaisesRegex(correlate.Refused, "not correlatable"):
            correlate.refuse_diagnostic_run(plan, {"diagnostic": {"name": NAME, "state": "completed"}})
        correlate.refuse_diagnostic_run(plan, {})


class JoinRecordIsolationTests(unittest.TestCase):
    def test_controller_and_correlate_never_read_the_join_record(self):
        here = Path(__file__).resolve().parent
        for name in ["controller.py", "correlate.py"]:
            with self.subTest(name=name):
                text = (here / name).read_text()
                self.assertNotIn("homelabfs-d45-recall-timing/1", text)
                self.assertIsNone(re.search(r"recall_timing_join", text.split('"""', 2)[2]))


if __name__ == "__main__":
    unittest.main()

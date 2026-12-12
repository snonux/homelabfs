#!/usr/bin/env python3
"""Local tests of guest.py's SIGALRM-atomic descriptor ownership (y84).

hfs syscalls wait uninterruptibly, so an expired case/step alarm stays pending
and its handler raises Deadline as soon as os.open returns (zq3-r10 R10-1:
T1's root fd leaked until process exit). Here a fake os.open opens a real
local descriptor and queues SIGALRM before returning, which reproduces that
ordering without a guest: the descriptor must still reach a cleanup path and
the Deadline must still end the request. Also covers the admission-step
progress events and (yf4) that every parent hfs syscall of a case is a
recorded call naming itself. No guest, 9p, SSH or runtime.
"""
import contextlib
import errno
import io
import json
import os
import hashlib
import shutil
import signal
import sys
import tempfile
import time
import types
import unittest
from unittest import mock

from test_lifecycle_steps import MOUNTS, boundary, mountinfo, step_request
from test_preparation import guest

REAL_OPEN = os.open
REAL_CLOSE = os.close


def is_open(fd):
    try:
        os.fstat(fd)
    except OSError:
        return False
    return True


class AlarmingOpen:
    """os.open stand-in: real open, then SIGALRM queued before it returns.

    trigger(path) selects which open delivers the alarm; every descriptor
    handed out is recorded so a test can prove none is left open.
    """

    def __init__(self, trigger=lambda path: True, redirect=None):
        self.trigger, self.redirect = trigger, redirect or (lambda path: path)
        self.opened = []

    def __call__(self, path, flags, mode=0o777, *, dir_fd=None):
        fd = REAL_OPEN(self.redirect(path), flags, mode, dir_fd=dir_fd)
        self.opened.append(fd)
        if self.trigger(path):
            os.kill(os.getpid(), signal.SIGALRM)
        return fd


class AlarmTestCase(unittest.TestCase):
    """Installs guest.deadline as the SIGALRM handler, as guest.main does."""

    def setUp(self):
        previous = signal.signal(signal.SIGALRM, guest.deadline)
        self.addCleanup(signal.signal, signal.SIGALRM, previous)
        self.addCleanup(signal.pthread_sigmask, signal.SIG_SETMASK,
                        signal.pthread_sigmask(signal.SIG_BLOCK, set()))
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.temp = temp.name

    def assert_all_closed(self, fake):
        self.assertTrue(fake.opened, "the fake open was never reached")
        self.assertEqual([fd for fd in fake.opened if is_open(fd)], [])

    def assert_alarm_unblocked(self):
        self.assertNotIn(signal.SIGALRM, signal.pthread_sigmask(signal.SIG_BLOCK, set()))


class OwnedDescriptorTests(AlarmTestCase):
    def test_open_registered_registers_before_deadline(self):
        fake, fds = AlarmingOpen(), []
        with mock.patch.object(guest.os, "open", fake), self.assertRaises(guest.Deadline):
            guest.open_registered(fds.append, self.temp, os.O_RDONLY | os.O_DIRECTORY)
        self.assertEqual(fds, fake.opened)
        self.assertTrue(is_open(fds[0]))
        os.close(fds[0])
        self.assert_alarm_unblocked()

    def test_owned_closes_descriptor_when_deadline_lands_on_open(self):
        fake = AlarmingOpen()
        with mock.patch.object(guest.os, "open", fake), self.assertRaises(guest.Deadline):
            with guest.owned(self.temp, os.O_RDONLY | os.O_DIRECTORY):
                self.fail("the body must not run after the deadline")
        self.assert_all_closed(fake)
        self.assert_alarm_unblocked()

    def test_open_failure_restores_mask_and_keeps_errno(self):
        fds = []
        with self.assertRaises(FileNotFoundError):
            guest.open_registered(fds.append, self.temp + "/missing", os.O_RDONLY)
        self.assertEqual(fds, [])
        self.assert_alarm_unblocked()

    def test_alarm_flagged_during_block_leaves_alarm_unblocked(self):
        """The handler raises from pthread_sigmask after the block took effect."""
        real = signal.pthread_sigmask

        def late(how, mask):
            previous = real(how, mask)
            if how == signal.SIG_BLOCK and mask == guest.ALARM:
                guest.deadline()
            return previous
        with mock.patch.object(guest.signal, "pthread_sigmask", late), \
                mock.patch.object(guest.os, "open") as opened, self.assertRaises(guest.Deadline):
            guest.open_registered([].append, self.temp, os.O_RDONLY)
        opened.assert_not_called()
        self.assert_alarm_unblocked()

    def test_owned_without_alarm_yields_and_closes(self):
        with guest.owned(self.temp, os.O_RDONLY | os.O_DIRECTORY) as fd:
            self.assertTrue(is_open(fd))
        self.assertFalse(is_open(fd))
        self.assert_alarm_unblocked()


def case_request(case="sync"):
    return {"version": guest.VERSION, "run_id": "test", "boot_id": "boot",
            "provider_nonce": "provider",
            "manifest_sha256": hashlib.sha256(b"manifest").hexdigest(),
            "mounts": MOUNTS, "case": case, "seconds": guest.REQUEST_SECONDS_MIN}


class AdmissionTests(AlarmTestCase):
    """open_domains/main with the guest kernel boundary substituted."""

    def setUp(self):
        super().setUp()
        for name in ["m0", "m1"]:
            os.mkdir(os.path.join(self.temp, name))
        lines = mountinfo([(row["path"], "9p", row["tag"], row["mount_id"]) for row in MOUNTS])
        ids = {}
        local = {row["path"]: os.path.join(self.temp, "m" + str(i)) for i, row in enumerate(MOUNTS)}
        self.redirect = lambda path: local.get(path, path)

        def fd_mount(fd):
            return ids[fd]

        def remember(fake):
            # The fake's descriptors map to the admitted mount IDs in order.
            original = fake.__call__

            def call(path, flags, mode=0o777, *, dir_fd=None):
                fd = original(path, flags, mode, dir_fd=dir_fd)
                ids[fd] = next(row["mount_id"] for row in MOUNTS if row["path"] == path)
                return fd
            return call

        self.remember = remember
        self.patches = [
            mock.patch.object(guest, "read", side_effect=lambda path, _: boundary(lines)[path]),
            mock.patch.object(guest.os, "geteuid", return_value=0),
            mock.patch.object(guest.os.path, "realpath", side_effect=lambda path: path),
            mock.patch.object(guest, "fd_mount", side_effect=fd_mount),
            mock.patch.object(guest.os, "fstat", side_effect=lambda fd: types.SimpleNamespace(st_dev=fd)),
            mock.patch.object(guest.os, "readlink", return_value="user:[1]"),
        ]

    def run_admit(self, fake):
        roots, printed = [], io.StringIO()
        with contextlib.ExitStack() as stack:
            for patch in self.patches:
                stack.enter_context(patch)
            stack.enter_context(mock.patch.object(guest.os, "open", self.remember(fake)))
            stack.enter_context(contextlib.redirect_stdout(printed))
            try:
                guest.admit(case_request(), roots)
                failure = None
            except guest.Deadline as raised:
                failure = raised
        return roots, failure, [json.loads(line) for line in printed.getvalue().splitlines()]

    def test_admission_emits_each_step_in_order(self):
        fake = AlarmingOpen(trigger=lambda path: False, redirect=self.redirect)
        roots, failure, events = self.run_admit(fake)
        self.assertIsNone(failure)
        self.assertEqual(roots, fake.opened)
        steps = [(e["event"], e.get("stage"), e.get("domain")) for e in events]
        self.assertEqual(steps, [
            ("admission-step", "identity-checked", None),
            ("admission-step", "open-root", 0), ("admission-step", "stat-root", 0),
            ("admission-step", "root-admitted", 0),
            ("admission-step", "open-root", 1), ("admission-step", "stat-root", 1),
            ("admission-step", "root-admitted", 1),
            ("admitted", None, None)])
        self.assertEqual([e["path"] for e in events if e.get("stage") == "open-root"],
                         [row["path"] for row in MOUNTS])
        self.assertTrue(all(e["version"] == guest.VERSION and isinstance(e["monotonic_ns"], int)
                            for e in events))
        for fd in roots:
            os.close(fd)

    def test_deadline_on_second_root_open_leaves_both_fds_owned(self):
        fake = AlarmingOpen(trigger=lambda path: path == MOUNTS[1]["path"], redirect=self.redirect)
        roots, failure, events = self.run_admit(fake)
        self.assertIsInstance(failure, guest.Deadline)
        # Both descriptors are in the caller's list, still open for main to close.
        self.assertEqual(roots, fake.opened)
        self.assertEqual(len(roots), 2)
        self.assertTrue(all(is_open(fd) for fd in roots))
        self.assertEqual((events[-1]["stage"], events[-1]["domain"]), ("open-root", 1))
        for fd in roots:
            os.close(fd)

    def test_main_closes_root_fd_when_deadline_lands_on_open(self):
        fake = AlarmingOpen(redirect=self.redirect)
        stdin = io.TextIOWrapper(io.BytesIO(json.dumps(case_request()).encode()))
        printed = io.StringIO()
        with contextlib.ExitStack() as stack:
            for patch in self.patches:
                stack.enter_context(patch)
            stack.enter_context(mock.patch.object(guest.os, "open", self.remember(fake)))
            stack.enter_context(mock.patch.object(sys, "argv", ["guest"]))
            stack.enter_context(mock.patch.object(sys, "stdin", stdin))
            stack.enter_context(contextlib.redirect_stdout(printed))
            code = guest.main()
        events = [json.loads(line) for line in printed.getvalue().splitlines()]
        self.assertEqual(code, 1)
        self.assertEqual((events[-2]["event"], events[-2]["error"]), ("failure", "Deadline"))
        self.assertEqual((events[-1]["event"], events[-1]["syscall_success"]), ("terminal", False))
        self.assertNotIn("admitted", [event["event"] for event in events])
        self.assertEqual(len(fake.opened), 1)
        self.assert_all_closed(fake)
        self.assert_alarm_unblocked()


    def run_main(self, fake, close):
        stdin = io.TextIOWrapper(io.BytesIO(json.dumps(case_request()).encode()))
        printed = io.StringIO()
        with contextlib.ExitStack() as stack:
            for patch in self.patches:
                stack.enter_context(patch)
            stack.enter_context(mock.patch.object(guest.os, "open", self.remember(fake)))
            stack.enter_context(mock.patch.object(guest.os, "close", close))
            stack.enter_context(mock.patch.object(sys, "argv", ["guest"]))
            stack.enter_context(mock.patch.object(sys, "stdin", stdin))
            stack.enter_context(contextlib.redirect_stdout(printed))
            code = guest.main()
        return code, [json.loads(line) for line in printed.getvalue().splitlines()]

    def test_main_writes_terminal_when_root_close_raises(self):
        """by4 (zq3-r31 R31-1): closing a root on a blocked mount raised EACCES
        in main's finally, so no terminal line was written and the controller
        could only report remote state uncertain. The terminal is still the
        last line, records the close error and every other root is closed."""
        fake = AlarmingOpen(trigger=lambda path: path == MOUNTS[1]["path"], redirect=self.redirect)
        refused = []

        def close(fd):
            REAL_CLOSE(fd)  # Linux releases the descriptor even when close fails.
            if not refused:
                refused.append(fd)
                raise PermissionError(errno.EACCES, "Permission denied")

        code, events = self.run_main(fake, close)
        self.assertEqual(code, 1)
        self.assertEqual((events[-2]["event"], events[-2]["error"]), ("failure", "Deadline"))
        terminal = events[-1]
        self.assertEqual((terminal["event"], terminal["syscall_success"]), ("terminal", False))
        self.assertEqual(terminal["root_close_errors"],
                         [{"domain": 0, "error": "PermissionError", "errno": errno.EACCES}])
        self.assertEqual(refused, [fake.opened[0]])
        self.assertEqual(len(fake.opened), 2)
        self.assert_all_closed(fake)

    def test_successful_case_fails_when_root_close_raises(self):
        """A case that ran to completion still exits non-zero when a root
        close raised, and its terminal records the close error."""
        fake = AlarmingOpen(trigger=lambda path: False, redirect=self.redirect)
        refused = []

        def close(fd):
            REAL_CLOSE(fd)
            if not refused:
                refused.append(fd)
                raise PermissionError(errno.EACCES, "Permission denied")

        done = types.SimpleNamespace(children=set())
        with mock.patch.object(guest, "run_case", return_value=done):
            code, events = self.run_main(fake, close)
        self.assertEqual(code, 1)
        self.assertNotIn("failure", [event["event"] for event in events])
        terminal = events[-1]
        self.assertEqual((terminal["event"], terminal["syscall_success"], terminal["payload_retained"]),
                         ("terminal", True, True))
        self.assertEqual(terminal["root_close_errors"],
                         [{"domain": 0, "error": "PermissionError", "errno": errno.EACCES}])
        self.assertEqual(len(fake.opened), 2)
        self.assert_all_closed(fake)

    def test_successful_case_without_close_errors_exits_zero(self):
        """Negative: the same successful case with clean closes exits 0."""
        fake = AlarmingOpen(trigger=lambda path: False, redirect=self.redirect)
        done = types.SimpleNamespace(children=set())
        with mock.patch.object(guest, "run_case", return_value=done):
            code, events = self.run_main(fake, REAL_CLOSE)
        self.assertEqual(code, 0)
        self.assertEqual((events[-1]["event"], events[-1]["syscall_success"]), ("terminal", True))
        self.assertNotIn("root_close_errors", events[-1])
        self.assert_all_closed(fake)

    def test_terminal_without_close_errors_keeps_its_fields(self):
        """A terminal whose roots all closed carries exactly the prior fields."""
        printed = io.StringIO()
        with contextlib.redirect_stdout(printed):
            guest.terminal("case", None, True, types.SimpleNamespace(children=set()))
        terminal = json.loads(printed.getvalue())
        self.assertEqual(set(terminal), {"version", "event", "monotonic_ns", "action", "syscall_success",
                                         "payload_retained", "payload_released", "uncertain_children",
                                         "required_host_correlation", "acceptance", "publication"})


class DeadlineBoundTests(unittest.TestCase):
    """be4 (zq3-r14 R14-1): admission alarm < request deadline < dispatch bound."""

    def test_guest_and_controller_bounds_agree_and_are_ordered(self):
        from test_preparation import controller
        self.assertEqual(guest.ADMISSION_SECONDS, controller.ADMISSION_SECONDS)
        self.assertEqual((guest.REQUEST_SECONDS_MIN, guest.REQUEST_SECONDS_MAX),
                         (controller.REQUEST_SECONDS_MIN, controller.REQUEST_SECONDS_MAX))
        # One worst-case hfs syscall is about 90-120 s (docs/Test-automation.md).
        self.assertGreaterEqual(guest.ADMISSION_SECONDS, 120 + 30)
        self.assertLess(guest.ADMISSION_SECONDS, guest.REQUEST_SECONDS_MIN)
        self.assertLessEqual(guest.REQUEST_SECONDS_MIN, controller.STEP_SECONDS)
        self.assertLessEqual(controller.STEP_SECONDS, guest.REQUEST_SECONDS_MAX)
        plan = {"seconds": controller.PLAN_SECONDS_MIN}
        for seconds in [guest.REQUEST_SECONDS_MIN, controller.STEP_SECONDS, guest.REQUEST_SECONDS_MAX]:
            self.assertEqual(controller.dispatch_seconds(plan, {"seconds": seconds}),
                             seconds + controller.DISPATCH_MARGIN)

    def test_limit_arms_what_is_left_of_the_whole_deadline(self):
        request = case_request()
        armed = []
        with mock.patch.object(guest.signal, "alarm", armed.append), \
                mock.patch.object(guest.resource, "setrlimit"), \
                mock.patch.object(guest.time, "monotonic", return_value=1000.0):
            guest.limit(request, 1000.0 - 14.2)  # zq3-r14's T1 admission took ~14 s.
            guest.limit(request, 1000.0 - request["seconds"] - 5)  # Overrun: floor.
        self.assertEqual(armed, [request["seconds"] - 14, 1])

    def test_admission_bound_refuses_short_or_long_deadlines(self):
        for seconds in [10, 60, guest.REQUEST_SECONDS_MIN - 1, guest.REQUEST_SECONDS_MAX + 1]:
            request = dict(case_request(), seconds=seconds)
            with self.subTest(seconds=seconds), self.assertRaisesRegex(guest.Refused, "case deadline bound"):
                guest.admit_identity(request)

    def test_child_alarm_covers_one_worst_case_syscall(self):
        """be4: the credential child's alarm was 8 s; it runs hfs syscalls in T1."""
        self.assertGreaterEqual(guest.CHILD_SECONDS, guest.ADMISSION_SECONDS)
        # A maximal request deadline holds one full child, its 1 s reply slack
        # and the parent's reserve.
        self.assertLessEqual(guest.CHILD_SECONDS + 1 + guest.CHILD_RESERVE,
                             guest.REQUEST_SECONDS_MAX)
        now = 1000.0
        with mock.patch.object(guest.time, "monotonic", return_value=now):
            self.assertEqual(guest.Probe(case_request(), [], now + 240).child_seconds(),
                             guest.CHILD_SECONDS)
            # Capped by the request's time left minus the parent's reserve.
            self.assertEqual(guest.Probe(case_request(), [], now + 100.7).child_seconds(),
                             100 - guest.CHILD_RESERVE)
            with self.assertRaises(guest.Deadline):
                guest.Probe(case_request(), [], now + guest.CHILD_RESERVE + 0.5).child_seconds()

    def test_child_arms_its_alarm_and_parent_waits_past_it(self):
        """A real fork: the child reports the alarm it armed (signal.alarm(0))."""
        probe = guest.Probe(case_request(), [], time.monotonic() + 240)
        with contextlib.redirect_stdout(io.StringIO()):
            result, status = probe.child(lambda: signal.alarm(0))
        self.assertEqual(status, 0)
        self.assertIn(result["result"], {guest.CHILD_SECONDS, guest.CHILD_SECONDS - 1})
        self.assertEqual(probe.children, set())

    def test_main_arms_the_admission_alarm_first(self):
        armed = []
        stdin = io.TextIOWrapper(io.BytesIO(b"not json"))
        with mock.patch.object(guest.signal, "alarm", armed.append), \
                mock.patch.object(guest.signal, "signal"), \
                mock.patch.object(sys, "argv", ["guest"]), mock.patch.object(sys, "stdin", stdin), \
                contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(guest.main(), 1)
        self.assertEqual(armed, [guest.ADMISSION_SECONDS, 0])


class TwoRootsTestCase(AlarmTestCase):
    """Real local case syscalls; m0 and m1 are two fds on one local export.

    Both roots open the same directory, as both 9p domains see one export, so
    the cases' cross-domain reads through roots[1] find what m0 wrote.
    """

    def setUp(self):
        super().setUp()
        os.mkdir(os.path.join(self.temp, "m0"))
        self.roots = [REAL_OPEN(os.path.join(self.temp, "m0"), os.O_RDONLY | os.O_DIRECTORY)
                      for _ in range(2)]
        for fd in self.roots:
            self.addCleanup(os.close, fd)


class CaseDescriptorTests(TwoRootsTestCase):
    """A Deadline on any case open still closes every descriptor."""

    def run_case(self, case, trigger):
        fake = AlarmingOpen(trigger=trigger)
        probe = guest.Probe(case_request(case), self.roots)
        with mock.patch.object(guest.os, "open", fake), \
                contextlib.redirect_stdout(io.StringIO()), self.assertRaises(guest.Deadline):
            guest.CASES[case](probe)
        self.assert_all_closed(fake)
        self.assert_alarm_unblocked()
        return fake

    def test_deadline_on_leaf_open_closes_leaf(self):
        fake = self.run_case("sync", lambda path: path == "zq3-test-sync")
        self.assertEqual(len(fake.opened), 1)

    def test_deadline_on_payload_open_closes_payload_and_leaf(self):
        for case, name in [("credentials", "group"), ("sync", "dsync"), ("sync", "mapped"), ("metadata", "original"),
                           ("metadata", "unlinked"), ("namespace", "namespace"),
                           ("mapped-pressure", "full")]:
            with self.subTest(case=case, name=name):
                leaf = os.path.join(self.temp, "m0", "zq3-test-" + case)
                try:
                    fake = self.run_case(case, lambda path, n=name: path == n)
                    self.assertGreaterEqual(len(fake.opened), 2)
                finally:
                    # A failing subtest must not leave the leaf (EEXIST next time).
                    shutil.rmtree(leaf, ignore_errors=True)

    def test_deadline_on_cross_domain_canary_open_closes_all(self):
        fake = self.run_case("mapped-pressure", lambda path: path.endswith("/full"))
        self.assertEqual(len(fake.opened), 3)

    def test_deadline_on_quiesce_root_open_records_timeout_and_closes(self):
        fake = AlarmingOpen()
        probe = guest.Probe(step_request("quiesce"), [])
        printed = io.StringIO()
        mount = {"index": 0, "path": os.path.join(self.temp, "m0"), "present": True}
        with mock.patch.object(guest.os, "open", fake), contextlib.redirect_stdout(printed), \
                self.assertRaises(guest.Deadline):
            guest.sync_domain(probe, mount)
        last = json.loads(printed.getvalue().splitlines()[-1])
        self.assertEqual((last["event"], last["operation"], last["timeout"]),
                         ("reply", "open-root-quiesce", True))
        self.assert_all_closed(fake)

    def test_deadline_on_after_loss_create_closes_marker(self):
        fake = AlarmingOpen(trigger=lambda path: path.endswith("after-loss"))
        probe = guest.Probe(step_request("after-loss"), [])
        mounts = [{"index": 0, "path": "", "present": False},
                  {"index": 1, "path": os.path.join(self.temp, "m0"), "present": True}]
        with mock.patch.object(guest.os, "open", fake), \
                contextlib.redirect_stdout(io.StringIO()), self.assertRaises(guest.Deadline):
            guest.after_loss(probe, mounts)
        self.assertEqual(len(fake.opened), 1)
        self.assert_all_closed(fake)
        # The marker stays as evidence; only its descriptor is closed.
        self.assertTrue(os.path.exists(os.path.join(self.temp, "m0", "zq3-test-after-loss")))

    def test_deadline_on_retention_opens_closes_them(self):
        """Run directory, record create and record read each close on a deadline."""
        os.mkdir(os.path.join(self.temp, "local"))
        run = os.path.join(self.temp, "local", "hfs-zq3-test")
        os.mkdir(run, 0o700)
        for name, value in [("RUN_PARENT", os.path.join(self.temp, "local", "hfs-zq3-")),
                            ("TRUSTED_UID", os.geteuid())]:
            patcher = mock.patch.object(guest, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        # No roots: the stand-in run directory shares the temp filesystem with
        # m0, which run_directory would rightly refuse as a tested domain.
        retention = guest.Retention(guest.Probe(case_request("sync"), []))
        for target, action in [(run, lambda: retention.write_record({"version": "x"})),
                               ("release-sync.json", lambda: retention.write_record({"version": "x"}))]:
            with self.subTest(target=target):
                fake = AlarmingOpen(trigger=lambda path, t=target: path == t)
                with mock.patch.object(guest.os, "open", fake), self.assertRaises(guest.Deadline):
                    action()
                self.assert_all_closed(fake)
        with open(os.path.join(run, "release-sync.json"), "rb") as stream:
            self.assertEqual(stream.read(), b"")
        os.chmod(os.path.join(run, "release-sync.json"), 0o600)
        fake = AlarmingOpen(trigger=lambda path: path == "release-sync.json")

        def read_record():
            with retention.run_directory() as fd:
                return retention.read_record(fd)
        with mock.patch.object(guest.os, "open", fake), self.assertRaises(guest.Deadline):
            read_record()
        self.assertEqual(len(fake.opened), 2)
        self.assert_all_closed(fake)

    def test_quiesce_root_without_alarm_records_open_and_syncfs(self):
        probe = guest.Probe(step_request("quiesce"), [])
        mount = {"index": 0, "path": os.path.join(self.temp, "m0"), "present": True}
        with contextlib.redirect_stdout(io.StringIO()):
            row = guest.sync_domain(probe, mount)
        self.assertEqual(row, {"index": 0, "open_errno": 0, "syncfs_errno": 0})


class CaseSyscallNamingTests(TwoRootsTestCase):
    """yf4 (zq3-r18): each parent hfs syscall of a case is one recorded call,
    so a failure's last reply event names the syscall and its errno."""

    def events(self, case, patches=()):
        probe = guest.Probe(case_request(case), self.roots)
        printed = io.StringIO()
        with contextlib.ExitStack() as stack:
            for name, effect in patches:
                stack.enter_context(mock.patch.object(guest.os, name, side_effect=effect))
            stack.enter_context(contextlib.redirect_stdout(printed))
            try:
                guest.CASES[case](probe)
            except OSError:
                pass
        return [json.loads(line) for line in printed.getvalue().splitlines()]

    def invoked(self, events):
        return [event["operation"] for event in events if event["event"] == "invoke"]

    def test_sync_records_every_parent_syscall_in_order(self):
        file_calls = ["create-exclusive", "pwrite", "fdatasync", "fsync", "pread"]
        self.assertEqual(self.invoked(self.events("sync")),
                         ["mkdir-exclusive", "open-leaf", *file_calls * 3, "directory-fsync",
                          "create-exclusive", "ftruncate", "mmap", "MS_SYNC", "mapped-fsync", "pread"])

    def test_metadata_records_cross_domain_stat_and_reads(self):
        self.assertEqual(self.invoked(self.events("metadata")),
                         ["mkdir-exclusive", "open-leaf", "create-exclusive", "pwrite", "rename",
                          "hardlink", "truncate", "stat-cross-domain", "directory-fsync",
                          "create-exclusive", "unlink-open", "pwrite", "fsync-open-unlinked", "pread"])

    def test_refused_fchown_names_itself(self):
        """The zq3-r18 R18-1 shape: a chown refused with EOPNOTSUPP."""
        refused = OSError(guest.errno.EOPNOTSUPP, "refused")
        events = self.events("credentials", [("fchown", refused)])
        last = events[-1]
        self.assertEqual((last["event"], last["operation"], last["errno"]),
                         ("reply", "fchown", guest.errno.EOPNOTSUPP))
        self.assertEqual(self.invoked(events),
                         ["mkdir-exclusive", "open-leaf", "fchmod-leaf", "create-exclusive", "fchown"])
        self.assertEqual(events[-2]["args"], {"name": "group", "uid": 41002, "gid": 42002})

    def test_refused_open_names_itself(self):
        real = os.open

        def refuse_payload(path, *args, **kwargs):
            if path == "ordinary":
                raise OSError(guest.errno.EACCES, "refused")
            return real(path, *args, **kwargs)

        events = self.events("sync", [("open", refuse_payload)])
        self.assertEqual((events[-1]["operation"], events[-1]["errno"]),
                         ("create-exclusive", guest.errno.EACCES))
        self.assertEqual(events[-2]["args"], {"name": "ordinary", "open_flags": 0})


class ChildSyscallNamingTests(TwoRootsTestCase):
    """9n4 (zq3-r23 R23-1): a child's failure names the syscall that failed.

    r23's 1024-group child reported only `[Errno 28] ... 'group-tail'`; the
    case logic implied its open, but the evidence did not say so. Real forks
    on a local directory, as in the yf4 tests above.
    """

    def child(self, action):
        probe = guest.Probe(case_request("credentials"), self.roots, time.monotonic() + 240)
        printed = io.StringIO()
        with contextlib.redirect_stdout(printed):
            result, status = probe.child(action)
        event = json.loads(printed.getvalue().splitlines()[-1])
        self.assertEqual(event["observed"], result)
        return result, status

    def test_failed_open_names_open(self):
        result, status = self.child(lambda: guest.read_child(self.roots[0], "missing"))
        self.assertNotEqual(status, 0)
        self.assertEqual((result["syscall"], result["errno"]), ("open", guest.errno.ENOENT))

    def test_failed_read_names_read(self):
        with open(os.path.join(self.temp, "m0", "present"), "w") as handle:
            handle.write("present")
        parent, real_read = os.getpid(), os.read

        def refuse_in_child(fd, count):
            # The parent reads the child's reply pipe through the same os.read.
            if os.getpid() == parent:
                return real_read(fd, count)
            raise OSError(guest.errno.ENOSPC, "No space left on device")

        with mock.patch.object(guest.os, "read", side_effect=refuse_in_child):
            result, status = self.child(lambda: guest.read_child(self.roots[0], "present"))
        self.assertNotEqual(status, 0)
        self.assertEqual((result["syscall"], result["errno"]), ("read", guest.errno.ENOSPC))

    def test_success_names_no_syscall(self):
        with open(os.path.join(self.temp, "m0", "present"), "w") as handle:
            handle.write("present")
        result, status = self.child(lambda: guest.read_child(self.roots[0], "present"))
        self.assertEqual((status, result["result"]), (0, "present"))
        self.assertNotIn("syscall", result)

    def test_failure_before_any_named_syscall_is_null(self):
        """An action without a named step (or failing before it) says so."""
        def refuse():
            raise guest.Refused("no syscall yet")
        result, status = self.child(refuse)
        self.assertNotEqual(status, 0)
        self.assertIsNone(result["syscall"])

    def test_refusal_detail_names_the_child_syscall(self):
        """The parent's refusal carries the child's syscall and errno."""
        self.assertEqual(guest.child_cause({"error": "OSError", "errno": 28, "syscall": "open"}),
                         " (child open errno 28)")
        self.assertEqual(guest.child_cause({"uid": 0, "result": "ok"}), "")


if __name__ == "__main__":
    unittest.main()

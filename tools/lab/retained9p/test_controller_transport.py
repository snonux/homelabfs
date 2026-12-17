#!/usr/bin/env python3
"""Local tests of the controller's guest SSH keepalive and transport evidence (R33-1).

No SSH, no network and no lab: the "transport" is a local Python child that
behaves like an SSH session which completes, loses its server (OpenSSH's exit
255 with its "not responding" line) or outlives the local deadline.
"""
import contextlib
import io
import json
from pathlib import Path
import re
import shlex
import sys
import tempfile
import unittest
from unittest import mock

from test_preparation import batch_fixture, controller, guest_stdout

# Anything a release token (64 hex) or another digest could leave behind.
TOKEN_SHAPED = re.compile(rb"[0-9A-Fa-f]{32,}")
LOSS_LINE = "Timeout, server 10.20.0.123 not responding."
TOKEN = "f" * 16 + "0123456789abcdef" * 3


def keepalive(argv):
    """(ServerAliveInterval, ServerAliveCountMax) as the argv gives them."""
    options = dict(arg[2:].split("=", 1) for arg in argv
                   if arg.startswith("-oServerAlive"))
    return int(options["ServerAliveInterval"]), int(options["ServerAliveCountMax"])


def child(root, body):
    """A local stand-in transport: reads the request, then runs `body`."""
    script = root / "transport.py"
    script.write_text("import os, sys, time\nsys.stdin.buffer.read()\n" + body)
    return [sys.executable, "-I", str(script)]


def write_out(text):
    return "os.write(1, %r)\n" % text.encode()


def write_err(text):
    return "os.write(2, %r)\n" % text.encode()


def progress_lines(*events):
    return "".join(json.dumps({"version": "v", "monotonic_ns": 10**9 * (i + 1), **event}) + "\n"
                   for i, event in enumerate(events))


class KeepaliveTests(unittest.TestCase):
    """OpenSSH sends a keepalive after ServerAliveInterval seconds with no data
    from the server and drops the session once ServerAliveCountMax of them
    went unanswered: a pause shorter than interval * count always survives,
    and a dead server is declared lost by interval * (count + 1)."""

    def argvs(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            _, plan, _ = batch_fixture(root)
            argv = controller.invocation(plan, root, b"print(1)\n")
        jump = shlex.split(next(arg.split("=", 1)[1] for arg in argv
                                if arg.startswith("-oProxyCommand=")))
        return {"guest": argv, "jump": jump}

    def test_argv_keepalive_tolerates_pauses_shorter_than_interval_times_count(self):
        # Arithmetic over the argv values OpenSSH receives; no SSH runs here.
        for name, argv in self.argvs().items():
            interval, count = keepalive(argv)
            tolerated = interval * count
            # R33-1's drop was a 3 to 6 s unanswered keepalive; zq3-r33's
            # recalls cost about 6-7 s (longest recorded 6.749 s) and the
            # longest recorded view wait about 14 s.
            for pause in [3, 6, 6.749, 14, 30]:
                with self.subTest(target=name, pause=pause):
                    self.assertLess(pause, tolerated)

    def test_loss_is_declared_well_inside_every_case_deadline(self):
        shortest = controller.STEP_SECONDS + controller.DISPATCH_MARGIN  # 195 s
        for name, argv in self.argvs().items():
            interval, count = keepalive(argv)
            declared = interval * (count + 1)
            with self.subTest(target=name):
                # At most half the shortest dispatch, so a dead transport is
                # still told apart from the local deadline, and inside the
                # run sheet's 215 s Phase 9 budget.
                self.assertLessEqual(declared, shortest // 2)
                self.assertLess(declared, 215)

    def test_controller_records_the_keepalive_it_passes(self):
        argv = self.argvs()["guest"]
        self.assertEqual(keepalive(argv), (controller.KEEPALIVE_INTERVAL,
                                           controller.KEEPALIVE_COUNT))


class ProjectionTests(unittest.TestCase):
    """project_progress itself: the allowlist and the string filter."""

    def test_token_shaped_and_overlong_strings_are_dropped(self):
        hex64 = "0123456789abcdef" * 4
        event = {"event": hex64, "operation": hex64.upper(), "stage": "s" * 65,
                 "step": "quiesce", "sequence": 9, "errno": None}
        self.assertEqual(controller.project_progress(event),
                         {"step": "quiesce", "sequence": 9, "errno": None})

    def test_each_string_rule_alone_drops_its_value(self):
        hex32 = "a" * 32  # token-shaped yet a valid word of 32 characters
        self.assertTrue(controller.PROGRESS_WORD.fullmatch(hex32))
        for field, value in [("event", hex32), ("operation", "AB" * 20), ("stage", "s" * 65),
                             ("step", "two words"), ("error", "")]:
            with self.subTest(field=field):
                self.assertEqual(controller.project_progress({field: value}), {})

    def test_types_are_exact_and_other_fields_are_never_copied(self):
        event = {"event": "invoke", "sequence": True, "errno": "2", "syscall_success": 1,
                 "release_token": "short", "args": {"a": 1}, "detail": "x", "leaf": "l"}
        self.assertEqual(controller.project_progress(event), {"event": "invoke"})
        self.assertEqual(controller.project_progress({"syscall_success": False, "errno": 5}),
                         {"syscall_success": False, "errno": 5})


class TransportEvidenceTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)

    def evidence(self, folder):
        raw = (folder / "transport.json").read_bytes()
        self.assertIsNone(TOKEN_SHAPED.search(raw), raw)
        self.assertNotIn(TOKEN.encode(), raw)
        return json.loads(raw)

    def run_probe(self, body):
        """The real probe path with the SSH invocation replaced by `body`."""
        path, plan, probe = batch_fixture(self.root)
        output = self.root / "run"
        argv = child(self.root, body)
        with mock.patch.object(controller, "GUEST", probe), \
                mock.patch.object(controller, "invocation", return_value=argv), \
                contextlib.redirect_stdout(io.StringIO()):
            code = controller.probe(path, controller.digest(path.read_bytes()), output)
        return code, plan, output

    def test_success_writes_token_free_evidence(self):
        _, plan, _ = batch_fixture(self.root)
        text = guest_stdout(plan["requests"][0])
        self.assertIn('"release_token"', text)
        code, _, output = self.run_probe(write_out(text))
        self.assertEqual(code, 0)
        state = json.loads((output / "state.json").read_bytes())
        self.assertEqual(state["cases"][0]["state"], "payload-retained-awaiting-correlation")
        record = self.evidence(output / "credentials")
        self.assertEqual(record["version"], controller.TRANSPORT_VERSION)
        self.assertEqual(record["outcome"], "exited")
        self.assertEqual(record["returncode"], 0)
        self.assertIsNone(record["signal"])
        self.assertFalse(record["ssh_error_exit"])
        self.assertFalse(record["killed_by_controller"])
        self.assertEqual(record["stdout_events"], 2)
        self.assertEqual(record["last_progress"]["event"], "terminal")
        self.assertTrue(record["last_progress"]["syscall_success"])
        self.assertGreaterEqual(record["seconds_dispatch_to_end"], 0)
        self.assertEqual(record["keepalive"]["interval_seconds"], controller.KEEPALIVE_INTERVAL)

    def test_transport_loss_stays_uncertain_and_is_diagnosable(self):
        retained = {"event": "payload-retained", "leaf": "zq3-test-credentials",
                    "release_token": TOKEN, "inventory": {"leaf": TOKEN}}
        body = (write_out(progress_lines({"event": "admitted"}, retained,
                                         {"event": "invoke", "sequence": 7, "operation": "msync",
                                          "args": {"secret": TOKEN}})) +
                write_err("Warning: noise " + TOKEN + "\n" + LOSS_LINE + "\n") +
                "time.sleep(0.2)\nsys.exit(255)\n")
        code, _, output = self.run_probe(body)
        self.assertEqual(code, 1)
        state = json.loads((output / "state.json").read_bytes())
        # Lost transport: uncertain, recorded as an error, never replayed.
        self.assertEqual(state["cases"][0]["state"], "dispatching-uncertain")
        self.assertIn("uncertain", state["error"])
        record = self.evidence(output / "credentials")
        self.assertEqual(record["outcome"], "exited")
        self.assertEqual(record["returncode"], 255)
        self.assertTrue(record["ssh_error_exit"])
        self.assertEqual(record["stderr_last_line"], LOSS_LINE)
        self.assertEqual(record["stdout_events"], 3)
        self.assertEqual(record["last_progress"],
                         {"event": "invoke", "sequence": 7, "operation": "msync"})
        self.assertAlmostEqual(record["guest_seconds_first_to_last_event"], 2.0)
        self.assertGreaterEqual(record["seconds_dispatch_to_end"], 0.2)
        self.assertGreaterEqual(record["seconds_silent_before_end"], 0.1)
        # The token stayed in the private stdout.log only.
        self.assertIn(TOKEN.encode(), (output / "credentials" / "stdout.log").read_bytes())

    def test_timeout_writes_evidence_and_kills_only_the_local_child(self):
        folder = self.root / "case"
        folder.mkdir()
        body = (write_out(progress_lines({"event": "reply", "sequence": 3, "operation": "fsync",
                                          "errno": 0})) +
                write_out('{"event":"invoke","sequence":4,') +  # torn last line
                "time.sleep(30)\n")
        with self.assertRaisesRegex(TimeoutError, "uncertain"):
            controller.bounded_child(child(self.root, body), {}, folder, 1)
        record = self.evidence(folder)
        self.assertEqual(record["outcome"], "timeout")
        self.assertTrue(record["killed_by_controller"])
        self.assertEqual(record["signal"], "SIGTERM")
        self.assertIn("uncertain", record["error"])
        self.assertEqual(record["stdout_events"], 1)
        self.assertEqual(record["last_progress"],
                         {"event": "reply", "sequence": 3, "operation": "fsync", "errno": 0})
        self.assertGreaterEqual(record["seconds_dispatch_to_end"], 0.9)

    def test_token_shaped_values_never_reach_the_evidence(self):
        folder = self.root / "case"
        folder.mkdir()
        events = [{"event": "failure", "error": "Refused", "detail": "token " + TOKEN},
                  {"event": "payload-retained", "release_token": TOKEN, "leaf": TOKEN},
                  # Last, so last_progress is this event's projection.
                  {"event": TOKEN, "operation": TOKEN.upper(), "stage": "x" * 65,
                   "step": "quiesce"}]
        body = write_out(progress_lines(*events)) + write_err(TOKEN + "\n") + "sys.exit(1)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertEqual(record["last_progress"], {"step": "quiesce"})
        self.assertNotIn(TOKEN, record["stderr_last_line"])
        self.assertEqual(record["returncode"], 1)
        # Only OpenSSH's own 255 is an SSH error exit; the guest's 1 is not.
        self.assertFalse(record["ssh_error_exit"])

    def test_failed_evidence_write_after_clean_exit_fails_closed(self):
        folder = self.root / "case"
        folder.mkdir()
        actual = controller.persist

        def refuse_transport(path, value):
            if path.name == "transport.json":
                raise OSError("evidence disk full")
            actual(path, value)

        with mock.patch.object(controller, "persist", side_effect=refuse_transport):
            with self.assertRaisesRegex(OSError, "evidence disk full"):
                controller.bounded_child(child(self.root, "sys.exit(0)\n"), {}, folder, 3)

    def test_signal_without_enum_name_is_recorded_by_number(self):
        unnamed = next(n for n in range(1, 65) if n not in {s.value for s in controller.signal.Signals})
        self.assertEqual(controller.signal_name(-unnamed), str(unnamed))
        self.assertEqual(controller.signal_name(-15), "SIGTERM")
        self.assertIsNone(controller.signal_name(0))
        self.assertIsNone(controller.signal_name(255))
        self.assertIsNone(controller.signal_name(None))

    def test_unparsable_and_overlong_stdout_is_counted_not_copied(self):
        folder = self.root / "case"
        folder.mkdir()
        body = (write_out("not json " + TOKEN + "\n") +
                write_out("x" * (controller.PROGRESS_LINE_LIMIT + 10) + "\n"))
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertEqual(record["stdout_events"], 2)
        self.assertEqual(record["last_progress"], {"event": "<unparsed>"})

    def test_hostile_stdout_never_ends_a_healthy_dispatch(self):
        folder = self.root / "case"
        folder.mkdir()
        nested = "[" * 30000 + "]" * 30000  # One chunk, deeper than json's recursion limit.
        body = write_out(nested + "\n" + "{" * 10 + "\n") + "sys.exit(0)\n"
        result = controller.bounded_child(child(self.root, body), {}, folder, 3)
        self.assertEqual(result["returncode"], 0)
        record = self.evidence(folder)
        self.assertEqual(record["outcome"], "exited")
        self.assertEqual(record["stdout_events"], 2)
        self.assertEqual(record["last_progress"], {"event": "<unparsed>"})

    def test_release_failure_names_syscall_role_and_errno(self):
        """R34-1: the failing release syscall survives the terminal event.

        r34's transport.json kept only last_progress, the terminal; the
        failure (BlockingIOError errno 11 on 'sync') was in stdout.log only.
        The release never retries (task 225 round 1), so the EAGAIN is the
        failure itself, with its guest wall-clock instant.
        """
        folder = self.root / "release"
        folder.mkdir()
        events = [{"event": "invoke", "sequence": 4, "operation": "unlink-released-payload",
                   "args": {"name": "sync"}},
                  {"event": "reply", "sequence": 4, "operation": "unlink-released-payload",
                   "errno": 11},
                  {"event": "failure", "error": "BlockingIOError", "errno": 11,
                   "detail": "[Errno 11] Resource temporarily unavailable: 'sync' " + TOKEN,
                   "syscall": "unlink", "role": "payload", "record_consumed": True,
                   "payload_index": 1, "wall_ns": 1_800_000_000_123_456_789},
                  {"event": "terminal", "action": "release", "syscall_success": False,
                   "release_token": TOKEN}]
        body = write_out(progress_lines(*events)) + "sys.exit(1)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertEqual(record["last_progress"],
                         {"event": "terminal", "syscall_success": False})
        self.assertEqual(record["last_failure"],
                         {"event": "failure", "error": "BlockingIOError", "errno": 11,
                          "syscall": "unlink", "role": "payload", "record_consumed": True,
                          "payload_index": 1, "wall_ns": 1_800_000_000_123_456_789})
        self.assertEqual(record["last_failed_reply"],
                         {"event": "reply", "sequence": 4,
                          "operation": "unlink-released-payload", "errno": 11})
        self.assertNotIn("release_retries", record)

    def test_no_failure_records_null(self):
        folder = self.root / "case"
        folder.mkdir()
        body = write_out(progress_lines({"event": "reply", "sequence": 1, "operation": "x",
                                         "errno": 0})) + "sys.exit(0)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertIsNone(record["last_failure"])
        self.assertIsNone(record["last_failed_reply"])

    def test_failed_reply_and_failure_carry_their_guest_monotonic_ns(self):
        """s35: an errno can be timed against a recall from transport.json.

        r37's create-exclusive reply carried errno 11 about 8.4 s before the
        failure event; only stdout.log (release tokens) held the reply's time.
        """
        folder = self.root / "release"
        folder.mkdir()
        events = [{"event": "reply", "sequence": 2, "operation": "create-exclusive",
                   "errno": 11, "monotonic_ns": 5_000_000_001},
                  {"event": "failure", "error": "BlockingIOError", "errno": 11,
                   "wall_ns": 1_800_000_000_000_000_000, "monotonic_ns": 13_400_000_002},
                  {"event": "terminal", "syscall_success": False, "monotonic_ns": 13_500_000_000,
                   "release_token": TOKEN}]
        body = "".join(write_out(json.dumps(event) + "\n") for event in events) + "sys.exit(1)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertEqual(record["last_failed_reply_monotonic_ns"], 5_000_000_001)
        self.assertEqual(record["last_failure_monotonic_ns"], 13_400_000_002)
        self.assertEqual(record["monotonic_ns_absent"], {})
        # The projections themselves stay as before: only the two integers are added.
        self.assertNotIn("monotonic_ns", record["last_failed_reply"])
        self.assertNotIn("monotonic_ns", record["last_failure"])

    def test_token_shaped_fields_of_a_failed_reply_never_leak(self):
        folder = self.root / "case"
        folder.mkdir()
        reply = {"event": "reply", "sequence": 9, "operation": "open", "errno": 5,
                 "monotonic_ns": 7_000_000_000, "release_token": TOKEN,
                 "token": TOKEN.upper(), "detail": "x " + TOKEN, "args": {"k": TOKEN}}
        body = write_out(json.dumps(reply) + "\n") + "sys.exit(1)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)  # Asserts no token-shaped run anywhere.
        self.assertEqual(record["last_failed_reply_monotonic_ns"], 7_000_000_000)
        self.assertEqual(record["last_failed_reply"],
                         {"event": "reply", "sequence": 9, "operation": "open", "errno": 5})

    def test_absent_or_invalid_monotonic_ns_is_null_with_a_reason(self):
        folder = self.root / "case"
        folder.mkdir()
        # A token-shaped string, a negative, a bool and a float: never copied.
        for index, bad in enumerate([TOKEN, -1, True, 1.5e9]):
            with self.subTest(bad=bad):
                case = folder / str(index)
                case.mkdir()
                events = [{"event": "reply", "operation": "x", "errno": 5, "monotonic_ns": bad},
                          {"event": "failure", "error": "OSError"}]
                body = "".join(write_out(json.dumps(e) + "\n") for e in events) + "sys.exit(1)\n"
                controller.bounded_child(child(self.root, body), {}, case, 3)
                record = self.evidence(case)
                self.assertIsNone(record["last_failed_reply_monotonic_ns"])
                self.assertIsNone(record["last_failure_monotonic_ns"])
                self.assertEqual(record["monotonic_ns_absent"],
                                 {"last_failed_reply": "event carried no non-negative integer monotonic_ns",
                                  "last_failure": "event carried no non-negative integer monotonic_ns"})

    def test_zero_monotonic_ns_is_a_valid_stamp(self):
        # Non-negative, not positive: 0 is copied, never turned into null.
        with self.subTest(monotonic_ns=0):
            folder = self.root / "zero"
            folder.mkdir()
            events = [{"event": "reply", "operation": "x", "errno": 5, "monotonic_ns": 0},
                      {"event": "failure", "error": "OSError", "monotonic_ns": 0}]
            body = "".join(write_out(json.dumps(e) + "\n") for e in events) + "sys.exit(1)\n"
            controller.bounded_child(child(self.root, body), {}, folder, 3)
            record = self.evidence(folder)
            self.assertEqual(record["last_failed_reply_monotonic_ns"], 0)
            self.assertEqual(record["last_failure_monotonic_ns"], 0)
            self.assertEqual(record["monotonic_ns_absent"], {})

    def test_a_later_unstamped_failure_does_not_keep_an_older_time(self):
        folder = self.root / "case"
        folder.mkdir()
        events = [{"event": "failure", "error": "OSError", "monotonic_ns": 1_000},
                  {"event": "failure", "error": "Refused"}]
        body = "".join(write_out(json.dumps(e) + "\n") for e in events) + "sys.exit(1)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertEqual(record["last_failure"], {"event": "failure", "error": "Refused"})
        self.assertIsNone(record["last_failure_monotonic_ns"])

    def test_no_failure_gives_null_times_and_says_why(self):
        folder = self.root / "case"
        folder.mkdir()
        body = write_out(progress_lines({"event": "reply", "operation": "x", "errno": 0})) + \
            "sys.exit(0)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertIsNone(record["last_failed_reply_monotonic_ns"])
        self.assertIsNone(record["last_failure_monotonic_ns"])
        self.assertEqual(record["monotonic_ns_absent"],
                         {"last_failed_reply": "no failed reply event",
                          "last_failure": "no failure event"})

    def test_token_shaped_release_tags_are_dropped(self):
        event = {"event": "failure", "syscall": TOKEN, "role": "a" * 40, "error": "OSError",
                 "record_consumed": "yes", "wall_ns": True, "payload_index": 1.0}
        self.assertEqual(controller.project_progress(event),
                         {"event": "failure", "error": "OSError"})


if __name__ == "__main__":
    unittest.main()

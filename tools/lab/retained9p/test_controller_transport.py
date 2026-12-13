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

    def test_pause_shorter_than_tolerance_keeps_the_session(self):
        for name, argv in self.argvs().items():
            interval, count = keepalive(argv)
            tolerated = interval * count
            # R33-1's drop was a 3 to 6 s unanswered keepalive; recalls cost
            # 4-5 s and the longest recorded view wait about 14 s.
            for pause in [3, 6, 14, 30]:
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
                  {"event": TOKEN, "operation": TOKEN.upper(), "stage": "x" * 65},
                  {"event": "payload-retained", "release_token": TOKEN, "leaf": TOKEN}]
        body = write_out(progress_lines(*events)) + write_err(TOKEN + "\n") + "sys.exit(1)\n"
        controller.bounded_child(child(self.root, body), {}, folder, 3)
        record = self.evidence(folder)
        self.assertEqual(record["last_progress"], {"event": "payload-retained"})
        self.assertNotIn(TOKEN, record["stderr_last_line"])
        self.assertEqual(record["returncode"], 1)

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


if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
"""Local tests of the zq3 pre-window dispatch rehearsal (rehearsal.py, task 025).

No SSH, network, lab or key. The pinned `ssh` is a local stand-in that plays
the remote side: Rocky's guest.py refusing the rehearsal request at its boot
check, the hold program staying silent, the forced-command phase probe, or a
lost transport. One test runs the REAL guest.py bytes with the rehearsal
request (as root on Linux only) to pin where guest.py refuses it.
"""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
LAB = REPO / "docs" / "lab"
PROBE = REPO / "internal" / "controlledruntime" / "probe" / "installed.py"


def module(name, filename):
    spec = importlib.util.spec_from_file_location(name, HERE / filename)
    result = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(result)
    return result


rehearsal = module("rehearsal_under_test", "rehearsal.py")
fill = rehearsal.fill_module()
controller = fill.controller
guest = module("rehearsal_guest", "guest.py")
observer_key = module("rehearsal_observer_key", "observer_key.py")
sha = controller.digest
SESSIONS = ["0" * 31 + "a", "0" * 31 + "b"]
TOKEN = "0123456789abcdef" * 4

# The remote side, chosen per test through fake.json beside the fixture (the
# phase probe runs ssh with only PATH and LC_ALL, as the runtime does).
# Records its argv and the request it read (one JSON line per call).
FAKE_SSH = r'''
import json, os, sys, time
config = json.load(open(CONFIG))
mode = config["mode"]
remote = sys.argv[-1]
request = b"" if "installed-observation" in remote else sys.stdin.buffer.read()
with open(config["log"], "a") as log:
    log.write(json.dumps({"argv": sys.argv[1:], "request": request.decode()}) + "\n")
def out(**event):
    print(json.dumps({"version": "v", "monotonic_ns": time.monotonic_ns(), **event}), flush=True)
HOLD = "homelabfs-retained9p-rehearsal-hold/1"
if "installed-observation" in remote:  # the phase probe
    if mode == "lost":
        sys.stderr.write("Timeout, server 10.20.0.123 not responding.\n"); sys.exit(255)
    if mode == "observer":
        sys.stderr.write("observer refused: only exact runtime installed/phase observations allowed\n"); sys.exit(1)
    if mode == "slow":
        time.sleep(5); sys.exit(0)
    if mode == "observed":
        print("{}"); sys.exit(0)
    if mode == "other-traceback":
        sys.stderr.write("Traceback (most recent call last):\nKeyError: 'x'\n"); sys.exit(1)
    sys.stderr.write("Traceback (most recent call last):\n  File \"<string>\", line 57\nValueError: running kernel mismatch\n")
    sys.exit(1)
if "rehearsal-hold" in remote:
    seconds = json.loads(request)["seconds"]
    if mode == "hold-lost":
        sys.stderr.write("Timeout, server 10.20.0.123 not responding.\n"); sys.exit(255)
    out(version=HOLD, event="terminal", slept_seconds=seconds if mode != "hold-short" else 1)
    sys.exit(0)
if mode in ("ok", "hold-lost", "hold-short"):
    out(event="failure", error="Refused", detail="guest boot changed", errno=None)
    out(event="terminal", action="case", syscall_success=False, payload_retained=False)
    sys.exit(1)
if mode == "root":
    out(event="failure", error="Refused", detail="trusted Linux guest root required", errno=None)
    out(event="terminal", action="case", syscall_success=False, payload_retained=False)
    sys.exit(1)
if mode == "lost":
    sys.stderr.write("Timeout, server 10.20.0.123 not responding.\n"); sys.exit(255)
if mode == "token":
    out(event="payload-retained", release_token="%s")
    out(event="terminal", action="case", syscall_success=True, payload_retained=True)
    sys.exit(0)
''' % TOKEN


def fake_ssh(root, path):
    """The stand-in ssh, bound to root/fake.json."""
    path.write_text("#!" + sys.executable + "\nCONFIG = %r\n" % str(root / "fake.json") + FAKE_SSH)
    path.chmod(0o700)


def template_fixture(root, change=None):
    """A reviewed-shape controller batch template with Phase 8 placeholders."""
    ssh, host, guest_pin = root / "ssh", root / "host-pin", root / "guest-pin"
    fake_ssh(root, ssh)
    host.write_bytes((LAB / "f3-host-known_hosts").read_bytes())
    guest_pin.write_bytes((LAB / "rocky-known_hosts").read_bytes())
    mounts = [{"mount_id": fill.MOUNT_IDS[i], "path": "/var/tmp/hfs-zq3-zq3-r99/m%d" % i,
               "session": SESSIONS[i], "tag": "hfs%d" % i} for i in range(2)]
    requests = [{"boot_id": fill.BOOT, "case": case, "manifest_sha256": fill.MANIFEST, "mounts": mounts,
                 "provider_nonce": fill.NONCE, "run_id": "zq3-r99", "seconds": 240, "fd_attr": True,
                 "version": "homelabfs-retained9p-syscalls/1"}
                for case in controller.CASES if case != "mapped-pressure"]
    plan = {"candidate_manifest_sha256": next(iter(controller.FD_ATTR)), "installed_manifest_sha256": fill.MANIFEST,
            "probe_sha256": sha(controller.GUEST.read_bytes()), "requests": json.loads(json.dumps(requests)),
            "deferred": [{"case": "mapped-pressure", "reason": "q64"}], "fd_attr": True,
            "run_id": "zq3-r99", "seconds": 255, "version": controller.VERSION,
            "ssh": {"path": str(ssh), "sha256": sha(ssh.read_bytes())},
            "host": {"address": "10.20.0.133", "alias": "f3", "user": "paul", "known_hosts": str(host),
                     "known_hosts_sha256": sha(host.read_bytes())},
            "guest": {"address": "10.20.0.123", "alias": "rocky", "user": "root", "known_hosts": str(guest_pin),
                      "known_hosts_sha256": sha(guest_pin.read_bytes())}}
    if change:
        change(plan)
    path = root / "batch-plan.TEMPLATE.json"
    path.write_text(json.dumps(plan, indent=1, sort_keys=True) + "\n")
    return path, sha(path.read_bytes())


class Case(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(dir="/tmp")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.root.chmod(0o700)
        self.log = self.root / "calls.jsonl"
        self.output = self.root / "rehearsal"

    def run_main(self, argv, mode="ok"):
        stdout, stderr = io.StringIO(), io.StringIO()
        (self.root / "fake.json").write_text(json.dumps({"mode": mode, "log": str(self.log)}))
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = rehearsal.main([str(a) for a in argv])
        return code, json.loads(stdout.getvalue())

    def calls(self):
        if not self.log.exists():
            return []
        return [json.loads(line) for line in self.log.read_text().splitlines()]


class DispatchTests(Case):
    def dispatch(self, mode="ok", change=None, hold=None, sha256=None):
        template, digest = template_fixture(self.root, change)
        # The stand-in answers the hold at once, so any allowed length is fast.
        hold = rehearsal.hold_minimum(controller) if hold is None else hold
        return self.run_main(["dispatch", "--template", template, "--template-sha256", sha256 or digest,
                              "--output", self.output, "--hold-seconds", hold], mode)

    def test_refusal_at_the_boot_check_and_surviving_hold_pass(self):
        code, result = self.dispatch()
        self.assertEqual(code, 0, result)
        self.assertEqual(result["verdict"], "pass")
        self.assertFalse(result["window_blocked"])
        self.assertFalse(result["execution_authorized"])
        self.assertEqual(result["dispatch"]["transport"]["outcome"], "exited")
        self.assertEqual(result["dispatch"]["transport"]["returncode"], 1)
        saved = json.loads((self.output / "rehearsal.json").read_text())
        self.assertEqual(saved["verdict"], "pass")
        self.assertTrue((self.output / "dispatch" / "transport.json").exists())
        self.assertTrue((self.output / "hold" / "transport.json").exists())

    def test_dispatch_uses_the_controller_argv_and_an_impossible_identity(self):
        self.dispatch()
        first, hold = self.calls()
        staged = self.output / "inputs"
        plan = json.loads((self.output / "plan.json").read_text())
        expected = controller.invocation(plan, staged, controller.GUEST.read_bytes())
        self.assertEqual(first["argv"], expected[1:])  # argv[0] is the staged ssh itself
        self.assertIn("-oServerAliveInterval=%d" % controller.KEEPALIVE_INTERVAL, first["argv"])
        self.assertTrue(any(a.startswith("-oProxyCommand=") for a in first["argv"]))
        request = json.loads(first["request"])
        self.assertEqual(guest.request_kind(request), "case")
        self.assertEqual(request["boot_id"], rehearsal.REHEARSAL_BOOT)
        self.assertEqual(request["manifest_sha256"], rehearsal.REHEARSAL_MANIFEST)
        self.assertEqual([m["mount_id"] for m in request["mounts"]], list(rehearsal.REHEARSAL_MOUNT_IDS))
        # The hold uses the same argv except the remote program.
        self.assertEqual(hold["argv"][:-1], expected[1:-1])
        self.assertEqual(json.loads(hold["request"]),
                         {"version": rehearsal.HOLD_VERSION, "seconds": rehearsal.hold_minimum(controller)})

    def test_other_guest_refusal_fails(self):
        code, result = self.dispatch("root")
        self.assertEqual(code, 1)
        self.assertEqual(result["failed_checks"], ["dispatch_refused_at_boot_check"])
        self.assertTrue(result["window_blocked"])
        self.assertIn("trusted Linux guest root required",
                      json.dumps(result["dispatch"]["events"]))

    def test_lost_transport_fails(self):
        code, result = self.dispatch("lost")
        self.assertEqual(code, 1)
        for name in ["dispatch_not_ssh_error", "dispatch_refused_at_boot_check",
                     "dispatch_guest_refused_exit_1"]:
            self.assertIn(name, result["failed_checks"])
        self.assertTrue(result["dispatch"]["transport"]["ssh_error_exit"])
        self.assertIn("not responding", result["dispatch"]["transport"]["stderr_last_line"])

    def test_token_bearing_output_fails_and_is_never_reported(self):
        code, result = self.dispatch("token")
        self.assertEqual(code, 1)
        self.assertIn("dispatch_guest_output_clean", result["failed_checks"])
        self.assertIn("do not read stdout.log", result["dispatch"]["problem"])
        self.assertNotIn(TOKEN, json.dumps(result))
        self.assertNotIn(TOKEN, (self.output / "rehearsal.json").read_text())
        self.assertNotIn(TOKEN, (self.output / "dispatch" / "transport.json").read_text())

    def test_hold_loss_fails(self):
        code, result = self.dispatch("hold-lost")
        self.assertEqual(code, 1)
        self.assertIn("hold_exit_0", result["failed_checks"])
        self.assertIn("hold_survived_silence", result["failed_checks"])
        self.assertNotIn("dispatch_refused_at_boot_check", result["failed_checks"])

    def test_short_hold_fails(self):
        code, result = self.dispatch("hold-short")
        self.assertEqual(result["failed_checks"], ["hold_survived_silence"])

    def test_hold_shorter_than_two_loss_windows_refuses_before_any_ssh(self):
        minimum = rehearsal.hold_minimum(controller)
        self.assertEqual(minimum, 2 * controller.KEEPALIVE_INTERVAL * (controller.KEEPALIVE_COUNT + 1))
        template, digest = template_fixture(self.root)
        with self.assertRaisesRegex(rehearsal.Refused, "hold seconds"):
            self.run_main(["dispatch", "--template", template, "--template-sha256", digest,
                           "--output", self.output, "--hold-seconds", minimum - 1])
        self.assertEqual(self.calls(), [])
        self.assertFalse(self.output.exists())

    def test_template_pin_refuses_before_any_ssh(self):
        with self.assertRaisesRegex(fill.Refused, "template bytes differ"):
            self.dispatch(sha256="0" * 64)
        self.assertEqual(self.calls(), [])
        self.assertFalse(self.output.exists())

    def test_controller_validation_refuses_other_targets_before_any_ssh(self):
        def elsewhere(plan):
            plan["guest"]["address"] = "10.20.0.124"
        with self.assertRaisesRegex(controller.Refused, "recorded f3/standalone Rocky"):
            self.dispatch(change=elsewhere)
        self.assertEqual(self.calls(), [])

    def test_stale_guest_py_pin_refuses_before_any_ssh(self):
        def stale(plan):
            plan["probe_sha256"] = "1" * 64
        with self.assertRaisesRegex(controller.Refused, "pinned input changed"):
            self.dispatch(change=stale)
        self.assertEqual(self.calls(), [])

    def test_already_filled_template_refuses(self):
        def filled(plan):
            for request in plan["requests"]:
                request["boot_id"] = "4b1e3c58-1111-4222-8333-944455556666"
        with self.assertRaisesRegex(fill.Refused, "boot_id must hold the placeholder"):
            self.dispatch(change=filled)
        self.assertEqual(self.calls(), [])

    def test_existing_output_refuses(self):
        self.output.mkdir()
        with self.assertRaisesRegex(rehearsal.Refused, "fresh directory"):
            self.dispatch()
        self.assertEqual(self.calls(), [])

    @unittest.skipUnless(sys.platform == "linux" and os.geteuid() == 0, "guest.py admits only Linux root")
    def test_real_guest_py_refuses_the_rehearsal_request_at_its_boot_check(self):
        template, digest = template_fixture(self.root)
        plan = rehearsal.rehearsal_plan(fill, fill.load_template(str(template), digest))
        done = subprocess.run([sys.executable, "-I", "-c", controller.GUEST.read_text()],
                              input=controller.canonical(plan["requests"][0]), capture_output=True,
                              timeout=60, cwd=str(self.root))
        events = [json.loads(line) for line in done.stdout.splitlines()]
        self.assertEqual(done.returncode, 1, done.stderr)
        self.assertEqual([e["event"] for e in events], ["failure", "terminal"])
        self.assertEqual(events[0]["detail"], rehearsal.EXPECTED_REFUSAL)
        self.assertIs(events[1]["syscall_success"], False)
        self.assertFalse(any("token" in key for event in events for key in event))


class HoldProgramTests(unittest.TestCase):
    def run_hold(self, request):
        return subprocess.run([sys.executable, "-I", "-c", rehearsal.HOLD_SOURCE],
                              input=json.dumps(request).encode(), capture_output=True, timeout=30)

    def test_hold_program_sleeps_then_prints_one_terminal(self):
        done = self.run_hold({"version": rehearsal.HOLD_VERSION, "seconds": 1})
        self.assertEqual(done.returncode, 0, done.stderr)
        events = [json.loads(line) for line in done.stdout.splitlines()]
        self.assertEqual(len(events), 1)
        self.assertEqual(events[0]["event"], "terminal")
        self.assertGreaterEqual(events[0]["slept_seconds"], 1)

    def test_hold_program_refuses_other_requests(self):
        for request in [{"version": "x", "seconds": 1}, {"version": rehearsal.HOLD_VERSION, "seconds": 0},
                        {"version": rehearsal.HOLD_VERSION, "seconds": True},
                        {"version": rehearsal.HOLD_VERSION, "seconds": 1, "more": 1}]:
            with self.subTest(request=request):
                done = self.run_hold(request)
                self.assertNotEqual(done.returncode, 0)
                self.assertEqual(done.stdout, b"")


class PhaseProbeTests(Case):
    def fixture(self):
        ssh, hosts, identity = self.root / "ssh", self.root / "rocky-pin", self.root / "id_ed25519"
        fake_ssh(self.root, ssh)
        hosts.write_bytes((LAB / "rocky-known_hosts").read_bytes())
        identity.write_text("never read by the rehearsal\n")
        identity.chmod(0o600)
        return ssh, hosts, identity

    def argv(self, rounds=2, **change):
        ssh, hosts, identity = self.fixture()
        values = {"ssh": ssh, "ssh-sha256": sha(ssh.read_bytes()), "known-hosts": hosts,
                  "known-hosts-sha256": sha(hosts.read_bytes()), "identity": identity,
                  "probe": PROBE, "probe-sha256": sha(PROBE.read_bytes()), "output": self.output,
                  "rounds": rounds}
        values.update(change)
        argv = ["phase-probe"]
        for name, value in values.items():
            argv += ["--" + name, value]
        return argv

    def test_probe_that_runs_and_refuses_on_a_stock_kernel_passes(self):
        code, result = self.run_main(self.argv(), "probe-refused")
        self.assertEqual(code, 0, result)
        self.assertEqual(result["outcomes"], ["probe-refused"])
        self.assertEqual(len(result["rounds"]), 4)
        self.assertEqual([r["phase"] for r in result["rounds"]], [False, True, False, True])
        self.assertIn("running kernel mismatch", result["rounds"][0]["stderr_last_line"])

    def test_argv_is_the_runtime_execprobe_argv(self):
        self.run_main(self.argv(rounds=1), "probe-refused")
        full, phase = self.calls()
        source = PROBE.read_text()
        command = "python3 -I -c '" + source.replace("'", "'\\''") + "'"
        self.assertEqual(full["argv"][-1], command)
        self.assertEqual(phase["argv"][-1], command + " phase")
        self.assertEqual(full["argv"][-2], "root@" + controller.TARGETS["guest"][0])
        # The option list is execProbe's literal list (guest_observer.go), with
        # the stage paths replaced by the rehearsal's.
        go = (REPO / "internal" / "controlledruntime" / "guest_observer.go").read_text()
        literal = re.search(r'func \(o GuestObserver\) execProbe.*?args := \[\]string\{(.*?)\}\n', go, re.S).group(1)
        expected = []
        for item in re.findall(r'"([^"]*)"(?: \+ filepath\.Join\(stage, "(\w+)"\))?', literal):
            text, staged = item
            expected.append(text + {"known_hosts": str(self.output / "inputs" / "known_hosts"),
                                    "identity": str(self.root / "id_ed25519"), "": ""}[staged])
        self.assertEqual(full["argv"][:-3], expected)
        self.assertEqual(full["argv"][-3], "--")

    def test_constants_match_their_sources(self):
        self.assertEqual(rehearsal.GUEST_ADDRESS, controller.TARGETS["guest"][0])
        self.assertEqual(rehearsal.GUEST_ALIAS, controller.TARGETS["guest"][1])
        self.assertEqual(rehearsal.ROCKY_HOST_KEY, controller.HOST_KEYS["rocky"])
        self.assertEqual(rehearsal.PROBE_SHA256, observer_key.PROBE_SHA256)
        self.assertEqual(rehearsal.PROBE_SHA256, sha(PROBE.read_bytes()))
        retry = (REPO / "internal" / "controlledruntime" / "probe_retry.go").read_text()
        self.assertRegex(retry, r"phaseProbeTimeout\s*=\s*%d \* time\.Second" % rehearsal.PHASE_PROBE_SECONDS)

    def test_phase_leg_runs_alone_from_stdin(self):
        # As on f3: `python3 -I -B - phase-probe … < rehearsal.py`, no siblings.
        done = subprocess.run([sys.executable, "-I", "-B", "-", "phase-probe", "--help"],
                              input=(HERE / "rehearsal.py").read_bytes(), capture_output=True,
                              timeout=30, cwd=str(self.root))
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertIn(b"--identity", done.stdout)
        # The dispatch leg needs the tools tree and refuses from stdin.
        done = subprocess.run([sys.executable, "-I", "-B", "-", "dispatch", "--template", "/x",
                               "--template-sha256", "0" * 64, "--output", "/nonexistent/x"],
                              input=(HERE / "rehearsal.py").read_bytes(), capture_output=True,
                              timeout=30, cwd=str(self.root))
        self.assertEqual(done.returncode, 2)
        self.assertIn(b"runs from the tools tree", done.stderr)

    def test_transport_and_forced_command_failures_fail(self):
        for mode, check in [("lost", "phase_probe_no_ssh_error"),
                            ("observer", "phase_probe_no_observer_refusal")]:
            with self.subTest(mode=mode):
                self.setUp()
                code, result = self.run_main(self.argv(), mode)
                self.assertEqual(code, 1)
                self.assertIn(check, result["failed_checks"])
                self.assertIn("phase_probe_every_round_ran_the_probe", result["failed_checks"])
                self.assertTrue(result["window_blocked"])

    def test_traceback_the_probe_does_not_raise_is_unclassified_and_fails(self):
        code, result = self.run_main(self.argv(rounds=1), "other-traceback")
        self.assertEqual(code, 1)
        self.assertEqual(result["outcomes"], ["unclassified"])
        self.assertEqual(result["failed_checks"], ["phase_probe_every_round_ran_the_probe"])

    def test_timeout_fails(self):
        with mock.patch.object(rehearsal, "PHASE_PROBE_SECONDS", 1):
            code, result = self.run_main(self.argv(rounds=1), "slow")
        self.assertEqual(code, 1)
        self.assertIn("phase_probe_no_timeout", result["failed_checks"])

    def test_observed_passes(self):
        code, result = self.run_main(self.argv(rounds=1), "observed")
        self.assertEqual(code, 0)
        self.assertEqual(result["outcomes"], ["observed"])

    def test_probe_other_than_the_forced_command_pin_refuses_before_any_ssh(self):
        other = self.root / "other-probe.py"
        other.write_text("print(1)\n")
        with self.assertRaisesRegex(rehearsal.Refused, "forced-command pin"):
            self.run_main(self.argv(probe=other, **{"probe-sha256": sha(other.read_bytes())}))
        self.assertEqual(self.calls(), [])

    def test_pins_and_identity_refuse_before_any_ssh(self):
        cases = [({"ssh-sha256": "0" * 64}, "pinned input changed"),
                 ({"known-hosts": LAB / "f3-host-known_hosts",
                   "known-hosts-sha256": sha((LAB / "f3-host-known_hosts").read_bytes())}, "rocky,10.20.0.123")]
        for change, text in cases:
            with self.subTest(change=sorted(change)):
                self.setUp()
                with self.assertRaisesRegex(rehearsal.Refused, text):
                    self.run_main(self.argv(**change))
                self.assertEqual(self.calls(), [])
        self.setUp()
        argv = self.argv()
        (self.root / "id_ed25519").chmod(0o644)
        with self.assertRaisesRegex(rehearsal.Refused, "mode 0600"):
            self.run_main(argv)
        self.assertEqual(self.calls(), [])


if __name__ == "__main__":
    unittest.main()

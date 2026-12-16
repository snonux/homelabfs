#!/usr/bin/env python3
"""Local tests of the zq3 pre-window dispatch rehearsal (rehearsal.py, task 025).

No SSH, network, lab or key. The pinned `ssh` is a local stand-in that plays
the remote side: Rocky's guest.py refusing the rehearsal request at its boot
check, the hold program staying silent, the forced-command phase probe, or a
lost transport. One test runs the REAL guest.py bytes with the rehearsal
request (as root on Linux only) to pin where guest.py refuses it.
"""
import contextlib
import hashlib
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


LOCK_ERROR = "Refused: exact mountpoint, 9p source and mount ID required"
host_snapshot = module("rehearsal_host_snapshot", "host_snapshot.py")
LOCK_PROBE = HERE.parent / "guest-lock-probe.py"


def sheet_block(name):
    """One `==== BEGIN name` … `==== END` block of Run-sheet-passes.md, as lines."""
    text = (LAB / "Run-sheet-passes.md").read_text()
    body = text.split("# ==== BEGIN " + name, 1)[1].split("\n", 1)[1].split("# ==== END", 1)[0]
    return [line for line in body.splitlines() if line.strip()]


class CheckCase(Case):
    def check(self, *argv):
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            code = rehearsal.main([str(a) for a in argv])
        return code, json.loads(stdout.getvalue())


class SheetHoldLineTests(unittest.TestCase):
    """045 review round 1: the canonical sheet lines fills copy must hold
    longer than T7's run and T6's probe, not only the dispatch default."""

    SHEET = HERE.parent.parent.parent / "docs" / "lab" / "Run-sheet-passes.md"
    PLAN = HERE.parent.parent.parent / "docs" / "lab" / "zq3-run-plan.md"

    def setUp(self):
        self.sheet = self.SHEET.read_text()
        self.run_seconds = module("sheet_pod_fixture", "pod_fixture.py").RUN_SECONDS
        self.probe_max = module("sheet_lock_probe", "../guest-lock-probe.py").OVERALL_SECONDS_MAX

    def test_rocky_hold_lines_outlast_t7_and_t6(self):
        held = re.findall(r'rocky "/usr/bin/python3\.9 -I -B - (\d+)" < \$E/rh-hold\.py', self.sheet)
        checked = re.findall(r"hold-check --file \$E/rh-hold-rocky\.json --seconds (\d+)", self.sheet)
        self.assertEqual(len(held), 1)
        self.assertEqual(held, checked)
        seconds = int(held[0])
        self.assertGreater(seconds, self.run_seconds)
        self.assertGreater(seconds, self.probe_max)
        self.assertLessEqual(seconds, rehearsal.HOLD_SECONDS_MAX)
        self.assertEqual(seconds, rehearsal.HOLD_SECONDS_DEFAULT)
        plan = self.PLAN.read_text()
        self.assertIn("`python3.9 -I -B - %d`" % seconds, plan)

    def test_dispatch_line_tool_timeout_covers_both_legs(self):
        line = next(l for l in self.sheet.splitlines() if "rehearsal.py dispatch " in l)
        timeout = int(re.search(r"tool timeout >= (\d+) s", line).group(1))
        controller = rehearsal.fill_module().controller
        guest_leg = controller.PLAN_SECONDS_MIN   # the plan cap on one dispatch (255 s)
        hold_leg = rehearsal.HOLD_SECONDS_DEFAULT + controller.DISPATCH_MARGIN
        self.assertGreater(timeout, guest_leg + hold_leg)


class DefaultHoldTests(Case):
    def test_default_hold_is_longer_than_a_t7_run(self):
        # 045: longer than T7's run (pod_fixture RUN_SECONDS 465) and T6's
        # probe (guest-lock-probe OVERALL_SECONDS_MAX 400), at most the cap.
        self.assertEqual(rehearsal.HOLD_SECONDS_DEFAULT, 480)
        self.assertGreater(rehearsal.HOLD_SECONDS_DEFAULT,
                           module("rehearsal_pod_fixture", "pod_fixture.py").RUN_SECONDS)
        self.assertGreater(rehearsal.HOLD_SECONDS_DEFAULT,
                           module("rehearsal_hold_probe", "../guest-lock-probe.py").OVERALL_SECONDS_MAX)
        self.assertLessEqual(rehearsal.HOLD_SECONDS_DEFAULT, rehearsal.HOLD_SECONDS_MAX)
        template, digest = template_fixture(self.root)
        code, result = self.run_main(["dispatch", "--template", template, "--template-sha256", digest,
                                      "--output", self.output])
        self.assertEqual(code, 0, result)
        self.assertEqual(result["hold"]["seconds"], 480)


class RockyHoldTests(CheckCase):
    """The hold through session.sh's `rocky` (15 s x 8): argv-mode program + hold-check."""

    def run_hold(self, seconds):
        source = self.root / "rh-hold.py"
        code, _ = self.check("hold-source", "--output", source)
        self.assertEqual(code, 0)
        done = subprocess.run([sys.executable, "-I", "-B", "-", str(seconds)], input=source.read_bytes(),
                              capture_output=True, timeout=30)
        saved = self.root / "rh-hold-rocky.json"
        saved.write_bytes(done.stdout)
        return done, saved

    def test_hold_program_from_stdin_and_its_check_pass(self):
        done, saved = self.run_hold(1)
        self.assertEqual(done.returncode, 0, done.stderr)
        code, result = self.check("hold-check", "--file", saved, "--seconds", 1)
        self.assertEqual(code, 0, result)
        self.assertEqual(result["verdict"], "pass")

    def test_check_refuses_short_missing_and_other_output(self):
        _, saved = self.run_hold(1)
        code, result = self.check("hold-check", "--file", saved, "--seconds", 2)
        self.assertEqual(code, 1)
        self.assertIn("hold_survived_silence", result["failed_checks"])
        saved.write_text("Timeout, server not responding\n")
        code, result = self.check("hold-check", "--file", saved, "--seconds", 1)
        self.assertEqual(code, 1)
        code, result = self.check("hold-check", "--file", self.root / "missing.json", "--seconds", 1)
        self.assertEqual(code, 1)
        self.assertIn("hold_terminal", result["failed_checks"])

    def test_hold_source_output_is_never_overwritten(self):
        target = self.root / "rh-hold.py"
        target.write_text("old")
        with self.assertRaises(FileExistsError):
            self.check("hold-source", "--output", target)
        self.assertEqual(target.read_text(), "old")

    def test_argv_hold_program_refuses_bad_seconds(self):
        source = self.root / "rh-hold.py"
        self.check("hold-source", "--output", source)
        for value in ["0", "601", "x"]:
            with self.subTest(value=value):
                done = subprocess.run([sys.executable, "-I", "-B", "-", value], input=source.read_bytes(),
                                      capture_output=True, timeout=30)
                self.assertNotEqual(done.returncode, 0)
                self.assertEqual(done.stdout, b"")


class LockTests(CheckCase):
    """The T8-form lock probe on stock Rocky: request, the sheet line, lock-check."""

    def request(self):
        template, digest = template_fixture(self.root)
        path = self.root / "rh-lock-m1.json"
        code, result = self.check("lock-request", "--template", template, "--template-sha256", digest,
                                  "--output", path)
        self.assertEqual(code, 0, result)
        return path

    def test_request_is_the_t8_form_for_m1(self):
        value = json.loads(self.request().read_text())
        self.assertEqual(value, {"protocol": "hfs-guest-lock-v1", "run_id": "zq3-r99",
                                 "mountpoint": "/var/tmp/hfs-zq3-zq3-r99/m1", "tag": "hfs1",
                                 "mount_id": rehearsal.REHEARSAL_MOUNT_IDS[1],
                                 "budgets": {"overall_seconds": 240, "case_seconds": 150}})
        probe = module("rehearsal_lock_probe", "../guest-lock-probe.py")
        probe.check_request(value)  # accepted up to the mount check
        self.assertEqual(rehearsal.LOCK_PROTOCOL, probe.PROTOCOL)

    def run_sheet_line(self, request, probe=LOCK_PROBE):
        """The documented 9r4-form line, in bash, with `rocky` running the probe locally."""
        line, = [l for l in sheet_block("025 rehearsal, T8-form lock probe") if "guest-lock-probe.py" in l]
        evidence = self.root / "E"
        evidence.mkdir(exist_ok=True)
        (evidence / "rh-lock-m1.json").write_bytes(request.read_bytes())
        script = ('rocky() { case "$1" in *"/guest-lock-probe.py") python3 -I -B "$PROBE";; *) return 99;; esac; }\n'
                  + line + "\n")
        done = subprocess.run(["bash", "-c", script], capture_output=True, timeout=120,
                              env={"PATH": os.environ["PATH"], "E": str(evidence), "S": str(REPO),
                                   "PROBE": str(probe)})
        return done, evidence / "rh-t8-lock"

    def test_sheet_line_and_lock_check_pass_on_a_host_without_the_mount(self):
        done, prefix = self.run_sheet_line(self.request())
        self.assertIn("rc=10", done.stdout.decode(), done.stderr)
        code, result = self.check("lock-check", "--prefix", prefix)
        self.assertEqual(code, 0, result)
        self.assertEqual(result["verdict"], "pass")
        self.assertEqual(result["error"], LOCK_ERROR)

    def test_sheet_line_never_reruns_on_claimed_files(self):
        request = self.request()
        self.run_sheet_line(request)
        done, _ = self.run_sheet_line(request)
        self.assertIn("NOT STARTED", done.stdout.decode())

    def test_other_outcomes_fail(self):
        done, prefix = self.run_sheet_line(self.request())
        verdict = json.loads(Path(str(prefix) + ".verdict").read_text())
        cases = [("lock_error_is_the_t8_refusal", ".verdict", {**verdict, "error": "Refused: invalid mount ID"}),
                 ("lock_verdict_fail", ".verdict", {**verdict, "verdict": "pass"}),
                 ("lock_all_checks_not_run", ".verdict", {**verdict, "checks_not_run": verdict["checks_not_run"][1:]})]
        for name, suffix, value in cases:
            with self.subTest(name=name):
                Path(str(prefix) + suffix).write_text(json.dumps(value) + "\n")
                code, result = self.check("lock-check", "--prefix", prefix)
                self.assertEqual(code, 1)
                self.assertIn(name, result["failed_checks"])
        Path(str(prefix) + ".verdict").write_text(json.dumps(verdict) + "\n")
        Path(str(prefix) + ".check").write_text("rc=20\n")
        code, result = self.check("lock-check", "--prefix", prefix)
        self.assertIn("lock_check_rc_10", result["failed_checks"])
        code, result = self.check("lock-check", "--prefix", self.root / "never-ran")
        self.assertEqual(code, 1)
        self.assertIn("lock_claimed", result["failed_checks"])


class SnapshotTests(CheckCase):
    def snapshot(self, label="rehearsal", extra=None):
        prefix = self.root / "staging"
        scratch = prefix / "zq3-r99" / "rehearsal-snapshot"
        scratch.mkdir(parents=True)
        if extra:
            (scratch / extra).write_text("x")
        with unittest.mock.patch.object(host_snapshot, "PREFIX", str(prefix) + "/"):
            value = host_snapshot.snapshot("zq3-r99", str(scratch), label)
        saved = self.root / "rh-snapshot.json"
        saved.write_text(json.dumps(value, sort_keys=True, separators=(",", ":")) + "\n")
        return saved, scratch

    def test_rehearsal_label_is_accepted_by_host_snapshot(self):
        with unittest.mock.patch.object(sys, "argv", ["host_snapshot.py"]):
            with self.assertRaises(SystemExit) as caught, contextlib.redirect_stderr(io.StringIO()):
                host_snapshot.main(["--run-id", "x", "--path", "/x", "--label", "bogus"])
        self.assertEqual(caught.exception.code, 2)
        with self.assertRaises(host_snapshot.Refused):  # label accepted; the path then refuses
            host_snapshot.main(["--run-id", "zq3-r99", "--path", "/x", "--label", "rehearsal"])

    def test_scratch_snapshot_passes(self):
        saved, scratch = self.snapshot()
        code, result = self.check("snapshot-check", "--file", saved, "--path", scratch)
        self.assertEqual(code, 0, result)

    def test_wrong_label_path_or_listing_fails(self):
        for label, extra, path, name in [("baseline", None, None, "snapshot_label_rehearsal"),
                                         ("rehearsal", "left", None, "snapshot_empty_scratch"),
                                         ("rehearsal", None, "/var/tmp/other", "snapshot_path")]:
            with self.subTest(name=name):
                self.setUp()
                saved, scratch = self.snapshot(label, extra)
                code, result = self.check("snapshot-check", "--file", saved, "--path", path or scratch)
                self.assertEqual(code, 1)
                self.assertIn(name, result["failed_checks"])


class PodRequestTests(CheckCase):
    """The preflight request: the fill's pod template, manifest and a rehearsal m0 ID."""

    TEMPLATE = {"version": "homelabfs-retained9p-pod/2", "run_id": "zq3-r99", "fixture_sha256": "a" * 64,
                "rootfs_manifest_sha256": "PHASE3_POD_MANIFEST_SHA256",
                "runtime_sha256": {"podman": "b" * 64}, "runtime_nevra": {"podman": "podman-5.8.5-3.el9_9.x86_64"},
                "m0": {"tag": "hfs0", "mount_id": "PHASE8_M0_MOUNT_ID"}}

    def write(self, value):
        raw = (json.dumps(value, sort_keys=True) + "\n").encode()
        path = self.root / "pod-request.TEMPLATE.json"
        path.write_bytes(raw)
        return path, hashlib.sha256(raw).hexdigest()

    def run_request(self, value, manifest="c" * 64, digest=None):
        path, real = self.write(value)
        output = self.root / "rh-pod-request.json"
        code, result = self.check("pod-request", "--template", path, "--template-sha256", digest or real,
                                  "--manifest-sha256", manifest, "--output", output)
        return code, result, output

    def test_fills_manifest_and_rehearsal_m0(self):
        code, result, output = self.run_request(self.TEMPLATE)
        self.assertEqual(code, 0, result)
        value = json.loads(output.read_text())
        self.assertEqual(value, {**self.TEMPLATE, "rootfs_manifest_sha256": "c" * 64,
                                 "m0": {"tag": "hfs0", "mount_id": rehearsal.REHEARSAL_MOUNT_IDS[0]}})

    def test_refuses_wrong_pin_filled_template_bad_manifest_and_existing_output(self):
        for text, value, manifest, digest in [
                ("pinned input changed", self.TEMPLATE, "c" * 64, "d" * 64),
                ("m0 placeholder", {**self.TEMPLATE, "m0": {"tag": "hfs0", "mount_id": 7}}, "c" * 64, None),
                ("manifest placeholder", {**self.TEMPLATE, "rootfs_manifest_sha256": "e" * 64}, "c" * 64, None),
                ("manifest sha256", self.TEMPLATE, "PHASE3", None)]:
            with self.subTest(text=text):
                self.setUp()
                with self.assertRaisesRegex(Exception, text):
                    self.run_request(value, manifest, digest)
                self.assertFalse((self.root / "rh-pod-request.json").exists())
        self.setUp()
        self.run_request(self.TEMPLATE)
        with self.assertRaises(FileExistsError):
            self.run_request(self.TEMPLATE)


if __name__ == "__main__":
    unittest.main()

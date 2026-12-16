#!/usr/bin/env python3
"""Local tests of pod_fixture.py's opt-in `preflight` and `selinux` modes (task 025).

No podman, SSH, root or lab: test_pod_fixture.py's FakeHost, mirror and
sandbox. The preflight builds its own copy of the T7 rootfs, runs T7's two
containers as no-ops (w0 held on its stdin barrier while w1 joins its
namespaces, R38-1) without the m0 bind in its own storage roots and never
touches RUN/pod, which the real T7 `run` needs fresh.
"""
import json
import os
from pathlib import Path
import subprocess
import sys
import textwrap
import unittest
import unittest.mock

import test_pod_fixture as base

pod = base.pod
NOOP_OUT = pod.PREFLIGHT_MARKER.encode() + b"\n"


# A local stand-in for the held w0: marker, the stdin barrier, exit code.
FAKE_W0 = textwrap.dedent("""
    import sys
    sys.stdout.write(sys.argv[1])
    sys.stdout.flush()
    sys.stderr.write(sys.argv[3])
    if sys.argv[4] == "hold":
        sys.stdin.readline()
    sys.exit(int(sys.argv[2]))
""")


class PreflightTests(base.Sandbox):
    def setUp(self):
        super().setUp()
        base.AdmissionTests.guest(self)
        self.host.handlers.insert(0, lambda argv: base.AdmissionTests.runtime_rpm(self, argv))
        self.host.handlers.append(self.podman)
        self.host.spawner = self.spawn
        self.manifest, built = self.built()
        self.request = base.request_for(built["manifest_sha256"])
        self.podman_runs, self.on_run, self.on_spawn = [], None, None
        self.w0 = {"out": NOOP_OUT.decode(), "code": 0, "err": "", "mode": "hold"}
        self.w0_running_at_w1 = []
        self.host.stats["/proc/swaps"] = os.stat(self.root)  # A guest kernel with swap.
        self.pod_listing = sorted(os.listdir(self.run_dir / "pod"))

    def spawn(self, argv, env):
        """w0: the attached `podman run --interactive` client, held on stdin."""
        self.host.spawned_argv.append(list(argv))
        self.assertEqual(env["CONTAINERS_CONF"], str(self.run_dir / "pod-preflight/containers.conf"))
        if self.on_spawn:
            self.on_spawn(argv)
        script = self.root / "fake_w0.py"
        script.write_text(FAKE_W0)
        return subprocess.Popen([sys.executable, "-I", str(script), self.w0["out"], str(self.w0["code"]),
                                 self.w0["err"], self.w0["mode"]], stdin=subprocess.PIPE,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, bufsize=0)

    def podman(self, argv):
        """w1 (`podman run`, bounded) and `podman rm`."""
        if argv[0] != "/usr/bin/podman":
            return None
        if "run" in argv:
            self.podman_runs.append(argv)
            self.w0_running_at_w1.append(self.host.spawned[-1].poll() is None)
            if self.on_run:
                return self.on_run(argv)
            return 0, NOOP_OUT, b""
        if "rm" in argv:
            return 0, argv[-1].encode() + b"\n", b""
        raise AssertionError(argv)

    def main(self, request=None):
        path = self.root / "pod-request.json"
        path.write_text(json.dumps(request or self.request))
        stdout = []
        with unittest.mock.patch("builtins.print", lambda text, end="\n": stdout.append(text)):
            code = pod.main(["preflight", "--request", str(path)], self.host)
        return code, json.loads(stdout[0])

    def test_both_containers_pass_and_leave_the_t7_pod_untouched(self):
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertIs(result["preflight_pass"], True)
        self.assertEqual(result["failures"], [])
        self.assertIs(result["acceptance"], False)
        self.assertIs(result["t7_pod_touched"], False)
        self.assertIs(result["container_removed"], True)
        self.assertEqual(sorted(result["podman"]), ["w0", "w1"])
        self.assertEqual(result["podman"]["w0"]["returncode"], 0)
        self.assertEqual(result["podman"]["w1"]["returncode"], 0)
        self.assertEqual(sorted(os.listdir(self.run_dir / "pod")), self.pod_listing)
        pre = self.run_dir / "pod-preflight"
        self.assertTrue((pre / "evidence" / "preflight.json").exists())
        self.assertEqual(pod.verify_tree(self.host, str(pre / "rootfs"), self.manifest),
                         {"changed": [], "extras": []})
        rm = [call[-1] for call in self.host.calls if call[0] == "/usr/bin/podman" and "rm" in call]
        self.assertEqual(rm, [pod.container_name("r1", "preflight-w1"),
                              pod.container_name("r1", "preflight-w0")])  # Joiner first.

    def test_w1_joins_w0_while_w0_is_still_running(self):
        """R38-1: one container could not catch `--ipc=container:` on a private donor."""
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertEqual(len(self.host.spawned_argv), 1)
        self.assertEqual(len(self.podman_runs), 1)
        self.assertEqual(self.w0_running_at_w1, [True])
        self.assertEqual(self.host.spawned[0].poll(), 0)  # Released and exited normally.
        w0, w1 = self.host.spawned_argv[0], self.podman_runs[0]
        donor = pod.container_name("r1", "preflight-w0")
        self.assertEqual(w0[w0.index("--name") + 1], donor)
        self.assertEqual(w1[w1.index("--name") + 1], pod.container_name("r1", "preflight-w1"))
        self.assertIn("--ipc=shareable", w0)
        for kind in ("network", "ipc", "uts", "pid"):
            self.assertIn("--%s=container:%s" % (kind, donor), w1)

    def test_argv_is_t7s_own_without_the_m0_bind_and_with_a_noop(self):
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertIs(result["swap"], True)
        pre = str(self.run_dir / "pod-preflight")
        for role, argv, code_text in (("w0", self.host.spawned_argv[0], pod.PREFLIGHT_HOLD),
                                      ("w1", self.podman_runs[0], pod.PREFLIGHT_NOOP)):
            with self.subTest(role=role):
                t7 = pod.run_args(pre, "r1", role, base.workload.VERSION, True)
                self.assertIn("--memory-swap=%d" % pod.MEMORY, argv)
                self.assertNotIn("/hfs/m0", " ".join(argv))
                # Only the held w0 keeps stdin: its barrier is the driver's release.
                self.assertEqual("--interactive" in argv, role == "w0")
                self.assertIn("--rootfs", argv)
                self.assertEqual(argv[-7], pre + "/rootfs")  # The image positional, before python (h25).
                self.assertEqual(argv[-6:], [pod.PYTHON, "-I", "-B", "-S", "-c", code_text])
                # Every other flag is T7's own for that role, in T7's order.
                kept = [a for a in t7[:t7.index(pod.PYTHON)] if not a.startswith("--mount=type=bind")
                        and (role == "w0" or a != "--interactive")]
                # ... under the preflight pair's own names (--name, log path, joins).
                kept = [a.replace("hfs-zq3-r1-w", "hfs-zq3-r1-preflight-w") for a in kept]
                self.assertEqual(kept[kept.index("--name") + 1],
                                 pod.container_name("r1", "preflight-" + role))
                self.assertEqual(argv[:-6], kept)
                for wanted in ("--cap-drop=all", "--security-opt=label=level:" + pod.LEVEL, "--read-only",
                               "--security-opt=seccomp=" + pod.RUNTIME["seccomp"]):
                    self.assertIn(wanted, argv)
        self.assertIn("--network=none", self.host.spawned_argv[0])
        self.assertIn(pod.PREFLIGHT_MARKER, pod.PREFLIGHT_HOLD)
        self.assertIn("stdin", pod.PREFLIGHT_HOLD)

    def test_swapless_guest_argv_drops_only_memory_swap(self):
        """425 (PM-2): preflight rehearses T7's own swap decision for this guest."""
        self.host.stats.pop("/proc/swaps")
        self.host.missing.add("/proc/swaps")
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertIs(result["swap"], False)
        pre = str(self.run_dir / "pod-preflight")
        for role, argv in (("w0", self.host.spawned_argv[0]), ("w1", self.podman_runs[0])):
            self.assertFalse([a for a in argv if a.startswith("--memory-swap")])
            self.assertIn("--memory=%d" % pod.MEMORY, argv)
            self.assertEqual(argv, pod.preflight_args(pre, "r1", role, False))
            self.assertEqual(pod.preflight_args(pre, "r1", role, True),
                             argv[:argv.index("--memory=%d" % pod.MEMORY) + 1] +
                             ["--memory-swap=%d" % pod.MEMORY] +
                             argv[argv.index("--memory=%d" % pod.MEMORY) + 1:])

    def test_r38_non_shareable_ipc_refusal_of_w1_fails(self):
        """Negative: podman's own R38-1 refusal of the joiner fails the preflight."""
        self.on_run = lambda argv: (125, b"", b"Error: joining IPC of container e195b0b6 is not "
                                    b"allowed: non-shareable IPC (hint: use IpcMode:shareable "
                                    b"for the donor container)\n")
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertIs(result["preflight_pass"], False)
        self.assertEqual(result["failures"], ["w1: podman run exited 125", "w1: no-op output differs"])
        self.assertIn("non-shareable IPC", result["podman"]["w1"]["stderr_tail"])
        self.assertEqual(self.host.spawned[0].poll(), 0)  # w0 was still released normally.
        self.assertIs(result["container_removed"], True)

    def test_failed_w0_fails_and_w1_is_not_started(self):
        self.w0 = {"out": "", "code": 125, "err": "Error: crun: setns: permission denied\n", "mode": "exit"}
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertIs(result["preflight_pass"], False)
        self.assertIn("w0: exited before w1 could join it", result["failures"])
        self.assertIn("w0: podman run exited 125", result["failures"])
        self.assertIn("permission denied", result["podman"]["w0"]["stderr_tail"])
        self.assertIsNone(result["podman"]["w1"])
        self.assertEqual(self.podman_runs, [])

    def test_w0_that_never_reports_is_uncertain_and_never_killed(self):
        self.w0 = {"out": "", "code": 0, "err": "", "mode": "hold"}
        self.host.spawner = lambda argv, env: subprocess.Popen(
            [sys.executable, "-I", "-c", "import time; time.sleep(30)"], stdin=subprocess.PIPE,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, bufsize=0)
        with unittest.mock.patch.object(pod, "PREFLIGHT_SECONDS", 1):
            code, result = self.main()
        self.assertEqual(code, 1)
        self.assertTrue(any("timed out waiting for preflight w0" in f for f in result["failures"]),
                        result["failures"])
        self.assertIn("w0: still running; preserved", result["failures"])
        self.assertEqual(self.podman_runs, [])
        self.assertIsNone(self.host.spawned[0].poll())  # The driver did not kill it.
        self.assertTrue((self.run_dir / "pod-preflight" / "evidence" / "preflight.json").exists())

    def test_w1_client_timeout_fails_and_still_releases_w0(self):
        def stuck(argv):
            raise subprocess.TimeoutExpired(argv, 120)  # What Host.run raises.
        self.on_run = stuck
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertTrue(any(f.startswith("w1: TimeoutExpired") for f in result["failures"]),
                        result["failures"])
        self.assertEqual(self.host.spawned[0].poll(), 0)

    def test_wrong_output_fails(self):
        self.on_run = lambda argv: (0, b"something else\n", b"")
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertEqual(result["failures"], ["w1: no-op output differs"])
        self.on_run = None
        self.w0["out"] = NOOP_OUT.decode() + "more\n"
        os.rename(self.run_dir / "pod-preflight", self.run_dir / "pod-preflight-1")
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertEqual(result["failures"], ["w0: no-op output differs"])

    def test_avc_during_the_run_fails(self):
        def denied(argv):
            with open(self.root / "audit.log", "a") as log:
                log.write('type=AVC msg=audit(2.0:2): avc:  denied  { read } for comm="python3.9"\n')
            return 0, NOOP_OUT, b""
        self.on_run = denied
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertEqual(len(result["audit_avc"]), 1)
        self.assertIn("AVC denial", " ".join(result["failures"]))

    def test_runtime_writing_into_the_rootfs_fails(self):
        def writes(argv):
            Path(argv[argv.index(pod.PYTHON) - 1], "tmp", "left").write_text("x")
            return 0, NOOP_OUT, b""
        self.on_run = writes
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertIn("rootfs changed", " ".join(result["failures"]))

    @staticmethod
    def podman_like(stubs):
        """What real podman does to the host-side rootfs (h25 workstation runs):
        Symlinkat /etc/mtab (EEXIST is fine); with r35's argv, also /run stubs."""
        def run(argv):
            rootfs = Path(argv[argv.index(pod.PYTHON) - 1])
            try:
                os.symlink("/proc/mounts", rootfs / "etc" / "mtab")
            except FileExistsError:
                pass
            if stubs:
                (rootfs / "run" / ".containerenv").touch()
                (rootfs / "run" / "secrets").mkdir()
            return 0, NOOP_OUT, b""
        return run

    def test_podmans_mtab_link_finds_the_staged_one(self):
        """h25 (R35-1): the staged /etc/mtab keeps the exact check passing."""
        self.on_run = self.on_spawn = self.podman_like(False)
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertEqual(result["after"], {"changed": [], "extras": []})

    def test_r35_run_stubs_still_fail(self):
        """Negative: the empty /run stubs r35 saw (options never applied) fail."""
        self.on_spawn = self.podman_like(True)
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertIn("rootfs changed", " ".join(result["failures"]))
        self.assertEqual([extra["path"] for extra in result["after"]["extras"]],
                         ["/run/.containerenv", "/run/secrets"])

    def test_refusals_before_any_podman_run(self):
        cases = [("rootfs manifest differs", {**self.request, "rootfs_manifest_sha256": "1" * 64}),
                 ("pod_fixture.py differs", {**self.request, "fixture_sha256": "2" * 64})]
        for text, request in cases:
            with self.subTest(text=text):
                code, result = self.main(request)
                self.assertEqual(code, 2)
                self.assertIn(text, result["detail"])
        self.host.hashes[pod.RUNTIME["crun"]] = "3" * 64
        code, result = self.main()
        self.assertEqual(code, 2)
        self.assertIn("crun SHA256 differs", result["detail"])
        self.assertEqual(self.podman_runs + self.host.spawned_argv, [])
        self.assertFalse((self.run_dir / "pod-preflight").exists())

    def test_second_preflight_refuses(self):
        self.main()
        code, result = self.main()
        self.assertEqual(code, 2)
        self.assertEqual((len(self.host.spawned_argv), len(self.podman_runs)), (1, 1))

    def test_run_mode_keeps_the_bind_and_the_t7_names(self):
        # The T7 argv builder is not edited by the preflight (it copies).
        argv = pod.run_args("/var/tmp/hfs-zq3-r1/pod", "r1", "w0", base.workload.VERSION, True)
        self.assertIn("--interactive", argv)
        self.assertEqual(argv[argv.index("--name") + 1], "hfs-zq3-r1-w0")
        self.assertIn("--mount=type=bind,source=/var/tmp/hfs-zq3-r1/m0,destination=/hfs/m0,"
                      "bind-propagation=rprivate", argv)
        w1 = pod.run_args("/var/tmp/hfs-zq3-r1/pod", "r1", "w1", base.workload.VERSION, True)
        self.assertIn("--ipc=container:hfs-zq3-r1-w0", w1)


class SelinuxQueryTests(base.Sandbox):
    GENFSCON = b"   genfscon 9p /  system_u:object_r:nfs_t:s0\n"
    RULES = (b"allow container_t nfs_t:dir { getattr open read search }; [ virt_use_nfs ]:True\n"
             b"allow container_t nfs_t:file { getattr open read }; [ virt_use_nfs ]:True\n")

    def setUp(self):
        super().setUp()
        self.answers = {"seinfo": (0, self.GENFSCON, b""), "sesearch": (0, self.RULES, b""),
                        "getsebool": (0, b"virt_use_nfs --> off\n", b"")}
        self.host.handlers.insert(0, self.answer)

    def answer(self, argv):
        result = self.answers.get(argv[0])
        if isinstance(result, BaseException):
            raise result
        return result

    def query(self):
        stdout = []
        with unittest.mock.patch("builtins.print", lambda text, end="\n": stdout.append(text)):
            code = pod.main(["selinux"], self.host)
        return code, json.loads(stdout[0])

    def test_rules_and_boolean_are_recorded(self):
        code, result = self.query()
        self.assertEqual(code, 0)
        self.assertEqual(result["genfscon_9p_type"], "nfs_t")
        self.assertEqual(result["verdict"], "rules-found")
        self.assertEqual(len(result["rules"]), 2)
        self.assertEqual(result["booleans"], {"virt_use_nfs": "off"})
        self.assertIs(result["policy_changed"], False)
        sesearch = next(call for call in self.host.calls if call[0] == "sesearch")
        self.assertEqual(sesearch, ["sesearch", "-A", "-s", "container_t", "-t", "nfs_t",
                                    "-c", "file", "-c", "dir"])
        # Read-only queries only: no semanage, setsebool, setenforce or restorecon.
        self.assertEqual(sorted({call[0] for call in self.host.calls}), ["getsebool", "seinfo", "sesearch"])

    def test_no_rules(self):
        self.answers["sesearch"] = (0, b"", b"")
        code, result = self.query()
        self.assertEqual(code, 0)
        self.assertEqual(result["verdict"], "no-rules")

    def test_missing_setools_is_unavailable_not_installed(self):
        self.answers["seinfo"] = FileNotFoundError(2, "No such file or directory", "seinfo")
        code, result = self.query()
        self.assertEqual(code, 0)
        self.assertEqual(result["verdict"], "unavailable")
        self.assertIn("seinfo", result["unavailable"])
        self.assertNotIn("sesearch", [call[0] for call in self.host.calls])

    def test_unparsed_genfscon_is_unavailable(self):
        self.answers["seinfo"] = (0, b"Genfscon: 0\n", b"")
        code, result = self.query()
        self.assertEqual(result["verdict"], "unavailable")
        self.assertIsNone(result["genfscon_9p_type"])


if __name__ == "__main__":
    unittest.main()

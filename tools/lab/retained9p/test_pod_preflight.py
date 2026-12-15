#!/usr/bin/env python3
"""Local tests of pod_fixture.py's opt-in `preflight` and `selinux` modes (task 025).

No podman, SSH, root or lab: test_pod_fixture.py's FakeHost, mirror and
sandbox. The preflight builds its own copy of the T7 rootfs, runs one no-op
container without the m0 bind in its own storage roots and never touches
RUN/pod, which the real T7 `run` needs fresh.
"""
import json
import os
from pathlib import Path
import unittest
import unittest.mock

import test_pod_fixture as base

pod = base.pod
NOOP_OUT = pod.PREFLIGHT_MARKER.encode() + b"\n"


class PreflightTests(base.Sandbox):
    def setUp(self):
        super().setUp()
        base.AdmissionTests.guest(self)
        self.host.handlers.insert(0, lambda argv: base.AdmissionTests.runtime_rpm(self, argv))
        self.host.handlers.append(self.podman)
        self.manifest, built = self.built()
        self.request = base.request_for(built["manifest_sha256"])
        self.podman_runs, self.on_run = [], None
        self.host.stats["/proc/swaps"] = os.stat(self.root)  # A guest kernel with swap.
        self.pod_listing = sorted(os.listdir(self.run_dir / "pod"))

    def podman(self, argv):
        if argv[0] != "/usr/bin/podman":
            return None
        if "run" in argv:
            self.podman_runs.append(argv)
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

    def test_noop_container_passes_and_leaves_the_t7_pod_untouched(self):
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertIs(result["preflight_pass"], True)
        self.assertEqual(result["failures"], [])
        self.assertIs(result["acceptance"], False)
        self.assertEqual(sorted(os.listdir(self.run_dir / "pod")), self.pod_listing)
        pre = self.run_dir / "pod-preflight"
        self.assertTrue((pre / "evidence" / "preflight.json").exists())
        self.assertEqual(pod.verify_tree(self.host, str(pre / "rootfs"), self.manifest),
                         {"changed": [], "extras": []})
        rm = [call for call in self.host.calls if call[0] == "/usr/bin/podman" and "rm" in call]
        self.assertEqual(rm[-1][-1], pod.container_name("r1", "preflight"))

    def test_argv_is_t7_w0_without_the_m0_bind_and_with_a_noop(self):
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertIs(result["swap"], True)
        argv = self.podman_runs[0]
        pre = str(self.run_dir / "pod-preflight")
        t7 = pod.run_args(pre, "r1", "w0", base.workload.VERSION, True)
        self.assertIn("--memory-swap=%d" % pod.MEMORY, argv)
        text = " ".join(argv)
        self.assertNotIn("/hfs/m0", text)
        self.assertNotIn("--interactive", argv)
        self.assertIn("--rootfs", argv)
        self.assertEqual(argv[-7], pre + "/rootfs")  # The image positional, before python (h25).
        self.assertEqual(argv[argv.index("--name") + 1], pod.container_name("r1", "preflight"))
        self.assertEqual(argv[-6:], [pod.PYTHON, "-I", "-B", "-S", "-c",
                                     "print(%r)" % pod.PREFLIGHT_MARKER])
        # Every other flag is T7's own, in T7's order.
        kept = [a for a in t7[:t7.index(pod.PYTHON)]
                if a != "--interactive" and not a.startswith("--mount=type=bind")]
        kept[kept.index("--name") + 1] = pod.container_name("r1", "preflight")
        self.assertEqual(argv[:-6], kept)
        for wanted in ("--cap-drop=all", "--security-opt=label=level:" + pod.LEVEL, "--read-only",
                       "--security-opt=seccomp=" + pod.RUNTIME["seccomp"], "--network=none"):
            self.assertIn(wanted, argv)

    def test_swapless_guest_argv_drops_only_memory_swap(self):
        """425 (PM-2): preflight rehearses T7's own swap decision for this guest."""
        self.host.stats.pop("/proc/swaps")
        self.host.missing.add("/proc/swaps")
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertIs(result["swap"], False)
        argv = self.podman_runs[0]
        pre = str(self.run_dir / "pod-preflight")
        self.assertFalse([a for a in argv if a.startswith("--memory-swap")])
        self.assertIn("--memory=%d" % pod.MEMORY, argv)
        self.assertEqual(argv, pod.preflight_args(pre, "r1", False))
        self.assertEqual(pod.preflight_args(pre, "r1", True),
                         argv[:argv.index("--memory=%d" % pod.MEMORY) + 1] +
                         ["--memory-swap=%d" % pod.MEMORY] +
                         argv[argv.index("--memory=%d" % pod.MEMORY) + 1:])

    def test_failed_container_fails(self):
        self.on_run = lambda argv: (125, b"", b"Error: crun: setns: permission denied\n")
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertIs(result["preflight_pass"], False)
        self.assertIn("podman run exited 125", " ".join(result["failures"]))
        self.assertIn("permission denied", result["podman"]["stderr_tail"])

    def test_wrong_output_fails(self):
        self.on_run = lambda argv: (0, b"something else\n", b"")
        code, result = self.main()
        self.assertEqual(code, 1)
        self.assertIn("no-op output differs", " ".join(result["failures"]))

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
        self.on_run = self.podman_like(False)
        code, result = self.main()
        self.assertEqual(code, 0, result)
        self.assertEqual(result["after"], {"changed": [], "extras": []})

    def test_r35_run_stubs_still_fail(self):
        """Negative: the empty /run stubs r35 saw (options never applied) fail."""
        self.on_run = self.podman_like(True)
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
        self.assertEqual(self.podman_runs, [])
        self.assertFalse((self.run_dir / "pod-preflight").exists())

    def test_second_preflight_refuses(self):
        self.main()
        code, result = self.main()
        self.assertEqual(code, 2)
        self.assertEqual(len(self.podman_runs), 1)

    def test_run_mode_is_unchanged(self):
        # The T7 argv builder is untouched by the preflight (it copies, never edits).
        argv = pod.run_args("/var/tmp/hfs-zq3-r1/pod", "r1", "w0", base.workload.VERSION, True)
        self.assertIn("--interactive", argv)
        self.assertIn("--mount=type=bind,source=/var/tmp/hfs-zq3-r1/m0,destination=/hfs/m0,"
                      "bind-propagation=rprivate", argv)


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

"""0y4 (zq3-r30 fill review): the read-only iormesh check must find more than a command line, and say so in its exit status.

zq3-r30's private sh/p0-iormesh.sh matched only command lines
(`pgrep -af iormesh`), printed the namespace and eBPF counts for the
operator to read, and always exited 0. rocky-iormesh-check.sh replaces it.

The script runs here as on Rocky, on stdin of `bash -s`, but with
`-r ROOT`: a fixture tree for /proc, /run and /opt. pgrep, ip and bpftool
are stand-ins on PATH that print what the test's files say. No host is
contacted. The sheet line is the "0y4 iormesh check" block of
docs/lab/Run-sheet-passes.md, run in its own bash with a `rocky` stand-in.
"""
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
SCRIPT = HERE / "rocky-iormesh-check.sh"
DOC = REPO / "docs" / "lab" / "Run-sheet-passes.md"
BLOCK = "0y4 iormesh check"
SECONDS = 30
MAX_READ = 1 << 21
# A stand-in prints $STUBS/NAME.out and exits with $STUBS/NAME.rc (default 0).
STUB = '#!/bin/sh\nn=$(basename "$0")\ncat "$STUBS/$n.out" 2>/dev/null\nexit "$(cat "$STUBS/$n.rc" 2>/dev/null || echo 0)"\n'
SYSTEMD_BPF = ("12: cgroup_device  name sd_devices  tag 3a32ccd3ee7f08ca  gpl\n"
               "\tloaded_at 2026-12-11T06:31:40+0000  uid 0\n"
               "13: cgroup_skb  name sd_fw_egress  tag 6deef7357e7b4530  gpl\n"
               "14: cgroup_skb  name sd_fw_ingress  tag 6deef7357e7b4530  gpl\n")
SESSION = ("D={d}; S={s}\nhpin() {{ return 0; }}\n"
           "rocky() {{ printf '%s\\n' \"$*\" >> $D/calls; bash -s -- -r {root}; }}\n")


def read_capped(path):
    with open(path, "rb") as stream:
        data = stream.read(MAX_READ + 1)
    assert len(data) <= MAX_READ, "%s is larger than the test reads" % path
    return data.decode("utf-8")


def blocks(text):
    """Every '# ==== BEGIN NAME (...) ====' block: NAME -> its logical lines.

    A physical line that ends in a backslash continues on the next one.
    """
    found, name, lines = {}, None, []
    for raw in text.splitlines():
        if raw.startswith("# ==== BEGIN "):
            name = raw[len("# ==== BEGIN "):].split(" (")[0].rstrip(" =")
            lines = []
        elif raw.startswith("# ==== END ") and name:
            found[name] = lines
            name = None
        elif name is not None:
            if lines and lines[-1].endswith("\\"):
                lines[-1] += "\n" + raw
            else:
                lines.append(raw)
    return found


class IormeshCheck(unittest.TestCase):
    """A quiet Rocky per test: no iormesh process, no namespace, only systemd's eBPF programs."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="0y4-iormesh-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.root, self.stubs, self.bin = self.base / "root", self.base / "stubs", self.base / "bin"
        for path in (self.root / "proc/1", self.root / "proc/700", self.root / "run/netns", self.root / "opt",
                     self.stubs, self.bin):
            path.mkdir(parents=True)
        (self.root / "proc/1/cwd").symlink_to("/")
        (self.root / "proc/700/cwd").symlink_to("/root")
        (self.root / "proc/700/exe").symlink_to("/usr/bin/bash")
        for name in ("pgrep", "ip", "bpftool"):
            (self.bin / name).write_text(STUB)
            (self.bin / name).chmod(0o755)
        (self.stubs / "pgrep.rc").write_text("1\n")   # pgrep: 1 means no process matched
        (self.stubs / "bpftool.out").write_text(SYSTEMD_BPF)
        self.env = dict(os.environ, STUBS=str(self.stubs), PATH="%s:%s" % (self.bin, os.environ["PATH"]))

    def check(self):
        with open(SCRIPT, "rb") as script:
            return subprocess.run(["bash", "-s", "--", "-r", str(self.root)], stdin=script, env=self.env,
                                  capture_output=True, text=True, timeout=SECONDS)

    def assert_finding(self, text):
        result = self.check()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("FINDING: " + text, result.stdout)
        self.assertIn("iormesh-check: 1 finding", result.stdout.splitlines()[-1])

    def test_quiet_guest_is_clean(self):
        result = self.check()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("no-iormesh-process", result.stdout)
        self.assertIn("3 programs, all systemd's", result.stdout)
        self.assertEqual(result.stdout.splitlines()[-1], "iormesh-check: clean")

    def test_an_idle_directory_is_recorded_not_a_finding(self):
        """r30: /opt/iormesh-zw4 existed with no series running."""
        (self.root / "opt/iormesh-zw4").mkdir()
        result = self.check()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn("opt/iormesh-zw4", result.stdout)

    def test_command_line(self):
        (self.stubs / "pgrep.out").write_text("4242 /opt/iormesh-zw4/bin/iormesh run series-3\n")
        (self.stubs / "pgrep.rc").write_text("0\n")
        self.assert_finding("a process names iormesh in its command line")

    def test_process_started_inside_the_directory(self):
        """`cd /opt/iormesh-zw4 && ./run`: no iormesh in the command line, which the r30 script missed."""
        for link, target in (("cwd", "/opt/iormesh-zw4/series"), ("exe", "/opt/iormesh-ab1/bin/runner"),
                             ("cwd", "/run/iormesh"), ("cwd", "/run/iormesh/work")):
            with self.subTest(link=link, target=target):
                proc = self.root / "proc/4243"
                shutil.rmtree(proc, ignore_errors=True)
                proc.mkdir()
                (proc / link).symlink_to(target)
                self.assert_finding("process 4243 has its %s at %s" % (link, target))

    def test_similar_paths_do_not_count(self):
        proc = self.root / "proc/4244"
        proc.mkdir()
        (proc / "cwd").symlink_to("/opt/iormeshlike")
        (proc / "exe").symlink_to("/run/iormesh2/x")
        self.assertEqual(self.check().returncode, 0)

    def test_named_network_namespace(self):
        (self.stubs / "ip.out").write_text("iom-a (id: 0)\n")
        self.assert_finding("1 named network namespace")

    def test_netns_directory_entry(self):
        (self.root / "run/netns/iom-b").write_text("")
        self.assert_finding("1 entry in /run/netns")

    def test_foreign_ebpf_program(self):
        (self.stubs / "bpftool.out").write_text(SYSTEMD_BPF + "77: xdp  name iom_count  tag 0123456789abcdef  gpl\n")
        self.assert_finding("eBPF program that is not systemd's: xdp iom_count")

    def test_unnamed_ebpf_program(self):
        (self.stubs / "bpftool.out").write_text(SYSTEMD_BPF + "78: kprobe  tag 0123456789abcdef  gpl\n")
        self.assert_finding("eBPF program that is not systemd's: kprobe (unnamed)")

    def test_a_listing_that_fails_is_a_finding(self):
        """Fail closed: what could not be listed was not checked."""
        for name, rc, text in (("pgrep", "3", "pgrep failed"), ("ip", "1", "ip netns list failed"),
                               ("bpftool", "255", "bpftool prog list failed")):
            with self.subTest(name=name):
                (self.stubs / (name + ".rc")).write_text(rc + "\n")
                self.assert_finding(text)
                (self.stubs / (name + ".rc")).write_text("1\n" if name == "pgrep" else "0\n")

    def test_no_readable_process_is_a_finding(self):
        """Review round 1: an empty or unreadable /proc must not read as 'no process there'."""
        shutil.rmtree(self.root / "proc")
        (self.root / "proc").mkdir()
        self.assert_finding("no /proc/PID/cwd could be read")

    def test_bpftool_output_without_program_lines_is_a_finding(self):
        """Review round 1: exit 0 with nothing, or with another format, is a failed listing, not zero programs."""
        for text in ("", '[{"id":12,"type":"cgroup_device","name":"sd_devices"}]\n'):
            with self.subTest(text=text):
                (self.stubs / "bpftool.out").write_text(text)
                self.assert_finding("bpftool listed no program line")

    def test_no_bpftool(self):
        """PATH holds the stand-ins and links to the few tools the script and they need, and no bpftool."""
        (self.bin / "bpftool").unlink()
        for name in ("bash", "sh", "cat", "basename", "date", "find", "ls", "grep", "readlink", "awk", "sort", "uniq"):
            (self.bin / name).symlink_to(shutil.which(name))
        self.env["PATH"] = str(self.bin)
        self.assert_finding("no bpftool")

    def test_every_finding_is_counted(self):
        (self.stubs / "ip.out").write_text("a\nb\n")
        (self.root / "run/netns/a").write_text("")
        result = self.check()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(result.stdout.splitlines()[-1], "iormesh-check: 2 findings")

    def test_nothing_is_written(self):
        before = sorted(str(p) for p in self.root.rglob("*"))
        self.check()
        self.assertEqual(sorted(str(p) for p in self.root.rglob("*")), before)

    def test_shellcheck(self):
        if not shutil.which("shellcheck"):
            self.skipTest("no shellcheck")
        result = subprocess.run(["shellcheck", str(SCRIPT)], capture_output=True, text=True, timeout=SECONDS)
        self.assertEqual(result.returncode, 0, result.stdout)

    # The sheet line ----------------------------------------------------------

    def run_line(self):
        found = [ln for ln in blocks(read_capped(DOC))[BLOCK] if not ln.startswith("#")]
        self.assertEqual(len(found), 1)
        (self.base / "session.sh").write_text(SESSION.format(d=self.base, s=REPO, root=self.root))
        result = subprocess.run(["bash", "-c", "source %s && %s" % (self.base / "session.sh", found[0])], env=self.env,
                                capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=SECONDS)
        return result.stdout + result.stderr

    def test_sheet_line_reports_the_script_status(self):
        self.assertEqual(self.run_line().splitlines()[-1], "rc=0")
        self.assertEqual((self.base / "calls").read_text(), "bash -s\n")
        (self.root / "run/netns/iom-b").write_text("")
        output = self.run_line()
        self.assertEqual(output.splitlines()[-1], "rc=1", output)
        saved = sorted(self.base.glob("p0-iormesh-*.txt"))
        self.assertTrue(saved and "FINDING" in saved[-1].read_text())


if __name__ == "__main__":
    unittest.main()

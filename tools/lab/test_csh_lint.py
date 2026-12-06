"""cu4: f3-csh-lint.py, the csh-safety lint of every f3 string in a run sheet (R29-2).

f3's login shell is tcsh. zq3-r29's attempt 2 sent
`doas -n swapoff -a 2>&1 && doas -n swapon -a 2>&1` to f3; tcsh read `2>&1`
as the argument `2` plus `>& 1`, swapoff removed the swap device and failed
on "2", and swapon never ran. These tests pin the lint on that line, on its
patterns, on every published run sheet from zq3-r29 on (and the session.sh
each one sources, when this workstation has it), and, when tcsh is
installed, against the real `tcsh -f -c` with stub commands on PATH.

Workstation only; nothing here contacts a host. Run with:
    python3 -B -m unittest discover -s tools/lab -p 'test_csh_lint.py' -v
"""
import importlib.util
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
TOOL = HERE / "f3-csh-lint.py"
RESULTS = REPO / "docs/lab/results"
R29_SHEET = "docs/lab/results/20261205-zq3-r29-filled-plan/run-sheet.md"
# The commit whose r29 sheet held the line that broke attempt 2.
BROKEN = "08313a1"
OLD_REMOTE = "doas -n swapoff -a 2>&1 && doas -n swapon -a 2>&1"
# Published sheets filled from this date on must lint clean. Older ones are
# records of past runs and stay as they are (zq3-r1's has `2>/dev/null`).
FIRST_LINTED = "20261205"
TCSH = shutil.which("tcsh")


def lint_module():
    spec = importlib.util.spec_from_file_location("f3_csh_lint", TOOL)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def run_lint(*paths):
    done = subprocess.run([sys.executable, "-I", "-B", str(TOOL), *map(str, paths)], capture_output=True, text=True,
                          timeout=60, stdin=subprocess.DEVNULL)
    return done.returncode, done.stdout + done.stderr


def git_show(revision, path):
    """A file at a commit, or None when git or the commit is not available (a tarball checkout)."""
    try:
        done = subprocess.run(["git", "-C", str(REPO), "show", "%s:%s" % (revision, path)], capture_output=True,
                              text=True, timeout=60)
    except OSError:
        return None
    return done.stdout if done.returncode == 0 else None


def published_sheets():
    """Every published filled-plan sheet from FIRST_LINTED on."""
    return [p for p in sorted(RESULTS.glob("*-filled-plan/run-sheet.md")) if p.parent.name[:8] >= FIRST_LINTED]


def sourced_sessions(sheet):
    """The session.sh files a sheet sources, when they exist on this workstation (fills are private)."""
    paths = re.findall(r"^source (/\S+/session\.sh)\s*$", sheet.read_text(encoding="utf-8"), re.M)
    return [Path(p) for p in paths if Path(p).is_file()]


class RedFirst(unittest.TestCase):
    def test_flags_the_line_that_broke_attempt_2(self):
        """main 08313a1's r29 sheet: exactly the attempt-2 swap line is flagged."""
        text = git_show(BROKEN, R29_SHEET)
        if text is None:
            self.skipTest("git history with %s is not available" % BROKEN)
        with tempfile.TemporaryDirectory(prefix="cu4-") as tmp:
            old = Path(tmp) / "run-sheet.md"
            old.write_text(text, encoding="utf-8")
            rc, out = run_lint(old)
        self.assertEqual(rc, 1, out)
        lines = out.splitlines()
        self.assertEqual(len(lines), 1, out)
        self.assertRegex(lines[0], r":1983: digit before > .*: " + re.escape(OLD_REMOTE) + "$")


class Patterns(unittest.TestCase):
    BAD = {
        "f3 'doas -n swapoff -a 2>&1'": "digit before >",
        "f3 'ls /nonexistent 2>/dev/null'": "digit before >",
        "p1ok && f3 \"doas -n swapoff -a 2>&1\"": "digit before >",
        "rcsave x f3 'echo $(date)'": "$(",
        "f3 'cat <<EOF'": "<< here",
        "f3 'if test -e /x; then echo y; fi'": "sh control flow",
        "f3 'for f in a b; do echo $f; done'": "sh control flow",
        "f3 'TZ=UTC date'": "VAR=value",
        "f3 'ls /boot/*hfs*'": "unquoted glob",
        "f3 'ls /dev/vmm/?'": "unquoted glob",
        "f3 'test -e /x || [ -d /y ]'": "unquoted glob",
        "f3 'echo x >| /tmp/f'": ">| (csh",
        "f3 '{ swapoff -a; swapon -a; }'": "{ } grouping",
        "f3 'export LC_ALL=C; date'": "export",
        "tf3 ssh-noop 0 'doas -n true 2>&1'": "digit before >",
        "f3m 'sysctl -n hw.pagesize 2>&1'": "digit before >",
        "f3o 'doas -n true 2>&1'": "digit before >",
        "f3a 'doas -n tar -c -f - x 2>&1'": "digit before >",
        "timeout 10 f3 'swapinfo 2>&1'": "digit before >",
    }
    GOOD = [
        "f3 \"ls $(echo /tmp)\"",                                                        # expanded locally by bash
        "f3 \"doas -n sh -c 'umask 277; test ! -e X 2>/dev/null && cat > X'\" < FILE",   # an sh body
        "printf 'sysctl debug.uma_reclaim=2\\n' | f3 doas -n sh -s | tee out",
        "rcsave p0b-swap f3 doas -n sh -s < $D/sh/p0b-cycle.sh",
        "f3 'env TZ=UTC ps -p 1 -o lstart='",
        "f3 'swapinfo -k' > $E/p0b-post.txt 2>&1",                                       # local redirections
        "f3 sh -s < $D/sh/p1-f3.sh > $E/p1-f3.txt",
        "f3 \"ls '/boot/*hfs*'\"",                                                       # quoted for tcsh: no glob
        "f3 \"awk '{ print }' /etc/fstab\"",                                              # awk's braces, quoted
        "f3 'env LC_ALL=C date'",
        "tf3 ssh-noop 0 'doas -n true'",
        "f3a \"doas -n tar -c -f - $*\" >> \"$E/$name.tar\" 2>> \"$E/$name.stderr\"",
        "f3 \"doas -n $ARM\" > $E/t9-armed.json",                                         # ARM: p10-argv.py output
    ]

    def setUp(self):
        self.m = lint_module()

    def test_bad(self):
        for line, why in self.BAD.items():
            with self.subTest(line):
                remotes = self.m.remote_strings(line)
                self.assertTrue(remotes, line)
                found = [w for r in remotes for w in self.m.problems(r) if w.startswith(why)]
                self.assertTrue(found, (line, remotes, [self.m.problems(r) for r in remotes]))

    def test_good(self):
        for line in self.GOOD:
            with self.subTest(line):
                remotes = self.m.remote_strings(line)
                self.assertTrue(remotes, line)
                for remote in remotes:
                    self.assertEqual(self.m.problems(remote), [], (line, remote))

    def test_tf3_label_and_sequence_are_not_sent(self):
        """tf3 LABEL SEQUENCE F3-ARGS: only F3-ARGS reach tcsh."""
        self.assertEqual(self.m.remote_strings("tf3 observe 7 'doas -n true'"), ["doas -n true"])
        self.assertEqual(self.m.remote_strings("tf3 ssh-noop 0 doas -n true | tee x"), ["doas -n true"])

    def test_remote_string_is_rebuilt(self):
        """Local expansions become X; local redirections, pipes and comments end the string."""
        self.assertEqual(self.m.remote_strings("f3 \"doas -n cat $R/x\" | tee $E/y  # note"), ["doas -n cat X/x"])
        self.assertEqual(self.m.remote_strings("f3 doas -n stat -f \"'%N'\" $(tr a b < f) > out"),
                         ["doas -n stat -f '%N' X"])
        self.assertEqual(self.m.remote_strings("a && f3 'x' && f3m 'y'"), ["x", "y"])

    def test_values_of_ng_and_w_are_linted(self):
        with tempfile.TemporaryDirectory(prefix="cu4-") as tmp:
            bad = Path(tmp) / "session.sh"
            bad.write_text('NG="doas -n /x/guard.py 2>/dev/null"\n', encoding="utf-8")
            rc, out = run_lint(bad)
            self.assertEqual(rc, 1, out)
            self.assertIn("digit before >", out)
            good = Path(tmp) / "good.sh"
            good.write_text('W="$R/bin/w.py --plan $R/p.json --directory /var/tmp/x"\nARM="x 2>&1"\n', encoding="utf-8")
            self.assertEqual(run_lint(good), (0, ""))

    def test_markdown_lints_bash_blocks_only(self):
        text = "```text\nf3 'a 2>&1'\n```\n\n```bash\nf3 'b 2>&1'\n# f3 'c 2>&1'\n```\n"
        with tempfile.TemporaryDirectory(prefix="cu4-") as tmp:
            sheet = Path(tmp) / "run-sheet.md"
            sheet.write_text(text, encoding="utf-8")
            rc, out = run_lint(sheet)
        self.assertEqual(rc, 1, out)
        self.assertEqual(len(out.splitlines()), 1, out)
        self.assertRegex(out, r"run-sheet\.md:6: digit before > .*: b 2>&1\n$")

    def test_usage(self):
        rc, out = run_lint()
        self.assertEqual(rc, 2, out)
        self.assertIn("Usage", out)


class PublishedSheets(unittest.TestCase):
    """The wiring: every fill publishes its sheet here, so a csh-unsafe f3 string fails this suite."""

    def test_published_sheets_lint_clean(self):
        sheets = published_sheets()
        self.assertIn(REPO / R29_SHEET, sheets)
        files = sheets + [s for sheet in sheets for s in sourced_sessions(sheet)]
        rc, out = run_lint(*files)
        self.assertEqual((rc, out), (0, ""), files)

    def test_every_f3_line_of_the_r29_sheet_is_parsed(self):
        """Coverage: each code line naming an f3-family command yields a remote string."""
        m = lint_module()
        calls = 0
        for number, line in m.code_lines("run-sheet.md", (REPO / R29_SHEET).read_text(encoding="utf-8")):
            code = re.sub(r"\s{2,}#.*$", "", line)
            if line.lstrip().startswith("#") or not re.search(r"(?<![\w/.-])(f3|tf3|f3m|f3o|f3a)(?![\w.-])", code):
                continue
            remotes = m.remote_strings(line)
            self.assertTrue(remotes, (number, line))
            calls += len(remotes)
        self.assertGreater(calls, 90)


@unittest.skipUnless(TCSH, "no tcsh on this workstation")
class UnderTcsh(unittest.TestCase):
    """Known-good and known-bad strings through the real `tcsh -f -c`, as sshd runs f3's login shell.

    Stub doas, swapoff and swapon on PATH log their argv. A good string runs
    exactly the intended commands; a bad one does not. The lint must agree.
    """

    INTENDED = ["swapoff -a", "swapon -a"]
    CASES = [
        # (remote string, csh-safe?)
        (OLD_REMOTE, False),
        ("doas -n swapoff -a && doas -n swapon -a", True),
        ("doas -n sh -c 'swapoff -a 2>&1; swapon -a 2>&1'", True),
        ("env TZ=UTC swapoff -a; swapon -a", True),
        ("swapoff $(echo -a); swapon -a", False),
        ("TZ=UTC swapoff -a; swapon -a", False),
        ("swapoff -a /nonexistent-cu4/*; swapon -a", False),
        ("export TZ=UTC && swapoff -a && swapon -a", False),   # with `;` tcsh would go on after the error
        ("{ swapoff -a; swapon -a; }", False),
    ]

    def tcsh(self, remote):
        tmp = tempfile.TemporaryDirectory(prefix="cu4-tcsh-")
        self.addCleanup(tmp.cleanup)
        d = Path(tmp.name)
        (d / "bin").mkdir()
        (d / "home").mkdir()
        log = d / "cmd.log"
        stubs = {"doas": '#!/bin/sh\n[ "$1" = -n ] && shift\nexec "$@"\n'}
        for name in ("swapoff", "swapon"):
            # Like the real tools: any argument other than -a fails.
            stubs[name] = '#!/bin/sh\necho "%s $*" >> "%s"\n[ "$*" = -a ]\n' % (name, log)
        for name, body in stubs.items():
            (d / "bin" / name).write_text(body)
            (d / "bin" / name).chmod(0o755)
        done = subprocess.run(["timeout", "-k", "5", "30", TCSH, "-f", "-c", remote], cwd=d / "home",
                              env={"PATH": "%s:/usr/bin:/bin" % (d / "bin"), "HOME": str(d / "home")},
                              capture_output=True, text=True, stdin=subprocess.DEVNULL)
        ran = log.read_text().splitlines() if log.exists() else []
        stray = sorted(os.listdir(d / "home"))
        return done.returncode, ran, stray

    def test_lint_agrees_with_tcsh(self):
        m = lint_module()
        for remote, safe in self.CASES:
            with self.subTest(remote):
                rc, ran, stray = self.tcsh(remote)
                worked = rc == 0 and ran == self.INTENDED and not stray
                self.assertEqual(worked, safe, (rc, ran, stray))
                self.assertEqual(m.problems(remote) == [], safe, m.problems(remote))

    def test_attempt_2_under_tcsh(self):
        """The R29-2 failure itself: swapoff got "2", swapon never ran, output went to a file named 1."""
        rc, ran, stray = self.tcsh(OLD_REMOTE)
        self.assertEqual(ran, ["swapoff -a 2"])
        self.assertEqual(stray, ["1"])


if __name__ == "__main__":
    unittest.main()

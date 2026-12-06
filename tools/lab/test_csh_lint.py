"""cu4: f3-csh-lint.py, the csh-safety lint of every f3 string in a run sheet (R29-2).

f3's login shell is tcsh. zq3-r29's attempt 2 sent
`doas -n swapoff -a 2>&1 && doas -n swapon -a 2>&1` to f3; tcsh read `2>&1`
as the argument `2` plus `>& 1`, swapoff removed the swap device and failed
on "2", and swapon never ran. These tests pin the lint on that line, on its
patterns, on every published run sheet from zq3-r8 on (and the session.sh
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
# cu4 review round 1: tcsh aborts at "y: Undefined variable." before sh runs the body.
REVIEW_REMOTE = 'swapinfo -k; doas -n sh -c "y=1; echo $y"; date'
REVIEW_REPRO = "f3 '%s'" % REVIEW_REMOTE
# Published sheets filled from this date on (zq3-r8) must lint clean. Older
# ones are records of past runs and stay as they are: the first zq3 sheet has
# `2>/dev/null` in f3 strings, r1-r3 a `<N+1>` placeholder.
FIRST_LINTED = "20261110"
# Filled on FIRST_LINTED but before r8: their session summary sits in a
# ```bash block, and its "one f3 call… }" text reads as an f3 call (a false
# positive in a record that stays as it is).
NOT_LINTED = {"20261110-zq3-r6-filled-plan", "20261110-zq3-r7-filled-plan"}
DATED = re.compile(r"\d{8}-")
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


def published_sheets(results=RESULTS):
    """Every published filled-plan sheet from FIRST_LINTED on (but NOT_LINTED).

    Fails loudly, instead of skipping or including it silently, on a
    *-filled-plan directory whose name does not start with a date, and on a
    selected one without run-sheet.md.
    """
    sheets = []
    for directory in sorted(results.glob("*-filled-plan")):
        name = directory.name
        if not DATED.match(name):
            raise AssertionError("%s: a filled-plan directory must start with YYYYMMDD-" % directory)
        if name[:8] < FIRST_LINTED or name in NOT_LINTED:
            continue
        sheet = directory / "run-sheet.md"
        if not sheet.is_file():
            raise AssertionError("%s: no run-sheet.md" % directory)
        sheets.append(sheet)
    return sheets


def sourced_sessions(sheet):
    """(present, absent) session.sh files a sheet sources; fills are private, so some are absent here."""
    paths = [Path(p) for p in re.findall(r"^source (/\S+/session\.sh)\s*$", sheet.read_text(encoding="utf-8"), re.M)]
    return [p for p in paths if p.is_file()], [p for p in paths if not p.is_file()]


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

    def test_flags_a_double_quoted_sh_body_with_a_variable(self):
        """Review round 1: tcsh expands $y in sh -c "…" first; the scratch lint called this clean."""
        with tempfile.TemporaryDirectory(prefix="cu4-") as tmp:
            session = Path(tmp) / "session.sh"
            session.write_text(REVIEW_REPRO + "\n", encoding="utf-8")
            rc, out = run_lint(session)
        self.assertEqual(rc, 1, out)
        self.assertEqual(out, "%s:1: $ or ` in sh -c \"…\" (tcsh expands it before sh): %s\n" % (session, REVIEW_REMOTE))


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
        # Review round 1: tcsh expands $ and backquotes in a double-quoted sh -c body.
        REVIEW_REPRO: "$ or `",
        "f3 'doas -n sh -c \"echo `date`\"'": "$ or `",
        "f3 'echo a!b'": "! history",
        "f3 \"doas -n sh -c 'echo a!b'\"": "! history",   # even in a single-quoted sh body
        "f3 'ls ${D:-/tmp}'": "${…:-…}",
        "f3 'date &> /dev/null'": "&> (csh",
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
        "f3 'doas -n sh -c \"umask 277; cat > /x\"' < FILE",                              # double body, no $ or `
        "f3 \"doas -n sh -c 'y=1; echo $y'\"",                                            # $y: bash expands it locally
        "f3 'doas -n sh -c '\\''y=1; echo $y'\\'''",                                      # single body: sh's $y
        "f3 'test ! -e /x && echo absent'",
        "f3 'test 1 != 2'",
        "f3 'echo `date` |& cat'",                                                       # valid csh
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
        self.assertIn(RESULTS / "20261110-zq3-r8-filled-plan/run-sheet.md", sheets)
        sessions = [sourced_sessions(sheet) for sheet in sheets]
        present = [p for found, _ in sessions for p in found]
        # A skip must be visible: name every session.sh linted or absent here.
        print("\ncsh lint: %d sheets; session.sh linted: %s; absent here, skipped: %s" % (
            len(sheets), [str(p) for p in present] or "none",
            [str(p) for _, absent in sessions for p in absent] or "none"), file=sys.stderr)
        rc, out = run_lint(*sheets, *present)
        self.assertEqual((rc, out), (0, ""), sheets + present)

    def test_published_sheets_reject_an_undated_directory(self):
        with tempfile.TemporaryDirectory(prefix="cu4-") as tmp:
            results = Path(tmp)
            (results / "zq3-r30-filled-plan").mkdir()
            with self.assertRaisesRegex(AssertionError, "must start with YYYYMMDD-"):
                published_sheets(results)
            (results / "zq3-r30-filled-plan").rename(results / "20261210-zq3-r30-filled-plan")
            with self.assertRaisesRegex(AssertionError, "no run-sheet.md"):
                published_sheets(results)
            (results / "20261210-zq3-r30-filled-plan/run-sheet.md").write_text("", encoding="utf-8")
            (results / "20261109-zq3-r5-filled-plan").mkdir()   # before FIRST_LINTED: not read
            self.assertEqual(published_sheets(results), [results / "20261210-zq3-r30-filled-plan/run-sheet.md"])

    def test_every_f3_line_of_every_published_sheet_is_parsed(self):
        """Coverage: each code line naming an f3-family command yields a remote string, in every linted sheet."""
        m = lint_module()
        for sheet in published_sheets():
            with self.subTest(sheet.parent.name):
                calls = 0
                for number, line in m.code_lines("run-sheet.md", sheet.read_text(encoding="utf-8")):
                    code = re.sub(r"\s{2,}#.*$", "", line)
                    if line.lstrip().startswith("#") or not re.search(
                            r"(?<![\w/.-])(f3|tf3|f3m|f3o|f3a)(?![\w.-])", code):
                        continue
                    remotes = m.remote_strings(line)
                    self.assertTrue(remotes, (number, line))
                    calls += len(remotes)
                self.assertGreater(calls, 90 if sheet == REPO / R29_SHEET else 10)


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
        # Review round 1: tcsh expands $y in a double-quoted sh -c body; swapon never runs.
        ('swapoff -a; doas -n sh -c "y=1; echo $y"; swapon -a', False),
        ('doas -n sh -c "swapoff -a; swapon -a"', True),
        ("doas -n sh -c 'y=-a; swapoff $y'; swapon -a", True),
        ("echo a!b; swapoff -a; swapon -a", False),
        ("swapoff ${x:--a}; swapon -a", False),
        ("swapoff -a &> /dev/null; swapon -a", False),
        ("swapoff `echo -a` |& cat; swapon -a", True),   # backquotes and |& are csh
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

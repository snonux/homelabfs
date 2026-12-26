#!/usr/bin/env python3
"""quickset.py [BASE]: the quick set before a merge (docs/Test-automation.md,
"Which tests run when"). It compares HEAD with its merge base with BASE
(default origin/main) and runs, within about five minutes:

1. both builds, vet for Linux and FreeBSD, lint of the new lines (every finding; a
   golangci-lint that is missing or older than LINT_MIN is a FAIL by name), docs checks;
2. every test that the change adds or edits, in slow packages too;
3. all tests of the changed packages with -short, except the packages in SLOW,
   which alone would take longer than the whole quick set;
4. FIXED: a write, restart, read back and a few crash points over the real daemon,
   a formation of three daemons that run, and three rules: no other command links the CSI driver,
   and every script that can start a VM or names a unix socket is in the list of its test.

Tests that skip themselves are counted, and the quick set always ends with how
many were skipped and why, the most frequent reason first (hl5: 358 tests that
need a mount were skipped for weeks on a machine without root, and nothing said
so). The skipped tests of a changed package run a second time in a user and
mount namespace of their own ("unshare -rm": root there, with the right to
mount, and every mount gone with the namespace) if their reason names a mount
(MOUNT); what still skips there is what is counted, and a failure there is a FAIL. A machine that allows no user namespace gets a NOTE and goes on.

It is not the full suite: that runs once per ten merges. A NOTE is no failure
but something the reviewer has to look at. Exit status: 0 PASS, 1 FAIL, 2 usage.
"""
import concurrent.futures
import json
import os
import re
import subprocess
import sys
import tempfile
import threading
import time

# Measured on 2026-12-23: each takes more than two minutes by itself, also
# with -short. Their changed tests still run (step 2).
SLOW = {f"internal/{p}" for p in (
    "fsservice", "normalnode", "daemoncli", "powercut", "storage/storagecrash",
    "replication/simtest", "csihost")}
FIXED = [
    ("internal/daemoncli", ["TestAbruptProcessLossReplaysAcknowledgedBytes",
                            "TestTornSourceRefusedAndPreserved", "TestNFSServeEndToEnd",
                            # Three daemons get their authority while they run: 0.1 s and 4 s. On
                            # 2026-12-25 a change in normalnode kept every daemon without one.
                            "TestFormationBesideTheAdminSocket", "TestPlacementExchangeBetweenDaemons"]),
    ("internal/storage/storagecrash", ["TestCrashCoverage", "TestCrashSeeds"]),
    ("internal/powercut", ["TestKillKeepsEveryAcknowledgement"]),
    # A rule about what every command links: a change anywhere can break it, as on 2026-12-24.
    ("internal/csidriver", ["TestNoCommandLinksTheDriver"]),
    # Rules about every file, scripts too: what can start a VM, and what names a unix socket, must
    # be in a list. Both forgotten on 2026-12-26, since no Go package had changed; only the full
    # suite said so. 3 s and 1 s.
    ("internal/fencebroker/launchguard", ["TestEveryLaunchPathIsKnown"]),
    ("internal/sockpath", ["TestEverySocketSiteIsKnown"]),
]
# golangci-lint 2.15.0 brings errcheck 1.30, the first that names a dropped error of a channel
# receive ("<-ch" and "case <-ch:" of a chan error). On 2026-12-25 sessions with 2.14.0 said
# "clean" where a newer one found them.
LINT_MIN = (2, 15, 0)
# All findings, not three of a kind (max-same-issues) and fifty of a linter: else cures come in rounds.
LINT_ALL = ["--max-same-issues", "0", "--max-issues-per-linter", "0"]
LIMIT = 280  # seconds for one step; a step that needs more is a FAIL, not a wait
# root in a user namespace and a mount namespace of its own; the tests die with it
NAMESPACE = ["unshare", "-rm", "--fork", "--kill-child"]
# A skip for this reason is a test that needs a mount. Only those go into the namespace: root
# there cannot give a file to another user, take a port below 1024 or load packet rules, and
# tests that say "needs root" for such a thing failed there (measured 2026-12-25: 5 tests in
# internal/admin, csicommand and csihostapi). They stay skipped and are counted.
MOUNT = re.compile(r"\b(tmpfs|u?mounts?|bind|loop)\b", re.I)
SKIPS, LOCK = {}, threading.Lock()  # (package, test) -> why it skipped; one entry per test


def git(*args):
    return subprocess.run(["git", *args], check=True, capture_output=True, text=True).stdout


def changed_lines(base, path):
    """The line numbers of path at HEAD that differ from base."""
    out = set()
    for m in re.finditer(r"^@@ -\S+ \+(\d+)(?:,(\d+))? @@", git("diff", "-U0", base, "HEAD", "--", path), re.M):
        start, count = int(m[1]), int(m[2] if m[2] is not None else 1)
        out.update(range(start, start + max(count, 1)))  # a pure deletion marks its place
    return out


def tests_of(text, lines):
    """The test functions of a file that contain one of lines, and whether
    another line changed that belongs to none (a helper, a table)."""
    names, other, spans = set(), False, []
    begin = None
    rows = text.splitlines()
    for i, row in enumerate(rows, 1):
        m = re.match(r"func (\w+)\(", row)
        if m:
            begin = (i, m[1])
        # gofmt ends a function with a line "}", or leaves it whole on its first line.
        if begin and (row == "}" or m and row.rstrip().endswith("}")):
            spans.append((*begin, i))
            begin = None
    for n in lines:
        if n > len(rows) or not rows[n - 1].strip() or rows[n - 1].lstrip().startswith("//"):
            continue
        name = next((f for a, f, b in spans if a <= n <= b), "")
        if re.match(r"(Test|Fuzz)", name) and name != "TestMain":
            names.add(name)
        elif name or not re.match(r'\s*("|import|\)|package)', rows[n - 1]):
            other = True
    return names, other


def names_at_head(names):
    """Those of names that some test file still has: a changed first line or a move to
    another file removes no test."""
    if not names:
        return set()
    done = subprocess.run(["git", "grep", "-hoE", r"^func Test[A-Za-z0-9_]*", "HEAD", "--", ":/*_test.go"],
                          check=False, capture_output=True, text=True)
    return names & {line.removeprefix("func ") for line in done.stdout.splitlines()}


def plan(base):
    """What changed: tests per package, changed packages, notes, docs or not."""
    tests, packages, tested, notes = {}, set(), set(), []
    files = git("diff", "--name-only", "--diff-filter=d", base, "HEAD").split()
    for path in files:
        pkg = os.path.dirname(path) or "."
        if not path.endswith(".go"):
            continue
        packages.add(pkg)
        if not path.endswith("_test.go"):
            continue
        tested.add(pkg)
        names, other = tests_of(git("show", f"HEAD:{path}"), changed_lines(base, path))
        tests.setdefault(pkg, set()).update(names)
        if other and pkg in SLOW:
            notes.append(f"{path}: a helper changed; only the tests changed themselves run in this slow package")
    for path in files:
        pkg = os.path.dirname(path) or "."
        if path.endswith(".go") and not path.endswith("_test.go") and pkg not in tested:
            notes.append(f"{pkg}: code changed and no test of the package did")
    gone = set(re.findall(r"^-func (Test\w+)", git("diff", base, "HEAD", "--", "*_test.go"), re.M))
    for name in sorted(gone - names_at_head(gone)):
        notes.append(f"{name}: removed or renamed; the merge has to say why")
    return {p: t for p, t in tests.items() if t}, packages, sorted(set(notes)), any(f.endswith(".md") for f in files)


def lint_refusal(found):
    """Why the linter's answer to "version --short" is not accepted; "" if it is. FOUND is None
    if the program is missing."""
    want = ".".join(map(str, LINT_MIN))
    if found is None:
        return f"golangci-lint is missing: install {want} or newer; without it nothing is linted"
    m = re.match(r"v?(\d+)\.(\d+)\.(\d+)", found.strip())
    if not m:
        return f"golangci-lint does not say its version (it said {found.strip()[:80]!r}); {want} or newer is needed"
    if tuple(map(int, m.groups())) < LINT_MIN:
        return (f"golangci-lint {m[0]} is too old: {want} or newer is needed, "
                "since older ones do not see a dropped error of a channel receive")
    return ""


def lint(base, tmp):
    """The lint step: the linter's version first, by name, then every finding on the new lines."""
    try:
        found = subprocess.run(["golangci-lint", "version", "--short"], capture_output=True, text=True, timeout=60)
        found = found.stdout + found.stderr
    except FileNotFoundError:
        found = None
    except subprocess.TimeoutExpired:
        found = "no answer after 60 s"
    why = lint_refusal(found)
    if why:
        print(f"FAIL lint: {why}", flush=True)
        return False
    return run((f"lint (golangci-lint {found.strip()})",
                ["golangci-lint", "run", *LINT_ALL, f"--new-from-rev={base}", "./..."], {}), tmp)


def go_test(pkg, *args):
    return ["go", "test", "-json", "-count=1", f"-timeout={LIMIT}s", *args, "./" + pkg]


def read_json(out):
    """The text of "go test -json" as go test would have printed it with -v, and
    {test: reason} for every test and subtest that was skipped."""
    text, logged, skipped = [], {}, {}
    for line in out.splitlines(keepends=True):
        try:
            e = json.loads(line)
            if not isinstance(e, dict) or "Action" not in e:
                raise ValueError
        except ValueError:
            text.append(line)  # not an event: a message of the go command itself
            continue
        if "Output" in e:
            text.append(e["Output"])
            if m := re.match(r"\s+\S+\.go:\d+: (.*)", e["Output"]):
                logged[e.get("Test")] = m[1].strip()
        if e["Action"] == "skip" and e.get("Test"):
            skipped[e["Test"]] = logged.get(e["Test"], "(the test logged no reason)")
    return "".join(text), skipped


def reason(text, tmp):
    """A skip's reason without what differs from run to run: temporary paths and long numbers."""
    return re.sub(r"\d{3,}", "N", re.sub(re.escape(tmp) + r"[^\s:,;'\")]*", "TMPDIR", text))[:160]


def namespace_refusal():
    """Why this machine gives no user and mount namespace; "" if it does."""
    try:
        r = subprocess.run([*NAMESPACE, "true"], capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.TimeoutExpired) as e:
        return str(e)
    return "" if r.returncode == 0 else (r.stderr.strip() or f"unshare ended with {r.returncode}")[:200]


def in_namespace(name):
    """Whether the skipped tests of the step NAME run again in a namespace: those of a changed
    package once, with its "package" step, or with "changed tests" where a slow package has no such step."""
    kind, _, pkg = name.rpartition(" ")
    return kind == "package" or (kind == "changed tests" and pkg in SLOW)


def again(step, skipped):
    """The step that runs the skipped tests of STEP once more, in a namespace: the same
    go test with -run for exactly those tests (a subtest brings its parent)."""
    name, command, env = step
    tops = sorted({t.split("/")[0] for t in skipped})
    keep, i = [], command.index("-count=1")
    for a in command[i:-1]:
        if keep and keep[-1] == "-run":
            keep.pop()  # its pattern is replaced
        else:
            keep.append(a)
    return (f"{name}, {len(tops)} skipped tests again in a namespace",
            [*NAMESPACE, *command[:i], *keep, "-run", f"^({'|'.join(tops)})$", command[-1]], env)


def steps(base):
    tests, packages, notes, docs = plan(base)
    has_tests = {p for p in packages if any(f.endswith("_test.go") for f in os.listdir(p))}
    checks = [("build", ["go", "build", "./..."], {}), ("build freebsd", ["go", "build", "./..."], {"GOOS": "freebsd"}),
              ("vet", ["go", "vet", "./..."], {}),
              ("vet freebsd", ["go", "vet", "./internal/...", "./cmd/..."], {"GOOS": "freebsd"}),
              ("lint", base, {}),
              # Canary B2 rejudges these saved attempts. Run its offline dependency even
              # for a Go change, since the daemon's accounting sets G4's window.
              ("canary B2 guest gate", ["python3", "-B", "tools/lab/guestgate_eval.py", "evaluate",
                                        "docs/lab/results/20261223-guest-gate-r9"], {})]
    if docs:
        for tool in ("doc_index.py check", "check_doc_size.py", "check_links.py --live", "check_readme_size.py"):
            checks.append((tool, ["python3", *("tools/docs/" + tool).split()], {}))
    runs = []
    for pkg, names in sorted(tests.items()):
        if pkg in SLOW:  # elsewhere step 3 runs them with all others
            runs.append((f"changed tests {pkg}", go_test(pkg, "-run", f"^({'|'.join(sorted(names))})$"), {}))
    for pkg in sorted(has_tests - SLOW):
        runs.append((f"package {pkg}", go_test(pkg, "-short"), {}))
        if tests.get(pkg):  # -short may skip one of them
            runs.append((f"changed tests {pkg}", go_test(pkg, "-run", f"^({'|'.join(sorted(tests[pkg]))})$"), {}))
    for pkg, names in FIXED:
        # Not -short: there the crash tests skip themselves (run looks for it).
        runs.append((f"fixed {pkg}", go_test(pkg, "-v", "-run", f"^({'|'.join(names)})$"), {}))
    return checks, runs, notes


def run(step, tmp, namespace=False):
    """One step. A go test step notes its skipped tests in SKIPS; with NAMESPACE those of a
    step that passed run again there, and what the second run says about them replaces the first."""
    name, command, env = step
    begin, skipped = time.monotonic(), {}
    try:
        # a failing test may print bytes that are no UTF-8; its result must still be told
        r = subprocess.run(command, env={**os.environ, "TMPDIR": tmp, **env}, text=True, errors="replace",
                           timeout=LIMIT + 20, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        ok, out = r.returncode == 0, r.stdout
        if "-json" in command:
            out, skipped = read_json(out)
        if ok and name.startswith("fixed ") and ("--- SKIP" in out or "no tests to run" in out):
            ok, out = False, "a test of the fixed set was skipped or is gone:\n" + out
    except subprocess.TimeoutExpired as e:
        ok, out = False, f"no end after {e.timeout:.0f} s"
    except FileNotFoundError as e:
        ok, out = False, str(e)
    print(f"{'PASS' if ok else 'FAIL'} {name} ({time.monotonic() - begin:.0f} s)", flush=True)
    if not ok:
        print(told(name, out), flush=True)
    pkg = command[-1].removeprefix("./")
    with LOCK:
        if command[0] == "unshare":  # the answer for these tests is the one from the namespace
            tops = set(command[-2][2:-2].split("|"))  # "^(A|B)$"
            for key in [k for k in SKIPS if k[0] == pkg and k[1].split("/")[0] in tops]:
                del SKIPS[key]
        SKIPS.update({(pkg, t): reason(why, tmp) for t, why in skipped.items()})
    need = {t: why for t, why in skipped.items() if MOUNT.search(why)}
    if ok and need and namespace:
        ok = run(again(step, need), tmp)
    return ok


def skipped_lines():
    """How many tests were skipped and why, the most frequent reason first."""
    with LOCK:
        skips = dict(SKIPS)
    if not skips:
        return ["SKIPPED 0 tests"]
    by = {}
    for (pkg, _test), why in skips.items():
        by.setdefault(why, []).append(pkg)
    lines = [f"SKIPPED {len(skips)} tests (subtests count) for {len(by)} reasons; a skip is not a pass:"]
    for why, pkgs in sorted(by.items(), key=lambda kv: (-len(kv[1]), kv[0])):
        where = ", ".join(f"{p} {pkgs.count(p)}" for p in sorted(set(pkgs))[:4])
        lines.append(f"  {len(pkgs):4d}  {why}  [{where}{', ...' if len(set(pkgs)) > 4 else ''}]")
    return lines


def cause(lines):
    """The lines that say why Go tests failed: each FAIL, panic or race with what follows it,
    and what a failed test logged. With -v and parallel cases that stands far above the end
    of the output, under the name of its case, and the end shows only cases that passed."""
    failed = {m[1] for line in lines if (m := re.match(r"\s*--- FAIL: (\S+)", line))}
    out, now, left = [], None, 0
    for line in lines:
        if m := re.match(r"\s*(?:=== (?:RUN|CONT|NAME|PAUSE)|--- \w+:)\s+(\S+)", line):
            now, left = m[1], 0
        if re.match(r"\s*--- FAIL|panic: |fatal error: |WARNING: DATA RACE", line):
            left = 12
        if left or (now in failed and re.match(r"\s+\S+\.go:\d+: ", line)):
            out.append(line[:400])
        left = max(left - 1, 0)
    return out


def told(name, out):
    """What is printed of a failed step: its cause, its end, and where all of it is kept."""
    lines = out.splitlines()
    end = "\n".join(lines[-40:])
    if len(lines) <= 40:
        return end
    # Not below the steps' TMPDIR, which goes away: a rare failure is lost with its output.
    fd, path = tempfile.mkstemp(prefix=f"quickset-{re.sub(r'[^A-Za-z0-9]+', '-', name)}-", suffix=".log")
    with os.fdopen(fd, "w", errors="replace") as f:
        f.write(out)
    return "\n".join([f"all {len(lines)} lines: {path}", *cause(lines)[:80], "the end:", end])


def main(args):
    if len(args) > 1 or (args and args[0].startswith("-")):
        print(__doc__, file=sys.stderr)
        return 2
    os.chdir(git("rev-parse", "--show-toplevel").strip())
    if git("status", "--porcelain", "--untracked-files=no"):
        print("FAIL the worktree has changes that are not committed")
        return 1
    base = git("merge-base", args[0] if args else "origin/main", "HEAD").strip()
    begin = time.monotonic()
    checks, runs, notes = steps(base)
    no_namespace = namespace_refusal()
    if no_namespace:
        notes.append(f"this machine allows no user namespace ({no_namespace}): tests that need a mount stay skipped")
    # A short TMPDIR: the tests make Unix sockets below it.
    with tempfile.TemporaryDirectory(prefix="hfs-q", dir="/tmp", ignore_cleanup_errors=True) as tmp:
        # one after another: they share the build cache
        ok = all([lint(c[1], tmp) if c[0] == "lint" else run(c, tmp) for c in checks])
        if ok:
            with concurrent.futures.ThreadPoolExecutor(max(2, (os.cpu_count() or 4) // 3)) as pool:
                ok = all(list(pool.map(lambda r: run(r, tmp, not no_namespace and in_namespace(r[0])), runs)))
    print("\n".join(skipped_lines()))
    for n in notes:
        print("NOTE", n)
    print(f"RESULT {'PASS' if ok else 'FAIL'} quick set of {git('rev-parse', '--short', 'HEAD').strip()} "
          f"against {base[:8]}, {time.monotonic() - begin:.0f} s")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

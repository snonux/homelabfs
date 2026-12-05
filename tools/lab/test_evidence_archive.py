"""br4: Phase 11 evidence archives, checked and retried once (zq3-r28 R28-6).

Workstation only; no host is contacted. Archives come from the real bsdtar
(and GNU tar, when installed) over local fixture trees. A copy cut the way
f3's bsdtar cut zq3-r28's f3-evidence.tar (`tar: (null)`, rc 1, no
end-of-archive blocks, right before a member's header) is made by cutting
the real tar stream at the forwarder ledger, where the race hit.

The sheet tests apply the br4 edits in docs/lab/Run-sheet-passes.md to the
zq3-r28 Phase 11 block 3 and run each line in its own bash. `ssh` is a
stand-in that records its command, refuses anything but `doas -n tar -c -f
- ...`, runs the real tar locally and can cut or delay its output.
BR4_RED=1 runs the unedited zq3-r28 line instead (the finding this fixes).

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_archive.py' -v
"""
import hashlib
import io
import json
import os
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
TOOL = HERE / "archive-check.py"
DOC = REPO / "docs" / "lab" / "Run-sheet-passes.md"
R28 = REPO / "docs" / "lab" / "results" / "20261129-zq3-r28-filled-plan" / "run-sheet.md"
RED = os.environ.get("BR4_RED") == "1"
MAX_READ = 1 << 22
TARS = [name for name in ("bsdtar", "tar") if shutil.which(name)]
TOPS = ["launch", "guard", "records", "runtime/owner"]
RECORD = 10240


def read_capped(path):
    with open(path, "rb") as stream:
        data = stream.read(MAX_READ + 1)
    assert len(data) <= MAX_READ, "%s is larger than the test reads" % path
    return data


def blocks(text):
    """Every '# ==== BEGIN NAME (...) ====' block: NAME -> its lines."""
    found, name, lines = {}, None, []
    for raw in text.splitlines():
        if raw.startswith("# ==== BEGIN "):
            name, lines = raw[len("# ==== BEGIN "):].split(" (")[0].rstrip(" ="), []
        elif raw.startswith("# ==== END ") and name:
            found[name], name = lines, None
        elif name is not None:
            lines.append(raw)
    return found


def make_tree(root):
    """A staging tree shaped like zq3-r28's $R, with the forwarder ledger."""
    files = {
        "launch/record.json": b'{"vm": "hfs-zq3-test"}\n', "launch/before.json": b"{}\n",
        "launch/uefi-vars.fd": os.urandom(131072), "guard/receipt.json": b'{"exporter": null}\n',
        "guard/runtime.stderr": b"", "records/bhyve-argv.json": b"[]\n",
        "runtime/owner/exporter-diagnostics.json": b"{}\n",
        "runtime/owner/provider-1/controlled-validation-v1.db": os.urandom(200000),
        "runtime/owner/forwarder/forwarding.lock": b"",
        "runtime/owner/forwarder/forwarding": os.urandom(150000),
        "runtime/owner/forwarder/issued": b"x" * 104,
        "runtime/owner/provider-0/controlled-validation-v1.db": os.urandom(300000),
    }
    for name, data in files.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    return root


def tar_bytes(program, root, tops):
    return subprocess.run([program, "-c", "-f", "-", "-C", str(root)] + tops, check=True,
                          capture_output=True, timeout=60).stdout


def cut(data, mid=False):
    """data cut like bsdtar's fatal exit, which writes only whole 10240-byte
    records and no end-of-archive blocks: right before the forwarder
    ledger's header (zq3-r28: there the member boundary was also a record
    boundary, so the copy listed cleanly), or (mid, R25-2) at a record
    boundary inside its data."""
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as archive:
        member = next(m for m in archive if m.name.endswith("forwarder/forwarding"))
    return data[:(member.offset_data + 60000) // RECORD * RECORD] if mid else data[:member.offset]


def check(path, rc=b"0\n", err=b"", tops=TOPS, where=None):
    """archive-check.py on path with these rc and stderr files (written in
    where, default path's directory): (exit, report)."""
    where = Path(where or Path(path).parent)
    rc_path, err_path = where / (Path(path).name + ".rc-file"), where / (Path(path).name + ".err-file")
    rc_path.write_bytes(rc)
    err_path.write_bytes(err)
    result = subprocess.run([sys.executable, "-I", "-B", str(TOOL), str(path), str(rc_path), str(err_path)] + tops,
                            capture_output=True, text=True, timeout=60)
    return result.returncode, json.loads(result.stdout) if result.stdout else result.stderr


@unittest.skipUnless(TARS, "no tar program")
class ArchiveCheck(unittest.TestCase):
    """archive-check.py alone, on archives from the real tar programs."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="br4-check-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.root = make_tree(self.base / "root")

    def archive(self, data, name="copy.tar"):
        path = self.base / name
        path.write_bytes(data)
        return path

    def test_complete_copy(self):
        for program in TARS:
            with self.subTest(tar=program):
                code, report = check(self.archive(tar_bytes(program, self.root, TOPS)))
                self.assertEqual(code, 0, report)
                self.assertTrue(report["complete"] and report["end_marker"])
                self.assertTrue(all(report["tops"].values()))

    def test_cut_before_a_header_lists_cleanly_but_is_incomplete(self):
        """zq3-r28: the listing passed, so only the end marker and the rc show the cut."""
        for program in TARS:
            with self.subTest(tar=program):
                path = self.archive(cut(tar_bytes(program, self.root, TOPS[1:] + ["launch"])))
                listing = subprocess.run([program, "-t", "-f", str(path)], capture_output=True, timeout=60)
                self.assertEqual(listing.returncode, 0, "the r28 check (a listing) must not see the cut")
                code, report = check(path, rc=b"1\n", err=b"tar: (null)\n")
                self.assertEqual(code, 1, report)
                self.assertFalse(report["end_marker"])
                self.assertEqual(report["tops"]["launch"], 0)
                code, report = check(path)  # even with rc 0 and no stderr
                self.assertEqual(code, 1, report)
                self.assertIn("no end-of-archive marker", " ".join(report["problems"]))

    def test_cut_inside_a_member(self):
        """R25-2: the copy stopped inside a member's data."""
        for program in TARS:
            with self.subTest(tar=program):
                code, report = check(self.archive(cut(tar_bytes(program, self.root, TOPS), mid=True)))
                self.assertEqual(code, 1, report)
                self.assertIn("unreadable", " ".join(report["problems"]))

    def test_failed_rc_stderr_and_missing_top(self):
        path = self.archive(tar_bytes(TARS[0], self.root, TOPS))
        self.assertEqual(check(path, rc=b"1\n")[0], 1)
        self.assertEqual(check(path, rc=b"")[0], 1)
        self.assertEqual(check(path, err=b"tar: something\n")[0], 1)
        code, report = check(path, tops=TOPS + ["absent"])
        self.assertEqual(code, 1)
        self.assertEqual(report["problems"], ["no member under absent"])
        self.assertEqual(check(self.archive(b"", "empty.tar"))[0], 1)

    def test_refuses_links_and_bad_tops(self):
        path = self.archive(tar_bytes(TARS[0], self.root, TOPS))
        link = self.base / "link.tar"
        link.symlink_to(path)
        self.assertEqual(check(link)[0], 2)
        self.assertEqual(check(path, tops=["/abs"])[0], 2)
        self.assertEqual(check(path, tops=["../up"])[0], 2)

    def test_unexpected_error_stops_with_2(self):
        """1u4: an internal error is a STOP (2), never "incomplete" (1), so
        evcheck never renames a copy that was not actually checked."""
        path = self.archive(tar_bytes(TARS[0], self.root, TOPS))
        rc_path, err_path = self.base / "rc-file", self.base / "err-file"
        rc_path.write_bytes(b"0\n")
        err_path.write_bytes(b"")
        result = subprocess.run([sys.executable, "-I", "-B", "-c", BOOM, str(TOOL), str(path), str(rc_path),
                                 str(err_path)] + TOPS, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertEqual(result.stdout, "")
        self.assertIn("internal boom", result.stderr)


# archive-check.py's main with read_members raising an unexpected error.
BOOM = r'''import importlib.util, sys
spec = importlib.util.spec_from_file_location("archive_check", sys.argv[1])
tool = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tool)
def boom(*args):
    raise RuntimeError("internal boom")
tool.read_members = boom
sys.exit(tool.main(sys.argv[1:]))
'''


STAND_IN = r'''#!/usr/bin/env python3
import io, os, shlex, subprocess, sys, tarfile, time
args = sys.argv[1:]
command = args[args.index("--") + 2]
with open(os.environ["BR4_CALLS"], "a") as calls:
    calls.write(command + "\n")
words = shlex.split(command)
if words[:6] != ["doas", "-n", "tar", "-c", "-f", "-"]:
    sys.exit(99)  # read-only tar to stdout only
roots = {"/stub/r28": os.environ["BR4_ROOT"], "/var/tmp/hfs-fdescfs-windows": os.environ["BR4_WINDOWS"]}
count_file = os.environ["BR4_CALLS"] + ".count"
count = int(open(count_file).read()) if os.path.exists(count_file) else 0
open(count_file, "w").write(str(count + 1))
modes = os.environ.get("BR4_MODES", "ok").split(",")
mode = modes[min(count, len(modes) - 1)]
if mode == "hang":
    time.sleep(20)
data = subprocess.run([os.environ["BR4_TAR"], "-c", "-f", "-"] + [roots.get(w, w) for w in words[6:]],
                      check=True, capture_output=True, timeout=60).stdout
if mode in ("cut", "cut-quiet") and b"forwarder/forwarding" in data:
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as archive:
        member = next(m for m in archive if m.name.endswith("forwarder/forwarding"))
    sys.stdout.buffer.write(data[:member.offset])  # before its header, as in zq3-r28
    if mode == "cut":
        sys.stderr.write("tar: (null)\n")
        sys.exit(1)
    sys.exit(0)
sys.stdout.buffer.write(data)
'''
SESSION = r"""
D={d}; S={s}; R=/stub/r28; E=$D/evidence; umask 077
O='-F /dev/null -T'; F3KH=-oHostKeyAlias=f3
f3() {{ {ssh} $O $F3KH -- paul@10.20.0.133 "$@" </dev/null; }}
ck() {{ timeout -k 1 10 python3 -I -B "$@"; }}
"""
FENCE = "#!/usr/bin/env python3\nimport os, sys\nopen(os.environ['BR4_CALLS'] + '.fence', 'w').write('\\n'.join(sys.argv[1:]))\n"


def edits():
    """The br4 edit entries: dicts with block, text and ops."""
    entries = []
    for chunk in "\n".join(blocks(read_capped(DOC).decode())["br4 sheet edits"]).split("\n\n"):
        entry = {"ops": []}
        for line in chunk.strip().splitlines():
            key, _, value = line.partition(": ")
            if key == "match":
                entry["block"], _, entry["text"] = value.partition(": ")
            else:
                assert key in ("replace", "with", "after"), line
                entry["ops"].append((key, value))
        entries.append(entry)
    return entries


def apply_edits():
    """The zq3-r28 Phase 11 block 3 with the br4 edits; each matches exactly one line."""
    lines = list(blocks(read_capped(R28).decode())["Phase-11 block 3"])
    for entry in edits():
        assert entry["block"] == "Phase-11 block 3", entry
        at = [i for i, line in enumerate(lines) if entry["text"] in line]
        assert len(at) == 1, "%r matches %d lines" % (entry["text"], len(at))
        line, after, pending = lines[at[0]], [], None
        for key, value in entry["ops"]:
            if key == "replace":
                pending = value
            elif key == "with":
                assert line.count(pending) == 1, pending
                line, pending = line.replace(pending, value), None
            else:
                after.append(value)
        assert pending is None
        lines[at[0]:at[0] + 1] = [line] + after
    return lines


BLOCK = blocks(read_capped(R28).decode())["Phase-11 block 3"] if RED else apply_edits()


def line_with(text):
    found = [line for line in BLOCK if text in line]
    assert len(found) == 1, "%r matches %d lines" % (text, len(found))
    return found[0]


if RED:
    STEP1 = [line_with("> $E/f3-evidence.tar")]
else:
    STEP1 = [line_with("evtar f3-evidence "), line_with("evcheck f3-evidence launch"), line_with("evretry f3-evidence"),
             line_with("evcheck f3-evidence-2 ")]
FENCE_LINE = line_with("p11-fence.py")


@unittest.skipUnless(shutil.which("bsdtar"), "bsdtar (f3's tar) is not installed")
class SheetLines(unittest.TestCase):
    """Phase 11 step 1 lines, each in its own bash, against the ssh stand-in."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="br4-lines-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.d, self.snap, self.bin = self.base / "fill", self.base / "snap", self.base / "bin"
        self.e = self.d / "evidence"
        for path in (self.e, self.d / "sh", self.snap / "tools" / "lab", self.bin, self.base / "windows" / "zq3-r28"):
            path.mkdir(parents=True)
        shutil.copy2(TOOL, self.snap / "tools" / "lab" / TOOL.name)
        (self.base / "windows" / "zq3-r28" / "restoration-summary.json").write_text("{}\n")
        make_tree(self.base / "root")
        ssh = self.bin / "ssh"
        ssh.write_text(STAND_IN)
        ssh.chmod(0o700)
        fence = self.d / "sh" / "p11-fence.py"
        fence.write_text(FENCE)
        functions = "\n".join(blocks(read_capped(DOC).decode())["Evidence archive session functions"]) + "\n"
        self.assertEqual(functions.count("/usr/bin/ssh"), 1)
        self.assertEqual(functions.count("timeout -k 10 300 "), 1)
        functions = functions.replace("/usr/bin/ssh", str(ssh)).replace("timeout -k 10 300 ", "timeout -k 1 3 ")
        session = SESSION.format(d=self.d, s=self.snap, ssh=ssh) + ("" if RED else functions)
        self.assertNotIn("/usr/bin/ssh", session)
        (self.d / "session.sh").write_text(session)
        self.calls = self.base / "calls"
        self.env = dict(os.environ, BR4_CALLS=str(self.calls), BR4_ROOT=str(self.base / "root"),
                        BR4_WINDOWS=str(self.base / "windows"), BR4_TAR="bsdtar")

    def run_line(self, line, modes="ok"):
        inner = "source %s && %s" % (self.d / "session.sh", line)
        result = subprocess.run(["bash", "-c", "bash -c " + shlex.quote(inner)], env=dict(self.env, BR4_MODES=modes),
                                capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=30)
        return result.stdout + result.stderr

    def step1(self, modes):
        return "".join(self.run_line(line, modes) for line in STEP1)

    def remote_calls(self):
        return read_capped(self.calls).decode().splitlines() if self.calls.exists() else []

    def evidence(self):
        """name -> sha256 of every file in $E."""
        return {p.name: hashlib.sha256(read_capped(p)).hexdigest() for p in sorted(self.e.iterdir())}

    def assert_no_incomplete_tar(self, output):
        """Every f3-evidence*.tar that a later line can read is complete."""
        for path in self.e.glob("f3-evidence*.tar"):
            self.assertEqual(check(path, where=self.base)[0], 0, "incomplete %s kept as .tar\n%s" % (path.name, output))

    def test_complete_copy_needs_no_retry(self):
        output = self.step1("ok")
        self.assert_no_incomplete_tar(output)
        self.assertTrue((self.e / "f3-evidence.tar").exists(), output)
        self.assertEqual(len(self.remote_calls()), 1, output)
        if not RED:
            self.assertIn("f3-evidence-complete", output)
            self.assertIn("no-retry-needed", output)
            self.assertIn("f3-evidence-2: not-taken", output)

    def test_cut_copy_is_renamed_and_retried_once(self):
        """zq3-r28 R28-6: the first copy is cut, the one retry is complete."""
        output = self.step1("cut,ok")
        self.assert_no_incomplete_tar(output)
        self.assertTrue((self.e / "f3-evidence-2.tar").exists(), output)
        partial = self.e / "f3-evidence.incomplete.partial"
        self.assertTrue(partial.exists(), output)
        self.assertEqual(read_capped(self.e / "f3-evidence.rc").decode(), "1\n")
        self.assertEqual(read_capped(self.e / "f3-evidence.stderr").decode(), "tar: (null)\n")
        self.assertIn("no end-of-archive marker", read_capped(self.e / "f3-evidence.check.json").decode())
        calls = self.remote_calls()
        self.assertEqual(len(calls), 2, output)
        self.assertEqual(calls[0], calls[1])
        self.assertEqual(calls[0], "doas -n tar -c -f - --exclude control.sock -C /stub/r28 launch guard records runtime/owner")
        before = self.evidence()
        again = self.run_line(STEP1[2], "ok")  # the retry line once more
        self.assertIn("retry-already-taken", again)
        self.assertEqual(len(self.remote_calls()), 2)
        self.assertEqual(self.evidence(), before)

    def test_both_copies_cut_no_third_try(self):
        output = self.step1("cut,cut")
        self.assert_no_incomplete_tar(output)
        self.assertTrue((self.e / "f3-evidence-2.incomplete.partial").exists(), output)
        self.assertIn("f3-evidence-2-incomplete-renamed", output)
        self.assertEqual(len(self.remote_calls()), 2)
        self.assertIn("retry-already-taken", self.run_line(STEP1[2], "ok"))
        self.assertIn("usage", self.run_line("evretry f3-evidence-2", "ok"))
        self.assertEqual(len(self.remote_calls()), 2)

    def test_quiet_cut_is_caught_by_the_end_marker(self):
        """rc 0 and no stderr: only the missing end-of-archive blocks show it."""
        output = self.step1("cut-quiet,ok")
        self.assert_no_incomplete_tar(output)
        self.assertTrue((self.e / "f3-evidence.incomplete.partial").exists(), output)

    def test_retry_line_stops_on_an_unchecked_tar(self):
        """1u4: NAME.tar exists, but no check recorded it complete: evcheck
        STOPPED (rc 2: here an unreadable 70 KiB stderr), or never ran, or
        recorded it incomplete and could not rename it. The retry line STOPs:
        no no-retry-needed, no second copy, nothing changed."""
        if RED:
            self.skipTest("the retry line is new")
        for case in ("checker-stopped", "never-checked", "incomplete-not-renamed"):
            with self.subTest(case=case):
                shutil.rmtree(self.e)
                self.e.mkdir()
                self.calls.unlink(missing_ok=True)
                Path(str(self.calls) + ".count").unlink(missing_ok=True)
                output = self.run_line(STEP1[0], "ok")
                if case == "checker-stopped":
                    with open(self.e / "f3-evidence.stderr", "ab") as stream:
                        stream.write(b"x" * 70000)
                    output += self.run_line(STEP1[1])
                    self.assertIn("evcheck: STOP", output)
                elif case == "incomplete-not-renamed":
                    (self.e / "f3-evidence.check.json").write_text('{"complete": false, "problems": ["x"]}\n')
                self.assertTrue((self.e / "f3-evidence.tar").exists(), output)
                before = self.evidence()
                again = self.run_line(STEP1[2] + "; echo evretry-rc=$?", "ok")
                self.assertNotIn("no-retry-needed", again, output)
                self.assertIn("evretry: STOP", again)
                self.assertIn("evretry-rc=2", again)
                self.assertEqual(self.evidence(), before)
                self.assertEqual(len(self.remote_calls()), 1)

    def test_a_hung_copy_is_bounded(self):
        output = self.step1("hang,ok")
        self.assert_no_incomplete_tar(output)
        self.assertEqual(read_capped(self.e / "f3-evidence.rc").decode(), "124\n", output)
        self.assertTrue((self.e / "f3-evidence-2.tar").exists(), output)

    def test_a_copy_line_never_overwrites(self):
        output = self.step1("cut,ok")
        before = self.evidence()
        calls = len(self.remote_calls())
        again = self.run_line(STEP1[0], "ok")
        self.assertEqual(self.evidence(), before, "evidence changed by a second run\n%s%s" % (output, again))
        self.assertEqual(len(self.remote_calls()), calls)
        self.assertIn("STOP", again)

    def test_fence_line_reads_only_a_complete_copy(self):
        output = self.step1("cut,ok")
        self.run_line(FENCE_LINE)
        names = [Path(p).name for p in read_capped(Path(str(self.calls) + ".fence")).decode().split("\n")]
        self.assertIn("f3-evidence-2.tar", names, output)
        self.assertNotIn("f3-evidence.tar", names)
        self.assertNotIn("f3-evidence.incomplete.partial", names)

    def test_window_archive_lines(self):
        if RED:
            self.skipTest("the window lines are new")
        lines = [line_with("evtar f3-window-evidence "), line_with("evcheck f3-window-evidence zq3"),
                 line_with("evretry f3-window-evidence"), line_with("evcheck f3-window-evidence-2 ")]
        output = "".join(self.run_line(line) for line in lines)
        self.assertIn("f3-window-evidence-complete", output)
        self.assertEqual(self.remote_calls(), ["doas -n tar -c -f - -C /var/tmp/hfs-fdescfs-windows zq3-r28"])


if __name__ == "__main__":
    unittest.main()

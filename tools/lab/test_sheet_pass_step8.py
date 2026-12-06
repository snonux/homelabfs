"""pu4 (R29-5): Phase 11 step 10's window restore needs step 8's p11-unmounted pass.

The lines are the "pu4 Phase-11 steps 8-10" block of
docs/lab/Run-sheet-passes.md. Each runs alone in a new bash with the doc's
pass session functions and the real sheet-pass.py. f3 is a stand-in that
records its calls and keeps the native mount's state in a file. For
`mount -p | REST` it feeds a FreeBSD-style `mount -p` table (tab-separated,
mount point in the second column; the native mount only while it exists,
F3_DECOY=1 adds `…/mnt2` and `…/mnt/sub`) to REST, run by the local sh, so
the line's own grep decides what matches. `umount` removes the mount (or
fails with F3_BUSY=1); F3_DOWN=1 makes every f3 call fail with no output,
as when ssh does not answer. No host is contacted.

PU4_RED=1 runs the same tests on zq3-r29's unedited Phase 11 block 3 lines
(which have no grant line): the restore then runs after a skipped unmount,
which is the slip R29-5 recorded.
"""
import json
import os
import shutil
import subprocess
import tempfile
import time
import unittest
import uuid
from pathlib import Path

from test_sheet_pass_lines import blocks, read_capped

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
DOC = REPO / "docs" / "lab" / "Run-sheet-passes.md"
R29 = REPO / "docs" / "lab" / "results" / "20261205-zq3-r29-filled-plan" / "run-sheet.md"
LINT = HERE / "f3-csh-lint.py"
RED = os.environ.get("PU4_RED") == "1"
LINE_SECONDS = 30
NEW_BLOCK = "pu4 Phase-11 steps 8-10"

SESSION = r"""
D={d}; S={s}; R=/stub/r29; E=$D/evidence; W=/stub/window.py; umask 077
rec() {{ printf '%s\n' "$*" >> "$D/calls"; }}
ck() {{ timeout -k 1 10 python3 -I -B "$@"; }}
f3() {{
    rec "f3 $*"
    cat > /dev/null
    [[ -z ${{F3_DOWN-}} ]] || return 255
    case "$*" in
        "mount -p | "*)
            {{
                printf 'zroot/ROOT/default\t/\t\t\tzfs\trw,noatime,nfsv4acls \t0 0\n'
                printf 'fdescfs\t\t\t/dev/fd\t\t\tfdescfs\trw\t\t0 0\n'
                [[ -z ${{F3_DECOY-}} ]] || printf '/dev/fuse\t%s\tfusefs\trw\t0 0\n' "$R/runtime/mnt2" "$R/runtime/mnt/sub"
                [[ ! -e $D/mounted ]] || printf '/dev/fuse\t%s\tfusefs\trw\t0 0\n' "$R/runtime/mnt"
            }} | sh -c "${{*#mount -p | }}" ;;
        *"umount $R/runtime/mnt"*)
            if [[ -n ${{F3_BUSY-}} ]]; then echo "umount: unmount of $R/runtime/mnt failed: Device busy" >&2; return 1; fi
            rm -f "$D/mounted" ;;
    esac
}}
"""


def lines():
    """The step 8-10 lines: the doc's new block, or zq3-r29's with PU4_RED=1."""
    if RED:
        return blocks(read_capped(R29))["Phase-11 block 3"]
    return blocks(read_capped(DOC))[NEW_BLOCK]


def line(text):
    found = [ln for ln in lines() if text in ln and not ln.startswith("#")]
    assert len(found) == 1, "%r matches %d lines" % (text, len(found))
    return found[0]


CHECK = line("| tee $E/p11-native-check.txt")
UNMOUNT = line('f3 "doas -n umount $R/runtime/mnt"')
# zq3-r29's recheck only printed; the gated recheck writes the file the pass reads.
RECHECK = line("# must print no-native-mount") if RED else line("> $E/p11-native-recheck.txt")
GRANT = None if RED else line("pgrant p11-unmounted")
KEY = line("observer/id_ed25519.pub")
RESTORE = line("$W restore")


class Step8Gate(unittest.TestCase):
    """A fresh fill and evidence directory per test, with the native mount left (R2-6)."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="pu4-step8-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.d = self.base / "fill"
        self.e = self.d / "evidence"
        self.e.mkdir(parents=True)
        (self.d / "session.sh").write_text(SESSION.format(d=self.d, s=REPO))
        passes = "" if RED else "\n".join(blocks(read_capped(DOC))["Pass session functions"]) + "\n"
        (self.d / "passes.sh").write_text(passes)
        (self.d / "mounted").write_text("")
        self.new_attempt()

    def new_attempt(self, started_ns=None):
        """p1begin's file: a new attempt id; started_ns defaults to one second ago."""
        value = {"attempt": str(uuid.uuid4()), "started_ns": started_ns or time.time_ns() - 10 ** 9}
        (self.e / "p1-attempt.json").write_text(json.dumps(value) + "\n")

    def run_line(self, text, **env):
        if text is None:
            return ""
        inner = "source %s && source %s && %s" % (self.d / "session.sh", self.d / "passes.sh", text)
        result = subprocess.run(["bash", "-c", inner], env=dict(os.environ, **env), capture_output=True,
                                text=True, stdin=subprocess.DEVNULL, timeout=LINE_SECONDS)
        return result.stdout + result.stderr

    def calls(self):
        path = self.d / "calls"
        return path.read_text().splitlines() if path.exists() else []

    def restored(self):
        return [c for c in self.calls() if "/stub/window.py restore" in c]

    def assert_restore_refused(self):
        (self.d / "calls").unlink(missing_ok=True)
        output = self.run_line(RESTORE)
        self.assertEqual(self.restored(), [], "the restore ran without step 8:\n" + output)
        self.assertIn("pneed: STOP: p11-unmounted", output)
        self.assertFalse((self.e / "p11-window-restore.txt").exists())
        return output

    def assert_restore_runs(self):
        (self.d / "calls").unlink(missing_ok=True)
        output = self.run_line(RESTORE)
        self.assertEqual(len(self.restored()), 1, output)

    def assert_grant(self, output, granted):
        """The grant line's result; zq3-r29's lines have no grant line, so PU4_RED skips this."""
        if not RED:
            self.assertIn("pass p11-unmounted" if granted else "pgrant: STOP: no pass p11-unmounted", output)

    def step8(self, unmount=True, **env):
        """Step 8 in order (the unmount only when asked), then step 9. Returns the grant's output."""
        self.run_line(CHECK, **env)
        if unmount:
            self.run_line(UNMOUNT, **env)
        self.run_line(RECHECK, **env)
        granted = self.run_line(GRANT, **env)
        self.run_line(KEY, **env)
        return granted

    # Refused ---------------------------------------------------------------

    def test_unmount_skipped(self):
        """R29-5: the check listed the mount and the operator went on without the unmount."""
        self.run_line(CHECK)
        self.assertIn("/dev/fuse", (self.e / "p11-native-check.txt").read_text())
        self.run_line(KEY)
        self.assert_restore_refused()

    def test_unmount_skipped_recheck_and_grant_run(self):
        granted = self.step8(unmount=False)
        self.assert_grant(granted, False)
        self.assert_restore_refused()

    def test_unmount_refused_busy(self):
        granted = self.step8(F3_BUSY="1")
        self.assert_grant(granted, False)
        self.assertTrue((self.d / "mounted").exists())
        self.assert_restore_refused()

    def test_check_failed_no_answer(self):
        """f3 did not answer: an empty recheck file is not no-native-mount."""
        granted = self.step8(F3_DOWN="1")
        self.assert_grant(granted, False)
        self.assert_restore_refused()

    def test_recheck_before_the_unmount(self):
        """A recheck taken before the unmount lists the mount; the unmount alone grants nothing."""
        self.run_line(CHECK)
        self.run_line(RECHECK)
        self.assert_grant(self.run_line(GRANT), False)
        self.run_line(UNMOUNT)
        self.assert_restore_refused()

    def test_failed_regrant_removes_the_old_pass(self):
        self.step8()
        (self.d / "mounted").write_text("")   # a mount back (stand-in): the next recheck lists it
        self.run_line(RECHECK)
        self.assert_grant(self.run_line(GRANT), False)
        self.assertFalse((self.e / "pass-p11-unmounted.json").exists())
        self.assert_restore_refused()

    def test_recheck_file_changed_after_the_grant(self):
        self.step8()
        (self.e / "p11-native-recheck.txt").write_text("/dev/fuse\t/stub/r29/runtime/mnt\tfusefs\trw\t0 0\n")
        self.assert_restore_refused()

    def test_pass_from_another_attempt(self):
        """p1begin scoping: a clean step 8 of an older attempt does not count."""
        self.step8()
        started_ns = json.loads((self.e / "p1-attempt.json").read_text())["started_ns"]
        self.new_attempt(started_ns=started_ns)   # the files stay in time; only the attempt id differs
        output = self.assert_restore_refused()
        if not RED:
            self.assertIn("from another attempt", output)

    # Allowed ---------------------------------------------------------------

    def test_clean_unmount_and_check(self):
        granted = self.step8()
        self.assert_grant(granted, True)
        self.assertFalse((self.d / "mounted").exists())
        self.assert_restore_runs()

    def test_no_mount_to_unmount(self):
        """The check printed no-native-mount: no unmount, the recheck still grants."""
        (self.d / "mounted").unlink()
        self.assert_grant(self.step8(unmount=False), True)
        self.assert_restore_runs()

    # Failure and abort paths before the launch (review round 1) -------------

    def test_pre_launch_abort_runs_step8_first(self):
        """A Phase 4-6 abort: nothing mounted, step 8's check, recheck and grant, then the restore."""
        (self.d / "mounted").unlink()
        for text in (CHECK, RECHECK):
            self.run_line(text)
        self.assertEqual((self.e / "p11-native-check.txt").read_text(), "no-native-mount\n")
        self.assert_grant(self.run_line(GRANT), True)
        self.assert_restore_runs()

    def test_pre_launch_abort_without_step8(self):
        """The same abort going straight to step 10's restore line is refused, and nothing is dispatched."""
        (self.d / "mounted").unlink()
        self.assert_restore_refused()

    # Exact mount-point match (review round 1) --------------------------------

    def test_similar_mount_points_do_not_count(self):
        """…/mnt2 and …/mnt/sub stay mounted: after the native unmount, the recheck still grants."""
        granted = self.step8(F3_DECOY="1")
        if not RED:
            self.assertEqual((self.e / "p11-native-check.txt").read_text(),
                             "/dev/fuse\t/stub/r29/runtime/mnt\tfusefs\trw\t0 0\n")
        self.assert_grant(granted, True)
        self.assert_restore_runs()

    def test_native_mount_among_similar_ones_refuses(self):
        granted = self.step8(unmount=False, F3_DECOY="1")
        self.assert_grant(granted, False)
        self.assert_restore_refused()


@unittest.skipIf(RED, "zq3-r29's lines have no gate block")
class Step8Lines(unittest.TestCase):
    """The block itself: one grant, the restore gated, csh-safe f3 strings."""

    def test_gate_shape(self):
        block = [ln for ln in lines() if not ln.startswith("#")]
        self.assertEqual([ln for ln in block if "p11-unmounted" in ln], [GRANT, RESTORE])
        self.assertTrue(RESTORE.startswith("pneed p11-unmounted && f3 "), RESTORE)
        self.assertTrue(GRANT.startswith("pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount"))
        order = [block.index(ln) for ln in (CHECK, UNMOUNT, RECHECK, GRANT, KEY, RESTORE)]
        self.assertEqual(order, sorted(order))

    def test_lines_lint_clean(self):
        with tempfile.TemporaryDirectory(prefix="pu4-lint-") as tmp:
            sample = Path(tmp) / "sample.md"
            sample.write_text("```bash\n" + "\n".join(lines()) + "\n```\n")
            result = subprocess.run(["python3", "-I", "-B", str(LINT), str(sample)], capture_output=True,
                                    text=True, timeout=LINE_SECONDS)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()

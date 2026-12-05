"""lq4: zq3 run-sheet lines after a failed check, each run alone in its own bash.

The edits in docs/lab/Run-sheet-passes.md are applied to the zq3-r28 sheet,
as the next fill does. Each check line and each later line then runs in a
new bash through the sheet's own wrapper, as an operator's shell starts it.
f3, rocky and ssh only record their calls, so nothing here is a live run:
no host is contacted. sheet-pass.py and vms.sh are the real tools.

LQ4_RED=1 runs the same tests on the unedited zq3-r28 lines (and skips the
new check lines): each later line then runs after its failed check, which
is the finding this task fixes.
"""
import hashlib
import json
import os
import shlex
import shutil
import subprocess
import tempfile
import time
import unittest
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
DOC = REPO / "docs" / "lab" / "Run-sheet-passes.md"
R28 = REPO / "docs" / "lab" / "results" / "20261129-zq3-r28-filled-plan" / "run-sheet.md"
LOCK_DOC = REPO / "docs" / "lab" / "Guest-lock-probe.md"
FILL = Path("/home/paul/tmp/claude/hfs-xz3-20261128-r28/zq3-r28-fill")
RED = os.environ.get("LQ4_RED") == "1"
MAX_READ = 1 << 21
LINE_SECONDS = 30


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


def edits():
    """The doc's edit entries, in order: dicts with match, block, text, ops."""
    entries = []
    for chunk in "\n".join(blocks(read_capped(DOC))["lq4 sheet edits"]).split("\n\n"):
        entry = {"ops": []}
        for line in chunk.strip().splitlines():
            key, _, value = line.partition(": ")
            if key == "match":
                source = "9r4" if value.startswith("9r4: ") else "r28"
                block, _, text = value[len("9r4: "):].partition(": ") if source == "9r4" else value.partition(": ")
                entry.update(source=source, block=block, text=text)
            else:
                assert key in ("prefix", "replace", "with", "after", "before"), line
                entry["ops"].append((key, value))
        entries.append(entry)
    return entries


def sources():
    return {"r28": blocks(read_capped(R28)), "9r4": blocks(read_capped(LOCK_DOC))}


def apply_edits():
    """(source, block) -> the edited lines. Every entry matches exactly one line."""
    result = {}
    for (source, block_map) in sources().items():
        for name, lines in block_map.items():
            result[(source, name)] = list(lines)
    for entry in edits():
        lines = result[(entry["source"], entry["block"])]
        at = [i for i, line in enumerate(lines) if entry["text"] in line]
        assert len(at) == 1, "%s: %r matches %d lines" % (entry["block"], entry["text"], len(at))
        i, before, after, pending = at[0], [], [], None
        line = lines[i]
        for key, value in entry["ops"]:
            if key == "prefix":
                line = value.rstrip() + " " + line
            elif key == "replace":
                pending = value
            elif key == "with":
                assert pending is not None and line.count(pending) == 1, (entry["block"], pending)
                line, pending = line.replace(pending, value), None
            elif key == "after":
                after.append(value)
            else:
                before.append(value)
        assert pending is None, entry
        lines[i:i + 1] = before + [line] + after
    return result


EDITED = None if RED else apply_edits()
ORIGINAL = {(source, name): lines for source, block_map in sources().items() for name, lines in block_map.items()}


def sheet_line(block, text, source="r28"):
    """The one line of block that contains text: edited, or zq3-r28's with LQ4_RED=1."""
    lines = (ORIGINAL if RED else EDITED)[(source, block)]
    found = [line for line in lines if text in line]
    assert len(found) == 1, "%s: %r matches %d lines" % (block, text, len(found))
    return found[0]


def new_line(block, text, source="r28"):
    """A check line that only the edits add; None with LQ4_RED=1."""
    return None if RED else sheet_line(block, text, source)


SESSION = r"""
D={d}; S={s}; R=/stub/r28; G=/stub/g; E=$D/evidence; umask 077
CALLS=$D/calls
rec() {{ printf '%s\n' "$*" >> "$CALLS"; }}
f3() {{ rec "f3 $*"; cat > /dev/null; printf '%s' "${{F3_OUT-}}"; return "${{F3_RC:-0}}"; }}
rocky() {{ rec "rocky $*"; cat > /dev/null; printf '%s' "${{ROCKY_OUT-}}"; return "${{ROCKY_RC:-0}}"; }}
obsfile() {{ rec "obsfile $*"; }}
obs() {{ rec "obs $*"; }}
hpin() {{ [[ ${{HPIN_RC:-0}} == 0 ]] || echo "hpin: a pin differs (stand-in): STOP"; return "${{HPIN_RC:-0}}"; }}
okpin() {{ return 0; }}
p4ok() {{ return 0; }}
caseok() {{ return 0; }}
memgate() {{ echo mem-ok; }}
ck() {{ timeout -k 1 10 python3 -I -B "$@"; }}
sha() {{ sha256sum -- "$1" | cut -c1-64; }}
jf() {{ python3 -I -c 'import json, sys
value = json.load(open(sys.argv[1]))
for key in sys.argv[2:]:
    value = value[int(key)] if isinstance(value, list) else value[key]
print(value)' "$@"; }}
gbudget() {{
    case ${{1:-}} in phase9|T1|T2|T3|T4|T6|T7|T9|T10|T8) ;; *) echo "gbudget: unknown step ${{1:-}}" >&2; return 2 ;; esac
    if [[ ${{GBUDGET:-GO}} == GO ]]; then echo '{{"decision": "GO"}}'; else echo '{{"decision": "STOP"}}'; return 1; fi
}}
K=K; KP=KP; NG=NG; W=W; P=plan; B=0; L=3; U=runtime-1; C=ctl; OUT=$D/ctrl-run; CTL="rec ctl"; CR=cr; ARM=arm; RST=rst
WP=2b27af4c842c64b7a6255d7bcf65e51b90b11d5be9a3946ffa174e5c6b3ee21f
"""
VMS = ("NAME       DATASTORE  LOADER     CPU  MEMORY  VNC             AUTO     STATE\n"
       "freebsd    default    bhyveload  4    1G      -               No       Stopped\n"
       "iom1       default    uefi       2    2G      -               No       %s\n"
       "rocky      default    uefi       4    12G     127.0.0.1:5900  Yes [1]  %s\n"
       "hfs-test0  hfslab     bhyveload  2    2G      -               No       Stopped\n")
SWAP = ("Device          1K-blocks     Used    Avail Capacity\n"
        "/dev/ada0p3       2097152        %s  2097152     0%%\n")
KLD = ("Id Refs Address                Size Name\n"
       " 1   92 0xffffffff80200000  2351f30 kernel\n"
       " 3    1 0xffffffff83643000   628ca0 zfs.ko\n")
LSTART = "Sun Nov 29 15:29:10 2026"
STOCK = "/boot/vmlinuz-5.14.0-741.28.1.el9_9.x86_64"
SAVED = "b26c0ac534534d7fb81b3e0698558bc3-5.14.0-741.28.1.el9_9.x86_64"
ENTRY = "b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3"
RECHECK = {"boottime_equal": True, "descriptor_equals_owned": True, "facts_boot_equal": True,
           "owned_supported_fdescfs": True, "pass": True, "rocky_lstart_equal": True}
DESCRIPTOR = {"version": "homelabfs-descriptor-exec/1", "platform": "freebsd/amd64", "mount_type": "fdescfs",
              "mount_id": "5900ff29:00000059", "mount_flags": 0, "supported": True, "publication": None}
GUARD = {"argv": ["x"], "error": None, "exit": 0, "native_accepted": False}
GOTEST = ("=== RUN   TestDescriptorExecNativeUnsupported\n"
          "--- PASS: TestDescriptorExecNativeUnsupported (0.02s)\nPASS\n")
SELECT = {"next_action": "f3, immediately: tools/lab/vms.sh --approved-action stop-rocky",
          "state": {"default_kernel": STOCK, "next_entry": ENTRY, "saved_entry": SAVED}, "step": "select"}
CHECK = (json.dumps({"boot_id": "x", "expect": "stock", "ok": True, "problems": [],
                     "release": "5.14.0-741.28.1.el9_9.x86_64",
                     "state": {"default_kernel": STOCK, "next_entry": "", "saved_entry": SAVED}, "step": "check"},
                    indent=1) + "\nsaved_entry=%s\nnext_entry=\n%s\n" % (SAVED, STOCK))
STAND_IN = "#!/bin/sh\nprintf '%s\\n' \"$(basename \"$0\") $*\" >> \"$LQ4_CALLS\"\ncat > /dev/null\nexit 0\n"
RECORDING_PY = ("import os, sys\nwith open(os.environ['LQ4_CALLS'], 'a') as calls:\n"
                "    calls.write(' '.join(['bootstrap.py'] + sys.argv[1:]) + '\\n')\n")
EXIT_BY_ENV = "#!/usr/bin/env python3\nimport os, sys\nprint('%s', os.environ.get('{0}', 'GO'))\nsys.exit(0 if os.environ.get('{0}', 'GO') == 'GO' else 1)\n"


class SheetLines(unittest.TestCase):
    """A fresh fill and evidence directory per test; every line in its own bash."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="lq4-lines-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.d, self.snap, self.bin = self.base / "fill", self.base / "snap", self.base / "bin"
        self.e = self.d / "evidence"
        for path in (self.e, self.d / "sh", self.d / "stage", self.d / "facts", self.d / "bin",
                     self.snap / "tools" / "lab" / "retained9p", self.bin):
            path.mkdir(parents=True)
        for name in ("sheet-pass.py", "vms.sh", "check-lock-report.py"):
            shutil.copy2(HERE / name, self.snap / "tools" / "lab" / name)
        self.script(self.snap / "tools/lab/retained9p/bootstrap.py", RECORDING_PY)
        (self.snap / "tools/lab/retained9p/observer_key.py").write_text("")
        self.script(self.bin / "ssh", STAND_IN)
        self.script(self.d / "bin/sign_watch.py", "#!/usr/bin/env python3\nimport sys\nsys.stdout.write(sys.stdin.read())\n")
        self.script(self.d / "sh/n1-gate.py", EXIT_BY_ENV.format("N1") % "nightly-gate:")
        self.script(self.d / "sh/p5-recheck.py", EXIT_BY_ENV.format("RECHECK") % "p5-recheck:")
        session = SESSION.format(d=self.d, s=self.snap)
        assert "/usr/bin/ssh" not in session
        (self.d / "session.sh").write_text(session)
        passes = "" if RED else "\n".join(blocks(read_capped(DOC))["Pass session functions"]) + "\n"
        (self.d / "passes.sh").write_text(passes)
        self.env = dict(os.environ, PATH="%s:%s" % (self.bin, os.environ["PATH"]),
                        LQ4_CALLS=str(self.d / "calls"))
        self.new_attempt()

    def new_attempt(self):
        """An empty evidence directory and a new Phase 1 attempt (p1begin's file)."""
        shutil.rmtree(self.e)
        self.e.mkdir()
        self.forget_calls()
        self.write("p1-attempt.json", {"attempt": str(uuid.uuid4()), "started_ns": time.time_ns() - 10 ** 9})

    @staticmethod
    def script(path, text):
        path.write_text(text)
        path.chmod(0o700)

    def write(self, name, text, where=None):
        path = (where or self.e) / name
        path.write_text(text if isinstance(text, str) else json.dumps(text) + "\n")
        return path

    def run_line(self, line, **env):
        """One sheet line in a new bash, inside the sheet's wrapper (its quoting included)."""
        if line is None:
            return ""
        inner = "source %s && source %s && { test ! -e %s/vars.env || source %s/vars.env; } && %s" % (
            self.d / "session.sh", self.d / "passes.sh", self.d, self.d, line)
        result = subprocess.run(["bash", "-c", "bash -c " + shlex.quote(inner)], env=dict(self.env, **env),
                                capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=LINE_SECONDS)
        return result.stdout + result.stderr

    def calls(self):
        path = self.d / "calls"
        return read_capped(path).splitlines() if path.exists() else []

    def forget_calls(self):
        (self.d / "calls").unlink(missing_ok=True)

    def assert_runs(self, line, word, **env):
        self.forget_calls()
        output = self.run_line(line, **env)
        self.assertTrue([c for c in self.calls() if word in c], "the line did not run: %s\n%s" % (line[:120], output))

    def assert_refused(self, line, **env):
        self.forget_calls()
        output = self.run_line(line, **env)
        self.assertEqual(self.calls(), [], "the later line ran after a failed check: %s\n%s" % (line[:160], output))
        self.assertIn("STOP", output)
        return output

    def grant(self, *lines, **env):
        for line in lines:
            output = self.run_line(line, **env)
            if line is not None:
                self.assertRegex(output, r"(?m)^(pass |p5-pass )", "%s\n%s" % (line, output))


def vms(iom="Stopped", rocky="Running (54016)", used="0"):
    return VMS % (iom, rocky) + SWAP % used


class Phase5(SheetLines):
    """select and stop-rocky against the nightly gate, the rechecks and the VM checks."""

    def setUp(self):
        super().setUp()
        self.write("p4-unsupported-before.txt", GUARD)
        self.write("p4-unsupported-before.stdout", GOTEST)
        self.write("p4-process-observer-check.json", {"pass": True, "stderr_empty": True})
        self.write("p4-window-setup.rc", "0\n")
        self.write("p4-window-qualify.txt", GUARD)
        self.write("p4-check-descriptor-exec.txt", DESCRIPTOR)
        for prefix in ("p5", "p5a"):
            for name in ("boottime.txt", "rocky-lstart.txt", "facts.json", "owned.json"):
                self.write("%s-%s" % (prefix, name), "x\n")
            self.write(prefix + "-recheck.json", RECHECK)
            self.write(prefix + "-iom-swap.txt", vms())
            self.write(prefix + "-vmm.txt", "rocky\n")
        self.write("p5-estimate.json", {"drain_recommended": True, "short_of_bar": False})
        self.write("p5-uma-before.txt", "pagesize 4096\n")
        self.write("p5-uma-reclaim.txt", "debug.uma_reclaim: 0 -> 0\n")
        self.write("p5-uma-after.txt", "pagesize 4096\n")
        self.write("p3-kernel-install.json", {"entry_id": ENTRY, "next_entry": "", "step": "install"})
        self.write("p3-kernel-check.txt", CHECK)
        self.write("p5b-rocky-lstart.txt", LSTART + "\n")
        self.write("p5b-iom-swap.txt", vms())
        self.write("p5b-vmm.txt", "rocky\n")
        self.drain = sheet_line("Phase-5 block 4", "debug.uma_reclaim=2")
        self.select = sheet_line("Phase-5 block 6", "$K select $KP")
        self.stop = sheet_line("Phase-5 block 9", "--approved-action stop-rocky")

    PHASE4 = (("Phase-4 block 3", "pgrant p4-unsupported-run"), ("Phase-4 block 3", "pgrant p4-unsupported-test"),
              ("Phase-4 block 4", "pgrant p4-observer"), ("Phase-4 block 5", "pgrant p4-setup"),
              ("Phase-4 block 5", "pgrant p4-qualify"), ("Phase-4 block 5", "pgrant p4-descriptor"))

    def phase4_passes(self):
        self.grant(*[new_line(*g) for g in self.PHASE4])

    def test_select_needs_every_phase4_pass(self):
        """Checklist A: setup, qualify and the descriptor check too, not only step 1 and 1a."""
        for name, text in (("p4-window-setup.rc", "1\n"), ("p4-window-qualify.txt", dict(GUARD, exit=1)),
                           ("p4-check-descriptor-exec.txt", dict(DESCRIPTOR, supported=False))):
            with self.subTest(name=name):
                self.setUp()
                self.write(name, text)
                for g in self.PHASE4:
                    self.run_line(new_line(*g))
                self.grant(new_line("Phase-5 block 2", "p5pass 1 p5"), new_line("Phase-5 block 5", "pgrant p5-drain"),
                           new_line("Phase-5 block 5", "p5pass A p5a"))
                self.assert_refused(self.select)

    def checklist_a(self, **env):
        self.phase4_passes()
        self.grant(new_line("Phase-5 block 2", "p5pass 1 p5"), **env)
        self.grant(new_line("Phase-5 block 5", "pgrant p5-drain"), new_line("Phase-5 block 5", "p5pass A p5a"), **env)

    def selected(self):
        self.write("p5-select.json", SELECT)

    def test_good_path_runs_each_step_once(self):
        self.checklist_a()
        self.assert_runs(self.select, "select")
        self.assert_refused(self.select)                      # never twice in one run
        self.selected()
        self.grant(new_line("Phase-5 block 7", "p5pass B p5b"))
        self.assert_runs(self.stop, "stop-rocky")             # the real vms.sh reaches its ssh
        self.assert_refused(self.stop)

    def test_drain_needs_step_1_and_runs_once(self):
        self.grant(new_line("Phase-5 block 2", "p5pass 1 p5"))
        self.assert_runs(self.drain, "doas -n sh -s")
        self.assert_refused(self.drain)

    def test_drain_not_recommended(self):
        self.write("p5-estimate.json", {"drain_recommended": False, "short_of_bar": False})
        self.grant(new_line("Phase-5 block 2", "p5pass 1 p5"))
        self.assert_refused(self.drain)

    def test_nightly_gate_stop(self):
        self.checklist_a()
        for line in (self.drain, self.select):
            self.assert_refused(line, N1="STOP")
        self.selected()
        self.grant(new_line("Phase-5 block 7", "p5pass B p5b"))
        self.assert_refused(self.stop, N1="STOP")

    def test_nightly_gate_stop_at_the_check(self):
        self.phase4_passes()
        self.run_line(new_line("Phase-5 block 2", "p5pass 1 p5"), N1="STOP")
        self.assert_refused(self.drain)
        self.run_line(new_line("Phase-5 block 5", "p5pass A p5a"), N1="STOP")
        self.assert_refused(self.select)

    def failed_checklist_a(self, name, text, **env):
        self.write(name, text)
        self.phase4_passes()
        self.grant(new_line("Phase-5 block 5", "pgrant p5-drain"))
        self.run_line(new_line("Phase-5 block 5", "p5pass A p5a"), **env)
        self.assert_refused(self.select)

    def test_recheck_field_false(self):
        self.failed_checklist_a("p5a-recheck.json", dict(RECHECK, rocky_lstart_equal=False, **{"pass": False}))

    def test_recheck_helper_refuses(self):
        self.failed_checklist_a("p5a-recheck.json", RECHECK, RECHECK="STOP")

    def test_recheck_missing(self):
        self.failed_checklist_a("p5a-recheck.json", "")

    def test_iormesh_vm_running(self):
        self.failed_checklist_a("p5a-iom-swap.txt", vms(iom="Running (777)"))

    def test_rocky_restarted(self):
        self.failed_checklist_a("p5a-iom-swap.txt", vms(rocky="Running (9999)"))

    def test_swap_in_use(self):
        self.failed_checklist_a("p5a-iom-swap.txt", vms(used="4096"))

    def test_unmanaged_vmm_context(self):
        self.failed_checklist_a("p5a-vmm.txt", "iom1\nrocky\n")

    def test_vmm_read_failed(self):
        self.failed_checklist_a("p5a-vmm.txt", "")

    def test_phase4_observer_failed(self):
        self.write("p4-process-observer-check.json", {"pass": False})
        self.grant(new_line("Phase-5 block 2", "p5pass 1 p5"))
        self.grant(new_line("Phase-5 block 5", "pgrant p5-drain"), new_line("Phase-5 block 5", "p5pass A p5a"))
        self.assert_refused(self.select)

    def test_drain_skipped_although_recommended(self):
        (self.e / "p5-uma-reclaim.txt").unlink()
        self.phase4_passes()
        self.grant(new_line("Phase-5 block 5", "p5pass A p5a"))
        self.run_line(new_line("Phase-5 block 5", "pgrant p5-drain"))
        self.assert_refused(self.select)

    def test_evidence_changed_after_the_check(self):
        self.checklist_a()
        self.write("p5a-vmm.txt", "rocky \n")
        self.assert_refused(self.select)

    def test_pass_from_an_earlier_attempt(self):
        self.checklist_a()
        self.write("p1-attempt.json", {"attempt": str(uuid.uuid4()), "started_ns": time.time_ns()})
        self.assert_refused(self.select)

    def failed_select(self, select):
        self.checklist_a()
        self.assert_runs(self.select, "select")
        self.write("p5-select.json", select)
        self.run_line(new_line("Phase-5 block 7", "p5pass B p5b"))
        self.assert_refused(self.stop)

    def test_select_failed_empty(self):
        self.failed_select("")

    def test_select_failed_error(self):
        self.failed_select({"error": "Refused: next_entry is already set"})

    def test_select_chose_another_entry(self):
        self.failed_select(dict(SELECT, state=dict(SELECT["state"], next_entry="other")))

    def test_select_moved_the_default(self):
        self.failed_select(dict(SELECT, state=dict(SELECT["state"], default_kernel="/boot/vmlinuz-6.1.190-hfs-xz3")))

    def test_rocky_changed_before_stop(self):
        self.checklist_a()
        self.assert_runs(self.select, "select")
        self.selected()
        self.write("p5b-rocky-lstart.txt", "Mon Nov 30 08:00:00 2026\n")
        self.run_line(new_line("Phase-5 block 7", "p5pass B p5b"))
        self.assert_refused(self.stop)

    def test_stop_needs_checklist_b(self):
        self.checklist_a()
        self.assert_runs(self.select, "select")
        self.selected()
        self.assert_refused(self.stop)

    def test_cleanup_lines_need_no_pass(self):
        """Phase 5 block 8 (U1, key removal, U2, window) runs with no pass at all."""
        for line in ORIGINAL[("r28", "Phase-5 block 8")]:
            if line.startswith("#"):
                continue
            edited = sheet_line("Phase-5 block 8", line)
            self.assertNotIn("pneed", edited)
            self.assertNotIn("p5ok", edited)
        self.assert_runs(sheet_line("Phase-5 block 8", "$K cancel $KP"), "cancel")
        self.assert_runs(sheet_line("Phase-5 block 8", "$K remove $KP"), "remove")


ADMISSION = (SWAP % "0" + VMS % ("Stopped", "Stopped") + "no-vmm\nfdescfs\t\t\t/dev/fd\t\t\tfdescfs\trw\t\t0 0\n")
STOPPED = VMS % ("Stopped", "Stopped") + "no-rocky-process\nno-vmm\nre0 lo0 vm-public\n"
REQUEST = "/root/hfs-zq3-zq3-r28-pod/request.json"
F1 = "facts/f3-usr-bin-ssh-20261129T153117Z.sha256"
FILL_FILES = {"D:stage/f3-stage.tar": "", "D:stage/rocky-stage.tar": "", "D:fdescfs-plan/plan.json": "{}\n",
              "D:stage/f3-expected.sha256r": "aa /x\n", "D:stage/f3-expected.stat": "-r-x root wheel 1 /x\n",
              "D:stage/rocky-expected.sha256sum": "bb  /y\n", "D:" + F1: "cc /usr/bin/ssh\n"}


class OtherPhases(SheetLines):
    """Phases 2-4 and 6-10: each gated line after each failed check, and once with every check passed."""

    def lay_out(self, files):
        for name, text in dict(FILL_FILES, **files).items():
            if text is None:
                continue
            path = self.d / name[2:] if name.startswith("D:") else self.e / name
            path.parent.mkdir(parents=True, exist_ok=True)
            self.write(path.name, text, path.parent)

    def gate(self, later, word, files, grants, failures):
        """The later line runs once its checks passed, and refuses after each failure.

        later and grants are (block, text) or (block, text, source); failures
        are (label, changed files, environment).
        """
        later_line = sheet_line(*later)
        with self.subTest(case="all checks passed"):
            self.new_attempt()
            self.lay_out(files)
            self.grant(*[new_line(*g) for g in grants])
            self.assert_runs(later_line, word)
        for label, changed, env in failures:
            with self.subTest(case=label):
                self.new_attempt()
                self.lay_out(dict(files, **changed))
                for g in grants:
                    self.run_line(new_line(*g), **env)
                self.assert_refused(later_line, **env)

    def test_phase2_extraction(self):
        self.gate(("Phase-2 block 1", "doas -n tar -x"), "tar -x",
                  {"p1a-modules-after-unload.txt": KLD, "p2-absent.txt": "absent\n"},
                  [("Phase-1a block 1", "pgrant p1a-unloaded"), ("Phase-2 block 1", "pgrant p2-absent")],
                  [("fusefs still loaded", {"p1a-modules-after-unload.txt": KLD + "45 1 0xffffffff8 1 fusefs.ko\n"}, {}),
                   ("kldstat failed", {"p1a-modules-after-unload.txt": ""}, {}),
                   ("a path exists", {"p2-absent.txt": ""}, {})])

    def test_phase3_rocky_extraction(self):
        self.gate(("Phase-3 block 1", "rocky 'tar -x -p"), "tar -x",
                  {"p2-f3.sha256r": "aa /x\n", "p2-f3.stat": "-r-x root wheel 1 /x\n", "p3-absent.txt": "checked\n"},
                  [("Phase-2 block 1", "pgrant p2-hash"), ("Phase-2 block 1", "pgrant p2-stat"),
                   ("Phase-3 block 1", "pgrant p3-absent")],
                  [("f3 hash differs", {"p2-f3.sha256r": "ab /x\n"}, {}),
                   ("f3 mode differs", {"p2-f3.stat": "-rwx root wheel 1 /x\n"}, {}),
                   ("a Rocky path exists", {"p3-absent.txt": "EXISTS /etc/homelabfs\nchecked\n"}, {}),
                   ("the Rocky check failed", {"p3-absent.txt": ""}, {})])

    def test_phase3_install_stage_and_build(self):
        for text, word in (("$K install", "install"), ("- stage --run-id", " stage "), ("pod_fixture.py build", "build")):
            self.gate(("Phase-3 block 1", text), word, {"p3-rocky.sha256sum": "bb  /y\n"},
                      [("Phase-3 block 1", "pgrant p3-hash")],
                      [("Rocky hash differs", {"p3-rocky.sha256sum": "bc  /y\n"}, {}),
                       ("Rocky hash missing", {"p3-rocky.sha256sum": None}, {})])

    def phase4_start(self):
        return {"p4-f3-ssh.sha256r": "cc /usr/bin/ssh\n", "p4-rocky-pin.txt": LSTART + "\nrocky\n" + KLD,
                "p4-plan.sha256r": "2b27af4c842c64b7a6255d7bcf65e51b90b11d5be9a3946ffa174e5c6b3ee21f "
                                   "/stub/r28/records/fdescfs-plan.json\n"}

    def test_phase4_plan_write_and_first_guard(self):
        start = self.phase4_start()
        grants = [("Phase-4 block 1", "pgrant p4-f1"), ("Phase-4 block 1", "pgrant p4-rocky-pin")]
        failures = [("ssh hash changed", {"p4-f3-ssh.sha256r": "cd /usr/bin/ssh\n"}, {}),
                    ("another vmm context", {"p4-rocky-pin.txt": LSTART + "\nrocky\nhfs-zq3-x\n" + KLD}, {}),
                    ("Rocky restarted", {"p4-rocky-pin.txt": "Mon Nov 30 08:00:00 2026\nrocky\n" + KLD}, {}),
                    ("fusefs loaded", {"p4-rocky-pin.txt": LSTART + "\nrocky\n" + KLD + "45 1 0xff 1 fusefs.ko\n"}, {})]
        self.gate(("Phase-4 block 2", "umask 277"), "umask 277", start, grants, failures)
        self.gate(("Phase-4 block 3", "memgate p4 1 &&"), "unsupported-before", start,
                  grants + [("Phase-4 block 2", "pgrant p4-plan")],
                  failures + [("plan hash differs", {"p4-plan.sha256r": "00 /stub/r28/records/fdescfs-plan.json\n"}, {})])

    def test_phase4_process_observer_guard(self):
        self.gate(("Phase-4 block 4", "--stage process-observer"), "process-observer",
                  {"p4-unsupported-before.txt": GUARD, "p4-unsupported-before.stdout": GOTEST},
                  [("Phase-4 block 3", "pgrant p4-unsupported-run"), ("Phase-4 block 3", "pgrant p4-unsupported-test")],
                  [("guard error", {"p4-unsupported-before.txt": dict(GUARD, error="free pages", exit=None)}, {}),
                   ("test skipped", {"p4-unsupported-before.stdout": GOTEST.replace("--- PASS", "--- SKIP")}, {}),
                   ("stdout not read", {"p4-unsupported-before.stdout": None}, {})])

    def test_phase4_setup(self):
        self.gate(("Phase-4 block 5", "$W setup"), "W setup",
                  dict(self.phase4_start(), **{"p4-process-observer-check.json": {"pass": True},
                                               "p4-window-absent.txt": "absent\n"}),
                  [("Phase-4 block 2", "pgrant p4-plan"), ("Phase-4 block 4", "pgrant p4-observer"),
                   ("Phase-4 block 5", "pgrant p4-window-absent")],
                  [("observer check failed", {"p4-process-observer-check.json": {"pass": False}}, {}),
                   ("window directory exists", {"p4-window-absent.txt": ""}, {})])

    def after_setup(self, **env):
        """Phase 4 up to setup, then setup itself (rcsave) and its pass."""
        self.new_attempt()
        self.lay_out(dict(self.phase4_start(), **{"p4-process-observer-check.json": {"pass": True},
                                                  "p4-window-absent.txt": "absent\n",
                                                  "p4-window-qualify.txt": GUARD,
                                                  "p4-check-descriptor-exec.txt": DESCRIPTOR,
                                                  "observer-id_ed25519.pub": "ssh-ed25519 AAAA\n"}))
        self.grant(new_line("Phase-4 block 2", "pgrant p4-plan"), new_line("Phase-4 block 4", "pgrant p4-observer"),
                   new_line("Phase-4 block 5", "pgrant p4-window-absent"))
        self.run_line(sheet_line("Phase-4 block 5", "$W setup"), **env)
        self.run_line(new_line("Phase-4 block 5", "pgrant p4-setup"))

    def later_phase4_lines(self):
        return [(sheet_line("Phase-4 block 5", "--stage qualify"), "qualify")] + [
            (sheet_line(b, t), w) for b, t, w in (
                ("Phase-4 block 5", "doas -n kldload /boot/kernel/fusefs.ko", "kldload"),
                ("Phase-4 block 6", "ssh-keygen", "ssh-keygen"),
                ("Phase-4 block 6", "cat > /root/hfs-zq3-zq3-r28-incoming/id_ed25519.pub", "id_ed25519.pub"),
                ("Phase-4 block 6", "- enrol --run-id", "enrol"))]

    def test_phase4_after_setup(self):
        self.after_setup()
        (qualify, word), *later = self.later_phase4_lines()
        self.assert_runs(qualify, word, F3_OUT=json.dumps(GUARD) + "\n")   # its reply goes to p4-window-qualify.txt
        self.grant(new_line("Phase-4 block 5", "pgrant p4-qualify"), new_line("Phase-4 block 5", "pgrant p4-descriptor"))
        for line, word in later:
            self.assert_runs(line, word)

    def test_phase4_setup_failed(self):
        self.after_setup(F3_RC="1")
        self.run_line(new_line("Phase-4 block 5", "pgrant p4-qualify"))
        self.run_line(new_line("Phase-4 block 5", "pgrant p4-descriptor"))
        for line, _ in self.later_phase4_lines():
            self.assert_refused(line)

    def test_phase4_qualify_or_descriptor_failed(self):
        for name, text in (("p4-window-qualify.txt", dict(GUARD, exit=1)),
                           ("p4-check-descriptor-exec.txt", dict(DESCRIPTOR, supported=False))):
            with self.subTest(name=name):
                self.after_setup()
                self.write(name, text)
                self.run_line(new_line("Phase-4 block 5", "pgrant p4-qualify"))
                self.run_line(new_line("Phase-4 block 5", "pgrant p4-descriptor"))
                for line, _ in self.later_phase4_lines()[1:]:
                    self.assert_refused(line)

    def test_phase7_host_setup(self):
        self.gate(("Phase-7 block 1", "host.py setup"), "host.py setup",
                  {"p5-stopped.txt": STOPPED, "p6-admission.txt": ADMISSION, "p6-bar.json": {"pass": True},
                   "p6-descriptor.json": DESCRIPTOR, "p5-owned.json": DESCRIPTOR},
                  [("Phase-5 block 9", "pgrant p5-stopped"), ("Phase-6 block 1", "pgrant p6-idle"),
                   ("Phase-6 block 1", "pgrant p6-bar"), ("Phase-6 block 1", "pgrant p6-descriptor")],
                  [("Rocky not stopped", {"p5-stopped.txt": STOPPED.replace("no-rocky-process\n", "")}, {}),
                   ("swap in use", {"p6-admission.txt": ADMISSION.replace("        0  2097152", "     4096  2097152")}, {}),
                   ("a VM runs", {"p6-admission.txt": ADMISSION.replace("No       Stopped\nrocky", "No       Running (7)\nrocky")}, {}),
                   ("bar fails", {"p6-bar.json": {"pass": False}}, {}),
                   ("descriptor differs", {"p6-descriptor.json": dict(DESCRIPTOR, mount_id="1:2")}, {})])

    def test_phase7_volume_and_phase8_bootstrap(self):
        setup = {"p7-host-setup.json": {"vm": "hfs-zq3-r28", "vmm_absent_before": True, "nmdm_absent_before": True},
                 "p7-volume-init.json": {"status": "initialised"}}
        refused_setup = ("setup refused", {"p7-host-setup.json": {"error": "Refused: UEFI vars"}}, {})
        self.gate(("Phase-7 block 1", "runtime-volume-init.py"), "volume-init", setup,
                  [("Phase-7 block 1", "pgrant p7-setup")], [refused_setup])
        self.gate(("Phase-8 block 2", "bootstrap.py run"), "bootstrap.py", setup,
                  [("Phase-7 block 1", "pgrant p7-setup"), ("Phase-7 block 1", "pgrant p7-volume")],
                  [refused_setup, ("volume not initialised", {"p7-volume-init.json": {"status": "refused"}}, {}),
                   ("helper pins differ", {}, {"HPIN_RC": "1"})])

    def mid_step(self, later, word, files, grants):
        """A line inside a started step runs on a budget STOP: only the step's start checks it (zq3-r28's rule)."""
        with self.subTest(case="mid-step line, budget now STOP"):
            self.new_attempt()
            self.lay_out(files)
            self.grant(*[new_line(*g) for g in grants])
            self.assert_runs(sheet_line(*later), word, GBUDGET="STOP")
            self.assertNotIn("budgetok", sheet_line(*later))

    def test_phase9_and_t1_to_t4(self):
        stop = ("guard budget STOP", {}, {"GBUDGET": "STOP"})
        self.gate(("Phase-9 block 1", "obsfile observe-p9"), "observe-p9", {}, [], [stop])
        failed = ("p9-observe.py failed", {"p9-observe-check.json": {"pass": False, "error": "x"}}, {})
        observed, grants = {"p9-observe-check.json": {"pass": True}}, [("Phase-9 block 1", "pgrant p9-observe")]
        self.gate(("Phase-10 block 3", "obsfile obs-credentials-baseline"), "baseline", observed, grants, [stop, failed])
        self.gate(("Phase-10 block 3", "caseok credentials &&"), "probe", observed, grants, [failed])
        self.mid_step(("Phase-10 block 3", "caseok credentials &&"), "probe", observed, grants)
        for block, case in (("Phase-10 block 4", "sync"), ("Phase-10 block 5", "metadata"), ("Phase-10 block 6", "namespace")):
            self.gate((block, "obs $RT obs-%s-baseline" % case), "obs-%s-baseline" % case, {}, [], [stop])
            self.mid_step((block, "caseok %s &&" % case), "ctl next", {}, [])

    def test_t6_t7(self):
        stop = ("guard budget STOP", {}, {"GBUDGET": "STOP"})
        self.gate(("T6 lock probe", "if n=", "9r4"), "guest-lock-probe", {"lock-m0.json": {}}, [], [stop])
        self.gate(("Phase-10 block 8", "cat > %s" % REQUEST), "request.json", {"pod-request.json": {}}, [], [stop])
        good = {"pod-request.json": {}, "t7-request.sha256sum": "%s  %s\n" % (hashlib.sha256(b"{}\n").hexdigest(), REQUEST)}
        grants = [("Phase-10 block 8", "pgrant t7-request")]
        self.gate(("Phase-10 block 8", "pod_fixture.py run"), "run --request", good, grants,
                  [("request differs", {"t7-request.sha256sum": "%s  %s\n" % ("0" * 64, REQUEST)}, {}),
                   ("request not read", {"t7-request.sha256sum": ""}, {})])
        self.mid_step(("Phase-10 block 8", "pod_fixture.py run"), "run --request", good, grants)

    def test_t9_t10(self):
        stop = ("guard budget STOP", {}, {"GBUDGET": "STOP"})
        self.gate(("Phase-10 block 9", "obs $RT t9-pre-arm"), "t9-pre-arm", {}, [], [stop])
        self.mid_step(("Phase-10 block 9", 'f3 "doas -n $ARM"'), "doas -n arm", {}, [])
        armed = {"t9-armed.json": {"status": "ARMED"}}
        not_armed = [("refused ARM", {"t9-armed.json": {"status": "REFUSED", "error": "x"}}, {}),
                     ("empty ARM reply", {"t9-armed.json": ""}, {}), ("no ARM reply", {"t9-armed.json": None}, {})]
        grants = [("Phase-10 block 9", "pgrant t9-armed")]
        for text, word in (("--step lost-reply-call", "lost-reply-call"), ("--step lost-reply-reread", "reread")):
            self.gate(("Phase-10 block 9", text), word, armed, grants, not_armed)
            self.mid_step(("Phase-10 block 9", text), word, armed, grants)
        self.gate(("Phase-10 block 10", "--step quiesce"), "quiesce", armed, grants, not_armed + [stop])

    def test_budget_gates_name_a_known_step(self):
        """Each budgetok names one of gbudget's steps; the stand-in refuses any other (and none)."""
        if RED:
            self.skipTest("LQ4_RED=1 uses the unedited sheet")
        steps = [line.split("budgetok ")[1].split()[0] for lines in EDITED.values() for line in lines if "budgetok " in line]
        self.assertEqual(sorted(steps), sorted(["phase9", "T1", "T2", "T3", "T4", "T6", "T7", "T9", "T10"]))
        self.assertIn("STOP", self.run_line("budgetok && echo ran"))
        self.assertNotIn("ran", self.run_line("budgetok && echo ran"))

    def test_every_edit_matches_one_line_and_no_cleanup_line_is_gated(self):
        if RED:
            self.skipTest("LQ4_RED=1 uses the unedited sheet")
        self.assertGreater(len(edits()), 50)
        for (source, name), lines in EDITED.items():
            for line in lines:
                if "pneed" in line or "p5ok" in line or "budgetok" in line:
                    self.assertNotIn(name, ("Phase-5 block 8", "Phase-11 block 1", "Phase-11 block 2",
                                            "Phase-11 block 3", "Phase-12 block 1", "Phase-12 block 2"), line)


GO_AT_R28 = "2026-11-30T08:33:00+00:00"   # zq3-r28's Checklist A time: its nightly gate said GO
REAL_EVIDENCE = ("p1-rocky.txt", "p1-upgrade.txt", "p1-upgrade.json", "p3-kernel-install.json", "p3-kernel-check.txt",
                 "p4-unsupported-before.txt", "p4-unsupported-before.stdout", "p4-process-observer-check.json",
                 "p4-window-qualify.txt", "p4-check-descriptor-exec.txt",
                 "p5-boottime.txt", "p5-rocky-lstart.txt", "p5-facts.json", "p5-owned.json", "p5-recheck.json",
                 "p5-iom-swap.txt", "p5-vmm.txt", "p5-estimate.json", "p5-uma-before.txt", "p5-uma-reclaim.txt",
                 "p5-uma-after.txt", "p5a-boottime.txt", "p5a-rocky-lstart.txt", "p5a-facts.json", "p5a-owned.json",
                 "p5a-recheck.json", "p5a-iom-swap.txt", "p5a-vmm.txt", "p5-select.json", "p5b-rocky-lstart.txt",
                 "p5b-iom-swap.txt", "p5b-vmm.txt")


@unittest.skipUnless((FILL / "sh" / "n1-gate.py").is_file(), "needs the private zq3-r28 fill")
class RealFill(SheetLines):
    """zq3-r28's real Phase 5 evidence, n1-gate.py and p5-recheck.py (copies; never operator/).

    n1-gate.py runs unchanged. Only its clock can be set (its own --now) to
    zq3-r28's Checklist A time; without it, today's real refusal applies.
    """

    def setUp(self):
        super().setUp()
        for name in ("n1-gate.py", "p5-recheck.py"):
            (self.d / "sh" / ("real-" + name)).write_text(read_capped(FILL / "sh" / name))
        self.script(self.d / "sh/n1-gate.py",
                    "import os, runpy, sys\nreal = os.path.join(os.path.dirname(sys.argv[0]), 'real-n1-gate.py')\n"
                    "if os.environ.get('LQ4_NOW'):\n    sys.argv += ['--now', os.environ['LQ4_NOW']]\n"
                    "sys.argv[0] = real\nrunpy.run_path(real, run_name='__main__')\n")
        os.replace(self.d / "sh/real-p5-recheck.py", self.d / "sh/p5-recheck.py")
        for name in REAL_EVIDENCE:
            self.write(name, read_capped(FILL / "evidence" / name))
        self.write("p4-window-setup.rc", "0\n")   # zq3-r28's setup line used tee; rcsave would have saved its exit 0
        self.select = sheet_line("Phase-5 block 6", "$K select $KP")
        self.stop = sheet_line("Phase-5 block 9", "--approved-action stop-rocky")

    def checklist_a(self, **env):
        self.grant(new_line("Phase-4 block 3", "pgrant p4-unsupported-run"),
                   new_line("Phase-4 block 3", "pgrant p4-unsupported-test"),
                   new_line("Phase-4 block 4", "pgrant p4-observer"), new_line("Phase-4 block 5", "pgrant p4-setup"),
                   new_line("Phase-4 block 5", "pgrant p4-qualify"), new_line("Phase-4 block 5", "pgrant p4-descriptor"),
                   new_line("Phase-5 block 2", "p5pass 1 p5"), new_line("Phase-5 block 5", "pgrant p5-drain"),
                   new_line("Phase-5 block 5", "p5pass A p5a"), **env)

    def test_real_evidence_passes_at_its_own_time(self):
        self.checklist_a(LQ4_NOW=GO_AT_R28)
        reply = read_capped(FILL / "evidence" / "p5-select.json")   # select's own zq3-r28 reply, through tee
        self.assert_runs(self.select, "select", LQ4_NOW=GO_AT_R28, ROCKY_OUT=reply)
        self.grant(new_line("Phase-5 block 7", "p5pass B p5b"), LQ4_NOW=GO_AT_R28)
        self.assert_runs(self.stop, "stop-rocky", LQ4_NOW=GO_AT_R28)

    def test_real_nightly_gate_refuses_today(self):
        output = self.run_line(new_line("Phase-5 block 5", "p5pass A p5a"))
        if not RED:
            self.assertIn("gateok: STOP", output)
        self.assert_refused(self.select)

    def test_real_gate_refuses_after_the_check(self):
        self.checklist_a(LQ4_NOW=GO_AT_R28)
        self.assert_refused(self.select, LQ4_NOW="2026-11-30T21:30:00+00:00")   # after 21:25 UTC

    def test_real_recheck_refuses_a_restarted_rocky(self):
        self.write("p5a-rocky-lstart.txt", "Mon Nov 30 08:00:00 2026\n")
        output = self.run_line(new_line("Phase-5 block 5", "p5pass A p5a"), LQ4_NOW=GO_AT_R28)
        if not RED:
            self.assertIn("p5-recheck.py refuses p5a", output)
        self.assert_refused(self.select, LQ4_NOW=GO_AT_R28)

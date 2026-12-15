"""625 (r35 pre-mortem PM-5): the Phase 10 lines after T4 run before the window.

p10-dryrun.py is the real tool and the sheet is the real zq3-r34 sheet. The
fill around it is a stand-in, because a fill's session.sh and sh/ helpers
are private: testdata/p10-dryrun/session.sh.in follows the sheet's session
summary (the same function names, arguments and files, the real f3/rocky
ssh shape), sh/guard-budget.py and sh/p10-argv.py follow their described
contracts, and sh/p10-requests.py is the real zq3-r30 helper of
testdata/fill-helper-pins-r30, renamed to zq3-r34 with its template pins
recomputed. The snapshot is this tree's tools/lab and docs/lab.

Each test builds that fill in a temp dir, optionally breaks one thing the
way a fill can (a stale helper path, a step name, the two-argument obs, a
budget helper that never stops, a wrong request name), and runs the tool.
SheetLines runs the Phase 0 block of docs/lab/Run-sheet-passes.md the same
way. No host is contacted: the tool replaces /usr/bin/ssh with its
stand-in, and the stand-in never runs ssh.
"""
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from test_sheet_pass_lines import blocks, read_capped

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
TOOL = HERE / "p10-dryrun.py"
LINT = HERE / "f3-csh-lint.py"
DOC = REPO / "docs" / "lab" / "Run-sheet-passes.md"
BLOCK = "625 Phase-0 Phase 10 dry run"
FIXTURE = HERE / "testdata" / "p10-dryrun"
R30 = HERE / "testdata" / "fill-helper-pins-r30"
R30_D = "/home/paul/tmp/claude/hfs-xz3-20261211-r30/zq3-r30-fill"
SHEET = REPO / "docs" / "lab" / "results" / "20261213-zq3-r34-filled-plan" / "run-sheet.md"
RUN = "zq3-r34"
TEMPLATES = {"0dde5150c200f6381747f5794a5b7cf03e54b4b0d914ba02e95cca8591d02135":
             "run-inputs/lock-probe-m0.TEMPLATE.json",
             "7e145157a805f658551d11f9aec2e9e391266bf09ffe910b8b7c0a00a2017a74":
             "run-inputs/lock-probe-m1-T8-refusal.TEMPLATE.json",
             "636b71963a50451ca627e4571218eba3ce4aa52b1ccfc84b0279bf3de66bff8a":
             "pod/pod-request.TEMPLATE.json"}
SECONDS = 300
# The r34 sheet's post-T4 lines: Phase 10 blocks 7 to 12 (block 13 is text),
# plus the guest block capture next_fill_k04 adds.
R34_LINES = 41
# w25: a T11 record holds only with the guest block capture taken after the
# after-loss step. The r34 sheet predates it, so each test's copy gets the
# capture line and the k04 flag the next fill must carry.
R34_K04 = "--after-sha256 $(sha $E/k04-after.json) --record $E/t11.json"
GUEST_BLOCKS = ("rocky 'dmesg | grep -E \"hfs.*blocked|view control worker stopped|timed out behind a recall\" "
                "|| echo no-hfs-block' | tee $E/t11-guest-blocks.txt\n")


def next_fill_k04(text):
    """The r34 sheet with w25's guest block capture before its k04 line."""
    head, k04, tail = text.partition("python3 -I -B $CR k04 ")
    assert k04 and text.count(R34_K04) == 1
    tail = tail.replace(R34_K04, "--after-sha256 $(sha $E/k04-after.json) --guest-blocks $E/t11-guest-blocks.txt "
                        "--guest-blocks-sha256 $(sha $E/t11-guest-blocks.txt) --record $E/t11.json")
    return head + GUEST_BLOCKS + k04 + tail


def tree_digest(root):
    """One digest over every file's path, mode and bytes under root (links by target)."""
    digest = hashlib.sha256()
    for path in sorted(Path(root).rglob("*")):
        digest.update(str(path.relative_to(root)).encode() + b"\0" + oct(path.lstat().st_mode).encode())
        digest.update(os.readlink(path).encode() if path.is_symlink() else
                      path.read_bytes() if path.is_file() else b"")
    return digest.hexdigest()


class DryRun(unittest.TestCase):
    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="625-dryrun-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.d = self.base / "fill"
        self.make_fill()

    def make_fill(self):
        d = self.d
        (d / "sh").mkdir(parents=True)
        (d / "session.sh").write_text((FIXTURE / "session.sh.in").read_text()
                                      .replace("@D@", str(d.resolve())).replace("@RUN@", RUN))
        for name in ("guard-budget.py", "p10-argv.py"):
            shutil.copy2(FIXTURE / "sh" / name, d / "sh" / name)
        helper = (R30 / "sh" / "p10-requests.py").read_text().replace(R30_D, str(d.resolve()))
        helper = helper.replace("zq3-r30", RUN)
        for old, name in TEMPLATES.items():
            (d / name).parent.mkdir(parents=True, exist_ok=True)
            (d / name).write_text((R30 / name).read_text().replace("zq3-r30", RUN))
            helper = helper.replace(old, hashlib.sha256((d / name).read_bytes()).hexdigest())
        (d / "sh" / "p10-requests.py").write_text(helper)
        (d / "run-sheet.md").write_text(next_fill_k04(SHEET.read_text()))
        shutil.copytree(HERE, d / "snapshot" / "tools" / "lab", ignore=shutil.ignore_patterns("__pycache__"))
        shutil.copytree(REPO / "docs" / "lab", d / "snapshot" / "docs" / "lab",
                        ignore=shutil.ignore_patterns("results"))
        mounts = [{"mount_id": i + 1, "path": "/var/tmp/hfs-zq3-%s/m%d" % (RUN, i), "session": "s%d" % i,
                   "tag": "hfs%d" % i} for i in range(2)]
        (d / "controller").mkdir()
        (d / "controller" / "batch-plan.SYNTHETIC-shapecheck.json").write_text(
            json.dumps({"requests": [{"case": case, "mounts": mounts} for case in ("credentials", "sync")]}))

    def edit(self, name, old, new, count=1):
        path = self.d / name
        text = path.read_text()
        self.assertEqual(text.count(old), count, "%s: %r" % (name, old))
        path.write_text(text.replace(old, new))

    def run_tool(self, *extra):
        scratch = self.base / "tmp"
        scratch.mkdir(exist_ok=True)
        env = dict(os.environ, TMPDIR=str(scratch))
        result = subprocess.run([sys.executable, "-I", "-B", str(TOOL), "run", str(self.d), *extra],
                                capture_output=True, text=True, env=env, stdin=subprocess.DEVNULL, timeout=SECONDS)
        report = json.loads(result.stdout) if result.returncode in (0, 1) else None
        return result, report

    def assert_findings(self, *fragments):
        result, report = self.run_tool()
        self.assertEqual(result.returncode, 1, result.stderr[-3000:])
        self.assertFalse(report["pass"])
        text = "\n".join(report["findings"])
        for fragment in fragments:
            self.assertIn(fragment, text)
        self.assertTrue(Path(report["scratch"]).is_dir(), "a failed dry run keeps its scratch for inspection")
        return report


class CleanFill(DryRun):
    def test_every_post_t4_line_of_the_r34_sheet_runs_clean(self):
        before = tree_digest(self.d)
        result, report = self.run_tool()
        self.assertEqual(result.returncode, 0, (report or {}).get("findings") or result.stderr[-3000:])
        self.assertTrue(report["pass"])
        self.assertEqual(report["run_id"], RUN)
        self.assertEqual(report["lines"], R34_LINES)
        self.assertEqual(len(report["transcript"]), R34_LINES)
        lines = [entry["line"] for entry in report["transcript"]]
        self.assertTrue(lines[0].startswith("gbudget T6 "))
        self.assertTrue(lines[-1].startswith('rocky "ls -A $G/m1"'))
        output = "\n".join(entry["output"] for entry in report["transcript"])
        refusal = '"error": "Refused: exact mountpoint, 9p source and mount ID required", "verdict": "fail"}\nrc=10'
        for expected in (refusal,
                         "pass t7-request", "\nARMED", "pass t9-armed", "\nFENCED", "\nFalse"):
            self.assertIn(expected, output)
        self.assertIsNone(report["scratch"], "a clean dry run removes its scratch")
        self.assertEqual(list((self.base / "tmp").iterdir()), [])
        self.assertEqual(tree_digest(self.d), before, "the dry run must not write the fill")

    def test_keep_leaves_the_scratch_with_every_record(self):
        result, report = self.run_tool("--keep")
        self.assertEqual(result.returncode, 0, report and report["findings"])
        evidence = Path(report["scratch"]) / "fill" / "evidence"
        for name in ("t6-lock.check", "t9.json", "t11.json", "k04-baseline.json", "t8-lock-refusal.check"):
            self.assertTrue((evidence / name).is_file(), name)
        self.assertEqual(json.loads((evidence / "t9.json").read_text())["classification"],
                         "dropped-reply-effect-committed-and-visible")
        # 035: after the FENCED RESTART the stand-in guest shows zq3-r36's m1
        # VIEW_WAIT block (-112, exporter ERROR 5), so the after-loss data
        # probe is vacuous and K04 rests on m1's own exchange.
        t11 = json.loads((evidence / "t11.json").read_text())
        self.assertEqual((t11["k04_refusal_observed"], t11["k04_basis"], t11["probe"]["validity"],
                          t11["host_exchange"]["operation"]), (True, "host-exchange", "vacuous", "VIEW_WAIT"))
        calls = (Path(report["scratch"]) / "world" / "calls.jsonl").read_text().splitlines()
        calls = [json.loads(row) for row in calls]
        self.assertFalse([call for call in calls if call["unmatched"]])
        self.assertEqual({call["host"] for call in calls}, {"f3", "rocky", "guest-dispatch"})


class T7EarlyOrder(DryRun):
    """t25 (R36-1): the T7-early order, T1-T4, T7, T6, T9, T10, T11, T8.

    The r34 sheet with blocks 7 (T6) and 8 (T7) swapped and the gates renamed
    as the run plan's "Next fill must (t25)" list prescribes: `gbudget T7early`
    and `gbudget T6late` (and their `budgetok` lines).
    """

    def reorder(self, rename_t6=True):
        path = self.d / "run-sheet.md"
        text = path.read_text()
        spans = []
        for number in (7, 8):
            start = text.index("# ==== BEGIN Phase-10 block %d " % number)
            end_mark = "# ==== END Phase-10 block %d ====\n" % number
            spans.append((start, text.index(end_mark) + len(end_mark)))
        (s7, e7), (s8, e8) = spans
        t6, t7 = text[s7:e7], text[s8:e8]
        self.assertEqual(t7.count("gbudget T7 |"), 1)
        t7 = t7.replace("gbudget T7 |", "gbudget T7early |").replace("budgetok T7 &&", "budgetok T7early &&")
        if rename_t6:
            self.assertEqual(t6.count("gbudget T6 |"), 1)
            t6 = t6.replace("gbudget T6 |", "gbudget T6late |").replace("budgetok T6 &&", "budgetok T6late &&")
        path.write_text(text[:s7] + t7 + text[e7:s8] + t6 + text[e8:])

    def test_the_t7_early_order_runs_every_line_clean(self):
        self.reorder()
        result, report = self.run_tool()
        self.assertEqual(result.returncode, 0, (report or {}).get("findings") or result.stderr[-3000:])
        self.assertTrue(report["pass"])
        self.assertEqual(report["lines"], R34_LINES)
        lines = [entry["line"] for entry in report["transcript"]]
        self.assertTrue(lines[0].startswith("gbudget T7early "))
        # The transcript keeps 160 characters a line, so T6 is found by its gate.
        self.assertLess(next(i for i, line in enumerate(lines) if "pod_fixture.py run" in line),
                        next(i for i, line in enumerate(lines) if line.startswith("gbudget T6late ")))
        output = "\n".join(entry["output"] for entry in report["transcript"])
        self.assertIn("pass t7-request", output)

    def test_a_half_renamed_t7_early_order_is_found(self):
        # T7early before an unrenamed `gbudget T6`: T6 would not yield to T9.
        self.reorder(rename_t6=False)
        self.assert_findings("sheet: mixed T7-early and table-order gates")

    def test_a_budget_helper_without_the_t7_early_steps_is_found(self):
        self.reorder()
        self.edit("sh/guard-budget.py", ', "T7early": 1624, "T6late": 1939', "")
        self.assert_findings("prints 'unknown step'", "gbudget T7early: no STOP")


class BrokenFill(DryRun):
    """Each test breaks one post-T4 line or helper the way a fill can; none may pass."""

    def test_stale_helper_path_in_the_arm_line_is_found(self):
        self.edit("run-sheet.md", "$D/sh/p10-argv.py --operation arm-lost-reply",
                  "$D/sh/p10-argv-r33.py --operation arm-lost-reply")
        self.assert_findings("p10-argv-r33.py", "t9-armed.json: status is not 'ARMED'")

    def test_unknown_gbudget_step_name_is_found(self):
        self.edit("run-sheet.md", "gbudget T7 | tee", "gbudget T07 | tee")
        self.assert_findings("sheet: no gbudget T7 in", "Phase-10 block 8: rc 0, prints 'unknown step'")

    def test_two_argument_obs_after_the_arm_is_found(self):
        self.edit("run-sheet.md", "obs t9-pre-arm t9-post-call t9-armed\n", "obs t9-pre-arm t9-post-call\n")
        self.assert_findings("sheet: no three-argument obs in", "t9-post-call.json: missing",
                             "t9.json: classification is not")

    def test_a_budget_helper_that_never_stops_is_found(self):
        self.edit("sh/guard-budget.py", '"T9": 2310', '"T9": 99999')
        self.assert_findings("gbudget T9: no STOP", "budgetok T9: ran its line past the guard budget")

    def test_wrong_request_name_in_the_t8_line_is_found(self):
        self.edit("run-sheet.md", '< "$E/lock-m1-t8.json"', '< "$E/lock-m1.json"')
        # The probe line claims its files, finds no request and saves rc=21: uncertain, never rc=10.
        self.assert_findings("sheet: no T8 lock line in", "Phase-10 block 12: rc 0, prints 'No such file'",
                             "T8: t8-lock-refusal.check holds 'rc=21'")

    def test_a_remote_command_with_no_synthetic_answer_is_found(self):
        self.edit("run-sheet.md", '# ==== END Phase-10 block 12 ====',
                  'rocky "uname -r" | tee $E/t8-uname.txt\n# ==== END Phase-10 block 12 ====')
        self.assert_findings("rocky: no synthetic answer for uname -r")

    def test_arm_line_without_the_mkdir_intent_is_found(self):
        # correlate.py adds --lost-intent only when given: the fixture would arm without the d44 filter.
        self.edit("run-sheet.md", "command --operation arm-lost-reply --lost-intent MKDIR ",
                  "command --operation arm-lost-reply ")
        self.assert_findings("ARM sent without --lost-intent", "t9.json: the ARM did not carry --lost-intent MKDIR")

    def test_a_line_that_fails_without_printing_a_marker_is_found(self):
        self.edit("run-sheet.md", "jf $E/t9-armed.json status    #", "jf $E/t9-armed.json status && false   #")
        self.assert_findings("Phase-10 block 9: rc 1: jf $E/t9-armed.json status && false")

    def test_wrong_staging_path_in_a_k04_snapshot_is_found(self):
        self.edit("run-sheet.md", "--run-id zq3-r34 --path $R/runtime/mnt --label after",
                  "--run-id zq3-r34 --path /var/tmp/hfs-validation-xz3/zq3-r33/runtime/mnt --label after")
        self.assert_findings("t11.json: k04_refusal_observed is not True")

    def test_a_k04_line_without_the_guest_block_capture_is_found(self):
        # w25: the r34-shaped k04 line leaves the T11 probe unproven.
        self.edit("run-sheet.md", "--guest-blocks $E/t11-guest-blocks.txt "
                  "--guest-blocks-sha256 $(sha $E/t11-guest-blocks.txt) ", "")
        self.assert_findings("sheet: no k04 guest block capture in", "t11.json: k04_refusal_observed is not True",
                             "t11.json: k04_basis is not 'host-exchange'")


class SheetLines(DryRun):
    """The doc's Phase 0 lines, each in its own bash, with the fill's D, S and E and a stand-in hpin."""

    def lines(self):
        return [line for line in blocks(read_capped(DOC))[BLOCK] if not line.startswith("#")]

    def run_line(self, text, **env):
        session = self.base / "phase0.sh"
        session.write_text("D=%s; S=%s; E=$D/evidence; mkdir -p $E\n"
                           "hpin() { [[ ${HPIN_RC:-0} == 0 ]] || echo 'hpin: a pin differs (stand-in)'; "
                           "return ${HPIN_RC:-0}; }\n" % (self.d, self.d / "snapshot"))
        (self.base / "tmp").mkdir(exist_ok=True)
        result = subprocess.run(["bash", "-c", "source %s && %s" % (session, text)],
                                env=dict(os.environ, TMPDIR=str(self.base / "tmp"), **env), capture_output=True,
                                text=True, stdin=subprocess.DEVNULL, timeout=SECONDS)
        return result.stdout + result.stderr

    def test_two_lines_behind_hpin(self):
        run, show = self.lines()
        self.assertTrue(run.startswith("hpin && python3 -I -B $S/tools/lab/p10-dryrun.py run $D > "
                                       "$E/p0-p10-dryrun.json; echo rc=$?"))
        self.assertTrue(show.startswith("jq -c '{pass, run_id, lines, findings, scratch}' $E/p0-p10-dryrun.json"))

    def test_clean_fill_passes_in_phase_0(self):
        run, show = self.lines()
        self.assertEqual(self.run_line(run).splitlines()[-1], "rc=0")
        self.assertEqual(json.loads(self.run_line(show)),
                         {"pass": True, "run_id": RUN, "lines": R34_LINES, "findings": [], "scratch": None})

    def test_broken_fill_stops_in_phase_0(self):
        self.edit("run-sheet.md", "$D/sh/p10-argv.py --operation restart", "$D/sh/p10-argv-r33.py --operation restart")
        run, show = self.lines()
        self.assertEqual(self.run_line(run).splitlines()[-1], "rc=1")
        self.assertFalse(json.loads(self.run_line(show))["pass"])

    def test_changed_helper_never_runs(self):
        run, _ = self.lines()
        self.assertEqual(self.run_line(run, HPIN_RC="1").splitlines(), ["hpin: a pin differs (stand-in)", "rc=1"])
        self.assertFalse((self.d / "evidence" / "p0-p10-dryrun.json").exists())

    def test_lines_lint_clean(self):
        sample = self.base / "sample.md"
        sample.write_text("```bash\n" + "\n".join(blocks(read_capped(DOC))[BLOCK]) + "\n```\n")
        result = subprocess.run([sys.executable, "-I", "-B", str(LINT), str(sample)], capture_output=True, text=True,
                                timeout=SECONDS)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


class Refusals(DryRun):
    def test_a_session_that_cannot_be_redirected_refuses_before_any_line(self):
        self.edit("session.sh", "/usr/bin/ssh", "/usr/local/bin/ssh", count=5)
        result, report = self.run_tool()
        self.assertEqual(result.returncode, 2)
        self.assertIsNone(report)
        self.assertIn("cannot redirect it", result.stderr)
        self.assertEqual(list((self.base / "tmp").iterdir()), [], "nothing ran, nothing kept")

    def test_two_run_ids_in_the_snapshot_lines_refuse(self):
        self.edit("run-sheet.md", "--run-id zq3-r34 --path $R/runtime/mnt --label before",
                  "--run-id zq3-r33 --path $R/runtime/mnt --label before")
        result, _ = self.run_tool()
        self.assertEqual(result.returncode, 2)
        self.assertIn("run IDs", result.stderr)

    def test_usage(self):
        result = subprocess.run([sys.executable, "-I", "-B", str(TOOL), "run"], capture_output=True, text=True)
        self.assertEqual(result.returncode, 2)
        self.assertIn("Usage", result.stderr)


if __name__ == "__main__":
    unittest.main()

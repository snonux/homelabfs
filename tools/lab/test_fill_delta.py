"""Task 125: fill-delta.py prints the fill-to-fill diff and says when a delta review may do.

Direction item 2 (docs/Direction.md): when a new fill only moves a few pins
of the last reviewed fill, the review reads the difference from that fill.
A full review stays required for a new candidate, a new kernel, a new run
scope, a plan change, or a base fill whose review did not pass; anything
the tool cannot decide counts as a reason (fail closed).

Each test builds two small fill directories and, for the plan checks, a
throwaway git repository with the two plan docs at two commits, in a temp
dir. The last tests read the committed zq3-r33 and zq3-r34 fills
(read-only). No host is contacted.
"""
import copy
import importlib.util
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
TOOL = HERE / "fill-delta.py"
RESULTS = REPO / "docs" / "lab" / "results"
R33 = RESULTS / "20261213-zq3-r33-filled-plan"
R34 = RESULTS / "20261213-zq3-r34-filled-plan"

PLAN = """# zq3 proposed run plan

### Phase 10: gate matrix

Run T1 to T4.

**State after zq3-r1** (2026-12-01): T1 passed. The fill after zq3-r1 must also:

- do one thing;
  continued.

Mid-release failure: stop.
"""
PASSES = "# run-sheet passes\n\nEach pass is a file.\n"

BASE_PINS = {
    "version": "homelabfs-zq3-filled-plan-pins/1",
    "run_id": "zq3-r1",
    "repo_commit": None,  # set per test
    "candidate": {"manifest_sha256": "a" * 64, "kernel_build_id": "k1"},
    "candidate_source_commit": "c1",
    "controller_batch": {"candidate_manifest_sha256": "a" * 64, "cases_planned": ["T1", "T2"],
                         "deferred": "mapped-pressure"},
    "rocky_kernel_plan": {"stock_default_kernel": "741.34.1", "plan_sha256": "b" * 64,
                          "kernel_build_id": "k1", "release": "6.1.190", "manifest_sha256": "e" * 64,
                          "path": "/home/x/hfs-xz3-20261201-r1/zq3-r1-fill/kernel/plan.json"},
    "run_scope": {"controller_cases": ["T1", "T2"], "family_mode": "live", "go": "GO for zq3-r1",
                  "deferred": "T5", "sheet_order": "T1 T2"},
    "live_families_tx4": {"spec_views_live_families": 92, "runtime_config_views_live_families": 92,
                          "stop_rather_than_legacy": True, "watcher_sha256": "f" * 64},
    "phase1_facts": {"rocky_pid": 100, "collected_utc": "2026-12-01"},
    "refill_r1": {"why": "first"},
}
# Every pin path the tool documents as forcing a full review, with its reason label.
TRIGGERS = (
    ("candidate.manifest_sha256", "candidate moved"),
    ("candidate.kernel_build_id", "candidate moved"),
    ("candidate_source_commit", "candidate moved"),
    ("controller_batch.candidate_manifest_sha256", "candidate moved"),
    ("rocky_kernel_plan.kernel_build_id", "kernel moved"),
    ("rocky_kernel_plan.release", "kernel moved"),
    ("rocky_kernel_plan.manifest_sha256", "kernel moved"),
    ("rocky_kernel_plan.stock_default_kernel", "kernel moved"),
    ("run_scope.controller_cases", "run scope moved"),
    ("run_scope.deferred", "run scope moved"),
    ("run_scope.family_mode", "run scope moved"),
    ("run_scope.sheet_order", "run scope moved"),
    ("controller_batch.cases_planned", "run scope moved"),
    ("controller_batch.deferred", "run scope moved"),
    ("live_families_tx4.spec_views_live_families", "run scope moved"),
    ("live_families_tx4.runtime_config_views_live_families", "run scope moved"),
    ("live_families_tx4.stop_rather_than_legacy", "run scope moved"),
)
SHEET = "# zq3-r1 run sheet\n\nPhase 1: ps -p 100\nguard root hfs-zq3r1-fdq\nPhase 10: T1 T2\n"
REVIEW_OK = "zq3-r1 fill review round 1: BLOCKED\n\n## Round 2 (2026-12-02): GO-READY\n"


def git(repo, *args):
    subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True,
                   env={"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t",
                        "GIT_COMMITTER_EMAIL": "t@t", "HOME": str(repo), "PATH": "/usr/bin:/bin"})


def head(repo):
    return subprocess.run(["git", "-C", str(repo), "rev-parse", "HEAD"], check=True, capture_output=True,
                          text=True).stdout.strip()


class FillDelta(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.repo = self.root / "repo"
        (self.repo / "docs" / "lab").mkdir(parents=True)
        git(self.repo, "init", "-q")
        self.commit(PLAN, PASSES)
        self.c1 = head(self.repo)

    def tearDown(self):
        self.tmp.cleanup()

    def commit(self, plan, passes):
        (self.repo / "docs" / "lab" / "zq3-run-plan.md").write_text(plan)
        (self.repo / "docs" / "lab" / "Run-sheet-passes.md").write_text(passes)
        git(self.repo, "add", "-A")
        git(self.repo, "commit", "-q", "--allow-empty", "-m", "c")
        return head(self.repo)

    def fill(self, name, pins, sheet, review=None, facts=("rocky-uptime.txt",)):
        d = self.root / name
        (d / "facts").mkdir(parents=True)
        (d / "pins.json").write_text(json.dumps(pins, indent=1))
        (d / "run-sheet.md").write_text(sheet)
        for f in facts:
            (d / "facts" / f).write_text("x\n")
        if review is not None:
            (d / f"REVIEW-{pins['run_id']}-fill.md").write_text(review)
        return d

    def pair(self, mutate=None, review=REVIEW_OK, new_commit=None, sheet_new=None):
        base = copy.deepcopy(BASE_PINS)
        base["repo_commit"] = self.c1
        new = json.loads(json.dumps(base).replace("zq3-r1", "zq3-r2").replace("zq3r1", "zq3r2")
                         .replace("hfs-xz3-20261201-r1", "hfs-xz3-20261202-r2"))
        del new["refill_r1"]
        new["refill_r2"] = {"why": "re-pin"}
        new["phase1_facts"]["rocky_pid"] = 200
        new["phase1_facts"]["collected_utc"] = "2026-12-02"
        new["repo_commit"] = new_commit or self.c1
        if mutate:
            mutate(new)
        b = self.fill("20261201-zq3-r1-filled-plan", base, SHEET, review)
        sheet2 = sheet_new if sheet_new is not None else \
            SHEET.replace("zq3-r1", "zq3-r2").replace("zq3r1", "zq3r2").replace("ps -p 100", "ps -p 200")
        n = self.fill("20261202-zq3-r2-filled-plan", new, sheet2, None)
        return b, n

    def run_tool(self, base, new, repo=None):
        r = subprocess.run([sys.executable, "-I", "-B", str(TOOL), "--repo", str(repo or self.repo),
                            str(base), str(new)], capture_output=True, text=True, timeout=60, check=False)
        return r.returncode, r.stdout, r.stderr

    def test_repin_only_allows_delta_and_prints_only_real_changes(self):
        rc, out, err = self.run_tool(*self.pair())
        self.assertEqual(rc, 0, out + err)
        self.assertIn("verdict: delta review allowed", out)
        self.assertIn("2 changed, 0 added, 0 removed", out)
        self.assertIn("~ phase1_facts.rocky_pid: 100 -> 200", out)
        # A pure rename (run ID, guard root, private fill root) is no change.
        self.assertNotIn("run_scope.go", out)
        self.assertNotIn("rocky_kernel_plan.path", out)
        self.assertIn("refill notes, not compared: refill_r1, refill_r2", out)
        self.assertIn("-Phase 1: ps -p 100\n+Phase 1: ps -p 200\n", out)
        self.assertNotIn("-guard root", out)
        self.assertIn("2 changed lines", out)
        self.assertIn("NEW:  rocky-uptime.txt", out)
        self.assertIn("(same pin commit)", out)

    def assertFull(self, rc, out, reason):
        self.assertEqual(rc, 1, out)
        self.assertIn("verdict: FULL REVIEW REQUIRED", out)
        self.assertIn(reason, out)

    def test_new_candidate_needs_full_review(self):
        def m(p):
            p["candidate"]["manifest_sha256"] = "c" * 64
        rc, out, _ = self.run_tool(*self.pair(m))
        self.assertFull(rc, out, "reason: candidate moved: candidate.manifest_sha256")

    def test_candidate_source_commit_alone_needs_full_review(self):
        rc, out, _ = self.run_tool(*self.pair(lambda p: p.update(candidate_source_commit="c2")))
        self.assertFull(rc, out, "reason: candidate moved: candidate_source_commit")

    def test_new_stock_kernel_needs_full_review(self):
        def m(p):
            p["rocky_kernel_plan"]["stock_default_kernel"] = "741.35.1"
        rc, out, _ = self.run_tool(*self.pair(m))
        self.assertFull(rc, out, "reason: kernel moved: rocky_kernel_plan.stock_default_kernel")

    def test_custom_kernel_build_id_alone_needs_full_review(self):
        # Review round 1, B2: the custom guest kernel half of "new kernel".
        def m(p):
            p["rocky_kernel_plan"]["kernel_build_id"] = "k2"
        rc, out, _ = self.run_tool(*self.pair(m))
        self.assertFull(rc, out, "reason: kernel moved: rocky_kernel_plan.kernel_build_id")

    def test_every_full_review_pin_alone_needs_full_review(self):
        for path, label in TRIGGERS:
            with self.subTest(path=path):
                def m(p, path=path):
                    obj, keys = p, path.split(".")
                    for k in keys[:-1]:
                        obj = obj[k]
                    obj[keys[-1]] = "MOVED"
                tmp = tempfile.TemporaryDirectory()
                self.addCleanup(tmp.cleanup)
                self.root = Path(tmp.name)
                rc, out, _ = self.run_tool(*self.pair(m))
                self.assertFull(rc, out, f"reason: {label}: {path}")

    def test_kernel_plan_hash_alone_is_a_delta(self):
        # The plan's hash moves with run_id at every fill (r33 -> r34 did).
        def m(p):
            p["rocky_kernel_plan"]["plan_sha256"] = "d" * 64
        rc, out, _ = self.run_tool(*self.pair(m))
        self.assertEqual(rc, 0, out)

    def test_new_run_scope_needs_full_review(self):
        def m(p):
            p["run_scope"]["controller_cases"] = ["T1", "T2", "T3"]
            p["controller_batch"]["cases_planned"].append("T3")
        rc, out, _ = self.run_tool(*self.pair(m))
        self.assertFull(rc, out, "reason: run scope moved: controller_batch.cases_planned.2, "
                        "run_scope.controller_cases.2")

    def test_family_mode_needs_full_review(self):
        rc, out, _ = self.run_tool(*self.pair(lambda p: p["run_scope"].update(family_mode="legacy")))
        self.assertFull(rc, out, "reason: run scope moved: run_scope.family_mode")

    def test_missing_pin_key_counts(self):
        rc, out, _ = self.run_tool(*self.pair(lambda p: p["candidate"].pop("kernel_build_id")))
        self.assertFull(rc, out, "reason: candidate moved: candidate.kernel_build_id")
        self.assertIn("- candidate.kernel_build_id", out)

    def test_plan_procedure_change_needs_full_review(self):
        c2 = self.commit(PLAN.replace("Run T1 to T4.", "Run T1 to T5."), PASSES)
        rc, out, _ = self.run_tool(*self.pair(new_commit=c2))
        self.assertFull(rc, out, "reason: plan moved: docs/lab/zq3-run-plan.md differ outside")
        self.assertIn("-Run T1 to T4.\n+Run T1 to T5.\n", out)

    def test_passes_doc_change_needs_full_review(self):
        c2 = self.commit(PLAN, PASSES + "\nA new pass.\n")
        rc, out, _ = self.run_tool(*self.pair(new_commit=c2))
        self.assertFull(rc, out, "reason: plan moved: docs/lab/Run-sheet-passes.md")

    def test_new_must_also_obligation_needs_full_review_and_is_printed(self):
        # Review round 1, B1: a status block's "must also" bullets bind the next
        # fill. A new obligation must force a full review and be shown in full.
        plan = PLAN.replace("Mid-release failure", "**State after zq3-r2** (2026-12-02): T2 failed. "
                            "The fill after zq3-r2 must also:\n\n"
                            "- stop Rocky only after the new R34-1 check passes.\n\nMid-release failure")
        c2 = self.commit(plan, PASSES)
        rc, out, _ = self.run_tool(*self.pair(new_commit=c2))
        self.assertFull(rc, out, "reason: status-block obligations moved: docs/lab/zq3-run-plan.md")
        self.assertIn("+- stop Rocky only after the new R34-1 check passes.", out)
        self.assertIn("status blocks (read in full", out)

    def test_edited_must_also_obligation_needs_full_review(self):
        c2 = self.commit(PLAN.replace("- do one thing;", "- do one other thing;"), PASSES)
        rc, out, _ = self.run_tool(*self.pair(new_commit=c2))
        self.assertFull(rc, out, "reason: status-block obligations moved")
        self.assertIn("-- do one thing;", out)
        self.assertIn("+- do one other thing;", out)

    def test_status_lead_paragraph_and_tools_change_alone_is_a_delta_but_printed(self):
        plan = PLAN.replace("Mid-release failure", "**zq3-r3 fill** (x): under review.\n\nMid-release failure")
        plan = plan.replace("T1 passed.", "T1 passed and was released.")
        (self.repo / "tools").mkdir()
        (self.repo / "tools" / "controller.py").write_text("x = 1\n")
        c2 = self.commit(plan, PASSES)
        rc, out, _ = self.run_tool(*self.pair(new_commit=c2))
        self.assertEqual(rc, 0, out)
        self.assertIn("tools/controller.py", out)
        self.assertNotIn("outside its status blocks", out)
        self.assertIn("== docs/lab/zq3-run-plan.md status blocks (read in full", out)
        self.assertIn("+**zq3-r3 fill** (x): under review.", out)
        self.assertIn("T1 passed and was released.", out)

    def test_status_block_does_not_hide_a_following_procedure_paragraph(self):
        plan = PLAN.replace("Mid-release failure: stop.", "Mid-release failure: continue.")
        c2 = self.commit(plan, PASSES)
        rc, out, _ = self.run_tool(*self.pair(new_commit=c2))
        self.assertFull(rc, out, "reason: plan moved: docs/lab/zq3-run-plan.md")

    def test_review_rule_section_alone_is_a_delta(self):
        rule = ("## Fill review: full or delta (task 125)\n\nA rule.\n\n- a bullet\n\n### Sub\n\nMore.\n\n")
        plan = PLAN.replace("### Phase 10", rule + "## Phases\n\n### Phase 10")
        base_plan = PLAN.replace("### Phase 10", "## Phases\n\n### Phase 10")
        c1 = self.commit(base_plan, PASSES)
        c2 = self.commit(plan, PASSES)
        base, new = self.pair(new_commit=c2)
        pins = json.loads((base / "pins.json").read_text())
        pins["repo_commit"] = c1
        (base / "pins.json").write_text(json.dumps(pins))
        rc, out, _ = self.run_tool(base, new)
        self.assertEqual(rc, 0, out)
        # The section ends at the next "## " heading: a change after it counts.
        c3 = self.commit(plan.replace("Run T1 to T4.", "Run T1 only."), PASSES)
        pins = json.loads((new / "pins.json").read_text())
        pins["repo_commit"] = c3
        (new / "pins.json").write_text(json.dumps(pins))
        rc, out, _ = self.run_tool(base, new)
        self.assertFull(rc, out, "reason: plan moved: docs/lab/zq3-run-plan.md")

    def test_unknown_pin_commit_fails_closed(self):
        rc, out, _ = self.run_tool(*self.pair(new_commit="0" * 40))
        self.assertFull(rc, out, "reason: git cannot compare the plan docs")

    def test_blocked_base_review_needs_full_review(self):
        rc, out, _ = self.run_tool(*self.pair(review="zq3-r1 fill review round 1: GO-READY\n\n"
                                              "## Round 2 (2026-12-02): BLOCKED\n"))
        self.assertFull(rc, out, "reason: BASE's last review verdict is BLOCKED, not GO-READY")

    def test_missing_base_review_needs_full_review(self):
        rc, out, _ = self.run_tool(*self.pair(review=None))
        self.assertFull(rc, out, "reason: BASE's last review verdict is missing, not GO-READY")

    def test_same_fill_needs_full_review(self):
        base, _ = self.pair()
        rc, out, _ = self.run_tool(base, base)
        self.assertFull(rc, out, "reason: BASE and NEW are the same fill")

    def test_missing_repo_commit_and_version_move_fail_closed(self):
        def m(p):
            del p["repo_commit"]
            p["version"] = "homelabfs-zq3-filled-plan-pins/2"
        rc, out, _ = self.run_tool(*self.pair(m))
        self.assertFull(rc, out, "reason: NEW pins.json has no repo_commit")
        self.assertIn("reason: pins.json version moved", out)

    def test_unreadable_pins_is_exit_2(self):
        base, new = self.pair()
        (new / "pins.json").write_text("{not json")
        rc, out, err = self.run_tool(base, new)
        self.assertEqual(rc, 2)
        self.assertEqual(out, "")
        self.assertIn("pins.json", err)

    def test_missing_directory_is_exit_2(self):
        base, _ = self.pair()
        rc, _, err = self.run_tool(base, self.root / "nope")
        self.assertEqual(rc, 2)
        self.assertIn("not a directory", err)


@unittest.skipUnless(R33.is_dir() and R34.is_dir(), "committed r33/r34 fills not present")
class CommittedFills(unittest.TestCase):
    def run_tool(self, base, new):
        r = subprocess.run([sys.executable, "-I", "-B", str(TOOL), "--repo", str(REPO), str(base), str(new)],
                           capture_output=True, text=True, timeout=120, check=False)
        return r.returncode, r.stdout

    def require_pinned_commits(self, *fills):
        """Skip only in a shallow clone that lacks a fill's repo_commit.

        Without it the tool rightly fails closed ("git cannot compare the plan
        docs"), so the plan comparison this test pins cannot be made. In a full
        clone, or on any other git error, the test runs and fails as before.
        """
        shallow = subprocess.run(["git", "-C", str(REPO), "rev-parse", "--is-shallow-repository"],
                                 capture_output=True, text=True, timeout=60, check=True).stdout.strip()
        self.assertIn(shallow, ("true", "false"))
        if shallow != "true":
            return
        missing = []
        for fill in fills:
            commit = json.loads((fill / "pins.json").read_text())["repo_commit"]
            found = subprocess.run(["git", "-C", str(REPO), "cat-file", "-e", commit + "^{commit}"],
                                   capture_output=True, timeout=60, check=False)
            if found.returncode != 0:
                missing.append(commit[:12])
        if missing:
            self.skipTest(f"shallow clone lacks pinned commit(s) {', '.join(missing)} "
                          "(git fetch --unshallow)")

    def test_r33_to_r34_only_the_y15_plan_sentence_forces_full_review(self):
        # r34 re-pinned r33 at 207720b0 (y15). No candidate, kernel or scope pin
        # moved; y15 added one Phase 11 sentence to the plan, so a full review.
        self.require_pinned_commits(R33, R34)
        rc, out = self.run_tool(R33, R34)
        self.assertEqual(rc, 1, out[:2000])
        reasons = [l for l in out.splitlines() if l.startswith("  reason: ")]
        self.assertEqual(len(reasons), 1, reasons)
        self.assertIn("plan moved: docs/lab/zq3-run-plan.md", reasons[0])
        self.assertIn("timed-out dispatch without `stdout.log`", out)
        self.assertIn("~ repo_commit:", out)
        self.assertIn("tools/lab/retained9p/controller.py", out)
        self.assertNotIn("docs/lab/results/", out.split("== tools")[1].split("==")[1])

    def test_this_tasks_plan_section_does_not_move_the_procedure(self):
        # Task 125's own section in the plan must not force a full review on the
        # next fill: the plan at r34's pin commit and the plan now differ in
        # procedure only by y15-and-later changes, never by the review rule.
        spec = importlib.util.spec_from_file_location("fill_delta", TOOL)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        now = (REPO / "docs" / "lab" / "zq3-run-plan.md").read_text()
        self.assertIn(mod.REVIEW_RULE, now)
        stripped = mod.strip_status(now)
        self.assertNotIn("Delta review checklist", stripped)
        self.assertIn("## Limits", stripped)

    def test_r34_against_itself(self):
        rc, out = self.run_tool(R34, R34)
        self.assertEqual(rc, 1)
        self.assertIn("0 changed, 0 added, 0 removed", out)
        self.assertIn("reason: BASE and NEW are the same fill", out)


if __name__ == "__main__":
    unittest.main()

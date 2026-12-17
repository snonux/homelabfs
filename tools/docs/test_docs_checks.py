#!/usr/bin/env python3
"""Unit tests for doc_index.py and check_doc_size.py; run from this directory."""

from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

import check_doc_size as size
import doc_index as idx


class DocSizeTests(unittest.TestCase):
    def test_small_docs_pass(self):
        self.assertEqual(size.problems({"a.md": 600}, {}), [])

    def test_unlisted_oversized_doc_fails(self):
        self.assertEqual(len(size.problems({"a.md": 601}, {})), 1)

    def test_listed_doc_may_not_grow(self):
        found = size.problems({"a.md": 701}, {"a.md": 700})
        self.assertIn("grew", found[0])

    def test_listed_doc_at_its_count_passes(self):
        self.assertEqual(size.problems({"a.md": 700}, {"a.md": 700}), [])

    def test_list_only_shrinks(self):
        self.assertIn("lower its count", size.problems({"a.md": 650}, {"a.md": 700})[0])
        self.assertIn("remove it", size.problems({"a.md": 300}, {"a.md": 700})[0])
        self.assertIn("not a live doc", size.problems({}, {"a.md": 700})[0])

    def test_exemption_parsing(self):
        text = "# comment\n\n700 docs/a.md\n 650 docs/b c.md  # note\n"
        self.assertEqual(size.read_exemptions(text), {"docs/a.md": 700, "docs/b c.md": 650})

    def test_committed_list_matches_repository(self):
        self.assertEqual(size.main(), 0)


class IndexTests(unittest.TestCase):
    def tree(self, files):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        for rel, lines in files.items():
            p = root / rel
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text("x\n" * lines)
        return root

    def patched(self, live, history):
        return mock.patch.multiple(idx, LIVE=live, HISTORY=history)

    def test_folder_and_glob_patterns(self):
        self.assertTrue(idx.matches("docs/lab/results/r1/README.md", "docs/lab/results/"))
        self.assertTrue(idx.matches("docs/lab/T5.md", "docs/lab/*.md"))
        self.assertFalse(idx.matches("docs/lab/results/x.md", "docs/lab/*.md"))
        self.assertFalse(idx.matches("docs/labx/a.md", "docs/lab/"))

    def test_dated_history_stops_at_freeze_day(self):
        pat = "dated:docs/lab/results/"
        self.assertTrue(idx.matches("docs/lab/results/20261217-zq3-r40/README.md", pat))
        self.assertTrue(idx.matches("docs/lab/results/20261025-9p/x/y.md", pat))
        self.assertFalse(idx.matches("docs/lab/results/20261218-nfs-g1/README.md", pat))
        self.assertFalse(idx.matches("docs/lab/results/notes.md", pat))
        self.assertFalse(idx.matches("docs/lab/T5-new.md", pat))

    def test_new_lab_doc_is_not_history(self):
        hist = [p for _, ps, _ in idx.HISTORY for p in ps]
        for path in ("docs/lab/NFS-G1-plan.md", "docs/lab/results/20261218-nfs-g1/README.md",
                     "docs/design/Next-design.md"):
            self.assertFalse(any(idx.matches(path, p) for p in hist), path)
        self.assertTrue(any(idx.matches("docs/lab/zq3-run-plan.md", p) for p in hist))

    def test_complete_index_passes_and_classes_sizes(self):
        root = self.tree({"README.md": 10, "docs/A.md": 200, "docs/B.md": 700,
                          "docs/old/x.md": 5, "evidence/skip.md": 1, "a/evidence/skip.md": 1})
        live = [("G", [("README.md", "r."), ("docs/A.md", "a."), ("docs/B.md", "b.")])]
        hist = [("docs/old/", ["docs/old/"], "old.")]
        with self.patched(live, hist):
            (root / idx.INDEX).write_text(idx.render(root))
            self.assertEqual(idx.problems(root), [])
            text = (root / idx.INDEX).read_text()
        self.assertIn("(S): r.", text)
        self.assertIn("(M): a.", text)
        self.assertIn("(L): b.", text)
        self.assertIn("(1 files): old.", text)

    def test_unlisted_duplicate_missing_and_stale_fail(self):
        root = self.tree({"README.md": 1, "docs/New.md": 1})
        live = [("G", [("README.md", "r."), ("README.md", "r."), ("docs/Gone.md", "g.")])]
        hist = [("docs/old/", ["docs/old/"], "old.")]
        with self.patched(live, hist):
            found = "\n".join(idx.problems(root))
        for want in ("listed twice: README.md", "listed but missing: docs/Gone.md",
                     "not in the index: docs/New.md", "matches nothing: docs/old/", "stale"):
            self.assertIn(want, found)

    def test_live_and_history_overlap_fails(self):
        root = self.tree({"docs/old/x.md": 1})
        with self.patched([("G", [("docs/old/x.md", "x.")])], [("docs/old/", ["docs/old/"], "o.")]):
            self.assertIn("both live and history: docs/old/x.md", idx.problems(root))

    def worktree_tree(self):
        # A local agent worktree: an untracked copy of the repo under
        # .claude/worktrees/ whose Markdown is in no index.
        return self.tree({"README.md": 1, ".claude/worktrees/agent-1/docs/Extra.md": 700,
                          ".claude/worktrees/agent-1/README.md": 1, ".hidden/notes.md": 1})

    def check_ignores_worktrees(self, root):
        live = [("G", [("README.md", "r.")])]
        with self.patched(live, []):
            self.assertEqual(idx.markdown_files(root), ["README.md"])
            (root / idx.INDEX).parent.mkdir(parents=True, exist_ok=True)
            (root / idx.INDEX).write_text(idx.render(root))
            self.assertEqual(idx.problems(root), [])
            self.assertEqual(size.live_docs(root), ["README.md"])

    def test_walk_fallback_skips_hidden_directories(self):
        root = self.worktree_tree()
        with mock.patch.object(idx, "git_markdown_files", return_value=None):
            self.check_ignores_worktrees(root)

    @unittest.skipUnless(shutil.which("git"), "git not installed")
    def test_git_lists_only_tracked_files(self):
        root = self.worktree_tree()
        (root / "docs").mkdir()
        (root / "docs/Untracked.md").write_text("x\n")
        git = ["git", "-c", "init.defaultBranch=main", "-C", str(root)]
        subprocess.run(git + ["init", "-q"], check=True)
        subprocess.run(git + ["add", "README.md"], check=True)
        self.assertEqual(idx.git_markdown_files(root), ["README.md"])
        self.check_ignores_worktrees(root)

    def test_git_listing_falls_back_outside_a_repository(self):
        root = self.tree({"README.md": 1})
        self.assertIsNone(idx.git_markdown_files(root / "README.md"))
        self.assertEqual(idx.markdown_files(root), ["README.md"])

    def test_committed_index_is_current(self):
        self.assertEqual(idx.problems(), [])


if __name__ == "__main__":
    unittest.main()

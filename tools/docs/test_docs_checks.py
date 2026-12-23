#!/usr/bin/env python3
"""Unit tests for doc_index.py, check_doc_size.py, check_links.py and
split_doc.py; run from this directory."""

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

import check_doc_size as size
import check_links as cl
import doc_index as idx
import split_doc as sd
import summary_blocks as sb

HAVE_GIT = shutil.which("git") is not None
# Isolate git from the user's config (safe.directory, init.defaultBranch).
GIT_ENV = {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}


def git(root, *args):
    subprocess.run(["git", "-c", "init.defaultBranch=main", "-c", "user.name=t",
                    "-c", "user.email=t@example.invalid", "-C", str(root), *args],
                   check=True, capture_output=True)


L, B = size.MAX_LINES, size.MAX_BYTES


class DocSizeTests(unittest.TestCase):
    """sizes and exemptions are {path: (lines, bytes)}."""

    def test_small_docs_pass(self):
        self.assertEqual(size.problems({"a.md": (600, B)}, {}), [])

    def test_unlisted_oversized_doc_fails(self):
        self.assertEqual(len(size.problems({"a.md": (601, 1000)}, {})), 1)

    def test_unlisted_doc_over_the_byte_limit_fails(self):
        found = size.problems({"a.md": (100, B + 1)}, {})
        self.assertEqual(len(found), 1)
        self.assertIn(f"{B + 1} bytes > {B}", found[0])

    def test_long_line_pack_fails(self):
        # Lines unchanged, bytes up: text packed into an existing line.
        found = size.problems({"a.md": (700, 90001)}, {"a.md": (700, 90000)})
        self.assertEqual(len(found), 1)
        self.assertIn("grew to 90001 bytes (recorded 90000)", found[0])

    def test_listed_doc_may_not_grow(self):
        found = size.problems({"a.md": (701, 90000)}, {"a.md": (700, 90000)})
        self.assertIn("grew to 701 lines", found[0])

    def test_listed_doc_at_its_count_passes(self):
        self.assertEqual(size.problems({"a.md": (700, 90000)}, {"a.md": (700, 90000)}), [])

    def test_doc_listed_for_bytes_only_passes(self):
        self.assertEqual(size.problems({"a.md": (500, B + 10)}, {"a.md": (500, B + 10)}), [])

    def test_list_only_shrinks(self):
        ex = {"a.md": (700, 90000)}
        self.assertIn("shrank to 650 lines", size.problems({"a.md": (650, 90000)}, ex)[0])
        self.assertIn("shrank to 89000 bytes", size.problems({"a.md": (700, 89000)}, ex)[0])
        self.assertIn("remove it", size.problems({"a.md": (300, 1000)}, ex)[0])
        self.assertIn("not a live doc", size.problems({}, ex)[0])

    def test_shrink_below_one_limit_only_keeps_the_entry(self):
        # Under 600 lines but still over the byte limit: lower, do not remove.
        found = size.problems({"a.md": (550, B + 5)}, {"a.md": (700, B + 5)})
        self.assertEqual(len(found), 1)
        self.assertIn("shrank to 550 lines", found[0])

    def test_margin_allows_small_growth(self):
        ex = {"a.md": (700, 90000)}
        m = {"a.md": size.Margin(10, 2048, "fix T3 wording", "2026-12-17")}
        self.assertEqual(size.problems({"a.md": (710, 92048)}, ex, m), [])
        self.assertIn("grew to 711 lines", size.problems({"a.md": (711, 90000)}, ex, m)[0])
        self.assertIn("grew to 92049 bytes", size.problems({"a.md": (700, 92049)}, ex, m)[0])
        # The margin does not lift shrink-only on the recorded counts.
        self.assertIn("shrank", size.problems({"a.md": (699, 90000)}, ex, m)[0])

    def test_margin_for_an_unlisted_doc_fails(self):
        m = {"a.md": size.Margin(1, 1, "r", "2026-12-17")}
        found = size.problems({"a.md": (10, 100)}, {}, m)
        self.assertIn("margin for a doc not listed", found[0])

    def test_exemption_parsing(self):
        text = ("# comment\n\n700 90000 docs/a.md\n 650 80000 docs/b c.md  # note\n"
                "margin docs/a.md: +10 lines / +2048 bytes, fix T3, see D9, 2026-12-17\n")
        exempt, margins = size.read_exemptions(text)
        self.assertEqual(exempt, {"docs/a.md": (700, 90000), "docs/b c.md": (650, 80000)})
        self.assertEqual(margins, {"docs/a.md": size.Margin(10, 2048, "fix T3, see D9", "2026-12-17")})

    def test_bad_entries_are_rejected(self):
        bad = ["700 docs/a.md\n",  # bytes missing (old format)
               "margin docs/a.md: +11 lines / +10 bytes, r, 2026-12-17\n",
               "margin docs/a.md: +1 lines / +2049 bytes, r, 2026-12-17\n",
               "margin docs/a.md: +1 lines / +1 bytes, 2026-12-17\n",  # no reason
               "margin docs/a.md: +1 lines / +1 bytes, r\n",  # no date
               "margin docs/a.md: +1 lines / +1 bytes, r, 2026-12-17\n" * 2,
               "700 90000 docs/a.md\n" * 2]
        for text in bad:
            with self.subTest(text=text), self.assertRaises(ValueError):
                size.read_exemptions(text)

    def test_bad_margin_dates_are_rejected(self):
        for date in ("2026-13-01", "2026-02-30", "2026-00-10"):
            with self.subTest(date=date), self.assertRaises(ValueError):
                size.read_exemptions(f"700 90000 docs/a.md\n"
                                     f"margin docs/a.md: +1 lines / +1 bytes, r, {date}\n")

    def test_byte_limit_is_pinned(self):
        # 48 KiB; AGENTS.md and docs/Test-automation.md state this number.
        self.assertEqual(size.MAX_BYTES, 49152)

    def test_measure_counts_an_unterminated_last_line(self):
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp, "a.md")
            for data, want in ((b"", (0, 0)), (b"a\nb", (2, 3)), (b"a\nb\n", (2, 4)),
                               (b"x", (1, 1))):
                p.write_bytes(data)
                with self.subTest(data=data):
                    self.assertEqual(size.measure(p), want)

    def test_list_may_not_grow_against_the_base(self):
        base = ("700 90000 docs/a.md\n800 99000 docs/b.md\n"
                "margin docs/a.md: +2 lines / +10 bytes, r, 2026-12-17\n")
        same = size.base_problems(base, base)
        self.assertEqual(same, [])
        shrunk = "650 90000 docs/a.md\n"  # b split, a shrank, margin gone
        self.assertEqual(size.base_problems(shrunk, base), [])
        new_margin = base.replace("+2 lines", "+1 lines") + \
            "margin docs/b.md: +1 lines / +1 bytes, fix, 2026-12-17\n"
        self.assertEqual(size.base_problems(new_margin, base), [])
        for cur, want in (
                (base + "601 50000 docs/c.md\n", "docs/c.md: not listed at the base"),
                (base.replace("700 90000", "701 90000"), "docs/a.md: lines raised from 700 to 701"),
                (base.replace("800 99000", "800 99001"), "docs/b.md: bytes raised from 99000 to 99001"),
                (base.replace("+10 bytes", "+11 bytes"), "docs/a.md: margin bytes raised from 10 to 11")):
            with self.subTest(want=want):
                found = size.base_problems(cur, base)
                self.assertEqual(len(found), 1, found)
                self.assertIn(want, found[0])

    def test_empty_list_is_accepted_and_stays_empty(self):
        # The state after the last split (Storage-core, task v55): comments only.
        empty, base = "# only comments\n", "700 90000 docs/a.md\n"
        self.assertEqual(size.read_exemptions(empty), ({}, {}))
        self.assertEqual(size.base_problems(empty, base), [])
        self.assertEqual(size.base_problems(empty, empty), [])
        self.assertIn("not listed at the base", size.base_problems(base, empty)[0])

    def test_unreadable_base_list_is_a_failure(self):
        with self.assertRaises(ValueError):
            size.base_problems("700 90000 docs/a.md\n", "700 docs/a.md\n")

    def test_committed_list_matches_repository(self):
        self.assertEqual(size.main([]), 0)


SUMMARY = "# T\n\n> **What:** a doc. **When:** never.\n> **Sections:** A; B.\n\n"


class SummaryTests(unittest.TestCase):
    def test_summary_block_is_found(self):
        self.assertTrue(size.has_summary(SUMMARY + "x\n" * 200))
        self.assertTrue(size.has_summary(SUMMARY.replace("Sections", "Parts")))
        older = "# T\n\n> **Summary (not normative).** What: x. When: y.\n> Sections: z.\n"
        self.assertTrue(size.has_summary(older))

    def test_incomplete_or_late_summary_fails(self):
        self.assertFalse(size.has_summary("# T\n\n> **What:** a doc. **Sections:** A.\n"))
        self.assertFalse(size.has_summary("# T\n\n> **What:** a doc. **When:** now.\n"))
        self.assertFalse(size.has_summary("# T\n" + "\n" * 12 + SUMMARY))
        # When: outside the blockquote does not count.
        self.assertFalse(size.has_summary("# T\n\n> **What:** a.\n\n**When:** b. **Sections:** c.\n"))

    def test_only_long_unexempt_docs_need_one(self):
        texts = {"short.md": "x\n" * 150, "long.md": "x\n" * 151, "listed.md": "x\n" * 700,
                 "ok.md": SUMMARY + "x\n" * 200}
        found = size.summary_problems(texts, {"listed.md": (700, 1400)})
        self.assertEqual(len(found), 1)
        self.assertIn("long.md: 151 lines and no summary block", found[0])


class SummaryBlockTests(unittest.TestCase):
    def test_strip_summary_restores_the_original(self):
        self.assertEqual(sb.strip_summary(SUMMARY + "body\n"), "# T\n\nbody\n")

    def test_strip_summary_needs_a_v55_block(self):
        self.assertIsNone(sb.strip_summary("# T\n\nbody\n"))
        self.assertIsNone(sb.strip_summary("# T\n\n> **What:** x.\nbody\n"))
        self.assertIsNone(sb.strip_summary("# T\n> **What:** x.\n\nbody\n"))


class LinkTests(unittest.TestCase):
    def test_slugs_follow_github(self):
        self.assertEqual(cl.slug(cl.heading_text("D9. The Plan binds `loss_hold` (G4)")),
                         "d9-the-plan-binds-loss_hold-g4")
        self.assertEqual(cl.slug(cl.heading_text("Normal3 composition: format 2.1 [x](y.md)")),
                         "normal3-composition-format-21-x")
        self.assertEqual(cl.slug(cl.heading_text("**Bold** -- and  spaces")), "bold----and--spaces")

    def test_duplicates_fences_and_explicit_anchors(self):
        lines = ["# A", "## Rules", "```", "## Not a heading", "```", "## Rules",
                 '<a id="pins"></a>', "~~~", '<a id="fenced"></a>', "~~~"]
        self.assertEqual(cl.anchors(lines), {"a", "rules", "rules-1", "pins"})

    def test_links_skip_code(self):
        lines = ["see [a](A.md) and `[b](B.md)`", "```", "[c](C.md)", "```", "[d](#x \"t\")"]
        self.assertEqual(cl.links(lines), [(1, "A.md"), (5, "#x")])

    def test_check_file_reports_missing_targets_and_anchors(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        (root / "d").mkdir()
        (root / "d/B.md").write_text("# B\n\n## Has it\n")
        (root / "d/A.md").write_text(
            "# A\n[ok](B.md#has-it) [self](#a) [dir](../d/) [web](https://x.invalid/#q)\n"
            "[abs](/home/x.yaml:3) [gone](C.md) [bad](B.md#nope) [badself](#nope)\n")
        cl._cache.clear()
        found = cl.check_file(root / "d/A.md", root)
        self.assertEqual(found, ["d/A.md:3: missing target C.md", "d/A.md:3: no anchor #nope in B.md",
                                 "d/A.md:3: no anchor #nope in d/A.md"])

    def test_live_docs_resolve(self):
        cl._cache.clear()
        files = [idx.ROOT / p for p in size.live_docs(idx.ROOT)]
        self.assertEqual([p for f in files for p in cl.check_file(f, idx.ROOT)], [])


DOC = """# Long doc

Intro links [part two](#two-b) and [other](Other.md#keep).

## One

Text [to two](#two-b), [to self](#one), [up](../README.md) and `[code](#two-b)`.

```
[fenced](#two-b)
```

## Rules

## Two (b)

<a id="pinned"></a>
Back [to one](#one) and [rules](#rules-1).

## Rules
"""


@unittest.skipUnless(HAVE_GIT, "git not installed")
class SplitTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = root = Path(tmp.name)
        (root / "docs").mkdir()
        (root / "README.md").write_text("# R\n")
        (root / "docs/Long.md").write_text(DOC)
        (root / "docs/Other.md").write_text("# O\n\n## Keep\n\nSee [rules](Long.md#rules-1) "
                                            "and [pin](Long.md#pinned).\n")
        (root / "code.go").write_text("// docs/Long.md#two-b\n")
        git(root, "init", "-q")
        git(root, "add", ".")
        git(root, "commit", "-qm", "base")
        rev = subprocess.run(["git", "-C", str(root), "rev-parse", "HEAD"], check=True,
                             capture_output=True, text=True).stdout.strip()
        n = DOC.count("\n")
        cfg = {"docs/Long.md": {"rev": rev, "dir": "docs/Long", "what": "a test doc.",
                                "when": "in tests.",
                                "parts": [("01-one.md", "One and rules", 5, 14, "first."),
                                          ("02-two.md", "Two and rules", 15, n, "second.")]}}
        patches = [mock.patch.object(sd, "ROOT", root), mock.patch.object(sd, "SPLITS", cfg),
                   mock.patch.dict(os.environ, GIT_ENV)]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        cl._cache.clear()
        with mock.patch("builtins.print"):
            sd.split("docs/Long.md")
        git(root, "add", ".")

    def test_split_verifies_and_rebases_links(self):
        self.assertEqual(sd.verify("docs/Long.md")[0], [])
        one = (self.root / "docs/Long/01-one.md").read_text()
        two = (self.root / "docs/Long/02-two.md").read_text()
        self.assertIn("Text [to two](02-two.md#two-b), [to self](#one), [up](../../README.md) "
                      "and `[code](#two-b)`.", one)
        self.assertIn("[fenced](#two-b)", one)
        self.assertIn("Back [to one](01-one.md#one) and [rules](#rules).", two)
        index = (self.root / "docs/Long.md").read_text()
        self.assertIn('<a id="rules-1"></a>[Rules](Long/02-two.md#rules)', index)
        self.assertIn('<a id="pinned"></a>', index)
        self.assertTrue(size.has_summary(index) and size.has_summary(two))

    def test_edited_moved_text_fails(self):
        p = self.root / "docs/Long/01-one.md"
        p.write_text(p.read_text().replace("Text [to", "Text  [to"))
        found = "\n".join(sd.verify("docs/Long.md")[0])
        self.assertIn("differs from source lines 5-14 beyond link targets", found)

    def test_changed_link_target_fails(self):
        p = self.root / "docs/Long/02-two.md"
        p.write_text(p.read_text().replace("(01-one.md#one)", "(01-one.md#rules)"))
        found = "\n".join(sd.verify("docs/Long.md")[0])
        self.assertIn("link targets differ from the rebase", found)

    def test_lost_anchor_and_kept_text_fail(self):
        p = self.root / "docs/Long.md"
        p.write_text(p.read_text().replace('<a id="rules-1"></a>', "")
                     .replace('<a id="two-b"></a>', "").replace("Intro links", "Intro link"))
        found = "\n".join(sd.verify("docs/Long.md")[0])
        for want in ("kept text differs", "old anchor #rules-1 no longer resolves",
                     "docs/Other.md:5: no anchor #rules-1", "code.go:1: cites #two-b"):
            self.assertIn(want, found)

    def test_keep_cuts_prose_before_the_first_heading(self):
        # viewcontrol README (removed by d55): almost all of its text precedes its only ##.
        cfg = dict(sd.SPLITS["docs/Long.md"], keep=2, split_on="2026-12-22",
                   topics={"01-one.md": "Intro prose; One"},
                   parts=[("01-one.md", "Intro and one", 3, 14, "first."),
                          ("02-two.md", "Two and rules", 15, DOC.count("\n"), "second.")])
        with mock.patch.dict(sd.SPLITS, {"docs/Long.md": cfg}):
            with mock.patch("builtins.print"):
                sd.split("docs/Long.md")
            self.assertEqual(sd.verify("docs/Long.md")[0], [])
            index = (self.root / "docs/Long.md").read_text()
            one = (self.root / "docs/Long/01-one.md").read_text()
            self.assertIn("Intro links [part two](02-two.md#two-b)", one)
            self.assertNotIn("Intro links", index)
            self.assertIn("| Intro prose; One | 3-14 |", index)
            self.assertIn("**Sections:** Intro prose; One.", " ".join(one.split("\n> ")))
            self.assertIn("Split on 2026-12-22 (task v55)", index)
            # Lost prose before the first heading is caught too.
            p = self.root / "docs/Long/01-one.md"
            p.write_text(one.replace("Intro links", "Intro link"))
            self.assertIn("differs from source lines 3-14", "\n".join(sd.verify("docs/Long.md")[0]))
        # keep may not reach past the first ## heading (line 5).
        bad = dict(cfg, keep=6, parts=[("01-one.md", "x", 7, DOC.count("\n"), "y.")])
        with mock.patch.dict(sd.SPLITS, {"docs/Long.md": bad}):
            with self.assertRaisesRegex(ValueError, "keep"):
                sd.plan("docs/Long.md")

    def test_cite_token_qualifies_generic_names(self):
        self.assertEqual(sd.cite_token("spec/tla/README.md"), "tla/README.md")
        self.assertEqual(sd.cite_token("docs/spec/Emergency.md"), "Emergency.md")

    def test_only_linking_docs_are_link_checked(self):
        # A doc that names Long.md in prose but links elsewhere is not checked.
        (self.root / "docs/Prose.md").write_text("# P\n\nLong.md is long; [x](Missing.md).\n")
        git(self.root, "add", ".")
        linking, naming = sd.citing_files("docs/Long.md")
        self.assertIn("docs/Other.md", linking)
        self.assertNotIn("docs/Prose.md", linking)
        self.assertIn("docs/Prose.md", naming)
        self.assertEqual(sd.verify("docs/Long.md")[0], [])

    def test_part_or_index_over_the_byte_limit_fails(self):
        self.assertEqual(sd.verify("docs/Long.md")[0], [])
        with mock.patch.object(sd, "MAX_PART_BYTES", 200):
            found = "\n".join(sd.verify("docs/Long.md")[0])
        self.assertIn("docs/Long/01-one.md: ", found)
        self.assertIn("bytes, over 200", found)
        self.assertIn("docs/Long.md: ", found)

    def test_missing_part_and_coverage_fail(self):
        (self.root / "docs/Long/02-two.md").unlink()
        (self.root / "docs/Long/03-extra.md").write_text("# x\n")
        found = "\n".join(sd.verify("docs/Long.md")[0])
        self.assertIn("02-two.md: missing", found)
        self.assertIn("files not in the split: ['03-extra.md']", found)
        bad = dict(sd.SPLITS["docs/Long.md"], parts=[("01-one.md", "x", 5, 10, "y.")])
        with mock.patch.dict(sd.SPLITS, {"docs/Long.md": bad}):
            with self.assertRaises(ValueError):
                sd.plan("docs/Long.md")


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
        return mock.patch.multiple(idx, LIVE=live, HISTORY=history, SPLITS={})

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

    def test_split_parts_are_listed_under_their_doc(self):
        root = self.tree({"docs/A.md": 10, "docs/A/01-x.md": 200, "docs/A/02-y.md": 5})
        (root / "docs/A/01-x.md").write_text("# A, part 1 of 2: First half\n" + "x\n" * 200)
        (root / "docs/A/02-y.md").write_text("# A, part 2 of 2: Second half\n")
        live = [("G", [("docs/A.md", "a.")])]
        with self.patched(live, []), mock.patch.object(idx, "SPLITS", {"docs/A.md": "docs/A/"}):
            text = idx.render(root)
            (root / idx.INDEX).write_text(text)
            self.assertEqual(idx.problems(root), [])
            # One line per parts folder, not one per part (task v55 round 2).
            self.assertIn("- [docs/A.md](A.md) (S): a.\n"
                          "  - [docs/A/](A/) (2 parts, S to M): " + idx.PARTS_LINE + "\n\n", text)
            self.assertNotIn("01-x.md", text)
            (root / "docs/A/01-x.md").unlink()
            (root / "docs/A/02-y.md").unlink()
            self.assertIn("split doc has no parts: docs/A.md (docs/A/)", idx.problems(root))
        with self.patched([], []), mock.patch.object(idx, "SPLITS", {"docs/A.md": "docs/A/"}):
            self.assertIn("split doc not in LIVE: docs/A.md", idx.problems(root))

    def test_git_missing_falls_back_to_walk(self):
        # M7: no git binary at all.
        root = self.tree({"README.md": 1, "docs/A.md": 1})
        with mock.patch.object(idx.subprocess, "run", side_effect=FileNotFoundError("git")):
            self.assertIsNone(idx.git_markdown_files(root))
            self.assertEqual(idx.markdown_files(root), ["README.md", "docs/A.md"])

    @unittest.skipUnless(HAVE_GIT, "git not installed")
    def test_root_below_the_toplevel_falls_back_to_walk(self):
        # M5: root is a subdirectory of a work tree; git would list paths
        # relative to the toplevel, so the walk is used instead.
        top = self.tree({"README.md": 1, "sub/README.md": 1, "sub/docs/A.md": 1})
        with mock.patch.dict(os.environ, GIT_ENV):
            git(top, "init", "-q")
            git(top, "add", ".")
            self.assertEqual(idx.git_markdown_files(top), ["README.md", "sub/README.md",
                                                           "sub/docs/A.md"])
            self.assertIsNone(idx.git_markdown_files(top / "sub"))
            self.assertEqual(idx.markdown_files(top / "sub"), ["README.md", "docs/A.md"])

    @unittest.skipUnless(HAVE_GIT, "git not installed")
    def test_deleted_tracked_file_is_not_listed(self):
        # M6: git still tracks a file the work tree no longer has.
        root = self.tree({"README.md": 1, "docs/Gone.md": 1})
        with mock.patch.dict(os.environ, GIT_ENV):
            git(root, "init", "-q")
            git(root, "add", ".")
            (root / "docs/Gone.md").unlink()
            self.assertEqual(idx.git_markdown_files(root), ["README.md"])

    def test_git_failure_falls_back_to_walk(self):
        # Unsafe owner as seen by the code: git exits 128 ("dubious ownership").
        root = self.tree({"README.md": 1})
        err = subprocess.CalledProcessError(128, ["git"], stderr="detected dubious ownership")
        with mock.patch.object(idx.subprocess, "run", side_effect=err):
            self.assertIsNone(idx.git_markdown_files(root))
            self.assertEqual(idx.markdown_files(root), ["README.md"])

    @unittest.skipUnless(HAVE_GIT, "git not installed")
    def test_unsafe_owner_falls_back_to_walk(self):
        # A work tree owned by another user: git refuses it (unless
        # safe.directory allows it, which GIT_ENV rules out). As root the test
        # hands a fresh repository to uid 65534; as non-root it uses this
        # checkout when someone else owns it, the case of a non-root test run.
        with mock.patch.dict(os.environ, GIT_ENV):
            if os.geteuid() == 0:
                root = self.tree({"README.md": 1, "docs/Untracked.md": 1})
                git(root, "init", "-q")
                git(root, "add", "README.md")
                for dirpath, dirnames, filenames in os.walk(root):
                    for name in dirnames + filenames + ["."]:
                        os.lchown(os.path.join(dirpath, name), 65534, 65534)
                self.assertIsNone(idx.git_markdown_files(root))
                self.assertEqual(idx.markdown_files(root), ["README.md", "docs/Untracked.md"])
                return
            owner = (idx.ROOT / ".git").stat().st_uid if (idx.ROOT / ".git").exists() else None
            if owner is None or owner == os.geteuid():
                self.skipTest("no work tree owned by another user")
            self.assertIsNone(idx.git_markdown_files(idx.ROOT))
            self.assertEqual(idx.problems(), [])

    def test_committed_index_is_current(self):
        self.assertEqual(idx.problems(), [])


if __name__ == "__main__":
    unittest.main()

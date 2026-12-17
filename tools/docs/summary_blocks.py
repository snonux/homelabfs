#!/usr/bin/env python3
"""Verify that the v55 summary blocks were pure insertions.

Task v55 (2026-12-17) put a summary block (> **What:** ... **When:** ...
**Sections:** ...) after the title of every live doc over 150 lines that
had none. This script re-proves that the insertion changed nothing else:

  python3 tools/docs/summary_blocks.py verify

For every Markdown file that has a v55 summary block now but none at the
base commit, removing the block and the blank line after it must give the
file exactly as it was at the base commit (or at REV, when given:
`verify REV`; use the commit before a later edit of a doc). Docs split by
split_doc.py are verified by that script instead. Needs the base commit in
the local history, so it is run by hand, not in CI. Exit 0 when all pass.
"""

import subprocess
import sys

import check_doc_size
import doc_index
import split_doc

ROOT = doc_index.ROOT
BASE = split_doc.BASE
START = "> **What:**"


def strip_summary(text):
    """text without its leading v55 summary block, or None if it has none."""
    lines = text.splitlines(keepends=True)
    if len(lines) < 4 or not lines[0].startswith("# ") or lines[1] != "\n" \
            or not lines[2].startswith(START):
        return None
    end = 2
    while end < len(lines) and lines[end].startswith(">"):
        end += 1
    if end >= len(lines) or lines[end] != "\n":
        return None
    return "".join(lines[:2] + lines[end + 1:])


def at(rev, path):
    r = subprocess.run(["git", "-C", str(ROOT), "show", f"{rev}:{path}"],
                       capture_output=True, text=True)
    return r.stdout if r.returncode == 0 else None


def verify(rev=BASE):
    found, checked = [], 0
    for path in check_doc_size.live_docs(ROOT):
        if path in split_doc.SPLITS or any(path.startswith(c["dir"] + "/")
                                           for c in split_doc.SPLITS.values()):
            continue
        now = (ROOT / path).read_text()
        before = at(rev, path)
        if strip_summary(now) is None or before is None or strip_summary(before) is not None:
            continue
        checked += 1
        if strip_summary(now) != before:
            found.append(f"{path}: differs from {rev[:8]} beyond the inserted summary block")
    return found, checked


def main(argv):
    if len(argv) in (2, 3) and argv[1] == "verify":
        found, checked = verify(*argv[2:])
        for p in found:
            print("FAIL", p)
        if found:
            return 1
        print(f"OK: {checked} docs differ from their base only by the inserted summary block")
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))

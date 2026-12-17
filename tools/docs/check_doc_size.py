#!/usr/bin/env python3
"""Fail when a live doc exceeds 600 lines or lacks its summary block
(AGENTS.md documentation rule).

Live docs are the Markdown files that tools/docs/doc_index.py does not class
as history. A live doc over 600 lines must become an index plus parts. The
docs that were already over the limit on 2026-12-17 are listed with their
line counts in tools/docs/oversized-docs.txt; that list may only shrink:

- a live doc over 600 lines that is not listed fails;
- a listed doc that grew beyond its recorded count fails;
- a listed doc that is gone or now at most 600 lines fails until its line is
  removed (or its count lowered to the new size), so the list only shrinks.

Every live doc over 150 lines starts with a summary block (task v55): within
its first SUMMARY_WITHIN lines a blockquote whose first line starts with
"> **What:**" (or "> **Summary", the older form) and which names "When:"
and "Sections:" (or "Parts:" for the index of a split doc). Docs listed in
oversized-docs.txt are exempt until they are split, since adding lines to
them would raise their recorded count.

Usage: python3 tools/docs/check_doc_size.py   (exit 0 pass, 1 fail)
"""

from pathlib import Path
import sys

import doc_index

MAX_LINES = 600
SUMMARY_OVER = 150
SUMMARY_WITHIN = 12
EXEMPT = Path(__file__).resolve().parent / "oversized-docs.txt"


def count_lines(path):
    with open(path, "rb") as f:
        return sum(1 for _ in f)


def read_exemptions(text):
    exempt = {}
    for raw in text.splitlines():
        line = raw.split("#", 1)[0].strip()
        if line:
            n, path = line.split(None, 1)
            exempt[path] = int(n)
    return exempt


def live_docs(root):
    patterns = [p for _, ps, _ in doc_index.HISTORY for p in ps]
    return [f for f in doc_index.markdown_files(root)
            if not any(doc_index.matches(f, p) for p in patterns)]


def problems(sizes, exempt, max_lines=MAX_LINES):
    """sizes: {path: lines} of live docs; exempt: {path: recorded lines}."""
    found = []
    for path, n in sorted(sizes.items()):
        if n <= max_lines:
            continue
        if path not in exempt:
            found.append(f"{path}: {n} lines > {max_lines}; split it into an index plus parts")
        elif n > exempt[path]:
            found.append(f"{path}: grew to {n} lines (recorded {exempt[path]}); oversized docs may only shrink")
    for path, recorded in sorted(exempt.items()):
        n = sizes.get(path)
        if n is None:
            found.append(f"{path}: listed in oversized-docs.txt but not a live doc; remove the line")
        elif n <= max_lines:
            found.append(f"{path}: now {n} lines; remove it from oversized-docs.txt")
        elif n < recorded:
            found.append(f"{path}: shrank to {n} lines; lower its count in oversized-docs.txt")
    return found


def has_summary(text):
    """True when text starts with a summary block (see the module doc)."""
    lines = text.splitlines()
    for i, line in enumerate(lines[:SUMMARY_WITHIN]):
        if line.startswith(("> **What:**", "> **Summary")):
            block = []
            for l in lines[i:]:
                if not l.startswith(">"):
                    break
                block.append(l)
            block = " ".join(block)
            return "When:" in block and ("Sections:" in block or "Parts:" in block)
    return False


def summary_problems(texts, exempt, over=SUMMARY_OVER):
    """texts: {path: text} of live docs; exempt: {path: recorded lines}."""
    return [f"{path}: {text.count(chr(10))} lines and no summary block "
            f"(> **What:** ... **When:** ... **Sections:** ...) in its first {SUMMARY_WITHIN} lines"
            for path, text in sorted(texts.items())
            if path not in exempt and text.count("\n") > over and not has_summary(text)]


def main():
    root = doc_index.ROOT
    docs = live_docs(root)
    sizes = {p: count_lines(root / p) for p in docs}
    exempt = read_exemptions(EXEMPT.read_text())
    found = problems(sizes, exempt)
    found += summary_problems({p: (root / p).read_text() for p in docs if sizes[p] > SUMMARY_OVER},
                              exempt)
    for p in found:
        print("FAIL", p)
    if found:
        return 1
    print(f"OK: {len(sizes)} live docs; none over {MAX_LINES} lines beyond the "
          f"{len(exempt)} listed in {EXEMPT.name}, and none of those grew; every other "
          f"doc over {SUMMARY_OVER} lines starts with a summary block")
    return 0


if __name__ == "__main__":
    sys.exit(main())

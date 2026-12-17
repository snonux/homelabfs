#!/usr/bin/env python3
"""Fail when a live doc exceeds 600 lines or 48 KiB, or lacks its summary
block (AGENTS.md documentation rule).

Live docs are the Markdown files that tools/docs/doc_index.py does not class
as history. A live doc over 600 lines or over 48 KiB (49152 bytes) must
become an index plus parts. Bytes count on their own (task z55): text packed
into long lines, such as a sentence appended to a table row, keeps the line
count but not the size. 48 KiB is 600 lines at about 80 bytes; on 2026-12-17
the largest live doc under 600 lines had 40639 bytes.

The docs that were already over a limit are listed with their line and byte
counts in tools/docs/oversized-docs.txt ("LINES BYTES PATH"); that list may
only shrink:

- a live doc over a limit that is not listed fails;
- a listed doc that grew beyond either recorded count fails, unless a margin
  entry covers the growth (below);
- a listed doc that is gone, or now within both limits, fails until its line
  is removed; one that shrank fails until its counts are lowered to the new
  size, so the list only shrinks.

A necessary correction to a listed doc (a correct spec beats the limit) may
use a margin: one line per doc,

    margin PATH: +N lines / +M bytes, reason, YYYY-MM-DD

with N at most 10 and M at most 2048. The doc may then exceed its recorded
counts by up to N lines and M bytes. The next split removes the margin with
the doc's line; a margin for a doc that is not listed fails. Without a
margin, growth fails as before.

Every live doc over 150 lines starts with a summary block (task v55): within
its first SUMMARY_WITHIN lines a blockquote whose first line starts with
"> **What:**" (or "> **Summary", the older form) and which names "When:"
and "Sections:" (or "Parts:" for the index of a split doc). Docs listed in
oversized-docs.txt are exempt until they are split, since adding lines to
them would raise their recorded count.

The file itself is checked against a base commit too (z55 follow-up): with
--base REV, oversized-docs.txt may not list a doc that REV does not list, may
not raise a count above REV's, and may not raise a margin that REV already
had (a new margin within the caps is allowed). CI passes the merge base of a
pull request, or the commit before a push to main, so a raised count cannot
slip in together with the growth it hides.

Usage: python3 tools/docs/check_doc_size.py [--base REV]   (exit 0 pass, 1 fail)
"""

from datetime import date as Date
from pathlib import Path
import re
import subprocess
import sys
from typing import NamedTuple

import doc_index

MAX_LINES = 600
MAX_BYTES = 48 * 1024
MARGIN_MAX_LINES = 10
MARGIN_MAX_BYTES = 2048
SUMMARY_OVER = 150
SUMMARY_WITHIN = 12
EXEMPT = Path(__file__).resolve().parent / "oversized-docs.txt"

MARGIN_RE = re.compile(r"margin (.+?): \+(\d+) lines / \+(\d+) bytes, (.*\S), (\d{4}-\d{2}-\d{2})")
ENTRY_RE = re.compile(r"(\d+)\s+(\d+)\s+(.+)")


class Margin(NamedTuple):
    lines: int
    bytes: int
    reason: str
    date: str


def measure(path):
    """Return (lines, bytes); a last line without newline counts."""
    data = Path(path).read_bytes()
    lines = data.count(b"\n")
    if data and not data.endswith(b"\n"):
        lines += 1
    return lines, len(data)


def read_exemptions(text):
    """Return ({path: (lines, bytes)}, {path: Margin}); ValueError on a bad line."""
    exempt, margins = {}, {}
    for raw in text.splitlines():
        line = raw.split("#", 1)[0].strip()
        if not line:
            continue
        if line.startswith("margin "):
            m = MARGIN_RE.fullmatch(line)
            if not m:
                raise ValueError(f"bad margin line (want 'margin PATH: +N lines / +M bytes, "
                                 f"reason, YYYY-MM-DD'): {raw!r}")
            path, n, b, reason, date = m.groups()
            try:
                Date.fromisoformat(date)
            except ValueError:
                raise ValueError(f"bad margin date {date!r} (want a real YYYY-MM-DD): {raw!r}") from None
            n, b = int(n), int(b)
            if n > MARGIN_MAX_LINES or b > MARGIN_MAX_BYTES:
                raise ValueError(f"margin for {path} over +{MARGIN_MAX_LINES} lines / "
                                 f"+{MARGIN_MAX_BYTES} bytes; split the doc instead")
            if path in margins:
                raise ValueError(f"second margin for {path}; one per doc")
            margins[path] = Margin(n, b, reason, date)
            continue
        m = ENTRY_RE.fullmatch(line)
        if not m:
            raise ValueError(f"bad entry (want 'LINES BYTES PATH'): {raw!r}")
        n, b, path = m.groups()
        if path in exempt:
            raise ValueError(f"{path} listed twice")
        exempt[path] = (int(n), int(b))
    return exempt, margins


def base_problems(text, base_text):
    """Compare oversized-docs.txt (text) with its version at the base commit
    (base_text): no new doc, no raised count, no raised margin. ValueError
    when either does not parse."""
    exempt, margins = read_exemptions(text)
    bexempt, bmargins = read_exemptions(base_text)
    found = []
    for path, counts in sorted(exempt.items()):
        if path not in bexempt:
            found.append(f"{path}: not listed at the base; the list may only shrink, split the doc")
            continue
        for what, cur, rec in zip(("lines", "bytes"), counts, bexempt[path]):
            if cur > rec:
                found.append(f"{path}: {what} raised from {rec} to {cur} against the base; "
                             f"counts may only go down (a correction uses a margin line)")
    for path, mg in sorted(margins.items()):
        old = bmargins.get(path)
        if old is None:
            continue
        for what, cur, rec in (("lines", mg.lines, old.lines), ("bytes", mg.bytes, old.bytes)):
            if cur > rec:
                found.append(f"{path}: margin {what} raised from {rec} to {cur} against the base")
    return found


def file_at(rev, path):
    """Text of path at rev, or None when rev has no such file."""
    out = subprocess.run(["git", "-C", str(doc_index.ROOT), "show", f"{rev}:{path}"],
                         capture_output=True, text=True)
    return out.stdout if out.returncode == 0 else None


def live_docs(root):
    patterns = [p for _, ps, _ in doc_index.HISTORY for p in ps]
    return [f for f in doc_index.markdown_files(root)
            if not any(doc_index.matches(f, p) for p in patterns)]


def problems(sizes, exempt, margins=None, max_lines=MAX_LINES, max_bytes=MAX_BYTES):
    """sizes: {path: (lines, bytes)} of live docs; exempt: {path: (lines,
    bytes)} recorded; margins: {path: Margin}."""
    margins = margins or {}
    found = []
    for path, (n, b) in sorted(sizes.items()):
        if n <= max_lines and b <= max_bytes:
            continue
        if path not in exempt:
            over = [f"{n} lines > {max_lines}"] * (n > max_lines)
            over += [f"{b} bytes > {max_bytes}"] * (b > max_bytes)
            found.append(f"{path}: {'; '.join(over)}; split it into an index plus parts")
            continue
        rn, rb = exempt[path]
        mg = margins.get(path, Margin(0, 0, "", ""))
        for what, cur, rec, extra in (("lines", n, rn, mg.lines), ("bytes", b, rb, mg.bytes)):
            if cur > rec + extra:
                allowed = f" + margin {extra}" if extra else ""
                found.append(f"{path}: grew to {cur} {what} (recorded {rec}{allowed}); oversized "
                             f"docs may only shrink (a necessary correction may use a margin "
                             f"line, see check_doc_size.py)")
    for path, (rn, rb) in sorted(exempt.items()):
        if path not in sizes:
            found.append(f"{path}: listed in oversized-docs.txt but not a live doc; remove the line")
            continue
        n, b = sizes[path]
        if n <= max_lines and b <= max_bytes:
            found.append(f"{path}: now {n} lines and {b} bytes; remove it from oversized-docs.txt")
            continue
        for what, cur, rec in (("lines", n, rn), ("bytes", b, rb)):
            if cur < rec:
                found.append(f"{path}: shrank to {cur} {what}; lower its count in oversized-docs.txt")
    for path in sorted(set(margins) - set(exempt)):
        found.append(f"{path}: margin for a doc not listed in oversized-docs.txt; remove the margin line")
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
    """texts: {path: text} of live docs; exempt: paths listed as oversized."""
    return [f"{path}: {text.count(chr(10))} lines and no summary block "
            f"(> **What:** ... **When:** ... **Sections:** ...) in its first {SUMMARY_WITHIN} lines"
            for path, text in sorted(texts.items())
            if path not in exempt and text.count("\n") > over and not has_summary(text)]


def main(argv=None):
    argv = sys.argv[1:] if argv is None else argv
    if argv and (len(argv) != 2 or argv[0] != "--base"):
        print(__doc__, file=sys.stderr)
        return 2
    root = doc_index.ROOT
    docs = live_docs(root)
    sizes = {p: measure(root / p) for p in docs}
    try:
        exempt, margins = read_exemptions(EXEMPT.read_text())
    except ValueError as err:
        print(f"FAIL {EXEMPT.name}: {err}")
        return 1
    found = problems(sizes, exempt, margins)
    based = ""
    if argv:
        rel = EXEMPT.relative_to(root).as_posix()
        base_text = file_at(argv[1], rel)
        if base_text is None:
            print(f"FAIL --base {argv[1]}: cannot read {rel} at that commit")
            return 1
        try:
            found += base_problems(EXEMPT.read_text(), base_text)
        except ValueError as err:
            found.append(f"{rel} at {argv[1]}: {err}")
        based = f"; no entry new or raised against {argv[1][:12]}"
    found += summary_problems({p: (root / p).read_text() for p in docs if sizes[p][0] > SUMMARY_OVER},
                              exempt)
    for p in found:
        print("FAIL", p)
    if found:
        return 1
    big = max((b for n, b in sizes.values() if n <= MAX_LINES and b <= MAX_BYTES), default=0)
    print(f"OK: {len(sizes)} live docs; none over {MAX_LINES} lines or {MAX_BYTES} bytes beyond "
          f"the {len(exempt)} listed in {EXEMPT.name} ({len(margins)} with a margin), and none of "
          f"those grew; largest other doc {big} bytes; every other doc over {SUMMARY_OVER} lines "
          f"starts with a summary block{based}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

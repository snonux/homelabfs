#!/usr/bin/env python3
"""Move README.md's old Current status and code tour out, and verify it.

Task s55 (2026-12-17). Two pure moves from README.md at commit 0be4d13a (origin/main after i55, z45 and n55):
the Current status section (lines 15-819) into five history parts under
docs/status-log/, and the package tour, build and CI paragraphs of the
Architecture section (lines 827-888) into docs/Code-tour.md. The only edit to
the moved text is rebasing relative link targets to the new directory.

  python3 tools/docs/status_log.py move            # write the files (one-off)
  python3 tools/docs/status_log.py verify [FILE..] # check the move and links

verify checks: every moved line lands exactly once, byte for byte after the
links are mapped back; every moved status entry lands exactly once and is
gone from README.md; each part is under 600 lines; every relative link and
anchor in README.md, the moved files and FILE.. resolves; no Go, shell or
Python file (outside evidence/) reads README status text. Exit 0 when all pass.
"""

import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
SOURCE_REV = "0be4d13aa1861439724ad36169ac73b0551431d8"
LOG_DIR = "docs/status-log"
FIRST, LAST = 15, 819  # 1-based, inclusive, in README.md at SOURCE_REV
# (file, title, first line, last line); the blank lines between are separators.
PARTS = [
    ("01-recent-entries.md", "Entries added 2026-12-14 to 2026-12-17 (newest first)", 15, 134),
    ("02-direction-and-milestones.md", "Direction and milestones", 136, 381),
    ("03-recovery-and-replication-splits.md", "Recovery, Layer-3, replication, SN and EM splits", 383, 452),
    ("04-implemented-and-under-test.md", "Implemented and under test", 454, 639),
    ("05-not-implemented-and-open.md", "Not implemented / open", 641, 819),
]
CODE_TOUR = ("docs/Code-tour.md", 827, 888)
MAX_PART_LINES = 600
LINK = re.compile(r"\]\(([^)\s]+)\)")
HEADER_END = "<!-- moved text below, unchanged except rebased links -->\n"


def source_lines():
    text = subprocess.run(["git", "-C", str(ROOT), "show", f"{SOURCE_REV}:README.md"],
                          check=True, capture_output=True, text=True).stdout
    return text.splitlines(keepends=True)


def external(target):
    return target.startswith(("#", "http://", "https://", "mailto:"))


def rebase(line, from_dir, to_dir):
    """Rewrite relative ](target) links written for from_dir to work from to_dir."""
    def fix(m):
        target = m.group(1)
        if external(target):
            return m.group(0)
        path, sep, anchor = target.partition("#")
        new = os.path.relpath(os.path.normpath(os.path.join(from_dir, path)), to_dir)
        if path.endswith("/") and not new.endswith("/"):
            new += "/"
        return "](" + new + sep + anchor + ")"
    return LINK.sub(fix, line)


def header(title, first, last):
    return (f"# Status log: {title}\n\n"
            f"> **History.** Moved unchanged from the README's Current status "
            f"(README.md lines {first}-{last} at commit `{SOURCE_REV[:8]}`, "
            f"2026-12-17, task s55); only relative links were rebased. Not kept "
            f"current: see the [README](../../README.md), "
            f"[Progress report](../Progress-report.md) and the "
            f"[status log index](../Status-log.md).\n\n" + HEADER_END)


def move():
    src = source_lines()
    out = ROOT / LOG_DIR
    out.mkdir(parents=True, exist_ok=True)
    for name, title, first, last in PARTS:
        body = [rebase(l, ".", LOG_DIR) for l in src[first - 1:last]]
        (out / name).write_text(header(title, first, last) + "".join(body))
        print(f"wrote {LOG_DIR}/{name}: {last - first + 1} moved lines")
    dest, first, last = CODE_TOUR
    body = [rebase(l, ".", "docs") for l in src[first - 1:last]]
    (ROOT / dest).write_text(CODE_TOUR_HEADER + HEADER_END + "".join(body))
    print(f"wrote {dest}: {last - first + 1} moved lines")


CODE_TOUR_HEADER = """# Code tour, build and CI

Moved unchanged from the README's *Architecture* section (README.md lines
827-888 at commit `0be4d13a`, 2026-12-17, task s55); only relative links were
rebased. The design is in [Architecture](Architecture.md); test stages and
approvals are in [Test automation](Test-automation.md).

## Packages, build and CI

"""


def blocks(lines):
    """Split into entries: a new entry starts after a blank line or at a
    column-0 bullet or bold lead; indented lines continue the entry."""
    out, cur = [], []
    for l in lines:
        start = not cur or l.startswith(("- ", "**")) or (cur and cur[-1].strip() == "")
        if l.strip() == "":
            if cur:
                cur.append(l)
            continue
        if start and cur:
            out.append("".join(cur).rstrip("\n") + "\n")
            cur = []
        cur.append(l)
    if cur:
        out.append("".join(cur).rstrip("\n") + "\n")
    return out


def slug(heading, seen):
    s = re.sub(r"<[^>]+>", "", heading.strip()).lower()
    s = re.sub(r"[^\w\- ]", "", s).replace(" ", "-")
    n = seen.get(s, 0)
    seen[s] = n + 1
    return s if n == 0 else f"{s}-{n}"


def anchors(path, cache={}):
    if path not in cache:
        seen, found, fence = {}, set(), False
        for l in path.read_text(errors="replace").splitlines():
            if l.lstrip().startswith("```"):
                fence = not fence
                continue
            if fence:
                continue
            m = re.match(r"#{1,6}\s+(.*?)\s*#*\s*$", l)
            if m:
                found.add(slug(m.group(1), seen))
            for a in re.findall(r'<a\s+(?:id|name)="([^"]+)"', l):
                found.add(a)
        cache[path] = found
    return cache[path]


def check_links(rel):
    path = ROOT / rel
    bad = []
    text = path.read_text()
    targets = LINK.findall(text) + re.findall(r'(?:src|href)="([^"]+)"', text)
    for t in targets:
        if t.startswith(("http://", "https://", "mailto:")):
            continue
        p, _, a = t.partition("#")
        dest = path if p == "" else (path.parent / p).resolve()
        if not dest.exists():
            bad.append(f"{rel}: missing {t}")
        elif a and dest.suffix == ".md" and a not in anchors(dest):
            bad.append(f"{rel}: missing anchor {t}")
    return len(targets), bad


def verify(extra):
    ok = True
    src = source_lines()
    region = src[FIRST - 1:LAST]
    moved, sizes = [], []
    for name, _, first, last in PARTS:
        text = (ROOT / LOG_DIR / name).read_text()
        body = text.split(HEADER_END, 1)[1].splitlines(keepends=True)
        sizes.append((name, len(text.splitlines())))
        back = [rebase(l, LOG_DIR, ".") for l in body]
        if back != src[first - 1:last]:
            print(f"FAIL {name}: body differs from README lines {first}-{last}")
            ok = False
        moved.append(back)
    dest, first, last = CODE_TOUR
    body = (ROOT / dest).read_text().split(HEADER_END, 1)[1].splitlines(keepends=True)
    same = [rebase(l, "docs", ".") for l in body] == src[first - 1:last]
    print(f"{dest} byte-identical to README lines {first}-{last} after un-rebasing: {same}")
    ok &= same
    readme = (ROOT / "README.md").read_text()
    left = [b for b in blocks(region) + blocks(src[first - 1:last]) if b.strip() in readme]
    print(f"moved entries still in README.md: {len(left)}")
    ok &= not left
    # Separators between parts must be blank lines only.
    seps = [src[i - 1] for i in range(FIRST, LAST + 1)
            if not any(f <= i <= l for _, _, f, l in PARTS)]
    if any(s.strip() for s in seps):
        print("FAIL: a non-blank line fell between parts")
        ok = False
    joined = []
    for i, part in enumerate(moved):
        joined += part + (["\n"] if i < len(moved) - 1 else [])
    print(f"byte-identical after un-rebasing: {joined == region} "
          f"({len(region)} lines, {sum(len(l) for l in region)} bytes)")
    ok &= joined == region
    want = blocks(region)
    got = [b for part in moved for b in blocks(part)]
    counts = {}
    for b in got:
        counts[b] = counts.get(b, 0) + 1
    missing = [b for b in want if b not in counts]
    multi = [b for b in set(want) if counts.get(b, 0) != want.count(b)]
    print(f"entries: {len(want)} in source, {len(got)} in parts, missing {len(missing)}, "
          f"count mismatches {len(multi)}, source duplicates {len(want) - len(set(want))}")
    ok &= not missing and not multi and len(got) == len(want)
    for name, n in sizes:
        flag = "ok" if n < MAX_PART_LINES else "FAIL"
        print(f"  {flag} {LOG_DIR}/{name}: {n} lines")
        ok &= n < MAX_PART_LINES
    rebased = sum(1 for part in PARTS for l in (ROOT / LOG_DIR / part[0]).read_text().splitlines()
                  for t in LINK.findall(l) if not external(t))
    print(f"rebased relative links in parts: {rebased}")
    files = ["README.md", CODE_TOUR[0]] + [f"{LOG_DIR}/{p[0]}" for p in PARTS] + extra
    total = 0
    for rel in files:
        n, bad = check_links(rel)
        total += n
        for b in bad:
            print("FAIL link", b)
        ok &= not bad
    print(f"links checked: {total} in {len(files)} files")
    consumers = subprocess.run(
        ["git", "-C", str(ROOT), "grep", "-n", "-E",
         r"README(\.md)?['\"]?\)?\.(read|open)|open\([^)]*README\.md|Current status|Last updated",
         "--", "*.go", "*.sh", "*.py", ":!evidence", ":!*/evidence/*", ":!tools/docs/*"],
        capture_output=True, text=True).stdout
    print("consumers reading README status text (go/sh/py, excluding evidence/): "
          + (consumers.strip() or "none"))
    ok &= not consumers.strip()
    print("VERIFY", "PASS" if ok else "FAIL")
    return 0 if ok else 1


if __name__ == "__main__":
    if len(sys.argv) >= 2 and sys.argv[1] == "move":
        move()
    elif len(sys.argv) >= 2 and sys.argv[1] == "verify":
        sys.exit(verify(sys.argv[2:]))
    else:
        print(__doc__, file=sys.stderr)
        sys.exit(2)

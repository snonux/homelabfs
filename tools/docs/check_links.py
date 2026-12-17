#!/usr/bin/env python3
"""Check relative Markdown links and their #anchors (task v55).

  python3 tools/docs/check_links.py FILE...   # check the links in FILE..
  python3 tools/docs/check_links.py --live    # check every live doc

For every inline link ](target) outside fenced code and inline code: an
external target (a scheme such as https: or mailto:) or an absolute path
(a file on an operator machine) is skipped; a relative
path must exist; a #anchor must name a heading of the target Markdown file
(GitHub slug rules, duplicates numbered -1, -2, ...) or an explicit
<a id="..."> or <a name="..."> in it. A bare #anchor refers to the file
itself. Exit 0 when every link resolves, 1 otherwise.
"""

from pathlib import Path
import re
import sys
from urllib.parse import unquote

import doc_index

ROOT = doc_index.ROOT
FENCE = re.compile(r"^\s{0,3}(```|~~~)")
HEADING = re.compile(r"^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$")
EXPLICIT = re.compile(r"<a\s+(?:id|name)=\"([^\"]+)\"")
CODE_SPAN = re.compile(r"(`+)(.+?)\1")
LINK = re.compile(r"\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)")
INLINE_LINK = re.compile(r"!?\[([^\]]*)\]\([^)]*\)")
TAG = re.compile(r"<[^>]+>")
SCHEME = re.compile(r"^[A-Za-z][A-Za-z0-9+.-]*:")


def heading_text(raw):
    """The rendered text of a heading line's content, approximately."""
    text = INLINE_LINK.sub(r"\1", raw)
    text = TAG.sub("", text)
    return text.replace("`", "").replace("*", "")


def slug(text):
    """GitHub's heading slug: lower case, drop punctuation except - and _,
    spaces become hyphens."""
    text = re.sub(r"[^\w\- ]", "", text.strip().lower())
    return text.replace(" ", "-")


def outside_fences(lines):
    """Yield (1-based number, line) for lines outside fenced code blocks."""
    fence = None
    for n, line in enumerate(lines, 1):
        m = FENCE.match(line)
        if m:
            if fence is None:
                fence = m.group(1)
            elif m.group(1) == fence:
                fence = None
            continue
        if fence is None:
            yield n, line


def headings(lines):
    """[(line number, level, raw text, anchor)] with GitHub's duplicate
    numbering."""
    out, seen = [], {}
    for n, line in outside_fences(lines):
        m = HEADING.match(line)
        if not m:
            continue
        base = slug(heading_text(m.group(2)))
        k = seen.get(base, 0)
        seen[base] = k + 1
        out.append((n, len(m.group(1)), m.group(2), base if k == 0 else f"{base}-{k}"))
    return out


def anchors(lines):
    found = {a for _, _, _, a in headings(lines)}
    for _, line in outside_fences(lines):
        found.update(EXPLICIT.findall(line))
    return found


def links(lines):
    """[(line number, target)] of inline links outside code."""
    out = []
    for n, line in outside_fences(lines):
        for target in LINK.findall(CODE_SPAN.sub("", line)):
            out.append((n, target))
    return out


_cache = {}


def file_anchors(path):
    if path not in _cache:
        _cache[path] = anchors(path.read_text().splitlines())
    return _cache[path]


def check_file(path, root=ROOT):
    """Problems with the links of one Markdown file."""
    found = []
    rel = path.relative_to(root).as_posix() if path.is_absolute() else str(path)
    for n, target in links(path.read_text().splitlines()):
        if SCHEME.match(target) or target.startswith("/"):
            continue
        name, _, anchor = target.partition("#")
        dest = (path.parent / unquote(name)).resolve() if name else path.resolve()
        if not dest.exists():
            found.append(f"{rel}:{n}: missing target {target}")
            continue
        if anchor and dest.suffix == ".md" and dest.is_file():
            if unquote(anchor) not in file_anchors(dest):
                found.append(f"{rel}:{n}: no anchor #{anchor} in {name or rel}")
    return found


def main(argv):
    root = ROOT
    if argv[1:] == ["--live"]:
        import check_doc_size
        files = [root / p for p in check_doc_size.live_docs(root)]
    elif argv[1:] and not argv[1].startswith("-"):
        files = [Path(a).resolve() for a in argv[1:]]
    else:
        print(__doc__, file=sys.stderr)
        return 2
    found = []
    for f in files:
        found += check_file(f, root)
    for p in found:
        print("FAIL", p)
    if found:
        return 1
    print(f"OK: every relative link and anchor in {len(files)} files resolves")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

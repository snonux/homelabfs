#!/usr/bin/env python3
"""Fail when README.md outgrows a lean index (AGENTS.md, task r55).

Limits: at most 150 lines AND at most 12 KiB (12288 bytes). Bytes matter on
their own because single lines have reached 2,000 characters.

Usage: python3 tools/docs/check_readme_size.py [PATH]   (default: README.md
at the repository root). Exit 0 within limits, 1 over a limit, 2 on usage or
read errors.
"""

from pathlib import Path
import sys

MAX_LINES = 150
MAX_BYTES = 12 * 1024


def measure(data):
    """Return (lines, bytes) of data; a last line without newline counts."""
    lines = data.count(b"\n")
    if data and not data.endswith(b"\n"):
        lines += 1
    return lines, len(data)


def problems(data, max_lines=MAX_LINES, max_bytes=MAX_BYTES):
    """Return a list of limit violations for data (empty when it fits)."""
    lines, size = measure(data)
    found = []
    if lines > max_lines:
        found.append(f"{lines} lines > {max_lines}")
    if size > max_bytes:
        found.append(f"{size} bytes > {max_bytes}")
    return found


def main(argv):
    if len(argv) > 2:
        print(__doc__, file=sys.stderr)
        return 2
    root = Path(__file__).resolve().parents[2]
    path = Path(argv[1]) if len(argv) == 2 else root / "README.md"
    try:
        data = path.read_bytes()
    except OSError as err:
        print(f"check_readme_size: {err}", file=sys.stderr)
        return 2
    lines, size = measure(data)
    found = problems(data)
    if found:
        print(f"FAIL {path}: " + "; ".join(found) +
              ". Keep README.md a lean index (AGENTS.md); move detail to the"
              " topic's doc, docs/Progress-report.md or docs/status-log/.")
        return 1
    print(f"OK {path}: {lines} lines <= {MAX_LINES}, {size} bytes <= {MAX_BYTES}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

#!/usr/bin/env python3
"""takeover_times.py LOG...: how long each part of each takeover took, from the output of tools/cloud/rows.sh or takeover.sh.

The tests log each new step or state of the attempt with its time (comesTo in internal/daemoncli), as they see it every few
seconds. A part lasts from its first step to the first step of the next part. "person" is the wait for an approval within the fence;
in a test it is a machine that answers. "noticed" is what came before the command: the time from the loss until the controller's daemon was not
READY any more. Only the tests that measure it have it.
"""
import re
import sys

PARTS = {"D": "reserve, stop the pair", "C": "fence", "S": "survey and fill", "L": "choose the last slot", "M": "prepare the successor", "I": "install", "V": "serve"}
NOTICED = re.compile(r"_test\.go:\d+: n\d noticed the loss after (?:(\d+)m)?([\d.]+)(m?)s")
ATTEMPT = re.compile(r"_test\.go:\d+: attempt ")
LINE = re.compile(r"_test\.go:\d+: (\d\d):(\d\d):(\d\d) ([A-Z])(\d+) (\S+): ")


def read(lines):
    """Yields (test, {part: seconds}, end) for each attempt: a step of an earlier part than the one before begins a new one."""
    test, part, since, parts, waits, last, noticed = "", "", 0, {}, 0, "", None
    order = "".join(PARTS)
    for line in lines:
        if m := re.match(r"\s*=== RUN\s+(\S+)", line):
            if parts:
                yield test, parts, last
            test, part, parts, waits, noticed = m[1], "", {}, 0, None
        m = NOTICED.search(line)
        if m or ATTEMPT.search(line):
            if parts:
                yield test, parts, last
            part, parts, waits = "", {}, 0
        if m:
            noticed = int(m[1] or 0) * 60 + float(m[2]) / (1000 if m[3] else 1)
        m = LINE.search(line)
        if not m or m[4] not in PARTS:
            continue
        now = int(m[1]) * 3600 + int(m[2]) * 60 + int(m[3])
        if part and now < since - 43200:
            now += 86400
        if part and order.index(m[4]) < order.index(part):
            yield test, parts, last
            part, parts, waits = "", {}, 0
        if part:
            parts[part] = parts.get(part, 0) + now - since
            if waits:
                parts["person"] = parts.get("person", 0) + now - since
        if noticed is not None:
            parts["noticed"], noticed = noticed, None
        part, since, waits, last = m[4], now % 86400, m[6].startswith("WAITING(approval"), m[6]
    if parts:
        yield test, parts, last


def main(names):
    print("| Test | noticed | " + " | ".join(PARTS.values()) + " | of the fence, a person | all | end |\n|" + "---|" * (len(PARTS) + 5))
    for name in names:
        with open(name, encoding="utf-8", errors="replace") as f:
            for test, parts, end in read(f):
                whole = sum(s for p, s in parts.items() if p not in ("person", "noticed"))
                cells = [f"{parts['noticed']:.1f} s" if "noticed" in parts else "-"] + [f"{parts.get(p, 0)} s" for p in [*PARTS, "person"]] + [f"{whole} s", end]
                print(f"| {test} | " + " | ".join(cells) + " |")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    main(sys.argv[1:])

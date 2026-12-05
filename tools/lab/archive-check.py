#!/usr/bin/env python3
"""zq3 evidence archives (br4): is a copied f3 tar complete? Workstation only.

zq3-r28 R28-6: Phase 11 step 1's `f3-evidence.tar` ended with `tar: (null)`
and exit 1, yet `tar -tf` listed it cleanly. FreeBSD's bsdtar had stopped
in the middle: it writes whole 10240-byte records, and a fatal error ends
it without the end-of-archive blocks, so the copy simply stops at a record
boundary. Everything after that point was missing (the forwarder ledger,
provider-0's database and all of `launch/`). Listing alone cannot see that.

  archive-check.py TAR RC STDERR TOP...

TAR is the local copy, RC the file holding the remote command's exit status
(exactly "0\\n" passes), STDERR the file holding its standard error (empty
passes). TAR is complete only if all of these hold:
- RC is "0\\n" and STDERR is empty;
- the archive parses, and every member's data can be read to its end;
- the last member is followed by the end-of-archive marker (two zero
  blocks), so the writer finished instead of stopping at a record boundary;
- each TOP (a path given to `tar -c`) has at least one member.
Each file must be a regular file, never a link; TAR is read up to 1 GiB,
RC and STDERR up to 64 KiB. Nothing is written and no host is contacted.

Prints one JSON object (`complete`, `problems`, `members`, `tops`, ...).
Exit 0 complete, 1 incomplete (the check finished and found problems),
2 usage, an unreadable input file or any internal error (1u4: never 1,
so the caller never renames a copy it could not check).
"""
import json
import os
import stat
import sys
import tarfile

MAX_ARCHIVE = 1 << 30
MAX_SMALL = 1 << 16
BLOCK = 512
CHUNK = 1 << 20


class Usage(Exception):
    """A missing, linked or oversized input: the check cannot run."""


def read_small(path):
    """The bytes of a small regular file (RC or STDERR)."""
    info = os.lstat(path)
    if not stat.S_ISREG(info.st_mode):
        raise Usage("%s is not a regular file" % path)
    with open(path, "rb") as stream:
        data = stream.read(MAX_SMALL + 1)
    if len(data) > MAX_SMALL:
        raise Usage("%s is larger than %d bytes" % (path, MAX_SMALL))
    return data


def archive_size(path):
    info = os.lstat(path)
    if not stat.S_ISREG(info.st_mode):
        raise Usage("%s is not a regular file" % path)
    if info.st_size > MAX_ARCHIVE:
        raise Usage("%s is larger than %d bytes" % (path, MAX_ARCHIVE))
    return info.st_size


def top_of(name, tops):
    """The TOP that member name lies under, or None."""
    name = name.rstrip("/")
    while name.startswith("./"):
        name = name[2:]
    for top in tops:
        if name == top or name.startswith(top + "/"):
            return top
    return None


def read_members(path, tops):
    """(member count, per-TOP counts, end offset, problems). Reads every member's data."""
    counts, problems, members = {top: 0 for top in tops}, [], 0
    try:
        with tarfile.open(path, "r:") as archive:
            for member in archive:
                members += 1
                top = top_of(member.name, tops)
                if top is not None:
                    counts[top] += 1
                if member.isreg():
                    stream = archive.extractfile(member)
                    left = member.size
                    while left > 0:
                        got = len(stream.read(min(CHUNK, left)))
                        if got == 0:
                            raise tarfile.ReadError("unexpected end of data in %s" % member.name)
                        left -= got
            end = archive.offset
    except (tarfile.TarError, EOFError, OSError) as error:
        problems.append("archive unreadable after %d members: %s" % (members, error))
        end = None
    return members, counts, end, problems


def end_marker(path, end):
    """True when two zero blocks follow the last member at offset end."""
    with open(path, "rb") as stream:
        stream.seek(end)
        tail = stream.read(2 * BLOCK)
    return len(tail) == 2 * BLOCK and tail.count(0) == 2 * BLOCK


def check(path, rc_path, stderr_path, tops):
    """The JSON report for one archive copy."""
    rc, err = read_small(rc_path), read_small(stderr_path)
    size = archive_size(path)
    members, counts, end, problems = read_members(path, tops)
    report = {"archive": path, "bytes": size, "rc": rc.decode("utf-8", "replace").strip(),
              "stderr": err[:200].decode("utf-8", "replace"), "members": members, "tops": counts}
    if rc != b"0\n":
        problems.insert(0, "the copy's exit status is %r, not 0" % report["rc"])
    if err:
        problems.insert(1 if rc != b"0\n" else 0, "the copy wrote to stderr: %r" % report["stderr"])
    report["end_marker"] = end is not None and end_marker(path, end)
    if end is not None and not report["end_marker"]:
        problems.append("no end-of-archive marker after member %d (offset %d of %d): the writer stopped" %
                        (members, end, size))
    problems.extend("no member under %s" % top for top in tops if counts[top] == 0)
    report["problems"] = problems
    report["complete"] = not problems
    return report


def main(argv):
    if len(argv) < 5 or any(not top or top.startswith("/") or ".." in top.split("/") for top in argv[4:]):
        print("usage: archive-check.py TAR RC STDERR TOP... (each TOP a relative path)", file=sys.stderr)
        return 2
    tops = [top.rstrip("/") for top in argv[4:]]
    # The report is written (and flushed) inside the try, so a failed write
    # is a STOP too, not Python's exit 1 or 120.
    try:
        report = check(argv[1], argv[2], argv[3], tops)
        print(json.dumps(report, sort_keys=True), flush=True)
    except (Usage, OSError) as error:
        print("archive-check: cannot check: %s" % error, file=sys.stderr)
        return 2
    except Exception as error:  # pylint: disable=broad-except
        # 1u4: Python exits 1 on an uncaught exception, and evcheck reads 1
        # as "incomplete" and renames the copy. Only a finished check may
        # say incomplete; an internal error is a STOP like an unreadable input.
        print("archive-check: STOP: internal error: %s: %s" % (type(error).__name__, error), file=sys.stderr)
        return 2
    return 0 if report["complete"] else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))

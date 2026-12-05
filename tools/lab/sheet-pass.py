#!/usr/bin/env python3
"""zq3 run-sheet passes (lq4): a failed check blocks a later line. Workstation only.

Every run-sheet line runs in its own shell, so a check that only prints a
result cannot stop a separate later line. A pass can: a check line grants
it, and the later line asks for it again before it changes a host. The
lines and the session functions that call this tool are in
docs/lab/Run-sheet-passes.md.

  sheet-pass.py grant E NAME KIND ARG...
      Remove E/pass-NAME.json first, before anything else. Then check ARG
      with KIND (below) and, only if it holds, write a new pass that names
      this Phase 1 attempt, KIND, ARG and the SHA256 of every file read.
  sheet-pass.py need E NAME...
      Each pass exists, names the current attempt, and KIND still holds on
      files with the recorded SHA256. KIND runs again, so nothing is
      trusted from the time of the grant.
  sheet-pass.py check E KIND ARG...
      KIND alone, without a pass (for a check on the same line).
  sheet-pass.py drop E NAME...
      Remove these passes (a missing one is fine).
  sheet-pass.py once E NAME
      Create E/once-NAME exclusively: the step may run once in this run,
      whatever the attempt. Its marker is never removed by this tool.
  sheet-pass.py once-attempt E NAME
      The same, once per Phase 1 attempt (E/once-ATTEMPT-NAME).

The attempt is E/p1-attempt.json, written by the fill's p1begin
(gate-pass.py begin): {"attempt": UUID4, "started_ns": int}. A file in E
counts only if it was written during this attempt and not in the future.
Files outside E (the fill's expected hashes) are only pinned by SHA256.
Reads are capped at 1 MiB; a regular file only, never a link.

KINDs (all local; none contacts a host):
  lines FILE LINE...           FILE is exactly these lines, each with "\\n"
  same FILE OTHER              byte-equal and not empty
  same-json FILE OTHER         both one JSON object, and equal
  fields FILE KEY=JSON...      one JSON object; each dotted KEY is exactly
                               JSON (a bool is never a number)
  rc FILE                      FILE is exactly "0\\n" (a saved exit status)
  vms FILE PID                 `vm list; swapinfo -k`: rocky is
                               "Running (PID)", every other VM "Stopped",
                               at least one swap row, each with Used 0
  stopped FILE                 Phase 5's stop check: every VM Stopped, then
                               no-rocky-process, no-vmm and one ifconfig line
  idle FILE                    Phase 6's admission: at least one swap row,
                               each Used 0, every VM
                               Stopped, no-vmm, and the fdescfs /dev/fd mount
  no-modules FILE NAME...      a kldstat table without these modules
  rocky-pin FILE LSTART        Phase 4: LSTART, "rocky", then such a kldstat
                               table without fusefs.ko and fdescfs.ko
  gotest FILE TEST             exactly one passed `go test -v` run of TEST
  select SELECT INSTALL CHECK STOCK
                               rocky_kernel.py select chose this run's
                               installed entry, and kept STOCK as the
                               default and the stock saved_entry of CHECK
  drain ESTIMATE BEFORE RECLAIM AFTER
                               drain_recommended true: all three drain files
                               (RECLAIM one sysctl line); false: none exists
Exit 0 if it holds; 2 otherwise, with one line "sheet-pass: refused: WHY".
"""
import hashlib
import json
import os
import re
import stat
import sys
import time
import uuid
from pathlib import Path

MAX_BYTES = 1 << 20
NAME = re.compile(r"[a-z0-9][a-z0-9-]{0,63}")
UUID4 = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}")
HASH = re.compile(r"[0-9a-f]{64}")
VM_HEADER = ("NAME", "DATASTORE", "LOADER", "CPU", "MEMORY", "VNC", "AUTO", "STATE")
SWAP_HEADER = ("Device", "1K-blocks", "Used", "Avail", "Capacity")
KLD_HEADER = ("Id", "Refs", "Address", "Size", "Name")
RECLAIM = re.compile(r"debug\.uma_reclaim: [0-9]+ -> [0-9]+\n")


class Refused(RuntimeError):
    pass


def need(condition, why):
    if not condition:
        raise Refused(why)


def unique(pairs):
    need(len({key for key, _ in pairs}) == len(pairs), "duplicate JSON key")
    return dict(pairs)


def strict_json(text, what):
    """One JSON value; duplicate keys, NaN and trailing data refuse."""
    def constant(name):
        raise Refused("%s: %s is not JSON" % (what, name))
    try:
        return json.loads(text, object_pairs_hook=unique, parse_constant=constant)
    except ValueError as failure:
        raise Refused("%s: not one JSON value (%s)" % (what, failure)) from None


class Files:
    """Every file a check reads, read once (capped), with its SHA256.

    E's files must come from this attempt: mtime at or after its start and
    not in the future.
    """

    def __init__(self, e, started_ns):
        self.e, self.started_ns, self.digests = e, started_ns, {}

    def read(self, name):
        path = Path(name)
        need(path.is_absolute(), "%s: not an absolute path" % name)
        try:
            fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        except OSError as failure:
            raise Refused("%s: cannot be opened (%s)" % (name, failure.strerror)) from None
        with os.fdopen(fd, "rb") as stream:
            info = os.fstat(stream.fileno())
            need(stat.S_ISREG(info.st_mode), "%s: not a regular file" % name)
            data = stream.read(MAX_BYTES + 1)
        need(len(data) <= MAX_BYTES, "%s: larger than 1 MiB" % name)
        if Path(os.path.normpath(path)).parent == Path(os.path.normpath(self.e)):
            need(self.started_ns <= info.st_mtime_ns <= time.time_ns(),
                 "%s: not written during this attempt" % path.name)
        self.digests[name] = hashlib.sha256(data).hexdigest()
        return data

    def text(self, name):
        try:
            return self.read(name).decode("utf-8")
        except UnicodeDecodeError:
            raise Refused("%s: not UTF-8" % name) from None

    def absent(self, name):
        need(not os.path.lexists(name), "%s: exists" % name)


def kind_lines(files, path, *lines):
    need(lines, "lines: no expected line")
    for line in lines:
        need("\n" not in line, "lines: an expected line holds a newline")
    need(files.text(path) == "".join(line + "\n" for line in lines), "%s: not exactly the expected lines" % path)


def kind_same(files, path, other):
    data = files.read(path)
    need(data, "%s: empty" % path)
    need(data == files.read(other), "%s differs from %s" % (path, other))


def json_object(files, path):
    value = strict_json(files.text(path), path)
    need(isinstance(value, dict), "%s: not a JSON object" % path)
    return value


def kind_same_json(files, path, other):
    need(json_object(files, path) == json_object(files, other), "%s differs from %s" % (path, other))


def exact(a, b):
    """Equal values of the same JSON types: true is not 1, 1 is not 1.0."""
    if type(a) is not type(b):
        return False
    if isinstance(a, dict):
        return a.keys() == b.keys() and all(exact(a[k], b[k]) for k in a)
    if isinstance(a, list):
        return len(a) == len(b) and all(exact(x, y) for x, y in zip(a, b))
    return a == b


def field(value, dotted, path):
    for key in dotted.split("."):
        need(isinstance(value, dict) and key in value, "%s: no %s" % (path, dotted))
        value = value[key]
    return value


def kind_fields(files, path, *pairs):
    need(pairs, "fields: no KEY=JSON")
    value = json_object(files, path)
    for pair in pairs:
        key, sep, wanted = pair.partition("=")
        need(sep and key, "fields: %r is not KEY=JSON" % pair)
        need(exact(field(value, key, path), strict_json(wanted, "fields " + key)),
             "%s: %s is not %s" % (path, key, wanted))


def kind_rc(files, path):
    need(files.text(path) == "0\n", "%s: the saved exit status is not 0" % path)


def vm_rows(lines):
    """Rows of a `vm list` table as (name, state); its header first."""
    need(lines and tuple(lines[0].split()) == VM_HEADER, "no vm list header")
    column = lines[0].index("STATE")
    rows = []
    for line in lines[1:]:
        need(len(line) > column and line[:column].split(), "malformed vm list row %r" % line)
        rows.append((line.split()[0], line[column:].strip()))
    need(rows and len({name for name, _ in rows}) == len(rows), "vm list is empty or names repeat")
    return rows


def swap_rows(lines):
    """Check a swapinfo table: its header, then at least one row, each with Used 0.

    A table with no device row is refused: after `swapoff -a` succeeded and
    `swapon -a` failed, f3 has no swap at all, and that is not "swap unused"
    (zq3-r29 fill review round 1).
    """
    need(lines and tuple(lines[0].split()) == SWAP_HEADER, "no swapinfo header")
    need(len(lines) > 1, "no swap device in the swapinfo table")
    for line in lines[1:]:
        words = line.split()
        need(len(words) == 5 and words[2].isdigit(), "malformed swapinfo row %r" % line)
        need(words[2] == "0", "swap in use: %r" % line)


def split_at(lines, header, what):
    """The lines before and from the first line whose words are header."""
    at = [i for i, line in enumerate(lines) if tuple(line.split()) == header]
    need(len(at) == 1, "%s: not exactly one table header" % what)
    return lines[:at[0]], lines[at[0]:]


def kind_vms(files, path, pid):
    need(re.fullmatch(r"[1-9][0-9]*", pid), "vms: PID must be a number")
    vm, swap = split_at(files.text(path).splitlines(), SWAP_HEADER, path)
    swap_rows(swap)
    states = dict(vm_rows(vm))
    need(states.get("rocky") == "Running (%s)" % pid, "%s: rocky is not Running (%s)" % (path, pid))
    others = [name for name, state in states.items() if name != "rocky" and state != "Stopped"]
    need(not others, "%s: not stopped: %s" % (path, " ".join(sorted(others))))


def all_stopped(lines, path):
    rows = vm_rows(lines)
    need("rocky" in dict(rows), "%s: vm list has no rocky" % path)
    running = [name for name, state in rows if state != "Stopped"]
    need(not running, "%s: not stopped: %s" % (path, " ".join(running)))


def kind_stopped(files, path):
    lines = files.text(path).splitlines()
    need(len(lines) >= 5 and lines[-3:-1] == ["no-rocky-process", "no-vmm"], "%s: not the stop check's end" % path)
    need(lines[-1].split(), "%s: no interface list" % path)
    all_stopped(lines[:-3], path)


def kind_idle(files, path):
    swap, rest = split_at(files.text(path).splitlines(), VM_HEADER, path)
    swap_rows(swap)
    need("no-vmm" in rest, "%s: no no-vmm line" % path)
    at = rest.index("no-vmm")
    all_stopped(rest[:at], path)
    mounts = [line.split() for line in rest[at + 1:]]
    need(mounts and all(m[:3] == ["fdescfs", "/dev/fd", "fdescfs"] for m in mounts) and len(mounts) == 1,
         "%s: /dev/fd is not exactly one fdescfs mount" % path)


def kld_names(lines, path):
    need(lines and tuple(lines[0].split()) == KLD_HEADER, "%s: no kldstat header" % path)
    names = []
    for line in lines[1:]:
        words = line.split()
        need(len(words) == 5 and words[0].isdigit(), "%s: malformed kldstat row %r" % (path, line))
        names.append(words[4])
    need("kernel" in names, "%s: kldstat lists no kernel" % path)
    return names


def kind_no_modules(files, path, *modules):
    need(modules, "no-modules: no module named")
    loaded = set(kld_names(files.text(path).splitlines(), path)) & set(modules)
    need(not loaded, "%s: still loaded: %s" % (path, " ".join(sorted(loaded))))


def kind_rocky_pin(files, path, lstart):
    lines = files.text(path).splitlines()
    need(lines[:2] == [lstart, "rocky"], "%s: not Rocky's start time, then exactly rocky in /dev/vmm" % path)
    loaded = set(kld_names(lines[2:], path)) & {"fusefs.ko", "fdescfs.ko"}
    need(not loaded, "%s: still loaded: %s" % (path, " ".join(sorted(loaded))))


def kind_gotest(files, path, test):
    need(re.fullmatch(r"Test[A-Za-z0-9_]+", test), "gotest: not a test name")
    pattern = r"=== RUN   %s\n--- PASS: %s \([0-9]+\.[0-9][0-9]s\)\nPASS\n" % (test, test)
    need(re.fullmatch(pattern, files.text(path)), "%s: not exactly one passed run of %s" % (path, test))


def stock_check(files, path):
    """rocky_kernel.py check --expect stock, then the GRUB lines: its saved_entry."""
    text = files.text(path)
    try:
        value, end = json.JSONDecoder(object_pairs_hook=unique).raw_decode(text)
    except ValueError as failure:
        raise Refused("%s: no check JSON first (%s)" % (path, failure)) from None
    need(isinstance(value, dict), "%s: the check is not a JSON object" % path)
    for key, wanted in (("step", "check"), ("expect", "stock"), ("ok", True), ("problems", []),
                        ("state.next_entry", "")):
        need(exact(field(value, key, path), wanted), "%s: %s is not %s" % (path, key, json.dumps(wanted)))
    saved = field(value, "state.saved_entry", path)
    need(isinstance(saved, str) and saved, "%s: no stock saved_entry" % path)
    grub = [line for line in text[end:].splitlines() if line.startswith("saved_entry=")]
    need(grub == ["saved_entry=" + saved], "%s: GRUB's saved_entry differs" % path)
    return saved


def kind_select(files, select, install, check, stock):
    chosen = json_object(files, select)
    need(exact(field(chosen, "step", select), "select"), "%s: step is not select" % select)
    entry = field(json_object(files, install), "entry_id", install)
    need(isinstance(entry, str) and entry, "%s: no entry_id" % install)
    need(exact(field(chosen, "state.next_entry", select), entry), "%s: next_entry is not %s" % (select, entry))
    need(exact(field(chosen, "state.default_kernel", select), stock), "%s: default_kernel is not %s" % (select, stock))
    need(exact(field(chosen, "state.saved_entry", select), stock_check(files, check)),
         "%s: saved_entry is not the stock entry" % select)


def kind_drain(files, estimate, before, reclaim, after):
    wanted = field(json_object(files, estimate), "drain_recommended", estimate)
    need(isinstance(wanted, bool), "%s: drain_recommended is not a bool" % estimate)
    if not wanted:
        for path in (before, reclaim, after):
            files.absent(path)
        return
    need(files.read(before) and files.read(after), "a drain reading is empty")
    need(RECLAIM.fullmatch(files.text(reclaim)), "%s: not one uma_reclaim line" % reclaim)


KINDS = {"lines": (kind_lines, 2, None), "same": (kind_same, 2, 2), "same-json": (kind_same_json, 2, 2),
         "fields": (kind_fields, 2, None), "rc": (kind_rc, 1, 1), "vms": (kind_vms, 2, 2),
         "stopped": (kind_stopped, 1, 1), "idle": (kind_idle, 1, 1), "no-modules": (kind_no_modules, 2, None),
         "rocky-pin": (kind_rocky_pin, 2, 2), "gotest": (kind_gotest, 2, 2), "select": (kind_select, 4, 4),
         "drain": (kind_drain, 4, 4)}


def run_kind(files, kind, args):
    need(kind in KINDS, "unknown KIND %r" % kind)
    function, least, most = KINDS[kind]
    need(len(args) >= least and (most is None or len(args) <= most), "%s: wrong number of arguments" % kind)
    function(files, *args)
    return files.digests


def attempt(e):
    """The current Phase 1 attempt, as gate-pass.py begin wrote it."""
    files = Files(e, 0)
    value = strict_json(files.text(str(e / "p1-attempt.json")), "p1-attempt.json")
    need(isinstance(value, dict) and set(value) == {"attempt", "started_ns"}, "malformed p1-attempt.json")
    need(isinstance(value["attempt"], str) and UUID4.fullmatch(value["attempt"]) and
         type(value["started_ns"]) is int, "malformed p1-attempt.json")
    need(value["started_ns"] <= time.time_ns(), "the attempt starts in the future")
    return value


def fsync_directory(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def create(path, text):
    """A new file, complete and durable before its name exists; never replaces one."""
    temporary = path.with_name(".%s.%s" % (path.name, uuid.uuid4()))
    fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            stream.write(text)
            stream.flush()
            os.fsync(stream.fileno())
        try:
            os.link(temporary, path)
        except FileExistsError:
            raise Refused("%s exists" % path.name) from None
    finally:
        os.unlink(temporary)
    fsync_directory(path.parent)


def pass_path(e, name):
    need(NAME.fullmatch(name), "bad pass name %r" % name)
    return e / ("pass-%s.json" % name)


def drop(e, *names):
    need(names, "no pass named")
    for name in names:
        try:
            os.unlink(pass_path(e, name))
        except FileNotFoundError:
            pass
    fsync_directory(e)


def grant(e, name, kind, *args):
    drop(e, name)   # first: a refusal below must leave no old pass behind
    current = attempt(e)
    digests = run_kind(Files(e, current["started_ns"]), kind, list(args))
    create(pass_path(e, name), json.dumps(
        {"attempt": current["attempt"], "name": name, "kind": kind, "args": list(args),
         "sha256": digests, "granted_ns": time.time_ns()}, sort_keys=True) + "\n")


def held(e, current, name):
    files = Files(e, current["started_ns"])
    value = strict_json(files.text(str(pass_path(e, name))), "pass " + name)
    need(isinstance(value, dict) and set(value) == {"attempt", "name", "kind", "args", "sha256", "granted_ns"},
         "pass %s is malformed" % name)
    need(value["attempt"] == current["attempt"], "pass %s is from another attempt" % name)
    need(value["name"] == name and type(value["granted_ns"]) is int, "pass %s is malformed" % name)
    need(current["started_ns"] <= value["granted_ns"] <= time.time_ns(), "pass %s has a wrong time" % name)
    need(isinstance(value["args"], list) and all(isinstance(a, str) for a in value["args"]),
         "pass %s is malformed" % name)
    recorded = value["sha256"]
    need(isinstance(recorded, dict) and all(isinstance(h, str) and HASH.fullmatch(h) for h in recorded.values()),
         "pass %s is malformed" % name)
    now = run_kind(Files(e, current["started_ns"]), value["kind"], value["args"])
    need(now == recorded, "pass %s: its files changed" % name)


def need_all(e, *names):
    need(names, "no pass named")
    current = attempt(e)
    for name in names:
        held(e, current, name)


def check(e, kind, *args):
    run_kind(Files(e, attempt(e)["started_ns"]), kind, list(args))


def once(e, name, scope=""):
    need(NAME.fullmatch(name), "bad step name %r" % name)
    marker = e / ("once-%s%s" % (scope, name))
    try:
        fd = os.open(marker, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    except FileExistsError:
        raise Refused("%s already ran%s" % (name, " in this attempt" if scope else " in this run")) from None
    with os.fdopen(fd, "w", encoding="ascii") as stream:
        stream.write("%d\n" % time.time_ns())
        stream.flush()
        os.fsync(stream.fileno())
    fsync_directory(e)


def run(argv):
    need(len(argv) >= 3, "usage (see the docstring)")
    action, e, rest = argv[0], Path(argv[1]), argv[2:]
    need(e.is_absolute() and e.is_dir() and not e.is_symlink(), "E is not an absolute directory")
    if action == "grant":
        need(len(rest) >= 2, "usage: grant E NAME KIND ARG...")
        grant(e, *rest)
    elif action == "need":
        need_all(e, *rest)
    elif action == "check":
        check(e, *rest)
    elif action == "drop":
        drop(e, *rest)
    elif action == "once" and len(rest) == 1:
        attempt(e)
        once(e, rest[0])
    elif action == "once-attempt" and len(rest) == 1:
        once(e, rest[0], attempt(e)["attempt"] + "-")
    else:
        raise Refused("usage (see the docstring)")


def main(argv):
    try:
        run(argv)
    except (Refused, OSError, ValueError, RecursionError) as failure:
        print("sheet-pass: refused: %s" % failure)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

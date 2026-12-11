#!/usr/bin/env python3
"""Check the pins that a zq3 fill's run-time helpers embed against that fill (0y4, R30-1).

A fill directory holds private run-time helpers under sh/. session.sh's
hpin pins each helper's own SHA256, and pins.json pins the fill's inputs.
Some helpers also embed the SHA256 of other fill files. In zq3-r30,
sh/p10-requests.py still held the hashes of zq3-r29's three request
templates: the fill's refresh script had left it out, and the templates
were derived after the helpers were written. hpin and pins.json hash the
helper and the templates separately, so both were consistent and every
fill-time check passed. The helper first ran in Phase 8, after Rocky had
been stopped, and refused ("pinned input changed"); T6 to T11 did not run.
This tool compares what the helpers say with what the fill holds, so that
refusal shows at fill time and in Phase 0, never inside the window.

  check FILL
      Every file under FILL/sh must be a regular file that hpin lists with
      its current SHA256, and hpin must list nothing else. Every 64-hex
      digest in a helper must be accounted for:
      - a digest that a Python helper writes next to exactly one absolute
        path (in one tuple, list or call, or as a dict's key and value;
        module-level string names and + are folded, as in
        `(D + "/run-inputs/x.json", "0dde…")`) must be the SHA256 of that
        file, and the file must be inside FILL;
      - any other digest (p4-observer.py's daemon pin, a shell helper's
        list) must occur somewhere in FILL/pins.json, which make-pins.py
        computes from the fill's real inputs. That is weaker than the
        first rule: it does not show that the digest is the value for the
        right file, only that it is a pin of this fill.
      A digest counts in either letter case and is compared as written:
      the helpers compare with hexdigest(), which is lower case, so an
      upper-case pin is a finding. FILL/sh itself must be a directory,
      not a link. If FILL/run-sheet.md says "the N sh/* helpers" (digits
      or a number word, with or without backticks), N must be the number
      of helpers.
      Not seen at all: pins that a helper loads from another file of the
      fill at run time, and a digest that is put together outside the
      tuple, call or dict it is used in (`A = "0dde" + REST`).
  refresh FILL
      Rewrite each path-bound pin that differs to the SHA256 of its file.
      All or nothing: any other problem with a path-bound pin (a missing
      file, a path outside FILL, a digest that occurs twice in its helper)
      refuses and writes nothing. Every new helper is written to a
      temporary file first; if a replace then fails, the helpers already
      replaced are put back (a failure while putting one back is not
      caught: exit 1 with a traceback, the tree possibly half rewritten;
      check then reports it and a second refresh finishes the job). The
      fill must then recompute hpin and
      pins.json, because the helper changed.
  requests FILL PLAN
      Dry run of FILL/sh/p10-requests.py as Phase 8 runs it, on a checked
      batch plan with filled mount IDs (the fill's
      controller/batch-plan.SYNTHETIC-shapecheck.json), into a scratch
      directory that is removed afterwards. The helper must exit 0 and
      write exactly lock-m0.json, lock-m1-t8.json and pod-request.json.
      The mount IDs are read from PLAN here, not taken from the helper:
      its report and all three files must carry them. The helper runs
      with the scratch directory as its working directory and only PATH
      and LC_ALL in its environment, so a relative path it writes lands
      in the scratch directory and is a finding.

Nothing is contacted. Exit 0 if clean, 1 with one line per finding on
stdout, 2 on usage or an input that cannot be read or is not what it
must be (FILL/sh a link).
docs/lab/Run-sheet-passes.md says where the fill and the sheet run it.
"""
import ast
import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile

USAGE = "Usage: fill-helper-pins.py check FILL | refresh FILL | requests FILL PLAN"
DIGEST = re.compile(r"(?<![0-9a-fA-F])[0-9a-fA-F]{64}(?![0-9a-fA-F])")
HPIN_ROW = re.compile(r"^([0-9a-f]{64})  \$D/sh/(\S+)$", re.M)
SHEET_COUNT = re.compile(r"\bthe ([a-z-]+|[0-9]+) `?sh/\*`? helpers")
# The helper's dry-run environment: nothing of the caller's but a default PATH.
DRY_ENV = {"PATH": os.defpath, "LC_ALL": "C"}
MAX_HELPER = 1 << 20
MAX_PINNED = 1 << 26
DRY_RUN_SECONDS = 60
REQUESTS = ("lock-m0.json", "lock-m1-t8.json", "pod-request.json")
# The pod manifest digest of the dry run: any 64-hex value; this one names itself.
DRY_MANIFEST = hashlib.sha256(b"fill-helper-pins dry run").hexdigest()
ONES = ("zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen "
        "sixteen seventeen eighteen nineteen").split()
TENS = {"twenty": 20, "thirty": 30, "forty": 40, "fifty": 50, "sixty": 60, "seventy": 70, "eighty": 80, "ninety": 90}


class Unusable(Exception):
    """An input the tool cannot read at all: exit 2, never a pass."""


def read_regular(path, limit):
    """The bytes of a regular file (never a link), or None if it is not one or is over limit."""
    try:
        info = os.lstat(path)
        if not stat.S_ISREG(info.st_mode) or info.st_size > limit:
            return None
        with open(path, "rb") as stream:
            return stream.read(limit + 1)[:limit]
    except OSError:
        return None


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def module_strings(tree):
    """Module-level NAME = <string expression> assignments, folded in order."""
    names = {}
    for node in tree.body:
        if isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
            value = fold(node.value, names)
            if value is not None:
                names[node.targets[0].id] = value
    return names


def fold(node, names):
    """The string an expression of constants, known names and + gives, else None."""
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return node.value
    if isinstance(node, ast.Name):
        return names.get(node.id)
    if isinstance(node, ast.BinOp) and isinstance(node.op, ast.Add):
        left, right = fold(node.left, names), fold(node.right, names)
        return left + right if left is not None and right is not None else None
    return None


def groups(node):
    """The expressions a node writes side by side: a tuple's, list's or call's items, each dict pair."""
    if isinstance(node, (ast.Tuple, ast.List)):
        return [node.elts]
    if isinstance(node, ast.Call):
        return [node.args]
    if isinstance(node, ast.Dict):
        return [[key, value] for key, value in zip(node.keys, node.values) if key is not None]
    return []


def bound_pins(tree):
    """(line, digest, path) for each digest written next to exactly one absolute path."""
    names = module_strings(tree)
    found = []
    for node in ast.walk(tree):
        for parts in groups(node):
            values = [(part, fold(part, names)) for part in parts]
            digests = [(part.lineno, value) for part, value in values if value and DIGEST.fullmatch(value)]
            paths = [value for _, value in values if value and value.startswith("/")]
            if len(digests) == 1 and len(paths) == 1:
                found.append(digests[0] + (paths[0],))
    return found


def all_digests(text):
    """(line, digest) for every 64-hex run in the text."""
    return [(text.count("\n", 0, match.start()) + 1, match.group()) for match in DIGEST.finditer(text)]


def check_bound(fill, name, line, digest, path):
    """One path-bound pin: (finding or None, the file's real digest or None)."""
    real = os.path.realpath(path)
    if not real.startswith(fill + os.sep):
        return "%s:%d: pinned path is outside the fill: %s" % (name, line, path), None
    relative = os.path.relpath(real, fill)
    data = read_regular(real, MAX_PINNED)
    if data is None:
        return "%s:%d: pinned file is missing: %s" % (name, line, relative), None
    actual = sha256(data)
    if actual != digest:
        return "%s:%d: pin %s differs from %s (%s)" % (name, line, digest, relative, actual), actual
    return None, actual


def helper_pins(fill, name, text, known):
    """A helper's findings, its pin count and its stale path-bound pins as (old, new) pairs."""
    bound = []
    if name.endswith(".py"):
        try:
            bound = bound_pins(ast.parse(text))
        except (SyntaxError, ValueError):
            return ["%s: not parseable as Python" % name], 0, []
    findings, stale = [], []
    for line, digest, path in bound:
        finding, actual = check_bound(fill, name, line, digest, path)
        if finding:
            findings.append(finding)
            stale.append((digest, actual))
    paired = {digest for _, digest, _ in bound}
    loose = [(line, digest) for line, digest in all_digests(text) if digest not in paired]
    findings += ["%s:%d: digest %s is not a value of pins.json and names no file of the fill" % (name, line, digest)
                 for line, digest in loose if digest not in known]
    return findings, len(bound) + len(loose), stale


def hpin_findings(fill, helpers):
    """session.sh's hpin list against sh/: every helper listed with its SHA256, nothing else listed."""
    data = read_regular(os.path.join(fill, "session.sh"), MAX_HELPER)
    if data is None:
        return ["session.sh: missing or not a regular file, so hpin's list cannot be checked"]
    rows = {"sh/" + name: digest for digest, name in HPIN_ROW.findall(data.decode("utf-8", "replace"))}
    findings = []
    for name, content in sorted(helpers.items()):
        if content is None:
            findings.append("%s: not a regular file under %d bytes" % (name, MAX_HELPER))
        elif name not in rows:
            findings.append("%s: not in session.sh's hpin list (it would run unpinned)" % name)
        elif rows[name] != sha256(content):
            findings.append("%s: hpin's SHA256 differs from the file" % name)
    return findings + ["%s: in hpin's list but not in the fill" % name for name in sorted(set(rows) - set(helpers))]


def number(word):
    """A count written as digits or as an English word up to ninety-nine, else None."""
    if word.isdigit():
        return int(word)
    if word in ONES:
        return ONES.index(word)
    tens, _, ones = word.partition("-")
    if tens in TENS and (not ones or ones in ONES[1:10]):
        return TENS[tens] + (ONES.index(ones) if ones else 0)
    return None


def sheet_findings(fill, count):
    """The sheet's own "the N sh/* helpers" claims, if it has a sheet and makes any."""
    data = read_regular(os.path.join(fill, "run-sheet.md"), MAX_PINNED)
    findings = []
    for line, text in enumerate((data or b"").decode("utf-8", "replace").splitlines(), 1):
        for word in SHEET_COUNT.findall(text):
            if number(word) is not None and number(word) != count:
                findings.append("run-sheet.md:%d: says %s sh/* helpers, the fill has %d" % (line, word, count))
    return findings


def survey(fill):
    """(findings, helper count, pin count, {helper: [(old, new)]}) for the whole fill."""
    directory = os.path.join(fill, "sh")
    try:
        # lstat: a linked sh/ would have check read, and refresh rewrite, helpers outside the fill.
        if not stat.S_ISDIR(os.lstat(directory).st_mode):
            raise Unusable("sh is not a directory of the fill (a link?): %s" % directory)
        names = sorted(os.listdir(directory))
    except OSError as error:
        raise Unusable("cannot list %s: %s" % (directory, error))
    helpers = {"sh/" + name: read_regular(os.path.join(directory, name), MAX_HELPER) for name in names}
    findings = hpin_findings(fill, helpers)
    pins = read_regular(os.path.join(fill, "pins.json"), MAX_PINNED)
    if pins is None:
        findings.append("pins.json: missing or not a regular file, so no digest can be accounted for")
    known = set(DIGEST.findall((pins or b"").decode("utf-8", "replace")))
    count, stale = 0, {}
    for name, content in sorted(helpers.items()):
        if content is not None:
            found, pin_count, pairs = helper_pins(fill, name, content.decode("utf-8", "replace"), known)
            findings += found
            count += pin_count
            stale[name] = pairs
    return findings + sheet_findings(fill, len(helpers)), len(helpers), count, stale


def check(fill):
    findings, helpers, pins, _ = survey(fill)
    for finding in findings:
        print(finding)
    print("fill-helper-pins: %d helpers, %d pins, %d findings" % (helpers, pins, len(findings)))
    return 1 if findings else 0


def stage(path, text):
    """Write text to a new file next to path, with path's mode; returns the new file's name."""
    mode = stat.S_IMODE(os.lstat(path).st_mode)
    fd, temporary = tempfile.mkstemp(dir=os.path.dirname(path), prefix=".fill-helper-pins.")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            stream.write(text)
        os.chmod(temporary, mode)
    except BaseException:
        os.unlink(temporary)
        raise
    return temporary


def write_all(fill, edits):
    """Replace every helper in edits, or none: the error text if a write failed, else None.

    All new files are staged first, so a full disk shows before any helper
    changes. If a replace still fails, the helpers already replaced get
    their old text back; a failure of that step is not caught.
    """
    originals, staged, done = {}, {}, []
    try:
        for name, text in edits.items():
            path = os.path.join(fill, name)
            with open(path, encoding="utf-8") as stream:
                originals[name] = stream.read()
            staged[name] = stage(path, text)
        for name in edits:
            os.replace(staged[name], os.path.join(fill, name))
            del staged[name]
            done.append(name)
    except OSError as error:
        for temporary in staged.values():
            os.unlink(temporary)
        for name in done:
            path = os.path.join(fill, name)
            os.replace(stage(path, originals[name]), path)
        return str(error)
    return None


def refresh(fill):
    """Rewrite stale path-bound pins; refuse, writing nothing, if any cannot be computed."""
    _, _, _, stale = survey(fill)
    edits, refused = {}, []
    for name, pairs in sorted(stale.items()):
        with open(os.path.join(fill, name), encoding="utf-8") as stream:
            text = stream.read()
        for old, new in pairs:
            if new is None or text.count(old) != 1:
                refused.append("%s: pin %s cannot be refreshed (no file to hash, or it occurs %d times)"
                               % (name, old, text.count(old)))
            else:
                text = text.replace(old, new)
                print("%s: %s -> %s" % (name, old, new))
        if pairs:
            edits[name] = text
    if refused:
        check(fill)
        print("\n".join(refused + ["fill-helper-pins: refresh refused, nothing written"]))
        return 1
    error = write_all(fill, edits)
    if error:
        print("fill-helper-pins: refresh failed (%s); the helpers were put back, nothing changed" % error)
        return 1
    print("fill-helper-pins: refreshed %d helpers; recompute hpin and pins.json" % len(edits) if edits
          else "fill-helper-pins: nothing to refresh")
    return 0


def request_problems(scratch, plan_ids):
    """What is wrong with the files the dry run wrote: names, JSON and the plan's mount IDs."""
    written = sorted(os.listdir(scratch))
    problems = ["%s was not written" % name for name in REQUESTS if name not in written]
    problems += ["unexpected output %s" % name for name in written if name not in REQUESTS]
    if problems:
        return problems
    loaded = {}
    for name in REQUESTS:
        with open(os.path.join(scratch, name), encoding="utf-8") as stream:
            loaded[name] = json.load(stream)
    got = [loaded["lock-m0.json"].get("mount_id"), loaded["lock-m1-t8.json"].get("mount_id")]
    pod = loaded["pod-request.json"]
    if got != plan_ids or pod.get("m0", {}).get("mount_id") != plan_ids[0]:
        problems.append("the requests do not carry the plan's mount IDs %s" % plan_ids)
    if pod.get("rootfs_manifest_sha256") != DRY_MANIFEST:
        problems.append("pod-request.json does not carry the manifest digest it was given")
    return problems


def plan_mount_ids(raw):
    """[m0, m1] as PLAN's requests have them (all alike, two positive ints), else None.

    Read here, from the plan, as Phase 8 has them: the helper under test
    must not be the source of the IDs that check it (review round 1).
    """
    try:
        seen = {json.dumps([mount["mount_id"] for mount in request["mounts"]])
                for request in json.loads(raw)["requests"]}
    except (ValueError, KeyError, TypeError):
        return None
    ids = json.loads(seen.pop()) if len(seen) == 1 else []
    return ids if len(ids) == 2 and all(type(value) is int and value > 0 for value in ids) else None


def judge_dry_run(result, scratch, plan_ids):
    """The problems of one finished helper run: its exit, its report and its files against the plan."""
    if result.returncode != 0:
        return ["refused (exit %d): %s" % (result.returncode, result.stderr.strip()[:2000])]
    if plan_ids is None:
        return ["PLAN does not hold two filled positive mount IDs, alike in every request"]
    report = json.loads(result.stdout)
    problems = request_problems(scratch, plan_ids)
    if [report.get("m0_mount_id"), report.get("m1_mount_id")] != plan_ids:
        problems.append("the helper's report does not carry the plan's mount IDs %s" % plan_ids)
    return problems


def requests(fill, plan):
    """Run sh/p10-requests.py on PLAN into a scratch directory, as Phase 8 block 4 does."""
    helper, plan = os.path.join(fill, "sh", "p10-requests.py"), os.path.abspath(plan)
    raw = read_regular(plan, MAX_PINNED)
    if raw is None or read_regular(helper, MAX_HELPER) is None:
        raise Unusable("need a regular %s and plan %s" % (helper, plan))
    ids = plan_mount_ids(raw)
    scratch = tempfile.mkdtemp(prefix="fill-helper-pins-requests-")
    try:
        # cwd and env: whatever the helper writes by a relative path stays in the scratch directory.
        result = subprocess.run([sys.executable, "-I", "-B", helper, plan, sha256(raw), DRY_MANIFEST, scratch],
                                cwd=scratch, env=DRY_ENV, capture_output=True, text=True,
                                stdin=subprocess.DEVNULL, timeout=DRY_RUN_SECONDS)
        problems = judge_dry_run(result, scratch, ids)
    except (OSError, ValueError, AttributeError, subprocess.TimeoutExpired) as error:
        problems = ["the dry run could not be judged: %s" % error]
    finally:
        shutil.rmtree(scratch, ignore_errors=True)
    if problems:
        print("\n".join("sh/p10-requests.py: " + problem for problem in problems))
        return 1
    print(json.dumps({"written": list(REQUESTS), "m0_mount_id": ids[0], "m1_mount_id": ids[1], "scratch": scratch,
                      "pass": True}, sort_keys=True))
    return 0


def main(argv):
    commands = {"check": (check, 1), "refresh": (refresh, 1), "requests": (requests, 2)}
    if len(argv) < 2 or argv[1] not in commands or len(argv) - 2 != commands[argv[1]][1]:
        print(USAGE, file=sys.stderr)
        return 2
    fill = os.path.realpath(argv[2])
    if not os.path.isdir(fill):
        print("fill-helper-pins: not a directory: %s" % argv[2], file=sys.stderr)
        return 2
    try:
        return commands[argv[1]][0](fill, *argv[3:])
    except Unusable as error:
        print("fill-helper-pins: %s" % error, file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))

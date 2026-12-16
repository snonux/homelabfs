#!/usr/bin/env python3
"""Phase 10 dry run past T4 on synthetic state (task 625, r35 pre-mortem PM-5).

Every zq3 run so far stopped at or before T4, so the sheet's lines after T4
have never run: the T6 and T8 lock-probe lines in their 9r4 form, `gbudget`
for T6, T7, T9, T10 and T8, the ARM and RESTART argv through `correlate.py
command` and `sh/p10-argv.py`, the three-argument `obs`, `pgrant`/`pneed
t9-armed`, `correlate.py lost-reply` and `k04`, and `host_snapshot.py`. A
wrong path, run ID, step name or argument there would first show inside the
window, after Rocky has stopped (the R30-1 class). This tool runs those lines
at fill time and in Phase 0, on a scratch copy of the fill, with no host.

  run FILL [--keep]
      FILL is the private fill directory: session.sh, sh/, run-sheet.md,
      snapshot/ (the pin commit's tools and docs) and
      controller/batch-plan.SYNTHETIC-shapecheck.json. Nothing in FILL is
      written. The tool:
      1. copies session.sh into a scratch fill, with every FILL path
         rewritten to the scratch fill and every `/usr/bin/ssh` replaced by
         a stand-in (ssh_answer below), copies sh/* byte for byte (the
         hpin-pinned helpers themselves; they may read FILL's pinned inputs,
         and the ones Phase 10 runs write only where their arguments say,
         which is the scratch fill), and copies the
         snapshot's tools/lab and docs/lab; a session.sh that does not name
         FILL or `/usr/bin/ssh` refuses (exit 2): it could not be redirected;
      2. builds synthetic run state with the real tools: a bootstrap journal
         launched LAUNCH_AGE seconds ago (for `gbudget`), `p1begin`,
         `seqinit`, the four case OBSERVEs through the session's own
         `obsfile`/`nextseq`, a controller run with T1-T4 released by the
         real controller.py and correlate.py (only the guest dispatch is a
         stand-in), the three requests from the fill's sh/p10-requests.py,
         and Phase 7's `k04-baseline.json` line from the sheet;
      3. runs every sheet line of Phase 10 from the first block with a
         `gbudget T6` line (or `gbudget T7early` in the T7-early order,
         t25) to the end of Phase 10, in order, each in a new
         bash that sources session.sh and vars.env first, as the sheet's
         wrapper does (a top-level `NAME=` line is appended to vars.env, as
         the sheet tells the operator to). Text blocks are not run;
      4. judges: every line exits 0 and prints no STOP, UNCERTAIN, NOT
         STARTED, refuse, Traceback or "not found"; every remote command
         has a synthetic answer; the T6 and T8 lines end with the exact
         refusal T8 expects (`rc=10`, saved verdict and check file); T7's
         request pass holds; ARM is ARMED and `pgrant t9-armed` holds; the
         lost-reply record classifies the MKDIR drop; RESTART is FENCED; the
         receipt, the three snapshots and the guest block capture
         (`--guest-blocks`, w25: without it the T11 probe is unproven) give
         a k04 record that holds on the host exchange (task 035: the
         stand-in guest shows zq3-r36's block lines, m0's after the ARM and
         m1's VIEW_WAIT ERROR 5 after the FENCED RESTART); the
         required line groups are all present; the sheet uses one order's
         gates (T7 and T6, or T7early and T6late); and every post-T4
         `gbudget` step on a journal launched NEAR_END seconds ago STOPs and
         `budgetok` then runs nothing (the stop is not weakened).
      It prints one JSON report (pass, findings, transcript) and exits 0 if
      clean, 1 with findings, 2 if the dry run could not be set up. The
      scratch directory is removed when clean and kept (its path is in the
      report) when not, or always with --keep.

  ssh WORLD ARGS...   (internal) the ssh stand-in. It records each call in
      WORLD/calls.jsonl and answers by the remote command: the controller's
      guest dispatch (a lifecycle step), f3's runtime client (observe, ARM,
      RESTART), the guard receipt and host_snapshot.py, and Rocky's lock
      probe, T7 request upload, sha256sum, pod_fixture.py run, mountinfo,
      dmesg, umount and ls. The lock probe is the real guest-lock-probe.py,
      run locally: with no hfs mount it refuses exactly as T8 expects.
      host_snapshot.py is the snapshot's own, checked against the real
      staging prefix and then taken of a scratch directory. Any other
      command exits 97 and is a finding. It never runs ssh.

What this cannot show (each needs a host; docs/lab/Run-sheet-passes.md,
"Phase 10 dry run past T4", names the read-only checks): f3's python3.12 running host_snapshot.py, Rocky's
python3.9 and podman under pod_fixture.py, the real daemon's replies, and
timing. The synthetic replies use the shapes the unit tests pin
(test_correlate.py), so a daemon that changed its reply shape is not seen
here either.
"""
import contextlib
import datetime
import errno
import hashlib
import importlib.util
import io
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from unittest import mock

USAGE = "Usage: p10-dryrun.py run FILL [--keep]"
HERE = Path(__file__).resolve().parent
LAUNCH_AGE = 900          # the synthetic launch, seconds ago: every step's budget still GO
NEAR_END = 3590           # the negative journal: every step STOPs
LINE_SECONDS = 120
REFUSAL = "Refused: exact mountpoint, 9p source and mount ID required"
DRY_MANIFEST = hashlib.sha256(b"p10-dryrun pod manifest").hexdigest()
L_START = 40              # the synthetic observe_sequence_last
CASES = ["credentials", "sync", "metadata", "namespace"]
SHAPECHECK = "controller/batch-plan.SYNTHETIC-shapecheck.json"
# What a failed line prints; `refuse:`/`refused:` as the tools print a refusal (not a field like io_refused).
BAD_OUTPUT = re.compile(r"STOP|UNCERTAIN|NOT STARTED|(?<![A-Za-z_])refused?:|Traceback|not found|No such file|"
                        r"unknown step")
ASSIGNMENT = re.compile(r"^([A-Z][A-Z0-9_]*)=")
# The first post-T4 gate: T6 in the table order, T7early in the T7-early order
# (t25, R36-1: T1-T4, T7, T6, T9, T10, T11, T8), T6late if a sheet starts there.
FIRST_POST_T4 = ("gbudget T6 ", "gbudget T6late ", "gbudget T7early ")
# (label, regex a post-T4 line must match). Each label needs at least one line.
# "gbudget T6" and "gbudget T7" accept their T7-early names (T6late, T7early).
REQUIRED = [("gbudget " + step, r"^gbudget %s(late|early)? \|" % step) for step in ("T6", "T7")] + [
    ("gbudget " + step, r"^gbudget %s \|" % step) for step in ("T9", "T10", "T8")] + [
    ("T6 lock line", r'guest-lock-probe\.py.*"\$E/lock-m0\.json"'),
    ("T8 lock line", r'guest-lock-probe\.py.*"\$E/lock-m1-t8\.json"'),
    ("T7 request pass", r"^pgrant t7-request "),
    ("T7 pod run", r"pod_fixture\.py run --request"),
    ("ARM command", r"command --operation arm-lost-reply"),
    ("ARM argv", r"p10-argv\.py --operation arm-lost-reply"),
    ("ARM send", r'^f3 "doas -n \$ARM"'),
    ("t9-armed pass", r"^pgrant t9-armed "),
    ("three-argument obs", r"^obs \S+ \S+ \S+\s*$"),
    ("lost-reply record", r"\$CR lost-reply "),
    ("RESTART command", r"command --operation restart"),
    ("RESTART argv", r"p10-argv\.py --operation restart"),
    ("RESTART send", r'^f3 "doas -n \$RST"'),
    ("k04 snapshot before", r"host_snapshot\.py .*--label before"),
    ("k04 snapshot after", r"host_snapshot\.py .*--label after"),
    ("k04 record", r"\$CR k04 "),
    ("k04 guest block capture", r"\$CR k04 .*--guest-blocks "),
] + [("lifecycle " + step, r"--step %s\b" % step)
     for step in ("lost-reply-call", "lost-reply-reread", "quiesce", "after-loss")]


class Unusable(Exception):
    """The dry run cannot be set up: exit 2, never a pass."""


def sha256(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def sheet_blocks(text):
    """[(name, header, lines)] of every '# ==== BEGIN NAME (...) ====' block, in order."""
    found, current = [], None
    for raw in text.splitlines():
        if raw.startswith("# ==== BEGIN "):
            header = raw[len("# ==== BEGIN "):].rstrip(" =")
            current = (header.split(" (")[0], header, [])
        elif raw.startswith("# ==== END ") and current:
            found.append(current)
            current = None
        elif current is not None:
            lines = current[2]
            if lines and lines[-1].endswith("\\"):
                lines[-1] += "\n" + raw
            elif raw.strip() and not raw.lstrip().startswith("#"):
                lines.append(raw)
    return found


def post_t4_lines(blocks):
    """Phase 10's runnable lines from the first block with a FIRST_POST_T4 gate on."""
    phase10 = [block for block in blocks if block[0].startswith("Phase-10 block ")
               and "text: not a command" not in block[1]]
    start = next((i for i, block in enumerate(phase10)
                  if any(line.startswith(FIRST_POST_T4) for line in block[2])), None)
    if start is None:
        return []
    return [(name, line) for name, _, lines in phase10[start:] for line in lines]


def one_line(blocks, block_prefix, pattern):
    """The single line of a block that matches pattern, else None."""
    found = [line for name, _, lines in blocks if name.startswith(block_prefix)
             for line in lines if re.search(pattern, line)]
    return found[0] if len(found) == 1 else None


# --------------------------------------------------------------------------
# Synthetic shapes: the ones test_correlate.py pins, loaded from the snapshot.

def load_helpers(lab):
    """test_correlate (and through it controller, correlate, guest, host_snapshot) from the snapshot."""
    folder = str(Path(lab) / "retained9p")
    if folder not in sys.path:
        sys.path.insert(0, folder)
    with contextlib.redirect_stdout(io.StringIO()):
        import test_correlate  # noqa: E402  (the shapes the unit tests pin)
    return test_correlate


def case_stdout(helpers, request, run_id):
    """Guest-shaped case or release log for this run (test_preparation's, with the run's leaf)."""
    controller, guest = helpers.controller, helpers.guest
    case = request["case"]
    leaf = "zq3-" + run_id + "-" + case
    if request["version"] == guest.RELEASE_VERSION:
        events = [{"event": "payload-released", "leaf": leaf, "correlation_sha256": request["correlation_sha256"]},
                  {"event": "terminal", "action": "release", "syscall_success": True, "payload_retained": False,
                   "payload_released": True, "uncertain_children": [], "acceptance": False, "publication": None}]
    else:
        inventory = {"leaf": leaf, "leaf_ino": 7, "listing": [case], "entries": []}
        events = [{"event": "admitted", "boot_id": request["boot_id"], "provider_nonce": request["provider_nonce"]},
                  {"event": "payload-retained", "leaf": leaf, "inventory": inventory,
                   "inventory_sha256": controller.digest(guest.canonical(inventory)),
                   "release_token": controller.digest(case.encode())},
                  {"event": "terminal", "action": "case", "syscall_success": True, "payload_retained": True,
                   "payload_released": False, "uncertain_children": [], "acceptance": False, "publication": None}]
    return "".join(json.dumps(event) + "\n" for event in events)


def step_observations(run_id):
    """What the synthetic guest reports for each T9-T11 step (the expected outcome)."""
    blocked = errno.EHOSTDOWN
    return {
        "lost-reply-call": {"armed_domain": 0, "leaf": "zq3-%s-lost-reply" % run_id, "mkdir_errno": errno.EIO,
                            "retried": False},
        "lost-reply-reread": {"leaf": "zq3-%s-lost-reply" % run_id, "mkdir_retried": False, "domains": [
            {"index": 1, "present": True, "lstat_errno": 0, "type": "dir", "listing_errno": 0, "listing_matches": 1},
            {"index": 0, "present": True, "lstat_errno": blocked, "type": None, "listing_errno": blocked,
             "listing_matches": None}]},
        "quiesce": {"domains": [{"index": 0, "open_errno": blocked, "syncfs_errno": None},
                                {"index": 1, "open_errno": 0, "syncfs_errno": 0}],
                    "drop_caches_errno": [0, 0], "settle_seconds": 2},
        # zq3-r36: the FENCED RESTART blocked m1 first, so its after-loss
        # captures are the blocked session's local EACCES (task 035).
        "after-loss": {"domain": 1, "marker": "zq3-%s-after-loss" % run_id, "io_refused": True,
                       "attempts": [{"operation": name, "errno": errno.EACCES}
                                    for name in ["lstat-root-after-loss", "listdir-after-loss", "create-after-loss"]]},
    }


# The guest's block lines as zq3-r36 logged them (sessions as the synthetic
# plan names them): m0's once T9's ARM fired its CALL, m1's VIEW_WAIT refused
# exporter ERROR 5 once the RESTART FENCED (task 035's host exchange).
M0_BLOCK_LINES = (
    "[ 1679.232804] 9p-hfs: session session0 blocked by uncertain control result on CALL (-71), "
    "exporter ERROR 1; later operations on this mount fail with EACCES or EHOSTDOWN\n")
M1_BLOCK_LINES = (
    "[ 1751.680913] 9p-hfs: session session1 blocked by uncertain control result on VIEW_WAIT (-112), "
    "exporter ERROR 5; later operations on this mount fail with EACCES or EHOSTDOWN\n"
    "[ 1751.680925] 9p-hfs: session session1 view control worker stopped, error -112, exporter ERROR 5, "
    "at VIEW_WAIT (event -, ack -, host status -, view phase LIVE, recall -); later operations on this "
    "mount fail\n")


def guest_blocks(state):
    """The sheet's dmesg block capture as the guest would answer it now."""
    text = (M0_BLOCK_LINES if state.get("armed") else "") + (M1_BLOCK_LINES if state.get("fenced") else "")
    return text or "no-hfs-block\n"


# --------------------------------------------------------------------------
# The ssh stand-in.

def load_world(world):
    return json.loads((Path(world) / "world.json").read_text())


def save_world(world, value):
    path = Path(world) / "world.json"
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(value, sort_keys=True))
    os.replace(temporary, path)


def record_call(world, entry):
    with open(Path(world) / "calls.jsonl", "a") as stream:
        stream.write(json.dumps(entry, sort_keys=True) + "\n")


def mapped(world, path):
    """A remote absolute path under the scratch root that stands for its host."""
    return Path(world) / "rocky-root" / path.lstrip("/")


def answer_guest_dispatch(state, helpers, payload):
    try:
        request = json.loads(payload)
    except ValueError:
        return None
    if not isinstance(request, dict) or request.get("version") != helpers.controller.STEP_VERSION:
        return None
    observation = step_observations(state["run_id"]).get(request.get("step"))
    if observation is None:
        return None
    return helpers.step_stdout(request, observation), 0


def runtime_reply(state, helpers, words):
    """observe / arm-lost-reply / restart as the runtime client prints them."""
    binary, rest = words[0], words[1:]
    if binary != state["R"] + "/bin/hfs-controlled-runtime" or len(rest) % 2:
        return None
    args = dict(zip(rest[0::2], rest[1::2]))
    if args.get("--control") != state["R"] + "/runtime/owner/control.sock" or "--sequence" not in args:
        return None
    sequence, operation = int(args["--sequence"]), args.get("--operation")
    if args.get("--runtime") != "runtime-1" or sequence <= state["sequence"]:
        return json.dumps({"status": "REFUSED", "sequence": sequence, "error": "dry run: runtime or sequence"}), 1
    state["sequence"] = sequence
    if operation == "observe":
        state["applied"] += 1
        changes = {}
        if state.get("armed"):
            # A runtime armed without a filter names none: no intent, no dropped opcode (test_correlate's shape).
            filtered = {} if state["intent"] is None else {"intent": state["intent"]}
            post = helpers.armed(0, state["armed_applied"], **filtered)["lost_reply"]
            dropped = {} if state["intent"] is None else {"dropped_opcode": state["intent"]}
            changes["lost_reply"] = {**post, "exposure": helpers.fired(**filtered, **dropped)}
        return json.dumps(helpers.observed(sequence, state["applied"], **changes)), 0
    if args.get("--cut") != "cut-1" or args.get("--epoch") != "1":
        return None
    if operation == "arm-lost-reply":
        if args.get("--session") != "session0" or args.get("--lost-operation") != "CALL":
            return None
        # No default: an ARM without --lost-intent is recorded as None and judged a finding (review round 1).
        state["armed"], state["armed_applied"] = True, state["applied"]
        state["intent"] = args.get("--lost-intent")
        filtered = {} if state["intent"] is None else {"intent": state["intent"]}
        return json.dumps(helpers.armed(sequence, state["applied"], **filtered)), 0
    if operation == "restart":
        state["fenced"] = True
        return json.dumps({"status": "FENCED", "sequence": sequence, "outcome": "dry run: fenced"}), 0
    return None


def snapshot_reply(state, helpers, words):
    """host_snapshot.py: the real argument and path checks, then a scratch directory."""
    snap = helpers.host_snapshot
    if words[:3] != ["/usr/local/bin/python3.12", "-I", "-B"] or words[3] != state["R"] + "/bin/host_snapshot.py":
        return None
    out, err = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            args = dict(zip(words[4::2], words[5::2]))
            snap.checked_path(args.get("--run-id", ""), args.get("--path", ""))  # the real prefix first
            root = str(Path(state["world"]) / "f3-root")
            argv = [root + word if before == "--path" else word for before, word in zip(words[3:], words[4:])]
            with mock.patch.object(snap, "PREFIX", root + snap.PREFIX):
                code = snap.main(argv)
    except (snap.Refused, snap.Deadline, OSError, SystemExit) as failure:
        sys.stderr.write(err.getvalue() + "refuse: %s\n" % failure)  # stderr, as host_snapshot.py prints it
        return "", 1
    value = json.loads(out.getvalue())
    value["path"] = value["path"][len(str(Path(state["world"]) / "f3-root")):]
    return json.dumps(value, sort_keys=True, separators=(",", ":")), code


def answer_f3(state, helpers, command):
    words = shlex.split(command)
    receipt = json.dumps({"runtime_running_at_guard_exit": False, "dry_run": True})
    path = state["R"] + "/guard/receipt.json"
    if command == "doas -n test -e %s && doas -n cat %s || echo no-receipt" % (path, path) or \
            command == "doas -n cat " + path:
        return receipt, 0
    if words[:2] == ["doas", "-n"] and len(words) > 2:
        if words[2].endswith("/hfs-controlled-runtime"):
            return runtime_reply(state, helpers, words[2:])
        if words[2] == "/usr/local/bin/python3.12":
            return snapshot_reply(state, helpers, words[2:])
    return None


def answer_rocky(state, world, command, payload):
    run, G = state["run_id"], state["G"]
    tools, pod = "/root/hfs-zq3-%s-tools" % run, "/root/hfs-zq3-%s-pod" % run
    request = pod + "/request.json"
    if command == "/usr/bin/python3.9 -I -B %s/guest-lock-probe.py" % tools:
        result = subprocess.run([sys.executable, "-I", "-B", str(Path(state["lab"]) / "guest-lock-probe.py")],
                                input=payload, capture_output=True, timeout=LINE_SECONDS)
        sys.stderr.write(result.stderr.decode("utf-8", "replace"))
        return result.stdout.decode("utf-8", "replace"), result.returncode
    if command == "test ! -e %s && (umask 077; cat > %s)" % (request, request):
        target = mapped(world, request)
        if target.exists():
            return "", 1
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(payload)
        return "", 0
    if command == "sha256sum " + request and mapped(world, request).exists():
        return "%s  %s\n" % (sha256(mapped(world, request)), request), 0
    if command == "TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B %s/pod_fixture.py run --request %s" % (pod, request):
        if not mapped(world, request).exists():
            return "", 1
        return json.dumps({"dry_run": True, "pod_fixture": "not run (needs Rocky's podman)"}) + "\n", 0
    if command == "grep ' 9p ' /proc/self/mountinfo; grep -c ' 9p ' /proc/self/mountinfo":
        return "".join("%d 1 0:%d / %s/m%d rw - 9p hfs%d rw\n" % (40 + i, 60 + i, G, i, i) for i in range(2)) + "2\n", 0
    if command.startswith("dmesg | grep -E ") and command.endswith("|| echo no-hfs-block"):
        return guest_blocks(state), 0
    if command in ("umount %s/m1" % G, "ls -A %s/m1" % G):
        return "", 0
    return None


def ssh_answer(world, argv, payload):
    """(stdout, exit) for one ssh invocation; 97 for a command with no synthetic answer."""
    state = load_world(world)
    if "--" not in argv or len(argv) < argv.index("--") + 3:
        record_call(world, {"unmatched": True, "argv": argv})
        return "", 97
    at = argv.index("--")
    destination, command = argv[at + 1], " ".join(argv[at + 2:])
    host = "rocky" if destination.startswith("root@") else "f3"
    helpers = load_helpers(state["lab"])
    if command.startswith("python3 -I -c "):
        host, answer = "guest-dispatch", answer_guest_dispatch(state, helpers, payload)
    elif host == "f3":
        answer = answer_f3(state, helpers, command)
    else:
        answer = answer_rocky(state, world, command, payload)
    record_call(world, {"host": host, "command": command[:400], "unmatched": answer is None})
    if answer is None:
        sys.stderr.write("p10-dryrun: no synthetic answer for %s: %s\n" % (host, command[:200]))
        return "", 97
    save_world(world, state)
    return answer


# --------------------------------------------------------------------------
# The scratch fill and its synthetic state.

class Scratch:
    def __init__(self, fill, base):
        self.fill, self.base = fill, Path(base)
        self.d = self.base / "fill"
        self.world = self.base / "world"
        self.s = self.d / "snapshot"
        self.lab = self.s / "tools" / "lab"
        self.ssh = self.world / "ssh"

    def rewrite(self, text):
        return text.replace(str(self.fill), str(self.d)).replace("/usr/bin/ssh", str(self.ssh))

    def build(self):
        session = (self.fill / "session.sh").read_text()
        if str(self.fill) not in session or "/usr/bin/ssh" not in session:
            raise Unusable("session.sh does not name both FILL (%s) and /usr/bin/ssh: cannot redirect it" % self.fill)
        for path in [self.fill / "sh", self.fill / "snapshot" / "tools" / "lab", self.fill / "run-sheet.md"]:
            if not path.exists() or path.is_symlink():
                raise Unusable("FILL lacks %s (or it is a link)" % path.relative_to(self.fill))
        self.world.mkdir(parents=True)
        (self.d / "sh").mkdir(parents=True)
        (self.d / "session.sh").write_text(self.rewrite(session))
        for helper in sorted((self.fill / "sh").iterdir()):
            # Byte for byte: the dry run runs the hpin-pinned helpers themselves.
            shutil.copy2(helper, self.d / "sh" / helper.name, follow_symlinks=False)
        shutil.copytree(self.fill / "snapshot" / "tools" / "lab", self.lab, symlinks=True)
        shutil.copytree(self.fill / "snapshot" / "docs" / "lab", self.s / "docs" / "lab", symlinks=True,
                        ignore=shutil.ignore_patterns("results"))
        self.ssh.write_text("#!/bin/sh\nexec %s -I -B %s ssh %s \"$@\"\n" % (
            shlex.quote(sys.executable), shlex.quote(str(Path(__file__).resolve())), shlex.quote(str(self.world))))
        self.ssh.chmod(0o700)
        for name in ("rocky-root", "f3-root"):
            (self.world / name).mkdir()
        if "/usr/bin/ssh" in (self.d / "session.sh").read_text():
            raise Unusable("session.sh still names /usr/bin/ssh after the rewrite")

    def env(self):
        return {"PATH": "%s:%s" % (self.world, os.environ.get("PATH", os.defpath)), "LC_ALL": "C",
                "HOME": str(self.base), "TMPDIR": str(self.base)}

    def bash(self, line, seconds=LINE_SECONDS):
        """One line in a new bash, as the sheet's wrapper runs it; NAME= lines go to vars.env."""
        names = ASSIGNMENT.findall(line)
        persist = "".join("printf '%%s=%%q\\n' %s \"${%s-}\" >> %s\n" % (n, n, shlex.quote(str(self.d / "vars.env")))
                          for n in dict.fromkeys(names))
        # rewrite: a literal FILL path or /usr/bin/ssh in a sheet line is redirected like session.sh's.
        script = ("source %s && { test ! -e %s || source %s; } && %s\n__rc=$?\n%sexit $__rc\n" % (
            shlex.quote(str(self.d / "session.sh")), shlex.quote(str(self.d / "vars.env")),
            shlex.quote(str(self.d / "vars.env")), self.rewrite(line), persist))
        try:
            result = subprocess.run(["bash", "-c", script], env=self.env(), capture_output=True, text=True,
                                    stdin=subprocess.DEVNULL, timeout=seconds, cwd=str(self.base))
            return result.returncode, result.stdout + result.stderr
        except subprocess.TimeoutExpired:
            return 124, "p10-dryrun: line timed out after %d s" % seconds

    def session_value(self, name):
        code, output = self.bash('printf "%%s\\n" "$%s"' % name)
        if code != 0 or not output.strip():
            raise Unusable("session.sh does not set %s: %s" % (name, output.strip()[:300]))
        return output.strip().splitlines()[-1]

    def setup(self, run_id, blocks):
        """Everything a real run has made by T4's release, synthetic where a host would answer."""
        values = {name: self.session_value(name) for name in ("R", "G", "S", "E")}
        if values["S"] != str(self.s) or not values["E"].startswith(str(self.d)):
            raise Unusable("session.sh's S or E is not under the scratch fill: %s" % values)
        self.e = Path(values["E"])
        save_world(self.world, {"run_id": run_id, "R": values["R"], "G": values["G"], "lab": str(self.lab),
                                "world": str(self.world), "sequence": 0, "applied": 0})
        # The runtime's FUSE mount point as Phase 7 leaves it: an empty raw directory.
        (self.world / "f3-root" / values["R"].lstrip("/") / "runtime" / "mnt").mkdir(parents=True)
        helpers = load_helpers(self.lab)
        self.journal(helpers, LAUNCH_AGE, run_id)
        plan_path, plan_hash = self.plan(helpers, run_id, values["G"])
        definitions = [one_line(blocks, "Phase-9 block", r"^C="), one_line(blocks, "Phase-10 block 1", r"^CTL="),
                       one_line(blocks, "Phase-10 block 1", r"^CR="), one_line(blocks, "Phase-10 block 1", r"^OUT=")]
        if None in definitions:
            raise Unusable("the sheet lacks one of the C=, CTL=, CR= and OUT= lines (Phase 9 and Phase 10 block 1)")
        with open(self.d / "vars.env", "w") as stream:
            for name, value in [("B", plan_hash), ("L", str(L_START)), ("U", "runtime-1"), ("PM", DRY_MANIFEST),
                                ("RT", "obs-namespace-retained")]:
                stream.write("%s=%s\n" % (name, shlex.quote(value)))
        for line in definitions:
            self.must(line)
        for line in ["p1begin", "seqinit"]:
            self.must(line)
        out = Path(self.session_value("OUT"))
        self.release_cases(helpers, plan_path, plan_hash, out)
        plan = self.fill / SHAPECHECK
        if not plan.is_file() or plan.is_symlink():
            raise Unusable("FILL lacks %s for sh/p10-requests.py" % SHAPECHECK)
        (self.d / SHAPECHECK).parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(plan, self.d / SHAPECHECK)
        self.must("python3 -I -B $D/sh/p10-requests.py $D/%s %s $PM $E" % (SHAPECHECK, sha256(plan)))
        baseline = one_line(blocks, "Phase-7 block", r"host_snapshot\.py .*--label baseline")
        if baseline is None:
            raise Unusable("the sheet has no single Phase 7 k04-baseline line")
        self.must(baseline)

    def must(self, line):
        code, output = self.bash(line)
        if code != 0:
            raise Unusable("setup line failed (rc %d): %s\n%s" % (code, line[:200], output[-2000:]))
        return output

    def journal(self, helpers, age, run_id, path=None):
        """A complete bootstrap journal whose launch intent is `age` seconds ago."""
        bootstrap = load_module(self.lab / "retained9p" / "bootstrap.py", "p10_dryrun_bootstrap")
        path = path or self.d / "bootstrap-run" / "journal.jsonl"
        path.parent.mkdir(parents=True, exist_ok=True)
        if path.exists():
            path.unlink()
        start = time.time() - age
        records = [{"kind": "run", "plan_sha256": "0" * 64, "run_id": run_id}]
        for name in bootstrap.STEP_NAMES:
            detail = {"pid": 2 ** 22 + 1, "command": "dry-run", "bootstrap_seconds": 120} if name == "launch" else {}
            records += [{"kind": "intent", "step": name}, {"kind": "result", "step": name, "outcome": "ok",
                                                           "detail": detail}]
        for seq, record in enumerate(records):
            stamp = datetime.datetime.fromtimestamp(start + seq, datetime.timezone.utc)
            bootstrap.append_durable(path, dict(record, version=bootstrap.JOURNAL_VERSION, seq=seq,
                                                utc=stamp.strftime("%Y-%m-%dT%H:%M:%S.%fZ")))
        return path

    def plan(self, helpers, run_id, guest_root):
        """test_preparation's batch plan (T5 deferred) for this run, dispatching through the stand-in."""
        controller = helpers.controller
        root = self.world / "plan"
        root.mkdir()
        _, plan, _ = helpers.batch_fixture(root, helpers.DEFER_T5)
        plan["run_id"] = run_id
        for request in plan["requests"]:
            request["run_id"] = run_id
            for index, mount in enumerate(request["mounts"]):
                mount["path"] = "%s/m%d" % (guest_root, index)
        plan["ssh"] = {"path": str(self.ssh), "sha256": controller.digest(self.ssh.read_bytes())}
        plan["probe_sha256"] = controller.digest(controller.GUEST.read_bytes())
        path = root / "plan.json"
        path.write_text(json.dumps(plan, indent=2) + "\n")
        return path, controller.digest(path.read_bytes())

    def release_cases(self, helpers, plan_path, plan_hash, out):
        """T1-T4 released by the real controller and correlator; OBSERVEs through the session's obsfile."""
        controller, correlate = helpers.controller, helpers.correlate
        run_id = load_world(self.world)["run_id"]

        def dispatch(argv, request, folder, seconds):
            (folder / "stdout.log").write_text(case_stdout(helpers, request, run_id))
            (folder / "stderr.log").write_text("")
            return {"returncode": 0}

        def observe(name):
            self.must('N=$(nextseq) && obsfile %s "$N" "doas -n $C --operation observe --runtime $U --sequence $N"'
                      % name)
            path = self.e / (name + ".json")
            return correlate.load_reply(str(path), sha256(path))

        with mock.patch.object(controller, "bounded_child", side_effect=dispatch), \
                contextlib.redirect_stdout(io.StringIO()):
            for index, case in enumerate(CASES):
                baseline = observe("obs-%s-baseline" % case)
                code = (controller.probe(str(plan_path), plan_hash, str(out)) if index == 0 else
                        controller.next_case(str(out), plan_hash))
                if code != 0:
                    raise Unusable("synthetic %s dispatch refused" % case)
                retained = observe("obs-%s-retained" % case)
                record = correlate.case_record(str(out), plan_hash, case, baseline, retained)
                path = self.world / ("correlation-%s.json" % case)
                digest = correlate.write_record(str(path), record)
                if controller.release(out, plan_hash, str(path), digest) != 0:
                    raise Unusable("synthetic %s release refused" % case)


def load_module(path, name):
    spec = importlib.util.spec_from_file_location(name, str(path))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# --------------------------------------------------------------------------
# Judging.

def json_file(path):
    try:
        return json.loads(Path(path).read_text())
    except (OSError, ValueError):
        return None


def lock_findings(e, prefix, label):
    """The T8-form refusal, end to end: rc=10, check file, saved fail verdict naming the refusal."""
    check = (e / (prefix + ".check")).read_text().strip() if (e / (prefix + ".check")).exists() else None
    verdict = (e / (prefix + ".verdict")).read_text() if (e / (prefix + ".verdict")).exists() else ""
    found = []
    if check != "rc=10":
        found.append("%s: %s.check holds %r, not rc=10 (the refusal T8 expects)" % (label, prefix, check))
    if '"verdict": "fail"' not in verdict or REFUSAL not in verdict:
        found.append("%s: %s.verdict is not a fail verdict naming %r" % (label, prefix, REFUSAL))
    return found


def outcome_findings(e, run_id):
    found = lock_findings(e, "t6-lock", "T6") + lock_findings(e, "t8-lock-refusal", "T8")
    expected = {"t9-armed.json": ("status", "ARMED"), "t10-restart.json": ("status", "FENCED"),
                "t9.json": ("classification", "dropped-reply-effect-committed-and-visible"),
                "t11.json": ("k04_refusal_observed", True),
                "p10-guard-receipt.json": ("runtime_running_at_guard_exit", False)}
    for name, (key, value) in expected.items():
        data = json_file(e / name)
        if not isinstance(data, dict) or data.get(key) != value:
            found.append("%s: %s is not %r" % (name, key, value))
    for name in ["t9-post-call.json", "t10-post-quiesce.json", "k04-before.json", "k04-after.json",
                 "cmd-t9-arm.json", "cmd-t10-restart.json"]:
        if json_file(e / name) is None:
            found.append("%s: missing or not JSON" % name)
    data = json_file(e / "t11.json") or {}
    if data.get("k04_basis") != "host-exchange":
        found.append("t11.json: k04_basis is not 'host-exchange' (m1's VIEW_WAIT refused ERROR 5, task 035)")
    data = json_file(e / "t9.json") or {}
    if (data.get("armed_intent"), data.get("dropped_opcode")) != ("MKDIR", "MKDIR"):
        found.append("t9.json: the ARM did not carry --lost-intent MKDIR to the record")
    request = e / "t7-request.sha256sum"
    want = "%s  /root/hfs-zq3-%s-pod/request.json" % (sha256(e / "pod-request.json"), run_id) \
        if (e / "pod-request.json").exists() else None
    if not request.exists() or request.read_text().strip() != want:
        found.append("T7: t7-request.sha256sum does not equal the local pod request's line")
    if (e / "t8-ls.txt").exists() and (e / "t8-ls.txt").read_text().strip():
        found.append("T8: t8-ls.txt is not empty")
    return found


def arm_findings(world):
    """The ARM the stand-in received must have carried --lost-intent MKDIR (the d44 filter)."""
    state = load_world(world)
    if not state.get("armed"):
        return ["ARM never reached the runtime stand-in"]
    if state.get("intent") != "MKDIR":
        return ["ARM sent without --lost-intent MKDIR (got %r): the fixture would arm unfiltered" % state.get("intent")]
    return []


def gate_steps(lines):
    """The steps of the post-T4 `gbudget STEP |` lines, in sheet order, each once."""
    steps = []
    for _, line in lines:
        found = re.match(r"gbudget (\S+) \|", line)
        if found and found.group(1) not in steps:
            steps.append(found.group(1))
    return steps


def order_findings(lines):
    """One order per sheet: T7early and T6late together, never next to T7 or T6 (t25)."""
    steps = set(gate_steps(lines))
    early, table = steps & {"T7early", "T6late"}, steps & {"T7", "T6"}
    if early and (table or early != {"T7early", "T6late"}):
        named = " ".join(sorted(steps & {"T6", "T6late", "T7", "T7early"}))
        return ["sheet: mixed T7-early and table-order gates (%s): in the T7-early order T7 and T6 "
                "gate as T7early (STOP: T7alone, then T6late) and T6late (145)" % named]
    return []


def budget_stop_findings(scratch, run_id, steps):
    """gbudget on a journal near the guard's end must STOP, and budgetok must then run nothing."""
    path = scratch.d / "bootstrap-run" / "journal.jsonl"
    kept = path.read_bytes()
    found = []
    try:
        scratch.journal(None, NEAR_END, run_id)
        for step in steps:
            code, output = scratch.bash("gbudget %s" % step)
            if code == 0 or "STOP" not in output:
                found.append("gbudget %s: no STOP (rc %d) on a journal launched %d s ago" % (step, code, NEAR_END))
            code, output = scratch.bash("budgetok %s && echo dry-run-ran-past-budget" % step)
            if "dry-run-ran-past-budget" in output:
                found.append("budgetok %s: ran its line past the guard budget" % step)
    finally:
        path.write_bytes(kept)
    return found


def run(fill, keep=False):
    fill = Path(os.path.realpath(fill))
    if not fill.is_dir():
        raise Unusable("not a directory: %s" % fill)
    blocks = sheet_blocks((fill / "run-sheet.md").read_text())
    lines = post_t4_lines(blocks)
    findings = ["sheet: no %s in Phase 10 after T4" % label for label, pattern in REQUIRED
                if not any(re.search(pattern, line) for _, line in lines)] + order_findings(lines)
    run_ids = set(re.findall(r"--run-id (\S+)", "\n".join(line for _, _, ls in blocks for line in ls)))
    if len(run_ids) != 1:
        raise Unusable("the sheet's host_snapshot lines name %s run IDs, not exactly one" % (sorted(run_ids) or "no"))
    run_id = run_ids.pop()
    base = Path(tempfile.mkdtemp(prefix="p10-dryrun-"))
    scratch = Scratch(fill, base)
    transcript = []
    try:
        scratch.build()
        scratch.setup(run_id, blocks)
        for block, line in lines:
            code, output = scratch.bash(line)
            transcript.append({"block": block, "line": line[:160], "rc": code, "output": output[-600:]})
            bad = BAD_OUTPUT.search(output)
            if code != 0 or bad:
                findings.append("%s: rc %d%s: %s" % (block, code, ", prints %r" % bad.group() if bad else "",
                                                     line[:120]))
        calls = [json.loads(row) for row in (scratch.world / "calls.jsonl").read_text().splitlines()]
        findings += ["%s: no synthetic answer for %s" % (call.get("host", "ssh"), call.get("command", call))
                     for call in calls if call.get("unmatched")]
        findings += outcome_findings(scratch.e, run_id) + arm_findings(scratch.world)
        # Every gate the sheet runs after T4 (T6, T7, T9, T10, T8 in the table order).
        findings += budget_stop_findings(scratch, run_id, gate_steps(lines))
    except Unusable:
        if not keep:
            shutil.rmtree(base, ignore_errors=True)
        raise
    kept = keep or bool(findings)
    if not kept:
        shutil.rmtree(base, ignore_errors=True)
    print(json.dumps({"run_id": run_id, "lines": len(lines), "findings": findings, "pass": not findings,
                      "scratch": str(base) if kept else None, "transcript": transcript}, sort_keys=True, indent=1))
    return 1 if findings else 0


def main(argv):
    if len(argv) >= 3 and argv[1] == "ssh":
        stdout, code = ssh_answer(argv[2], argv[3:], sys.stdin.buffer.read())
        sys.stdout.write(stdout)
        return code
    if len(argv) not in (3, 4) or argv[1] != "run" or (len(argv) == 4 and argv[3] != "--keep"):
        print(USAGE, file=sys.stderr)
        return 2
    try:
        return run(argv[2], keep=len(argv) == 4)
    except (Unusable, OSError, ValueError) as error:
        print("p10-dryrun: cannot set up the dry run: %s" % error, file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))

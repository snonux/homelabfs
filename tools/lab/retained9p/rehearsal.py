#!/usr/bin/env python3
"""zq3 pre-window rehearsal of the retained9p dispatch path (task 025).

zq3-r31 (R31-1, a guest phase probe that failed) and zq3-r33 (R33-1, a guest
SSH session the controller lost) both stopped at T2 on harness defects, after
a full disruptive window. This tool runs the same SSH paths against the
normal, running Rocky (stock kernel, no stop, no window) so such defects show
up before the window. Any `fail` blocks the window; the rehearsal never
authorizes anything and never counts as a zq3 test.

Two legs, each with its own fresh run-owned output directory:

* `dispatch` (workstation, where `controller.py` runs). It loads the fill's
  reviewed controller batch *template* (pinned by SHA256) and replaces its
  Phase 8 placeholders with values no real guest can have: the all-zero boot
  ID, provider nonce and manifest digest. The resulting plan must pass the
  controller's own `validate` (candidate, f3 and Rocky targets, host-key pin
  files, the pinned `ssh` and `guest.py` bytes). Then, through the
  controller's own `invocation` argv (guest SSH via the f3 jump, both with the
  controller's keepalive) and `bounded_child` (logs, selector pump, local
  deadline, token-free `transport.json`):
  - one `guest.py` case request. The real pinned `guest.py` refuses it at its
    boot check ("guest boot changed"), before it opens, creates or changes
    anything, and before any success path that could print a release token.
    `pass` needs exit 1 from guest.py (not 255 from OpenSSH), exactly the
    refusal and a terminal line with `syscall_success` false, and a
    `transport.json` that says `exited`;
  - one `hold`: the same argv runs a tiny fixed Python program that reads its
    request, stays silent for `--hold-seconds` (at least two keepalive loss
    windows) and prints one terminal line. `pass` needs the session to
    survive the silence (exit 0, the terminal, `exited`). That covers the
    keepalives over the jump, sshd and anything between that ends a quiet
    session, as T2's 105 s dispatch was.
* `phase-probe` (on f3, as root, like the runtime's GuestObserver). It runs
  the runtime's exact phase-probe SSH argv (`execProbe` in
  internal/controlledruntime/guest_observer.go; a test compares the two) with
  the exact probe bytes (`installed.py`, pinned to observer_key.py's forced
  command), `--rounds` times each for the full and the `phase` probe, against
  Rocky with a run-only observer key enrolled for the rehearsal by
  observer_key.py. On a stock kernel the probe itself refuses (no installed
  admission), so `pass` means SSH, the key's `from=` restriction, the forced
  command (observer.py) and python all let the exact probe run inside its
  10 s bound; an OpenSSH error (255), `observer refused`, a timeout or an
  unclassified exit is a `fail`. This is self-contained (no sibling imports)
  so it can run as `python3 -I -B - phase-probe … < rehearsal.py` on f3.

Helpers for the legs the r35 pre-mortem added (all on stock Rocky, no stop):

* `lock-request` writes the T8-form lock request for m1 (rehearsal mount ID);
  `lock-check` checks the saved files of the sheet's own T8-form line run
  under a separate prefix: on stock Rocky the probe must refuse exactly as T8
  does (rc 10, every check not run).
* `pod-request` writes the request for `pod_fixture.py preflight` from the
  fill's pod template, the Phase 3 manifest and a rehearsal m0 ID.
* `hold-source` writes the argv form of the hold program, run through the
  sheet's `rocky` function; `hold-check` checks its saved stdout.
* `snapshot-check` checks a `host_snapshot.py --label rehearsal` record of
  an empty f3 scratch directory.

The tool reads no key material (the identity is only passed by path to ssh)
and never prints or keeps guest stdout beyond the token-free projection; a
token-shaped guest event is itself a `fail` with "do not read stdout.log".
"""
import argparse
import base64
import binascii
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import time

VERSION = "homelabfs-retained9p-rehearsal/1"
# None when run from stdin (`python3 -I -B - phase-probe …` on f3): only the
# dispatch leg loads sibling modules, and it refuses there.
HERE = (Path(__file__).resolve().parent
        if globals().get("__file__", "<stdin>") != "<stdin>" else None)

# Values no real guest can have: Linux boot IDs and provider nonces are random
# v4 UUIDs, and the manifest digest is a SHA256 of a non-empty file.
REHEARSAL_BOOT = "00000000-0000-0000-0000-000000000000"
REHEARSAL_NONCE = "00000000-0000-0000-0000-000000000000"
REHEARSAL_MANIFEST = "0" * 64
REHEARSAL_MOUNT_IDS = (1, 2)
# guest.py's admit_identity refusal for a boot ID that differs from the running
# guest's; every check before it (run ID, deadline, case, two mounts, root,
# Linux) reads nothing outside the request.
EXPECTED_REFUSAL = "guest boot changed"

HOLD_VERSION = "homelabfs-retained9p-rehearsal-hold/1"
# 480 s: longer than a T1 probe (about 200 s), a T7 pod run (465 s,
# pod_fixture.RUN_SECONDS) and a T6 lock probe (400 s, guest-lock-probe's
# OVERALL_SECONDS_MAX), the longest quiet sessions of the matrix (r35
# pre-mortem; 045 raised the last two).
HOLD_SECONDS_DEFAULT, HOLD_SECONDS_MAX = 480, 600
# The hold program: fixed bytes, sent like guest.py with `python3 -I -c`.
HOLD_SOURCE = (
    "import json, sys, time\n"
    "request = json.loads(sys.stdin.buffer.read(4096))\n"
    "if (set(request) != {'version', 'seconds'} or request['version'] != %r or\n"
    "        type(request['seconds']) is not int or not 1 <= request['seconds'] <= %d):\n"
    "    raise SystemExit('hold request')\n"
    "started = time.monotonic()\n"
    "time.sleep(request['seconds'])\n"
    "print(json.dumps({'version': %r, 'event': 'terminal',\n"
    "                  'slept_seconds': round(time.monotonic() - started, 3),\n"
    "                  'monotonic_ns': time.monotonic_ns()}), flush=True)\n"
) % (HOLD_VERSION, HOLD_SECONDS_MAX, HOLD_VERSION)

# The same hold for session.sh's `rocky` (T6/T7 use it, 15 s x 8): the program
# itself arrives on stdin (`python3.9 -I -B - SECONDS`), so the seconds are its
# one argument and nothing else is read.
HOLD_ARGV_SOURCE = (
    "import json, sys, time\n"
    "if len(sys.argv) != 2 or not sys.argv[1].isdigit() or not 1 <= int(sys.argv[1]) <= %d:\n"
    "    raise SystemExit('hold seconds')\n"
    "seconds = int(sys.argv[1])\n"
    "started = time.monotonic()\n"
    "time.sleep(seconds)\n"
    "print(json.dumps({'version': %r, 'event': 'terminal', 'seconds': seconds,\n"
    "                  'slept_seconds': round(time.monotonic() - started, 3)}), flush=True)\n"
) % (HOLD_SECONDS_MAX, HOLD_VERSION)

# T8-form lock probe on stock Rocky (guest-lock-probe.py, 9r4 line). With no
# hfs mount the probe refuses exactly as T8 expects after m1's unmount.
LOCK_PROTOCOL = "hfs-guest-lock-v1"  # guest-lock-probe.PROTOCOL
LOCK_BUDGETS = {"overall_seconds": 240, "case_seconds": 150}  # T8's form (045 raised only T6's)
LOCK_ERROR = "Refused: exact mountpoint, 9p source and mount ID required"
LOCK_CHECKS = ["posix-conflict-disjoint-getlk", "posix-blocking-wakeup", "posix-close-any-fd",
               "posix-exit-cleanup", "flock-conflict", "flock-blocking-wakeup",
               "flock-dup-and-unrelated-close-retain", "flock-final-description-close",
               "flock-exit-cleanup", "flock-shared-shared-exclusive-conflict"]  # check-lock-report.CHECKS
SNAPSHOT_VERSION = "homelabfs-retained9p-host-path-snapshot/1"  # host_snapshot.VERSION

# Phase probe: the runtime's constants, repeated so this leg runs alone on f3.
# test_rehearsal.py compares every one with its source.
GUEST_ADDRESS = "10.20.0.123"  # controller.TARGETS["guest"]
GUEST_ALIAS = "rocky"
ROCKY_HOST_KEY = "SHA256:UCoipW2LqGWOpaRnuShloHwgo0w2sHAUthKdvPt5KsA"  # controller.HOST_KEYS
PROBE_SHA256 = "a9854c20c36c68fa80d661afb91d7c3b94496718b396ce04776072bd5a8d84f8"  # observer_key.py
PHASE_PROBE_SECONDS = 10  # phaseProbeTimeout (probe_retry.go)
PHASE_KEEPALIVE = (5, 2)  # execProbe's ServerAliveInterval/ServerAliveCountMax (5 s x 2 since 825)
ROUNDS_DEFAULT, ROUNDS_MAX = 5, 50
PROBE_PASS = ("probe-refused", "observed")
# The last stderr line of a probe that ran in the guest and raised: what
# installed.py raises itself, or a missing/unreadable admission file on a
# stock kernel. Anything else (another traceback, sshd text) is unclassified.
PROBE_RAISED = re.compile(r"(ValueError|FileNotFoundError|PermissionError|OSError): ")

TOKEN_SHAPED = re.compile(r"[0-9A-Fa-f]{32,}")
SAFE_PATH = re.compile(r"/[A-Za-z0-9_./-]+\Z")
HASH = re.compile(r"[0-9a-f]{64}\Z")
STREAM_LIMIT = 256 << 10


class Refused(RuntimeError):
    pass


def require(ok, message):
    if not ok:
        raise Refused(message)


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def redact(text, limit=256):
    """Printable, token-free and bounded (controller.redact's rule)."""
    text = "".join(c if c.isprintable() else "?" for c in text)
    return TOKEN_SHAPED.sub("<redacted>", text)[:limit]


def canonical(value):
    return (json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False) + "\n").encode()


def safe_path(text, what):
    require(SAFE_PATH.match(text) is not None and os.path.normpath(text) == text and text != "/",
            what + " requires a canonical absolute safe ASCII path [A-Za-z0-9_./-]")
    return Path(text)


def read_pinned(path, expected, bound):
    """One bounded read of a regular file whose SHA256 must match."""
    require(HASH.fullmatch(expected or "") is not None, "pinned SHA256 hex required for " + str(path))
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_size <= bound, "bounded regular input required: " + str(path))
        raw = stream.read(bound + 1)
    require(len(raw) <= bound and digest(raw) == expected, "pinned input changed: " + str(path))
    return raw


def new_output(text):
    """A fresh 0700 run-owned directory; an existing path refuses (never reused)."""
    output = safe_path(text, "output")
    require(not os.path.lexists(output), "output exists; every rehearsal uses a fresh directory")
    output.mkdir(mode=0o700)
    return output


def write_new(path, raw, mode=0o600):
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, mode)
    with os.fdopen(fd, "wb") as stream:
        stream.write(raw)
        stream.flush()
        os.fsync(stream.fileno())


def verdict(leg, checks, details):
    failed = sorted(name for name, ok in checks.items() if not ok)
    return {"version": VERSION, "leg": leg, "verdict": "fail" if failed else "pass",
            "failed_checks": failed, "checks": checks, **details,
            "window_blocked": bool(failed), "execution_authorized": False,
            "acceptance": False, "publication": None}


def emit(leg, checks, details):
    """A check leg: the verdict JSON on stdout only; exit 0 only on pass."""
    value = verdict(leg, checks, details)
    print(json.dumps(value, sort_keys=True))
    return 1 if value["failed_checks"] else 0


def report(output, leg, checks, details):
    """rehearsal.json plus the same JSON on stdout; exit 0 only on pass."""
    value = verdict(leg, checks, details)
    write_new(output / "rehearsal.json", canonical(value))
    print(json.dumps(value, sort_keys=True))
    return 1 if value["failed_checks"] else 0


def json_file(path, bound=1 << 20):
    """A small JSON object from a saved file, or None (missing, unreadable, other)."""
    try:
        with open(path, "rb") as stream:
            raw = stream.read(bound + 1)
        value = json.loads(raw) if len(raw) <= bound else None
    except (OSError, ValueError):
        return None
    return value if isinstance(value, dict) else None


def text_file(path, bound=4096):
    try:
        with open(path, "rb") as stream:
            return stream.read(bound).decode("utf-8", "replace")
    except OSError:
        return None


# --------------------------------------------------------------------------
# dispatch leg (workstation)


def _sibling(name, filename):
    spec = importlib.util.spec_from_file_location(name, HERE / filename)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_FILL = []


def fill_module():
    """fill_plan.py, which brings bootstrap.py and the controller with it (loaded once)."""
    require(HERE is not None, "the dispatch leg runs from the tools tree, not from stdin")
    if not _FILL:
        _FILL.append(_sibling("retained9p_fill_plan", "fill_plan.py"))
    return _FILL[0]


def rehearsal_plan(fill, template):
    """The template with every Phase 8 placeholder set to an impossible value."""
    plan = json.loads(json.dumps(template))
    fill.put(plan, "installed_manifest_sha256", fill.MANIFEST, REHEARSAL_MANIFEST, "plan")
    requests = plan.get("requests")
    require(isinstance(requests, list) and requests, "template holds no requests")
    for number, request in enumerate(requests):
        where = "requests[{}]".format(number)
        fill.put(request, "boot_id", fill.BOOT, REHEARSAL_BOOT, where)
        fill.put(request, "provider_nonce", fill.NONCE, REHEARSAL_NONCE, where)
        fill.put(request, "manifest_sha256", fill.MANIFEST, REHEARSAL_MANIFEST, where)
        mounts = request.get("mounts") if isinstance(request, dict) else None
        require(isinstance(mounts, list) and len(mounts) == 2, where + " must hold two mounts")
        for index, mount in enumerate(mounts):
            fill.put(mount, "mount_id", fill.MOUNT_IDS[index], REHEARSAL_MOUNT_IDS[index],
                     "{}.mounts[{}]".format(where, index))
    require(not fill.placeholders(plan), "placeholder left in the rehearsal plan")
    return plan


def guest_events(path):
    """The guest's stdout events, kept in memory only; never printed.

    Returns (events, problem). A token-bearing event is a problem by itself:
    the rehearsal request can never reach a success path, so a token means
    the guest ran something else, and nobody should read the log.
    """
    raw = path.read_bytes() if path.exists() else b""
    events = []
    for line in raw.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            return events, "unparsed guest stdout line"
        if not isinstance(event, dict):
            return events, "unparsed guest stdout line"
        if any("token" in key for key in event):
            return events, "token-bearing guest event: stop, do not read stdout.log"
        events.append(event)
    return events, None


def summary(event):
    """Token-free fields of one guest event for the report."""
    kept = {key: event[key] for key in ("event", "error", "action", "syscall_success", "errno")
            if key in event and isinstance(event[key], (str, bool, int, type(None)))}
    if isinstance(event.get("detail"), str):
        kept["detail"] = redact(event["detail"], 160)
    return kept


def transport_record(controller, folder):
    path = folder / "transport.json"
    return controller.load(str(path)) if path.exists() else None


def run_leg(controller, argv, request, folder, seconds):
    """One controller dispatch; returns (error or None, transport.json or None)."""
    controller.mkdir_durable(folder)
    try:
        controller.bounded_child(argv, request, folder, seconds)
        error = None
    except BaseException as failure:  # Recorded, never retried.
        error = redact(type(failure).__name__ + ": " + str(failure), 512)
    return error, transport_record(controller, folder)


def guest_leg(controller, plan, inputs, probe_bytes, output):
    request = plan["requests"][0]
    folder = output / "dispatch"
    argv = controller.invocation(plan, inputs, probe_bytes)
    error, transport = run_leg(controller, argv, request, folder,
                               controller.dispatch_seconds(plan, request))
    events, problem = guest_events(folder / "stdout.log")
    failures = [e for e in events if e.get("event") == "failure"]
    terminals = [e for e in events if e.get("event") == "terminal"]
    transport = transport or {}
    checks = {
        "dispatch_no_local_error": error is None,
        "dispatch_transport_json": bool(transport),
        "dispatch_transport_exited": transport.get("outcome") == "exited",
        "dispatch_not_ssh_error": transport.get("returncode") not in (None, 255),
        "dispatch_guest_refused_exit_1": transport.get("returncode") == 1,
        "dispatch_guest_output_clean": problem is None,
        "dispatch_refused_at_boot_check": (len(failures) == 1 and failures[0].get("error") == "Refused" and
                                           failures[0].get("detail") == EXPECTED_REFUSAL),
        "dispatch_terminal_not_success": (len(terminals) == 1 and terminals[0].get("action") == "case" and
                                          terminals[0].get("syscall_success") is False and
                                          terminals[0].get("payload_retained") is False),
        "dispatch_keepalive_recorded": transport.get("keepalive") == {
            "interval_seconds": controller.KEEPALIVE_INTERVAL, "count_max": controller.KEEPALIVE_COUNT},
    }
    details = {"error": error, "problem": problem, "events": [summary(e) for e in events],
               "transport": transport}
    return checks, details


def hold_leg(controller, plan, inputs, output, seconds):
    folder = output / "hold"
    request = {"version": HOLD_VERSION, "seconds": seconds}
    argv = controller.invocation(plan, inputs, HOLD_SOURCE.encode())
    error, transport = run_leg(controller, argv, request, folder,
                               seconds + controller.DISPATCH_MARGIN)
    events, problem = guest_events(folder / "stdout.log")
    transport = transport or {}
    terminal = events[-1] if len(events) == 1 else {}
    slept = terminal.get("slept_seconds")
    checks = {
        "hold_no_local_error": error is None,
        "hold_transport_exited": transport.get("outcome") == "exited",
        "hold_exit_0": transport.get("returncode") == 0,
        "hold_terminal": (problem is None and terminal.get("event") == "terminal" and
                          terminal.get("version") == HOLD_VERSION),
        "hold_survived_silence": isinstance(slept, (int, float)) and slept >= seconds,
    }
    details = {"error": error, "problem": problem, "seconds": seconds, "slept_seconds": slept,
               "transport": transport}
    return checks, details


def hold_minimum(controller):
    """Two keepalive loss windows: a quiet session must outlive both."""
    return 2 * controller.KEEPALIVE_INTERVAL * (controller.KEEPALIVE_COUNT + 1)


def dispatch(args):
    fill = fill_module()
    controller = fill.controller
    template = fill.load_template(args.template, args.template_sha256)
    plan = rehearsal_plan(fill, template)
    minimum = hold_minimum(controller)
    require(minimum <= args.hold_seconds <= HOLD_SECONDS_MAX,
            "hold seconds %d..%d (two keepalive loss windows at least)" % (minimum, HOLD_SECONDS_MAX))
    # The controller's own checks: targets, pins, candidate, ssh and guest.py.
    inputs = controller.validate(plan)
    controller.check_output_path(args.output)
    controller.check_output_parent(Path(args.output))
    output = new_output(args.output)
    controller.persist(output / "plan.json", plan)
    staged = controller.stage_inputs(output, inputs)
    checks, details = {}, {"template_sha256": args.template_sha256,
                           "plan_sha256": controller.digest(controller.canonical(plan)),
                           "probe_sha256": plan["probe_sha256"], "ssh_sha256": plan["ssh"]["sha256"]}
    leg_checks, details["dispatch"] = guest_leg(controller, plan, staged, inputs["probe.py"], output)
    checks.update(leg_checks)
    leg_checks, details["hold"] = hold_leg(controller, plan, staged, output, args.hold_seconds)
    checks.update(leg_checks)
    return report(output, "dispatch", checks, details)


def lock_request(args):
    """The T8-form request for m1 of the template's run, rehearsal mount ID."""
    fill = fill_module()
    template = fill.load_template(args.template, args.template_sha256)
    mounts = template.get("requests", [{}])[0].get("mounts")
    require(isinstance(mounts, list) and len(mounts) == 2 and isinstance(mounts[1], dict),
            "template requests[0] must hold two mounts")
    value = {"protocol": LOCK_PROTOCOL, "run_id": template.get("run_id"), "mountpoint": mounts[1].get("path"),
             "tag": mounts[1].get("tag"), "mount_id": REHEARSAL_MOUNT_IDS[1], "budgets": dict(LOCK_BUDGETS)}
    require(all(isinstance(value[k], str) for k in ("run_id", "mountpoint", "tag")), "template m1 shape")
    write_new(safe_path(args.output, "output"), (json.dumps(value, sort_keys=True) + "\n").encode())
    return emit("lock-request", {"lock_request_written": True}, {"request": value})


def pod_request(args):
    """The preflight request: the fill's pod template, the Phase 3 manifest, rehearsal m0 ID.

    pod_fixture.py preflight never binds m0, so the ID only satisfies the
    request shape; the real T7 request is still written at Phase 8.
    """
    template = json.loads(read_pinned(args.template, args.template_sha256, 16384))
    require(isinstance(template, dict) and isinstance(template.get("m0"), dict), "pod template shape")
    require(template.get("rootfs_manifest_sha256") == "PHASE3_POD_MANIFEST_SHA256",
            "template must hold the manifest placeholder")
    require(template["m0"].get("mount_id") == "PHASE8_M0_MOUNT_ID", "template must hold the m0 placeholder")
    require(HASH.fullmatch(args.manifest_sha256) is not None, "manifest sha256 hex required")
    value = {**template, "rootfs_manifest_sha256": args.manifest_sha256,
             "m0": {**template["m0"], "mount_id": REHEARSAL_MOUNT_IDS[0]}}
    write_new(safe_path(args.output, "output"), (json.dumps(value, sort_keys=True) + "\n").encode())
    return emit("pod-request", {"pod_request_written": True}, {"request": value})


def lock_check(args):
    """The saved files of the T8-form line: claimed, rc=10, exactly T8's refusal."""
    prefix = args.prefix
    found = json_file(prefix + ".verdict") or {}
    checks = {
        "lock_claimed": os.path.isdir(prefix + ".claim"),
        "lock_status_10": text_file(prefix + ".status") == "10\n",
        "lock_check_rc_10": text_file(prefix + ".check") == "rc=10\n",
        "lock_verdict_fail": found.get("verdict") == "fail",
        "lock_error_is_the_t8_refusal": found.get("error") == LOCK_ERROR,
        "lock_all_checks_not_run": (found.get("checks_not_run") == LOCK_CHECKS and found.get("checks") == []
                                    and found.get("check_unfinished") is None),
        "lock_no_crash_or_close_error": found.get("crashes") == [] and found.get("close_errors") == [],
    }
    error = found.get("error")
    return emit("lock", checks, {"prefix": prefix, "error": redact(error) if isinstance(error, str) else error})


def hold_source(args):
    write_new(safe_path(args.output, "output"), HOLD_ARGV_SOURCE.encode())
    return emit("hold-source", {"hold_source_written": True}, {"sha256": digest(HOLD_ARGV_SOURCE.encode())})


def hold_check(args):
    """The saved stdout of the `rocky` hold: one terminal line after the full silence."""
    raw = text_file(args.file, 65536)
    lines = [line for line in (raw or "").splitlines() if line.strip()]
    try:
        event = json.loads(lines[0]) if len(lines) == 1 else {}
    except ValueError:
        event = {}
    event = event if isinstance(event, dict) else {}
    slept = event.get("slept_seconds")
    checks = {
        "hold_terminal": event.get("event") == "terminal" and event.get("version") == HOLD_VERSION,
        "hold_seconds_as_asked": event.get("seconds") == args.seconds,
        "hold_survived_silence": isinstance(slept, (int, float)) and slept >= args.seconds,
    }
    return emit("rocky-hold", checks, {"seconds": args.seconds, "slept_seconds": slept})


def snapshot_check(args):
    """host_snapshot.py --label rehearsal of a fresh, empty scratch directory on f3."""
    found = json_file(args.file) or {}
    target, listing = found.get("target") or {}, found.get("listing") or {}
    checks = {
        "snapshot_version": found.get("version") == SNAPSHOT_VERSION,
        "snapshot_label_rehearsal": found.get("label") == "rehearsal",
        "snapshot_path": found.get("path") == args.path,
        "snapshot_dir_not_a_mountpoint": target.get("type") == "dir" and found.get("mountpoint") is False,
        "snapshot_empty_scratch": listing == {"errno": None, "names": [], "truncated": False},
    }
    return emit("snapshot", checks, {"path": args.path})


# --------------------------------------------------------------------------
# phase-probe leg (f3, root; self-contained)


def key_fingerprint(encoded):
    try:
        blob = base64.b64decode(encoded, validate=True)
    except binascii.Error:
        raise Refused("pinned host key is not base64") from None
    require(len(blob) == 51 and blob.startswith(b"\0\0\0\x0bssh-ed25519\0\0\0\x20"),
            "pinned host key is not one ssh-ed25519 key")
    return "SHA256:" + base64.b64encode(hashlib.sha256(blob).digest()).decode().rstrip("=")


def check_rocky_pin(raw):
    """Exactly `rocky,10.20.0.123 ssh-ed25519 KEY` of the reviewed Rocky key."""
    try:
        lines = [line for line in raw.decode("ascii").splitlines() if line.strip() and not line.startswith("#")]
    except UnicodeDecodeError:
        raise Refused("pinned host key file must be ASCII") from None
    fields = lines[0].split(" ") if len(lines) == 1 else []
    require(len(fields) == 3 and fields[0] == GUEST_ALIAS + "," + GUEST_ADDRESS and fields[1] == "ssh-ed25519",
            "pin file must hold exactly one line: rocky,10.20.0.123 ssh-ed25519 KEY")
    require(key_fingerprint(fields[2]) == ROCKY_HOST_KEY, "pinned host key differs from reviewed rocky fingerprint")


def check_identity(path):
    """Owner and mode only; the key's bytes are never opened by this tool."""
    info = os.lstat(path)
    require(stat.S_ISREG(info.st_mode) and info.st_uid == os.geteuid() and not info.st_mode & 0o077,
            "identity must be a regular file of this user with mode 0600 or tighter")


def phase_argv(ssh, known_hosts, identity, source, phase):
    """execProbe's argv (guest_observer.go), with the pinned ssh as argv[0]."""
    return [str(ssh), "-F", "/dev/null", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes",
            "-oGlobalKnownHostsFile=/dev/null", "-oUserKnownHostsFile=" + str(known_hosts),
            "-oIdentitiesOnly=yes", "-oIdentityFile=" + str(identity), "-oConnectTimeout=5",
            "-oServerAliveInterval=%d" % PHASE_KEEPALIVE[0], "-oServerAliveCountMax=%d" % PHASE_KEEPALIVE[1],
            "-oClearAllForwardings=yes", "--", "root@" + GUEST_ADDRESS,
            "python3 -I -c '" + source.replace("'", "'\\''") + "'" + (" phase" if phase else "")]


def classify(code, stderr):
    """One probe round's outcome from its exit status and stderr."""
    lines = [line for line in stderr.splitlines() if line.strip()]
    if code is None:
        return "timeout"
    if code == 255:
        return "ssh-error"
    if "observer refused:" in stderr:
        return "observer-refused"
    if code == 0:
        return "observed"
    if (code == 1 and "Traceback (most recent call last)" in stderr and
            PROBE_RAISED.match(lines[-1]) is not None):
        return "probe-refused"
    return "unclassified"


def probe_round(argv, phase):
    started = time.monotonic()
    try:
        done = subprocess.run(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                              env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"}, timeout=PHASE_PROBE_SECONDS)
        code, stdout, stderr = done.returncode, done.stdout, done.stderr
    except subprocess.TimeoutExpired as expired:
        code, stdout, stderr = None, expired.stdout or b"", expired.stderr or b""
    seconds = round(time.monotonic() - started, 3)
    text = stderr[-4096:].decode("utf-8", "replace")
    lines = [line for line in text.splitlines() if line.strip()]
    outcome = classify(code, text)
    if outcome == "observed" and len(stdout) > STREAM_LIMIT:
        outcome = "unclassified"
    return {"phase": phase, "returncode": code, "seconds": seconds, "outcome": outcome,
            "stdout_bytes": len(stdout), "stderr_last_line": redact(lines[-1]) if lines else ""}


def phase_probe(args):
    ssh_raw = read_pinned(safe_path(args.ssh, "ssh"), args.ssh_sha256, 16 << 20)
    hosts_raw = read_pinned(safe_path(args.known_hosts, "known hosts"), args.known_hosts_sha256, 65536)
    check_rocky_pin(hosts_raw)
    require(args.probe_sha256 == PROBE_SHA256,
            "installed probe pin differs from observer_key.py's forced-command pin " + PROBE_SHA256)
    source = read_pinned(safe_path(args.probe, "probe"), args.probe_sha256, 65536).decode("utf-8")
    identity = safe_path(args.identity, "identity")
    check_identity(identity)
    require(1 <= args.rounds <= ROUNDS_MAX, "rounds 1..%d" % ROUNDS_MAX)
    output = new_output(args.output)
    inputs = output / "inputs"
    inputs.mkdir(mode=0o700)
    write_new(inputs / "ssh", ssh_raw, 0o500)
    write_new(inputs / "known_hosts", hosts_raw, 0o400)
    rounds = []
    for number in range(args.rounds):
        for phase in (False, True):
            record = probe_round(phase_argv(inputs / "ssh", inputs / "known_hosts", identity, source, phase), phase)
            record["round"] = number
            rounds.append(record)
    outcomes = sorted({item["outcome"] for item in rounds})
    checks = {
        "phase_probe_no_ssh_error": all(item["outcome"] != "ssh-error" for item in rounds),
        "phase_probe_no_observer_refusal": all(item["outcome"] != "observer-refused" for item in rounds),
        "phase_probe_no_timeout": all(item["outcome"] != "timeout" for item in rounds),
        "phase_probe_every_round_ran_the_probe": all(item["outcome"] in PROBE_PASS for item in rounds),
    }
    details = {"rounds": rounds, "outcomes": outcomes,
               "max_seconds": max(item["seconds"] for item in rounds),
               "ssh_sha256": args.ssh_sha256, "known_hosts_sha256": args.known_hosts_sha256,
               "probe_sha256": args.probe_sha256, "keepalive": list(PHASE_KEEPALIVE),
               "timeout_seconds": PHASE_PROBE_SECONDS}
    return report(output, "phase-probe", checks, details)


def arguments(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="action", required=True)
    leg = sub.add_parser("dispatch")
    leg.add_argument("--template", required=True)
    leg.add_argument("--template-sha256", required=True)
    leg.add_argument("--output", required=True)
    leg.add_argument("--hold-seconds", type=int, default=HOLD_SECONDS_DEFAULT)
    leg = sub.add_parser("phase-probe")
    leg.add_argument("--ssh", required=True)
    leg.add_argument("--ssh-sha256", required=True)
    leg.add_argument("--known-hosts", required=True)
    leg.add_argument("--known-hosts-sha256", required=True)
    leg.add_argument("--identity", required=True)
    leg.add_argument("--probe", required=True)
    leg.add_argument("--probe-sha256", required=True)
    leg.add_argument("--output", required=True)
    leg.add_argument("--rounds", type=int, default=ROUNDS_DEFAULT)
    leg = sub.add_parser("lock-request")
    leg.add_argument("--template", required=True)
    leg.add_argument("--template-sha256", required=True)
    leg.add_argument("--output", required=True)
    sub.add_parser("lock-check").add_argument("--prefix", required=True)
    leg = sub.add_parser("pod-request")
    leg.add_argument("--template", required=True)
    leg.add_argument("--template-sha256", required=True)
    leg.add_argument("--manifest-sha256", required=True)
    leg.add_argument("--output", required=True)
    sub.add_parser("hold-source").add_argument("--output", required=True)
    leg = sub.add_parser("hold-check")
    leg.add_argument("--file", required=True)
    leg.add_argument("--seconds", type=int, required=True)
    leg = sub.add_parser("snapshot-check")
    leg.add_argument("--file", required=True)
    leg.add_argument("--path", required=True)
    return parser.parse_args(argv)


ACTIONS = {"dispatch": dispatch, "phase-probe": phase_probe, "lock-request": lock_request,
           "lock-check": lock_check, "pod-request": pod_request, "hold-source": hold_source, "hold-check": hold_check,
           "snapshot-check": snapshot_check}


def main(argv=None):
    args = arguments(argv)
    return ACTIONS[args.action](args)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, Refused, RuntimeError) as failure:
        print("refuse: " + redact(str(failure), 512), file=sys.stderr)
        sys.exit(2)

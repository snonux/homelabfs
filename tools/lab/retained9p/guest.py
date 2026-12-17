#!/usr/bin/env python3
"""Real bounded guest syscalls. Success is not host durability/PTE acceptance.

One private controller request arrives on stdin; JSONL invocation/reply evidence
goes to stdout outside the tested filesystem. No mounting, lifecycle or cleanup
deletion is performed. Failed resources and exact errno remain for inspection.

A successful case RETAINS its payload: host source/journal correlation must be
captured against the still-present files before anything is removed. The case
writes a root-private retention record (token hash plus exact inventory) beside
the run mounts, outside the tested volume, and emits the one-shot release token
only to the controller's private stdout. A later, separately dispatched release
request must pass full re-admission and present that token, the unchanged
inventory digest and the host correlation digest; only then are the exact known
payload entries unlinked. Missing, changed or replayed releases refuse and
preserve the payload for inspection.

After the batch's cases are released (all five, or the five minus a deferral
the controller plan declares, z64), lifecycle step requests (zq3 T9-T11) run
one bounded, never-retried guest action each: the lost-reply mkdir CALL, its
re-read, the quiesce before RESTART and the after-host-loss I/O attempt. They
record each errno as an observation; only host correlation interprets them.

The d45 recall-timing diagnostic (h45, `mapped-dirty-16`) is a fourth request
kind with its own version and closed key set: full admission, then 16 dirty
pages of a 4 MiB mapped file and a 64 KiB cross-domain read-back. It is not a
case (not in CASES), retains nothing, emits no token and its terminal says
`action: "diagnostic"`, `acceptance: false` and `zq3: false`.
"""
import contextlib
import ctypes
import errno
import hashlib
import hmac
import json
import math
import mmap
import os
import re
import resource
import secrets
import select
import signal
import stat
import sys
import time

VERSION = "homelabfs-retained9p-syscalls/1"
# Run-owned local directory holding the m0/m1 mount points and retention records.
RUN_PARENT = "/var/tmp/hfs-zq3-"
TRUSTED_UID = 0  # Trusted guest root; local tests substitute their own UID.
RELEASE_VERSION = "homelabfs-retained9p-release/1"
RECORD_VERSION = "homelabfs-retained9p-retention/1"
REQUEST_FIELDS = {"version", "run_id", "boot_id", "provider_nonce", "manifest_sha256",
                  "mounts", "case", "seconds"}
# A release names the retained case and carries the one-shot token, the exact
# inventory digest it expects and the digest of the host correlation captured
# while the payload was still present.
RELEASE_FIELDS = REQUEST_FIELDS | {"token", "inventory_sha256", "correlation_sha256"}
# Lifecycle steps (zq3 T9-T11) run after every case of the controller's batch
# was released; the guest accepts each case on its own and never counts them,
# so a deferral (controller.py `deferred`, z64) needs no guest change. They
# carry the same boot/provider/manifest/mount identity, name a step instead of
# a case and only record what the guest kernel returned: a step never decides
# a gate; the host correlator compares it with lifecycle OBSERVE evidence.
STEP_VERSION = "homelabfs-retained9p-lifecycle-step/1"
STEP_FIELDS = (REQUEST_FIELDS - {"case"}) | {"step"}
STEPS = ("lost-reply-call", "lost-reply-reread", "quiesce", "after-loss")
# Guest-wide cache drop used by the quiesce step: 3 frees page cache (view
# leases/recall releases) plus unused dentries/inodes (lookup FORGET).
DROP_CACHES = "/proc/sys/vm/drop_caches"
QUIESCE_SETTLE = 2  # Seconds for the guest's asynchronous release/retire work.
LISTING_LIMIT = 1024  # Bounded root listing per domain in the re-read step.
# The domain each step needs mounted. T9 arms and probes m0, which the guest
# kernel then blocks (EHOSTDOWN) after the dropped reply; T11 therefore probes
# the still-unblocked m1 after host loss, or its refusals would be local and
# prove nothing about the host. T8 (unmount of m1) runs after T11.
STEP_DOMAIN = {"lost-reply-call": 0, "lost-reply-reread": 0, "quiesce": 0, "after-loss": 1}
# h45 (docs/lab/D45-recall-timing-plan.md, "The harness change"): the d45
# recall-timing diagnostic is its own request kind with its own version and a
# closed key set, so it can never be read as T5 or as a zq3 case. It runs full
# admission like a case, but never retains, releases or emits a token: the
# file it dirties stays in place for inspection (the volume is disposable).
# Its names live in DIAGNOSTICS, a dict separate from CASES (below).
DIAGNOSTIC_VERSION = "homelabfs-retained9p-diagnostic/1"
DIAGNOSTIC_FIELDS = (REQUEST_FIELDS - {"case"}) | {"diagnostic"}
DIAG_PAGES = 16  # Pages mapped-dirty-16 dirties: four batches of Reservations 4.
DIAG_READBACK = 65536  # One cross-domain pread of the dirtied pages (16 x 4 KiB).
# bl4 (s64): every request kind may carry `"fd_attr": true`, never another
# value. controller.py adds it only for a candidate whose guest kernel, lib9p
# exporter and daemon carry s64 (controller.FD_ATTR), and bootstrap.py then
# mounted with `hfs_fdattr`. Absent, the request keeps its exact pre-bl4 shape
# and both mounts must NOT show the option; present, both must show it.
FD_ATTR = "fd_attr"
# Options every admitted controlled mount shows (mount or super options).
MOUNT_OPTIONS = frozenset({"rw", "cache=mmap", "version=9P2000.L.hfs1.4", "msize=65536"})
HEX64 = re.compile(r"[0-9a-f]{64}\Z")
# Deadlines (be4, zq3-r14 R14-1). One hfs syscall can wait about 90-120 s
# (docs/Test-automation.md: view wait, lease exchange, allocation wait and
# request window, 30 s each), and each recall a root OPEN waits behind costs
# seconds of host observation, so the old 10 s admission alarm turned a slow
# but correct admission into a Deadline. The alarms only catch hangs:
# - ADMISSION_SECONDS, armed at process start, bounds reading the request and
#   admission: one worst-case syscall plus margin.
# - A request's `seconds` is its whole deadline, also counted from process
#   start (limit re-arms the alarm with what is left after admission). It
#   exceeds the admission alarm by at least SECONDS_AFTER_ADMISSION; after a
#   worst-case admission those 30 s cannot fit another slow syscall, they only
#   catch a body that hangs.
# - controller.py mirrors these bounds and bounds each SSH dispatch at
#   `seconds` + 15 s, so admission alarm < request deadline < dispatch bound.
#   That orders when the alarm FIRES, not when the guest finishes: a blocked
#   hfs syscall returns only when it returns (up to about 120 s later), and
#   only then does the Deadline end the request.
ADMISSION_SECONDS = 150
SECONDS_AFTER_ADMISSION = 30
REQUEST_SECONDS_MIN = ADMISSION_SECONDS + SECONDS_AFTER_ADMISSION  # 180
REQUEST_SECONDS_MAX = 240
# s45: the T5-only deadline. T5 mapped-pressure dirties 1024 pages in at least
# 256 recall rounds and never fit 240 s (T5-lab-timing.md; budget and stop
# rules in docs/lab/T5-deadline.md). Only a T5 CASE request may carry up to
# T5_REQUEST_SECONDS_MAX; every other case, every release (T5's included: the
# controller sends it at most REQUEST_SECONDS_MAX), every lifecycle step and
# the d45 diagnostic keep REQUEST_SECONDS_MAX. The value fits a T5-only run's
# slot under the 3600 s guard and the 300 s Phase 11 reserve, with 273 s left
# for a slow start; a request above it refuses (fail closed). The admission
# alarm and the child alarms are unchanged.
T5_CASE = "mapped-pressure"
T5_REQUEST_SECONDS_MAX = 2400
# A credential/namespace child (Probe.child) runs hfs syscalls (access, create,
# unlink) as another UID, so its own alarm is one worst-case syscall plus
# margin too, never the old 8 s. It is capped by what is left of the request
# deadline minus CHILD_RESERVE (the parent's reply wait, reap and terminal), so
# child alarm < parent reply wait (child + 1 s) < request deadline < dispatch.
CHILD_SECONDS = ADMISSION_SECONDS
CHILD_RESERVE = 5
RECORD_LIMIT = 65536
REQUEST_LIMIT = 16384
REPLY_LIMIT = 65536
PAYLOAD = 4 << 20
DENIED = {errno.EACCES, errno.EPERM, errno.EOPNOTSUPP}
# R34-1 (task 225): token-free fields a failed release adds to main's failure
# event: the syscall, its path role (payload, leaf, record or run-directory;
# never a name or token), whether the retention record was already consumed
# and the payload's list position. A release never retries: an EAGAIN (or any
# errno) ends it at once, as a finding, never hidden by a retry.
RELEASE_TAGS = ("syscall", "role", "record_consumed", "payload_index")
# Exact entries each successful case leaves; directories are removed after files.
PAYLOAD_FILES = {
    "credentials": ["setgid/created", "group", "group-tail", "sticky/owned"],
    "sync": ["ordinary", "sync", "dsync", "mapped"],
    "namespace": ["namespace"],
    "mapped-pressure": ["full"],
    "metadata": ["renamed", "linked"],
}
PAYLOAD_DIRS = {"credentials": ["setgid", "sticky"]}
# bl4: extra entries a case leaves on an fd_attr request (metadata_peer_rename).
FD_ATTR_PAYLOAD_FILES = {"metadata": ["peer-renamed"]}


class Refused(RuntimeError):
    """Admission or a required assertion refused."""


class Deadline(Exception):
    """The SIGALRM case/step deadline expired.

    Deliberately not an OSError (unlike TimeoutError): code that records a
    syscall's errno as an observation must never turn an interrupted, hung
    operation into a refusal with an invented errno. A deadline always ends the
    request as failed, so the controller keeps it uncertain.
    """


def deadline(*_):
    raise Deadline("case/step deadline")


# hfs syscalls wait uninterruptibly, so an expired SIGALRM stays pending and
# its Python handler raises Deadline as soon as os.open returns, before
# `fd = os.open(...)` even stores the result. zq3-r10 leaked T1's root fd that
# way; it closed only at process exit, where the guest kernel then blocked the
# session. Every descriptor this probe opens therefore goes through
# open_registered/owned: SIGALRM is blocked across the open and the handoff to
# the owner, and the pending alarm fires only once the cleanup path owns the fd.
# Deliberately unmasked: os.scandir (its fd is closed by the iterator's own
# refcounted cleanup), mmap's internal dup (closed with the mmap object) and
# os.pipe2 in Probe.child (a local pipe, never an hfs descriptor).
ALARM = {signal.SIGALRM}


def block_alarm():
    """Block SIGALRM and return the previous mask.

    If the alarm arrived just before the block, the C handler has already
    flagged it and pthread_sigmask raises Deadline after blocking; the mask
    would then stay blocked with no previous value to restore. Unblock and
    re-raise instead. The probe never nests this mask, so SIGALRM was
    unblocked before the call.
    """
    try:
        return signal.pthread_sigmask(signal.SIG_BLOCK, ALARM)
    except Deadline:
        signal.pthread_sigmask(signal.SIG_UNBLOCK, ALARM)
        raise


def open_registered(register, path, flags, mode=0o777, *, dir_fd=None):
    """os.open plus register(fd) as one step with respect to SIGALRM.

    register must not fail (list.append). A Deadline pending since the open
    is raised when the mask is restored, with the fd already registered, so
    the caller's except/finally closes it. An OSError from the open passes
    through unchanged unless a pending Deadline replaces it on unmask.
    """
    previous = block_alarm()
    try:
        fd = os.open(path, flags, mode, dir_fd=dir_fd)
        register(fd)
    finally:
        signal.pthread_sigmask(signal.SIG_SETMASK, previous)
    return fd


@contextlib.contextmanager
def owned(path, flags, mode=0o777, *, dir_fd=None, record=None):
    """A descriptor that is closed on every exit, including a Deadline.

    The fd is registered in the local list inside the try, under the SIGALRM
    mask, so no alarm can land between the open and the finally that closes it.
    record, if given, runs the open as record(opening), e.g. through Probe.call
    (see Probe.owned), so a refused or interrupted open names itself; the fd is
    still registered before any Deadline leaves the open.
    """
    fds = []

    def opening():
        return open_registered(fds.append, path, flags, mode, dir_fd=dir_fd)

    try:
        if record is None:
            opening()
        else:
            record(opening)
        yield fds[0]
    finally:
        for fd in fds:
            os.close(fd)


def unique(pairs):
    value = {}
    for key, child in pairs:
        if key in value:
            raise Refused("duplicate JSON key")
        value[key] = child
    return value


def read(path, limit):
    with open(path, "rb") as stream:
        value = stream.read(limit + 1)
    if len(value) > limit:
        raise Refused("read bound: " + path)
    return value


def emit(kind, **fields):
    raw = json.dumps({"version": VERSION, "event": kind,
                      "monotonic_ns": time.monotonic_ns(), **fields},
                     sort_keys=True, separators=(",", ":"))
    if len(raw.encode()) > REPLY_LIMIT:
        raise Refused("reply bound")
    print(raw, flush=True)


def decode_mount(value):
    return re.sub(r"\\([0-7]{3})", lambda m: chr(int(m[1], 8)), value)


def fd_mount(fd):
    for line in read("/proc/self/fdinfo/" + str(fd), 4096).decode().splitlines():
        if line.startswith("mnt_id:"):
            return int(line.split()[1])
    raise Refused("descriptor mount identity unavailable")


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":")).encode()


def request_kind(request):
    """Closed request shapes: a syscall case, its payload release, a lifecycle
    step or the d45 diagnostic (h45).

    Each may also carry `"fd_attr": true` (bl4, see FD_ATTR); any other
    fd_attr value refuses. A diagnostic needs DIAGNOSTIC_VERSION and exactly
    DIAGNOSTIC_FIELDS: `diagnostic` beside `case` or `step`, or a case, release
    or step version carrying `diagnostic`, matches no shape and refuses.
    """
    if not isinstance(request, dict) or request.get(FD_ATTR, True) is not True:
        raise Refused("request shape/version")
    keys = set(request) - {FD_ATTR}
    if request.get("version") == VERSION and keys == REQUEST_FIELDS:
        return "case"
    if request.get("version") == RELEASE_VERSION and keys == RELEASE_FIELDS:
        for name in ["token", "inventory_sha256", "correlation_sha256"]:
            if not isinstance(request[name], str) or not HEX64.fullmatch(request[name]):
                raise Refused("release token/digest shape")
        return "release"
    if request.get("version") == STEP_VERSION and keys == STEP_FIELDS:
        return "step"
    if request.get("version") == DIAGNOSTIC_VERSION and keys == DIAGNOSTIC_FIELDS:
        return "diagnostic"
    raise Refused("request shape/version")


def fd_attr(request):
    """Whether a shape-checked request expects hfs_fdattr mounts (bl4)."""
    return request.get(FD_ATTR) is True


def payload_files(request):
    """The exact files a case leaves: PAYLOAD_FILES plus, on an fd_attr
    request, FD_ATTR_PAYLOAD_FILES (bl4). A release carries the case's
    fd_attr too (controller.py copies the case request), so it unlinks the
    same list the case retained."""
    case = request["case"]
    extra = FD_ATTR_PAYLOAD_FILES.get(case, []) if fd_attr(request) else []
    return PAYLOAD_FILES[case] + extra


def payload_entries(request):
    """The one payload_index order (e25, PM6): payload_files, then the
    case's PAYLOAD_DIRS. The release unlinks and rmdirs in this order (a
    directory empties first) and the inventory stats in it, so an index
    names the same entry in either step."""
    return payload_files(request) + PAYLOAD_DIRS.get(request["case"], [])


def is_release(request):
    return request_kind(request) == "release"


def match_mount(lines, path):
    """Return the single mountinfo tuple for path; absence/duplicates refuse."""
    found = find_mount(lines, path)
    if found is None:
        raise Refused("exact mountpoint not present once")
    return found


def find_mount(lines, path):
    """The mountinfo tuple for path, None when absent; duplicates refuse."""
    matches = []
    for line in lines:
        left, right = line.split(" - ", 1)
        fields, fs = left.split(), right.split()
        if decode_mount(fields[4]) == path:
            # Super options stay a list: their order is checked (fd_attr_shown).
            matches.append((int(fields[0]), fs[0], decode_mount(fs[1]),
                            set(fields[5].split(",")), fs[2].split(",")))
    if len(matches) > 1:
        raise Refused("exact mountpoint not present once")
    return matches[0] if matches else None


def admit(request, roots):
    """Full admission for every case, release or diagnostic request; no reduced path.

    The two root fds are appended to the caller's roots list as they open, so
    the caller owns and closes them on every path; returning a fresh list
    would leave a window where a Deadline lands before the caller stores it.
    """
    if request_kind(request) == "step":
        raise Refused("lifecycle steps use step admission")
    admit_identity(request)
    open_domains(request, roots)


def request_seconds_max(request):
    """The largest whole deadline this request may carry (s45).

    T5_REQUEST_SECONDS_MAX only for a T5 mapped-pressure case request (its
    release is a release request and keeps REQUEST_SECONDS_MAX); every other
    shape, including one that matches no shape, gets REQUEST_SECONDS_MAX.
    """
    try:
        kind = request_kind(request)
    except Refused:
        return REQUEST_SECONDS_MAX
    if kind == "case" and request.get("case") == T5_CASE:
        return T5_REQUEST_SECONDS_MAX
    return REQUEST_SECONDS_MAX


def admit_identity(request):
    """Bounds plus actual boot, installed manifest, SELinux and provider inventory."""
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,23}", request["run_id"]):
        raise Refused("run ID bound")
    if (type(request["seconds"]) is not int or
            not REQUEST_SECONDS_MIN <= request["seconds"] <= request_seconds_max(request)):
        raise Refused("case deadline bound")
    if "step" in request:
        known = request.get("step") in STEPS
    elif "diagnostic" in request:
        known = request.get("diagnostic") in DIAGNOSTICS
    else:
        known = request.get("case") in CASES
    if not known or len(request["mounts"]) != 2:
        raise Refused("case/two-domain inventory")
    if os.geteuid() != 0 or sys.platform != "linux":
        raise Refused("trusted Linux guest root required")
    if read("/proc/sys/kernel/random/boot_id", 64).decode().strip() != request["boot_id"]:
        raise Refused("guest boot changed")
    manifest = read("/etc/homelabfs/installed-admission-v1.json", 65536)
    if hashlib.sha256(manifest).hexdigest() != request["manifest_sha256"]:
        raise Refused("installed manifest changed")
    if read("/sys/fs/selinux/enforce", 2).strip() != b"1":
        raise Refused("SELinux enforcing required")
    observed = json.loads(read("/sys/kernel/homelabfs/admission_v1", 131072),
                          object_pairs_hook=unique)
    if (observed["boot_id"] != request["boot_id"] or
            observed["provider_nonce"] != request["provider_nonce"]):
        raise Refused("provider incarnation changed")
    scopes = observed["domains"]
    if sorted(row["session"] for row in scopes) != sorted(row["session"] for row in request["mounts"]):
        raise Refused("complete admitted domain inventory changed")
    admission_step("identity-checked")


def admission_step(stage, **fields):
    """Progress marker emitted as each admission stage begins or completes.

    A stage that waits (an hfs open or fstat can park behind recalls for
    seconds) shows in stdout.log as the gap between its marker's monotonic_ns
    and the next event. Evidence only: controller and correlator ignore it.
    identity-checked comes from admit_identity, so lifecycle step output
    (admit_step) carries it too, before admitted-step.
    """
    emit("admission-step", stage=stage, **fields)


def open_domains(request, fds):
    """Open both exact controlled 9p mounts as independent retained root fds.

    fds is the caller's (main's) roots list and starts empty; every fd is
    registered in it under the SIGALRM mask, and main's finally closes it after
    cancelling the alarm, whether admission succeeds, refuses or times out.
    """
    lines = read("/proc/self/mountinfo", 1 << 20).decode().splitlines()
    checked(not fds, "admission starts without root fds")
    devices, ids = [], []
    for row in request["mounts"]:
        index = len(fds)
        check_row(request, row, index)
        path = row["path"]
        if os.path.realpath(path) != path:
            raise Refused("private canonical run mount path required")
        mount_id = check_tuple(row, match_mount(lines, path), fd_attr(request))
        admission_step("open-root", domain=index, path=path)
        # Registered in fds under the SIGALRM mask: a deadline that expired
        # during the open is raised only once main's roots list owns the fd.
        fd = open_registered(fds.append, path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        if fd_mount(fd) != mount_id:
            raise Refused("opened descriptor differs from admitted mount")
        admission_step("stat-root", domain=index, path=path)
        devices.append(os.fstat(fd).st_dev)
        ids.append(mount_id)
        admission_step("root-admitted", domain=index, path=path)
    if len(set(ids)) != 2 or len(set(devices)) != 2:
        raise Refused("two independent kernel mount/cache domains required")
    emit("admitted", boot_id=request["boot_id"],
         provider_nonce=request["provider_nonce"], mounts=request["mounts"],
         devices=devices, user_namespace=os.readlink("/proc/self/ns/user"),
         publication=None, acceptance=False)


def check_row(request, row, index):
    """Closed mount row naming the exact run mount point mINDEX."""
    if not isinstance(row, dict) or set(row) != {"path", "tag", "mount_id", "session"}:
        raise Refused("mount row shape")
    path = row["path"]
    if path != RUN_PARENT + request["run_id"] + "/m" + str(index) or os.path.normpath(path) != path:
        raise Refused("private canonical run mount path required")


def check_tuple(row, found, expect_fd_attr):
    """The admitted controlled 9p tuple: mount ID, type, tag and exact options.

    bl4: hfs_fdattr must be shown exactly when the request expects it, so a
    plan for an s64 candidate never runs on a mount without the option, and
    a pre-s64 plan never runs on a mount with it.
    """
    mount_id, kind, tag, options, super_options = found
    if (mount_id != row["mount_id"] or kind != "9p" or tag != row["tag"] or
            not MOUNT_OPTIONS <= options | set(super_options) or
            fd_attr_shown(super_options) is not expect_fd_attr):
        raise Refused("exact controlled mount tuple differs")
    return mount_id


def fd_attr_shown(super_options):
    """True for one hfs_fdattr directly after cache=mmap, False for none.

    hfs_show_options (patch 0003, s64) prints ",cache=mmap,hfs_fdattr" while
    the option is in effect; a minor-0/1 session that turned it off prints
    no hfs_fdattr. A repeated or misplaced one is not that output: None,
    which matches no expectation.
    """
    count = super_options.count("hfs_fdattr")
    if not count:
        return False
    index = super_options.index("hfs_fdattr")
    return True if count == 1 and index and super_options[index - 1] == "cache=mmap" else None


def admit_step(request):
    """Lifecycle step admission: full identity, mount tuples from mountinfo only.

    No descriptor is opened and no path inside a tested domain is resolved: the
    lost-reply CALL must be the step's only domain I/O and after host loss even
    resolving a mount root is the I/O under test. The step's own domain
    (STEP_DOMAIN) must still be the exact admitted mount; the other one may be
    absent (recorded, not refused). A different filesystem on either refuses.
    """
    if request_kind(request) != "step":
        raise Refused("step admission requires a lifecycle step request")
    admit_identity(request)
    parent = RUN_PARENT + request["run_id"]
    if os.path.realpath(parent) != parent:
        raise Refused("private canonical run directory required")
    lines = read("/proc/self/mountinfo", 1 << 20).decode().splitlines()
    mounts = []
    for index, row in enumerate(request["mounts"]):
        check_row(request, row, index)
        found = find_mount(lines, row["path"])
        if found is None and index == STEP_DOMAIN[request["step"]]:
            raise Refused("exact mountpoint not present once")
        mounts.append({"index": index, "path": row["path"], "present": found is not None,
                       "mount_id": check_tuple(row, found, fd_attr(request)) if found else None})
    emit("admitted-step", step=request["step"], boot_id=request["boot_id"],
         provider_nonce=request["provider_nonce"], mounts=mounts,
         publication=None, acceptance=False)
    return mounts


def checked(condition, message):
    if not condition:
        raise Refused(message)


class Probe:
    def __init__(self, request, roots, ends=None):
        """ends: monotonic end of the request deadline (limit's return value);
        local tests that build a Probe directly get now + the request seconds."""
        self.request, self.roots = request, roots
        self.ends = ends if ends is not None else time.monotonic() + request["seconds"]
        self.sequence = 0
        self.writes = 0
        self.children = set()

    def call(self, operation, function, **args):
        self.sequence += 1
        checked(self.sequence <= 256, "operation budget")
        emit("invoke", sequence=self.sequence, operation=operation, args=args)
        try:
            value = function()
        except OSError as failure:
            emit("reply", sequence=self.sequence, operation=operation,
                 errno=failure.errno, result=None)
            raise
        except Deadline:
            # Distinct from any errno: the operation was interrupted, not refused.
            emit("reply", sequence=self.sequence, operation=operation,
                 errno=None, timeout=True, result=None)
            raise
        emit("reply", sequence=self.sequence, operation=operation, errno=0,
             result=value if isinstance(value, (int, str, dict, list)) else None)
        return value

    def write(self, fd, data, offset=0):
        self.writes += len(data)
        checked(self.writes <= 12 << 20, "cumulative issued write budget")
        return self.call("pwrite", lambda: os.pwrite(fd, data, offset),
                         bytes=len(data), sha256=hashlib.sha256(data).hexdigest(), offset=offset)

    def owned(self, operation, path, flags, mode=0o777, *, dir_fd=None, **args):
        """owned() whose open is one recorded call (invoke/reply events).

        Only for the parent's hfs opens: a forked child's action must not call
        it, since the child would emit events and spend a copied sequence.
        """
        return owned(path, flags, mode, dir_fd=dir_fd,
                     record=lambda opening: self.call(operation, opening, name=path, **args))

    def leaf_name(self):
        if "diagnostic" in self.request:
            # h45: never a case leaf (those are zq3-RUN-CASE).
            return "diagnostic-" + self.request["diagnostic"]
        return "zq3-" + self.request["run_id"] + "-" + self.request["case"]

    def open_leaf(self):
        """Context manager owning the case leaf's directory fd (see owned).

        The open is a recorded call, so a refused leaf open names itself."""
        return self.owned("open-leaf", self.leaf_name(),
                          os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=self.roots[0])

    @contextlib.contextmanager
    def directory(self):
        """Create the case leaf exclusively and yield (owned leaf fd, leaf name)."""
        leaf = self.leaf_name()
        self.call("mkdir-exclusive", lambda: os.mkdir(leaf, 0o777, dir_fd=self.roots[0]), name=leaf)
        with self.open_leaf() as fd:
            yield fd, leaf

    def child_seconds(self):
        """The child's alarm: CHILD_SECONDS, capped by the request's time left.

        The cap only bites after a slow admission or slow earlier children; the
        parent's own request alarm would end the case at that point anyway, so
        the child must end (or be left uncertain) first. No time left raises
        Deadline before any fork: the request ran out, nothing was refused.
        """
        left = math.floor(self.ends - time.monotonic()) - CHILD_RESERVE
        if left < 1:
            raise Deadline("request deadline leaves no time for a child")
        return min(CHILD_SECONDS, left)

    def child(self, action, uid=None, gid=None, groups=None):
        """Run action in a forked child, optionally as uid/gid/groups.

        The child arms its own alarm (child_seconds); the parent waits one
        second past it (child_reply). A child that has not exited stays in
        self.children and is reported as uncertain, never killed.
        """
        seconds = self.child_seconds()
        # Unmasked on purpose: a local pipe, not an hfs fd (see ALARM).
        receive, send = os.pipe2(os.O_CLOEXEC)
        pid = os.fork()
        if pid == 0:
            os.close(receive)
            child_body(send, seconds, action, uid, gid, groups)
        os.close(send)
        self.children.add(pid)
        try:
            raw, status = child_reply(pid, receive, seconds)
        finally:
            os.close(receive)
        self.children.remove(pid)
        result = json.loads(raw, object_pairs_hook=unique)
        emit("child", pid=pid, status=status, observed=result)
        return result, status


# 9n4 (zq3-r23 R23-1): the hfs syscall a child action is in. Child actions
# stay plain syscalls (see the note above create_owned_file) but name each
# step with child_step, so a failure's reply carries "syscall" (null when the
# action failed before naming one, or names none). r23's 1024-group child
# reported only `[Errno 28] ... 'group-tail'`.
CHILD_SYSCALL = [None]


def child_step(name):
    """Child action: the next hfs syscall is name."""
    CHILD_SYSCALL[0] = name


def child_cause(observed):
    """Suffix for a parent refusal: the failed child's syscall and errno."""
    if "error" not in observed:
        return ""
    return f" (child {observed.get('syscall')} errno {observed.get('errno')})"


def child_body(send, seconds, action, uid, gid, groups):
    """Forked child: switch IDs, run action, write one JSON reply; never returns.

    A failure's reply names the child's last child_step as "syscall".
    """
    CHILD_SYSCALL[0] = None
    try:
        signal.alarm(seconds)
        if groups is not None:
            os.setgroups(groups)
            os.setgid(gid)
            os.setuid(uid)
        result = {"uid": os.getuid(), "gid": os.getgid(),
                  "groups": os.getgroups(), "result": action()}
        raw = json.dumps(result).encode()
        checked(len(raw) < 16384, "child reply size")
        os.write(send, raw)
        os._exit(0)
    except BaseException as failure:
        raw = json.dumps({"error": type(failure).__name__,
                          "errno": getattr(failure, "errno", None),
                          "syscall": CHILD_SYSCALL[0],
                          "detail": str(failure)[:256]}).encode()
        os.write(send, raw)
        os._exit(1)


def child_reply(pid, receive, seconds):
    """Parent side: read the child's bounded reply, then reap it; (raw, status).

    The wait ends one second past the child's alarm, so a child whose syscall
    returned at its deadline still reports its Deadline here. A child that has
    not exited raises Refused and the caller keeps it as uncertain.
    """
    chunks, total = [], 0
    deadline = time.monotonic() + seconds + 1
    while True:
        remaining = deadline - time.monotonic()
        checked(remaining > 0 and select.select([receive], [], [], remaining)[0],
                "child reply timeout")
        chunk = os.read(receive, 16384)
        if not chunk:
            break
        total += len(chunk)
        checked(total <= 16384, "child reply bound")
        chunks.append(chunk)
    reaped, status = os.waitpid(pid, os.WNOHANG)
    if reaped == 0:
        # A complete reply precedes normal exit by a bounded instant.
        deadline = time.monotonic() + 0.5
        while reaped == 0 and time.monotonic() < deadline:
            time.sleep(0.01)
            reaped, status = os.waitpid(pid, os.WNOHANG)
    checked(reaped == pid, "child has not exited; preserve for inspection")
    return b"".join(chunks), status


class Retention:
    """Retain a successful payload until an authenticated post-correlation release.

    The record lives in the root-private local run directory that holds both
    mount points, never inside a tested domain, so it consumes no canary bytes
    and cannot be altered through the 9p path under test. Only the token's hash
    is stored; the token itself reaches the controller through private stdout.
    """

    def __init__(self, probe):
        self.probe = probe
        self.request = probe.request

    def record_name(self, prefix="release-"):
        return prefix + self.request["case"] + ".json"

    @contextlib.contextmanager
    def run_directory(self):
        """Yield the owned, checked root-private local run directory fd."""
        path = RUN_PARENT + self.request["run_id"]
        with owned(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW) as fd:
            info = os.fstat(fd)
            domains = {os.fstat(root).st_dev for root in self.probe.roots}
            # Owner-only: no group/other bits, so no other account can even
            # list or traverse to the retention records.
            checked(info.st_uid == TRUSTED_UID and not info.st_mode & 0o077 and
                    info.st_dev not in domains, "root-private local run directory required")
            yield fd

    def inventory(self, fd, step=None):
        """Exact payload identity: names, types, inode, owner, mode, size, links.

        R34-1 (r35 pre-mortem PM-1): on a release, step(syscall, role, index)
        names each syscall before it runs and each is a recorded Probe.call
        (invoke/reply), so a failed stat is told apart from a failed unlink
        without stdout.log. retain() passes no step and keeps plain calls."""
        call = (lambda operation, function, **args: function()) if step is None else self.probe.call
        step = step or (lambda *named: None)
        entries = []
        for index, name in enumerate(payload_entries(self.request)):
            step("stat", "payload", index)
            seen = call("stat-retained-payload",
                        lambda n=name: os.stat(n, dir_fd=fd, follow_symlinks=False), name=name)
            regular = stat.S_ISREG(seen.st_mode)
            checked(regular or stat.S_ISDIR(seen.st_mode), "payload entry type")
            entries.append({"name": name, "type": "file" if regular else "dir",
                            "ino": seen.st_ino, "uid": seen.st_uid, "gid": seen.st_gid,
                            "mode": stat.S_IMODE(seen.st_mode),
                            "size": seen.st_size if regular else None,
                            "nlink": seen.st_nlink if regular else None})
        step("fstat", "leaf", None)
        leaf_ino = call("fstat-retained-leaf", lambda: os.fstat(fd)).st_ino
        step("listdir", "leaf", None)
        listing = call("listdir-retained-leaf", lambda: os.listdir(fd))
        return {"leaf": self.probe.leaf_name(), "leaf_ino": leaf_ino,
                "listing": sorted(listing), "entries": entries}

    def current_inventory(self, step=None):
        if step:
            step("open", "leaf", None)
        with self.probe.open_leaf() as fd:
            return self.inventory(fd, step)

    def write_record(self, record):
        with self.run_directory() as run:
            with owned(self.record_name(), os.O_CREAT | os.O_EXCL | os.O_WRONLY |
                       os.O_NOFOLLOW | os.O_CLOEXEC, 0o600, dir_fd=run) as out:
                raw = canonical(record)
                checked(os.write(out, raw) == len(raw), "short retention record write")
                os.fsync(out)
            os.fsync(run)

    def retain(self):
        """Keep the payload for host correlation; persist only the token hash."""
        inventory = self.current_inventory()
        expected = sorted({name.split("/", 1)[0] for name in payload_files(self.request)})
        checked(inventory["listing"] == expected, "unexpected payload entries")
        token = secrets.token_hex(32)
        inventory_sha256 = hashlib.sha256(canonical(inventory)).hexdigest()
        self.write_record({
            "version": RECORD_VERSION, "run_id": self.request["run_id"],
            "case": self.request["case"], "boot_id": self.request["boot_id"],
            "provider_nonce": self.request["provider_nonce"], "inventory": inventory,
            "inventory_sha256": inventory_sha256,
            "token_sha256": hashlib.sha256(token.encode()).hexdigest()})
        # The token leaves only through the controller's private stdout log.
        emit("payload-retained", leaf=inventory["leaf"], inventory=inventory,
             inventory_sha256=inventory_sha256, release_token=token,
             required_host_correlation=True)

    def read_record(self, run):
        with owned(self.record_name(), os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC,
                   dir_fd=run) as fd:
            info = os.fstat(fd)
            checked(stat.S_ISREG(info.st_mode) and info.st_uid == TRUSTED_UID and
                    not info.st_mode & 0o077 and info.st_size <= RECORD_LIMIT,
                    "root-private bounded retention record required")
            raw = os.read(fd, RECORD_LIMIT + 1)
        checked(len(raw) <= RECORD_LIMIT, "retention record bound")
        return json.loads(raw, object_pairs_hook=unique)

    def authenticate(self, record, step=lambda *named: None):
        request = self.request
        step("authenticate", "record", None)
        checked(record.get("version") == RECORD_VERSION and
                all(record.get(key) == request[key] for key in
                    ["run_id", "case", "boot_id", "provider_nonce", "inventory_sha256"]),
                "retention record differs from release request")
        presented = hashlib.sha256(request["token"].encode()).hexdigest()
        checked(hmac.compare_digest(str(record.get("token_sha256")), presented),
                "release token refused")
        # The inventory covers names, types, inodes, owners, modes, sizes and
        # links, not file contents; the error must not claim more than that.
        current = self.current_inventory(step)
        step("compare", "record", None)
        checked(current == record.get("inventory") and
                hashlib.sha256(canonical(current)).hexdigest() == request["inventory_sha256"],
                "retained payload inventory changed (names/inodes/owners/modes/sizes/links; "
                "contents not hashed)")

    def release(self):
        """One-shot release after authentication; any refusal preserves all.

        R34-1: each step is named before it runs, so a failure carries its
        syscall, path role and whether the record was consumed (RELEASE_TAGS,
        in main's failure event, projected token-free into the release's
        transport.json). Nothing is retried."""
        self.consumed, self.step = False, None
        try:
            self.release_steps()
        except BaseException as failure:
            if self.step is not None and not hasattr(failure, "release"):
                syscall, role, index = self.step
                failure.release = {"syscall": syscall, "role": role,
                                   "record_consumed": self.consumed, "payload_index": index}
            raise

    def name_step(self, syscall, role, index=None):
        self.step = (syscall, role, index)

    def release_steps(self):
        p = self.probe
        self.name_step("open", "run-directory")
        with self.run_directory() as run:
            self.name_step("read", "record")
            record = self.read_record(run)
            self.authenticate(record, step=self.name_step)
            # Consume before deleting: a replay finds no record and refuses.
            # If an unlink below then fails, part of the payload remains with
            # the record already consumed; that state needs root's manual
            # inspection against released-CASE.json, never a second release.
            self.name_step("rename", "record")
            os.rename(self.record_name(), self.record_name("released-"),
                      src_dir_fd=run, dst_dir_fd=run)
            self.consumed = True
            self.name_step("fsync", "run-directory")
            os.fsync(run)
        self.name_step("open", "leaf")
        with p.open_leaf() as fd:
            files = len(payload_files(self.request))
            for index, name in enumerate(payload_entries(self.request)):
                syscall, remove = ("unlink", os.unlink) if index < files else ("rmdir", os.rmdir)
                self.name_step(syscall, "payload", index)
                p.call(syscall + "-released-payload",
                       lambda n=name, r=remove: r(n, dir_fd=fd), name=name)
        self.name_step("rmdir", "leaf")
        p.call("rmdir-released-leaf", lambda: os.rmdir(p.leaf_name(), dir_fd=p.roots[0]),
               name=p.leaf_name())
        emit("payload-released", leaf=p.leaf_name(), journal_preserved=True,
             correlation_sha256=self.request["correlation_sha256"])


def read_child(directory, name):
    """Child action: open name read-only through the leaf fd and read it.

    Each step is named (child_step), then the close the context manager does.
    """
    child_step("open")
    with owned(name, os.O_RDONLY | os.O_NOFOLLOW, dir_fd=directory) as fd:
        child_step("read")
        data = os.read(fd, 64)
        child_step("close")
    return data.decode()


# Case bodies. Every hfs syscall a case body issues in the parent goes through
# p.call (or p.owned for an open), so a failure's reply event names the syscall that
# failed (yf4, zq3-r18: chown's EOPNOTSUPP surfaced only as a bare errno).
# The syscall sequence is the same as before the wrapping; only invoke/reply
# events were added. Actions that run in a forked child (p.child) stay plain:
# their errno already comes back in the child's reply, and since 9n4 each
# names its syscall steps (child_step), so the reply also says which failed.
EXCLUSIVE = os.O_CREAT | os.O_EXCL | os.O_RDWR


def create_owned_file(p, directory, name, uid, gid, data):
    """Exclusive create with numeric owner, mode 0640 and one recorded write."""
    with p.owned("create-exclusive", name, EXCLUSIVE, 0o640, dir_fd=directory) as fd:
        p.call("fchown", lambda: os.fchown(fd, uid, gid), name=name, uid=uid, gid=gid)
        p.call("fchmod", lambda: os.fchmod(fd, 0o640), name=name, mode=0o640)
        p.write(fd, data)


def credentials(p):
    """T1: supplementary groups, setgid create, sticky denial, special bits.

    Split into ordered stages; the syscall sequence is unchanged.
    """
    with p.directory() as (directory, leaf):
        p.call("fchmod-leaf", lambda: os.fchmod(directory, 0o777), name=leaf, mode=0o777)
        credentials_groups(p, directory)
        credentials_group_tail(p, directory)
        credentials_setgid(p, directory, leaf)
        credentials_sticky(p, directory)
        credentials_special_bits(p, directory)


def credentials_groups(p, directory):
    """The complete supplementary group vector decides access, not the UID."""
    create_owned_file(p, directory, "group", 41002, 42002, b"group-secret")

    def access():
        return read_child(directory, "group")

    allowed, status = p.child(access, 41001, 42001, [42001, 42002, 42003])
    checked(status == 0 and allowed["result"] == "group-secret" and
            allowed["groups"] == [42001, 42002, 42003],
            "supplementary group access" + child_cause(allowed))
    denied, status = p.child(access, 41001, 42001, [42001, 42003])
    checked(status != 0 and denied.get("errno") == errno.EACCES,
            "same UID different complete groups must deny")


def credentials_group_tail(p, directory):
    """All 1024 groups survive, including the final entry of the vector."""
    create_owned_file(p, directory, "group-tail", 41002, 44022, b"full-group-tail")
    full_groups = [42001, *range(43000, 44023)]
    checked(len(full_groups) == 1024, "complete maximum group-vector fixture")

    def access_tail():
        return read_child(directory, "group-tail")

    allowed, status = p.child(access_tail, 41001, 42001, full_groups)
    checked(status == 0 and allowed["groups"] == full_groups and
            allowed["result"] == "full-group-tail",
            "all 1024 groups including final entry must survive" + child_cause(allowed))
    denied, status = p.child(access_tail, 41001, 42001, full_groups[:-1])
    checked(status != 0 and denied.get("errno") == errno.EACCES,
            "removing only the final supplementary group must deny")


def make_owned_directory(p, directory, name, mode):
    """Recorded mkdir of name with mode, then a context manager owning its fd
    (a recorded open). Callers re-apply the mode with fchmod afterwards, since
    the umask may have cleared bits at mkdir."""
    p.call("mkdir", lambda: os.mkdir(name, mode, dir_fd=directory), name=name, mode=mode)
    return p.owned("open-directory", name, os.O_RDONLY | os.O_DIRECTORY, dir_fd=directory)


def credentials_setgid(p, directory, leaf):
    """Atomic create in a setgid directory, then freshness through m1."""
    with make_owned_directory(p, directory, "setgid", 0o2777) as sg:
        p.call("fchown", lambda: os.fchown(sg, 0, 42002), name="setgid", uid=0, gid=42002)
        p.call("fchmod", lambda: os.fchmod(sg, 0o2777), name="setgid", mode=0o2777)

        def create():
            # Child action: plain syscalls (see the note above create_owned_file).
            old = os.umask(0o027)
            try:
                child_step("create-exclusive")
                with owned("created", EXCLUSIVE, 0o666, dir_fd=sg) as fd:
                    child_step("fstat")
                    value = os.fstat(fd)
                    child_step("close")
                    return [value.st_uid, value.st_gid, stat.S_IMODE(value.st_mode)]
            finally:
                os.umask(old)

        result, status = p.child(create, 41001, 42001, [42001, 42002])
        checked(status == 0 and result["result"] == [41001, 42002, 0o640],
                "atomic create owner/group/setgid/umask")
    # Record actual numeric ownership and permissions through the second domain.
    path = leaf + "/setgid/created"
    seen = p.call("stat-cross-domain",
                  lambda: os.stat(path, dir_fd=p.roots[1], follow_symlinks=False), path=path)
    checked((seen.st_uid, seen.st_gid, stat.S_IMODE(seen.st_mode)) ==
            (41001, 42002, 0o640), "cross-domain credential metadata freshness")


def credentials_sticky(p, directory):
    """A sticky directory denies unlink of another owner's entry."""
    with make_owned_directory(p, directory, "sticky", 0o1777) as sticky:
        p.call("fchmod", lambda: os.fchmod(sticky, 0o1777), name="sticky", mode=0o1777)
        with p.owned("create-exclusive", "owned", EXCLUSIVE, 0o666, dir_fd=sticky) as fd:
            p.call("fchown", lambda: os.fchown(fd, 41002, 42002), name="owned", uid=41002, gid=42002)
        def unlink():
            child_step("unlink")
            os.unlink("owned", dir_fd=sticky)

        denied, status = p.child(unlink, 41001, 42001, [42001, 42002])
        checked(status != 0 and denied.get("errno") in {errno.EACCES, errno.EPERM},
                "sticky directory owner denial")


def credentials_special_bits(p, directory):
    """Setuid/setgid bits round trip and chown clears them."""
    with p.owned("open", "group", os.O_RDWR, dir_fd=directory) as owner:
        p.call("chmod-special-bits", lambda: os.fchmod(owner, 0o6750))
        mode = stat.S_IMODE(p.call("fstat", lambda: os.fstat(owner), name="group").st_mode)
        checked(mode == 0o6750, "special bits round trip")
        p.call("chown-clears-special-bits", lambda: os.fchown(owner, 41001, 42001))
        mode = stat.S_IMODE(p.call("fstat", lambda: os.fstat(owner), name="group").st_mode)
        checked(mode & 0o6000 == 0, "chown must clear setuid/setgid")


def pread(p, fd, size, offset, name):
    """One recorded pread (the bytes stay out of the reply event)."""
    return p.call("pread", lambda: os.pread(fd, size, offset), name=name, bytes=size, offset=offset)


def sync(p):
    with p.directory() as (directory, _):
        for name, flag in (("ordinary", 0), ("sync", os.O_SYNC), ("dsync", os.O_DSYNC)):
            with p.owned("create-exclusive", name, EXCLUSIVE | flag, 0o600,
                         dir_fd=directory, open_flags=flag) as fd:
                checked(p.write(fd, (name + "-receipt").encode()) == len(name) + 8,
                        "short regular write")
                p.call("fdatasync", lambda: os.fdatasync(fd), file=name, open_flags=flag)
                p.call("fsync", lambda: os.fsync(fd), file=name, open_flags=flag)
                checked(pread(p, fd, 64, 0, name) == (name + "-receipt").encode(), "sync readback")
        p.call("directory-fsync", lambda: os.fsync(directory))
        sync_mapped(p, directory)


def sync_mapped(p, directory):
    """mmap MS_SYNC of a 4 KiB mapped receipt, then fsync and readback."""
    with p.owned("create-exclusive", "mapped", EXCLUSIVE, 0o600, dir_fd=directory) as fd:
        p.call("ftruncate", lambda: os.ftruncate(fd, 4096), name="mapped", bytes=4096)
        # Slice and readback lengths derive from the receipt itself: a fixed
        # 16-byte slice of this 17-byte receipt raised IndexError locally.
        receipt = b"mmap-receipt-0001"
        # mmap's internal dup is closed with the mmap object (see ALARM). The
        # mmap itself is recorded too (yf4 review): a refused mapping names
        # itself; on a Deadline the object is never bound and refcount frees it.
        with p.call("mmap", lambda: mmap.mmap(fd, 4096, flags=mmap.MAP_SHARED,
                                              prot=mmap.PROT_READ | mmap.PROT_WRITE),
                    bytes=4096) as view:
            view[:len(receipt)] = receipt
            p.call("MS_SYNC", view.flush, bytes=4096)
            p.call("mapped-fsync", lambda: os.fsync(fd))
            checked(pread(p, fd, len(receipt), 0, "mapped") == receipt, "mapped readback")


def namespace(p):
    with p.directory() as (directory, _):
        with p.owned("create-exclusive", "namespace", EXCLUSIVE, 0o666, dir_fd=directory):
            pass

        def isolated():
            # Child action: plain syscalls (see the note above create_owned_file).
            libc = ctypes.CDLL(None, use_errno=True)
            before = os.readlink("/proc/self/ns/user")
            child_step("unshare")
            if libc.unshare(0x10000000) != 0:  # CLONE_NEWUSER, Linux ABI
                raise OSError(ctypes.get_errno(), "unshare(CLONE_NEWUSER)")
            after = os.readlink("/proc/self/ns/user")
            checked(before != after, "user namespace did not change")
            child_step("open")
            try:
                with owned("namespace", os.O_RDWR, dir_fd=directory):
                    pass
            except OSError as failure:
                return {"before": before, "after": after, "errno": failure.errno}
            raise Refused("foreign user namespace unexpectedly authorized")

        result, status = p.child(isolated)
        checked(status == 0 and result["result"]["errno"] in DENIED,
                "actual foreign namespace denial required; unshare failure is not a pass")


def metadata(p):
    with p.directory() as (directory, leaf):
        with p.owned("create-exclusive", "original", EXCLUSIVE, 0o600, dir_fd=directory) as fd:
            checked(p.write(fd, b"metadata-receipt") == 16, "metadata initial write")
            p.call("rename", lambda: os.rename("original", "renamed",
                                              src_dir_fd=directory, dst_dir_fd=directory))
            p.call("hardlink", lambda: os.link("renamed", "linked",
                                              src_dir_fd=directory, dst_dir_fd=directory))
            p.call("truncate", lambda: os.ftruncate(fd, 8), bytes=8)
            path = leaf + "/linked"
            seen = p.call("stat-cross-domain",
                          lambda: os.stat(path, dir_fd=p.roots[1], follow_symlinks=False), path=path)
            checked(seen.st_size == 8 and seen.st_nlink == 2, "hardlink/size fresh through other domain")
            p.call("directory-fsync", lambda: os.fsync(directory))
        with p.owned("create-exclusive", "unlinked", EXCLUSIVE, 0o600,
                     dir_fd=directory) as unlinked:
            p.call("unlink-open", lambda: os.unlink("unlinked", dir_fd=directory))
            checked(p.write(unlinked, b"retained") == 8, "open-unlinked write")
            p.call("fsync-open-unlinked", lambda: os.fsync(unlinked))
            checked(pread(p, unlinked, 8, 0, "unlinked") == b"retained", "open-unlinked read")
        if fd_attr(p.request):
            metadata_peer_rename(p, directory, leaf)


def metadata_peer_rename(p, directory, leaf):
    """bl4: an fd kept open on m0 while m1, the other session, renames its file.

    Then stat(old name) through m0 must fail ENOENT, never answer with the
    renamed file's attributes, and fstat(fd) must still describe that file.
    The fstat is the s64 Stale fallback: the path GETATTR is Stale after the
    peer rename and the guest retries through the fd's own description. The
    stat guards that fallback's precondition (docs/design/s64-fd-attr.md,
    "Invariant that makes step 3 safe"): hfs_d_revalidate keeps no dentry
    across walks, so the name walk LOOKUPs afresh; a kept dentry would let
    the fallback act on the renamed file under its old name. Only on fd_attr
    requests: without hfs_fdattr there is no fallback, and fstat after a peer
    rename is the known r64 ESTALE gap. "peer-renamed" stays as payload.
    """
    receipt, old, new = b"peer-rename-receipt", leaf + "/peer-original", leaf + "/peer-renamed"
    with p.owned("create-exclusive", "peer-original", EXCLUSIVE, 0o600, dir_fd=directory) as fd:
        checked(p.write(fd, receipt) == len(receipt), "peer-rename initial write")
        before = p.call("fstat-before-peer-rename", lambda: os.fstat(fd))
        p.call("rename-cross-domain", lambda: os.rename(old, new, src_dir_fd=p.roots[1], dst_dir_fd=p.roots[1]),
               source=old, target=new)
        code, _ = attempt(p, "stat-old-name", lambda: os.stat("peer-original", dir_fd=directory,
                                                                follow_symlinks=False), name="peer-original")
        checked(code == errno.ENOENT, "stat(old name) after a peer rename must fail ENOENT, "
                "never answer with the renamed file's attributes (errno {})".format(code))
        after = p.call("fstat-after-peer-rename", lambda: os.fstat(fd))
        checked((after.st_ino, after.st_size) == (before.st_ino, len(receipt)),
                "fstat(fd) after a peer rename must describe the same file")
        renamed = p.call("stat-new-name", lambda: os.stat("peer-renamed", dir_fd=directory,
                                                            follow_symlinks=False), name="peer-renamed")
        checked(renamed.st_ino == before.st_ino, "the new name must be the renamed file")


def mapped_pressure(p):
    with p.directory() as (directory, leaf):
        with p.owned("create-exclusive", "full", EXCLUSIVE, 0o600, dir_fd=directory) as fd:
            p.call("ftruncate", lambda: os.ftruncate(fd, PAYLOAD), bytes=PAYLOAD)
            # mmap's internal dup is closed with the mmap object (see ALARM);
            # the mapping is a recorded call like the one in sync_mapped.
            with p.call("mmap", lambda: mmap.mmap(fd, PAYLOAD, flags=mmap.MAP_SHARED,
                                                  prot=mmap.PROT_READ | mmap.PROT_WRITE),
                        bytes=PAYLOAD) as view:
                # Deterministic full 4MiB payload; no reduced canary or SIGBUS pass.
                for offset in range(0, PAYLOAD, 4096):
                    view[offset:offset + 4096] = bytes([offset // 4096 % 251]) * 4096
                p.call("MS_SYNC-full-canary", view.flush, bytes=PAYLOAD)
                p.call("fsync-full-canary", lambda: os.fsync(fd))
                expected = hashlib.sha256(view).hexdigest()
            check_canary(p, leaf, expected)


def check_canary(p, leaf, expected):
    """Read the full canary back through the second domain and compare hashes.

    64 recorded 64 KiB preads; with the case's other calls that stays far
    below the 256-operation budget."""
    path = leaf + "/full"
    with p.owned("open-cross-domain", path, os.O_RDONLY | os.O_NOFOLLOW, dir_fd=p.roots[1]) as other:
        digest = hashlib.sha256()
        for offset in range(0, PAYLOAD, 65536):
            size = min(65536, PAYLOAD - offset)
            data = pread(p, other, size, offset, path)
            checked(len(data) == size, "short cross-domain canary read")
            digest.update(data)
        checked(digest.hexdigest() == expected, "full canary cross-domain hash")
        emit("canary", bytes=PAYLOAD, sha256=expected)


CASES = {"credentials": credentials, "sync": sync, "metadata": metadata,
         "namespace": namespace, "mapped-pressure": mapped_pressure}


def diagnostic_page(page):
    """The T5 pattern of one 4 KiB page (mapped_pressure's)."""
    return bytes([page % 251]) * 4096


def mapped_dirty_small(p):
    """d45 `mapped-dirty-16` (h45): dirty 16 pages of a 4 MiB MAP_SHARED file.

    Never T5: a separate diagnostic kind, no retention, no token, no unlink.
    In its own leaf on m0: create `dirty` exclusively, ftruncate it to PAYLOAD
    (T5's ledger size), mmap it, store pages 0-15 one page at a time with the
    T5 pattern, MS_SYNC and fsync; then on m1 one 64 KiB cross-domain pread of
    those pages. The recorded call labels are an interface: the join tool
    (recall_timing_join.py) finds the dirtying window W from the `mmap` reply
    to the `MS_SYNC-diagnostic` reply, so no other call carries those labels
    and the page stores between them are not recorded calls. A read-back
    mismatch is a finding (emitted as `diagnostic_readback` match false), not
    a refusal: the step still ends and the file stays for inspection.
    """
    with p.directory() as (directory, leaf):
        with p.owned("create-exclusive", "dirty", EXCLUSIVE, 0o600, dir_fd=directory) as fd:
            p.call("ftruncate", lambda: os.ftruncate(fd, PAYLOAD), bytes=PAYLOAD)
            # mmap's internal dup is closed with the mmap object (see ALARM).
            with p.call("mmap", lambda: mmap.mmap(fd, PAYLOAD, flags=mmap.MAP_SHARED,
                                                  prot=mmap.PROT_READ | mmap.PROT_WRITE),
                        bytes=PAYLOAD) as view:
                for page in range(DIAG_PAGES):
                    view[page * 4096:(page + 1) * 4096] = diagnostic_page(page)
                p.call("MS_SYNC-diagnostic", view.flush, bytes=PAYLOAD, pages=DIAG_PAGES)
            p.call("fsync-diagnostic", lambda: os.fsync(fd))
    expected = hashlib.sha256(b"".join(diagnostic_page(page) for page in range(DIAG_PAGES))).hexdigest()
    path = leaf + "/dirty"
    with p.owned("open-cross-domain", path, os.O_RDONLY | os.O_NOFOLLOW, dir_fd=p.roots[1]) as other:
        data = pread(p, other, DIAG_READBACK, 0, path)
    seen = hashlib.sha256(data).hexdigest()
    observation = {"leaf": leaf, "file": "dirty", "file_bytes": PAYLOAD, "pages": DIAG_PAGES,
                   "readback_bytes": len(data), "expected_sha256": expected, "readback_sha256": seen,
                   "match": len(data) == DIAG_READBACK and seen == expected}
    emit("diagnostic_readback", **observation)
    return observation


# h45: diagnostics are never cases; a separate dict, never merged into CASES.
DIAGNOSTICS = {"mapped-dirty-16": mapped_dirty_small}


def attempt(p, operation, function, **args):
    """One recorded syscall whose errno is an observation, not a step failure.

    A Deadline is not an OSError and propagates: the step then fails and the
    controller records it as uncertain. An OSError without an errno is not a
    kernel answer either, so it also ends the step instead of becoming EIO.
    """
    try:
        return 0, p.call(operation, function, **args)
    except OSError as failure:
        if not failure.errno:
            raise
        return failure.errno, None


def step_leaf(p, suffix):
    return "zq3-" + p.request["run_id"] + "-" + suffix


def lost_reply_call(p, mounts):
    """T9: exactly one mkdir through m0 after the host armed m0's session.

    The host must arm with `--operation arm-lost-reply` immediately before this
    step. Nothing else touches a domain here and the mkdir is never retried:
    the guest kernel's own mkdir(2) always issues GETATTR/LOOKUP CALLs before
    MKDIR (no warm-up here could avoid them: permission refresh and dentry
    revalidation are uncached by design), so an unfiltered ARM may drop one
    of those. Only an ARM with the d44 `--lost-intent MKDIR` filter targets
    the MKDIR reply; the correlator reads the daemon's `dropped_opcode`.
    """
    path = mounts[0]["path"] + "/" + step_leaf(p, "lost-reply")
    code, _ = attempt(p, "mkdir-lost-reply-call", lambda: os.mkdir(path, 0o755), path=path)
    return {"armed_domain": 0, "leaf": step_leaf(p, "lost-reply"), "mkdir_errno": code,
            "retried": False}


def reread_domain(p, mount, leaf):
    """Fresh lookup and bounded root listing of one present domain."""
    path = mount["path"] + "/" + leaf
    code, seen = attempt(p, "lstat-reread", lambda: os.lstat(path), path=path)
    row = {"index": mount["index"], "present": True, "lstat_errno": code,
           "type": None, "listing_errno": None, "listing_matches": None}
    if seen is not None:
        row["type"] = "dir" if stat.S_ISDIR(seen.st_mode) else "other"
    names = []

    def listing():
        # The scandir iterator closes its own fd when released (see ALARM).
        with os.scandir(mount["path"]) as entries:
            for entry in entries:
                checked(len(names) < LISTING_LIMIT, "re-read listing bound")
                names.append(entry.name)
        return len(names)

    row["listing_errno"], _ = attempt(p, "listdir-reread", listing, path=mount["path"])
    if row["listing_errno"] == 0:
        row["listing_matches"] = names.count(leaf)
    return row


def lost_reply_reread(p, mounts):
    """T9: re-read the leaf through each present domain; no second mkdir.

    The unarmed domain m1 goes first: a guest kernel that blocked m0's session
    after the dropped reply still lets m1 show whether the effect committed.
    """
    leaf = step_leaf(p, "lost-reply")
    rows = [reread_domain(p, mount, leaf) if mount["present"] else
            {"index": mount["index"], "present": False}
            for mount in reversed(mounts)]
    return {"leaf": leaf, "domains": rows, "mkdir_retried": False}


def syncfs(fd):
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.syncfs(fd) != 0:
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code))
    return 0


def sync_domain(p, mount):
    """Open, syncfs and close one domain root; every errno is recorded.

    The root fd is registered in fds under the SIGALRM mask inside the try, so
    a Deadline raised as the open returns still closes it.
    """
    fds = []
    try:
        code, _ = attempt(p, "open-root-quiesce", lambda: open_registered(
            fds.append, mount["path"], os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW),
            path=mount["path"])
        row = {"index": mount["index"], "open_errno": code, "syncfs_errno": None}
        if fds:
            row["syncfs_errno"], _ = attempt(p, "syncfs", lambda: syncfs(fds[0]),
                                             path=mount["path"])
        return row
    finally:
        for fd in fds:
            os.close(fd)


def drop_caches(p, label):
    def write():
        with open(DROP_CACHES, "w") as stream:
            return stream.write("3\n")
    code, _ = attempt(p, "drop-caches-" + label, write, value=3)
    return code


def quiesce(p, mounts):
    """T10 guest quiesce before RESTART (lifecycle.md: no active lookups, no
    historical view source).

    syncfs writes back dirty mapped pages; dropping page cache releases view
    leases so the guest's cleanup work releases recalls and sends VIEW_RETIRE;
    dropping dentries/inodes sends FORGET for every unused lookup capability.
    The second pass catches parents freed by the first. Userspace cannot see
    those protocol exchanges: the host checks the post-quiesce OBSERVE
    controller ledger before it may issue RESTART.
    """
    rows = [sync_domain(p, mount) for mount in mounts if mount["present"]]
    first = drop_caches(p, "first")
    time.sleep(QUIESCE_SETTLE)
    second = drop_caches(p, "second")
    return {"domains": rows, "drop_caches_errno": [first, second],
            "settle_seconds": QUIESCE_SETTLE}


def after_loss(p, mounts):
    """T11 guest half of K04: after host loss, I/O on the unblocked m1 must fail.

    m1, not m0: T9 leaves m0's guest session blocked, so m0 would refuse
    locally (EHOSTDOWN) without ever reaching the host. Each attempt is
    recorded once and never retried; the first one reaches the host, later
    ones may be refused locally once the guest blocks m1 too. An exclusive
    create that succeeds is closed and preserved (never unlinked): it is the
    evidence the host snapshot then looks for in the raw directory.
    """
    domain = STEP_DOMAIN["after-loss"]
    root, marker = mounts[domain]["path"], step_leaf(p, "after-loss")

    def create():
        with owned(root + "/" + marker, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600):
            pass

    attempts = []
    for operation, function in [
            ("lstat-root-after-loss", lambda: os.lstat(root).st_ino),
            ("listdir-after-loss", lambda: len(os.listdir(root))),
            ("create-after-loss", create)]:
        code, _ = attempt(p, operation, function, path=root)
        attempts.append({"operation": operation, "errno": code})
    return {"domain": domain, "marker": marker, "attempts": attempts,
            "io_refused": all(item["errno"] != 0 for item in attempts)}


STEP_ACTIONS = {"lost-reply-call": lost_reply_call, "lost-reply-reread": lost_reply_reread,
                "quiesce": quiesce, "after-loss": after_loss}


def run_step(request, started):
    """Step admission, then the step; its observation leaves through stdout."""
    mounts = admit_step(request)
    ends = limit(request, started)
    p = Probe(request, [], ends)  # Steps fork no children; p.children stays empty.
    observation = STEP_ACTIONS[request["step"]](p, mounts)
    emit("step-observed", step=request["step"], observation=observation,
         acceptance=False, publication=None)
    return p


def limit(request, started):
    """Re-arm SIGALRM with what is left of the request's whole deadline.

    started is main's monotonic start, when the admission alarm was armed, so
    the request ends at started + seconds however long admission took. At least
    one second is armed: admit_identity's bound keeps the deadline at least
    SECONDS_AFTER_ADMISSION past the admission alarm, so this floor only
    matters if the clock and the alarm disagree by rounding. Returns that
    deadline's monotonic end, which caps every Probe.child alarm.
    """
    ends = started + request["seconds"]
    signal.alarm(max(1, math.ceil(ends - time.monotonic())))
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    resource.setrlimit(resource.RLIMIT_NOFILE, (128, 128))
    return ends


def run_diagnostic(request, roots, started):
    """The d45 diagnostic after full admission (h45); never Retention.

    No retention record, no token, no release and no unlink: the observation
    leaves through stdout as `diagnostic-observed`, marked acceptance false
    and zq3 false.
    """
    if request_kind(request) != "diagnostic":
        raise Refused("diagnostic run requires a diagnostic request")
    p = Probe(request, roots, limit(request, started))
    observation = DIAGNOSTICS[request["diagnostic"]](p)
    emit("diagnostic-observed", diagnostic=request["diagnostic"], observation=observation,
         acceptance=False, zq3=False, publication=None)
    return p


def run_case(request, roots, started):
    """Case or release after full admission; a case retains its payload."""
    if request_kind(request) not in {"case", "release"}:
        raise Refused("run_case takes a case or release request only")
    p = Probe(request, roots, limit(request, started))
    if request_kind(request) == "release":
        Retention(p).release()
    else:
        CASES[request["case"]](p)
        # Never delete here: host correlation needs the payload present.
        Retention(p).retain()
    return p


def main():
    roots, p, success, kind, step = [], None, False, None, None
    started = time.monotonic()
    try:
        checked(len(sys.argv) == 1, "one stdin request; no arguments")
        signal.signal(signal.SIGALRM, deadline)
        # Bounds the stdin read and admission (see ADMISSION_SECONDS).
        signal.alarm(ADMISSION_SECONDS)
        raw = sys.stdin.buffer.read(REQUEST_LIMIT + 1)
        checked(len(raw) <= REQUEST_LIMIT, "request limit")
        request = json.loads(raw, object_pairs_hook=unique)
        kind = request_kind(request)
        if kind == "step":
            step = request["step"]
            p = run_step(request, started)
        elif kind == "diagnostic":
            step = request["diagnostic"]
            admit(request, roots)
            p = run_diagnostic(request, roots, started)
        else:
            admit(request, roots)
            p = run_case(request, roots, started)
        success = True
    except BaseException as failure:
        # wall_ns (R34-1): the failure instant on the guest's CLOCK_REALTIME,
        # to line up with the host's recall history and OBSERVE Holds.LastMs.
        tags = getattr(failure, "release", None)
        emit("failure", error=type(failure).__name__, detail=str(failure)[:1024],
             errno=getattr(failure, "errno", None), wall_ns=time.time_ns(),
             **{name: tags[name] for name in RELEASE_TAGS} if isinstance(tags, dict) else {})
    finally:
        signal.alarm(0)
        close_errors = close_roots(roots)
        terminal(kind, step, success, p, close_errors)
    return 0 if success and not p.children and not close_errors else 1


def close_roots(roots):
    """Close every root descriptor; return one record per close that raised.

    A close on a blocked mount can raise (zq3-r31: EACCES) after the kernel
    already released the descriptor. Raising here would lose the terminal line,
    so each error is recorded for the terminal instead and the remaining roots
    are still closed.
    """
    errors = []
    for domain, fd in enumerate(roots):
        try:
            os.close(fd)
        except OSError as failure:
            errors.append({"domain": domain, "error": type(failure).__name__,
                           "errno": failure.errno})
    return errors


def terminal(kind, step, success, p, close_errors=()):
    """A case success retains its payload; only a release success removes it.

    A step terminal also names its step; its syscall_success means the step ran
    to completion and recorded its observation, whatever errno the kernel gave.
    root_close_errors appears only when a root close raised; the controller
    refuses such a terminal, so a lost close is never accepted silently.
    """
    fields = {"step": step} if kind == "step" else {}
    if kind == "diagnostic":
        # h45: never a case, never a zq3 result; nothing retained or released.
        fields = {"diagnostic": step, "zq3": False}
    if close_errors:
        fields["root_close_errors"] = list(close_errors)
    emit("terminal", action=kind if kind in {"release", "step", "diagnostic"} else "case",
         syscall_success=success, payload_retained=success and kind == "case",
         payload_released=success and kind == "release",
         uncertain_children=sorted(p.children) if p else [],
         required_host_correlation=True, acceptance=False, publication=None, **fields)


if __name__ == "__main__":
    sys.exit(main())

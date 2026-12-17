# Controlled native bootstrap

Native execution requires the actual
[`fdescfs`/`nodup` descriptor profile](../../docs/lab/Descriptor-execution-window.md)
as well as the native process observer. `--check-descriptor-exec` is a read-only
prerequisite report, not an actual child/READY qualification. No pathname
execution fallback or automatic SYSTEM mount setup exists.

This package implements C3 of `docs/lab/Controlled-runtime-integration.md`.
It owns one disposable endpoint, exporter process and private issuance root.
It also implements the C5 live Facts/source/receipt owner described below.
It also implements the narrow [barriered C9 component restart](restart.md),
reachable after READY only through the private
[lifecycle control and evidence endpoint](lifecycle.md).
The explicit [C10 driver](runtime.md) composes those owners and the trusted-kernel
credential attestor. It provides no normal publication, installed driver, or
deployment acceptance.

`Create` exclusively creates a private root and locks its ownership file. `Start`
consumes its fresh stage before trying to launch. The exact SHA-256-admitted
executable is copied exclusively, synced, made read-only and executed through
its retained descriptor, with management socket fd 3, executable fd 4 and pinned recovery socket fd 5.
No guest-selected executable, socket path or reconnect is accepted. Failed
startup files and uncertain mounts remain in place. `Open` refuses missing
ledgers; an issued/attempted root cannot launch a replacement. Guest RESUME and replacement native-owner restoration remain blocked; only
the same-owner barriered component path described in [C9](restart.md) is supported. `Close` fences admission and closes the management
socket/owner lock; it does not kill, unmount, delete, or retire obligations.
A clean stop (SIGTERM, exit 0) therefore always leaves the native FUSE mount
listed; the operator's normal unmount is a required step, see
[runtime.md](runtime.md#what-sigterm-leaves-behind-task-2y4-r30-2).
The supervised exporter must stop serving on management EOF.

On FreeBSD, `MountShell` itself opens `/dev/fuse`, executes the descriptor-pinned
root-owned mount helper, observes the newly mounted FSID, and supplies a duplicate
of that exact open device to go-fuse's supported `/dev/fd/N` path. It retains the
original device reference, actual server, mount association and shell lifetime.
Neither a device inode nor successful `fstatfs` alone establishes a live FUSE
connection. The shell supplies its tuple only after the server's kernel INIT;
`guestbridge.New` calls `Enroll` with the actual newly constructed controller.
The protected issuance stage prevents another construction from claiming it.
No constructor takes a caller-provided native endpoint witness or readiness flag.

`Bind` atomically installs the constructed Transport in that shell. Before bind,
every raw callback refuses private and workload traffic. The bound frontend has
only synthetic private entries and refuses workload operations. During tuple
opening, only the actual supervisor incarnation/full native groups may perform
exact private LOOKUP, GETATTR, leaf OPEN, and root STATFS. The raw adapter creates
an unforgeable request context; the supervisor's authentication context is
single-use and bound to that exact callback. Ordinary Snapshot/Verify and all
READ/WRITE/command paths refuse the provisioner. The supervisor stage is
irreversibly sealed before descriptors leave the process. The actual child then
becomes the sole admitted caller, checked on every authenticated callback against
its current native identity/full groups, executable, mounted shell, controller,
inherited management channel and exact private kernel node/operation. The pinned
C adapter observes descriptor closure/replacement locally before I/O. Process
death, execution of a different image, and credential changes refuse admission.
Re-executing the same pinned image can preserve PID/start/text-vnode/path and
credentials, and is outside these OS observations' detection boundary. The
trusted pinned C backend must never re-exec or fork/pass management or data
descriptors to unsupervised successors. C4 must set FD_CLOEXEC on inherited fd 3
and on every received data descriptor (for example with MSG_CMSG_CLOEXEC plus
explicit verification), close the inherited executable descriptor once startup
is complete, and retain sole ownership until protected retirement. Close-on-exec
does not itself prevent fork inheritance; the backend must not delegate those
descriptors through fork or descriptor passing.

FreeBSD STATFS retains the actual thread credentials: `fdisp_make` uses
`RECTIFY_TDCR` before `fuse_setup_ihead`. Its fixed, authenticated zero-capacity
metadata response grants no transport or source authority. FreeBSD can also
synthesize successful statfs on ENOTCONN; live device/server/process ownership is
therefore checked independently. Relevant maintained kernel sources:
https://raw.githubusercontent.com/freebsd/freebsd-src/releng/14.3/sys/fs/fuse/fuse.h
https://raw.githubusercontent.com/freebsd/freebsd-src/releng/14.3/sys/fs/fuse/fuse_ipc.c
https://raw.githubusercontent.com/freebsd/freebsd-src/releng/14.3/sys/fs/fuse/fuse_vfsops.c

## C backend interface (C4 consumes this)

All fields are big-endian. The inherited AF_UNIX stream has no named listener.
The 16-byte header is `HSM1`, version byte 1, opcode byte, two zero reserved
bytes, uint32 sequence, uint32 payload length. Maximum payload is 184 bytes.
Unknown versions/opcodes, wrong exact lengths, oversized/truncated frames,
wrong sequence, authentication failures, uncertain rights transfer and socket
loss fence the supervisor. Sequence starts at 1, never wraps, and has no replay
or reconnect semantics. A management frame must finish within five seconds;
currently an idle channel is also fenced after five seconds, so the adapter must
send a VERIFY heartbeat within that interval while retaining a live endpoint.
No timeout retires anything. Payload unions:

| Opcode | Exact payload |
| --- | --- |
| 1 CLAIM | endpoint (40 bytes) + protected ledger digest (32 bytes) |
| 2 RECONCILE | endpoint + protected ledger digest (72 bytes); always BLOCKED for replacement ownership; C9 uses fd5 |
| 3 VERIFY | endpoint + controller UUID + uint64 observation sequence + three 40-byte native fd observations (184 bytes) |
| 4 TUPLE (host to child only) | endpoint + controller UUID (56 bytes), sequence 0, exactly three SCM_RIGHTS descriptors |
| 5 DEVICE (child to host) | endpoint + controller UUID + exact session UUID (72 bytes); one confirmation after actual strong startup and device publication |
| request opcode OR 0x80 | uint32 status (4 bytes): 0 success, 1 denied, 2 malformed, 3 blocked |

The child's strong startup adds each signed session to the backend
(`hfs9p_add_session_tuple`) and opens each claimed device's connection
(`hfs9p_connection_new`). Both take the backend mutex with a trylock and report
EAGAIN, without changing anything, while the backend's 4 ms wait worker holds
it. Startup is one-shot, so it repeats exactly that call every 1 ms for at most
10 s (`_backend_contended`, shared with fd5 recovery) instead of fencing. Under
CPU load a preempted wait worker otherwise made the child print
`controlled bootstrap refused: 11` and the runtime end before READY with
`controlled C bootstrap: UNAVAILABLE; management: EOF` (task 9h4). Every other
error stays final.

An endpoint is its raw 16-byte nonzero session UUID followed by command/result/
recall uint64 node IDs. TUPLE sends descriptors in that same order. The child
receives only the prevalidated real FreeBSD FUSE files; no guest path discovery.
The command descriptor is write-only, other descriptors read-only, all direct
I/O with exact native inode IDs and size 2^52. Capsicum permits positional I/O,
seek, fstat, fstatfs and initially F_GETFL only; mutating fcntl commands are
removed. C4 must retain this exact F_GETFL-only CAP_FCNTL set, and retain the inherited AF_UNIX descriptor supplied by
its supervisor, never a replacement path. Bounds:
1024 complete native groups, 4096 mounted filesystems,
64 MiB executable, one child/endpoint/controller and one serialized control reader.

Required C4 startup order, based on actual `hfs9p_new` call sites:

1. Receive TUPLE with a bounded `recvmsg`, rejecting missing/extra rights,
   truncation and any unexpected frame/endpoint/controller.
2. CLAIM the fresh zero digest once; retain its authenticated ownership witness.
   Nonzero digest is blocked; it cannot manufacture host ledger restoration.
3. Capture actual local fstat/fstatfs/F_GETFL/Capsicum facts for the received
   descriptors and send VERIFY. The exact live child may issue authenticated
   GETATTR/STATFS for these private nodes before VERIFY; no data I/O is admitted.
4. Invoke `hfs9p_new`. Its `_native_fds` needs authenticated fstatfs before
   `_construct` calls `verify_cb`, then `claim_cb`. `claim_cb` must consume the
   actual one-use ownership witness already obtained above, not claim twice or
   accept a configuration boolean. `verify_cb` performs a fresh VERIFY every time.
5. Keep the sole C object/claim witness exclusive. Protect its real forwarding
   ledger using C4's owned directory adapter before any native effects. This Go
   management implementation never supplies replacement semantic filesystem I/O.

Each 40-byte observation has uint32 child fd, uint32 canonical flags (bit 0
write-only, bit 1 read-only, bit 2 O_DIRECT; no other bits), uint64 native device,
uint64 inode, uint64 size, uint32 exact rights-set selector (1, F_GETFL-only
CAP_FCNTL set), and four zero reserved bytes. Observation sequence
must equal the frame sequence, controller/endpoint must equal the issued tuple,
and all actual numeric identities, flags and sizes must match the supervisor's
prevalidated tuple. Child descriptor numbers must be distinct and remain stable.
These are observations from the source-pinned trusted native C adapter's real
syscalls over its inherited channel, never guest facts or an asserted boolean.
C4 must implement those observations, including denial on any failed syscall.
Its narrow owned `_native_fds` integration must preserve CAP_FCNTL restricted to
CAP_FCNTL_GETFL, rather than the current helper's unconditional removal of that
right. FreeBSD's `kern_fcntl(F_GETFL)` requires CAP_FCNTL. That C4 source change
is necessary before runtime use; this task does not modify lib9p sources.

The C adapter must refresh VERIFY immediately before **each** actual pread or
pwrite, including multi-chunk loops, and serialize observation plus I/O. A fresh
ordered observation funds one subsequent raw READ/WRITE callback only. The
callback privately binds it to the actual kernel Unique, node and operation;
reusing a consumed observation refuses data I/O. Metadata callbacks do not
consume it. A newer verified observation replaces an unused one. Existing
transport workers preserve the authenticated original native observation and
recheck live incarnation/controller without reissuing or replanning requests.
The host does not run `kern.proc.filedesc`, fstat on its private FUSE tuple or
other recursively forwarded metadata calls from its callback verifier:
FreeBSD `vn_fill_kinfo_vnode` itself invokes VOP_GETATTR. Process observation
uses KERN_PROC_PID/GROUPS/PATHNAME only, compares the retained text vnode/start
incarnation and the expected pinned path, and never stats an arbitrary changed
executable path. Native destination proof remains the real shell's kernel
connection/node/header; local fd facts remain the trusted C adapter's duty.

Linux implements only process/file/socket primitives for local tests. Its native
mount constructor always refuses. FreeBSD process/full-group/file ownership uses
actual libc sysctl/kinfo ABI through cgo; CGO-disabled FreeBSD builds
refuse process observation. Local tests do not mount, install, access VMs or
prove native kernel runtime behavior. Native execution and full deployed ABI /
artifact acceptance remain xz3/zq3 gates.

## Live controlled Facts and verification receipts (C5)

`ObserveAdmission` executes the fixed embedded read-only Linux probe through a
SHA256-pinned SSH executable, private pinned known-host bytes, an operator-fixed
direct guest hostname and private root identity. The intended observer runs on
the supervisor host, where the guest is directly reachable. It does not accept
caller observation JSON, a guest-selected destination or a replacement socket.
OpenSSH closes inherited fds, so one bounded private `/tmp` directory holds the
verified host/key copies during each probe. Each process has a ten-second bound,
256KiB output bound, and no shell interpolation of configured guest bytes.
No observation command has been run against a lab guest by this implementation.

With `RuntimeConfig.ObserverChannel` set (off by default, task r45), the
phase probes go through one persistent authenticated observer channel per
guest instead of a new SSH command per probe: the same pinned ssh, options,
known-hosts and identity open one session running `probe/channel.py`, which
executes the embedded installed probe afresh for every request; each request
carries a fresh 32-byte nonce and a sequence number that the reply must
echo. A mismatched, replayed or unsolicited reply, an identity change (a
reboot included) or a changed pin latches the channel refused and fences;
a dead or silent session fails with the one-shot probe's classes. Design,
cost analysis and threat model: `docs/lab/R45-observer-channel.md`.

A failed probe run (task by4, zq3-r31 R31-1) returns a
`guestbridge.GuestProbeError`. Its text carries the exit status and the last
non-blank stderr line (only the last 4KiB of stderr is kept; the excerpt is at
most 256 bytes, with bytes outside printable ASCII, `"` and `\` written as
`\xNN`). Its closed reason is `UNSTABLE` (exit 1 after `unstable observation`:
boot ID, module inventory or `admission_v1` changed between reads,
`admission_v1` only after three attempts), `REFUSED` (any other exit-1
refusal, e.g. a kernel, module, manifest, bound or shape mismatch),
`SSH` (exit 255), `TIMEOUT` (the probe's own bounded context ended), `EXIT`
(any other status or a signal) or `START` (ssh could not start). The refused
cell records it as class `GUEST_PROBE:<reason>`.

A probe that failed without completing an observation (`SSH`, `TIMEOUT`,
`START` or `UNSTABLE`) is run exactly once more, after a 200 ms pause, before
the refresh commits (task cy4, `probe_retry.go`). Only the second result
reaches `commit`, through the unchanged checks: a boot ID, kernel, module or
admission-identity change, a high-water regression or a native change still
fences for good. If the retry fails too, the admission fences with the
retry's error: its text says `retry failed (attempt 2)` and its class is
`GUEST_PROBE:<reason>:RETRY` (a non-probe second error is
`GUEST_PROBE:OTHER:RETRY`). `REFUSED`, `EXIT`, `OTHER` and any error that is
not a `GuestProbeError` fence at once after one probe, as before. Every later
cell is `UNAVAILABLE`. The retry runs under the refresh lock, so refreshes
still commit in order. It starts only when the caller's context is live and
its deadline (if any) leaves the 200 ms pause plus a 5 s minimum, and the
retry probe is bounded by the smaller of its ten-second bound and what remains
of that deadline; a retry that runs out of time fails `TIMEOUT` and fences as
`GUEST_PROBE:TIMEOUT:RETRY`. A retry that commits is recorded: the
admission's lifecycle OBSERVE evidence carries `probe_retries` (recovered
retries) and `last_probe_retry` (the latest first failure's class), both
omitted while zero. Since task c45 it also carries `probes` (phase probes the
admission ran, the OBSERVE's own included) and `probe_us` (their total
time), and a VIEW_ACK's Prepare records whether it reused the observation or
probed, with the probe's start and duration, how many probes its refresh
ran and how long it waited for the refresh lock, for the controller's
recall history (diagnostics only).

Timing: a probe takes at most 10 s plus exec's 1 s wait delay, and the retry
never outlives its caller's deadline by more than that wait delay. Without a
deadline, or with a long one (bootstrap, restart, lifecycle OBSERVE), a
refresh takes at most 22.2 s. One bridge `Prepare` bounds all its probes by a
shared 10 s context: with the refresh lock free it takes at most 10 s + 1 s,
and a VIEW_ACK (the R31-1 path, whose probe failed after about 2.3 s) retries
when its first failure left at least 5.2 s. Waiting for the refresh lock is
not cancellable, so a `Prepare` queued behind a long-deadline refresh can
wait up to about 22.2 s (11 s before cy4), then returns without probing. That
is still under the guest's 30 s transport rule, about 7.8 s to spare: a
long-deadline refresh is bounded by 22.2 s whatever its deadline, the
lifecycle runs OBSERVE and restart under one mutex, and Go's mutex hands
itself to a waiter queued for over 1 ms.

The probe's SSH keepalive is `ServerAliveInterval=5`, `ServerAliveCountMax=2`
(task 825, r35 pre-mortem PM-8): a guest pause under 10 s survives, so the
probe's own 10 s bound, not the keepalive, ends a stalled probe (as `TIMEOUT`,
before the keepalive's 15 s loss). The earlier 2 s × 2 dropped a 4 to 6 s
pause as `SSH` and could leave a VIEW_ACK too little for its retry. The
timing budget above is unchanged.

The probe double-reads boot ID, admission record and module inventory. A
changed boot ID or module inventory fails at once. Only a changed
`admission_v1` (both domains of an ALL-scope recall rewrite it at nearly the
same time) retries the whole observation, at most three attempts 50 ms apart,
before `unstable observation`; kernel and module identity mismatches never
retry. The output format is unchanged.

Initial admission measures the actual Linux `boot_id`, running kernel GNU build
ID, complete loaded-module inventory and each module's running build ID. It
hashes the real installed kernel/module files and matches the operator-pinned
SHA256 of `/etc/homelabfs/installed-admission-v1.json`. That closed manifest is
`{version:"homelabfs-installed-artifacts/1",kernel:{path,sha256,build_id},
modules:{name:{path,sha256,build_id}},abi:"homelabfs-stop-adoption/1"}`.
Every loaded module must be listed; unsupported notes/ABI or missing files refuse.
These are measurements inside the already adopted trusted guest-root/kernel
scope, not hardware attestation or independent verification of physical behavior.

The admitted kernel/provider must implement an atomic read-only sysfs record at
`/sys/kernel/homelabfs/admission_v1`, bounded to128KiB, with exactly:

* `version:"homelabfs-kernel-admission/1"`, actual `boot_id`, a nonreused
  `provider_nonce` UUID, `physical_contract:"homelabfs-stop-adoption/1"`;
* `domains`: the complete stable ordered list of original Contexts, including
  stopped/uncertain old mounts; `domain_protocols`: exactly one session-keyed
  selected Protocol per domain, equal to its signed original enrollment;
* `observations`: exactly one `{scope,revision,fence,phase,event_hash,
  acknowledgement_hash}` per domain. LIVE has empty hashes. Other phases are
  the exact outgoing ACK names STOPPED, INSTALLED_DRAIN, DRAINED,
  INSTALLED_FINAL or REOPENED. `event_hash` hashes the complete canonical issued
  host event; `acknowledgement_hash` hashes the complete canonical ACK **payload**.
  The kernel publishes a phase only after completing its actual physical duties
  and before sending that ACK. STOP closes admission and joins entrants before
  freezing all adopted state; adoption/final PTE installation requires LIVE plus
  unchanged revision/target; reopen increments revision before reopening gates.

The nonce and every original domain/session remain owned until actual protected
retirement; unload/reload cannot reconstruct old identities. Initial host
admission requires LIVE/revision1/fence1. The source implementing this sysfs ABI
belongs to S04; absent support currently refuses production construction. No
kernel or installed module implementing it is claimed here.

The supervisor protects the exact initial measurement and native exporter/tuple
binding in exclusive `guest-admission.json`. It never reopens that file as live
authority. Refresh remeasures running notes, manifest identity, boot, nonce,
complete inventory and phase records; it does not rehash large on-disk artifacts
whose exact installed/running correspondence was established at initial admission.
Ordinary requests reuse that bounded static admission for at most five seconds
and still check the actual live native exporter/endpoint on every callback.
A VIEW_ACK reuses the owning admission's observation only when its probe
started within those five seconds and it already records that scope's
acknowledgement hash for these exact ACK bytes; otherwise it refreshes before
entering controller/service locks. Such a record still proves the acknowledged
phase: the kernel publishes it only after the phase's physical duties and
before sending the ACK; the ACK bytes bind session, scope, recall, sequence and
phase; per-domain phases are monotone within a revision. The guest advances
without a new host event only from INSTALLED_DRAIN to DRAINED (one
INSTALL_DRAIN event covers both), and its drain worker is queued only after the
host ACCEPTED the INSTALLED_DRAIN ACK. Reuse does widen one window: a fresh
probe would also catch a reboot, a module/provider-nonce/inventory change or a
fenced guest, so a reused ACK can be accepted up to five seconds after its
probe started (which is itself up to ten seconds before commit) even if the
guest changed in between. Ordinary requests already accept that window, and the
native endpoint is still checked on every callback. Resends and a second
domain's ACK of a phase therefore usually cost no SSH round trip, while an
ACK's first send usually still does (the phase is published just before it).
The physical check still binds the exact fence, phase and event hash. One Prepare has a shared
ten-second bound across all guest observers. The admission state lock is never
held across a probe: a refresh snapshots it, probes, then revalidates and
commits under it, and a separate refresh lock orders whole refreshes so that a
waiting request reuses a probe that started late enough instead of starting
another. Waiting for that lock is not cancellable; a waiter whose context
expired meanwhile returns without probing, so a dead deadline never fences a
healthy guest. The bridge runs VIEW_ACK cells on their own funded worker
(task d84), so an ACK's probe no longer holds up the guest QUERY, CANCEL,
RETIRE or VIEW_POLL cells on the control worker; a request whose own reuse
rule needs a fresh observation still waits for (and reuses) the in-flight
probe. The per-barrier SSH latency itself has no native calibration or
pressure acceptance claim.
Failures, identity changes, revision rollback and old-revision reopen fence
admission and retain obligations. The fifteen-second admission freshness limit
never retires resources. An exact old ACK retry succeeds only through the
controller's already accepted protected archive; a stale measurement cannot
authorize another physical phase. Granted-but-unproven CANCEL stays blocked;
no plain cancellation request is treated as quiescence proof.

`NewFacts` verifies the complete signed-domain/service inventory;
`Authorize` requires the private actual `Service.Execute` observation and native
recheck. Physical checks bind exact observed ACK/event/phase and the domain's own
ledger fence (`viewcontrol.DomainFence`, as the guest keeps one per mount), and complete
reservation/manifest/source obligations. Universal unadopted exclusion checks
every omitted reservation, refusing bound/frozen omissions. Initial recovery
accepts only an empty fresh controller; existing ownership requires C9.

An actual worker `ControlledCut.ViewSource` capture mints a private live service
seal over complete catalog/payload state, applied position, original journal
prefix and visibility. `VerifyControlledSource` verifies the full retained bytes
and reverifies every original prefix frame through the backing OS roots under a
nonblocking source read cut. Since te4 the service keeps a verified journal
index (`fsservice/journal_index.go`, `segment.Cursor`): each call rehashes the
raw bytes of already verified segments and decodes only appended frames; any
rewrite, truncation, reordering or bytes after a verified SEAL rerun the
complete verification. The index keeps 64 B per frame up to 65536 frames;
above that it is dropped and every call streams the journal as before. Writers/capture/flush/close hold the matching write
cut. It never queues another service request or walks FUSE paths. This is trusted
live-capture provenance, not independent historical replay. Serialized/reopened
sources lose the seal. [C9](restart.md) can recapture and reseal exact current
correspondence through the real new service worker; historical cuts still refuse. The seal
contains immutable metadata/digests, never aliases State bytes, has no global
registry, and lives/dies within the controller's existing bounded source slots.

The controller privately supplies its actual complete retained source set to
Facts, comparing every source to the raw ledger before checking it. No caller
JSON creates that provenance. `NewProducer` binds the actual supervisor, Facts,
controller and provider objects (including the provider's actual Facts owner)
and exact enrolled host endpoint signing keys.
After dispatch releases locks it verifies source/event evidence or the real
protected complete original retirement coverage, then signs the closed receipt
over original command/response hashes, cell, scope, endpoint, controller and
serving generation. All targets are CONTROLLED_LOCAL; publication remains null.
Non-authoritative status replies carry null verification. READDIR_CLEANUP is
authority reduction and creates no SOURCE/EVENT/FLOOR receipt. Only the explicit
signed1.2/1.3 family tuples can be measured; codec selection of1.3 additionally
requires its separately maintained successor implementation.

Current bridge binding accepts one actual per-scope
`controlledvalidation.Provider` as Claims and Execution. The Facts/observer can
check complete inventories, but these component tests do not assemble multiple
providers behind one endpoint. C10 must add a concrete Claims/Execution router
whose actual per-scope provider ownership is independently verifiable by the
producer; an asserted provider map, copied enrollment or a successful generic
binding callback must not broaden this check. The native endpoint remains issued
once to one bridge controller, so constructing another bridge is no substitute
for that router.

Local tests use the real maintained probe against disposable file/process
primitives, actual supervised child credentials, service/journal/controller and
provider ledgers, real producer and canonical signatures. Mount/INIT/header,
guest credentials and SSH/sysfs are declared OS/kernel primitive boundaries.
They reject altered installed/running/source/journal bytes, missing old domains,
forged ACKs, false frozen omission and old-revision reopen, and exercise complete
physical phase sequencing and original floor/lost-reply verification. They do
not establish an installed guest, native FUSE, real PTE/TLB behavior or readiness.

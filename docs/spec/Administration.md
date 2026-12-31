# Local administrative socket and status

> **What:** The local administrative socket, its protocol, status fields,
> privilege levels and admin codecs. **When:** Before changing internal/admin
> or `homelabfs status`. **Sections:** Replication lag (R21); Readiness (R22);
> Transition (W1); NFS (855); Socket and authentication; Bounded protocol
> and audit; Status semantics; Transition status fields (RC02); and 5 more. This summary is not normative; the text below decides.

Task `uq3` implements `internal/admin` and `homelabfs status --config FILE`
for the disposable CLI profile. This interface does not admit normal publication,
cluster recovery, emergency activation, membership changes, fencing, host/VM
lifecycle, history loss or snapshot restoration. Unrecognized control operations
are denied and audited, including requests from the daemon owner. The snapshot
barrier operations are admitted only with their opt-in hook
([W10](#snapshot-barrier-operations-sn08-reserved)), which only
`replication-serve` with `all_origin_snapshot_holder` sets.

The representation-only [normal3 observation codec](Normal-format.md#transport-and-observation-seams)
keeps complete origin/frontier identities and explicit unknown cuts. It is a
separate bounded schema and always carries `normal_publication:false`; the
current admin1.0 socket neither emits it nor accepts version3 requests.

## Replication lag (R21)

`admin.Config.ReplicationLag` is nil by default. Then `replication-lag` is an
unrecognized operation exactly as before: denied and audited, never answered.
With the hook set (`normalnode.Node.AdminReplicationLag`, task `7z4`), it is a
Read-level observation authorized like `status` and not audited as a control.
It takes no control fields; the reply carries `replication_lag` with
`enabled`, `passes` (finished passes, cut ones included), `cut_passes` and
`last_pass_cut` (passes cut by the pass deadline; when the last one was cut,
the entries are from an earlier pass), `earlier_unknown` (why a journal of an
earlier launch cannot be read, so the entries may lack it), `converged`, `stopped` (only when the
loop stopped; a stopped loop is never converged), `disconnected` (replica
node IDs whose session failed or could not be opened in the last uncut
pass, and in `replication-serve` those never met since its start; not converged then, nor before a pass has looked at each replica's current launch), `throttled`, `released` and one entry per
(replica lifetime, held stream): replica node and incarnation, stream origin
and journal, `owed_tail`, `through`, `received`, `first_hole`,
`frames_behind`, `bytes_behind`, `state` (UNKNOWN, BEHIND, CURRENT, HOLE,
CONFLICT, LOST or UNAVAILABLE) and `causes` (CHECKPOINT_BLOCKED)
([Replication protocol D6](Replication-protocol.md#async-delivery-wiring-r21)).
`converged` and CURRENT are durable checkpoint facts, not liveness: a
replica that went away after reaching CURRENT, with nothing new owed to it,
keeps reading CURRENT and is not listed as disconnected. A failing hook
answers "replication lag unavailable", and an observation that would exceed
the 16 KiB frame bound (roughly 35-40 entries) is refused rather than
truncated; with `all_origin_retention`, which sets the hook, it is cut and gains
[`omitted`, `retention` and `refused_copies`](Checkpoints-W3-daemon-wiring.md#observation), and [`marked_journals`](Checkpoints-W3-daemon-retention.md#what-is-whole-is-sent) while a journal on the disk is marked. It uses
the admin1.0 framing; status replies are unchanged.

## Readiness (R22)

`admin.Config.Readiness` is nil by default. Then `readiness` is an
unrecognized operation exactly as before: denied and audited, never
answered. With the hook set (`normalnode.Node.AdminReadiness`, task `8z4`),
it is a Read-level observation authorized like `status` and not audited as a
control. It takes no control fields. The reply carries `readiness` with
`enabled`, `alive` (per process; always true when the daemon answers:
waiting is not a liveness failure), the node-wide summary `state` and
`wait_reason` (`BLOCKED` if any closure is blocked, else `RECOVERING` if any
recovers or none is known, else `SERVING`; the reason names the first
non-serving closure, [Takeover R17](Takeover.md#restart-phases-and-readiness-mapping-g-05))
and one `closures` row per known closure plus the installed authority's
closure: `closure`, `installed`, `phase` (restart phase name, `UNKNOWN` for
no or an undefined status), `hold` (`""`, `WAITING`, `NEEDS_OPERATOR`,
`QUARANTINED` or `UNKNOWN`), `recovery_ready`, `serving_ready`,
`serving_admitted` (this node admits serving for the installed closure now:
ServingReady plus the session gate), `owner_origin_ready` (A could also
complete owner-origin work: B READY), and the row's `state` and
`wait_reason` (`RECOVERING`/`SERVING`/`BLOCKED`, unchanged vocabulary). An
installed closure with no reported status, which includes every closure
right after the install of a changed authority, reads `UNKNOWN` /
`unknown-status`, never serving. A failing hook answers "readiness
unavailable" (a node without the gate fails it), and an observation that
would exceed the 16 KiB frame (roughly 40 closures) is refused rather than
truncated. These are observations, not authority: no field opens a gate,
and `normal_publication` in `status` stays `false`. No daemon command sets
the hook yet (W1 wires the node side only; see below).

## Transition (W1)

`admin.Config.Transition` is nil by default. Then `transition` is an
unrecognized operation exactly as before: denied and audited, never
answered (pinned by `TestDefaultAdminOperationSetUnchanged`, which also pins
that, with no hook, `status` is the only Read-level operation and
`test-fault` the only control, as on main, and that the real `status` reply
carries no `transitions`, `readiness` or `replication_lag`). With the hook set
(`normalnode.Node.AdminTransitions`, task `zz4`) it is a Read-level
observation on the terms of `readiness`: authorized like `status`, not
audited, no control fields, "transition unavailable" for a failing hook
(a node without readiness gating fails it) and refused rather than
truncated beyond one frame. The reply carries `transitions` with `enabled`
and one `attempts` row per attempt the node attached
(`Node.AttachTransition`): `closure` plus exactly the RC02 fields below
(`state`, `wait_reason`, `transition`, `source_replica`, `bytes_remaining`,
`operator_needed`), projected from RC09's `transition.Status`.

Default taken (W1, Paul's standing rule: smallest scope, default path
unchanged): the RC02 fields go into this separate opt-in operation, not
into `VolumeStatus` as the RC02 text below planned. `status` is what the
single-node daemon zq3 tests serves; adding fields there would change its
reply. Observation only: an attached attempt's `SERVING` opens no gate and
reports no readiness.

## NFS (855)

`admin.Config.NFS` is nil by default. Then `nfs` is an unrecognized
operation exactly as before: denied and audited (`TestNFSOffByDefault`,
and in the daemon `TestNFSKeysAbsentChangeNothing`). Only `homelabfs
nfs-serve` sets the hook ([Configuration](Configuration.md)). It is then a
Read-level observation on the terms of `readiness`: authorized like
`status`, not audited, no control fields, "nfs unavailable" for a failing
hook. The reply carries `nfs`: `enabled`, `listen`, `client`,
`max_connections`, `logical_bytes`, the authority's `epoch` and `serving`,
`domain_closed` (`Authority.Quiesced`: the front end's cache domain, never a
guest's page cache) and the front end's counters (`open_connections`,
`accepted_connections`, `refused_connections` (`nfs-supervise` adds 6 a minute by its own question), `limited_connections`,
`calls`, `jukebox_replies`, `dropped_replies`), and `leaked_references`
(service references the front end failed to drop, task q55; added, no key changed). So were `root_file_id`, the inode number a client sees for the export's root, and `binary_sha256`, the digest of the program this daemon runs
(`cw3`): taken in the background once the export answers, for at most a minute, and absent until then; for good, with a warning in the log, if it could not be taken. So do `used_bytes`, `disk_bytes`, `history_disk_bytes`, `disk_age_seconds` and `host`: [what they mean](Observability-daemon-wiring.md#what-the-daemon-says-of-its-use-and-its-host). Under `nfs_csi` only, `csi` holds what [`nfs-supervise`](CSI-supervisor.md#a-daemon-that-hangs) asks. `status` is unchanged.
Observation only: no field opens a gate or moves the authority. Under `nfs_csi` alone the
Control operations [`csi-claim-provision`](CSI-records.md#provisioning-a-claim-yb5) and [`csi-refused-end`](CSI-records.md#ending-a-refused-stage-fc5) exist too. `metrics` (p15), also opt-in and Read level, may reply up to 1 MiB: [daemon wiring](Observability-daemon-wiring.md). `takeover-plan` (ad5, T3), opt-in and Read level too, so without an audit line, may take 20 s and reply up to 128 KiB, one at a time: [the plan of a takeover](Takeover/15-the-status-of-a-takeover.md#the-plan-of-a-takeover). `takeover-start` and `takeover-end` (ad5, 9e) are Control operations with audit lines and may take four minutes: [the command](Takeover/18-building-the-controller.md#9d-to-9f). Outside of a test every start is refused. `etcd-accept` (ad5, T13) is one of the same kind, for a node with the etcd gate: [the way back after a restored etcd](Takeover/08-rc01-close-and-notes.md#t2-detection).

## Replication-serve socket (155)

`homelabfs replication-serve` runs an admin socket only with
`all_origin_admin` ([Configuration](Configuration.md)); without it there is
no socket, as before. The socket is `<control_dir>/replication-admin.sock`
(one per node lifetime: the lifetime lock admits one replication-serve per
control directory), with the audit log
`<control_dir>/replication-admin.audit.jsonl`. Socket, authentication,
framing and audit are those below. Its target identities are `node_id`,
`volume_id` and, since the serve path opens no local volume, this lifetime's
incarnation as the generation. `status` names the node and no volume, but that of a [lab mount](../design/Lab-mount.md#what-a-node-says-of-its-export) (else the
serve path serves no filesystem; `enabled_faults` empty, test hooks off).
`readiness` is admitted only with `all_origin_readiness`, `transition` only with
`all_origin_transition` and [`placement`](Preferred-owner-W6-wiring.md#operator-view)
only with `all_origin_placement`; `replication-lag` only with
`all_origin_retention`, `takeover-plan` with `all_origin_takeover`, [`replica-inspect`](../design/Lab-mount.md#inspect-a-replica) with `all_origin_replica_inspect`. [A dead daemon's socket](#socket-and-authentication) is removed; anything else at its name is preserved and
refuses the start. No control is admitted but the two of a takeover, with `all_origin_takeover`, [`replica-resync`](Checkpoints.md#ask-a-replica-to-resync), with `all_origin_replica_resync`, and [`transaction`](Transactions/21-the-command.md), with `all_origin_transactions`:
`test-fault`, `formation` and every other name are denied and audited
(`TestServeAdminSocket`). The accept-loss operations are served only with
`all_origin_accept_loss` (W2), and then refused: reads find no evidence
source, and the Recovery-level ones are denied for every peer, the daemon
UID included (`TestServeAcceptLossKey`).

## Socket and authentication

Each successfully reconstructed local volume has a separate socket at
`<control_dir>/admin-<volume_id>.sock`. The control directory must be a real,
private mode 0700 directory owned by the effective daemon UID; the socket is mode
0600 and owned by that UID. Ancestor symlinks are refused. A daemon that was killed or lost its power leaves its
socket, and the next start removes it by itself, if all of this holds: it has the lock that every daemon with this socket keeps until
it has closed it (`volume.json` of the volume and the socket's audit log; for `replication-serve` `normal-journal`, exclusively);
the path is a socket of the daemon's UID, of any mode (it is set behind the bind), in that private directory; a connection to it is refused. Else it
stays and the start is refused (`existing admin socket path preserved`, with the reason, or `another process has the audit`): confirm
that no daemon owns it before you remove it. The socket's path, as
written, may have at most 103 bytes on FreeBSD and 107 on Linux; a longer one is
[refused by the commands that use it](Configuration.md#socket-path-limit) (il5).

Both server and client inspect credentials on the actual connected socket.
Linux uses `SO_PEERCRED` (UID, GID and PID); FreeBSD uses
`SOL_LOCAL/LOCAL_PEERCRED`, verifies the credential version and reads UID/GID.
This is the same kernel operation used by
[FreeBSD libc getpeereid](https://raw.githubusercontent.com/freebsd/freebsd-src/main/lib/libc/gen/getpeereid.c),
without requiring cgo. For the supported native FreeBSD amd64 14.4/15.0/15.1
ABI, the adapter also reads the actual kernel `cr_pid` union from an exactly
88-byte version-0 xucred, at byte 80. It checks returned size, group bounds and
positive PID; other releases/architectures/layouts fail closed. The official
[FreeBSD header](https://raw.githubusercontent.com/freebsd/freebsd-src/releng/15.1/sys/sys/ucred.h)
defines this process field, which x/sys's public struct hides. `CallProcess`
requires the connected server PID before sending a request. The native fault
supervisor uses it while retaining its child unreaped, binding readiness to the
actual child rather than a same-UID server claiming the same target. A JSON caller
identity, process name, requested volume or filesystem UID is never trusted as
administrative authentication. Only the daemon's effective UID is admitted here;
root is not an implicit alternate identity for a nonroot daemon.

Read, control and recovery are distinct authorization levels. An embedding
policy can further restrict the daemon UID for each level, but cannot expand
access to other UIDs. The disposable CLI admits owner status and, only when
explicitly configured, its bounded test hook. Who the recovery administrator is says
[Privilege levels and the recovery administrator](#privilege-levels-and-the-recovery-administrator-em24);
how they get in, [the entrance](../Security.md#the-recovery-administrators-entrance). File access and administrative
access are separate: the disposable data plane rejects other processes, including
same-UID clients, while its authenticated same-UID status command is allowed.

## Bounded protocol and audit

One connection carries one UTF-8, newline-terminated JSON request and one JSON
reply. Protocol version is 1; a frame is at most 16 KiB. Exact case-sensitive
field names are `version`, `operation`, `fault`, `enabled`, and the optional
`expected_node`, `expected_volume`, `expected_generation` target binding. Duplicate/unknown
fields, null values, unsupported versions, trailing JSON and malformed inputs
are refused. Status accepts no control or expected-target fields. A fault toggle requires both a
fault name and an explicit boolean, including `false` when disabling it.

The listener permits at most 16 concurrent requests and applies two-second
socket deadlines (the two CSI operations wait [longer for the claim store](CSI-records.md#provisioning-a-claim-yb5)); extra connections close immediately. Status reads an immutable
in-memory snapshot and never queues behind filesystem work. Control callbacks
are serialized and must honor their context. Local audit fsync and underlying
storage operations retain their native kernel I/O behavior; a socket timeout
alone does not cancel an already admitted control effect. After a lost reply,
inspect status/audit before retrying. There is no automatic retry of controls.

Control requests, including unsupported and unauthorized requests, produce an
audit event containing UTC time, observed peer identity, node/volume IDs,
serving generation, operation, fault arguments and outcome. Permitted hooks
first write a `requested` event, perform the toggle, then write an `applied` or
`rejected` event. A crash can leave a requested intent without a completion; it
is not proof of application or rollback. Successful controls require both events
to be synced. Failed intent logging denies the effect. A completion-log failure
returns uncertainty explicitly after the effect may have occurred.

The audit is `<control_dir>/admin-<volume_id>.audit.jsonl`, an owned, mode 0600,
singly linked regular file opened without following the final symlink. Records
append and sync; initial creation also syncs the parent directory. The file is
bounded to 4 MiB. Capacity, stat, write, short-write or sync failure permanently
poisons that open audit handle and denies every later control, even if the
underlying I/O subsequently recovers. The existing listener's status remains
available. No later append can hide an uncertain partial record behind a
successful control. Context cancellation before I/O does not poison the handle.

On open/restart, the bounded existing file must contain complete newline-terminated
UTF-8 JSON Event objects, one per line. Incomplete/corrupt records are refused
without truncation or repair, preserving the original evidence. This causes
CLI startup to fail before opening its status listener or mounting. A valid,
complete file can be reopened on a separately authorized restart after a prior
handle failure; an existing requested intent without completion remains uncertain.
This does not prove that a prior failed sync was durable or that its effect ran.
No automatic truncation, retention or rotation is supplied.

Listener shutdown drains requests and removes only its unchanged socket, then
closes the audit before backing resources are released. Mount shutdown uses normal
unmount followed by adapter drain. An uncertain
native mount or failed unmount permanently closes workload admission and retains
the admin endpoint, backing roots and volume lock in-process for inspection.
Worker state publication cannot reopen that gate. No forced cleanup, background
retry or source ownership release follows uncertainty. Admission stop is not a
drain or fence: already running work and parked lock waits can retain their
resources until the worker wakes; it does not cancel or resolve them. An embedded
`Run` caller must preserve the process for inspection or explicitly end it.

Control clients may include all three expected-target strings together. Each is
nonempty, at most 64 UTF-8 bytes, and contains no control characters. Partial,
null, duplicate, unknown-case or oversized target fields are refused. The server
compares them with its immutable actual node, volume and generation before any
effect; a mismatch is denied and audited with both requested and actual targets.
This closes the restart race between a status connection and a later control
connection. Legacy clients may omit all three fields. The native fault runner
always sends them, including to its dedicated child supervisor. It never treats
a prior status observation as authority for controlling a replacement daemon.

## Status semantics

`homelabfs status --config FILE` returns JSON with the node ID, a single local
volume, whether test hooks are enabled, and enabled test fault names. The daemon
serves only its configured volume. The client verifies the returned node/volume
against the private configuration and node manifest.

Status configuration admission retains exact schema, UUID, private file, lexical
absolute/clean path and pairwise nonoverlap checks. It inspects only the control
path/node identity and socket; it does not stat/open the volume backing path or
mountpoint. This exception is exclusive to read-only status. It permits status
from a separate process while the restricted active FUSE mount rejects that
process. Initialization, inspection and serving retain their full path checks.

Per-volume observations include:

- `state`: `RECOVERING`, `SERVING` or `BLOCKED`, from the local service gate.
- `wait_reason`: the local phase, such as `local-journal-flush`,
  `partner-protection`, `local-apply`, `authority-check` or a blocked reason.
- `source_position`: the last journal record observed/authored by this service,
  with volume, history generation, configuration, epoch and sequence. It may be
  unflushed/unprotected and is not a commit, durability or replica receipt.
- `applied_position`: the actual locally applied source record identity.
- `backing_slots`: the separate contiguous redo-slot count. It is not a source
  sequence, replicated position or client durability promise.
- `pass_overdue`: the overdue alert of the last background checksum pass:
  it took longer than its target, or its catalog check was skipped
  (it met an index commit on every attempt) in that many passes in a row
  (`storage.PassOptions.MaxCatalogSkips`, default 3; storage step S4b).
- `catalog_checks_skipped`: those consecutive skips; a completed check clears it.
- `kept_reservations`: reservation files this start or a later create [failed to remove](Durability/02-journal-verification-and-limits.md); 0 is normal. `writes_refused`, only while [the journal takes no frame since the start](Durability/03-reuse-trim-performance.md#the-undo-on-a-full-zfs-dataset): `dataset-full`, `size-mismatch` or `truncate-failed`. `history`, only with the `metrics` key: use and limits of the volume's [history](Observability.md#history-use), and its unreclaimable orphans.
- `sync_position` and `async_position`: JSON `null`. Replica progress is unknown;
  the fixture peer IDs do not establish real partner progress.
- `profile`: the explicit disposable self-client profile, and
  `normal_publication:false`, even when the local gate says `SERVING`.

Snapshots are atomically published by the service worker. Readers never access
its mutable selection/catalog directly. A long partner wait therefore preserves
last applied progress and reports the wait, without blocking status. Snapshot
publication is an observation, not distributed authority or a workload readiness
check. Startup publishes the listener only after successful local reconstruction;
failed replay preserves resources and returns an error without a status socket.
No replica source, lag estimate, remaining bytes or distributed recovery promise
is fabricated when that subsystem is absent.

## Transition status fields (RC02)

Status: specification, task `ez4` (RC02), 2026-12-12. Decided under the
owner's delegation; the owner may override. **Not emitted by `status`.**
RC09 builds these values in its `Status`; W1 (`zz4`, 2026-12-17) emits them
through the opt-in `transition` operation ([above](#transition-w1)) instead
of adding them to `VolumeStatus`, which keeps the default `status` reply
unchanged.
`state` keeps its `RECOVERING`/`SERVING`/`BLOCKED` vocabulary.

| Field | JSON | Meaning |
| --- | --- | --- |
| `wait_reason` | string | Existing field. During a transition: the phase name (`DISCOVERED` … `INSTALLING`) while it runs, or the hold reason while held (for example `report:<launch>`, `close:<domain>`, `pair-rule`, `partner-unavailable`, `origin-close`, `quarantined:<object>`; the earlier `partner-steps` hold is withdrawn by RC02b, decided 2026-12-12 under the owner's delegation, the owner may override). Empty when `SERVING` with no catch-up. |
| `transition` | object or `null` | `attempt` (UUID), `phase`, `step` (step ID such as `S4`), `hold` (`""`, `WAITING`, `NEEDS_OPERATOR`, `QUARANTINED`). `null` when no transition holds the volume. |
| `source_replica` | object or `null` | `node` and `incarnation` of the node whose bytes the current step is copying or verifying (a survey reporter, a materialization source, a catch-up sender). `null` when the step copies nothing. |
| `bytes_remaining` | integer or `null` | Bytes the current step still needs to make durable at its destination, summed from verified frame sizes. `null` when any size is unknown; never 0 for unknown. A bound for the current step only, not a time estimate. |
| `operator_needed` | boolean | `true` exactly when the hold is `NEEDS_OPERATOR` or `QUARANTINED`; then `wait_reason` names the action needed. |

These are observations, not authority: no field opens a gate, and a client
must not infer readiness from `bytes_remaining == 0`.

## Explicit test fault

The optional version-1 configuration field `enable_test_hooks` defaults to
`false`. Only the exact boolean `true` installs the test hook. There is no
environment or command-line bypass. A protocol client can send:

```json
{"version":1,"operation":"test-fault","fault":"journal-before-sync","enabled":true}
```

`journal-before-sync` returns an injected error at the existing journal
`before-sync` boundary. It neither kills a process nor modifies/deletes history.
An affected accepted operation fails and leaves the service `BLOCKED`, preserving
uncertain state. Disabling the toggle stops future injections; it does not reopen
the gate, repair history or establish the outcome of the failed operation.
Recovery requires the existing separately authorized restart/inspection process.
Faults reset to disabled on each process start, even when hooks are configured.
No shell/host/VM/fence/loss/restore hook or generic failpoint execution is exposed.

Amended by RC04 (`gz4`, 2026-12-12; decided under the owner's delegation, the
owner may override): the test-fault surface above stays free of loss hooks.
Intentional loss is the separate recovery-level
[accept-loss command](Takeover.md#accept-loss-command) (`recovery-evidence`,
`loss-preview`, `loss-approve`, `accept-loss`, `loss-status`, `loss-resume`),
with a plan, a separate approval token and the audit events defined there.
RC17 (`yz4`) implements the operation names, request type, plan, approval
and audit record (`internal/admin/loss_codec.go`) and the command logic in
`internal/recovery/loss`. W2 (task 005, 2026-12-18) serves them only on a
server whose `admin.Config.Loss` is set (`internal/admin/loss_serve.go`; on
the replication-serve socket the `all_origin_accept_loss` key). Without it
admin1.0 keeps denying and auditing them like any other unrecognized request
(`TestLossHookAbsentKeepsAdmin10`). With it, loss frames may reach 6 MiB, the
hook owns authorization and the audit (`LossEvent` lines in the same file,
which `AuditLog.RecordLine` and reopening validate), and every other
operation keeps the admin1.0 path, its 16 KiB frame bound included. Without
an EM24 policy the daemon's command admits the Read level only (no implicit
daemon UID); with `all_origin_admin_policy` the policy decides
([EW1 daemon dispatch](#ew1-daemon-dispatch)). See
[Accept-loss command](Takeover/04-rc14-rc15-rc04-accept-loss.md#w2-serving-task-005).

## Privilege levels and the recovery administrator (EM24)

Status: decision and policy type, task EM24, 2026-12-13, pre-zq3. *Decided
2026-12-13 under the owner's delegation; the owner may override.* This settles
gap G8: the section above admits only the daemon UID and denies recovery to
everyone, while [Emergency](Emergency.md#concrete-operator-interface)
(l.155–158) and [Security](../Security.md) (l.73) want a status privilege and
a separate recovery-administrator privilege checked through OS peer credentials.

- **Identity.** The recovery administrator is a dedicated local OS account,
  identified only by the kernel peer UID on the existing per-volume socket (since `o15` on
  replication-serve: on a second listener of the same server, for the reason below). No group membership (Linux `SO_PEERCRED` reports only the
  primary GID), no JSON-supplied identity. EM24 wanted no second
  socket, to keep one audit stream and one target. The entrance keeps both. It is needed because
  the existing socket lies in the daemon's private directory, which must not be opened. Remote use is SSH to that account.
- **Policy.** `internal/admin.Policy` (`homelabfs.admin-policy/1`, canonical
  JSON) holds `daemon_uid`, an approval `realm` UUID and the sorted UID sets
  `read`, `control` and `recovery`, each at most 16 entries. `Allows(peer, level)`
  is true only for a UID listed at that exact level: no implicit daemon UID,
  no implicit root, no GID match, no inheritance between levels, nothing for an
  undefined level or an invalid policy. `Policy.Authorize()` is a
  `Config.Authorize` restriction hook and cannot widen admin1.0.
- **Separation.** `control` may list only the daemon UID (the test hook).
  `recovery` must not list the daemon UID, so a process holding the daemon's
  transport or replica credentials cannot approve or apply emergency effects.
  Every `recovery` UID must also be listed in `read`, because preview and status
  are Read-level. Root is admitted only where it is listed.
- **Approver principal.** A kind-5 Approval binds `approver` as the policy
  realm plus subject `uid:<decimal uid>`, and `uid` as the same kernel UID.
  The Approval's `policy_sha256` is SHA-256 over the canonical admin policy
  bytes: the policy under which the approver was authorized. It is separate
  from the kind-2 Plan's `policy_sha256`, which keeps its Emergency-format
  meaning (the emergency policy the plan was built against,
  Emergency-format.md l.396, 1771). The two need not be equal and the guard
  does not compare them.
- **Dispatch.** Without a policy key `server.go` is unchanged: every
  operation other than `status`, `test-fault` and the opt-in observations is a
  Recovery-level request, denied and audited once. EW1 applies the policy on
  the replication-serve socket only under its keys; see below.

## Emergency administration codecs (EM24)

Status: representation only, task EM24, 2026-12-13, pre-zq3. *Decided 2026-12-13
under the owner's delegation; the owner may override.* `internal/admin/emergencyadmin/emergency_codec.go`
gives the `hfsctl emergency` contracts of
[Emergency](Emergency.md#concrete-operator-interface) (l.160–167) a request,
plan, approval and audit representation over the EM04 objects, on the model of
the [accept-loss codecs](Takeover.md#accept-loss-command). Admin1.0 dispatches
none of them: its request decoder rejects their extra fields, and a bare
operation name is denied and audited once like any unrecognized request.

| Operation | Level | Request fields (besides `version`, `operation`) |
| --- | --- | --- |
| `emergency-status` | Read | optional `transition` |
| `emergency-preview-activate` | Read | `node` (survivor), `closures`; optional `loss: true` |
| `emergency-preview-admit` | Read | `node` (peer), `closures` |
| `emergency-preview-exit` | Read | `node` (peer) |
| `emergency-approve` | Recovery | `plan`, `confirm` = `emergency <action> <first 16 hex of plan digest>` |
| `emergency-apply` | Recovery | `plan`, `approval` |
| `emergency-resume` | Recovery | `transition`; optional `approval` |

- **Approve.** Emergency.md names no approve command; the approval file that
  `apply --approval` takes is obtained through `emergency-approve`, so the
  server, not the client, fills the kernel UID, connection and window. A generic
  `--yes` or `--approved-run` is never the confirmation text.
- **Plan document** (`homelabfs.emergency-plan/1`) carries the exact kind-2
  object bytes of minor 2.0 or 2.1 (base64), its SHA-256 (the plan digest, equal
  to the ObjectRef SHA-256 an Approval names) and a summary (action, cluster,
  run, transition, generation, designated node, expected control ref, members,
  peer, scope closures) that must equal the summary decoded from the object.
  Only actions 1, 2, 3 and 5 have an hfsctl contract; revoke (4), resume (6)
  and supersede (7) plans are refused until a task defines their commands.
  `hfsctl resume` reuses the transition's original plan.
- **Approval document** (`homelabfs.emergency-approval/1`) maps field for field
  to kind 5; the subject must be `uid:<uid>`. Signature and key checks remain
  with the approval consumer (Emergency-format.md l.399, 1334).
- **Strictness.** Documents are accepted only as exact canonical bytes (sorted
  keys, no whitespace, at most 6 MiB). Requests and documents refuse duplicate
  keys and nulls at any depth, unknown or case-variant fields, trailing data, a
  present zero value and fields the operation does not take.
- **Replay.** `emergencyadmin.EmergencyApprovalGuard` admits an approval for apply or resume
  only when it binds this plan's digest and length, action, transition and
  cluster, the policy digest and realm, an approver UID listed for Recovery,
  `not_before ≤ now < not_after`, a fresh nonce and a strictly increasing
  audit ordinal. One transition binds one plan. Apply consumes a fresh approval
  once; a second apply of the transition is refused (identical retries resume).
  Resume presents the recorded approval again or a fresh approval of the same
  plan, so an expired window waits for re-approval and never widens. The
  audit ordinal increases across all transitions of one guard: approvals
  issued in order but applied out of order (T2 before T1) leave the earlier
  one refused until it is re-approved. This refuses and never widens; EW1 may
  scope the ordinal per registry or transition when it makes the guard durable. A refusal
  records nothing; a full guard refuses rather than forgets. The guard is in
  memory; durable replay state belongs to the emergency registry (EW1).
- **Audit.** `EmergencyEvent` records approve, apply and resume (status and
  preview are not audited). Outcomes are `denied`, `requested`, `applied`,
  `rejected`. Every non-denied event binds the transition, action and plan
  digest, and, except the intent of an approve, the approval digest, approver
  (realm, subject, UID) and window (Emergency.md l.180–184). An approve event's
  approver UID must be the peer's.

## EW1 daemon dispatch

Status: wired, task EW1a (l15), 2026-12-18, off by default. *Decided under
Paul's standing rule (fail closed, smallest scope, feature deferred); the
owner may override.* **Split (review round 1):** EW1 is split. l15 delivers
EW1a, this section: the EM24 policy on the replication-serve socket and the
emergency operations, all refusing every effect. The rest of the EW1 plan row
is task **e65 (EW1b)**: the fsservice local-only mutation path, the
normalnode boot gate, host emergency registry installation, the lv3
(LaunchEvidence) verifier, the activation, admission, exit and retention
controllers in the daemon, durable approval replay state and the
`EmergencyEvent` audit lines. Code: `internal/daemoncli/emergency.go`,
`internal/admin/emergency_serve.go`, `loss.Command.Policy`. Keys:
[W1 config, EW1 keys](Replication-protocol-W1-config.md#ew1-keys).

- **Policy key.** `all_origin_admin_policy` (needs `all_origin_admin`) names
  the policy file. Startup refuses unless it is a regular file (no symlink)
  owned by the daemon's effective UID with no group or other write, at most
  16 KiB of exact canonical policy bytes that validate (so `recovery` never
  lists the daemon UID), and its `daemon_uid` is the daemon's effective UID.
  The policy then narrows admin1.0 (`Config.Authorize`) and replaces the
  accept-loss command's daemon-UID rule: a peer is admitted at a level only
  when its kernel UID is listed there. Absent, nothing changes and Recovery
  stays denied to every peer.
- **Emergency key.** `all_origin_emergency` (needs the policy) sets
  `admin.Config.Emergency`. Operations `emergencyadmin` names are decoded
  strictly by it, authorized by the policy and serialized like controls when
  Recovery-level; other names keep the admin1.0 path. The daemon installs no
  host emergency registry and has no LaunchEvidence verifier, so
  `emergency-status` answers `{"registry_installed":false}`, the previews
  are refused, and `emergency-approve`, `-apply` and `-resume` write one
  `denied` admin Event (also for a listed recovery principal, whose reply
  names the missing registry) and have no effect. `EmergencyEvent` lines are
  not written until a registry is wired.
- **Reachability.** The commands that read the configuration serve the daemon UID only: they
  refuse a control directory, a socket and a server that are not the caller's own
  (`TestEmergencyClientRefusesNonOwnerSocket`). The recovery administrator, whom the policy
  never lets be the daemon UID, comes through an entrance of their own with a client of
  their own, `homelabfs recovery`, once `all_origin_admin_recovery_dir` names it
  ([the entrance](../Security.md#the-recovery-administrators-entrance), task `o15`).
  Without that key nobody reaches the Recovery level.
- **Policy file location.** The loader checks the file, not its parent
  directory: whoever can write the parent can swap the file before startup.
  Keep the policy in a root- or daemon-owned directory that no other user
  can write; the check runs at startup only.
- **CLI.** `homelabfs emergency --config FILE --status|--request FILE` (the
  `hfsctl emergency` contract; no `hfsctl` binary exists) sends one request,
  re-encoded after a strict decode, and prints the reply. Recovery-level
  operations are serialized with controls; reads are not
  (`TestEmergencyHookSerializesRecovery`).
- **Audit lines (EW1b C1).** The audit file accepts one more line kind at
  append and at reopen: an exact canonical `EmergencyEvent`, checked by a
  validator `emergencyadmin` registers. C5 writes them (apply key).
- **EW1b keys (task e65).** `all_origin_emergency_control` (C2) installs
  the enrolled registry read-only; `all_origin_emergency_boot_gate` and
  `all_origin_emergency_launch_id` (C3) run the boot gate before the
  replication listener; `all_origin_emergency_apply` (C5) adds emergency
  audit lines and the durable approval replay state. C4's verifier is a library with no daemon path yet. Rules, files, status fields and defaults:
  [Emergency daemon wiring](Emergency-daemon-wiring.md).
- **Launch ID** (owner default, 2026-12-18). The daemon takes this
  launch's ID only from `all_origin_emergency_launch_id`. With the
  boot-gate key set and the ID absent or not a nonzero lowercase UUID, the
  gate refuses the start with "no launch id configured", before any
  listener. It is never derived from the hostname, the machine ID, a PID
  or any other file.
- **Not done yet** (each fails closed today): the rest of e65 (EW1b; plan:
  [Emergency-EW1b-plan](../design/Emergency-EW1b-plan.md)).

## Snapshot barrier operations (SN08, reserved)

Status: names reserved by SN08 (2026-12-13); the four barrier operations are
served since W10 (task `t15`, 2026-12-22), off by default. *Decided under the
owner's delegation; the owner may override.* They belong to the
[barrier, hold and release protocol](Backup-policy.md#admin-barrier-operations).

`admin.Config.Snapshot` is nil by default. Then each name below is an unknown
operation: denied and audited with one `denied` event, the Read-level names
included (`TestSnapshotHookAbsentKeepsAdmin10`); with document fields such a
request is an `invalid request` without an event. With the hook
(`barrier.Service`, `internal/admin/snapshot_serve.go`) the first four rows are
served; `rollback-preview` is [refused, naming what it lacks](Backup-policy/03-stale-clients-restore-sn09-sn10.md#rollback-preview-today). `Config.BackupRelease` serves
[`backup-release`](Backup-policy.md#backup-ownership-and-release-record-kind-26) (ab5) to the policy's Recovery principals, never the daemon UID; else it is denied. `replication-serve` sets both with `all_origin_snapshot_holder`
([9b5](Backup-policy.md#daemon-wiring-decisions-9b5)); it still refuses every
barrier with `barrier-conflict`, because no configuration starts a checkpoint producer.

| Operation | Level | Audit once admitted |
| --- | --- | --- |
| `snapshot-barrier-status` | Read | none |
| `snapshot-barrier-request` | Control | `requested`, then `applied` (barrier accepted, with `set` and `phase`) or `rejected` (with the refusal reason) |
| `snapshot-hold-ack` | Control | `requested`, then `applied` or `rejected`, with `set`, `node` and `dataset` |
| `snapshot-barrier-release` | Control | `requested`, then `applied` or `rejected`, with `set` and the phase reached |
| `rollback-preview` | Read | none (`preview-unavailable` today; later writes a plan, no effect, like `loss-preview`) |
| `backup-release` | Recovery | `requested`, then `applied` or `rejected`, with `set`, `mode`, `request_sha256` and `approval_sha256` |

- **Fields.** Besides `version` and `operation`: status takes `set`; request
  takes `request` and `allowlist`; hold-ack takes `ack` (exact canonical
  document bytes, base64); release takes `set` and optional `abort`, and
  without `abort` only reports. Controls may add the expected target. A
  foreign, missing, duplicate, null or unknown field is an invalid request.
- **Frames.** These four operations use frames up to 512 KiB, because a 256 KiB
  allowlist travels with the request; `backup-release` 8 MiB, for its Recovery peers only; others 16 KiB.
- **Reply and audit.** `snapshot` holds `status` or a named `refusal`. The
  events carry `snapshot` with `set`, `phase`, `reason`, `node` and `dataset`
  as known; a failure without a named refusal has reason `error`. An abort
  is `applied` once `ABORTED` is durable, even if its pins still fail.
- **Waiting.** A request returns at once; the barrier runs under its own
  deadlines, and status never waits. `step-running` refuses a control that
  could not get the machine within 500 ms; nothing changed.

The audit is diagnostic: the authoritative state is the kind 24–26 records on
the sequencer's stream. No snapshot, hold, restore or shell hook is added to
the test-fault surface.

## Validation boundaries

The opt-in local Linux CLI integration passed on 2026-10-29 in 1.22 seconds,
including separate-process status while mounted, refusal of a foreign data-plane
client, replay and normal SIGTERM unmount. No lab/VM/host lifecycle operation ran.

Focused local tests use actual Unix sockets and kernel peer credentials, verify
read/control denial and unsupported-operation audit, malformed/oversized requests,
connection/deadline bounds, private socket/audit files, sticky audit I/O errors,
partial/corrupt audit reopen refusal without repair, audit capacity, default
disabled hooks, actual journal failure and blocked status, separate-process
status and snapshots during a waiting protocol. Race checks exercise simultaneous
status and control plus worker progress. FreeBSD compilation validates the pure
Go adapter shape, not native credential or FUSE runtime behavior. The opt-in
Linux CLI integration also requests status while the self-client mount is active;
native FreeBSD, WireGuard, replicas, recovery/failover and production publication
remain separate gates.

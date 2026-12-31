# Disposable canary backup and restore policy, part 3 of 3: Stale clients, restore routes, SN09 and SN10

> **What:** part 3 of 3 of
> [Disposable canary backup and restore policy](../Backup-policy.md), lines
> 735-1088 of the old single file, moved unchanged except rebased links (task
> v55). **When:** for stale clients after a coordination restore, restore
> routes, rollback through RESTORE_BASELINE and the SN09/SN10 decisions.
> **Sections:** Stale clients after an older coordination restore; Restore
> routes; Rollback through RESTORE_BASELINE; SN09 implementation decisions;
> W10 implementation decisions; Daemon wiring decisions (9b5); Records in A's stream and on B (bb5); SN10 implementation decisions. This summary is not normative; the text below
> decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### Stale clients after an older coordination restore

This defines "invalidate stale clients" for
[S02](../../Integration-tests.md#integration-test-matrix). A test-etcd snapshot
restore that predates the storage epochs never reopens old authority. The
first two mechanisms exist; the third is new in this spec.

1. **Promise and counter floor, and retirement at kind 19.** At startup
   each node takes the maximum of its control-root floor, the promises in
   its own streams and the etcd grant
   ([P3](../Takeover.md#where-a-participant-persists-its-promise-p1)). A
   restored etcd that reissues an older epoch's grant is below that floor,
   so every grant, acceptance, choice and receipt under it is refused.

   The floor alone closes only authorities **below** it: an epoch equal to
   the floor is the normal case of the authority the floor's transition
   installs. The restored registry keeps allocating, its first reissue
   already equals the post-rollback floor, and later ones are above it. So
   every node that installs a kind 19 also **retires the volumes of every
   predecessor authority that record names**
   ([P1d](../Takeover.md#where-a-participant-persists-its-promise-p1)): before
   the new authority counts as installed, it writes and syncs a retirement
   entry for each of those volumes in its control root. From then on it
   refuses every grant, acceptance, choice, receipt and promise under any
   authority of the predecessor generation that contains such a volume,
   whatever its epoch, across restarts (`promise.Store.Retire`; `Closed`
   and `Promise` answer `ErrRetired`). Reissues below, at and above the
   floor are therefore all refused. SN11 checks this in
   `TestS02ReissueAtOrAboveFloorRefused`, with
   `TestS02MutantWithoutRetirementRefuted` as the negative.

   Scope. A kind 19 is per closure, and one node generation is shared by
   every closure on the node. The retirement is per volume, so a closure
   that no loss record superseded keeps its authorities and promises on the
   same node and generation: it re-arms after a restart and takes a
   takeover promise as before (`TestRetireLeavesOtherClosures`).

   *Decided 2026-12-13 under the owner's delegation (task v15, scope
   revised in review round 1); the owner may override.* Rejected:
   - binding acceptance at an epoch equal to the floor to the exact
     authority hash. It closes only the point at the floor, while the
     restored registry's next reissue is above the floor and would again
     install and take promises; and a node that holds only a counter floor
     (C, D and E in S02) has no authority hash to bind to;
   - retiring the node's whole generation. It also refuses every other
     closure of that generation on the node, which no kind 19 superseded;
   - retiring by closure identity. A restored registry could reissue the
     same volumes under another closure; the volume is what the store
     already keys floors by.

   Limits. Retirement binds a node from the moment it installs the kind 19;
   a node that never learns of the kind 19 is covered by the floor only as
   far as the floor reaches, and by the exclusion that `L4` requires of
   every former launch. A control root restored to a state before the
   retirement loses the entry together with the floor; the node retires
   again when it installs or finds that kind 19 again, and until then only
   P3's startup floor protects it. The node wiring that calls `Retire` at
   install and at startup, and where a node that is neither A nor B retains
   the kind 19 for that, is W2.
2. **Registry rollback blocks a new generation.** A new recovery generation
   needs the RC17 machine, through accept-loss or the
   [rollback route](#restore-routes). Its `L2` refuses with `registry-rollback`
   unless the newly allocated serial is above `observed_max_serial`
   ([uniqueness](../Takeover.md#normal3-loss-record)). A restored registry that
   reissues an old serial is detected; it is never trusted.
3. **Client invalidation by authority (new).** A client's session, view and
   request namespace are bound to the installed authority hash and recovery
   generation. A request under a superseded authority or generation is
   refused by `authz` before path resolution. The client must remount and
   open a new session under the new authority. Old handles are not carried
   across. No merged spec binds client sessions this way yet; the nearest
   merged refusal is `authz` refusing a superseded incarnation
   (step `C2` in
   [partner-trigger step scoping](../Takeover.md#partner-trigger-step-scoping-rc02b)). The serving-path wiring (W2) implements it; SN11 checks it with
   harness glue.

### Restore routes

- **Stale single replica.** Restored bytes are only a baseline candidate.
  The replica stays recovery-only and catches up under the current authority
  through the rejoin route (RC15, `internal/recovery/rejoin`). The current
  authority, generation and pins do not change.
- **Intentional whole-closure rollback** runs through a `RESTORE_BASELINE`
  offer into the RC17 steps `L1`–`L7`, as described in
  [rollback through RESTORE_BASELINE](#rollback-through-restore_baseline).
  It writes kind 19 and a new generation. This is the "future explicit
  recovery protocol" for generation changes that
  [Checkpoints](../Checkpoints.md#authority-and-publication) leaves open.
- **Restore before serve** (SN10). Restore only into new private resources
  with publication disabled. The validator checks the seal and the set
  digest; every storage entry against the received dataset and snapshot
  GUIDs; the closure checkpoint (`checkpoint/closure.Verify`) and its
  frames; the origin streams through the cut; and the coordination export
  digest. Only then does it classify the result as one of the two routes
  above. It refuses a missing component, a GUID mismatch, a foreign run or
  cluster, and any target that is a live dataset of an admitted replica.
  Rolling back one live sibling beneath a running daemon is never a restore.

### Rollback through RESTORE_BASELINE

The RC17 machine cannot run a rollback unchanged. `loss.Preview`
(`internal/recovery/loss/plan.go`) refuses unless the evidence report is
`BLOCKED` and offers `ACCEPT_LOSS`, and the plan's cut serials must equal that
offer's. A healthy closure that is rolled back on purpose is not `BLOCKED`,
and its selected cut is the full history, not an older set's checkpoint.

Options considered:

1. **A `RESTORE_BASELINE` offer feeding the RC17 steps (chosen).** The
   evidence report already names `RESTORE_BASELINE` for `or3`. A rollback
   preview builds a plan from that offer, and `L1`–`L7` run as they do for
   accept-loss. This reuses the reservation, generation, namespace,
   exclusion, preservation and kind 19 logic, which are the safety-critical
   parts, and adds one entry point.
2. **A separate rollback machine and record.** This duplicates `L2`–`L7`
   and adds a second way to start a new generation that would need its own
   model and sim coverage. Rejected.
3. **Leave rollback as an owner decision, unavailable.** Safe, but it leaves
   S01's second half and the
   [Integration-tests](../../Integration-tests.md#integration-test-matrix) S01
   row with no defined route. This is the fallback if the owner rejects
   option 1.

*Decided 2026-12-13 under the owner's delegation; the owner may override.*
Option 1 works like this:

1. **Stop and exclude first.** The operator stops the closure and every
   former launch gets a positive exclusion route that the evidence report
   accepts (`guard-recorded-stop`, `native-vm-stop-v1` or
   `lifetime-exclusion`). No serving launch remains, so `L4` has its
   exclusions; a missing route keeps the rollback unavailable.
2. **Offer.** The report offers `RESTORE_BASELINE` only when (a) the closure has no serving launch and every former
   launch has a positive route, and (b) the restore validator (SN10) accepted
   that set into gated resources. Before SN10, `evidence.go` listed a
   `RESTORE_BASELINE` for every baseline input, without either condition;
   SN10 added both. The report does not have to be `BLOCKED`. The choice
   carries `artifact` (the recovery-set digest), `checkpoint` (the set's
   closure checkpoint digest) and `excluded_slots`: the exact count of grant
   slots above the set's floors in the surveyed streams. The count is exact
   because the closure is stopped and every stream is surveyed.
3. **Plan.** `hfsctl recovery preview rollback --closure UUID --evidence FILE
   --set DIGEST --out PLAN` (admin operation `rollback-preview`, Read level)
   writes a `homelabfs.loss-plan/1` plan whose cuts are the set's cuts, whose
   baselines are the set's checkpoint digest, whose excluded suffixes are
   every stream above the set's floors, and whose preserved copies are the
   current live trees. The plan's other fields are the same as for
   accept-loss. Not available yet:
   [what is missing](#rollback-preview-today). *Changed with `or3`:*
   `rollback-plan` adds up `excluded_slots` for
   [each authority](../../design/Rollback-in-the-daemon.md#what-is-lost-and-the-word-for-it),
   and names as preserved only the copies of which something is left out, and
   one of each directory at least. The old directories stay whole.
4. **Approve.** `hfsctl recovery approve --action restore-baseline --plan
   PLAN --confirm TEXT --out APPROVAL` sends `loss-approve` with a new
   request field `action` (`accept-loss` when absent). For
   `restore-baseline`, `loss-approve` requires the current report (the one
   the plan binds) to carry a `RESTORE_BASELINE` choice whose `checkpoint`
   equals the plan's only baseline, and copies that choice's
   `excluded_slots` into `acknowledged.excluded_slots`. `--confirm` must be
   `restore-baseline <closure-uuid> <first 16 hex of plan_sha256>`. The token
   has `action` `"restore-baseline"`.
5. **Run.** `accept-loss`, `loss-status` and `loss-resume` then run
   `L1`–`L7`, accepting either `action`. *Changed with `or3`:* a rollback
   brings its generation to `L2`, shuts the old directories in place in `L3`
   and stores no promise in `L4`.

**Source of `excluded_slots`** (decided 2026-12-13 under the owner's
delegation; the owner may override). Options: (i) the exact count in the
`RESTORE_BASELINE` choice, computed by the evidence builder (chosen: the
approver acknowledges what is really lost, as with `ACCEPT_LOSS`, whose
count is also copied from the offer per
[Takeover](../Takeover.md#rc17-implementation-decisions)); (ii) 0 with
`unknown_outcomes: true` (rejected: it acknowledges no loss while known
writes are dropped); (iii) counted by `loss-approve` from the plan's
suffixes (rejected: `loss-approve` holds only the report and the plan, not
the frames).

**RC17 changes, all for SN10** (implemented by SN10; the "Where" column
gives the pre-SN10 locations):

| Where (today) | Change |
| --- | --- |
| `loss.Preview`, `internal/recovery/loss/plan.go:104-107` (refuses unless `BLOCKED` with an `ACCEPT_LOSS` offer) | A second entry point for `rollback-preview` that takes the `RESTORE_BASELINE` choice instead. |
| `previewOffer`, `plan.go:144-167` (cuts must equal the `ACCEPT_LOSS` cuts) | For a rollback plan the cuts must equal the set's cuts and the baselines must be exactly the choice's `checkpoint`. |
| `Command.approve`, `internal/recovery/loss/command.go:139-166` (refuses without an `ACCEPT_LOSS` offer; takes `excluded_slots` from it) | Branch on the request's `action`: for `restore-baseline`, use the matching `RESTORE_BASELINE` choice and its `excluded_slots`. |
| `Approve`, `internal/recovery/loss/approval.go:26-47` (writes `Action: OpAcceptLoss` at `:36`; checks the confirm text with `CheckLossConfirm`) | Take the action as a parameter and write it into the token. |
| `LossConfirmText` and `CheckLossConfirm`, `internal/admin/loss_codec.go:69-84` (prefix `accept-loss`) | Take the action, so the prefix is `accept-loss` or `restore-baseline`. |
| `validateApproval`, `loss_codec.go:395-397` (refuses any action but `accept-loss`) | Accept `restore-baseline` as well. |
| `EvidenceChoice`, `internal/admin/evidence_codec.go:210-218` and its one-field shape check at `:580` (a `RESTORE_BASELINE` has only `artifact`) | Add `checkpoint` and `excluded_slots` to the `RESTORE_BASELINE` shape. |
| `evidence.go:288-290` (one `RESTORE_BASELINE` per baseline input) | Offer it only under the two conditions of step 2, with the count. |

`verifyApproval` and kind 19 do not change; `L1`–`L7` but for step 5.
If `L2` holds with `registry-rollback`, the closure reports `BLOCKED` with
that reason, as for accept-loss; it was already stopped in step 1, so
nothing serves while it waits. Kind 19's `UnknownOutcomes` stays 1:
outcomes of the excluded suffix are not guaranteed to clients.

<a id="rollback-preview-today"></a>**`rollback-preview` today (ab5).** There is no
preview. One that lacked a part would look complete to the operator who has to
approve the loss. These parts are missing in the daemon:

| Part | What the plan takes from it | Missing |
| --- | --- | --- |
| Evidence report of a recovery inspection | the `RESTORE_BASELINE` offer: no serving launch, every former launch excluded, `excluded_slots` | nothing hands the daemon a current report |
| Restore validation of the set | that the set restores; its checkpoint and cuts | the validator (SN10) runs in tests only |
| Survey for a rollback | present cuts, the suffixes above the set's floors, registry and configuration revisions, the new A and B | not built; the survey of fb5 serves the checkpoints and retention |

For a volume of the all-origin core whose daemons are stopped, the `rollback-*`
commands do all of this offline (`or3`):
[the commands in order](../../design/Rollback-in-the-daemon.md#the-commands-in-order).
For a running daemon `homelabfs snapshot rollback-preview --config FILE` and the admin
operation (Read, no fields, not audited) answer every request with the refusal
`preview-unavailable`, which names these parts. The command prints no plan and
exits non-zero. Nothing is inspected, written or changed. Without
`all_origin_snapshot_holder` the operation is denied and audited as before.

### SN09 implementation decisions

Status: implemented as Go and simulator code only, task SN09 (task 215),
2026-12-13, pre-zq3. Nothing is wired into the admin server, the serving path
or the lab. Each item is *decided 2026-12-13 under the owner's delegation;
the owner may override*.

- **Code.** `internal/snapshot` holds the kind 24–26 payload codecs (golden
  vectors in `testdata/`), the [pin rule](02-restore-plan-and-barrier.md#pins-of-a-set) (`snapshot.Pins`)
  and the canonical JSON codecs of the recovery-set manifest, its seal and the
  external inventory. `internal/snapshot/barrier` is the B0–B5 machine.
  `internal/admin/snapshot_codec.go` holds the operation names and levels and
  the request, allowlist, hold-ack and status documents.
- **Union registration.** Done by task `bb5`: kinds 24–26 are HFSNREC 3.4
  kinds in `internal/journal/record` (`normal_snapshot_types.go`), with the
  payload bytes of the SN09 golden vectors unchanged. A record's `Operation`
  is its set, and what it names in its own stream lies before it.
  `internal/snapshot` keeps the names and the pin rule.
- **Field presence of kind 24.** `Checkpoint`, `Cuts` and `Floors` are
  present exactly on `CUT`, `Acks` exactly on `RELEASED`, and a non-zero
  `Reason` exactly on `ABORTED`. Each deadline is 1 to its cap. The request
  also checks the 180 s whole-pause cap (`deadline-cap`), but with today's
  caps (30 000 + 30 000 + 120 000 = 180 000 ms) that check cannot fire; it
  only guards a later change of the per-phase caps.
- **Deadline encoding.** The request carries `gate_ms`, `cut_ms` and
  `hold_ms` as JSON numbers, not decimal strings: they are u32, and the
  "u64 as decimal strings" rule covers only u64 fields.
- **SNAPSHOT floor.** The floor of a stream is its `SourceCut.Anchor` in the
  captured checkpoint (the first sequence the checkpoint chain archives), so
  every frame the checkpoint references stays pinned.
- **Deadlines.** `gate_ms` runs from the durable `REQUESTED`; `cut_ms` covers
  the capture, the `CUT` write and the pin install; `hold_ms` runs from
  entering `B4`. A phase expires only when strictly more than its bound has
  passed. A gate, capture or pinner error leaves the step to be retried, and
  the deadline then aborts. A capture under another authority is never
  recorded.
- **Reopen after the end.** `RELEASED` and every `ABORTED` reopen admission
  after the terminal record is durable. If `Gate.Open` fails, the reopen
  stays pending (`ReopenPending`) and the next `Request`, `Advance`,
  `HoldAck` or `Abort` retries it first; a new request is refused with
  `barrier-busy` while it stays pending. The operation that wrote the
  terminal record does not report the `Open` failure, because the barrier
  itself has ended.
- **Status after CUT.** Once `CUT` is durable, status reports `PINNED`/`B3`
  and `pinned: true` even before the `Pinner` accepted the pins: under the
  [pin rule](02-restore-plan-and-barrier.md#pins-of-a-set) the `CUT` record is the pins' source, and every
  abort and every restart reinstalls them. `pinned` reports the rule, not the
  pin table.
- **Release order.** Replay refuses a kind 26 after a `DISCARD` or `RETIRE`
  of the same set and a second `REPLACE`, except the same payload written by
  another sequencer (ab5); `backup-release` refuses both before writing.
- **Refusals added.** `allowlist-refused` (closure, cluster, plan, allowlist
  digest, schema, or coverage of the installed authority's recovery unit:
  one `data` and one `journal` entry, or one `volume-parent`, per replica of
  each volume and one `control` entry per admitted node); `unknown-set`;
  `no-barrier` (advance with no running barrier); `malformed-document` (a
  request or hold-ack that does not decode canonically). A malformed
  hold-ack is refused without changing the barrier, because it cannot be
  attributed to an entry; every decoded ack that fails a field check
  aborts with `ack-refused`. `holder` must equal the tool identity the plan
  names, supplied to the machine by its wiring.
- **Allowlist names.** Besides the typed-tree rule, a dataset with any path
  component named `sink` is refused. This is stricter than "below the f2
  received sink" (`zdata/sink/...`) and also refuses a run dataset that
  happens to be called `sink`.
- **Manifest encoding.** `barrier` is the lowercase hex of the `RELEASED`
  record's encoded `NormalRef`, and `cuts` the sorted lowercase hex of each
  encoded `NormalCut`, so equality with the records is a byte comparison.
  The completeness sections travel as a `sections` object with exactly the
  keys `cluster`, `control`, `history`, `keys`, `oracle`, `provenance` and
  `transactions`, each a JSON object whose inner schema belongs to the
  manifest adapter. The seal `signer` is the lowercase hex SHA-256 of the raw
  Ed25519 public key. Inventory `time` is canonical RFC 3339 UTC.
- **Not implemented here.** The `I6`-equivalent closure gate (the machine
  takes a `Gate` interface; since 9b5, below); the scan of earlier sequencer
  streams by a successor A (since bb5, below); the `backup-release` operation and its
  REPLACE checks (since [ab5](02-restore-plan-and-barrier.md#backup-ownership-and-release-record-kind-26)); the admin
  server dispatch (since W10, below); the S01 and S02 sims (SN10, SN11).

### W10 implementation decisions

Status: admin operations and Linux temp-dir runs, task `t15`, 2026-12-22, off
by default; no lab run. *Decided under Paul's standing rule (fail closed,
smallest scope); the owner may override.*

- **Code.** `internal/admin/snapshot_serve.go` serves the four `snapshot-*`
  operations behind `admin.Config.Snapshot`
  ([Administration](../Administration.md#snapshot-barrier-operations-sn08-reserved));
  `barrier.Service` (`internal/snapshot/barrier/service.go`) drives the machine.
- **Driver.** One goroutine advances the barrier, so a deadline aborts without
  a client. It cannot do so while the log cannot be written: `ABORTED` must be
  durable before the reopen, so a full disk holds the pause past every
  deadline (fail closed). Record writes ignore the admin caller's
  cancellation. A failed reopen or pin install is retried after the barrier
  ended.
- **Calls that must return.** The gate close and the capture get a context
  that ends with their phase's deadline, an operator abort or a stop; they
  must honor it. `Pinner.SetPins` gets none: a pinner that blocks holds the
  machine, and neither an abort nor a stop can end it.
- **Reopen bounds.** `Gate.Open` gets at most 500 ms inside an admin call and
  at the service's start, and 60 s in the driver, which retries until it
  succeeds. A gate must be able to reopen within 60 s and accept another
  `Open` after one that was cut short.
- **Missing pins.** While the pins of an ended set are not installed, a new
  request is refused with `barrier-busy`, so no barrier runs over a gap in
  the retention table.
- **Failed record.** After a failed write or sync the log first truncates to
  its last good entry and syncs, then appends. While that fails nothing is
  written. Before, a shorter record over a longer one could make the log
  refuse to open.
- **Gate that did not drain.** An abort after a failed `Gate.Close` reopens the
  gate, because the close may already have stopped admission. Before W10 a
  gate-timeout left it closed.
- **Stop.** Closing the service writes nothing and opens no gate; the next
  open ends the set, as after a crash, and then
  reopens admission, because the gate may have outlived the service. It does
  so whenever the log holds a set, since an earlier reopen may have been
  pending. So `Open` must never end a closing that another owner holds.
- **Change of authority.** The precondition t15 set for any daemon key is met
  by [task 9b5](#daemon-wiring-decisions-9b5).
- **Not implemented here.** `backup-release` and an `hfsctl snapshot` command
  (since ab5); [`rollback-preview`](#rollback-preview-today); the lab part.

### Daemon wiring decisions (9b5)

Status: implemented and tested in process, task `9b5`, 2026-12-22, off by
default; not run on the lab. *Decided under the owner's standing rule (fail
closed, smallest scope); the owner may override.*

- **Key.** `all_origin_snapshot_holder` (needs `all_origin_admin`) names the
  hold tool and turns the barrier on for `replication-serve`. Absent, there is
  no gate, log, goroutine or served operation. `all_origin_snapshot_signer`
  (ab5) pins the seal's public key; without it every REPLACE is refused.
- **Capture.** Without `all_origin_snapshot_checkpoints`, or
  `all_origin_retirement` [in its place](../Checkpoints-W3-producer.md#a-set-beside-clients), A has no checkpoint
  producer and refuses every request with `barrier-conflict` before any effect.
  With one A refuses only while nothing is published, so before the
  first write. Tests write. What is missing:
  [Evidence for a snapshot barrier](../Checkpoints-W3-producer.md#evidence-for-a-snapshot-barrier).
- **Gate.** Admission is checked at the one place that submits to the Machine,
  inside the stream lock. A held request is answered `BUSY` and keeps its
  session, so the origins can finish what was admitted before. Holds have
  owners: `Open` ends only the barrier's. `Close` returns nil once the Machine
  has nothing queued or outstanding; a `PUBLISHED` that could not be sent
  keeps it from draining, and `gate_ms` then aborts.
- **Install hold.** Every install of an authority, the identical one and a
  failed one included, closes admission before anything else changes. It opens
  once the barrier service of that install holds the pins of every set.
- **Transition.** The authority is checked at every step, at every hold-ack
  and right before `CUT` and the choice of the end. A promise that closes it on
  A, or a transition attached over the closure that has not reached `SERVING`,
  makes A choose `ABORTED(transition)` if it has chosen no end yet. That end
  too needs [B's record](04-how-a-set-ends.md#how-a-set-ends), which B refuses once it promised the
  authority away; then only the pause ends. An install closes the service,
  which writes nothing more, and the next A ends the set (bb5).
- **Order.** Recovery installs all pins, then ends every open set, then
  reopens; if one fails, the service does not open. An abort tries its pins
  before the reopen, and a pin failure does not prolong the pause. The driver
  retries failed pins before a pending reopen.
- **Records.** In A's stream and on B, by
  [task bb5](#records-in-as-stream-and-on-b-bb5).
- **Limits.** Retention must read `snapshotServe.Pins`. It fails until the
  pins are known, from the moment a `CUT` may be durable until its pins are
  installed, and after a failed install. A result holds only for the moment of
  the call, so a release must not outlive a later `CUT`; the daemon trims
  nothing yet ([gb5](../Checkpoints-W3-daemon-wiring.md)). Transactions (r15)
  must check the same gate before they are wired.

### Records in A's stream and on B (bb5)

Status: implemented and tested in process, task `bb5`, 2026-12-22, behind the
same key; not run on the lab. *Decided under the owner's standing rule (fail
closed, smallest scope); the owner may override.*

- **Stream.** A writes kinds 24 to 26 at the next positions of its origin
  stream. After a write that may or may not be durable it appends nothing and
  decides nothing in that lifetime.
- **Book.** `control_dir/snapshot-records.log` (`internal/snapshot/book`) is
  each node's durable copy: exact frames it wrote, was sent as B or fetched
  from B, the [decisions](04-how-a-set-ends.md#how-a-set-ends), and the
  epoch and pair it last served. At start the node adds what its
  own earlier streams hold. A damaged book or stream, or a non-empty
  `snapshot-barrier.log` of 9b5, refuses the start. A torn last entry does not:
  its write never ended, so it was never confirmed, and it is dropped.
- The optional `ScanWithPinHistory` records [local doubt about snapshot pins](../Checkpoints-W3-daemon-wiring.md#the-archive-and-its-limit)
  before repair. Entry kind 5 holds eight zero bytes. It is local, adds no item
  and changes no count. Older readers refuse a marked book. Only daemon tests
  can select this scan. A mark survives exchange and reopen. It does not stop
  admission when the pair has all known items.
- Book replay leaves a damaged last entry in place until the scan. With the
  optional scan a damaged book tail first leaves a synced empty file beside
  the book, `snapshot-records.log.pin-doubt`. Its presence means doubt even
  if writing kind 5 failed. A damaged or incomplete note is repaired only
  after the book has its mark. Ordinary scans repair tails without marking.
- Missing records, a dropped tail, a damaged note, an empty book with an earlier
  own stream or recovery of an absent own record all warrant a mark. A marks
  itself before repairing B on a LOST answer. `LocalPinHistoryError` reports
  doubt without a completed opt-in scan or with a mark. With tracking enabled,
  the daemon checks for doubt before and after reading pins from the active
  service or the book. Doubt returns an error and no pins, even if the book
  recovered every known record. A clean read cannot grant a lease.
  An earlier repair, loss of all local history or a different partner's doubt
  may be invisible. Propagation and reconciliation across all replicas remain open.
- **Damage or torn.** A torn append leaves one entry, short or with a wrong
  checksum, and nothing after it. So the start is refused when more bytes
  follow than the entry's length names or than any entry has, when a whole
  entry follows, or when only the length is wrong and the rest has the right
  checksum. A last entry with damage in its body or checksum looks like a torn
  one and is dropped, although it may have been confirmed. The stream or the
  exchange brings it back. Two faults together lose it unnoticed: such damage
  to a decision on B, and the loss of A before the next exchange. The next pair
  may then end the set otherwise. A higher count would not help: written before
  the decision, a crash between the two would leave B missing a record that
  nobody has, and no service would open again.
- **Exchange.** Control kinds 12 and 13
  ([Normal format](../Normal-format/02-control-async-release-transition.md))
  on the READY session: A fetches, stores and asks for a decision; B answers.
  The Authorizer denies both without the key. **B needs the key too**: without
  it B closes the session on the first ask
  ([order of turning it on](../Configuration.md), `all_origin_snapshot_holder`).
- **Install.** The new A first exchanges all records with B, so both hold the
  union. If B says that its book lost records, A sends all of its own first
  ([rules](../Checkpoints-W3-daemon-retention.md#own-stream-evidence)). Then it installs pins, ends open sets and admits. **Until B answers,
  admission stays closed**, after every install.
- **Before an effect.** A lets B store every record before it closes the gate,
  captures, enters `HELD` and asks for a decision. Terminal records reach B
  with the next exchange; B has the decision by then. If B stays away before
  `HELD`, the phase deadline makes A choose an abort; after the last hold-ack,
  `hold_ms` does, unless A has chosen `RELEASED`.
- **Missing records.** During the exchange after an install each store names
  how many records A holds. A pair that together holds fewer than either was
  told of opens no service, and `Pins` fails. If A dies in the middle of that
  exchange, B therefore waits for A or another node with all records. Later
  stores count only what B gets, because the rest had no effect yet.
- **Lost records: the operator's way out.** If a node dies for good in the
  middle of that exchange, no later pair without it opens a service, and with
  the key on nothing is admitted.
  1. Bring that node or its disk back, if only for one exchange. This is the
     only way that keeps the sets.
  2. Otherwise turn the key off on every node and restart them. Normal writes
     run again. No snapshot pins are held any more, so treat every earlier set
     as discarded, whatever was reported for it.
  There is no supported way to turn the key on again for that closure without
  the lost records. Moving the books away is not one: a surviving record can
  follow a lost one, and that refuses the service too.
- **Several sequencers.** The records of a set are linked by `Previous`, not
  by position. Two sequencers may both end a set in the same way. A set with
  `RELEASED` and `ABORTED`, or one request with two `CUT` records, opens no
  service. A set that was requested twice, because the first `REQUESTED` record
  was not known, does: its end or its decision
  [says which request counts](04-how-a-set-ends.md#how-a-set-ends).
- **Releases (ab5).** The book also holds the
  [decisions for kind 26 records](04-how-a-set-ends.md#how-a-release-takes-effect), as
  their own item kind. A binary older than ab5 refuses a book that has one, so
  once a release was asked for, no node of the pair can go back.
- **Limits.** A set whose end was decided while A lost its session stays open
  until B answers or the next install. A new B that never got a record cannot
  tell that records exist, so a pair without a node of the old pair starts
  empty; the [takeover rules](../Takeover.md) keep one. Losing both nodes
  loses the records.
- **Growth.** The book is never trimmed. Every install fetches every item of B,
  one round trip each, before it admits anything, and every start reads all own
  earlier streams. Both grow with the number of sets ever taken. A closure with
  many sets needs trimming and a batched fetch first; neither exists.

### SN10 implementation decisions

Status: implemented as Go and simulator code only, task SN10 (task 315),
2026-12-13, pre-zq3. Nothing is wired into the admin server, the serving path
or the lab, and no restore runs on a real pool. Each item is *decided
2026-12-13 under the owner's delegation; the owner may override*.

- **Code.** `internal/snapshot/restore` is the restore-before-serve
  validator (`restore.Validate`). The RC17 change list above is implemented in
  `internal/admin` (`ActionRestoreBaseline`, the `action` request field,
  `LossActionConfirmText` and `CheckLossActionConfirm`, approvals with either
  action, and the `checkpoint` and `excluded_slots` fields of a
  `RESTORE_BASELINE` choice), `internal/recovery/evidence` (`Baseline`, offered
  only under both conditions of step 2) and `internal/recovery/loss`
  (`PreviewRollback`, `ApproveAction`, and `loss-approve` branching on the
  action). The accept-loss entry points keep their names and behaviour.
  `internal/snapshot.ManifestBarrier` and `ManifestCuts` export the manifest's
  byte bindings to the kind 24 records.
- **Order of checks.** Seal and set digest; manifest decode; allowlist digest,
  plan, run, cluster and closure; the manifest against the `CUT` and
  `RELEASED` records; one storage entry per allowlist entry and one hold-ack
  per entry (`entry_sha256`, GUIDs, snapshot name, the `CUT` ref); the
  inventory (every storage component and the coordination export
  `RECEIVED_VERIFIED`); the restored components; the route; the closure
  checkpoint (`closure.VerifyObject` against the `CUT` digest and authority),
  the source streams and `closure.VerifyFrames`; the coordination export. The
  first failure refuses with a named reason (`restore.Reason`), and the
  validator writes nothing.
- **Restored components.** Each names its allowlist node and dataset, the new
  target, the received dataset and snapshot GUIDs and whether publication is
  enabled. A target that is, lies inside or contains a live directory of any
  admitted node is refused (`live-target`); two components may not share a
  target. Publication must be disabled.
- **Streams.** The validator reads the restored journals with
  `segment.ReadOriginLocal`, the read-only verifier behind
  `segment.InspectOriginSource`, because it also needs the frames for
  `VerifyFrames`. A journal that holds a stream must verify it; at least one
  restored journal must hold each source stream from its anchor through its
  cut (`stream`). A source cut at 0 needs nothing.
- **Routes.** A restored node must have every component the allowlist lists
  for it (`missing`). Every node, while no node's daemon runs, is the rollback
  route; one node whose daemon is stopped is the rejoin route; a restored node
  whose daemon runs is `live-sibling`; a whole-closure restore while any node
  runs is `serving`; anything else is `partial`. The rejoin route covers any
  single node, not only a replica of R. The caller gives exactly one daemon
  state per allowlist node: a node without one, a repeated one or one for a
  node outside the allowlist is refused (`node-state`), because reading an
  unknown state as stopped would let a live sibling be rolled back beneath
  its daemon.
- **`excluded_slots` and suffixes.** `SNAPSHOT` floors are anchors (SN09), so
  "above the set's floors" is read as "after the set's source cut": the count
  is the grant slots after each stream's `Through` in the checkpoint, and the
  plan's suffixes are every surveyed stream with frames after its `Through`.
- **Report bytes.** The two new `RESTORE_BASELINE` keys `checkpoint` and
  `excluded_slots` are present (as `null`) in every choice of every
  `homelabfs.recovery-evidence/1` report, without a schema bump: SN08 asked
  for the fields inside schema 1, and no report is stored yet. The canonical
  bytes and digest of a pre-SN10 report therefore no longer round-trip.
- **Rollback plan inputs.** `loss.PreviewRollback` binds the baseline to the
  offer's checkpoint and the artifact to the offer, but the offer carries no
  cuts or suffixes: it checks only that the plan names at least one cut and
  trusts its caller that the cuts equal the set's `CUT` cuts and the
  suffixes match `excluded_slots`, as the validator result supplies them.
  `loss-approve` acknowledges the `excluded_slots` of the offer whose
  checkpoint is the plan's only baseline.
- **Storage and acks.** The manifest codec already refuses a repeated storage
  entry, so the validator's per-key map cannot collapse one. The validator
  matches each hold-ack's content to its storage entry and counts the
  `RELEASED` record's ack refs; it does not recompute those refs, which
  would need the ack frames, not just their decoded records.
- **Report state.** A rollback report need not be `BLOCKED`. A stopped
  closure with no other cause reports `RECOVERING`; the evidence builder still
  needs one wait reason, and the S01 sim uses `uncertain-result`.
- **Gaps.** The evidence builder takes `Validated` from its caller: nothing
  yet carries a validator result into the RC16 survey (W2). The validator
  trusts that the node states and live directories it is given are true. Catch-up after the
  rejoin route is not a new mechanism: `rejoin.Begin` refuses a node the
  current authority still names, so a restored replica catches up through the
  ordinary R15 receiver and R16 sender (in S01, a direct append of the
  current frames, see below). `backup-release` runs the seal, record, hold-ack
  and inventory checks of this validator (`restore.CheckSealed`, ab5).

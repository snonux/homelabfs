# Deterministic core simulation, part 5 of 5: Placement M01/F05 (EM18, EM21) and snapshots S01/S02

> **What:** part 5 of 5 of [Deterministic core simulation](../Simulation.md),
> lines 1745-2062 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the placement scenarios M01 and F05 and the
> snapshot scenarios S01 and S02 (SN08). **Sections:** Placement scenarios M01
> and F05 (EM18); Snapshot scenarios S01 and S02 (SN08 step lists). This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Placement scenarios M01 and F05 (EM18)

Status: scenario definitions, task `o05` (EM18 of the emergency/membership
split, nr3 strand), 2026-12-13, pre-zq3. **Implemented in the simulator**
by EM21 (task `r05`, 2026-12-13) in `internal/recovery/placement` and
`internal/replication/simtest/trace_placement_test.go`, after the EM19 model
and the EM20 record, with the limits listed under
[EM21 implementation](#em21-implementation-of-m01-and-f05). The rules they check are
[Takeover "Joint node and replica-set admission"](../Takeover.md#joint-node-and-replica-set-admission-nr3).
Simulator scenarios only: passing them is no lab evidence for the M01 or F05
[integration rows](../../Integration-tests.md#integration-test-matrix), and the
lab profiles stay unexecuted while no fourth-node fixture exists. Decided
2026-12-13 under the owner's delegation; the owner may override.

**Common setup.** Four `sim.Node`s on the seeded bus with crashable disks:
N0 = A (sequencer), N1 = B (owner partner), N2 = C (in R, also a writing
origin) and N3 = D, the **fourth node**, registered `pending`. Initially
S = R(V) = {A, B, C}. The workload mixes owner-origin writes at A, remote
writes from C and, once D is admitted, remote writes from D, with owner reads
at A. Each run covers at least 8 seeds, records one `ConcurrentTrace` and
keeps a failing seed's trace and disks. The two-volume runs add volume V2 in
the same closure with R(V2) = {A, B, C}.

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace and
every acknowledged write appears exactly once. Per closure, at most one
controller attempt is live at any step, and coordination holds exactly one
activated authority per epoch: no grant, receipt or read is ever accepted
under two configurations. Every installed pair is in the installed R of every
closure member. D serves no read and is no recovery source before `I4`
commits; C's replica copy of V never serves a read. Every origin stream the selected
cut references (C's included, after C leaves R) stays bound in the installed
manifest with its coverage and pins.

### M01: admit D, move one replica, crash during catch-up and the switch

1. **Admission.** D pending: its origin frames, catch-up requests and pair
   proposals are refused. The admit profile installs S' = S ∪ {D}; D then
   commits a remote write (D durable plus A RAM) and its reads route to A.
   D is still refused as replica, A', B' and recovery source.
2. **Move.** Plan C→D for V. Catch-up from a pinned closure checkpoint at c0
   plus the suffix, while all three origins keep writing. After `SERVING`,
   R(V) = {A, B, D}; D's durable copy equals the selected cut through b plus
   every later slot; C's replica-role receipts are refused by authority
   mismatch; C's V bytes stay pinned until protected release; C's later
   remote writes still commit.
3. **Crash points.** One run per row of the Takeover crash table: D crashes
   mid catch-up (resume, or restart in its new incarnation); the sender
   crashes (resume from the pin); A crashes during catch-up (the attempt ends;
   the crash path selects A'/B' from {B, C} with R(V) unchanged); D restarts
   after readiness (readiness voided, re-verified); D is lost for good
   after `I6` (A stays quiesced; a superseding re-install attempt with R and
   S unchanged, naming the stuck attempt in `Supersedes` and sending `I8`
   and `I3` to A and B only, is admitted despite the live attempt and
   reopens grants only at its own `V1`); A crashes
   after `I8` and after `I3` at some nodes, before `I4` (old activation; the
   crash path supersedes and selects from the old R; the unactivated
   installed authority grants nothing); a node of S' does not answer `I3`
   (`WAITING(install)`, no activation); the `I4` outcome is lost (a
   linearizable read decides); A crashes after `I4` and before `V1` (crash
   recovery takes the new activation; A'/B' from {B, D}). Every controller
   failpoint of every step in the profile resumes to the same activated
   authority and installed bytes as an uncrashed run.
4. **Two-volume closure.** Move C→D for V only: D is in R(V), not R(V2), and
   is refused as A' or B' and as a kz3 handoff target. A second move for V2
   makes D eligible.
5. **Negatives**, each with no reservation, allocation or install: X = A;
   X = B; D pending; D already in R(V); a plan that grows R(V); a stale
   authority hash or registry revision; activation with D's copy unsynced
   (crash of the copy store, then readiness and `I4` are never reached); an empty D counted as
   a recovered replica; a manifest that drops C's origin stream (refused by
   the closure checkpoint rule E6).

### F05: races on the closure reservation with the fourth node

1. **Placement versus partner replacement.** B is lost during D's catch-up:
   the `PARTNER` attempt takes priority, the placement attempt ends before
   `I6`, B' is C (from the old R), and D is never named. Variant: B is lost
   after `I6`; the `PARTNER` attempt reserves above the placement
   reservation, supersedes it, adopts A's `quiesce` gate and reopens grants
   at its own `V1`.
   The old plan is then refused (stale authority hash); a fresh plan
   succeeds.
2. **Placement versus promotion.** A crashes after `I8` and before `I4`: the
   crash path supersedes the placement attempt with a higher promise and
   activates from the old R.
3. **Two placement plans** for the same closure (C→D for V and for V2, or two
   operators): exactly one reserves; the other is refused, never merged.
4. **Admission versus placement.** A plan naming D while D's admission attempt
   is live is refused; after admission it is accepted.
5. **Placement versus workload relocation.** A kz3 handoff request during the
   move is refused while the placement attempt is live; a handoff to D after the
   one-volume move of item M01.4 is refused.
6. **No arbitrary pair.** A and B unreachable, C and D reachable: no pair
   forms from {C, D} and the closure waits; this holds both before and after
   D is in R(V).


### EM21 implementation of M01 and F05

Status: implemented, task `r05` (EM21), 2026-12-13, pre-zq3, simulator only.
`go test ./internal/recovery/placement ./internal/replication/simtest -run 'M01|F05'`
runs 18 traces on 8 seeds each at rotation 0 (the controller-failpoint sweep
runs each of the 56 `PLACEMENT` failpoints on one seed, rotating the seeds).
Harness: `placement_helpers_test.go`, `placement_catchup_test.go`. Decided
2026-12-13 under the owner's delegation; the owner may override.

**Real code under test.** The placement controller on the RC09 controller
and record store (crashable control root); the RC10 reservation and
activation on the coordination memory backend; every node's promise store;
the kind-28 graph and verifier; `transition.InstallLocal` into a floor-armed
authorizer per node; D's `receiver.Receiver` on its own crashable disk under
the staging view, staging the pinned checkpoint with the RC21 resync and
receiving the suffix from `delivery.Sender`s of A, C and E; the world's
W-slot traffic and `CheckConcurrentHistory` up to `I6`.

**Oracle.** Checked at every controller failpoint: one activated authority
per epoch, all members activated under the same authority, one reserving
attempt for the whole closure, the activated pair in R of every member, no
successor view without an activation, D in R only after D installed a move,
and `V1` only under the attempt's own activation. The history is checked at
the end of every run.

**Deviations from the common setup and harness glue.**

- The world has five machines; D and E are origins outside R from the start.
  "D pending" runs use a predecessor without D in S that exists as an object
  in coordination, promise stores and authorizers only, with a real policy
  write for D's registry admission. V2 is such an object too (no slots).
- Participants answer by direct calls and persist answers on their own
  crashable disks; control frames go to a per-node placement journal, not
  the node's origin stream.
- The sequencer has no quiesce hook: while A's gate is closed the harness
  submits nothing and counts the write as held.
- No in-place successor install exists in `sequencer.Machine`. Serving after
  `V1` is the committed view at the boundary plus harness-applied writes that
  A's installed authorizer must permit. Slots after `V1` are therefore not
  copied to D, and a catch-up under a later authority (a second move, a fresh
  plan after a partner replacement) or for V2 is a paper receipt.
- The pinned checkpoint and its policy frame are issued under the staging
  view (see Takeover, EM21 implementation decisions); the baseline artifact
  is synthetic.
- Crash-path and `PARTNER` attempts are a real reservation, a higher promise
  and an activation from the old R; RC13 runs the real controller for them.

**Per item.** M01.1, M01.2, M01.4, M01.5 and F05.1 to F05.6 run as written
with these limits: M01.2's replay verification compares D's durable head
reference per stream with the holder's last frame (`placement.Ready`; a
forged `Last` is refused against D's real copy), not every frame again, and
the per-stream cuts are read by the harness from the holders' journals, not
sent by the controller; M01.2's X fence is asserted after `I4` as: C has no
replica or recovery-source role in the successor, A, B and D cannot install
or advertise the predecessor again, and D's receiver reopened under the
successor refuses a session for C's predecessor stream and C's frame of it
(`ErrRejected`); C itself holds no promise and no R03 frame of C is sent
through an authorizer (R03 has no R-keyed role); M01.2's "every later slot"
at D and C's pins until
protected release (8r3) are not exercised; M01.4's second move and F05.1's
fresh plan use the paper catch-up (F05.1 and F05.4 stop the fresh plan after
its reservation); M01.5's unsynced copy is a lost copy store, and the
checkpoint that drops C's stream is refused at capture (its slot choices are
in no durable source) before rule E6 is reached; F05.3 runs the second plan
on a second controller store; F05.5 checks `placement.CheckHandoff`, the
rule kz3 will call; F05.6 begins an otherwise valid plan (checked valid with
the pair reachable) with A and B cut off and requires the refusal reason
`pair`, before and after the move. M01.3 covers every row of the crash table; `I7` with an
unpublished outside-origin head slot is not exercised (the quiesce lets
every issued slot publish), and D crashes as a new incarnation three times
per run, then as a staging-store crash (a `sim.Node` has 16 lifetimes).

## Snapshot scenarios S01 and S02 (SN08 step lists)

Status: step lists from task SN08, 2026-12-13, pre-zq3. *Decided 2026-12-13
under the owner's delegation; the owner may override.* S01 is implemented by
SN10 (task 315) in `internal/replication/simtest/trace_s01_test.go` on the
seed set `{1,2,3,5,8,13,21,34}`; the deviations are listed under
[S01 implementation notes](#s01-implementation-notes-sn10). SN11
implements S02 (`simtest/trace_s02_test.go`). The
protocol is the
[barrier, hold and release addendum](../Backup-policy.md#barrier-hold-and-release-protocol-sn08-addendum).
This is simulator evidence only, not lab evidence for the S01 and S02
[integration rows](../../Integration-tests.md#integration-test-matrix).

**Shared setup.** N0 = A, N1 = B, N2 = C, one closure and one volume,
S = R = {N0, N1, N2}. Each node's pool is a real directory. A test allowlist
names one data, one journal and one control entry per node (9 entries). The
external snapshot tool is harness glue: it copies each listed directory into
a snapshot directory, assigns a deterministic GUID from the seed, and sends a
hold-ack. K1 and K2 are owner-origin writes that are published and durable on
all three nodes.

### S01: restore one old replica versus intentional whole-closure rollback

1. Request a barrier for set S1. Check `B0`–`B5`: one kind 24 `REQUESTED`,
   `CUT` and `RELEASED` each on A's stream, nine kind 25 records, `SNAPSHOT`
   pins at the `CUT` floors, and admission reopened.
2. Build the manifest and inventory for S1, seal it with the test key, mark
   every component `RECEIVED_VERIFIED`, and write kind 26 REPLACE. Check that
   `BACKUP` pins now sit at the same floors and no `SNAPSHOT` pin is left.
3. Write K3 and K4 after the cut, published and durable on all three nodes.
4. **Stale replica.** Stop C. Restore C's components from S1 into new
   directories with publication disabled. The validator accepts the set and
   classifies it as the rejoin route. C catches up under the current
   authority. Oracle: C's view holds K1–K4 exactly once; the authority,
   generation and pins are unchanged; C published nothing while it was
   recovery-only.
   *With daemons (2026-12-31):* C is filled offline by
   [`disk-fill`](../../design/Fill-an-older-disk.md) and comes back over a takeover.
5. **Intentional rollback** through
   [RESTORE_BASELINE](../Backup-policy.md#rollback-through-restore_baseline).
   Stop the closure and exclude every launch with `guard-recorded-stop`
   (harness glue). Restore the whole closure from S1 into new directories on
   all three nodes; the validator accepts it. The evidence report offers
   `RESTORE_BASELINE` for S1; build the rollback plan (cut = S1's cuts,
   baseline = S1's checkpoint digest) and approve it through `loss-approve`
   with request `action` `restore-baseline` and the `restore-baseline ...`
   confirm text; the token acknowledges the choice's `excluded_slots` (2: K3 and
   K4, one grant slot each); run `L1`–`L7`. Oracle: kind 19 on new A and B, a new generation, a view holding
   K1 and K2 only, K3 and K4 in the excluded, preserved suffix and never
   replayed (`CheckHistory` over the new lineage), K3's and K4's IDs refused
   as fresh requests, and the pre-rollback trees byte-identical in their
   preserved copies. Negatives before `L1`: `loss.Preview` on the same
   non-`BLOCKED` report is refused (no `ACCEPT_LOSS` offer); no
   `RESTORE_BASELINE` is offered while one launch lacks a positive route or
   before the validator accepted the set; `loss-approve` with `action`
   `accept-loss` on the rollback plan is refused (no `ACCEPT_LOSS` offer);
   `loss-approve` with `restore-baseline` and the `accept-loss ...` confirm
   text is refused.
6. **Negatives,** each with no restore, record or pin change and the reason
   named: a missing component (one storage entry removed), a mismatched
   dataset or snapshot GUID, a foreign run UUID, a manifest whose checkpoint
   differs from the `CUT` record, a broken seal, and a restore target that is
   a live directory of an admitted replica.
7. **Barrier faults.** For each of `B1`–`B4`: a deadline expiry and a crash
   of A. Check one kind 24 `ABORTED` with the matching reason (after a crash
   written by the next A before it grants); admission reopened; pins kept
   when `CUT` was written and absent otherwise; a later hold-ack refused with
   `barrier-aborted`; no kind 26 REPLACE accepted for the set; and a DISCARD
   without an approval token refused. A repeated request with the same set
   and digest starts no second barrier; the same set with another digest is
   refused with `set-reused`.

<a id="s01-implementation-notes-sn10"></a>
**S01 implementation notes (SN10).** *Decided 2026-12-13 under the owner's
delegation; the owner may override.* The simtest world admits D and E
outside R, so the allowlist has 11 entries: the 9 above plus one `control`
entry each for D and E (the SN09 coverage rule). K1 to K4 are written by
origin D, because owner-origin writes have no origin runtime in that world.
The journal tree of A, B and C holds an origin-source copy of every closure
stream, appended from the world's durable frames. Kind 26 REPLACE is
appended to the barrier log directly, because the `backup-release` operation
(ab5) is newer than this trace. The restored C catches up by appending the current
frames to its restored copies (identical bytes are idempotent, different
bytes are refused), not through R15/R16 transport. The world's machines keep
running; "stopped" is the validator's node state. The step 5 oracle checks
kind 19 on new A and B, a view of K1 and K2 only, K3 and K4 excluded, old A's
copy refused as a returning member (`loss.CheckReturning`), tag-1 identities
barred and the preserved trees unchanged; it does not run `CheckHistory`. A
further step 6 negative removes a stream from the restored journal; others
cut a restored stream short of its cut, change the coordination export,
alter the checkpoint object, give the `CUT` and `RELEASED` records another
authority hash, and restore a forked history of the same streams whose
frames are not the slot mapping's (review round 1). Step 7
is not repeated: SN09's `internal/snapshot/barrier` `machine_test.go` and
`crash_sim_test.go` cover the barrier deadlines, crashes, late acks and set
reuse.

### S02: older coordination restore while the old members remain

1. From the S01 step 2 state, save the coordination memory backend at its
   current revision (R0). No identity-namespace serial is allocated yet.
2. Run the S01 step 5 rollback. It allocates serial 1 and generation G1 at
   `L2`, installs new authority, and moves epochs and promises above R0.
   Write K5 under G1.
3. Restore the coordination backend to R0 with a test-only revision hook,
   while N0, N1 and N2 keep their disks and control roots. The restored
   registry's serial counter is back at 0.
4. Oracle, over all eight seeds:
   - every node's startup floor stays at the post-rollback floor; a grant
     reissued from R0 is refused and no acceptance, choice or receipt is
     recorded under it. The oracle runs at three points of the restored
     registry: below the floor (R0's own state, refused by the counter
     floor `Ef`), at it (the first reissue, which with step 2's single
     allocation already equals the floor) and above it (the second
     reissue). At and above the floor the refusal is the retirement of
     the pre-rollback authority's volume that every node wrote when it
     installed G1's kind 19
     ([mechanism 1](../Backup-policy.md#stale-clients-after-an-older-coordination-restore)),
     and it still holds after every node restarts against the reissued
     grant (`TestS02ReissueAtOrAboveFloorRefused`, task v15);
   - a stale view of the pre-rollback authority cannot get a request
     accepted: the harness replays a message N0 sent under that authority
     before the rollback (a held bus message), and restarts N0 with a stale
     cached authority view; `authz` refuses both under the superseded
     authority;
   - a client bound to the pre-rollback authority is refused before path
     resolution and must remount;
   - a second rollback through `RESTORE_BASELINE` (stop, exclude, plan,
     approve) on the restored registry is reissued serial 1, which is not
     above `observed_max_serial` 1 (from G1's kind 19), so it holds at `L2`
     with `registry-rollback` and nothing after `L2` runs;
   - `loss.Preview` refuses an accept-loss plan, because the closure is not
     `BLOCKED` and nothing offers `ACCEPT_LOSS`.
5. **Negative.** A mutant that accepts a grant at the old epoch after the
   restore must be refuted by the oracle on at least one seed. A second
   mutant keeps its floor but drops its retirement entry; the oracle must
   refute it at the floor (it installs the reissued authority) and flag no
   other node.
6. **Recovery.** With the registry's serial counter moved past
   `observed_max_serial` (harness glue) and a new rollback plan approved,
   `L2` passes and a new generation G2 is installed; the authority of R0
   and of G1 is never reused.

The `Restore` action of `spec/tla/Coordination.tla` requires every
controller to be stopped. S02 restores while the nodes keep running, which
goes beyond what that model covers; the sim oracle, not the model, carries
that case.

**Linux temp-dir runs (W10, task `t15`).**
`simtest/trace_snapshot_admin_test.go` runs S01 steps 1 to 7 and S02 with the
barrier behind the real admin socket, on the real clock, and with the barrier
log and every control root in real directories; each reopen reads the log from
its file. S02 there takes S1 from that barrier: the validated set supplies the
artifact, checkpoint, cut, suffix, `excluded_slots` and restored view of the
first rollback, approved as `restore-baseline`; later rollbacks keep the
harness cut under G1. Step 7 covers `B1`, `B2` and `B4`; `B3` stays with the
barrier package's tests. The world, the gate and the snapshot tool remain
glue: no ZFS, daemon or lab evidence.

Mapping: the snapshot tool, inventory, seal key and coordination revision
hook are harness glue; the barrier machine (SN09), validator (SN10), RC15
rejoin, RC17 loss machine and coordination fake are the code under test.

# Deterministic core simulation, part 2 of 5: R10, R01/R04/R06, R07, R09 and R08 scenarios

> **What:** part 2 of 5 of [Deterministic core simulation](../Simulation.md),
> lines 477-889 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the transition crash (R10), promotion (R01, R04,
> R06), returning owner (R07), full-cluster restart (R09) and accept-loss
> (R08) scenarios. **Sections:** Transition crash scenario R10 (RC13);
> Promotion scenarios R01, R04, R06 (RC14); Returning former owner scenario
> R07 (RC15); Full-cluster restart scenario R09 (RC16); Accept-loss scenario
> R08 (RC17). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Transition crash scenario R10 (RC13)

Status: scenario definition and implementation, task `uz4` (RC13 of the
recovery split), 2026-12-12, pre-zq3. **Implemented** in
`internal/replication/simtest` (`transition.go`, `trace_transition_test.go`)
on the RC09 controller (`internal/recovery/transition`), the RC10 closure
reservation on the coord memory backend and RC11 selection. Simulator evidence
only: passing it is no lab evidence for the R10
[integration row](../../Integration-tests.md#integration-test-matrix). The
harness glue (in-process participants whose evidence digests derive from
their persisted answers, origin close as a bus cut, a simulated broker stop of
the already crashed A, the survey read straight from A's ledger and the
origins' disks, the successor's view built by applying the cut's writes to the
baseline) is listed in the `transition.go` header. RC07 promises, RC08 gates,
authz installation and RC12 materialized bytes are not exercised here.

**Setup.** The R09 world with RC08's coordination policy. A workload with
interleaved origins (the origin order rotates with the seed) runs a replied
slot, a published slot whose reply is held, and a replied slot, then a last
slot left in one of the six seeded boundary classes of the
`AllOriginRecovery*` graphs (`staged`, `decline`, `pending`, `result`,
`published`, `replied`), checked against the origin's state and A's
publication. An owner read at A is recorded, then A crashes (RAM lost, disks
intact). The controller runs on B's node with its own crashable control root,
one `SEQUENCER` or `COLD` attempt for the closure's one volume, to the
successor A' = B, B' = C. Instances: `D3`, `C1`, `C2`, `I3` at B–E; `D4`, `M2`,
`I5` at B; `C3` at A (the broker) and B–E; `S1` at A (its report from the
intact disk) and B–E, since S1 and C2 both cover each node of old S
(`Authority.Admitted` = A–E); `S2`, `M4`, `I2`, `V1` at B and C; `M3` at C
(38 instances).

**PARTNER setup (SN04, 2026-12-13).** The same workload, but B crashes (RAM
lost, disk intact) while A stays continuous, and the controller runs one
`PARTNER` attempt (the 23 RC02b steps) on A's node to the successor A' = A
(same launch), B' = C. Instances: `D3`, `D4`, `C2`, `M2`, `I6`, `I9` at A;
`M3`, `M4` at C (A does not rebuild); `I8`, `I10`, `I2`, `V1` at A and C;
`I3` at A, C, D and E (the lost B installs later through its own restart);
`I7` at the head slot's origin W when A has not published the head
(`staged`, `decline`, `pending`, `result`), otherwise no instance (21
instances with W). Its glue, listed in the `transition.go` header: `C2`
holds all traffic from B, `I7` takes W's sealed report by the second route
(the survey's RC11 selection then resolves the head), `L2` has no
owner-origin head to resolve (every slot is a W slot), and `V1` at A opens
service only after the C2 revocation, the I6 quiesce, the I8 promise at A
and C, the I9 seal and the I10 recovery at A and C (the RC02b serving gate as
an ordering check). Reads are taken at A.

**Runs.** (1) Every class over the eight seeds without a crash, for all
three triggers. (2) A crash at each controller failpoint, 104 for `SEQUENCER`
and `COLD` and 92 for `PARTNER`: control root crashed, attempt loaded under a
new controller launch, run to `SERVING`. (3) A crash at each participant
failpoint, 76 for `SEQUENCER` and `COLD` and 42 for `PARTNER` (an `I7` point
runs in an unpublished-head class). (4) A torn last record (file and
directory entry synced, body torn) at the first step of each phase (`D1`,
`C1`, `S1`, `L1`, `M1`, `I1`, `V1`) must fail closed. (5) Every class once
for `PARTNER`: exactly the RC02b steps run (never `C1`, `C3`, `S1`, `S2`,
`S4`, `S5`, `L1`, `I5`), and `I7` runs at W exactly for an unpublished head,
otherwise without an instance. The `WAITING(partner-steps)` hold is
withdrawn (SN04).

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace
(the owner read before the crash, an unavailable read at B at every restart and
before serving, the successor's reads); exactly one D2 reservation, one I4
`Activate` call that coordination commits, one simulated stop (none for
`PARTNER`) and one opening of service at the successor A (and that only
with this attempt's activation in coordination, and for `PARTNER` only after
the RC02b gate effects); no participant persists one
idempotency key twice; no lost history (a slot whose origin holds a durable
COMMIT is committed in the cut, every other slot is `NO_EFFECT`, every slot
appears once); at most one controller restart per injected crash and at most
`Backoff.Retries` waits per run. Negatives that must be caught: a committed last
slot missing after transfer (`published` and `replied`, oracle FAIL), the
assume-rollback participant (repeated side effect flagged), an I4 resend
that calls `Activate` without reading `activations/<volume>` (exactly one
blind resend: the second activation attempt is flagged and coordination
refuses it), B opening service without this attempt's activation (flagged),
A opening `PARTNER` service before `I8`–`I10` (flagged), and evidence whose
participant answer is missing (never verifies).

**Limits of the oracle.** The successor's view and the no-lost-history check
are both derived from the harness's own RC11 selection over the survey, not
from bytes the controller produced: the oracle shows the RC11 cut is right
and that the controller opens service only after activation, but a
controller completing `L2`/`M2` with a wrong cut digest would not be caught
here. The workload's slots come from rotating origins but run one after
another; no two origins have slots in flight at the same time.

Decisions (each **decided 2026-12-12 under the owner's delegation; the owner
may override**):

- **One in-flight class per run.** A holds one outstanding slot and grants no
  later slot until the earlier one's result is protected, so a single A crash
  cannot leave unresolved slots of all six classes at once. Each run leaves
  its last slot in one class; earlier slots are replied or published with the
  reply lost; all six classes appear across the runs, as in the six seeded
  graphs. Selection classifies with publication and reply as No (RC11), so
  `published` and `replied` resolve as committed like `result`.
- **Participant failpoint names.** The two participant failpoints are named
  per instance, `<ID>.participant-after-persist/<node>` and
  `<ID>.participant-after-ack/<node>`. After-persist loses the reply (the
  controller resends the identical request without restarting); after-ack
  delivers the acknowledgement, then the participant's RAM is lost (only its
  synced answer survives for re-verification).
- **Point × class coverage.** Failpoint `i` runs class `i mod 6` on seed
  `i mod 8`, so every class and every seed meets many points; the full
  product (failpoints × classes × seeds) is not run.
- **Bounded restarts.** "Bounded" is exactly one controller restart per
  injected controller crash, none per participant crash, and at most
  `Backoff.Retries` backoff waits per run.
- **Torn tail.** A torn last controller record ends the attempt there:
  `Load` fails closed (`ErrCorrupt`), nothing further is activated or served,
  and the closure stays unavailable (operator action; no automatic repair).

## Promotion scenarios R01, R04, R06 (RC14)

Status: scenario definition and implementation, task `vz4` (RC14 of the
recovery split), 2026-12-12, pre-zq3. **Implemented** in
`internal/replication/simtest/trace_promotion_test.go` on
`internal/recovery/promotion`, RC11 selection, `delivery.Derive` and, for the
crash path, the RC13 controller harness. Simulator evidence only: passing it
is no lab evidence for the R01, R04 or R06
[integration rows](../../Integration-tests.md#integration-test-matrix). The
decisions it implements are in
[Takeover](../Takeover.md#rc14-promotion-decisions).

**Glue.** As in RC13, the survey reads A's synced ledger and each live
origin's durable frames directly, and A's own sealed report names a
recovery-only launch of A's node. `M2`/`M3` and every catch-up write the
planned frames to a per-node crashable copy store; a receipt is read back
after a crash of that store, so an unsynced copy is never durable, and an
origin's own stream counts from its origin disk. The successor's view is the
baseline with the cut's committed writes applied. The simtest memory
recipients each follow one chain of slots from the baseline (B owner slots
only, A W slots only), so one world runs owner slots or W slots, never both.
After a partner install, the owner glue still binds M to machine B, so
owner-origin service with B' RAM is not modelled; the gate opening is.

**Role rotation and shared hosts (SN02).** A simtest `Host` owns the five
machines (`sim.Node`s with their crashable disks) and one bus; each closure
is a `World` on it with its own volume, authority, A, B, origins and
history, and a `Rotation` that places its roles on the host's machines.
`Rotate(k)` cycles A, B and C over the three replica machines (rotation `k`
puts A on machine `k`); D and E stay on machines 3 and 4. Rotation 0 of the
first closure is the historical single world, bit for bit: same identities,
same bus order per seed. A machine crash or restart is the host's, so it
hits every closure the machine serves, and a restart re-arms the role the
machine plays in each closure. The bus keeps one FIFO queue per (sender
machine, receiver machine, class, closure) and one seeded link choice for
all closures; faults, held messages and the delivered, refused and failed
logs belong to each closure, so a closure's fault never parks another's
traffic. Decided 2026-12-13 under the owner's delegation; the owner may
override: rotations are the three cyclic A/B/C placements (D and E are
symmetric origins outside R and are not rotated), and faults are
closure-scoped because the RC13 and fence harnesses name roles, not
machines.

**R01, owner-origin.** One owner write, then A crashes in one of three
classes: after its durable COMMIT with B's CHOICE acceptance held
(`commit-accept`), after B's RESULT acceptance is held (`result-accept`), or
after A replied (`replied`); eight seeds each in each of the three rotations
(so each replica machine is once the crashed A, the A' and the B'). `Choose` must pick the former B
(intact RAM) as A' over C, whose coverage is longer, and C as B'. `PlanTail`
merges A's disk with B's acceptances and the A frames they name. B''s first
copy is not synced and crashes: `TailPersisted` and `Serve` refuse, and a read
at B is unavailable. After the resend both receipts cover the plan; the
successor's read at B shows the owner write; no lost history.

**R01, remote W.** RC13 classes `pending` and `result` on eight seeds and
three rotations: B
holds no frame and no acceptance for W's slots, `Choose` gives (B, C), and the
real controller runs to `SERVING` with the RC13 oracle (`served`).

**R04.** Every RC13 class on eight seeds and three rotations, A crashed. A preference for D
(outside R) or A (replaced) is refused; a preference for C gives A' = C,
B' = B. Reads at C stay unavailable while C holds only its own stream, after
a partial fetch, while B' lacks the graph and before C applied the cut; each
step is checked against the reason `Serve` gives. Fetch plans come from the
survey sources and `delivery.Derive` (no checkpoint: everything foreign is
fetched). Then the successor reads at C; RC13's cut and the no-lost-history
check agree.

**R06.** One world per seed, lost VM and head variant: one host carries three
closures at rotations 0, 1 and 2, so the closures have three different A on
shared machines, disks and bus. Each replica machine is the lost VM once.
`Assess` over the closures' installed roles must give one closure the crash
path (the VM is its A), one delivery only (its C) and one the partner
profile (its B). The replica and partner closures seed their work first;
then the crash closure's RC13 harness crashes its A, the single VM fault,
which takes down that machine in all three closures. The crash closure runs
the RC13 controller (class `result`) to `SERVING`; the replica closure's D
and E writes keep completing while `Derive` keeps C's obligations owed; the
partner closure has lost B either after a published W slot (owner-origin
requests queue, D and E writes complete) or behind an owner head slot whose
RESULT acceptance died with B (`HeadOwnerResult`: every grant queues).
`Choose` picks B' = C without A and the revoked launch, C catches up through
`PlanFetch`, the old launch and (behind the unretained head) a B' without the
head are refused, and only the install opens the gate. Every closure's
history passes `CheckConcurrentHistory`.

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace,
including the unavailable reads and the queued calls (pending, never
replied). Negatives that must be caught: an acknowledged owner write missing
from the successor's view (R01 `replied`, oracle FAIL) and a lagging A'
serving only its own state (R04, oracle FAIL); the package tests cover the
refusals (ineligible or refused preference, foreign or conflicting tail,
short receipts, missing fetch source, gate order).

**Limits.** Owner and W slots never interleave in one world (glue above), so
the R06 crash closure carries no owner slot and the replica closure no owner
write. The R06 closures share machines, disks and the bus, but each keeps its
own coordination fake and history, and the bus is not `sim.Network`.
Owner-origin service after the partner
install, the `PARTNER` controller steps `I6`–`I10` and `V1`'s publication of
an unretained head are not exercised.

write. The three closures share no machine state: the "one VM" is the
`Assess` input, not a shared fault. Owner-origin service after the partner
install and `V1`'s publication of an unretained head are not exercised; the
`PARTNER` controller steps `I6`–`I10` run only in R10 (SN04), with
in-process glue participants.

## Returning former owner scenario R07 (RC15)

Status: scenario definition and implementation, task `wz4` (RC15 of the
recovery split), 2026-12-12, pre-zq3. **Implemented** in
`internal/replication/simtest/trace_rejoin_test.go` on the RC13 harness, the
real `internal/recovery/rejoin` machine, `segment.QuarantineOriginSuffix`, the
R15 receiver and the R16 sender. Simulator evidence only, no lab evidence for
the R07 [integration row](../../Integration-tests.md#integration-test-matrix).
Glue: the manifest view is the harness's own RC11 selection over the survey;
the senders reach A's receiver by direct calls; the successor serves through
the RC13 glue. **Limitation:** catch-up covers the predecessor history only,
under the predecessor binding `HistoryBinding` derives from the successor
attempt's predecessor hashes. The successor writes nothing after activation,
and a receiver bound to the successor refuses predecessor-epoch streams (run
4), so "catch-up from current authority" for successor-configuration streams
and post-activation writes is not exercised; W1 closes it. **W1 (`zz4`,
2026-12-17; rechecked by task 355, 2026-12-18): still deferred**, recorded in
[Replication-protocol.md "W1 wiring"](../Replication-protocol.md#w1-wiring-first-slice):
no successor writes after activation in the real daemon either (the serve
path, on an empty baseline, refuses every REQUEST, G-09, or with
`all_origin_client_io` a new authority over written data), so there is no
successor-configuration stream to catch up from. Task 255 routes a
transition's I3 through `Replication.Install`, but no daemon path builds
that participant or runs a controller. Task 355's restart driver does not
change this: by G-12 a restarted A or B only reports its transition hold
(WAITING(sequencer-transition) or WAITING(partner-transition)), and the
`7r3` machine, for a node that is neither, is a restart under a continuous A
(RC15 "Entry": not a rejoin) and is deferred in the daemon. It moves to the W1 slice that serves successor
writes and runs a transition in the daemon.

**Setup.** The R10 world for one seeded class runs one `SEQUENCER` attempt to
`SERVING` (A' = B, B' = C) with the full R10 oracle. The former A restarts in
a new launch, finds the successor's activation in coordination and enters
`RECOVERING`. In the torn variant a half frame at the next position of A's
old stream (file and directory synced) stands for a crash inside an append.

**Runs.** (1) Every class over the eight seeds: classify A's old ledger
stream, refuse failback, preserve, catch up, refuse failback again, admit A
as B' only after catch-up. `staged` must leave a divergent complete suffix
(A's PREPARED acceptance of the slot resolved NO_EFFECT by closed absence);
every other class, `decline` included, keeps every frame. (2) Torn variant for
`staged`, `pending` and `replied` over four seeds: the torn frame is divergent
(no retained assertion reaches it) and is preserved too. (3) Negative: the
torn variant with a retained assertion that reaches the torn frame is
`CONFLICT`: the rejoin quarantines, moves nothing, never catches up and
cannot be B'. (4) Successor binding: a receiver bound to the successor
authority refuses A's old stream as its own, and with an own stream at the
successor's epoch refuses the predecessor-epoch origin frames; the successor
authority is refused as the predecessor binding in every run.

**Oracle at every run.** Per frame: a selected grant and evidence of a slot
resolved by an adopted COMMIT or DECLINE are `REQUIRED_SOURCE`, evidence of a
closed-absence slot is `DIVERGENT_SUFFIX`; the evidence files hold the exact
original bytes and the stream holds exactly the kept prefix; after catch-up A's
copy of every origin stream holds the origin's whole durable stream with a
matching durable checkpoint, and every frame after the kept prefix is a
checkpoint created by the new launch (never a divergent frame concatenated
back); A records an unavailable read at every state and never serves;
`Eligible(A)`, a pair naming A as A' and `CheckPair` are refused and
coordination still holds the successor's single activation; the successor
still serves, no lost history, and `CheckConcurrentHistory` passes on the
whole trace.

## Full-cluster restart scenario R09 (RC16)

Status: scenario implementation, task `xz4` (RC16 of the recovery split),
2026-12-12, pre-zq3. **Implemented** in `internal/replication/simtest`
(`fullrestart.go`, `trace_fullrestart_test.go`). It runs the RC16 survey
(`internal/recovery/fullrestart` over RC11 selection) and the RC04 evidence
report (`internal/recovery/evidence`, `internal/admin/evidence_codec.go`).
The step list is
[Takeover.md "R08 and R09 simulation step lists"](../Takeover.md#r08-and-r09-simulation-step-lists).
This is simulator evidence only. Passing it is no lab evidence for the R09
[integration row](../../Integration-tests.md#integration-test-matrix).

**Setup.** The RC13 world and workload: interleaved origins C, D and E, with
the last slot left in one of the six boundary classes. Before the crash, the
RC13 survey's cut digest and each call's committed state are recorded. Then
all five nodes crash at once (RAM lost, disks intact). The sim host reboots,
which changes the sim broker's host boot ID. Each node restarts once, in an
order that rotates across the 48 worlds (6 classes × 8 seeds), and its
intact disk is read into one contribution: A's durable ledger (grants,
frontier, coverage) and sealed report, or an origin's durable choices,
results, coverage and sealed report. The sim broker enrolls all five nodes
and records every launch with its host boot ID.

**Runs.** (1) All 120 restart orders on fresh surveys. After every boot but
the last, the closure must be `RECOVERING` with `missing-report`, and every
booted node must be `RECOVERING`. Along the first order, B's reads are
recorded as unavailable. After the last boot, the closure must be
`SELECTED` without approval, with one cut digest across all orders that
equals the RC13 survey's digest. D must hold a durable COMMIT that no other
disk holds. (2) Delayed A: B–E boot, the bound elapses, and the closure is
`BLOCKED` with `missing-report`, `issued_through` `null` and
`unknown_outcomes` true. A's return then selects the same cut. (3) The
guard registry is restored from an older copy: with every report present,
the closure is `BLOCKED` with `exclusion-unproven` and all five launches
are unexcluded. (4) D never returns: the closure is `BLOCKED` with
`missing-report`, and the report decodes under
`homelabfs.recovery-evidence/1` with D `MISSING` and `unknown_outcomes` true.
(5) Negative: serving from the first two nodes up (A and B, with every
unreported slot `NO_EFFECT`) loses acknowledged writes. The preservation
check catches it, and the survey does not select from those two nodes.

**Oracle.** `CheckConcurrentHistory` passes on the whole trace: the owner read
before the crash, the unavailable reads while the survey runs, and B's
successor read of the baseline plus the selected cut. Every call must appear
in the cut exactly once, committed exactly when its origin had durably
committed it before the crash. That keeps every acknowledged write.

The `fullrestart` package's own tests run the two-closure case (A = N0 and
A = N1, S = {N0, N1, N2, W}, R = {N0, N1, N2}) on pure fixtures over all 24
restart orders. They also cover the delayed owner, the restored registry,
W missing, W replaced by an accepted equivalent (still `uncertain-result`,
because an equivalent never proves absence), the first two nodes up, a
contradiction, and each exclusion route with its negatives.

Decisions (each **decided 2026-12-12 under the owner's delegation; the owner
may override**):

- **World mapping.** N0 = A, N1 = B and N2 = C form R. W = D is the outside
  origin, and E is a second outside origin, so S has five members and all
  5! = 120 orders run, a superset of the spec's 24. The simtest world has
  one closure. The second closure (A = N1) runs only on the pure
  `fullrestart` fixtures.
- **Boundary classes.** One class is seeded per world, as in RC13: A grants
  no later slot until the earlier one's result is protected. The 48 worlds
  cover all six classes.
- **Replayed boots.** A node's contribution depends only on its own intact
  disk. So each world restarts its nodes physically once, in a rotating
  order, and replays the boots in all 120 orders into fresh coordinators.
- **Reports.** Sealed reports are built from the durable frames as in the
  RC13 survey (harness glue): `COMPLETE` when the origin chose anything,
  issued through its last grant on A's durable ledger. A and B issued
  nothing as origins, so they report `SEALED_EMPTY`.
- **Not rerun.** `MATERIALIZING`, `INSTALLING` and the controller belong to
  the RC13 driver. B's successor view is the baseline plus the cut, applied
  by the harness. The oracle bounds a trace to 16 reads, so gated reads are
  recorded along one order only.

## Accept-loss scenario R08 (RC17)

Status: scenario implementation, task `yz4` (RC17 of the recovery split),
2026-12-12, pre-zq3. **Implemented** in `internal/recovery/loss`
(`r08_world_test.go`, `r08_test.go`). It runs the RC16 survey
(`internal/recovery/fullrestart`) for the block and the RC17 machine for the
loss. The step list is
[Takeover.md "R08 and R09 simulation step lists"](../Takeover.md#r08-and-r09-simulation-step-lists).
This is simulator evidence only, not lab evidence for the R08
[integration row](../../Integration-tests.md#integration-test-matrix).

**Setup.** N0 = A, N1 = B, N2 = C, one closure and volume, S = R = {N0, N1,
N2}. Each node's pool is a real directory. K1 and K2 are owner-origin writes
on A's stream, durable on B and C; K3 is on A's disk only. A's pool is then
destroyed and the sim host reboots: the sim launch guard records every old
launch under the old host boot ID. All three nodes cold-boot into the survey
(A with an empty disk) and the survey bound elapses.

**Runs.** (1) Block: `BLOCKED` with `missing-report`, old A `MISSING`, all
three launches excluded by `host-boot-succession`, `unknown_outcomes` true
and no decided slot. With RC17's offer the report lists `WAIT` and then
`ACCEPT_LOSS` (cut serial 2, A's stream after sequence 4). 1000 re-evaluations
stay `BLOCKED` with nothing reserved, preserved or audited. (2) Negatives
before `L2`, each with no allocation, hold, preservation, promise, fence,
record, install or step-store entry: a Read-level peer and an unknown
operation (one `denied` event each); an admitted peer applying without an
approval, with an approval for another plan or for a changed plan of the same
transition, after the evidence changed, with wrong `--confirm` text, with
`--approved-run`, with a stale registry revision, with an emergency intent
before `L1`, or resuming an unknown attempt (`requested`, `rejected`). (3)
Holds after `L2`, with the reservation and `loss_hold` kept and no later
effect: an emergency intent after `L2` (held at `L3`; the hold is terminal
for the attempt, so a resume with the same plan and approval is rejected
while the emergency runs and after it ends), an etcd rollback that reissues
serial 1 against `observed_max_serial` 3 or 1 (held at `L2`, also on resume,
with no second allocation), an emergency member at an
unchanged revision (refused at `L1`), an unreadable emergency registry (waits,
then resumes), and a guard registry restored after `L3` (held at `L4` with
`exclusion-unproven` before any promise or fence, then resumes). (4) A
controller crash after the intent and after the completion of each of
`L1`–`L7`: the resumed attempt serves, allocates one generation and one
serial, removes the `loss_hold` and writes the same kind-19 bytes as an
uncrashed run. A resume after `L3` with junk bytes, another plan's approval
or a fresh approval of the same plan is rejected with nothing after `L3`. (5) The approved plan through the command: `requested` then
`applied` at `L7`; the preserved copies are byte-identical to their pre-loss
bytes and the old copies are no longer live; kind 19 on new A and B is
identical and passes `VerifyNormalLoss`; the new generation differs from the
old; K3's tag-1 ID is barred, a tag-2 ID in the new namespace is admitted, and
the same serial under another generation is barred; the new-generation view
on A and B holds K1 and K2; K3 lies in the excluded suffix and is never
aborted; old A's reappearing frames from the suffix are quarantined, and
history inside the cut is not refused.

Mapping (decided 2026-12-12 under the owner's delegation; the owner may
override): the survey runs on pure fixtures, not the RC13 simtest world, and
the materializer, recorder, installer and promise stores are harness glue
over the pool directories.


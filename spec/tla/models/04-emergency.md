# Fixed-owner replication model, part 4 of 6: Emergency activation and exit (nx3), EM10 and EM19

> **What:** part 4 of 6 of [Fixed-owner replication model](../README.md),
> lines 925-1305 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the emergency model, its all-origin entry and exit
> (EM10) and the fourth-node placement transition (EM19). **Sections:** State,
> faults and assumptions; Invariants, mutations and witnesses; Recorded
> emergency verification; All-origin entry and exit (EmergencyAllOrigin.tla,
> EM10); Placement transition with a fourth node (Placement.tla, EM19). This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Emergency activation and exit (`nx3`)

`Emergency.tla` checks the single cluster-wide state in
[Emergency.md](../../../docs/spec/Emergency.md) and the singleton/frontier and exit
contracts in [Emergency-format.md](../../../docs/spec/Emergency-format.md). It is
TLC-only evidence; it supplies no emergency implementation or infrastructure
permission. Run these targets sequentially:

```sh
mage tlaEmergency
mage tlaEmergencyNegative
mage tlaEmergencyCoverage
```

Every emergency invocation verifies the pinned TLC 1.8.0 jar above and retains
private module/configuration snapshots, hashes, `argv.txt`, `bounds.txt`, output,
checker metadata and an explicit `exit.txt` below `.cache/tla/`. Each profile has
one CPU/worker, 512 MiB heap and a three-minute wall limit. A killed, timed-out,
syntax-failing or incompletely explored positive graph is a failure. There is no
depth/state constraint or symmetry reduction hiding reachable boundary states.
The finite model bounds, rather than an exploration cutoff, bound its state.

### State, faults and assumptions

The integrated graph contains three enrolled nodes A/B/C, two members x/y of one
complete dependency closure, one initial normal generation/configuration/history
vector, one emergency activation and its explicit exit. Two independently
approved plans designate A or B and compete against the same exact predecessor.
Three invalid plans separately carry a different predecessor history, reused
generation/transition IDs, or mismatching approved canonical bytes. Identity and
digest symbols stand for exact bytes, not ordered UUIDs, timestamps or a hash
implementation. Exit retains the emergency generation and binds a distinct exit
transition, exact predecessor, complete configuration/history and final-cut vector.
There is no bound-independent proof of repeated generation allocation.

`BeginCAS`, external frontier publication and host CURRENT publication are
separately scheduled. A durable pending operation excludes a competing runner.
Registry crash can occur between any of them; a restored genesis CURRENT cannot
lower the independent enrolled frontier. Exact reconciliation can resume its
published candidate. Losing that independent continuity permanently blocks all
fresh registry/launch/publication authority in this graph; it is not repaired by
restarting a process, resetting an etcd revision or making another registry copy.
The model assumes one authenticated enrolled registry/lock and independently
retained frontier. It does not implement their storage isolation, signatures,
OS credentials, approval windows or byte codec. Rejection observations retain
only invalid-versus-conflicting categories; the exact per-plan comparisons are
still evaluated separately on every attempted CAS.

Old launches initially retain real read/cache rights, one normal writer/owner,
and normal rejoin eligibility. Intent alone does not atomically revoke them.
Each launch independently progresses through durable inhibition, positively
supervised stop, durable exact-launch attestation and controller receipt. All
three old domains, including the designated survivor's previous domain, must be
excluded. Historical inhibition/stop/acknowledgement oracles check that restart
and restored CURRENT never remove facts. Stop represents the successful
`native-vm-stop-v1` contract; failed/hung/unreachable stop is arbitrary stuttering,
not timeout-based exclusion. Its ACPI/broker/kernel implementation is unproved.

Fresh launches separately bind the winning intent, designated versus
recovery-only role, exact registry pointers/continuity, incarnation and every
prior launch's retained stop/inhibition evidence. Gates for reads, writes,
ownership and rejoin are actual per-node state. A named peer can copy/replay and
report recovery receipts while remaining barred from workload/normal roles.
Its initial grant binds the prospective incarnation. After a crash, durable
old-grant revocation and a separate manual fresh grant precede relaunch; changing
a handshake incarnation cannot inherit or edit the old grant. Grant creation
and revocation each abstract one successful authenticated durable registry CAS;
their internal record/pointer writes are not separately refined here.
The third node stays barred and its offline obligation stays pinned after exit.
There is no membership removal, fourth-node replacement or automatic failback.
The all-origin entry and exit composition (outside origin W, issued-grant
frontier, W+A / A+B exit) is checked separately by `EmergencyAllOrigin.tla`
below.

`EmergencySafety` permits zero crashes. `EmergencyFaults` permits **at most one**
optional fault in total: registry crash (optionally restoring genesis CURRENT),
controller crash, crash of either freshly launched node, or permanent loss of
registry continuity. Each can occur at every enabled transition edge. A crashed
launch can receive a positive stopped-domain attestation and a fresh recovery
launch; each node's incarnation is bounded by old 0 and fresh 1/2. Durable graphs,
mode requirements and historical facts survive, while live installation/cache
readiness and receipts are invalidated. Controller receipt loss is separate from
retained host attestations. Multiple independent crash combinations, storage
loss and continuity reconstruction are outside these checked bounds. Crash or
maintenance after completed exit is outside this transition system.

The old graph contains a protected ordinary COMMIT, transaction COMMIT, exact
claim/binding/result, retirement/rejection mappings and foreign home. Selection
must preserve all of it; no missing-partner ABORT is invented. Symbolic complete
graphs stand for verified payload/redo/anchor/home dependencies; this model does
not re-prove transaction consensus, dependency discovery, directory operations,
loss selection/identity namespaces, checksums or arbitrary graph corruption.
One new emergency request progresses separately through protected claim, local
COMMIT sync, acknowledged durable result and optional terminal retirement. Its
historical chosen/acknowledged/retired oracles cannot be used as recovery sources.
Retries consult retained operational identity state before any new execution.

Each x/y copy, installation and per-node cache barrier is independently
scheduled. Activation needs the complete survivor vector. This bound schedules
peer catch-up at the frozen final cut, and survivor replay after restart; it
abstracts background streaming of intermediate cuts while writes continue.
The survivor's finite accepted work must finish before that cut is captured.
Both actual prospective nodes durably copy/install the complete cut, report
incarnation-bound receipts and independently install `NORMAL_REQUIRED` before
exit CAS. Coordination reconstruction is a separate required action; its one bit
means successful exact new-lineage validation, not trust in an old etcd quorum.

Immutable exit receipts survive a subsequent crash; live readiness does not.
A published durable exit certificate is not an assertion that both processes
remain running forever. Actual gate release revalidates the entire pair's fresh
readiness/receipts, normal requirement, coordination and registry continuity.
A crash after partial `NORMAL_REQUIRED` can leave this bound permanently gated;
there is no automatic local-only fallback. The model checks safety and concrete
reachability, with no fairness, eventual-exit or finite-latency claim. Capacity,
archive verification, arbitrary GC/checkpoint replacement, normal operations
after exit, FUSE/cache capabilities and runtime fence progress remain separate
implementation/model/runtime obligations.

### Invariants, mutations and witnesses

`RegistrySafety` checks one authorized emergency intent, exact predecessor and
fresh identities/approved bytes, role/designation/registry binding at each fresh
launch, and permanent prior-launch exclusion. `DurableFacts` checks independent
historical inhibition/stop/attestation facts. `Preservation` checks selected old
COMMIT/claim/result/retirement/home evidence, new protected/acknowledged outcomes,
terminal retirement and absence of duplicate retry execution. `AdmissionSafety`
checks every node's read/write/ownership/rejoin gates, no normal role before exit,
and no regression from `NORMAL_REQUIRED`. `ExitSafety` checks the retained
normal successor lineage, complete pair cut, durable graph, mode vector,
coordination and exact immutable exit receipts.

| Negative configuration suffix | Removed gate and required real `Safety` violation |
| --- | --- |
| `Registry` | A restored old host pointer allocates a second intent despite the current independent frontier |
| `Lineage` / `Fresh` / `Approval` | CAS accepts the wrong predecessor history, reused generation/transition, or unapproved canonical plan bytes |
| `Launch` | A fresh launch accepts stale/mismatching registry continuity/pointers |
| `Facts` | Restoring old control erases durable inhibition/stop/acknowledgement facts |
| `Fence` | Emergency activation asserts readiness without complete old-domain exclusion |
| `Commit` / `Claim` / `Retirement` | Selection drops protected decision, exact identity/result, or retirement/rejection graph evidence |
| `Peer` | A recovery-only launch escalates to read/write/ownership/rejoin privileges |
| `Regrant` | A restarted peer launches using the previous incarnation's grant |
| `Exit` | Exit CAS proceeds without its complete pair/normal-mode/coordination barrier |
| `Failback` | An excluded node reacquires workload/ownership/rejoin rights before explicit exit |

Each witness keeps `Safety` first and must fail only `WitnessAbsent` with Java
exit 12. `Exit` reaches acknowledged and retired emergency work, an old-ID retry,
completed exit and both normal read gates. `Restore` requires acknowledged work
**before** old-CURRENT restore and then a complete exit preserving that work.
`Restart` requires acknowledged work **before** survivor crash, a positively
excluded previous launch, fresh incarnation 2, replay and emergency publication.
`PeerRestart` reaches an explicitly revoked old recovery grant, a separately
authorized new grant and fresh peer incarnation 2 with every workload/rejoin
permission still closed. `Partial` reaches one durable `NORMAL_REQUIRED` installation with all workload
gates closed. `Conflict` reaches active service with rejected incompatible and
invalid plans. `Ambiguous` reaches external publication followed by registry
crash before CURRENT or any fresh launch. `Continuity` reaches acknowledged work
followed by lost registry continuity, retaining the old outcome and no fresh
exit authority. These are reachability searches, not exhaustive positive checks
or additional genuine protocol findings.

### Recorded emergency verification

Exploratory receipts preserve initial parse/type errors, two 90-second wall-capped
positive searches and a failed fault invariant that incorrectly equated a
durable exit certificate with processes remaining alive. None is a positive
pass or a protocol finding. The corrected model separates immutable receipts
from fresh publication readiness. Self-review also found that peer relaunch had
folded fresh grant authorization into launch; the final graph requires separate
revocation/regrant and has independent negative/reachability controls. These are
model corrections to existing specification requirements, not new protocol
requirements. No genuine protocol defect was found by these bounded checks.

All 24 final profiles completed locally on 30 October 2026 against module
SHA-256 `ebfbbef8c7c188c2b4f511a35fb2721cee6296cac66838411a0b15a63b4819d5`.
Every private module/configuration snapshot was checked against the final source;
no model/configuration edit occurred during this final batch. The actual public
`mage tlaEmergencyNegative`, `mage tlaEmergencyCoverage` and `mage tlaEmergency`
invocations all exited zero, taking 25.18, 143.26 and 113.49 seconds respectively.
Each Java child used the pinned jar, one CPU/worker and 512 MiB heap. The complete
fault-positive child took approximately 108 seconds, within its three-minute cap.
Both positives exhausted their finite graph with zero queued states and Java
exit zero; negative/witness searches stop at their required real counterexample.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Safety` | 75,962 | 11,318 | 56 | 0 |
| `Faults` | 3,528,138 | 461,540 | 63 | 0 |
| `NegativeRegistry` | 817 | 262 | 7 | 12 |
| `NegativeLineage` | 21 | 11 | 3 | 12 |
| `NegativeFresh` | 26 | 11 | 3 | 12 |
| `NegativeApproval` | 26 | 11 | 3 | 12 |
| `NegativeLaunch` | 46,230 | 7,595 | 19 | 12 |
| `NegativeFacts` | 667 | 234 | 7 | 12 |
| `NegativeFence` | 134 | 47 | 6 | 12 |
| `NegativeCommit` | 5,892 | 1,008 | 17 | 12 |
| `NegativeClaim` | 5,892 | 1,008 | 17 | 12 |
| `NegativeRetirement` | 5,892 | 1,008 | 17 | 12 |
| `NegativePeer` | 6,533 | 1,147 | 27 | 12 |
| `NegativeRegrant` | 68,270 | 12,052 | 31 | 12 |
| `NegativeExit` | 8,191 | 1,521 | 31 | 12 |
| `NegativeFailback` | 6,388 | 1,108 | 25 | 12 |
| `WitnessExit` | 75,699 | 11,289 | 54 | 12 |
| `WitnessRestore` | 3,463,714 | 452,667 | 52 | 12 |
| `WitnessRestart` | 517,384 | 90,976 | 39 | 12 |
| `WitnessPeerRestart` | 91,012 | 16,659 | 33 | 12 |
| `WitnessPartial` | 21,600 | 3,901 | 37 | 12 |
| `WitnessConflict` | 6,469 | 1,131 | 27 | 12 |
| `WitnessAmbiguous` | 50 | 29 | 4 | 12 |
| `WitnessContinuity` | 58,400 | 9,979 | 29 | 12 |

The receipt index `.cache/tla/emergency-nx3-final-receipts.json` records all 24
exact private evidence directories, source/configuration hashes, counts and exit
codes. Outer command logs/exit receipts are in
`.cache/tla/Emergency-mage-final-fsk0m7j9`; each listed child also contains the
executed source/configuration, jar/source hashes, exact argument vector, resource
bounds, output and explicit exit receipt. Exploratory source/exit history is
indexed separately in `.cache/tla/emergency-nx3-development-history.json`.
Earlier development and the superseded public batch are preserved, not relabeled
as final-source verification. As with the other models, exhaustive exploration
uses finite fingerprints: the final fault graph reported collision-probability
estimates `7.7E-8` calculated and `2.0E-8` based on actual fingerprints. This is
conditional bounded checking, not a collision-free mathematical proof.

Tagged Mage compilation (`go test -tags mage -run '^$' .`), tagged `go vet`,
`errcheck`, Mage discovery and `git diff --check` passed. Go/Mage commands ran
sequentially with `GOMAXPROCS=2`, `GOFLAGS=-p=1` and fresh private `/tmp` directories
for each command. No broad runtime Go suite, unrelated TLC model, lab, VM, SSH,
FUSE, power, snapshot, production-data or infrastructure operation was run.

### All-origin entry and exit (`EmergencyAllOrigin.tla`, EM10)

`Emergency.tla` has one fixed Owner and predates the all-origin model.
`EmergencyAllOrigin.tla` checks the composition in
[Emergency.md](../../../docs/spec/Emergency.md#all-origin-normal-history-composition-gz3)
l.23–41 (entry) and l.52–61 (exit), plus the cross-flow `loss_hold` exclusion in
[Takeover.md](../../../docs/spec/Takeover.md) l.1506–1524. It leaves the singleton
registry, launch, fencing-evidence and recovery-only-grant detail to
`Emergency.tla`. Its 14 profiles run inside the same three Mage targets above
(`mage_tla.go` routes the `EmergencyAllOrigin` prefix to this module), with the same
pinned jar, snapshots, receipts and 512 MiB / one worker / three-minute bounds.

**State.** A is the designated survivor and normal owner, B its failed
owner-origin partner, W an outside admitted origin. Before emergency, W's COMMIT
`c1` is durable only on W, and A holds it only in RAM. A's durable issued-grant
frontier names `g1` (answered by `c1`) and `g2`. While W still runs it can
durably COMMIT or DECLINE `g2`. Fencing an old domain, A's previous one
included, erases its RAM. Activation needs every old domain fenced, every
non-survivor origin inventoried and an installed emergency policy without
`loss_hold`. An origin counts as inventoried after a sealed survey (after its
fence) or after positive exclusion plus an exact durable equivalent on A. The
selection adopts every surveyed COMMIT. It resolves `g2` from W's sealed ledger:
adopted COMMIT, durable DECLINE, or closed absence. The survivor then
materializes that selection. A loss of W's disk before the survey gates the
closure: there is no activation, and loss selection is outside this model. B is
admitted recovery-only and copies the whole graph. Exit freezes the cut and needs
it on A and on B, and W's sealed evidence retained. It installs an explicit
restored S = {A, B, W}. After exit, a remote W write completes only with W
durable plus A RAM, and an owner-origin A write only with A durable plus B RAM.
`EmergencyAllOriginFaults` allows up to two faults: loss of W's disk before
exit, and a crash of B or W after exit.

**Cross-flow exclusion, decided 2026-12-13 under the owner's delegation; the
owner may override.** The model fixes the emergency-side check that Takeover.md
l.1517 leaves open. Emergency preview reads the coordination policy, binds its
revision and `loss_hold` into the plan, and refuses while `loss_hold` names the
closure. Registering the host-side intent has no joint CAS with coordination.
Installing the emergency policy is a coordination CAS against the plan's bound
revision, and it also refuses `loss_hold`. The loss side is RC04 as written:
`L2` needs a normal policy, sets `loss_hold` and bumps the revision, and every
later step halts when an intent exists. If an intent and `L2` race, both flows
stall: the halted loss keeps `loss_hold`, and the stale plan fails its CAS.

**Open: who breaks the race tie.** In the stalled state no action of either flow
is enabled. Preview needs no intent and no `loss_hold`. The loss resumes only
"after the emergency workflow ends" (Takeover.md l.1480–1481), and Emergency.md
defines no abandon for a PLANNED intent (l.410 covers abandoning exit only).
The model has no supersede or abandon action. There are two candidate rules:
an explicit, approved abandon of a PLANNED intent whose policy was never
installed, or a superseding loss plan allowed while the intent is PLANNED and
uninstalled. This must be decided, by the owner or by EM01/EM11 under the
delegation, before those tasks encode the binding. The Plan field that carries
it (gap G4) and the Takeover.md wording also belong to EM01/EM11.

**Invariants.** `EntrySafety`: every durable old COMMIT of any origin is in the
selected graph and on A. `FrontierSafety`: `g2` has exactly one resolution, and
the resolution is true on W's ledger. `HoldSafety`: no emergency policy and no
serving under `loss_hold`, and no intent whose plan saw a hold. It also checks,
through a history flag, that no loss step after `L2` ran while an intent existed
(RC04 check 2). `AdmissionSafety`: serving implies every old domain is fenced,
A's previous one included, and there is no normal role and no remote or owner
write before exit.
`ExitSafety`: the cut is on A and B, S is explicit, and completed post-exit
writes met their all-origin gate. Both write proofs are computed from state
when the write completes: W disk plus A RAM for the remote write, and A disk
plus B RAM for the owner write.

| Negative configuration suffix | Removed gate and required real `Safety` violation |
| --- | --- |
| `Unique` | Activation does not inventory W and ignores W's unique COMMIT (`EntrySafety`) |
| `Frontier` | W is surveyed before its fence; W then decides `g2` and closed absence is false (`EntrySafety`) |
| `SingleCopy` | Exit installs normal with the cut only on A, and owner writes complete without B RAM (`ExitSafety`) |
| `Hold` | Emergency preview and policy install ignore `loss_hold` (`HoldSafety`) |
| `RemoteMemory` | A remote W write completes after W's disk write without A's retained RAM copy (`ExitSafety`) |
| `Recheck` | Loss steps after `L2` skip the emergency-intent recheck (`HoldSafety`) |

Witnesses must fail only `WitnessAbsent`. `Entry`: active with `c1` and an
adopted `g2` COMMIT on A, and A's RAM empty. `Absence`: active with `g2` resolved
by closed absence. `Exit`: exited, with the remote and owner writes complete and
`e1`/`c1` on B. `Remote`: B crashed after exit, so the remote W write completes
while the owner write waits. `Blocked`: W's disk lost before its survey, all
domains fenced and the emergency policy installed, still not active. `Race`: an
intent, a halted loss with `loss_hold`, and a normal policy.

**Recorded verification (2026-12-13, not under the pinned jar).** The
release URL for v1.8.0 now serves a rolling build (manifest
`Implementation-Version: 2.0 2026-12-12`, revision `3ebc60c`, SHA-256
`60f4f0a3…0875f`). It does not match the pin above, so `mage` correctly refused
it, and the pinned jar could not be obtained. The pin is unchanged. The three
public targets ran in a scratch copy of the tree in which only `tlaSHA256` named
that build. `mage tlaEmergencyNegative`, `tlaEmergencyCoverage` and
`tlaEmergency` exited zero in 31.0, 179.0 and 136.6 seconds (review round 1
re-run). All 24 existing
profiles reproduced the generated/distinct/depth/exit values of the table above
exactly, against the unchanged module hash `ebfbbef8…`. The new profiles ran
against module SHA-256
`2b5fb4e8e034568e06018dc205ec348a415e78ab7774f9f5b6a888fe3b95377a`. A re-run
under the pinned 1.8.0 jar is still owed. Before the routing change, an
`EmergencyAllOrigin` profile ran against `Emergency.tla`: `WitnessEntry` exited 0
with no witness (red first). In review round 1, the reviewer's mutant m4
(`RemoteDone` without the W disk or A RAM check) passed `Faults` with exit 0
before the fix, and violates `Safety` (exit 12) after it. Mutants m9 (`LossFinish`
ignores the intent) and m16 (activation without fencing A's old domain) are now
killed as well. The receipts were in the session scratch space and
are not retained in the repository.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `AllOriginSafety` | 2,227 | 1,107 | 26 | 0 |
| `AllOriginFaults` | 9,520 | 4,326 | 28 | 0 |
| `AllOriginNegativeUnique` | 596 | 266 | 8 | 12 |
| `AllOriginNegativeFrontier` | 3,620 | 1,062 | 10 | 12 |
| `AllOriginNegativeSingleCopy` | 1,204 | 469 | 11 | 12 |
| `AllOriginNegativeHold` | 34 | 18 | 4 | 12 |
| `AllOriginNegativeRemoteMemory` | 1,478 | 659 | 16 | 12 |
| `AllOriginNegativeRecheck` | 58 | 33 | 5 | 12 |
| `AllOriginWitnessEntry` | 1,067 | 416 | 10 | 12 |
| `AllOriginWitnessAbsence` | 869 | 355 | 9 | 12 |
| `AllOriginWitnessExit` | 2,005 | 991 | 21 | 12 |
| `AllOriginWitnessRemote` | 4,208 | 1,887 | 19 | 12 |
| `AllOriginWitnessBlocked` | 1,073 | 431 | 8 | 12 |
| `AllOriginWitnessRace` | 50 | 33 | 5 | 12 |

Limits: one closure, one outside origin, one pending grant, and one write of each
kind after exit. Some guards are inert at these bounds. W never takes the
"positive exclusion plus exact durable equivalent" route, because `c1` never
reaches A's disk before activation. B always takes that route, because B's disk
is `{c0}`. Activation's `~loss_hold` guard is already implied by the policy
install. A variant in which A durably holds `c1` before the emergency would
exercise the equivalence route. There is no fourth placement replica, membership change or joint
configuration (EM18–EM21), and no byte format. The positive graphs are small
because registry and fencing detail stays in `Emergency.tla`. The model claims
safety and reachability only, with no liveness.

### Placement transition with a fourth node (`Placement.tla`, EM19)

`Placement.tla` checks the [joint node and replica-set admission
section](../../../docs/spec/Takeover.md#joint-node-and-replica-set-admission-nr3)
(nr3, EM18): four nodes, S strictly larger than R after admission, admission
of D, a one-volume move X to D with catch-up, readiness, the I6 point of no
return and the I4 fenced switch, crashes during catch-up and at the switch,
and the F05 races (promotion, partner replacement, re-install, admission, a
second plan, kz3 handoff) serialized on the closure reservation. It is a
separate module; `AllOrigin.tla` is unchanged. Run
`python3 spec/tla/check_placement.py --group all --seconds 1800` (pinned jar; `PlacementRace` takes 20 minutes or more, also with `--workers 3`) or with
`--unpinned-jar <jar>` for development evidence. 5 safety graphs, 2 liveness graphs, 12 negatives
(arbitrary pair, empty D as replica, activation before D durably holds the
cut, dropped outside-origin stream, two live attempts, no I6 quiesce, replica
receipts accepted outside R, moved X keeping its replica role, a gate lifted by
a superseded attempt, an attempt that ends after its I6 was asked, a late I6, a
stale predecessor) and 14 witnesses all pass under an unpinned TLC build; the
pinned re-run is owed. Model,
bounds, receipts and limits: [Placement-results.md](../Placement-results.md).


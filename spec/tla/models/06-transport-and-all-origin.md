# Fixed-owner replication model, part 6 of 6: Transport incarnation and all-origin commitment (dz3)

> **What:** part 6 of 6 of [Fixed-owner replication model](../README.md),
> lines 1754-2182 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the transport endpoint incarnation model and the
> all-origin commitment model with its RC06 extension. **Sections:** Transport
> Endpoint incarnation model; Successor all-origin commitment model (dz3).
> This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Transport Endpoint incarnation model

Task `rx3` adds `Transport.tla` for
[Transport.md](../../../docs/spec/Transport.md) and `internal/transport`. Run
`mage tlaTransport`, `mage tlaTransportNegative` and
`mage tlaTransportCoverage`. The runner uses the pinned TLC 1.8.0 jar and SHA-256
above, one CPU/worker, 512 MiB heap and a three-minute wall deadline per profile.
Private executed module/configuration snapshots, hashes, exact arguments,
bounds, output and explicit exit receipts remain in `.cache/tla/Transport*-*/`.
Positive graphs must finish with exit zero and no queued states. Negative
controls require exit 12 for `Safety`; witnesses retain `Safety` first and
require exit 12 for `WitnessAbsent`. Parser errors, timeout, launch failure and
incomplete searches are not passes.

The model has one local Endpoint, one admitted peer, two symbolic nonzero peer
incarnation UUIDs, two concurrent incoming handshake slots, and control/live/bulk
classes. UUIDs have no order. `CheckHello` and final `Install` are independently
scheduled mutex-protected steps. A checked handshake can be abandoned before
installation and has not yet pinned the peer. Each incoming data handshake names
the exact control session it started with. Losing control closes all established
classes and identified handshakes; losing live/bulk leaves control intact.
Raw incoming sockets can remain unidentified across a peer-specific operation,
then must pass current admission, incarnation and session checks. Registry
replacement and a new Endpoint close every pending socket.

`TransportSafety` permits at most two successful control installations, one
expectation installation and one strictly newer same-cluster registry
replacement, in any order; it does not restart the Endpoint.
`TransportRestart` permits two successful control installations, one expectation
installation and one new Endpoint, without registry replacement. These budgets
bound the entire search rather than resetting on restart. Data sockets may be
opened/lost repeatedly in the finite graph. One representative established
socket per class projects class-wide closure; arbitrary counts of duplicate
live/bulk sockets and interactions between different peers are outside the
checked bounds. There is no depth/state cutoff, fairness or liveness claim.

An independent reference pin changes only on first successful installation,
explicit externally reconciled `ExpectIncarnation`, or a new Endpoint. Connect,
disconnect and registry replacement must preserve it. Every open class must
match that reference, the current control session and the latest expectation
installation, including when the expected UUID is unchanged. Revocation must
survive connect, disconnect and `ExpectIncarnation`. As explicitly allowed by
`Endpoint.InstallRegistry` and Transport.md, a valid newer registry resets
revocation; a new Endpoint also starts without in-memory revocations. Thus the
revocation invariant is scoped to the registry/Endpoint authority context,
not an assertion that administrative registry replacement preserves revocation.

No transport operation grants serving rights. A separate modeled `Reconcile`
action represents successful external protocol reconciliation, whose correctness
is assumed here. A new Endpoint clears that result and remains RECOVERING even
after a successful handshake until that separate action occurs. The restart
witness deliberately accepts incarnation 1 after the previous Endpoint pinned
incarnation 2: UUIDs are not ordered and the new Endpoint has no durable evidence
of prior peer lifetimes. This demonstrates the in-memory pin's anti-rollback
limit; it does not model durable promises, accepted history, fencing or safe
protocol recovery.

Seven deliberate mutations allow a connecting UUID to overwrite a known pin,
forget a pin on disconnect or registry replacement, retain old classes across
an expectation installation, clear revocation on expectation installation,
grant serving on expectation installation, or grant serving on Endpoint restart.
They must produce real safety counterexamples and are controls, not findings.
Seven witnesses require: a fresh same-incarnation session after disconnect and
rejection of a different UUID; registry replacement after revocation retaining
the pin while resetting revocation; all three classes followed by a changed
expectation, old-incarnation rejection and new control; all classes closed even
for an unchanged expectation; revocation surviving expectation installation;
new-Endpoint forgetting followed by authentication and separate protocol
reconciliation; and an identified pending handshake invalidated before the new
expected incarnation connects.

Exact envelope parsing is intentionally left to the existing Go decoder,
header/identity/class/length/trailing-byte tests and decoder fuzz target.
A symbolic invalid-frame action would repeat those local tests without adding
state-machine coverage. This model assumes validated static admission,
addresses, cluster/registry greetings, finite limits and full handshake bytes;
it does not prove encoding, sockets, cancellation/deadline scheduling, writers,
queues, callbacks, cryptography, deployment WireGuard assumptions or arbitrary
network faults. It abstracts a completed local socket closure as one transition.
No socket, lab, VM, SSH, WireGuard, FUSE or production operation is involved.

### Recorded transport verification

All sixteen final profiles completed locally on 30 October 2026 against module
SHA-256 `b6eebc97e3195dc7c5bcaeb1fff992b4ae27ae5c8edd7fabec0e43c1f51d1b6d`.
Every executed module/configuration snapshot was compared with the final source;
the source was frozen for this entire batch. Actual `mage tlaTransportNegative`,
`mage tlaTransportCoverage` and `mage tlaTransport` invocations all exited zero,
taking 7.28, 9.44 and 5.08 seconds respectively. Each child used the pinned jar,
one CPU/worker and 512 MiB heap, with a three-minute wall deadline. Both positive
graphs finished with zero queued states. Negative and witness profiles stop at
the required counterexample; their queued states need not be zero. Depth is the
complete graph depth for positives and trace length for controls.

| Configuration suffix | Generated | Distinct | Depth/trace | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `NegativeOverwrite` | 310 | 102 | 5 | 12 |
| `NegativeDisconnect` | 131 | 48 | 5 | 12 |
| `NegativeRegistry` | 186 | 68 | 5 | 12 |
| `NegativeClasses` | 260 | 91 | 5 | 12 |
| `NegativeRevocation` | 41 | 29 | 3 | 12 |
| `NegativeAuthority` | 7 | 7 | 2 | 12 |
| `NegativeRestart` | 7 | 7 | 2 | 12 |
| `WitnessDisconnect` | 6,774 | 1,466 | 10 | 12 |
| `WitnessRegistry` | 21,032 | 4,042 | 11 | 12 |
| `WitnessExpect` | 100,343 | 13,833 | 16 | 12 |
| `WitnessSame` | 21,095 | 3,434 | 11 | 12 |
| `WitnessRevoked` | 272 | 100 | 5 | 12 |
| `WitnessRestart` | 9,464 | 2,012 | 9 | 12 |
| `WitnessPending` | 1,601 | 610 | 7 | 12 |
| `Safety` | 214,047 | 23,560 | 20 | 0 |
| `Restart` | 221,780 | 24,594 | 20 | 0 |

The receipt index `.cache/tla/transport-rx3-final-receipts.json` records every
exact final child directory, module/configuration hashes, counts and Java exit.
Outer argument, environment, log and exit receipts are under
`.cache/tla/Transport-mage-final-n8hq5wla/`; each indexed child retains executed
source/configuration, jar/source hashes, arguments, bounds, output and exit.
Tagged Mage compilation, tagged vet, errcheck, target discovery, gofmt and
`git diff --check` passed. Go/Mage commands ran sequentially with
`GOMAXPROCS=2`, `GOFLAGS=-p=1` and a fresh private `/tmp` directory per command.
No runtime Go test or unrelated TLC model was run for this task.

Development receipts are preserved separately. The first negative batch in
`.cache/tla/Transport-mage-final-7fzv7_az/` stopped at an under-specified successor
(Java exit 75) caused by a missing pair of parentheses in the serving mutation.
It is not a passing batch. The corrected intermediate batch under
`.cache/tla/Transport-mage-final-1uky4w07/` passed, then self-review strengthened
the changed-expectation witness to require all three classes still belong to
incarnation 1 immediately before expecting 2. The former event sequence could
also witness an unchanged 2-to-2 installation. Likewise, the final pending and
same-expectation witnesses require their relevant resources still present at the
expectation call. These are model corrections/coverage improvements to existing
requirements, not genuine protocol findings. All sixteen profiles were rerun
against the final source after the last change. No transport implementation or
normative specification behavior was changed because no actual defect was found.

These are bounded contract checks, not a refinement proof of the Go code or a
claim of distributed service readiness. As with the other TLC models, exhaustive
exploration relies on finite fingerprints without distinct-state collisions.

## Successor all-origin commitment model (`dz3`)

`AllOrigin.tla` is a separate bounded model of the coordinated all-origin
contract in [Replication-protocol.md](../../../docs/spec/Replication-protocol.md).
The v1 modules, configurations, golden bytes and recorded results above keep
exactly their old scope. This model supplies no implementation, lab, FUSE,
production-readiness or arbitrary-bound proof.

Run selected profiles, or one sequential group, from the repository root:

```sh
python -B spec/tla/check_all_origin.py AllOriginOverwrite AllOriginNegativePrepare
python -B spec/tla/check_all_origin.py --seconds 1200 --group safety
python -B spec/tla/check_all_origin.py --group negative
python -B spec/tla/check_all_origin.py --group witness
```

The standard-library runner requires the existing SHA-256-pinned TLC 1.8.0 jar
above; it does not download or install anything. `--unpinned-jar PATH` runs
another TLC jar for development only: every receipt then records `pinned:
false` and the jar's actual SHA-256, and such a run is never pinned evidence.
(On 2026-12-12 the upstream `v1.8.0` asset URL served a rolling nightly with a
different hash, so the pinned jar could not be fetched in the cloud.) Each process uses one worker,
one active processor and a 1 GiB heap. Its default 180-second wall limit is a
failure bound, never a state/depth cutoff or successful partial result. The
recorded three-origin and staged-recovery graphs need larger wall caps on this
host; the safety-group command above allows 1,200 seconds per profile. Sources,
configuration, command, source/config hashes, tool pin, counts, elapsed time and
actual process exit are saved together under `.cache/tla/AllOrigin-*`.
A positive profile requires completed exploration, exit zero and an empty queue.
A deliberate guard mutation requires a `Safety` counterexample and exit 12.
A reachability control requires a `WitnessAbsent` counterexample and exit 12;
that demonstrates one execution, not safety or fair eventual progress.

The installed admitted set is exactly S={A,B,C,X}; replica placement is
R={A,B,C}, so X is an outside origin. A is the sequencer, and B is the distinct
memory recipient for A-origin writes. Normal two-operation profiles use B/X as
origins; owner-origin profiles use A/X. `AllOriginThird` uses three origins
B/C/X, each with its own local sequence one. Ordered slots are assigned
independently of origin fragment identities. The local-position operators in
the module are explanatory notation; transition state represents each complete
origin fragment atomically. Per-frame contiguous append/sync, stream codecs and
segment integrity are assumed component boundaries, not newly proved here. No current normal-I/O path requires
remote-origin writes to become durable at A or B before publication.

The normal profiles exhaust the finite transition graph for overlapping writes,
two append orders and their fixed offsets, create/create, rename/unlink,
overwrite/truncate/zero-extension, chmod/write, and one atomic foreign-home
transaction bundle followed by a closure barrier/chmod. Most profiles contain
exactly two immutable requests. Truncate and third-origin profiles contain
exactly three; truncate fixes the causal overwrite/truncate/extend order.
Requests can otherwise win either grant order. The byte-sequence symbol `"0"`
denotes an abstract NUL byte for zero-fill. The model has one outstanding
grant, durable COMMIT or DECLINE, candidate/commit/result retention, selected
certificates, separately protected results, positive publication barriers and
reply delivery. An unresolved grant has no deadline or implicit abort action.
An exact request retry does not allocate a second identity/grant; conflicting
intent is recorded as a rejected observation.

The logical read oracle recomputes the selected prefix from the initial state
and immutable request semantics. Planning uses the published RAM view; backing
apply at old owner A and prospective owner C advances independently and may lag
every published write. Passive B/X apply is outside this small graph; their
frontends route reads to the owner. An optional async full-fragment copy to C
supplies one independent durable replacement source.
Observational flags are enabled only in witness configurations that need them;
semantic read checks still execute in every safety/negative graph.
Reads are observations from two admitted frontend domains, not reads from an
origin's stale backing tree. Publication requires both positive domain barriers;
the second domain additionally requires a positive writable-map exclusion.
Read/cache and foreign-transaction actions are abstract complete barriers and
complete bundles: this is not a proof of kernel invalidation, mmap exclusion,
transaction prepare graphs, namespace syscall coverage or cross-volume runtime
atomicity. Missing modeled foreign dependencies gates retention and recovery.

`sent`, `emitted` and `learned` keep source durable assertions, ACK emission and
ACK observation separate. Emission owns the exact candidate bytes; delivery may
be delayed indefinitely, duplicated or never scheduled. Loss is represented by
continued nondelivery, not a bounded reliable queue. Selected/result/publication
and final replies may likewise remain unobserved indefinitely. RAM loss never
atomically clears another node's learned receipts or network ACKs. Only the
explicit later knowledge/pin checks reject discontinuous sessions. Remote A
selects from its own retained commit; owner-origin selection uses B's historical
ACK. An ACK does not establish current physical remote RAM after an unobserved
crash. The lost-RAM-plus-origin-disk-loss control intentionally reaches a chosen
history with no surviving source; safety does not falsely assert loss-free
recovery in that accepted durability gap.

`AllOriginOwner`, `AllOriginOwnerLoss`, `AllOriginRestart` and
`AllOriginOutsideLoss` bound one
configured RAM loss, at most one configured disk loss and one X-origin restart.
Restart never makes a new UUID sufficient: X needs positive exclusion of its
old lifetime, preserved disk, the still-running A ledger, reconciliation and an
explicit new incarnation pin before normal participation. Replacing A or its
bound B uses the closure transition instead. The fault budgets are maxima;
all shorter and fault-free executions remain included.

Crash recovery and cooperative handoff are separate bounded component graphs,
with the following initial fixtures. Slot 1 is B-origin, COMMIT, selected,
result-protected and published; slot 2 is X-origin. Source fragments remain at
their original origins, A owns the RAM projection and both A/C backing cuts are
zero. The published and replied fixtures also include slot 2 in that projection.

| Seed / recovery profile suffix | X's durable choice/fragment | Selected cut | Visible cut | External reply history |
| --- | --- | ---: | ---: | --- |
| `staged` / `Staged` | Grant only; no durable choice | 1 | 1 | None |
| `decline` / `Decline` | Durable DECLINE; result absent | 1 | 1 | None |
| `pending` / `Pending` | Durable COMMIT; selection/result unknown | 1 | 1 | None |
| `result` / `Result` | Durable COMMIT and protected result | 2 | 1 | None |
| `published` / base `Recovery` | Complete COMMIT/result | 2 | 2 | Lost/unobserved |
| `replied` / `Replied` | Complete COMMIT/result | 2 | 2 | Both replies completed |

The result-protected-but-unpublished boundary is checked separately rather than
assumed equivalent to either published or uncertain COMMIT. Witnesses require
actual A RAM loss at each specified boundary, actual positive exclusion and A
recovery-only reporter restart, followed by a read on the activated owner.
Undecided absence resolves only after X's sealed report, while DECLINE preserves
its exact irrevocable NO_EFFECT result. COMMIT is adopted and reprotected even
when selection/result was unobserved. Historical chosen/replied state is an
external oracle; it cannot supply replacement source coverage.

These fixtures check only the displayed B-then-X incoming states and their full
subsequent finite closure graphs. Normal and fault profiles separately explore
the complete fresh grant-to-reply pipeline and phase-arbitrary configured losses.
Their conjunction is **not a full ordinary-to-recovery composition proof** for
all incoming states, all origin orders or arbitrary operation/dependency graphs.
Establishing the mapping from every runtime incoming state to such boundary
classes remains a refinement/composition obligation.

The transition graphs use the same complete S inventory,
positive old-domain exclusion and sealed reports. A missing report is replaceable
only with a sealed complete issued-grant frontier plus exact surviving coverage
of every grant/choice/dependency for that origin. Silence, a placement majority,
a selected-cut maximum, new epoch or physical fence alone does not supply these
facts. `archive` means a verified complete durable collector/source copy on B,
separate from C's storage state. Sealed reports preserve their exact bytes and
RAM obligations can be persisted there before a voluntary close. Reports are
not empty-tail inferences from an unavailable host. After positive exclusion,
an intact disk may be surveyed by an explicit fresh recovery-only reporter;
that does not restore normal eligibility or A's lost RAM grant frontier.
A missing origin's own unreported disk cannot count as its equivalent source. Recovery can conservatively adopt a durable COMMIT whose
selection/result was unobserved, and resolve a closed proven unchosen grant to
NO_EFFECT. New grants and owner publication stop when the sequencer acknowledges the
transition gate (or is already physically down). Existing origin choices,
receipts and old PUBLISHED replies can still complete until that origin's own
positive close or known session revocation; a global flag does not stand in for
remote crash knowledge. Crash activation materializes the recovered graph durably
at distinct B/C. Cooperative handoff transfers the complete projection and preserves closed
origin/source coverage; it can serve on C before C has persisted/applied the
new suffix. This model stops issuing new grants after that one activation.
Demand counters, policy hysteresis and continued new-authority operation belong
to the later handoff/runtime tasks.

There are no state constraints, symmetry reductions, depth cutoffs or
simulation-only passes. No liveness, finite latency, failure detector, arbitrary
membership, real codec/hash/credential validation, torn-write recovery,
checkpoint/GC or unbounded workload proof is claimed. Complete finite TLC
exploration remains conditional on fingerprint collisions not hiding a state.
The `*Witness*` controls establish that the positive graph actually serves two
origins from RAM before disk apply, preserves concrete append/permission/truncate
results, permits protected decline, excludes staged data, retains uncertain
retries, admits delayed ACKs after unobserved loss, blocks incomplete surveys,
recovers complete distributed sources and permits handoff before new-owner disk.
The `*Negative*` controls independently remove prepare/commit, result, barrier,
read-cut, planning-cut, single-grant, distinct-host, dependency, positive-close
and survey gates. The survey mutation requires actual A RAM loss, X disk loss
and all physical exclusions before it tries to invent missing recovery data.

`AllOriginBlockedRecovery` pairs the general blocked-survey reachability control
with a complete safety graph for the published B/X seed, one possible A RAM
loss, one possible X disk loss, crash exclusion/report/reporter-restart races,
and `Bug="none"`. The fault bounds are maxima, so all fault-free/shorter paths
are also included. `AllOriginWitnessBlocked` alone can show an incomplete survey
before either configured fault occurs; it is not evidence that both faults
actually happened or that all other reports had already arrived. The paired
positive profile supplies exhaustive checking of that exact component fault
scope, including missing X coverage and independently preserved equivalents.

### RC06 extension (`kz4`): pair choice, partner replacement, return, cold boot, loss

Task `kz4` (RC06 of the recovery split, 2026-12-12) adds two constants and five
component graphs for the `fr3` and `gr3` addenda in
[Takeover.md](../../../docs/spec/Takeover.md#promotion-partner-replacement-and-returning-owner-fr3).
Every pre-existing configuration sets `PairA = "atomic"` and `After = "none"`,
which keeps its dz3 behavior exactly: the new actions are disabled and the
modified guards reduce to the old ones. The regression runs reproduce the
recorded generated and distinct counts of all 21 old positive graphs.

- **`PairA`** is the prospective A'. `"atomic"` is the dz3 abstraction (B and
  C receive the selected graph inside `Activate` and serve at once). `"B"` or
  `"C"` orders the pair: `Activate` installs the selected graph but copies
  nothing; `Materialize(n)` makes each of A' and B' durable from the surveyed
  sources, and `ApplyNew` applies at A' from its own copy. Reads at the new
  owner are gated on `ServeReady` (both pair members durable, A' applied) and
  observe A''s applied tree, not the abstract view. The old A is never
  eligible as A'. This replaces the fixed B/C write at the old line 572.
- **`Transition = "partner"`** is the partner replacement profile with a
  continuous A: B loses RAM, A gates owner-origin grants once it knows, and
  `InstallPartner` installs B' = C only when every unpublished slot is
  owner-origin with A's durable choice. B' receives A's durable ledger for the
  head slot, and old-B acceptances (learned, emitted, stamp) stop counting, so
  selection and publication of the head need B''s own retention. `Memory`
  reads the `partner` variable for this reason only.
- **`After = "return"`** lets the former A rejoin after activation:
  `ReturnA` (RECOVERING), `ClassifyReturn` (records its divergent suffix: staged
  owner-origin frames the successor resolved NO_EFFECT), `CatchUpReturn` (only
  after the new pair is ready). It ends as a passive replica.
- **`Transition = "reboot"`** is a cold boot of every node at once
  (`RebootAll`: RAM lost everywhere, disks intact, A's grant frontier lost).
  The restart order is the free interleaving of `Exclude`, `RecoverReporter`
  and `Report`, recorded in `bootOrder`, so TLC checks all 24 orders and every
  partial order of reports. Activation still needs the complete survey; the
  cut is a function of the evidence only.
- **`After = "loss"`** adds `AcceptLoss`: only from a survey that cannot
  activate, with every old launch excluded. It selects the longest recoverable
  prefix of the grant order, records the rest in `lostOps` without changing
  their choices, resets any applied tree past the cut (preserved aside, fresh
  root), and installs generation 1 in storage (`gen`) and in the registry
  (`regGen`). `RestoreRegistry` rolls the registry back to generation 0, as an
  etcd snapshot restore can. `OldRequest` presents an old-generation (tag-1)
  identity; it must be refused for good.

`ExtSafety` (part of `Safety`) adds: no old-generation identity admitted after
a loss; lost slots only in generation 1 and never selected; after activation
the old A never serves; the preserved divergent suffix stays on A's disk and
unadopted. The read check additionally requires the pair to be durable.
`AcceptLoss` also records an oracle in `extOK`, separate from its guard:
every old launch excluded (Takeover L4) and every selected slot recoverable
(L5).

**Model restriction (stricter than the spec).** `ExtSafety`'s "after
activation the old A never serves" and the A' ranges {B, C} also apply under
`Transition = "reboot"`. Takeover.md bars only the node whose loss caused the
transition, and a cold boot replaces nobody, so the spec would allow the
former A as A' after a cold boot. The model does not check that case.

| Profile | Fixture | Checks |
| --- | --- | --- |
| `AllOriginRecoveryOwnerOrigin` | fresh, owner-origin A/X, A RAM loss, crash, A' = B | R01 owner-origin variant, ordered pair |
| `AllOriginPairChoice` | published seed, A RAM loss, crash, A' = C | R04: lagging C as A' |
| `AllOriginPartnerReplace` | fresh, owner-origin A/X, B RAM loss, partner profile | R06 lost-B part, unretained head slot |
| `AllOriginReturn` | fresh, owner-origin A/X, A RAM loss, crash, A' = B, return | R07 |
| `AllOriginReboot` | replied seed, cold boot, A' = C | R09 restart orders |
| `AllOriginLossGeneration` | published seed, A RAM and X disk loss, crash, accept-loss | R08 shape, old-ID rejection after registry rollback |

Witnesses (`WitnessAbsent` expected): `AllOriginWitnessPairChoice` (C lagged
at activation, then served after both pair members were durable),
`AllOriginWitnessPartner` (head slot unretained at install, then published
through B'), `AllOriginWitnessReturn` (A lost RAM, returned, a divergent suffix
preserved, caught up), `AllOriginWitnessReboot` (all four restarted, original A
last, then served) and `AllOriginWitnessLossGeneration` (loss, registry
rollback, old identity refused, read in the new generation).

Mutations (`Safety` violation expected): `AllOriginNegativeLaggingServe` serves
at A' before materialization and apply; `AllOriginNegativeFailback` lets the
returned former A take the A role by itself; `AllOriginNegativeMaxSequence`
promotes, after a cold boot, the first-two reporter (never A) with the longest
durable coverage and serves its prefix; it uses `PairA = "atomic"`, so reads
see the selected view and only the cut can fail (the same action with the
full grant order as cut passes, see the results file); `AllOriginNegativeOldID` checks old identities
against the registry instead of storage; `AllOriginNegativeLossUnexcluded`
accepts loss without excluding every old launch; `AllOriginNegativeLossPastCut`
selects past the recoverable prefix. `NegativeFailback` and `NegativeOldID` are
smoke tests: each mutation writes the state its invariant forbids.

Known gaps: no cfg shows that the partner profile's "A's durable choice"
precondition or the owner-origin grant gate is necessary (removing either
leaves `AllOriginPartnerReplace` green; the gate is vacuous in that fixture,
because an ungated owner-origin grant can never be selected before B' exists).

Limits: one closure, one pair choice per profile, no multi-closure
composition, no `kz3` (failback is simply absent), no evidence-report bytes, no
approval/plan digests (approval is the `AcceptLoss` step itself), no
controller crash between `L0`–`L7` steps, and the return path starts from A's
recovery-only reporter launch because the model's grant frontier comes only
from A's report. B' is fixed to C in the partner profile.

### X restart with an unstaged grant (2026-12-29)

`Transition = "unstaged"` models the
[stage-then-DECLINE route](../../../docs/spec/Takeover/02-r17-streams-reconciliation.md#stage-then-decline)
under a continuous A. X returns **once**, as the rule says; so there is one earlier
launch and one report. `Next` takes `RouteNext` only then. Every other profile keeps
its actions unchanged, and the new variable `rt` stays constant there. No existing
configuration changed.

The dz3 `RestartOrigin` and `ReconcileOrigin` do not tell launches apart and refuse a
grant that is not on X's disk. The route profiles replace X's own steps:

- **Launches.** Each grant, message, fragment and choice carries X's launch (0 or 1).
  A launch COMMITs only grants of its own lifetime.
- **Before the crash.** `XCandidate` sends the fragment before it is synced, so A can
  hold a fragment and a PREPARED acceptance for a grant that is not on X's disk.
- **Exclusion.** After `LoseRAM` or `XLoseAgain` the lost launch may still stage,
  COMMIT or DECLINE until `FenceOrigin`. From then on A refuses its messages (`Revoked`).
- **`XReport`, `XSeal`, `XInstall`** split the reconciliation. The successor then works
  from its report and never looks at the real disk again. `XSeal` compares the report
  with A's CHOICE and RESULT acceptances; if the report is lower there is no step
  (`QUARANTINED`). It lists every grant without a choice in `unres`. `XInstall` voids
  X's acceptances.
- **A's fragment** (`held`). A takes no second fragment beside the one it holds.
  `XInstall` makes it forget the old launch's, if the grant is in `unres`, the report
  has no fragment and A holds no choice; the PREPARED receipt stays.
- **`XRestage`, then `XOldDecline`**, only installed and only for a grant in `unres`.
- **`XLoseAgain`** loses the successor at any of its steps. X does not come back then,
  and what it left open keeps its slot.
- **`SetBack`** (`DiskNode = "X"`) puts X's disk back to any lower level once, unnoticed.
  It happens after the old launch is excluded, because it shows when the stream is
  opened again.
- **Seed `granted`**: slot 1 as in `staged`, slot 2 granted to X and nothing sent.

`RouteSafety` (part of `Safety`): no DECLINE overrides a durable COMMIT; every choice
that A ever retained is the one in X's history; only a grant's own launch COMMITs it.
In the set-back profile a DECLINE may replace a COMMIT that the disk lost, if A never
retained a trace of it.

`RouteStrict` is a second invariant, stronger than what `Safety` needs. The successor
makes a fragment only at level 0: neither the disk nor any report of the attempt has a
frame for the grant. It DECLINEs only at level 1, behind exactly one fragment: its own
if the report had none, else the reported one. And the fragment that A holds is the
one that a retained choice names.

| Profile | Fixture | Checks |
| --- | --- | --- |
| `AllOriginUnstaged` | fresh, B/X | the whole pipeline before and after the route, both grant orders, the successor lost at any step |
| `AllOriginUnstagedSetBack` | granted seed, one set-back | a report that ends too early |

Witnesses: `AllOriginWitnessUnstaged` (launch 1 staged and declined a grant of launch
0, answered, and the other origin's COMMIT was published too), `…UnstagedAccepted` (the
same while A held a fragment and a PREPARED acceptance of launch 0), `…UnstagedLost`
(launch 1 lost between fragment and DECLINE: the slot stays taken), `…UnstagedShort`
(the empty report contradicts A's COMMIT acceptance; no seal).

Mutations. The DECLINE and COMMIT mutations let the successor choose only for a grant
that it staged itself (`Restaged`), so they fail on the new route and not on the staged
one. `check_all_origin.py` expects a mutation to break the last invariant that its
configuration lists:

| Profile | Broken rule | Breaks | Counterexample |
| --- | --- | --- | --- |
| `AllOriginNegativeUnstagedExclusion` | restart without exclusion | `Safety` | the old launch, with its old acceptance, COMMITs after the seal; the successor DECLINEs |
| `AllOriginNegativeUnstagedHidden` | the report shows no choice although one is durable | `Safety` | the DECLINE overrides a durable COMMIT that A never saw |
| `AllOriginNegativeUnstagedShortSeal` | A does not compare the report with its ledger | `Safety` | A holds the COMMIT, the disk was set back, the successor DECLINEs |
| `AllOriginNegativeUnstagedLate` | A accepts a late message of the old launch | `Safety` | the COMMIT arrives after the seal; the successor DECLINEs |
| `AllOriginNegativeUnstagedRestage` | the successor stages although the report has a fragment | `RouteStrict` | two fragments for one grant; `Safety` alone does not see it |
| `AllOriginNegativeUnstagedCommit` | the successor COMMITs | `Safety` | smoke test: it writes the state that the invariant forbids |

Limits: one X grant (`MaxOps = 2`), A never fails, one return, one set-back. The
set-back is checked with the seed only. Statements about X on a node other than A are
not modelled, except the async copy to C, which needs A's selection first; the rule
allows no copies at all. Append and sync of the report are one step with `XInstall`.
Torn tails, frame refs, stream numbers, the seal's bytes and the graph rules are not in
the model. Neither is a loss of A during the route. No liveness is claimed. Two returns
were explored on 2026-12-29 with an earlier version of this module (commit
`c8bd14d3f`); its rule was found incomplete in review, so that is no evidence for a
wider rule. Results:
[2026-12-29](../AllOrigin-results.md#x-restart-with-an-unstaged-grant-2026-12-29-unpinned-tlc-development-evidence).

The [RC06 rerun](../AllOrigin-results.md#rc06-rerun-kz4-2026-12-12-unpinned-tlc-development-evidence)
covers all 68 profiles on one source with an unpinned TLC build: 25 completed
safety graphs, 17 expected `Safety` violations, 24 expected `WitnessAbsent`
controls, and two new graphs (`AllOriginRecoveryOwnerOrigin`,
`AllOriginReturn`) stopped incomplete at the time cap. The dz3
[recorded final checks](../AllOrigin-results.md) contain all 51 exact-source
outcomes: 21 completed finite safety graphs, 11 expected `Safety` violations and
19 expected `WitnessAbsent` reachability controls. Every successful safety row
has actual exit zero and an empty queue. The results retain the incomplete
180/600-second attempts and the successful larger wall caps without treating
an incomplete search as evidence.

### X restart twice (2026-12-30)

`Transition = "twice"` is the same with a second return (`LastLaunch` 2), under condition 1
of the [route](../../../docs/spec/Takeover/02-r17-streams-reconciliation.md#stage-then-decline)
as it is since 2026-12-30: X returns again only if its last return was completed
(`ReturnsAgain`): A installed that launch, and every slot of the launches before it is
published. `XLoseAgain` may take X at any later launch and at any step, also before its
report and after the installation. A launch may COMMIT grants of its own; the one
after it finds those as the first return does. The report and the seal of a return concern
the launch right before it.

| Profile | Fixture | Checks |
| --- | --- | --- |
| `AllOriginTwice` | fresh, B/X | the pipeline over both returns, X lost at any step of each |
| `AllOriginTwiceSetBack` | granted seed, one set-back at any launch | a later report that ends too early |

Witnesses: `AllOriginWitnessTwice` (launch 2 staged and declined a grant of launch 1),
`AllOriginWitnessTwiceLate` (launch 2 serves after launch 1 did the same for launch 0).
No mutation shows that `ReturnsAgain` is needed: without it a run found no violation in its
first 3.5 million distinct states, and was stopped. The reason is the model's seal, which covers
the grants of every launch before; the daemon's covers those of the last launch only.

Limits, beside those above: two returns and one X grant, so no launch has both an older
grant and one of its own open; the daemon allows 64 returns and has its own tests for them.
The model also lets X return if the slot was published after the successor was lost, where
the code keeps its latch. One journal for all launches, the reports that A compares, and
syncs are not in the model. Results:
[2026-12-30](../AllOrigin-results.md#x-restart-twice-2026-12-30-unpinned-tlc-development-evidence).

### Return above a floor (`ReturnFloor.tla`, 2026-12-30)

One stream, that of the only origin C, for [Takeover part 20](../../../docs/spec/Takeover/20-return-above-a-floor.md):
C writes, saves and says so; A copies, publishes and retires up to a floor; C crashes with an unsaved tail, its
disk is shortened or a frame of it changed (`MaxFaults`), and it returns above A's floor or stays out. A digest is
the prefix itself. `ReturnFloorTwice` has four slots and four returns, `ReturnFloorFault` three slots, one return and
one fault, `ReturnFloorTwiceFault` four slots, two returns and two faults. Each of the seven `Negative` profiles leaves out one
rule, or has a wrong one (`StatedAbove`), and breaks its last invariant. The witnesses: a return above a floor, a second one, one with an open
write above a floor, and a refused C.

Not in it: A's own stream, syncs, a checkpoint that fails half-way, B, the two clients. Run it with
`check_all_origin.py --module ReturnFloor`. Results:
[2026-12-30](../AllOrigin-results.md#return-above-a-floor-2026-12-30-unpinned-tlc-development-evidence).

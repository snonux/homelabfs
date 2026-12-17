# Fixed-owner replication model, part 5 of 6: Coordination, checkpoints (qx3) and handles (px3)

> **What:** part 5 of 6 of [Fixed-owner replication model](../README.md),
> lines 1306-1753 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the coordination allocation, immutable checkpoint
> and handle lifetime models. **Sections:** Coordination allocation model;
> Immutable local checkpoints (qx3); Handle lifetime and reclamation model
> (px3). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Coordination allocation model

Task `ox3` adds `Coordination.tla` for
[Coordination.md](../../../docs/spec/Coordination.md) and `internal/coord`. Run
`mage tlaCoordination`, `mage tlaCoordinationNegative` and
`mage tlaCoordinationCoverage`. Each profile uses the pinned TLC 1.8.0 jar above,
one CPU/worker, 512 MiB heap and a three-minute wall deadline. Every invocation
retains a private executed module/configuration, SHA-256 hashes, exact Java
arguments, output and exit receipt in `.cache/tla/Coordination*-*/`. A killed,
timed-out, parser-error or incomplete search is a failure, never evidence of a
pass. Positive checks require exit zero; mutation and witness checks require
exit 12 for `Safety` and `WitnessAbsent`, respectively. Witness configurations
check `Safety` first.

The finite profiles separate policy CAS, allocation interleavings, controller
crashes and offline restore. There are two controllers, two volumes (one for
restore), three configuration identities, epochs up to 4 and coordinator terms
up to 5 from at most three allocations. Policy candidates use registry revisions
1..3 and installed epoch floors 1..2. Expected modification revisions include
zero and stale revisions 0..5; they are independent of registry revisions.
`Safety` allows two allocations and one concurrent policy replacement; `Policy`
allows two replacements; `Crash` permits two allocations and one crash/restart
per controller. Restore profiles allow three allocations, one offline restore,
and at most one policy creation after a fresh namespace is restored. Restore
projections omit pre-restore policy replacements; the separate Safety/Policy
profiles cover those interleavings. Budgets are maxima, not
required faults. The state space has no fairness or liveness claim.

A controller snapshots the exact policy and per-volume predecessor before an
independently scheduled commit. The atomic transaction rechecks both revisions
and reservation absence, then writes a latest grant and the same complete
immutable reservation. Records include volume, candidate and incarnation;
epoch and coordinator term each exceed the maximum of policy and predecessor
floors. Two requests against one predecessor have at most one winner; a newer
allocation supersedes the latest record without erasing its predecessor's
reservation. Deliberately choosing a previously used configuration identity
exercises collisions. Reply loss follows commit; a separate quorum-read action
reconciles the actual current grant. Crash drops pending controller state and
restart gets a new incarnation. Reads/commits assume a working linearizable
store; unavailable requests and dropped messages have no state effect.

Restore is deliberately different from normal CAS history: an operator stops
both controllers, abandoning in-flight requests, before replacing etcd with the
initial policy-only snapshot at revision 1 or a fresh revision-0 namespace.
That offline controlled-recovery precondition comes from the coordination and
takeover contracts; this model does not prove an implemented recovery tool or
safe live restore with pending requests. etcd epochs, registry revisions,
configuration reservations and modification revisions may roll back at this
boundary. Their monotonicity/uniqueness invariants are scoped to each uninterrupted
namespace lineage. Durable storage promises survive independently; an older
post-restore allocation is only an attempted takeover and is rejected against a
higher promise. Neither a fresh revision nor an arbitrarily large etcd revision
can lower that floor. Serving stays closed and the old serving/cache domain
stays present throughout: allocation never proves their exclusion or expiry.
The separate Takeover model checks the additional positive fence/recovery gates.

Safety checks exact policy CAS (including create-only zero), strictly increasing
registry revisions, exact allocation-policy revision, one winner per volume and
predecessor, epoch/term growth, configuration uniqueness, atomic matching
reservation, immutable complete history, storage-floor preservation and no
serving/cache authority. Eight negative controls independently remove policy
CAS, registry monotonicity, allocation-policy compare, grant compare, reservation
absence, predecessor epoch floor, the no-serving boundary, or restore's retention
of storage promises. They are intentional mutations, not protocol findings.
Six witness controls demand contention with a stale pending predecessor,
committed-lost-reply reconciliation, an allocation after restart, both reduced
and fresh restore with a lower allocation blocked by a higher storage promise,
and a successful increasing policy replacement.

These are bounded API/contract abstractions, not refinement evidence for etcd,
Raft, TLS/RBAC, canonical bytes, UUID randomness, counter exhaustion, policy
validation, watch/compaction behavior or real storage promise persistence. The
installed configuration UUID lies outside the finite candidate pool. One
fixed recovery generation and admitted placement are assumed. Storage promise
handling is an external boundary with one scalar floor per volume, not a
majority, exact-history conflict check or takeover implementation. Arbitrary
snapshot contents, repeated restores, generations, dependent volume closures,
policy emergency transitions and runtime cache/fence behavior remain outside
these bounds. Exhaustive TLC results also rely on finite fingerprints without
distinct-state collisions.

### Recorded coordination verification

All nineteen final profiles completed locally on 30 October 2026 against module
SHA-256 `55be1c1a9b883a6e7f17db2b271ed5af8b8106baf0906c25d15a9f123d898d87`, using the pinned jar,
512 MiB heap, one CPU/worker and three-minute per-profile deadline. All five
positive graphs were exhausted with zero queued states. Their runtimes were
30 s, less than 1 s, 15 s, 45 s and 61 s respectively; none timed out. Negative
and witness runs stop at the required counterexample, so their queued states
need not be zero. Depth means complete graph depth for positives and trace
length for intentional counterexamples.

| Configuration suffix | Generated | Distinct | Depth/trace | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Safety` | 1,846,073 | 431,309 | 10 | 0 |
| `Policy` | 9 | 7 | 3 | 0 |
| `Crash` | 903,109 | 217,161 | 13 | 0 |
| `Restore` | 2,891,581 | 700,704 | 18 | 0 |
| `FreshRestore` | 3,724,729 | 967,680 | 19 | 0 |
| `NegativePolicyCAS` | 2 | 2 | 2 | 12 |
| `NegativeRegistry` | 2 | 2 | 2 | 12 |
| `NegativePolicyRace` | 780 | 480 | 4 | 12 |
| `NegativeGrantCAS` | 894 | 432 | 5 | 12 |
| `NegativeReservation` | 862 | 421 | 5 | 12 |
| `NegativeEpoch` | 848 | 494 | 5 | 12 |
| `NegativeAuthority` | 20 | 20 | 3 | 12 |
| `NegativeRestore` | 53,333 | 21,450 | 9 | 12 |
| `WitnessCompeting` | 9,462 | 4,638 | 7 | 12 |
| `WitnessUnknown` | 160 | 124 | 4 | 12 |
| `WitnessRestart` | 3,138 | 1,545 | 5 | 12 |
| `WitnessRestore` | 1,110,597 | 344,441 | 13 | 12 |
| `WitnessFreshRestore` | 1,731,235 | 496,958 | 14 | 12 |
| `WitnessPolicy` | 2 | 2 | 2 | 12 |

Actual `mage tlaCoordination`, `mage tlaCoordinationNegative` and
`mage tlaCoordinationCoverage` invocations all exited zero. The mutation target
verified all eight `Safety` violations; the coverage target verified all six
`WitnessAbsent` violations with `Safety` retained first. Tagged Mage compilation,
vet, errcheck and target discovery also passed sequentially using
`GOMAXPROCS=2`, `GOFLAGS=-p=1` and a private `/tmp` directory. Their outer argument,
log and exit receipts are in `.cache/tla/Coordination-mage-checks-6_imjq98`.
`.cache/tla/coordination-ox3-receipts.json` indexes every exact final child
snapshot/log/hash/argument/exit directory; the public target logs also list them.

The initial public positive invocation is preserved separately in
`.cache/tla/Coordination-mage-checks-zpf1j83h`. Its larger fresh-restore projection
allowed an unrelated pre-restore policy replacement and hit the fixed 180-second
wall deadline. `.cache/tla/CoordinationFreshRestore-2527002942` retains that exact
source/configuration, state, log and Java exit `-1` (`signal: killed`), with no
pass claimed. The last emitted progress showed 2,746,039 distinct states and
1,381,458 queued states. The final restore projection omits that pre-restore
policy-write cross-product; Safety/Policy still cover it. All nineteen final
profiles were then rerun together against the same final module bytes above.
This resource-bound projection adjustment is not a protocol finding. No genuine
protocol defect was identified, and no `internal/coord` behavior was changed.
No live etcd, lab, VM, SSH, FUSE, fence, snapshot or production operation occurred.

## Immutable local checkpoints (`qx3`)

`Checkpoints.tla` models the implemented local publication/reclamation contract in
[Checkpoints.md](../../../docs/spec/Checkpoints.md). It grants no service integration,
retention authority or infrastructure permission. Run sequentially:

```sh
mage tlaCheckpoints
mage tlaCheckpointsNegative
mage tlaCheckpointsCoverage
```

Each invocation uses the pinned TLC 1.8.0 jar and preserves private executed
module/configuration snapshots, hashes, exact arguments, resource bounds, output
and actual Java exit receipts under `.cache/tla/`. Each profile uses one worker,
one active CPU, 512 MiB heap and a three-minute wall limit. Positive profiles must
exhaust the finite graph: no depth/state constraint, symmetry reduction or
incomplete-search pass is used. Negative profiles require actual `Safety`
violations with exit 12; witnesses keep `Safety` first and require only
`WitnessAbsent` to fail with exit 12.

The source has two closed segments and one open required suffix, with 17 exact
symbolic frame bytes. The first cut ends at SEAL 11, the second at SEAL 15.
VOLUME_INIT and INSTALL represent selected effects; allocation/create attempts,
request/session claim, prepare/decision, configuration/authority and released
lifetime evidence are independently named unselected bytes. Every frame,
including both OPEN/SEAL chains, remains in the baseline's exact genesis prefix.
UUID and payload symbols denote exact identities/bytes, without a hash collision
or cryptographic implementation claim. The structural chain and SEAL verification
are trusted input predicates here; the journal codec/chain scanner is not
reimplemented. Source append, arbitrary corruption, payload I/O, cross-home
closure and distributed replication are outside this model.

The transition system permits at most two capture/publication attempts and two
crashes. Capture, independent baseline durability, manifest durability, CURRENT
rename, CURRENT parent sync, fresh retention acquisition, durable reclaim boundary,
ordered unlink and each unlink directory sync are separate actions. A crash at
any edge independently keeps or loses an unsynced CURRENT rename and the pending
unlink, preserves completed barriers and drops the live lease. Retrying requires
a fresh lease; CURRENT is re-synced before a reclaim boundary becomes durable.
Immutable orphan/artifact bodies are abstracted to retained values and do not
authorize reclamation. This is syscall barrier ordering, not FreeBSD/ZFS power
loss evidence. No fairness, liveness or arbitrary repeated-checkpoint proof is
claimed.

`Safety` checks complete byte-identical sealed published archives and matching
payload/catalog bytes, durable published coverage before even an unsynced unlink,
ordered removal, independent allocation exclusion for archived segment IDs and
permanent object reservations, accepted suffix identity uniqueness and genesis
preservation for the separate `fsservice.New` startup mode. Complete retention
and authority are trusted successful external lease actions; an unavailable or
unknown provider has no acquisition transition. Selection authority, proof
authentication, lease expiry/concurrency, resource admission and external evidence
validation remain implementation obligations. The explicit genesis profile may
publish checkpoints but cannot trim its original source stream.

| Negative suffix | Deliberately removed requirement |
| --- | --- |
| `Coverage` | Unlink after capture, before durable publication/retention |
| `Archive` | Preserve only selected effects, dropping original evidence bytes |
| `Segment` | Allocate a segment ID after its original file was trimmed |
| `Reservation` | Reuse an external or unselected creation-attempt reservation |
| `Payload` | Accept independent payload bytes differing from the catalog |
| `Seal` | Accept a Through cut ending on the open suffix's write |
| `Genesis` | Trim a source still consumed by genesis-only startup |
| `SourceIdentity` | Accept an imported suffix reusing an archived segment ID |

Witnesses cover complete two-segment reclamation, restart after capture, restart
at the unsynced CURRENT rename, restart at the first unsynced unlink followed by
complete reclamation, two publications with an extending second cut, successful
fresh allocation after trimming while archived/external collisions stay excluded,
and checkpoint publication with genesis source intact. These searches establish
concrete reachability, not positive exhaustion.

### Confirmed implementation finding

Code inspection and a real focused regression exposed a missing archive/suffix
identity check in `segment.checkpointSource`. `VerifyFrames` rejected duplicate IDs
inside the archive, and `Recover` rejected duplicates inside the surviving source,
but after a trimmed file disappeared those independent scans could accept its ID
again in a later suffix OPEN. A valid predecessor SEAL and unchanged overlapping
bytes did not detect that reuse. `VerifyCheckpointSource` now compares each
surviving OPEN's ID and first position against the archive before returning;
`OpenCheckpointSuffix`, checkpoint Publish/Recover/Trim share this check. An
identical surviving archived segment remains legal. The specification explicitly
states the check. Allocators must still exclude archived IDs before writing.

`TestCheckpointRejectsArchivedSegmentIdentityReuse` constructs a real sealed
archive, durably unlinks its source segment, creates a valid predecessor-linked
suffix with the same segment ID, and checks both public verification entry
points. Against the original implementation it failed with exit 1 because
verification returned nil; after the fix it passed with exit 0. Evidence is in
`.cache/tla/Checkpoints-identity-baseline-1uh1_olg` and
`.cache/tla/Checkpoints-identity-fixed-xuwmnjbk`. These commands used cached Go
dependencies, `GOMAXPROCS=2`, `GOFLAGS=-p=1` and a fresh private `/tmp` TMPDIR.
This bug is in checkpoint-aware local recovery, not the current genesis-only
`fsservice.New` path; fresh-genesis native fixtures do not exercise it. There is
no daemon checkpoint/trim integration added here. Intentional mutation controls
are not additional protocol findings.

All 18 final profiles completed locally on 30 October 2026 against module
SHA-256 `ce73aa834eb3174e1e858a8e5903e048ff625130fe1eb34f8c7cb47ea51a644e`.
Every private source/configuration snapshot matches the final checked source.
The actual public negative, coverage and positive Mage targets exited zero,
taking 8.23, 8.61 and 5.32 seconds respectively. The positive profiles exhausted
their finite graphs with zero queued states and Java exit zero. Controls and
witnesses stopped at their required counterexamples with Java exit 12.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `NegativeCoverage` | 7 | 7 | 3 | 12 |
| `NegativeArchive` | 34 | 21 | 5 | 12 |
| `NegativeSegment` | 224 | 97 | 9 | 12 |
| `NegativeReservation` | 5 | 5 | 2 | 12 |
| `NegativePayload` | 34 | 21 | 5 | 12 |
| `NegativeSeal` | 64 | 37 | 5 | 12 |
| `NegativeGenesis` | 114 | 64 | 8 | 12 |
| `NegativeSourceIdentity` | 188 | 99 | 9 | 12 |
| `WitnessReclaim` | 2,147 | 879 | 11 | 12 |
| `WitnessCaptureCrash` | 46 | 23 | 4 | 12 |
| `WitnessRenameCrash` | 282 | 123 | 7 | 12 |
| `WitnessUnlinkCrash` | 7,651 | 2,966 | 14 | 12 |
| `WitnessSecond` | 15,094 | 5,522 | 17 | 12 |
| `WitnessCollision` | 3,336 | 1,360 | 12 | 12 |
| `WitnessGenesis` | 211 | 93 | 6 | 12 |
| `Safety` | 2,957 | 1,036 | 22 | 0 |
| `Faults` | 115,221 | 32,128 | 30 | 0 |
| `Genesis` | 6,117 | 2,064 | 19 | 0 |

The final receipt index is `.cache/tla/checkpoints-qx3-final-receipts.json`;
the actual public target outer logs/exit receipts are in
`.cache/tla/Checkpoints-tlc-final-0bprpl6m`. Each indexed child retains its exact
executed source/configuration, jar/source hashes, arguments, resource bounds,
output and actual Java exit. Earlier exploratory negative runs are preserved in
`.cache/tla/checkpoints-qx3-development-history.json`. That first batch correctly
failed when TLC rejected a model representation error: empty payload symbols were
strings while populated payload symbols were tuples, causing exit 76 during set
comparison. The corrected model uses tuples consistently. This was a model
correction, not a protocol finding or successful negative control.

The final owning-package tests (`internal/journal/segment`, `internal/checkpoint`,
`internal/apply`), tagged Mage compilation, tagged vet, tagged errcheck and actual
Mage discovery all passed; outer logs and exit receipts are in
`.cache/tla/Checkpoints-final-commands-ennqf3h0` (commands 00–04; command 05 is the
superseded failed negative batch). The updated segment regression additionally
checks that an unchanged surviving archived segment is still accepted.
Go/Mage commands ran sequentially with `GOMAXPROCS=2`, `GOFLAGS=-p=1` and a fresh
private `/tmp` TMPDIR per command. `git diff --check` passed. No broad runtime Go
suite, unrelated model, lab, VM, SSH, FUSE, snapshot, production-data or
infrastructure operation ran. Exhaustive TLC evidence remains conditional on
finite fingerprints, not a collision-free proof for arbitrary bounds.

The merged checkpoint change also passed the full root-module Go suite
(`go test -p 1 -count=1 -timeout=120s ./...`), Linux/FreeBSD Mage builds,
whole-module FreeBSD cross-build, vet, errcheck, lint and tagged Mage checks.
All nine command receipts record exit zero in
`.cache/tla/Checkpoints-main-merge-gates-tok4u8k6`; the full Go suite completed
in 190.85 seconds using private `/tmp` scratch directories. The checkpoint
TLC/development/regression evidence was retained under the main `.cache/tla/`
with its original directory names. These local checks confer no native mount
or infrastructure acceptance.

## Handle lifetime and reclamation model (`px3`)

`Handles.tla` models the local service contract in
[Handles-and-locks.md](../../../docs/spec/Handles-and-locks.md). The projections run
with `mage tlaHandles`, deliberate defects with `mage tlaHandlesNegative`, and
reachability controls with `mage tlaHandlesCoverage`. Each handles profile has a
three-minute wall limit, one worker/CPU and 512 MiB maximum heap. The runner
retains the executed module/configuration snapshots, exact argv, source/checker
hashes, log and exit receipt in a private `.cache/tla/Handles*` directory. It uses
the pinned TLC 1.8.0 jar described above. A timeout is a failure.

`Lifetime` checks one regular object with one independent lookup and open
obligation, sharing a protected exact home pin. `Recovery` adds up to two crashes
and three serving generations. `Namespace` checks two initial regular objects, a
hard-link alias, rename replacement, unlink and creation of a fresh third object
at the old name, without crash. `NoVerifier` separately fixes the policy to absent
and checks that no sweep can obtain retirement authority. The root is separate
and permanently retained.
Acquisitions are bounded to one lookup/open per object/generation, and a drained
pin cannot be acquired again in that generation. The `WitnessPriorNew` search
uses the same three-generation bound to demonstrate selected prior release
references together with a new positively fenced release in one RECLAIM. These
are bounded projections, not an exhaustive combined namespace/two-crash model.

Append, protection/selection and apply are separate release and reclaim states.
A final combined drain retains its pin through protection; forgetting lookup
references cannot close an open, and closing an open cannot forget a lookup.
An unprotected append supplies no replay authority. Restart replays the exact
selected records, retains active old pins and their external obligations, and
changes the serving generation without fencing any old descriptor/cache path.
Only independent positive exclusion clears those old obligations. The retirement
lease serializes one cleanup against namespace/lifetime changes. Its proof binds
the current generation and metadata revision; object and reference-ledger
revision advances are represented by one shared counter in this projection.

Namespace names retain revision history even when their targets are removed.
Object allocation reservations and retirement tombstones survive payload deletion.
The safety oracle requires the original allocation payload tag, immutable handle
targets, nonreused IDs, unambiguous name revisions, complete selected release
references, no remaining pins/lookup/open obligations, zero links and an empty
reference ledger before reclamation. Here link counts and ledgers are derived
from the same protected namespace image. Foreign-home ledgers, directory payload
reclamation, real journal decoding and checkpoint/source trimming are outside
this model.

Busy and WouldBlock responses retain the payload and pins. With an absent
verifier, authorization is disabled for the entire profile; a dedicated witness
requires an old pin and payload to remain retained after a sweep request.
Uncertain append/protection/apply failures block the service and preserve state;
recovery uses a fresh image rather than synthesizing an empty payload. The model
represents retirement authentication, retention coverage and old-cache fencing as
trusted inputs, not implementations. It does not prove a production retirement
verifier, distributed serving/fencing authority, real FUSE/9p/mmap/lock behavior,
POSIX credentials, byte I/O, write/access-mode/chmod behavior, filesystem crash
consistency, arbitrary reference counts or progress under failures. No liveness
property is claimed.

Mutation controls remove the combined-drain guard, old-generation fence,
protection-before-release, prior-release inclusion, stable rename handle target,
allocation tombstone, monotonic name revision or preservation on uncertain
cleanup. They must produce `Safety` violations with exit 12. Witness controls
retain `Safety` first and require `WitnessAbsent` violations for independent
reference drains, retained Busy/WouldBlock/no-verifier resources, replacement
with both old descriptors open, old pins after restart, prior plus new releases,
release-only crash orphans, later authorized orphan cleanup and all four sides
of release/reclaim protection. Intentional mutation failures are controls, not
protocol findings.

### Recorded handle verification

All 23 final-source profiles completed locally on 30 October 2026 against module
SHA-256 `7e94cff21444f53c3349f5c3358c5498a4d30aa0881a281203ecff23ca8e2d3c`,
using the pinned TLC 1.8.0 jar and the 512 MiB/one CPU/worker bound. The four
positive profiles exhausted their queues with no errors. Eight negative controls
produced their expected `Safety` violation and eleven reachability controls
produced their expected `WitnessAbsent` violation, all with Java exit 12. No
profile timed out or required a heap increase.

| Configuration suffix | Generated | Distinct | Depth | Java exit |
| --- | ---: | ---: | ---: | ---: |
| `Lifetime` | 281 | 250 | 14 | 0 |
| `Recovery` | 490,022 | 365,437 | 34 | 0 |
| `Namespace` | 114,811 | 79,470 | 31 | 0 |
| `NoVerifier` | 3,403 | 2,493 | 16 | 0 |
| `NegativeDrain` | 38 | 32 | 5 | 12 |
| `NegativeFence` | 782 | 596 | 8 | 12 |
| `NegativeProtection` | 17 | 14 | 4 | 12 |
| `NegativeReleaseProof` | 170 | 147 | 9 | 12 |
| `NegativeRetarget` | 24 | 21 | 3 | 12 |
| `NegativeReuse` | 4,959 | 2,758 | 7 | 12 |
| `NegativeNameRevision` | 46 | 32 | 3 | 12 |
| `NegativeFabrication` | 17 | 14 | 4 | 12 |
| `WitnessDrains` | 1,235 | 937 | 9 | 12 |
| `WitnessRetain` | 358 | 292 | 7 | 12 |
| `WitnessNoVerifier` | 130 | 111 | 6 | 12 |
| `WitnessReplacement` | 1,066 | 575 | 6 | 12 |
| `WitnessOldPin` | 162 | 140 | 6 | 12 |
| `WitnessPriorNew` | 199,384 | 138,046 | 18 | 12 |
| `WitnessOrphan` | 342 | 281 | 7 | 12 |
| `WitnessSweep` | 3,710 | 2,810 | 11 | 12 |
| `WitnessBeforeRelease` | 59 | 52 | 5 | 12 |
| `WitnessBeforeReclaim` | 209 | 172 | 6 | 12 |
| `WitnessAfterReclaim` | 440 | 347 | 7 | 12 |

Actual public `mage tlaHandles`, `mage tlaHandlesNegative` and
`mage tlaHandlesCoverage` invocations returned zero in 38.78, 9.19 and 25.43
seconds respectively. Their outer command, environment, log and exit receipts
are `.cache/tla/Handles-mage-checks-mtrihclx`; each child also retains its exact
executed source/configuration, hashes, argv, log and explicit exit status. The
index `.cache/tla/handles-px3-receipts.json` maps every table row to its private
`Handles*` evidence directory. Depths for deliberately stopped controls describe
the searched prefix, rather than an exhausted graph. TLC fingerprint collision
limits apply as described above; these are bounded model results, not an
arbitrary-size mathematical proof.

The final retention witnesses acquire an open, unlink, crash/restart with its
old pin intact, then receive Busy/WouldBlock or an absent-verifier response while
the pin is actually present. The orphan witness unlinks before protecting the
final release, crashes before RECLAIM and recovers the retained orphan. Its
separate sweep witness then obtains new retirement authority and reclaims it.
The prior/new witness reaches generation 3 with one previously selected release
and a second active old pin, positively fences that pin, protects its release
and includes both exact references in RECLAIM. The replacement witness keeps
both source and replaced descriptors open while alias/rename/new-name creation
preserve the original allocation targets and payloads.

Initial verification against module SHA-256
`9ae665c03360df5fa33703d76fcdd0548a6fa1f774c7a27afe1fce2e7c36ee40`
also passed its public targets, but post-run trace inspection exposed witness
undercoverage: retention responses could precede pin acquisition, and the orphan
predicate permitted unlink after restart. Observations now record pins present
at the response, and the orphan predicate requires an actual recovered orphan.
Those historical snapshots and weaker traces remain in
`.cache/tla/Handles-mage-checks-vz2c3d2o` and
`.cache/tla/handles-px3-initial-receipts.json`; they are not substituted for the
final-source results above. An earlier preparation refinement also separated the
fixed absent-verifier profile from a nondeterministic response alongside enabled
authorization. These were model coverage issues, not protocol findings.

Tagged Mage compilation (`go test -tags mage -run '^$' .`), tagged `go vet`,
`errcheck` and Mage discovery passed with `GOMAXPROCS=2`, `GOFLAGS=-p=1` and
private `/tmp` Go temporary roots. Their exact commands and terminal zero exits
are retained in `.cache/tla/Handles-mage-checks-vz2c3d2o`; the Go runner bytes were
unchanged by the subsequent model-only refinement. No service runtime suite,
normal/takeover model rerun, lab, VM, SSH, FUSE or kernel operation was performed.
Comparison with the existing service/storage/apply implementation established no
genuine protocol or implementation finding requiring a change to
`Handles-and-locks.md` or `internal/`.


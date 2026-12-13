# Plan report: emergency, membership, versioning and security split (lr3, mr3, rw3, nr3, rr3, pr3)

Date: 2026-12-13. Host: `vm` (cloud container, `uname -n`).
Kind: report only. No code, spec or tracker change was made. Base: `main` at
`38656f5`.

The rule used throughout (from the request): **pre-zq3** means specs, TLA
models, wire codecs, pure Go state machines and sim tests in new or existing
`internal/` packages that do not change fsservice, normalnode or daemoncli
behaviour. **post-zq3** means anything that wires those packages, changes the
live transport greeting or admin dispatch, or runs in the lab.

Note: the tracker text names module `github.com/snonux/homelabfs`. The real
module is `git.buetow.org/homelabfs` (`go.mod:1`). Workers should use the real path.

---

## 1. What exists today

### 1.1 Specs

| Area | Document | State |
|---|---|---|
| Emergency protocol | `docs/spec/Emergency.md` (kr3, 559 lines) | Full design contract: singleton host-side registry (l.100–110), `hfsctl emergency` UX (l.151–191), durable control and restart (l.193–246), activation phases PLANNED→EMERGENCY_ACTIVE (l.248–283), local-only commit (l.285–309), recovery-only admission (l.311–349), final barrier and exit steps 1–6 (l.351–430), retention/stop-writes/archive (l.432–482), format gates (l.484–528), E01–E04/M02/SEC05 outcomes (l.530–541). The gz3 all-origin composition section (l.21–72) was added later. Unimplemented. |
| Emergency format | `docs/spec/Emergency-format.md` (qw3, 1281 lines) | Exact 2.0 schemas: `HFS2OBJ` object envelope (l.29–38), tagged `RecordRef`/`AuthorityRef`/`RequestID2` (l.55–80), journal 2.0 with transformation T and kinds 128–133 (l.121–253), control objects kinds 2–9 (l.326–420), loss namespaces and registration before path resolution (l.516–606), checkpoint/exit/migration objects kinds 10–21 (l.607–795), protocol 2.0 Hello and whole-unit migration (l.796–885), Python golden generator (l.887+). Unimplemented. **Written against v1 normal; see gap G1.** |
| Operator view | `docs/Emergency-mode.md` | Summary of the above, all-origin wording updated. |
| Normal format 3.0 | `docs/spec/Normal-format.md` (ez3 + R01/RC addenda) | Implemented as codecs. Keeps journal/protocol/control/recovery 2.0 and `HFS2OBJ` reserved for emergency (l.9–15); says `rw3` owns emergency composition and `rr3` owns whole-unit upgrade and source import gates (l.14–15, 204–208). `HFSNCAP` descriptor features 1/3 (l.317–327). |
| Takeover | `docs/spec/Takeover.md` | All-origin recovery, R17 restart, fr3 promotion/partner replacement, RC04 full restart/accept-loss, RC01/RC02 addenda. Relevant: replacement B must come from installed placement R; a new node "cannot become B' (or A') until a separate placement transition (`nr3`) puts it in R for every closure member" (l.1035–1043); normal vs emergency generations and the **open** emergency-side loss_hold check owned by qw3/rw3 (l.1487–1524); normal3 typed identity namespace (l.1526–1590); v1 appendix: joint transition "with old and new group majorities" not specified, fourth-node membership changes rejected (l.3463–3471, F05 row l.3595). **No joint/overlapping configuration section exists yet.** |
| Cluster and ownership | `docs/Cluster-and-ownership.md` | S (admitted origins) vs R (placement) separate (l.11); no automatic replica-set redistribution (l.11); all-origin boundary is "not a two-of-three placement quorum" (l.13–21); a fourth node adds no etcd voter (l.23). |
| Security | `docs/Security.md` | Listener binding, address mapping, per-volume authorization, emergency override, removal/rotation, admin and etcd RBAC, SEC01–SEC10 table (l.106–119). |
| Coordination | `docs/spec/Coordination.md` | Three etcd capabilities (Daemon/Controller/Operator) with RBAC ranges (l.26–59); `Policy` format 1 with normal/emergency mode and recovery-only peers (l.61–86); closure reservation RC02/RC10. |
| Transport | `docs/spec/Transport.md` | Exact numeric binding, no DNS/wildcard/IPv4-mapped/zone (l.24–33); registry address check and incarnation pin (l.35–52); bounds, Revoke, InstallRegistry, mandatory Authorizer (l.134–178); normal control carriage (R01). Live greeting is protocol 1.0. |
| Administration | `docs/spec/Administration.md` | Per-volume socket, kernel peer credentials, levels Read/Control/Recovery; "only the daemon's effective UID is admitted" and "Recovery authority remains unimplemented and denied" (l.41–48). |
| TLA | `spec/tla/Emergency.tla` (nx3, 365 lines, 24 cfgs) | Bounded model of singleton intent, exclusion, named recovery-only peer, explicit exit (README l.925–1135). Fixed Owner, "one normal writer/owner" (README l.970–994): **predates the all-origin model** (gap G6). No membership model; README l.994 "no membership removal, fourth-node replacement". `AllOrigin.tla` covers normal recovery (RC06). |
| Reviews | `docs/reviews/20261030-task-reconciliation.md` | Rows for lr3 (l.45), mr3 (l.46), rw3 (l.47), nr3 (l.50), pr3 (l.53), rr3 (l.55). |

### 1.2 Code

| Package | What exists that these tasks can reuse |
|---|---|
| `internal/coord` | `Policy` with `Normal`/`Emergency` mode, `EmergencyGeneration`, `ServingNode`, `RecoveryPeer` list; `CheckRecovery` grants only recovery-transfer scope (`policy.go:38–53`); normal allocation is refused in emergency mode (`policy.go:71–73`). Capabilities Daemon/Controller/Operator (`types.go:12–21`). Closure reservation `Reserve`/`Activate` (RC10). Embedded-etcd tests with real TLS + RBAC, write denial and expired client certificate (Coordination.md l.316–322). |
| `internal/cluster` | Static registry v1: node admission `admitted`/`pending`/`removed` (`registry.go:12–21`), per-node `replication_addresses` list (`config.go:36–40`), `CheckPeer`, `CheckAssignment`, `CheckOrigin`; v1 placement is fixed Primary/Sync/Async roles (`registry.go:241`). |
| `internal/transport` | Exact-address Endpoint, `Revoke` and `InstallRegistry` close every session (`endpoint.go:208–252`), `ExpectIncarnation`, resource bounds and fallback tests (`resources_test.go`, `TestPinnedListenerNeverFallsBack`), normal3 `HFSNCAP`/`HFSNREC` codecs and a `Negotiator` hook (`endpoint.go:385–417`). The live greeting is hard-coded 1.0 (`handshake.go:46–58`). |
| `internal/replication/authz` | Normal-role Authorizer (R03): origin/sequencer/memory/forwarder roles, one expected incarnation per node, promise floor (RC07). Checks role, authority, epoch, incarnation and sequence per frame. |
| `internal/admin` | Kernel peer-credential socket, levels Read/Control/Recovery (`types.go:17–24`), recovery always denied (`server.go:121–128`), bounded audit (`audit.go`); loss plan/approval/audit codecs (`loss_codec.go`) and evidence report codec — the template for emergency plan/approval codecs. |
| `internal/journal/record` | v1 codec with 9 Journal-format goldens; normal3 codecs, `VerifyNormalGraph`, kind-19 loss record, typed `NormalRequestID`/`NormalNamespace`. `NormalAuthority.Admitted` (S, min 3, max 4096) is separate from `NormalVolume.Replicas` (R, min 3, max 4096) (`normal_types.go:33–51`). No emergency 2.0 code anywhere. |
| `internal/recovery/*` | `transition` controller (RC09/RC12: step store, materialize, install), `promotion` (pair choice, B replacement within R), `rejoin` (returning owner, divergent-suffix quarantine), `fullrestart`, `evidence`, `loss` (accept-loss machine with emergency hold through the `Emergency` interface, `effects.go:50–62`, and `MemEmergency` sim registry), `promise`, `fence`, `selection`. |
| `internal/replication/*` | `receiver` with resumable private staging (RC21), `delivery.Sender` catch-up (R16), `sequencer`, `origin`, `memory`, `verify`, `simtest` world and trace harnesses. |
| `internal/retention`, `internal/checkpoint/closure` | v3 trim executor with delivery-base awareness (RC20), closure checkpoints. |

### 1.3 Verify items already covered

| Task | Verify item | Status |
|---|---|---|
| lr3 | Sim E01, E02 | **Not covered.** Only the TLA model covers activation and restart (`EmergencyNegativeFence`, `EmergencyWitnessRestart`, …). No Go code. |
| mr3 | Sim E03, E04, M02 | **Not covered.** TLA covers named peer and exit (`EmergencyWitnessExit`, `EmergencyNegativePeer`). M02's "known member rejoins automatically" half exists as the RC15 rejoin machine and sim R07, but not the emergency-barred half. |
| rw3 | Goldens, round trips, fuzz, mixed reader | **Not covered.** The Python generator in Emergency-format.md l.887+ defines the normative vectors; nothing in Go. The normal3 reader already rejects v1/E2 bytes (`normal_codec.go:46`). |
| nr3 | Sim M01, F05 with a fourth node | **Not covered.** RC12 fixtures use a fourth admitted *origin* W (`transition/rc12_fixture_test.go:14`), not a fourth placement replica. F05 exists only as a declarative lab-runner row. |
| rr3 | Mixed-version sim; previous-version goldens | **Partly.** v1 goldens and normal3 goldens exist with mutual rejection. No negotiation, no inventory, no mixed-version sim. |
| pr3 | SEC01–SEC10 | **Partly.** Exact binding and no fallback (SEC01/SEC03 local parts), identity mismatch (SEC02 parts, transport + authz), revoke and registry replacement close sessions (SEC04 parts), coord `CheckRecovery` (SEC05 policy part), admin peer credentials (SEC06 parts), transport bounds (SEC07 parts), etcd expired-certificate and RBAC denial (SEC08). No security event log. SEC09 (ZFS keys) and the WireGuard parts of SEC01/03/10 need the real f3s topology. |

About **hr3**: the request says hr3 may already be partly covered. It is not
merged. Simulation.md l.341 still lists `hr3` runtime adapters as pending. The
emergency and membership sims below do not need hr3: they reuse
`internal/replication/simtest` and the recovery harnesses, the same way
RC13–RC17 did. The part of the earlier splits that overlaps these tasks comes
from **gr3/RC04/RC17**: the normal3 loss namespace (Takeover.md l.1526–1590,
`recovery/loss/namespace.go`), the emergency hold in the loss machine, and the
plan → approval → apply pattern in `admin/loss_codec.go`. The split reuses
those pieces and does not redo them.

---

## 2. The split

IDs use the prefix **EM** (emergency/membership split). 24 pre-zq3 tasks and
4 post-zq3 stubs (EW1–EW4).

### 2.1 Dependency graph

```mermaid
graph TD
  EM01[EM01 spec: E2 x normal3 composition]:::spec
  EM02[EM02 E2 envelope, primitives, Approval, goldens]
  EM03[EM03 tagged refs, EmergencyAuthority, RequestID2 routing]
  EM04[EM04 control objects 2-9,21 + HFS2PTR]
  EM05[EM05 journal 2.0 frames + graph]
  EM06[EM06 checkpoint/exit/migration objects 10-20]
  EM07[EM07 spec: Versioning.md + M03 sim def]:::spec
  EM08[EM08 capability negotiation + E2 Hello codec]
  EM09[EM09 on-disk inventory + M03 sim]
  EM10[EM10 TLA: Emergency all-origin]:::spec
  EM11[EM11 emergency control registry]
  EM12[EM12 activation controller, sim E01]
  EM13[EM13 boot gate + emergency authorizer]
  EM14[EM14 local-only protection + restart, sim E02]
  EM15[EM15 recovery-only admission, SEC05]
  EM16[EM16 final barrier + exit, sims E03, M02]
  EM17[EM17 retention/stop-writes/archive, sim E04]
  EM18[EM18 spec: joint placement section]:::spec
  EM19[EM19 TLA: placement/fourth node]:::spec
  EM20[EM20 normal3 placement record + policy v2]
  EM21[EM21 placement move controller, sims M01/F05]
  EM22[EM22 SEC coverage map + security events]
  EM23[EM23 transport/registry hardening tests]
  EM24[EM24 admin privilege + emergency admin codecs]

  EM01 --> EM03
  EM02 --> EM03
  EM03 --> EM04
  EM03 --> EM05
  EM03 --> EM06
  EM04 --> EM06
  EM07 --> EM08
  EM02 --> EM08
  EM07 --> EM09
  EM08 --> EM09
  EM02 --> EM09
  EM04 --> EM11
  EM11 --> EM12
  EM05 --> EM12
  EM10 --> EM12
  EM11 --> EM13
  EM13 --> EM14
  EM05 --> EM14
  EM13 --> EM15
  EM15 --> EM16
  EM14 --> EM16
  EM06 --> EM16
  EM06 --> EM17
  EM11 --> EM17
  EM18 --> EM19
  EM18 --> EM20
  EM19 --> EM21
  EM20 --> EM21
  EM22 --> EM23
  EM04 --> EM24

  EM12 & EM14 & EM16 & EM17 & EM24 --> EW1[EW1 post-zq3: emergency wiring + lab E01-E04]:::post
  EM09 --> EW2[EW2 post-zq3: rolling-upgrade wiring + M03 lab]:::post
  EM21 --> EW3[EW3 post-zq3: placement wiring + M01/F05 lab]:::post
  EM23 & EM24 --> EW4[EW4 post-zq3: security wiring + f3s SEC tests]:::post
  classDef spec fill:#eef,stroke:#669
  classDef post fill:#fee,stroke:#a66
```

Edges in plain text (for readers without mermaid):

```
EM01 ─┐
EM02 ─┴─> EM03 ─┬─> EM04 ─┬─> EM06 ─┬─> EM16
                │         │         └─> EM17
                │         ├─> EM11 ─┬─> EM12 (also needs EM05, EM10)
                │         │         ├─> EM13 ─┬─> EM14 (also needs EM05) ─> EM16
                │         │         │         └─> EM15 ─> EM16
                │         │         └─> EM17
                │         └─> EM24
                ├─> EM05 ─> EM12, EM14
                └─> EM06
EM07 ─┬─> EM08 (also EM02) ─> EM09 (also EM02)
      └─> EM09
EM10 ─> EM12
EM18 ─┬─> EM19 ─┐
      └─> EM20 ─┴─> EM21
EM22 ─> EM23
```

Roots with no dependency, which can start today: **EM01, EM02, EM07, EM10,
EM18, EM22.**

### 2.2 Task table

Each task: description with references; dependencies; gate; files; smallest
credible verification. "Package" names are proposals. A worker may rename one,
but must keep the file sets apart so parallel tasks do not collide.

---

#### Track A: emergency representation (rw3)

**EM01 — Spec: compose Emergency format 2.0 with normal 3.0** (rw3)
- Emergency-format.md is defined over v1 normal: `RecordRef` has encodings 1 (v1)
  and 2 (v2) only (l.61), `AuthorityRef` tag 1 is `NormalAuthorityV1` (l.65),
  `History` uses v1 `Position` (l.339), journal 2.0 inherits the v1 header and
  bodies through T (l.121–183), and `MODE_INSTALL`/`ExitPrepare` restore a v1
  normal authority vector (l.196, 646). Normal-format.md l.9–15 makes `rw3` own
  the composition with normal3; the reconciliation row l.47 requires it.
- Write an addendum to Emergency-format.md that decides: a `RecordRef` encoding
  and `AuthorityRef` tag for normal3 (`NormalRef`, normal3 authority hash);
  `History`/`Vector` over normal3 `NormalCut`/`OriginStream`; whether journal
  2.0 mode-1 (v1 normal inside v2) survives, or whether normal history after exit
  is normal3 only; the exit target (normal3 successor authorities for
  `MODE_INSTALL`, `ExitPrepare`, `CheckpointAcceptance` tag 1); how E
  `Checkpoint` (kind 10) relates to the normal3 closure checkpoint (`HFSNOBJ`
  kind 2, Normal-format l.640); the Plan field binding the observed
  coordination `loss_hold` (Takeover l.1515–1524, see G4); and that
  emergency streams are the survivor's own stream (l.126 vs all-origin
  `OriginSource`).
- Mark the decisions "decided under the owner's delegation; the owner may
  override", as RC01/RC02 did. Keep every existing qw3 golden byte unchanged;
  new vectors go in new fixtures.
- Deps: none. **Gate: pre-zq3** (spec only).
- Files: `docs/spec/Emergency-format.md` (new addendum section at the end),
  one-line cross-references in `docs/spec/Normal-format.md` l.14–15 and
  `docs/spec/Emergency.md` l.523–528.
- Verify: the Python generator in Emergency-format.md still prints the same
  bytes/hashes (run it); every gap G1–G4 below has a numbered decision; doc
  review.
- This is the **long pole** of tracks A, C and D.

**EM02 — E2 object envelope, primitives, Approval and golden fixtures** (rw3)
- New package for the parts of Emergency-format that do not depend on EM01:
  `Object` envelope `HFS2OBJ` with CRC32C and the 4 MiB cap (l.29–38),
  `ObjectRef`, bounded primitives and sorted-set rules (l.20–53), `ClosureKey`,
  `NodeLaunch`, `Budget`/`VolumeBudget` arithmetic, `Scope`, `File`
  (l.335–388), Approval kind 5 (l.399, no RecordRef).
- Run the Python generator from l.887+ once, and commit its printed vectors as
  hex testdata with a README naming the generator's source lines. Later codec
  tasks consume these fixtures.
- Deps: none. **Gate: pre-zq3.**
- Files: new `internal/journal/emergency/` (`object.go`, `primitives.go`,
  `budget.go`, `approval.go`, `testdata/`, `golden_test.go`). Do not touch
  `internal/journal/record`.
- Verify: byte-equal goldens for the envelope and Approval; negatives (unknown
  kind, nonzero reserved, bad CRC, length 23/4 MiB+1, unsorted/duplicate set,
  zero UUID, budget overflow, `stop_at+reserve > ceiling`); 30 s fuzz of the
  decoder; `GOOS=freebsd go build ./...`.

**EM03 — Tagged refs, EmergencyAuthority and RequestID2 routing** (rw3)
- `RecordRef` (with the normal3 encoding from EM01), `AuthorityRef`,
  `Namespace`, `RequestID2`, `EmergencyAuthority` (object kind 1),
  `SuccessorDescriptor`, `EmergencySuccessor`, `ProspectiveRef` (l.55–120,
  341–380).
- The pure registration predicate `may_register` (l.516–560, fixture
  l.998–1030): refuse tag 1 after any loss, a barred namespace serial, a wrong
  registry, or lost continuity, **before** path resolution. Keep the E2 and
  normal3 namespaces disjoint (Takeover l.1583); compose with
  `recovery/loss/namespace.go` through an interface. Do not edit that file.
- Deps: EM01, EM02. **Gate: pre-zq3.**
- Files: `internal/journal/emergency/refs.go`, `authority.go`, `identity.go`
  and tests.
- Verify: goldens for each tagged form; protection tag changed at one key is
  corruption; `encoding=1` with `protection=2` rejected; registration
  predicate table test copying every assert in l.998–1030; fuzz.

**EM04 — Control-plane objects (kinds 2–9, 21) and the HFS2PTR pointer** (rw3)
- Plan, Selection, Control, Grant, LossIdentity, LaunchEvidence, Revocation
  (l.396–403), RegistryFrontier (l.651), the action/loss consistency rules
  (l.405–416), and the 50-byte `HFS2PTR` control pointer (l.860–867, target
  kind 4).
- LaunchEvidence decodes the shape only. Its verifier is an interface whose
  only production value is "unimplemented → refuse": the strict artifact
  codec belongs to `lv3` (l.414–416), which is not in the repository.
- Add the Plan `loss_hold` observation field decided in EM01.
- Deps: EM03. **Gate: pre-zq3.**
- Files: `internal/journal/emergency/control_*.go`, `pointer.go` and tests.
- Verify: round trip and goldens for every kind; Plan negatives (loss=1 with
  action≠2, excluded cut without loss, overlapping scope sets, missing budget
  volume, successor descriptor that names a later object); LaunchEvidence with
  the default verifier is refused; fuzz.

**EM05 — Journal 2.0 frames and emergency graph validation** (rw3)
- v2 frame header (major 2, l.123–127), `/v2/` segment paths, the
  mode+AuthorityRef payload prefix (l.131–139), transformation T for the
  inherited kinds that EM01 keeps (l.141–183), new kinds 128–133
  `E_COMMIT`…`MODE_INSTALL` (l.191–196), and `VerifyEmergencyGraph`:
  mode-tag confusion, ACCEPT for an EMERGENCY candidate or with reporter =
  owner, self-partner, normal proof relabelled as emergency, missing
  dependency, graph caps (l.48–53).
- v1 frames nested in Evidence decode through the existing v1 decoder,
  unchanged. A v2 reader never gives a v1 decoder v2 defaults (l.17–18).
- Deps: EM03 (and EM01). **Gate: pre-zq3.**
- Files: `internal/journal/emergency/frame*.go`, `kinds_*.go`, `graph.go`.
  Read-only use of `internal/journal/record`; no edit there.
- Verify: goldens from the generator for E_COMMIT/E_PROTECT/abort candidate;
  each inherited kind round trips and an altered T byte fails; graph negatives
  listed above; 60 s fuzz; race test of the decoder.
- Size warning: the largest codec task. If one worker's context does not fit,
  split T for inherited kinds (EM05a) from kinds 128–133 plus the graph
  (EM05b), in that order.

**EM06 — Checkpoint, coverage, archive, exit and migration objects (10–20)** (rw3)
- `CheckpointAcceptance`, `PairReceipt`, `Coverage2`, `Obligation`
  (l.611–637) and objects 10 Checkpoint … 20 Migration (l.640–650), plus
  data/journal `format.json` major 2 (l.853–858).
- Validation local to each object: PairReceipt has exactly one owner and one
  peer (l.626); coverage method 1/2/3 matches the source kind; replica memory
  receipt is never coverage; `literal=1` needs exact frames.
- Deps: EM03, EM04 (pointer and Control refs). **Gate: pre-zq3.**
- Files: `internal/journal/emergency/checkpoint*.go`, `exit.go`,
  `migration.go`, `format_marker.go` and tests.
- Verify: goldens for the CheckpointAcceptance fixtures (l.1115+) and the
  historic E coverage case (l.1173+); negatives from the conformance table
  (l.1254–1272) that concern these objects; fuzz.

#### Track B: versioning (rr3)

**EM07 — Spec: version and rolling-upgrade compatibility matrix** (rr3)
- New `docs/spec/Versioning.md`: one table of every versioned surface (journal
  v1/normal3/E2, transport greeting 1.0, `HFSNCAP` features 1/3, `HFSWIRE2`,
  storage `format.json` and catalog major, checkpoint `manifest.json` vs
  `manifest.hfs`, CURRENT pointers, admin protocol 1, coord policy format 1,
  static cluster config v1), each with its reader, the versions it accepts,
  and its refusal behaviour.
- Specify: where negotiation happens (G7: 1.0 greeting vs normal3 HELLO tag 22
  vs E2 `HFSWIRE2` Hello), per-connection readiness binding, source-version
  import validators that bind original bytes, whole-unit upgrade (Emergency-
  format l.817–885), downgrade refusal, foreign volume UUID, and
  `UNSUPPORTED_VERSION` without rewrite (l.876–885; Integration-tests M03).
- Add the M03 mixed-version sim definition to `docs/spec/Simulation.md`.
- Deps: none (it lists E2 as reserved and points at EM01 for the composition).
  **Gate: pre-zq3.**
- Files: new `docs/spec/Versioning.md`, a new section in
  `docs/spec/Simulation.md`, a link line in `docs/Packaging-and-rollout.md`.
- Verify: every row cites the spec line that defines the version; doc review.

**EM08 — Capability negotiation and the E2 Hello codec** (rr3, plus rw3's protocol part)
- New package that, given local and peer descriptors (1.0 greeting, `HFSNCAP`
  1/3, `HFSWIRE2` Hello l.798–803), computes the exact intersection, refuses
  downgrade and unknown features, and binds the result to one session; one
  implementation of the existing `transport.Negotiator` hook
  (`endpoint.go:385–417`). The Endpoint default and the live greeting stay
  unchanged.
- E2 protocol message codecs (kinds 1–5, status codes 0–8, l.803–821) as a
  representation-only file next to `transport/normal_codec.go`.
- Deps: EM07, EM02 (ObjectRef in Hello). **Gate: pre-zq3** (no Endpoint
  default change).
- Files: new `internal/compat/negotiate*.go` (avoid `internal/version`, which
  collides with `internal/version.go`), new `internal/transport/emergency_codec.go`
  and tests. No edit to `endpoint.go` or `handshake.go`.
- Verify: table test of descriptor pairs (equal, disjoint, feature mismatch,
  downgrade attempt, unknown major); session-binding test over the existing
  negotiator test seam (`negotiate_test.go`); E2 message goldens and fuzz.

**EM09 — On-disk version inventory, cross-version goldens and sim M03** (rr3)
- A read-only classifier that walks a store root and reports every marker it
  finds (data/journal `format.json` major, `segments/` v1 vs `origin-v3/` vs
  `/v2/`, checkpoint manifests, CURRENT pointer magic) as supported or
  `UNSUPPORTED_VERSION`; it never opens files for write.
- A cross-version golden matrix: v1 reader rejects normal3 and E2 goldens,
  normal3 reader rejects v1 and E2, E2 reader decodes v1 only through the v1
  decoder.
- Sim M03: three simulated nodes with different capability sets (v1 only,
  normal3, normal3+E2); a whole unit stays closed until every reader that can
  touch it is upgraded; foreign volume UUID and downgrade are refused; the bytes
  are SHA-256-identical before and after.
- Deps: EM07, EM08, EM02. **Gate: pre-zq3.**
- Files: new `internal/compat/inventory/`, `internal/compat/simtest/`. Read-only
  use of `internal/storage` and `internal/journal/segment`.
- Verify: `go test ./internal/compat/...` with the M03 sim; before/after hash
  of every fixture file; race test.

#### Track C: emergency activation and node gate (lr3)

**EM10 — TLA: Emergency model with all-origin entry and exit** (lr3, mr3)
- Extend `spec/tla/Emergency.tla` (or add `EmergencyAllOrigin.tla`) so entry
  starts from all-origin normal history: an outside origin W holds the only
  durable COMMIT while A holds it in RAM, and there is an issued-grant frontier
  (Emergency.md l.23–41). Exit restores remote W+A and owner-origin A+B
  (l.57–61). Add the cross-flow `loss_hold` exclusion (Takeover l.1505–1524).
- New negatives: activation that ignores W's unique COMMIT, exit to a
  single-copy normal, emergency intent while `loss_hold`. Keep the existing 24
  configs passing.
- Deps: none. **Gate: pre-zq3.**
- Files: `spec/tla/Emergency*.tla`, new `.cfg` files, `spec/tla/README.md`
  emergency section, magefile targets if a new module is added.
- Verify: `mage tlaEmergency`, `tlaEmergencyNegative`, `tlaEmergencyCoverage`
  under the pinned TLC 1.8.0, with receipts as in README l.1082–1135.

**EM11 — Emergency control registry state machine** (lr3)
- The host-side singleton registry (Emergency.md l.100–110,
  Emergency-format l.326–334, 516–535): CAS of Control against its exact
  predecessor, ENROLLED→INTENT, generation and designated-node binding,
  `namespace_serial`/bars, `deny_v1`, grant/revocation append,
  RegistryFrontier continuity. A restored older CURRENT cannot lower the
  frontier. Lost continuity blocks for good. No file is created on boot.
- Immutable records with exclusive create, file sync, pointer replace and
  parent sync (Emergency.md l.215–220) on `vfs.Simulator`, plus a memory backend.
- The emergency-side `loss_hold` check: preview/apply refuse while coordination
  holds `loss_hold` for a member closure, through a narrow interface over
  `coord` (Takeover l.1515–1524). Implement `recovery/loss.Emergency` for the
  real registry, so RC17 stops using only `MemEmergency`.
- Deps: EM04. **Gate: pre-zq3.**
- Files: new `internal/emergency/registry/`. No edit to `internal/coord`
  (read through its client interface).
- Verify: crash at every sync boundary on `vfs.Simulator`; two competing plans
  against one predecessor give exactly one winner; restore-old-CURRENT and
  continuity-loss tests; `loss_hold` refusal; race test.

**EM12 — Activation controller and sim E01** (lr3)
- Phases PLANNED, EXCLUDING, SELECTING, LOCAL_DURABLE, ACTIVATING,
  EMERGENCY_ACTIVE (Emergency.md l.248–258) with a step store and resume by
  transition UUID (l.166–167). Plan/approval check: digest, action, window,
  CAS predecessor (l.177–184).
- Exclusion goes through the LaunchEvidence verifier interface (EM04). The sim
  uses a test double; production has no verifier and refuses.
- Selection reuses `recovery/selection` and `recovery/evidence` for the full
  all-origin survey (l.31–41). LOCAL_DURABLE writes the selected graph as
  `E_IMPORT`/Selection objects (EM05, EM04).
- Sim E01: refuse on quorum loss, valid admin identity, old etcd majority,
  higher claimed epoch, wrong/partial/replayed proof, hung stop, missing guard
  (l.534); crash at every step resumes the same attempt.
- Deps: EM11, EM05, EM10. **Gate: pre-zq3.**
- Files: new `internal/emergency/activation/`; sim scenario in its own
  `*_sim_test.go`. Section "Activation scenario E01" in `docs/spec/Simulation.md`.
- Verify: `go test ./internal/emergency/activation -run E01`; every negative
  leaves the registry and stores unchanged; race test.

**EM13 — Emergency boot gate and peer-rejecting authorizer** (lr3, SEC05)
- A pure boot decision: load identity, promises, control and guard evidence
  **before** any network acceptance (Emergency.md l.222–228,
  Emergency-format l.825–835). Outcomes: designated → `RECOVERING_EMERGENCY`;
  any other member → barred; unknown, corrupt or missing control → refuse.
- An emergency `transport.Authorizer`: in emergency mode it refuses every
  normal session and join from barred peers even with valid transport identity
  and old registry entries (l.313–318); it admits recovery-only grant sessions
  only for transfer kinds; it closes established sessions when the policy
  changes. Use `coord.Policy.CheckRecovery` for the etcd mirror (see G5).
- Deps: EM11. **Gate: pre-zq3** (the Authorizer is installed by nothing yet).
- Files: new `internal/emergency/gate/`. No edit to `replication/authz` or
  `transport`.
- Verify: unit tables per role and mode; transport loopback test with a
  barred peer holding a valid registry entry (refused, session closed); boot
  decision table including corrupt and rolled-back control.

**EM14 — Local-only protection, survivor restart and sim E02** (lr3)
- The emergency protection predicate: complete ordered operation,
  commit/decision and all transitive dependencies locally synced before
  protected completion (Emergency.md l.287–302). Sync failure or ENOSPC gates
  and keeps the operation uncertain.
- Survivor restart replays the selected manifest plus the suffix, never the
  applied tree or a shorter stream (l.45–49); a new incarnation inherits no
  receipts (l.230–241).
- Sim E02: restart keeps generation, designated node and deny policy; the
  durable emergency outcomes are replayed; old peers booting old state are
  refused and do not autojoin (l.535).
- Deps: EM13, EM05. **Gate: pre-zq3.**
- Files: new `internal/emergency/local/`; sim test file there.
- Verify: `go test ./internal/emergency/local -run E02`; crash after each sync
  boundary; injected ENOSPC gates without a success reply.

#### Track D: emergency admission, exit and retention (mr3)

**EM15 — Recovery-only admission and revocation (SEC05)** (mr3)
- Admit-plan → Grant on the registry; revocation persists first, closes
  sessions and keeps transfer pins (Emergency.md l.319–338). Reconnect or
  restart revalidates the grant and current incarnation.
- The receiver writes into private gated staging (reuse
  `replication/receiver` staging, RC21) and classifies and quarantines
  divergent old suffixes (reuse `recovery/rejoin`, RC15) (l.340–349).
  Interrupted copy resumes from verified durable coverage.
- Sim: the E03 admission half (partial baseline/suffix, grant restart, lost
  replies) and SEC05 (barred peer with valid identity refused; recovery-only
  peer never serves or ACKs).
- Deps: EM13 (and EM11). **Gate: pre-zq3.**
- Files: new `internal/emergency/admit/`.
- Verify: sim tests named `E03Admit*` and `SEC05*`; crash at each grant and
  revoke step; staging never published.

**EM16 — Final barrier, explicit exit and sims E03 and M02** (mr3)
- The six exit steps (Emergency.md l.360–398): exit intent and closure
  reservation, final cut F (`FinalCut`), both prospective incarnations durably
  hold F (two `PairReceipt`s), coordination rebuilt as a new lineage (the coord
  memory backend), normal3 successor authorities installed (reuse
  `recovery/transition` install), `NORMAL_REQUIRED` on both, then
  `EXIT_COMMITTED` before any gate opens. No local-only completion after
  `NORMAL_REQUIRED` (l.406–412). Exclusions persist after exit (l.416–422).
- Sim E03 exit half: crash at every step resumes the same attempt; one receipt
  only, wrong B incarnation, partial MODE_INSTALL keep gates closed
  (Emergency-format l.1271).
- Sim M02: after exit, an unbarred known member rejoins automatically through
  the RC15 rejoin machine; a barred member is refused.
- Deps: EM15, EM14, EM06, EM01. **Gate: pre-zq3.**
- Files: new `internal/emergency/exit/`.
- Verify: `go test ./internal/emergency/exit -run 'E03|M02'`; the gate-release
  oracle never sees ServingReady before both EXIT_COMMITTED records.

**EM17 — Emergency retention, stop-writes, archive check and sim E04** (mr3)
- Budget admission forecast for the whole closure, stop-writes before the
  reserve, protected reserves, never abort a COMMIT to free space
  (Emergency.md l.441–461). Obligations for every offline or barred replica
  (l.434–439). Optional archive: verify the complete recovery set (Archive and
  Retrieval objects) before any trim through `internal/retention`'s v3 executor
  (l.463–482). Disk loss without an external set → closure unavailable.
- Sim E04 (l.537).
- Deps: EM06, EM11. **Gate: pre-zq3.**
- Files: new `internal/emergency/retain/`. Read-only use of
  `internal/retention`; if an executor hook is needed, add it in a separate
  file there without changing existing behaviour.
- Verify: `go test ./internal/emergency/retain -run E04`; failed or partial
  archive verification never trims; byte accounting checked at the boundary
  (stop_at−1, stop_at, reserve).

#### Track E: joint placement and fourth node (nr3)

**EM18 — Spec: joint node and replica-set admission section in Takeover.md** (nr3)
- The short section the nr3 goal requires: admit a node into S with no serving
  rights; move one replica of a volume to it by copying a consistent closure
  checkpoint plus journal suffix; verify readiness; activate a fenced new
  configuration; crash during catch-up or the switch leaves the old
  configuration safe; no automatic rebalancing; etcd voter count unchanged
  (Cluster-and-ownership l.9–23).
- Must resolve G2 (what "old and new group majorities" in Takeover l.3467 means
  under all-origin protection) and G3 (one volume vs every closure member,
  Takeover l.1041). Preserve outside-origin obligations (Cluster-and-ownership
  l.20–21) and keep preferred-owner placement D9/D10 separate
  (Preferred-owner.md l.117–119).
- Define sims M01 and F05 (with the fourth node) in `docs/spec/Simulation.md`.
- Deps: none. **Gate: pre-zq3.**
- Files: `docs/spec/Takeover.md` (new section after "Replacement B
  membership", l.1035), `docs/spec/Simulation.md`, one line in
  `docs/Cluster-and-ownership.md` l.20.
- Verify: doc review; each crash point of the move has a stated safe outcome.

**EM19 — TLA: placement transition with a fourth node** (nr3)
- Extend `AllOrigin.tla` (preferred, like RC06) or add `Placement.tla`: four
  nodes, S ⊋ R, admission of D, catch-up, readiness, fenced switch, crash at
  catch-up and at switch, F05 races (promotion vs partner replacement vs
  fourth-node admission serialize on the closure reservation).
- Negatives: two arbitrary nodes form a pair; empty D counted as a recovered
  replica; activation before D durably holds the cut; outside-origin obligation
  dropped.
- Deps: EM18. **Gate: pre-zq3.**
- Files: `spec/tla/AllOrigin*.cfg` (new ones) or `spec/tla/Placement*`,
  `spec/tla/AllOrigin-results.md` or a new results file, README section.
- Verify: TLC runs with receipts; the existing AllOrigin configs still pass.

**EM20 — Normal3 placement transition record and policy format 2** (nr3)
- A versioned record or transition-manifest profile for the joint placement
  transition (do not cast an existing closed 3.0 kind, Normal-format
  l.204–208), and graph rules. A cluster/policy representation that admits a
  fourth node as `pending` → `admitted` in S without serving rights, and R per
  volume that need not be the fixed Primary/Sync/Async triple
  (`registry.go:241`, Coordination.md l.63–64). The v1 config and policy
  format 1 load paths stay byte-identical.
- Deps: EM18. **Gate: pre-zq3.**
- Files: new `internal/journal/record/normal_placement*.go`, new
  `internal/cluster/config_v2.go`, new `internal/coord/policy_v2.go` (plus
  canonical JSON tests). No edit to existing `normal_types.go` kinds beyond
  registering the new kind number.
- Verify: goldens; v1/format-1 fixtures unchanged; negatives (duplicate node,
  R with a pending node, S without R members, more than 4096).

**EM21 — Placement move controller and sims M01 and F05** (nr3)
- A controller that reuses `recovery/transition` (step store, materialize,
  install) with the new placement profile, `delivery.Sender` and the receiver's
  staging for catch-up, readiness checking, and fenced activation. Races
  serialize on the RC10 closure reservation.
- Sims M01 (add D, move one replica, crash during catch-up and during the
  switch) and F05 (race proposals, partner replacement, workload relocation and
  admission) in the simtest world with a fourth simulated node.
- Deps: EM19, EM20. **Gate: pre-zq3.**
- Files: new `internal/recovery/placement/`; new trace file
  `internal/replication/simtest/trace_placement_test.go` (+ a helper file).
- Verify: `go test ./internal/recovery/placement ./internal/replication/simtest
  -run 'M01|F05'`; the oracle never sees two valid configurations or an
  unauthorized pair.

#### Track F: security (pr3)

**EM22 — SEC coverage map and bounded security events** (pr3)
- Add a coverage table to `docs/Security.md` after the SEC table (l.106–119):
  for each SEC id the existing test(s) that cover a part, the new sim/local test
  to add (EM13, EM15, EM23, EM24), and the part that needs the real f3s topology
  (SEC01/SEC03/SEC10 WireGuard and routing, SEC09 ZFS keys).
- A bounded security-event type and sink: typed reason, peer, cluster, volume,
  never file contents or credentials (Security.md l.62); rate-limited; plus
  an optional nil-default event hook in `transport.Config` and in the authz
  rejection path.
- Deps: none. **Gate: pre-zq3** (nil default keeps behaviour).
- Files: `docs/Security.md`, new `internal/secevent/`, small edits in
  `internal/transport/endpoint.go` and `internal/replication/authz/authz.go`
  (hook call only).
- Verify: unit tests that an event never contains payload bytes (fuzz with
  marker payloads); rate limit; existing transport/authz tests unchanged.

**EM23 — Transport and registry hardening tests (SEC01–04, SEC07, SEC10)** (pr3)
- In the sim network and local loopback: dual-family per-node address mapping
  (IPv4 + IPv6 for one node, the observed address must match that node),
  alternate IPv6 path, duplicate UUID across nodes, registry rollback replay
  (`InstallRegistry` refuses an older revision), claimed UUID/cluster/role/epoch
  mismatch, revoke and credential rotation with in-flight work then resume with
  deduplication through authz, unauthenticated connection flood fairness,
  malformed and oversized frame fuzz, stalled bulk not starving control. Fix
  what fails, in the same task.
- Deps: EM22 (same transport files). **Gate: pre-zq3.**
- Files: new `internal/transport/security_test.go`,
  `internal/cluster/security_test.go`, `internal/replication/authz/sec_test.go`;
  fixes in `transport`/`cluster` if a test fails.
- Verify: those tests plus `go test -race ./internal/transport/...`; the
  coverage table from EM22 updated.

**EM24 — Admin privilege levels and emergency admin codecs** (pr3, lr3/mr3 UX)
- Resolve G8: Administration.md admits only the daemon UID and denies recovery
  for everyone (l.41–48); Emergency.md wants a status privilege and a separate
  recovery-administrator privilege (l.155–158). Write the decision into
  Administration.md, add a policy type (allowed principals per level), and keep
  recovery dispatch disabled in `server.go`.
- `hfsctl emergency` request, plan, approval and audit codecs (status,
  preview activate/admit/exit, apply, resume; Emergency.md l.160–167) that map
  to the EM04 Plan/Approval objects, on the model of `admin/loss_codec.go`.
  Audit binds the approver identity, action, plan digest and window
  (l.180–184).
- Deps: EM04. **Gate: pre-zq3** (codecs and policy types only; no server
  dispatch change).
- Files: new `internal/admin/emergency_codec.go`, `internal/admin/policy.go`,
  tests; `docs/spec/Administration.md`.
- Verify: strict JSON negatives (duplicate/unknown/null/trailing); the policy
  cannot widen access beyond its listed principals; replayed approval refused;
  existing admin server tests unchanged.

#### Post-zq3 stubs (not split further here)

| ID | Covers | Content |
|---|---|---|
| EW1 | lr3, mr3 | Wire EM12–EM17 and EM24: fsservice local-only mutation path, normalnode boot gate, daemoncli `hfsctl emergency`, admin recovery dispatch, host broker registry installation and the `lv3` verifier. Lab E01–E04 under `sr3` and concrete approval for each disruptive window. |
| EW2 | rr3 | Replace the hard-coded 1.0 greeting with EM08 negotiation in the live Endpoint; daemon startup runs the EM09 inventory and refuses unsupported state. M03 rolling upgrade in the lab. |
| EW3 | nr3 | Wire EM21 into normalnode and the coordination controller. M01/F05 lab profiles stay unexecuted while no fourth node fixture exists (reconciliation l.63). |
| EW4 | pr3 | Daemon event sink, admin recovery level enablement, and f3s-topology tests SEC01, SEC03, SEC09, SEC10 (WireGuard AllowedIPs, routing, ZFS keys). |

### 2.3 Gate summary

| Gate | Tasks |
|---|---|
| Pre-zq3, spec/TLA only | EM01, EM07, EM10, EM18, EM19 |
| Pre-zq3, Go codecs/machines/sims | EM02–EM06, EM08, EM09, EM11–EM17, EM20–EM24 |
| Post-zq3 | EW1–EW4 |

All 24 EM tasks are pre-zq3.

---

## 3. Order for parallel work

The long poles are **EM01 → EM03 → EM05 → EM12/EM14 → EM16** (emergency
representation feeding activation and exit) and **EM18 → EM19 → EM21**
(placement spec, model, controller). Start both on day one.

| Wave | Run together | Notes |
|---|---|---|
| 1 | EM01, EM02, EM07, EM10, EM18, EM22 | Six roots; no shared files. EM01 is the critical path. EM02 needs no EM01 decision. |
| 2 | EM03 (after EM01+EM02), EM08 (after EM07+EM02), EM19 and EM20 (after EM18), EM23 (after EM22) | EM19 and EM20 touch different trees (TLA vs Go). |
| 3 | EM04, EM05 (both after EM03), EM09 (after EM08) | EM04 and EM05 are different files in the same package. Agree on file prefixes (`control_*`, `frame*`/`kinds_*`). |
| 4 | EM06 (after EM04), EM11 (after EM04), EM24 (after EM04), EM21 (after EM19+EM20) | |
| 5 | EM12 (after EM11+EM05+EM10), EM13 (after EM11), EM17 (after EM06+EM11) | |
| 6 | EM14 (after EM13+EM05), EM15 (after EM13) | |
| 7 | EM16 (after EM15+EM14+EM06) | Last pre-zq3 task on the emergency side. |

The peak is six workers in wave 1 and four or five in later waves. Tracks B
(versioning), E (placement) and F (security) are fully independent of the
emergency track and of each other, so they absorb idle workers while EM01 is
reviewed.

Collision notes:
- `internal/journal/emergency/` is shared by EM02–EM06; keep each task to its
  listed file prefixes. EM04 and EM05 run in parallel only on that condition.
- `internal/transport/endpoint.go` is touched by EM22 only; EM23 waits for it.
  EM08 adds a new file and does not edit `endpoint.go`.
- `docs/spec/Simulation.md` gets new sections from EM07, EM12, EM18; each adds
  its own section at the end, so merges are trivial.
- `docs/spec/Takeover.md` is touched only by EM18.
- Per AGENTS.md, every merged task updates the README Current status in the
  same change.

---

## 4. Spec gaps that block implementation

| # | Gap | Where | Blocks | Proposed owner |
|---|---|---|---|---|
| G1 | **E2 is defined over v1 normal, not normal3.** `RecordRef` encodings are only v1/v2, `AuthorityRef` tag 1 is `NormalAuthorityV1`, `History` uses v1 `Position`, journal 2.0 inherits the v1 header/bodies through T, `CheckpointAcceptance` tag 1 is a v1 acceptance. Normal3 has its own namespace and says rw3 owns composition. No document defines a normal3 ref, authority tag or cut inside E2. | Emergency-format.md l.12–18, 61, 65, 121–183, 339, 611–616; Normal-format.md l.9–15, 204–208; reconciliation l.47 | EM03–EM06, EM16 | EM01 |
| G2 | **What normal looks like after exit.** E2 says normal-mode v2 kinds 3/36/48–51 keep "the full normal protection/majority predicate" and exit installs a v1-style normal authority vector (`MODE_INSTALL`). Emergency.md (gz3) says exit restores the all-origin contract (remote W+A, owner A+B), which Cluster-and-ownership says is not a placement majority. | Emergency-format.md l.174–183, 196, 771–783; Emergency.md l.57–61, 390–398; Cluster-and-ownership.md l.13 | EM05, EM16 | EM01 |
| G3 | **One owner stream vs all-origin streams.** E2 assumes "all nonstructural frames in one owner stream". Normal3 uses per-origin `OriginSource` streams. The survivor as the only origin is probably fine, but import of pre-emergency outside-origin streams (W's unique COMMIT, Emergency.md l.25–41) needs a stated representation. | Emergency-format.md l.125–127; Normal-format.md l.209–215; Emergency.md l.23–41 | EM05, EM12 | EM01 |
| G4 | **Emergency-side `loss_hold` check has no representation.** Takeover leaves it open for qw3/rw3: emergency preview/apply must refuse while `loss_hold` names a member closure. The Plan (kind 2) has no field binding the observed coordination policy revision or `loss_hold`, so the refusal cannot be plan-bound, and until it exists one loss step can overlap an emergency intent. | Takeover.md l.1515–1524; Emergency-format.md l.396 | EM04, EM11 | EM01 |
| G5 | **Two emergency authorities.** Coordination stores an emergency `Policy` in etcd (mode, generation, serving node, recovery peers); Emergency.md makes the host-side registry the authority and says all nodes check local emergency state before consulting coordination. Which one a node trusts when they disagree, and whether the etcd policy is only a mirror written after the registry CAS, is not stated. | Coordination.md l.61–86; Emergency.md l.100–110, 424–430 | EM11, EM13 | EM11 decides and records it in Emergency.md; owner may override |
| G6 | **Emergency TLA model predates all-origin.** `Emergency.tla` has one Owner and "one normal writer/owner"; the gz3 composition (outside origin W, issued-grant frontier, W+A exit) is unmodelled. | spec/tla/README.md l.970–994; Emergency.md l.21–72 | EM12 (model before implementation) | EM10 |
| G7 | **Three handshakes, no rule for choosing.** The live greeting is 1.0; normal3 needs runtime HELLO with `HFSNCAP` features 3 on tag 22; E2 defines its own `HFSWIRE2` Hello. Whether one Endpoint negotiates among them, or E2 recovery uses separate sessions or listeners, is not specified. rr3 asks for "per-connection negotiated capability/readiness". | `transport/handshake.go:46–58`; Normal-format.md l.317–327; Transport.md l.179+; Emergency-format.md l.798–803; rr3 annotation 20261031 | EM08, EW2 | EM07 |
| G8 | **Recovery-administrator identity.** Administration admits only the daemon's effective UID and denies recovery to every UID; Emergency and Security require a separate recovery-administrator privilege with OS peer credentials, and Approval (kind 5) binds `approver`, `uid` and `connection`. Which OS identity that is (second UID, group, separate socket) is not decided. | Administration.md l.41–48; Emergency.md l.155–158; Security.md l.73; Emergency-format.md l.399 | EM24, EW1 | EM24 |
| G9 | **"Old and new group majorities" under all-origin.** The v1 appendix requires a joint transition with old and new group majorities. The all-origin contract says protection is origin-durable plus one distinct memory recipient, not a placement majority. The joint rule must say what "majority" means for R, S and the issued-grant frontier. | Takeover.md l.3465–3470; Cluster-and-ownership.md l.13–21 | EM18–EM21 | EM18 |
| G10 | **One volume vs the whole closure.** nr3 says "move one replica of a volume"; Takeover says a new node must be in R "for every closure member" before it can be A' or B', and exit requires one pair throughout each closure. A single-volume move inside a multi-volume closure is undefined. | nr3 goal; Takeover.md l.1039–1043; Emergency.md l.357–358 | EM18, EM20 | EM18 |
| G11 | **v1 placement shape.** Static config v1 and policy format 1 fix placement to Primary/Sync/Async on three admitted nodes, while normal3 authority already allows R and S up to 4096. A fourth-node move needs a new config/policy version; the spec does not say which surface (static config, coord policy, normal3 authority) is authoritative for R during the move. | `cluster/registry.go:241`; Coordination.md l.63–64; `normal_types.go:33–51` | EM20 | EM18 |
| G12 | **No `lv3` verifier in the repository.** Kind 8 LaunchEvidence requires the pinned strict artifact codec/verifier from `lv3`; an unknown verifier blocks use. The spec does not say whether sims may use a test-double verifier. This plan assumes yes for sims, with production refusing, as RC08 did for fence evidence. | Emergency-format.md l.411–416; Takeover.md l.3259 | EM12 | Confirm in EM01 |

None of these blocks waves 1–2 (EM01, EM02, EM07, EM10, EM18, EM22, then
EM08, EM19, EM20, EM23). G1–G4 and G12 are settled by EM01, G6 by EM10, G7 by
EM07, G9–G11 by EM18, G8 by EM24 and G5 by EM11.

# Placement transition with a fourth node (EM19, `nr3`)

> **What:** The placement-transition model with a fourth node (EM19) and its
> recorded runs. **When:** When citing or rerunning the placement checks.
> **Sections:** Model; Negative configurations; Witnesses; Recorded
> verification (2026-12-13, unpinned TLC: development evidence); Limits and
> modelling decisions. This summary is not normative; the text below decides.

Task `p05` (EM19 of the emergency/membership split), 2026-12-13, pre-zq3,
model only. `Placement.tla` checks the
[joint node and replica-set admission section](../../docs/spec/Takeover.md#joint-node-and-replica-set-admission-nr3)
of Takeover.md (EM18) and the oracle of the
[M01 and F05 scenarios](../../docs/spec/Simulation.md#placement-scenarios-m01-and-f05-em18).
It is a separate module. `AllOrigin.tla` and its configurations are
unchanged (module SHA-256 `45605f96…` as in the RC06 record), so the
slot-level all-origin protocol stays in that model, and this one abstracts a
published slot to "origin durable plus its memory holder's RAM". The
controller, the EM20 record and the EM21 sims remain **unimplemented**.

## Model

Four nodes: A (sequencer), B (owner partner), C (in R, also a writing origin)
and D, the fourth node. Initially S = R(V) = {A, B, C}. D is `pending` in modes
`admit` and `race`, and already admitted (in S, not in R) in the other modes.
Mode `two` adds volume V2 to the closure with R(V2) = {A, B, C}. Slots exist
only for V1, the moved volume.

| Takeover.md rule | Model action or guard |
| --- | --- |
| Admission into S with no serving rights; D pending holds nothing | `AdmitReserve`, `Quiesce`, `Advance` (I8, I3 at A, B, D), `I4` adds D to S and binds D's stream; `Write` needs `o \in act.S` |
| Plan preconditions: D in S, X in R(v), X not A or B, D not in R(v), \|R\| kept | `PlaceReserve` |
| One live attempt per closure; plans refused, never merged | `Free` (`live = {}`), the RC10 reservation `maxE` |
| Catch-up into private staging; staging is no recovery source | `Stage`, `Sync`, `Source` (only origins, members of the activated R, B's RAM) |
| I6 point of no return, b = last published slot | `Quiesce` closes A's gate; only a `V1` reopens it |
| Readiness: D's current-incarnation durable receipt through b | `Ready`, `Holds`; a new D incarnation `Void`s readiness |
| Commit point I4: one etcd activation whose epoch exceeds the old | `I4`, `acts` |
| Fenced switch: X's replica role ends at I4, bytes kept until release | `Deliver` accepts a receipt only from the activated R(V1) and stamps it with that epoch (`h.rcpt`), checked by `FenceSafety`; `Release` only with no live attempt and never X's own origin fragments |
| Crash path and `PARTNER` take priority: end before I6, supersede after | `CrashReserve`, `PartnerReserve` (`Supersede`: higher epoch, gate closed, own `V1`) |
| Re-install of a placement stuck after I6 | `ReinstallReserve` (R and S unchanged, A and B only) |
| Pair from the installed R of every member; no arbitrary pair | `PairPool = Eligible`; `Wait` when no eligible live pair exists |
| kz3 handoff refused while an attempt is live and to a node not in every R | `Handoff` (atomic, one per run) |

Faults: crash of A, B or D (C stays up), restart of D in a new incarnation,
and loss of D's disk before D is a replica (a new empty incarnation), bounded
by `Faults`.

**Invariants** (`Safety`):

- `SerialSafety`: at most one live attempt; one activation per epoch; the
  activated authority has the highest epoch.
- `PairSafety`: the pair is two distinct nodes in R of every member; |R| = 3;
  S never shrinks; R ⊆ S.
- `ReplicaSafety`: a node that joined R(V1) durably holds every slot through
  its activation boundary; an installed pair durably holds its cut.
- `ObligationSafety`: every published slot's origin stream stays bound in the
  activated manifest and the origin keeps its durable fragment.
- `AdmissionSafety`: while D is not in S it originated nothing and is in no R.
- `FenceSafety`: every accepted replica receipt came from a member of R(V1)
  of the activation it was accepted under (no receipt accepted under a
  configuration that does not name its sender: X after I4, D before I4).

The I6 gate rule is checked through its consequence (`ReplicaSafety`): the
`Quiesce` mutation shows a slot D never received. Other properties partly
restate the guards they protect: `PairSafety` against the pair guard
(`NegativePair`), `AdmissionSafety` against the `act.S` guard of `Write`,
and `FenceSafety` against `Deliver`'s guard. They are kept because each rule
is normative.

## Negative configurations

Each removes one gate and must violate `Safety` (exit 12).

| Suffix | Removed gate | Counterexample (BFS-shortest) |
| --- | --- | --- |
| `NegativePair` | Pair chosen from any reachable nodes | A crashes; the crash path installs `<<D, B>>` with D not in R (`PairSafety`, 4 states) |
| `NegativeEmptyD` | A new, empty D incarnation keeps the old readiness | D's disk is lost after readiness; I4 makes the empty D a replica (`ReplicaSafety`) |
| `NegativeUnsynced` | Readiness counts staged, unsynced bytes | I4 activates while D's cut is only in staging (`ReplicaSafety`) |
| `NegativeDropOrigin` | The new manifest binds only origins in every new R | C leaves R(V1) and its stream is dropped while C still writes (`ObligationSafety`) |
| `NegativeRace` | A second plan reserves beside the live one | Plans for V1 and V2 both reserve (`SerialSafety`) |
| `NegativeQuiesce` | I6 does not close A's gate | A slot published after b is missing on D at I4 (`ReplicaSafety`) |
| `NegativeFence` | Replica receipts accepted from any node | D's receipt is accepted while D is not in R(V1) (`FenceSafety`, 3 states) |
| `NegativeFenceX` | The moved X keeps its replica role after I4 | After the C→D move activates, C's receipt is accepted under the new epoch (`FenceSafety`) |

## Witnesses

Each must violate only `WitnessAbsent` (exit 12), after `Safety` holds.

| Suffix | Reached state |
| --- | --- |
| `WitnessAdmit` | D admitted and committed a remote write (M01.1) |
| `WitnessMove` | R(V1) = {A, B, D}, D joined with a non-empty cut, and C committed a later remote write (M01.2) |
| `WitnessCatchup` | D crashed during catch-up and the move still completed |
| `WitnessVoid` | D restarted after readiness; readiness was voided and re-verified, the move completed |
| `WitnessSwitch` | A crashed after I8/I3, before I4; the crash path activated from the old R |
| `WitnessAfter` | A crashed after I4, before V1; the crash path installed {B, D} |
| `WitnessReinstall` | D lost after I6; the re-install reopened grants with R and the pair unchanged |
| `WitnessPartnerEnd` | B lost during catch-up; `PARTNER` ended the placement and installed B' = C (F05.1) |
| `WitnessPartnerSup` | B lost after I6; `PARTNER` superseded the placement and installed B' = C (F05.1 variant) |
| `WitnessFull` | From a pending D: admission, then the move (`race` mode) |
| `WitnessEligible` | Two moves make D eligible; a kz3 handoff to D (M01.4) |
| `WitnessWait` | A and B down, C and D up: the crash attempt waits (F05.6) |

## Recorded verification (2026-12-13, unpinned TLC: development evidence)

The pinned 1.8.0 jar could not be fetched: the upstream `v1.8.0` asset URL
serves a rolling build (`TLC2 Version 2026.12.12.194819`, SHA-256
`60f4f0a3d591b159868005c3a00c76859b4cd709a8a7817a414b6e9380f0875f`), as recorded
for EM10. Every receipt has `pinned: false`. Runner:
`python3 spec/tla/check_placement.py --unpinned-jar <jar> --group all --seconds 1800`,
one worker, one active processor, 1 GiB heap, no state or depth cutoff.
Module SHA-256 `d6b23cd184a6f0adb9711199aa2e8fa5995fc804935863b2b63c7a867f560790`.
Evidence set: `.cache/tla/Placement-m688xp3_` (round 1; the first run was `Placement-bp31cgc0`) (cloud container, not kept in git).
A re-run under the pinned jar is still owed.

| Profile | Generated | Distinct | Depth | Exit | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: |
| PlacementAdmit | 434,704 | 85,446 | 21 | 0 | 8.39 |
| PlacementMove | 6,130,951 | 1,924,673 | 34 | 0 | 116.073 |
| PlacementPair | 256,502 | 105,743 | 30 | 0 | 6.629 |
| PlacementRace | 48,102,656 | 14,939,209 | 41 | 0 | 965.17 |
| PlacementTwo | 248,415 | 141,627 | 30 | 0 | 8.57 |
| PlacementNegativeDropOrigin | 126,428 | 41,653 | 9 | 12 | 3.642 |
| PlacementNegativeEmptyD | 272,197 | 81,580 | 11 | 12 | 5.608 |
| PlacementNegativeFence | 19 | 19 | 3 | 12 | 0.717 |
| PlacementNegativeFenceX | 120,563 | 39,245 | 9 | 12 | 3.279 |
| PlacementNegativePair | 266 | 164 | 4 | 12 | 0.821 |
| PlacementNegativeQuiesce | 75,621 | 29,004 | 8 | 12 | 3.119 |
| PlacementNegativeRace | 105 | 69 | 3 | 12 | 0.82 |
| PlacementNegativeUnsynced | 77,345 | 27,030 | 9 | 12 | 2.506 |
| PlacementWitnessAdmit | 24,297 | 7,698 | 8 | 12 | 2.047 |
| PlacementWitnessAfter | 394,613 | 115,260 | 11 | 12 | 7.094 |
| PlacementWitnessCatchup | 377,014 | 109,409 | 11 | 12 | 6.926 |
| PlacementWitnessEligible | 78,475 | 40,931 | 16 | 12 | 3.575 |
| PlacementWitnessFull | 939,851 | 323,417 | 15 | 12 | 17.908 |
| PlacementWitnessMove | 223,362 | 68,129 | 10 | 12 | 5.011 |
| PlacementWitnessPartnerEnd | 8,348 | 3,945 | 6 | 12 | 1.485 |
| PlacementWitnessPartnerSup | 23,780 | 9,762 | 7 | 12 | 1.794 |
| PlacementWitnessReinstall | 60,337 | 21,889 | 8 | 12 | 2.462 |
| PlacementWitnessSwitch | 126,387 | 41,637 | 9 | 12 | 3.064 |
| PlacementWitnessVoid | 859,358 | 235,864 | 13 | 12 | 15.507 |
| PlacementWitnessWait | 866 | 439 | 5 | 12 | 1.001 |

Profile bounds (`Faults`, `MaxSlot`): `Admit`, `Move`, `Race` and their
witnesses and negatives 2, 2; `Pair` and its witness and negative 2, 1; `Two`,
`NegativeRace` and `WitnessEligible` 1, 1.

**Red first.** The first run of `PlacementRace` found a real `ReplicaSafety`
counterexample in the model: a kz3 `Handoff` installed B as partner without
B durably holding the cut (B held the owner slot only in RAM). The handoff
now materializes the cut on both successor members. A second issue was an
unbounded epoch from repeated handoffs (the run hit the wall cap); handoffs
are now bounded to one per run.

**Red first, review round 1.** The reviewer's mutant m8 (`Deliver` accepts
receipts from any node, so X keeps its replica role after I4) left
`PlacementMove` without error. With receipts recorded per epoch but before
`FenceSafety` existed, the same mutation (`PlacementNegativeFence`) ran to
the 300-second cap with no `Safety` violation (exit 143, 4,146,703 distinct
states). With `FenceSafety` it fails in 3 states, and `NegativeFenceX` (only
the moved X keeps its role) fails at C's receipt after the move's I4. The
receipt stamp roughly triples the positive graphs (Move 656,471 to
1,924,673; Race 2,587,576 to 14,939,209 distinct).

**AllOrigin regression.** `AllOrigin.tla` is unchanged. With the same
unpinned jar, `AllOriginHandoff`, `Reboot`, `RecoveryReplied`, `Append`,
`Transaction` and `Equivalent` completed with exactly the distinct counts of
the RC06 record (20,736; 39,780; 27,702; 36,414; 36,428; 69,984), and all 17
`AllOriginNegative*` configurations found their `Safety` violations again
(`NegativeFence` 5,841 and `NegativeStaleRead` 323 distinct, as recorded).
The larger AllOrigin graphs were not rerun.

## Limits and modelling decisions

Decided 2026-12-13 under the owner's delegation; the owner may override.

- Slots are atomic (origin durable plus memory RAM, then published). I7's
  outside-origin head-slot resolution is therefore implicit; AllOrigin's
  partner-replacement profile covers it.
- I4 is one atomic step. Its unknown outcome and the controller failpoint
  resume (query actual state) are not modelled separately: the attempt state
  is durable in the model.
- The re-install is offered only while D is down (D lost for good). The spec
  also lets an operator stop a healthy move after I6 the same way; that path
  differs only in D's liveness. The re-install's "only past I6" guard adds no
  states: a reviewer mutant allowing it before I6 gave the identical Move
  graph, because an early re-install collapses to states the crash and
  partner paths already reach.
- "Staging is no recovery source" (`Source`) is structural only. With
  `Source == TRUE` the Race graph is identical: the fault bound always leaves
  a live origin, replica or B-RAM source, and `PairInstall` copies the whole
  cut, so no reachable state has D's staging as the only copy.
- A superseder's adoption of A's quiesce gate ("only its own V1 reopens
  grants") is not checked: `PairInstall` fixes its cut atomically at install,
  so writes under an open gate are harmless in this abstraction. A reviewer
  mutant leaving the gate open in `Supersede` survives.
- The crash-path pair install is atomic (select, materialize, activate).
  AllOrigin models the slot-level survey and materialization.
- Former A or B never returns (RC15). C never crashes. D's disk is lost only
  before D is a replica and only when D holds no unique origin fragment.
- One closure, one moved replica per transition, at most one handoff. No
  replication-factor change, no removal from S, no emergency-mode move, no
  liveness and no byte format (EM20).

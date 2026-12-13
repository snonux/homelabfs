# Placement transition with a fourth node (EM19, `nr3`)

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
| Fenced switch: X's replica role ends at I4, bytes kept until release | `Deliver` only to the activated R(V1); `Release` only with no live attempt and never X's own origin fragments |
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

The I6 gate rule is checked through its consequence (`ReplicaSafety`): the
`Quiesce` mutation shows a slot D never received, not a restated guard.

## Negative configurations

Each removes one gate and must violate `Safety` (exit 12).

| Suffix | Removed gate | Counterexample (BFS-shortest) |
| --- | --- | --- |
| `NegativePair` | Pair chosen from any reachable nodes | A and B crash; the crash path installs {C, D} with D not in R (`PairSafety`) |
| `NegativeEmptyD` | A new, empty D incarnation keeps the old readiness | D's disk is lost after readiness; I4 makes the empty D a replica (`ReplicaSafety`) |
| `NegativeUnsynced` | Readiness counts staged, unsynced bytes | I4 activates while D's cut is only in staging (`ReplicaSafety`) |
| `NegativeDropOrigin` | The new manifest binds only origins in every new R | C leaves R(V1) and its stream is dropped while C still writes (`ObligationSafety`) |
| `NegativeRace` | A second plan reserves beside the live one | Plans for V1 and V2 both reserve (`SerialSafety`) |
| `NegativeQuiesce` | I6 does not close A's gate | A slot published after b is missing on D at I4 (`ReplicaSafety`) |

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
`python3 spec/tla/check_placement.py --unpinned-jar <jar> --group all --seconds 600`,
one worker, one active processor, 1 GiB heap, no state or depth cutoff.
Module SHA-256 `6444d5e7ebd351d47b500d83ea1ad59a52f5d2e33e87176681869b8808657042`.
Evidence set: `.cache/tla/Placement-bp31cgc0` (cloud container, not kept in git).
A re-run under the pinned jar is still owed.

| Profile | Generated | Distinct | Depth | Exit | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: |
| PlacementAdmit | 217,235 | 40,008 | 21 | 0 | 3.798 |
| PlacementMove | 2,561,052 | 656,471 | 32 | 0 | 41.788 |
| PlacementPair | 135,965 | 46,305 | 29 | 0 | 4.38 |
| PlacementRace | 9,561,732 | 2,587,576 | 39 | 0 | 167.055 |
| PlacementTwo | 100,080 | 45,326 | 29 | 0 | 4.46 |
| PlacementNegativeDropOrigin | 122,767 | 37,879 | 9 | 12 | 3.715 |
| PlacementNegativeEmptyD | 252,487 | 69,046 | 11 | 12 | 5.001 |
| PlacementNegativePair | 266 | 164 | 4 | 12 | 1.152 |
| PlacementNegativeQuiesce | 74,956 | 27,897 | 8 | 12 | 2.61 |
| PlacementNegativeRace | 105 | 69 | 3 | 12 | 0.82 |
| PlacementNegativeUnsynced | 75,886 | 25,271 | 9 | 12 | 2.866 |
| PlacementWitnessAdmit | 23,888 | 7,117 | 8 | 12 | 1.582 |
| PlacementWitnessAfter | 356,664 | 93,994 | 11 | 12 | 5.923 |
| PlacementWitnessCatchup | 339,853 | 88,839 | 11 | 12 | 5.877 |
| PlacementWitnessEligible | 48,468 | 21,670 | 16 | 12 | 2.745 |
| PlacementWitnessFull | 483,461 | 148,640 | 15 | 12 | 9.387 |
| PlacementWitnessMove | 210,034 | 58,789 | 10 | 12 | 4.327 |
| PlacementWitnessPartnerEnd | 8,348 | 3,928 | 6 | 12 | 1.182 |
| PlacementWitnessPartnerSup | 23,718 | 9,563 | 7 | 12 | 1.836 |
| PlacementWitnessReinstall | 59,672 | 20,782 | 8 | 12 | 2.046 |
| PlacementWitnessSwitch | 122,726 | 37,863 | 9 | 12 | 2.895 |
| PlacementWitnessVoid | 686,789 | 165,278 | 13 | 12 | 10.14 |
| PlacementWitnessWait | 866 | 439 | 5 | 12 | 0.767 |

Profile bounds (`Faults`, `MaxSlot`): `Admit`, `Move`, `Race` and their
witnesses and negatives 2, 2; `Pair` and its witness and negative 2, 1; `Two`,
`NegativeRace` and `WitnessEligible` 1, 1.

**Red first.** The first run of `PlacementRace` found a real `ReplicaSafety`
counterexample in the model: a kz3 `Handoff` installed B as partner without
B durably holding the cut (B held the owner slot only in RAM). The handoff
now materializes the cut on both successor members. A second issue was an
unbounded epoch from repeated handoffs (the run hit the wall cap); handoffs
are now bounded to one per run.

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
  also lets an operator stop a healthy move after I6 the same way. That path
  differs only in D's liveness, which no guard of the re-install reads.
- The crash-path pair install is atomic (select, materialize, activate).
  AllOrigin models the slot-level survey and materialization.
- Former A or B never returns (RC15). C never crashes. D's disk is lost only
  before D is a replica and only when D holds no unique origin fragment.
- One closure, one moved replica per transition, at most one handoff. No
  replication-factor change, no removal from S, no emergency-mode move, no
  liveness and no byte format (EM20).

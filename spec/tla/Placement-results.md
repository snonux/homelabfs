# Placement transition with a fourth node (EM19, `nr3`)

> **What:** The placement-transition model with a fourth node (EM19) and its
> recorded runs. **When:** When citing or rerunning the placement checks.
> **Sections:** Model; Negative configurations; Witnesses; Recorded
> verification (2026-12-27, unpinned TLC: development evidence); Limits and
> modelling decisions. This summary is not normative; the text below decides.

Task `p05` (EM19 of the emergency/membership split), 2026-12-13, pre-zq3,
model only. `Placement.tla` checks the
[joint node and replica-set admission section](../../docs/spec/Takeover.md#joint-node-and-replica-set-admission-nr3)
of Takeover.md (EM18) and the oracle of the
[M01 and F05 scenarios](../../docs/spec/Simulation.md#placement-scenarios-m01-and-f05-em18),
and since 2026-12-27 the rules of
[part 17 of Takeover](../../docs/spec/Takeover/17-moving-a-replica.md).
It is a separate module. `AllOrigin.tla` and its configurations are
unchanged (module SHA-256 `45605f96…` as in the RC06 record), so the
slot-level all-origin protocol stays in that model, and this one abstracts a
published slot to "origin durable plus its memory holder's RAM". The record
(EM20), an unwired controller and the simulations (EM21) exist since; no daemon
calls them.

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
| Catch-up into private staging; staging is no recovery source | `Stage`, `Sync`, `Source` (only origins, members of the activated R, the RAM of a living A or B) |
| I6: the INTENT is the point of no return, A stops new grants, b = last published slot | `AskI6`, `CloseGate`, `Quiesce` (the answer); only a `V1` reopens the gate |
| An attempt may end before the INTENT | `End`, which costs one of `Faults` |
| `PARTNER` and a re-install run their own I6 and take their own cut | `TakeGate`, `Cut` |
| The predecessor is the authority activated under the reservation (`D5`) | `Preds` |
| Readiness: D's current-incarnation durable receipt through b | `Ready`, `Holds`; a new D incarnation `Void`s readiness |
| Commit point I4: one etcd activation whose epoch exceeds the old | `I4`, `acts` |
| Fenced switch: X's replica role ends at I4, bytes kept until release | `Deliver` accepts a receipt only from the activated R(V1) and stamps it with that epoch (`h.rcpt`), checked by `FenceSafety`; `Release` only with no live attempt and never X's own origin fragments |
| Crash path and `PARTNER` take priority: end before I6, supersede after | `CrashReserve`, `PartnerReserve` (`Supersede`: higher epoch, own `V1`; the crash path shuts the gate at once) |
| Re-install of a move or an admission past the INTENT, D lost or well | `ReinstallReserve` (R and S unchanged, A and B only); with D well it costs one of `Faults` |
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
- `CutSafety`: no slot is published under an authority after the cut that its
  successor binds. True by construction for the crash path, where A is gone.
- `GateSafety`: while A's gate is shut there is a live attempt past the INTENT
  of its I6, or a superseder.

**Liveness** (`LiveMove`, `LiveAdmit`; one fault, one slot): `GateReopens`, a
shut gate opens again. It assumes only that the steps of the attempts, the
return of D, the crash path and `PARTNER` go on (`FairSpec`); not delivery to
a replica, and no person.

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
| `NegativeReopen` | A superseded attempt lifts the gate when it ends | B is lost after I6; `PARTNER` has its cut; the gate is lifted, C writes, and the slot is not in the cut (`CutSafety`, 9 states) |
| `NegativeEndAsked` | An attempt ends after its I6 was asked and before the answer | The gate is shut and no attempt is left (`GateSafety`, 5 states) |
| `NegativeLateGate` | A late I6 shuts the gate of whatever authority is installed | After `PARTNER` is done, the I6 of the superseded move arrives (`GateSafety`, 9 states) |
| `NegativeStale` | The crash path takes an authority that was read before the last I4 | D is admitted and writes; the crash path goes on from the authority without D (`ObligationSafety`) |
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
| `WitnessAgain` | A re-install with D well, then a fresh move that completes, D never restarted |
| `WitnessEnded` | An attempt ended before I6: gate open, authority unchanged, epoch used up |
| `WitnessPartnerEnd` | B lost during catch-up; `PARTNER` ended the placement and installed B' = C (F05.1) |
| `WitnessPartnerSup` | B lost after I6; `PARTNER` superseded the placement and installed B' = C (F05.1 variant) |
| `WitnessFull` | From a pending D: admission, then the move (`race` mode) |
| `WitnessEligible` | Two moves make D eligible; a kz3 handoff to D (M01.4) |
| `WitnessWait` | A and B down, C and D up: the crash attempt waits (F05.6) |

## Recorded verification (2026-12-27, unpinned TLC: development evidence)

The pinned 1.8.0 jar cannot be fetched: the upstream `v1.8.0` asset URL serves
a rolling build (this one has SHA-256
`660e7b331afbf57249801377f8352d12d953c838bf94e1dedd6b4c42bc6766c8`), as recorded for
EM10. Every receipt has `pinned: false`; a re-run under the pinned jar is still
owed. Runner: `python3 spec/tla/check_placement.py --unpinned-jar <jar> --seconds 6000`,
in two runs side by side on 4 CPUs: `PlacementRace` with `--workers 3`, all others
with one worker; 1 GiB heap, no state or depth cutoff. With several workers the
distinct count of a complete graph is the same, the depth can differ a little.
Module SHA-256 `3a21236a38cd5c60e0906e2b2f302c79da3de6ae5c131318ea7c520d1f093053`.
The receipts stay in the cloud container and are not in git. The runs of
2026-12-13, on the module of that day (`d6b23cd1…`, 25 profiles), are in this
file's history.

| Profile | Generated | Distinct | Depth | Exit | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: |
| PlacementAdmit | 1,172,227 | 383,697 | 32 | 0 | 20.478 |
| PlacementLiveAdmit | 6,574 | 3,605 | 22 | 0 | 2.427 |
| PlacementLiveMove | 25,426 | 13,227 | 27 | 0 | 4.083 |
| PlacementMove | 12,339,312 | 4,066,450 | 41 | 0 | 199.073 |
| PlacementPair | 436,618 | 194,770 | 38 | 0 | 10.002 |
| PlacementRace | 137,264,178 | 47,178,360 | 50 | 0 | 1098.04 |
| PlacementTwo | 421,349 | 232,188 | 37 | 0 | 12.321 |
| PlacementNegativeDropOrigin | 595,786 | 176,374 | 11 | 12 | 7.805 |
| PlacementNegativeEmptyD | 1,022,739 | 290,515 | 13 | 12 | 12.721 |
| PlacementNegativeEndAsked | 2,704 | 1,459 | 5 | 12 | 0.927 |
| PlacementNegativeFence | 19 | 19 | 3 | 12 | 0.82 |
| PlacementNegativeFenceX | 575,570 | 169,513 | 11 | 12 | 8.412 |
| PlacementNegativeLateGate | 170,938 | 57,202 | 9 | 12 | 3.844 |
| PlacementNegativePair | 273 | 171 | 4 | 12 | 0.871 |
| PlacementNegativeQuiesce | 189,129 | 64,408 | 9 | 12 | 3.693 |
| PlacementNegativeRace | 105 | 69 | 3 | 12 | 1.004 |
| PlacementNegativeReopen | 171,142 | 57,282 | 9 | 12 | 4.006 |
| PlacementNegativeStale | 247,154 | 72,655 | 13 | 12 | 5.006 |
| PlacementNegativeUnsynced | 405,927 | 124,400 | 11 | 12 | 6.368 |
| PlacementWitnessAdmit | 93,359 | 27,099 | 10 | 12 | 2.949 |
| PlacementWitnessAfter | 1,328,653 | 376,373 | 13 | 12 | 17.846 |
| PlacementWitnessAgain | 4,176,359 | 1,273,122 | 18 | 12 | 60.446 |
| PlacementWitnessCatchup | 1,287,402 | 363,216 | 13 | 12 | 17.472 |
| PlacementWitnessEligible | 170,216 | 84,711 | 20 | 12 | 5.779 |
| PlacementWitnessEnded | 91 | 70 | 3 | 12 | 0.718 |
| PlacementWitnessFull | 5,155,099 | 1,848,113 | 19 | 12 | 72.752 |
| PlacementWitnessMove | 898,871 | 255,960 | 12 | 12 | 13.468 |
| PlacementWitnessPartnerEnd | 28,948 | 11,789 | 7 | 12 | 2.024 |
| PlacementWitnessPartnerSup | 75,750 | 27,616 | 8 | 12 | 2.399 |
| PlacementWitnessReinstall | 78,306 | 28,630 | 8 | 12 | 2.764 |
| PlacementWitnessSwitch | 595,743 | 176,356 | 11 | 12 | 9.139 |
| PlacementWitnessVoid | 2,235,697 | 646,936 | 15 | 12 | 33.18 |
| PlacementWitnessWait | 958 | 490 | 5 | 12 | 1.289 |

Profile bounds (`Faults`, `MaxSlot`): `Admit`, `Move`, `Race` and their
witnesses and negatives 2, 2; `Pair` and its witness and negative 2, 1; `Two`,
`NegativeRace`, `WitnessEligible`, `LiveMove` and `LiveAdmit` 1, 1.

**Red first, 2026-12-27.** `GateReopens` failed with the `Source` that the
module had before: with W = B and B lost, `PARTNER` could never install, since `Source`
counted B's RAM and not that of the living A. It fails too for `endAsked`
without the invariant. Both were checked at the bounds of `LiveMove`.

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
- The re-install's "only past the INTENT" guard is not checked: an earlier one
  collapses to states that the crash and partner paths reach anyway.
- "Staging is no recovery source" (`Source`) is structural only. With
  `Source == TRUE` the Race graph was identical on the module of 2026-12-13
  (not repeated since): the fault bound always leaves
  a live origin, replica or B-RAM source, and `PairInstall` copies the whole
  cut, so no reachable state has D's staging as the only copy.
- That a superseder keeps the gate shut until its own I6 is not checked, and
  need not be: it takes its own cut there. What must hold is that nobody lifts
  the gate after that cut (`NegativeReopen`).
- A is always dead when the crash path runs, so its `D3` is not tested. A
  suspected A that lives, and a B that is away for a moment only, are outside
  the model. So are `D1` and `D2` as two steps, but for `NegativeStale`.
- Not checked, found by mutants of the review of 2026-12-27 that survive: grants
  that open at I4 instead of V1; B and D as required at I8 and I3; a handoff
  while an attempt is live, at these bounds.
- `End` and a re-install with D well each cost one of two faults, so a run with
  both has no crash left.
- The crash-path pair install is atomic (select, materialize, activate).
  AllOrigin models the slot-level survey and materialization.
- Former A or B never returns (RC15). C never crashes. D's disk is lost only
  before D is a replica and only when D holds no unique origin fragment.
- One closure, one moved replica per transition, at most one handoff. No
  replication-factor change, no removal from S, no emergency-mode move, no
  byte format (EM20), and no liveness but `GateReopens` (the comment at the top
  of the module still says "no liveness").

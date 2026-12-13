------------------------- MODULE EmergencyAllOrigin -------------------------
EXTENDS Integers, FiniteSets, TLC

(* EM10: all-origin entry into and exit from emergency mode (Emergency.md,
   section "All-origin normal-history composition", and the RC04 cross-flow
   loss_hold exclusion in Takeover.md). Emergency.tla keeps the singleton
   registry, fencing and recovery-only peer detail; this module checks only
   the all-origin composition that Emergency.tla's fixed Owner predates.

   A is the designated survivor and normal owner, B its failed owner-origin
   partner, W an outside admitted origin. Symbols are exact record bytes:
   "c0" common history, "c1" W's COMMIT (durable only on W, in A's RAM),
   "frontier" A's durable issued-grant frontier {g1, g2}; g1 was answered by
   c1, g2 is still pending on W. "e1" is emergency work, "r1" a post-exit
   remote W+A write, "o1" a post-exit owner-origin A write. *)

CONSTANTS Bug, Witness, MaxFaults
ASSUME MaxFaults \in 0..2
ASSUME Bug \in {"none", "unique", "frontier", "singlecopy", "hold",
                "remotememory", "recheck"}

Nodes == {"A", "B", "W"}
Others == {"B", "W"}
OldCommits == {"c0", "c1", "g2commit"}
G2Records == {"g2commit", "g2decline"}

VARIABLE s
vars == <<s>>

Init == s = [
  phase |-> "normal",            \* normal, planned, active, exiting, exited
  policy |-> "normal", rev |-> 0, hold |-> FALSE, loss |-> "none",
  plan |-> [made |-> FALSE, rev |-> -1, sawHold |-> FALSE],
  intent |-> FALSE,
  role |-> [n \in Nodes |-> "old"],
  fenced |-> {},
  disk |-> [n \in Nodes |-> CASE n = "A" -> {"c0", "frontier"}
                               [] n = "B" -> {"c0"}
                               [] OTHER   -> {"c0", "c1"}],
  ram |-> [n \in Nodes |-> IF n = "A" THEN {"c0", "c1"} ELSE {}],
  surveyed |-> {}, survey |-> [n \in Others |-> {}],
  wLost |-> FALSE, selected |-> {}, cut |-> {}, exitS |-> {},
  remote |-> 0, remoteProof |-> FALSE, owner |-> 0, ownerProof |-> FALSE,
  lossUnderIntent |-> FALSE, faults |-> 0]

(* ---- RC04 normal-mode loss on the coordination side ------------------- *)
(* L2 is a coordination CAS: it needs a normal policy, installs loss_hold and
   bumps the policy revision. Every later step rechecks the host-side
   emergency registry and halts when an intent exists. *)
LossL2 ==
  /\ s.loss = "none" /\ s.policy = "normal" /\ s.phase \in {"normal", "planned"}
  /\ s' = [s EXCEPT !.hold = TRUE, !.rev = @ + 1, !.loss = "held"]
(* lossUnderIntent is a history oracle: a post-L2 step ran while an intent
   existed. Bug "recheck" removes the loss-side recheck. *)
LossStep ==
  /\ s.loss = "held" /\ (~s.intent \/ Bug = "recheck")
  /\ s' = [s EXCEPT !.loss = "stepped", !.lossUnderIntent = @ \/ s.intent]
LossFinish ==
  /\ s.loss = "stepped" /\ (~s.intent \/ Bug = "recheck")
  /\ s' = [s EXCEPT !.hold = FALSE, !.rev = @ + 1, !.loss = "done",
                    !.lossUnderIntent = @ \/ s.intent]
LossHalt ==
  /\ s.loss \in {"held", "stepped"} /\ s.intent
  /\ s' = [s EXCEPT !.loss = "halted"]

(* ---- Emergency side of the exclusion (decided 2026-12-13) -------------- *)
(* Preview reads the coordination policy and binds its revision and
   loss_hold into the plan; it refuses while loss_hold names the closure.
   Host registry intent and coordination policy install have no joint CAS:
   install is a CAS against the plan's bound revision, again refusing hold. *)
Preview ==
  /\ s.phase = "normal" /\ s.policy = "normal"
  /\ (~s.plan.made \/ s.plan.rev # s.rev)
  /\ (~s.hold \/ Bug = "hold")
  /\ s' = [s EXCEPT !.plan = [made |-> TRUE, rev |-> s.rev, sawHold |-> s.hold]]
RegisterIntent ==
  /\ s.phase = "normal" /\ s.plan.made
  /\ s' = [s EXCEPT !.intent = TRUE, !.phase = "planned"]
InstallPolicy ==
  /\ s.phase = "planned" /\ s.policy = "normal" /\ s.rev = s.plan.rev
  /\ (~s.hold \/ Bug = "hold")
  /\ s' = [s EXCEPT !.policy = "emergency", !.rev = @ + 1]

(* ---- All-origin entry --------------------------------------------------- *)
(* While W still runs it can durably decide its pending grant g2. *)
WDecide(r) ==
  /\ s.phase \in {"normal", "planned"} /\ "W" \notin s.fenced
  /\ s.disk["W"] \cap G2Records = {}
  /\ s' = [s EXCEPT !.disk["W"] = @ \cup {r},
           !.ram["A"] = IF "A" \in s.fenced THEN @ ELSE @ \cup {r}]
(* Stopping an old domain (A's previous one included) loses its RAM. *)
Fence(n) ==
  /\ s.phase = "planned" /\ n \notin s.fenced
  /\ s' = [s EXCEPT !.fenced = @ \cup {n}, !.ram[n] = {}, !.role[n] = "stopped"]
LoseWDisk ==
  /\ s.phase \in {"normal", "planned"} /\ ~s.wLost /\ s.faults < MaxFaults
  /\ s' = [s EXCEPT !.wLost = TRUE, !.faults = @ + 1]
(* A survey reads a sealed (fenced) origin ledger. *)
Survey(n) ==
  /\ s.phase \in {"normal", "planned"} /\ n \notin s.surveyed
  /\ (n \in s.fenced \/ Bug = "frontier")
  /\ ~(n = "W" /\ s.wLost)
  /\ s' = [s EXCEPT !.surveyed = @ \cup {n}, !.survey[n] = s.disk[n]]
(* Positive exclusion plus an exact verified durable equivalent on A. *)
Inventoried(n) == n \in s.surveyed \/ (n \in s.fenced /\ s.disk[n] \subseteq s.disk["A"])
G2Resolution(sv) == IF "g2commit" \in sv THEN "g2commit"
                    ELSE IF "g2decline" \in sv THEN "g2decline" ELSE "g2absent"
Selection ==
  s.disk["A"] \cup s.survey["B"] \cup s.survey["W"]
  \cup {IF "W" \in s.surveyed THEN G2Resolution(s.survey["W"]) ELSE "g2absent"}
(* Activation: complete exclusion, complete inventory, resolved frontier,
   installed emergency policy without loss_hold; then materialize on A. *)
Activate ==
  /\ s.phase = "planned" /\ s.policy = "emergency" /\ ~s.hold
  /\ s.fenced = Nodes /\ Inventoried("B")
  /\ (Inventoried("W") \/ Bug = "unique")
  /\ s' = [s EXCEPT !.phase = "active", !.selected = Selection,
                    !.disk["A"] = Selection, !.role["A"] = "emergency"]
EmergencyWork ==
  /\ s.phase = "active" /\ "e1" \notin s.disk["A"]
  /\ s' = [s EXCEPT !.disk["A"] = @ \cup {"e1"}]
AdmitPeer ==
  /\ s.phase = "active" /\ s.role["B"] = "stopped"
  /\ s' = [s EXCEPT !.role["B"] = "recovery"]
(* The recovery-only peer copies the complete graph and pins. *)
CopyPeer ==
  /\ s.phase \in {"active", "exiting"} /\ s.role["B"] = "recovery"
  /\ ~(s.disk["A"] \subseteq s.disk["B"])
  /\ s' = [s EXCEPT !.disk["B"] = @ \cup s.disk["A"]]

(* ---- Exit ------------------------------------------------------------------- *)
BeginExit ==
  /\ s.phase = "active"
  /\ s' = [s EXCEPT !.phase = "exiting", !.cut = s.disk["A"]]
CommitExit ==
  /\ s.phase = "exiting" /\ "W" \in s.surveyed
  /\ \/ s.role["B"] = "recovery" /\ s.cut \subseteq s.disk["B"]
     \/ Bug = "singlecopy"
  /\ s' = [s EXCEPT !.phase = "exited", !.exitS = Nodes,
           !.role["A"] = "normal",
           !.role["B"] = IF s.cut \subseteq s.disk["B"] THEN "normal" ELSE @]
RelaunchW ==
  /\ s.phase = "exited" /\ "W" \in s.exitS /\ s.role["W"] = "stopped"
  /\ s' = [s EXCEPT !.role["W"] = "normal"]
CrashAfterExit(n) ==
  /\ s.phase = "exited" /\ n \in Others /\ s.role[n] = "normal"
  /\ s.faults < MaxFaults
  /\ s' = [s EXCEPT !.role[n] = "crashed", !.ram[n] = {}, !.faults = @ + 1]
(* Remote W+A: W durable plus A retained RAM. *)
RemoteDurable ==
  /\ s.phase = "exited" /\ s.role["W"] = "normal" /\ s.remote = 0
  /\ s' = [s EXCEPT !.disk["W"] = @ \cup {"r1"}, !.remote = 1]
RemoteMemory ==
  /\ s.remote = 1 /\ s.role["A"] = "normal"
  /\ s' = [s EXCEPT !.ram["A"] = @ \cup {"r1"}, !.remote = 2]
(* Bug "remotememory" completes without A's retained RAM copy. The proof is
   computed from state, as for the owner write. *)
RemoteDone ==
  /\ s.remote \in {1, 2} /\ "r1" \in s.disk["W"]
  /\ ("r1" \in s.ram["A"] \/ Bug = "remotememory")
  /\ s' = [s EXCEPT !.remote = 3,
           !.remoteProof = "r1" \in s.disk["W"] /\ "r1" \in s.ram["A"]
                           /\ s.role["A"] = "normal"]
(* Owner-origin A: A durable plus B RAM. *)
OwnerDurable ==
  /\ s.phase = "exited" /\ s.role["A"] = "normal" /\ s.owner = 0
  /\ s' = [s EXCEPT !.disk["A"] = @ \cup {"o1"}, !.owner = 1]
OwnerMemory ==
  /\ s.owner = 1 /\ s.role["B"] = "normal"
  /\ s' = [s EXCEPT !.ram["B"] = @ \cup {"o1"}, !.owner = 2]
OwnerDone ==
  /\ s.owner \in {1, 2} /\ "o1" \in s.disk["A"]
  /\ ("o1" \in s.ram["B"] \/ Bug = "singlecopy")
  /\ s' = [s EXCEPT !.owner = 3,
           !.ownerProof = "o1" \in s.ram["B"] /\ s.role["B"] = "normal"]

Next ==
  \/ LossL2 \/ LossStep \/ LossFinish \/ LossHalt
  \/ Preview \/ RegisterIntent \/ InstallPolicy
  \/ (\E r \in G2Records: WDecide(r))
  \/ (\E n \in Nodes: Fence(n))
  \/ (\E n \in Others: Survey(n) \/ CrashAfterExit(n))
  \/ LoseWDisk \/ Activate \/ EmergencyWork \/ AdmitPeer \/ CopyPeer
  \/ BeginExit \/ CommitExit \/ RelaunchW
  \/ RemoteDurable \/ RemoteMemory \/ RemoteDone
  \/ OwnerDurable \/ OwnerMemory \/ OwnerDone
Spec == Init /\ [][Next]_vars

(* ---- Invariants --------------------------------------------------------- *)
Serving == s.phase \in {"active", "exiting", "exited"}
(* Every durable old COMMIT of any admitted origin, W's unique one included,
   is in the survivor's materialized graph; A's RAM never counts. *)
EntrySafety == Serving =>
  /\ \A n \in Nodes: s.disk[n] \cap OldCommits \subseteq s.selected
  /\ s.selected \subseteq s.disk["A"]
  /\ "frontier" \in s.selected
(* Every issued grant is resolved by exact durable evidence: adopted COMMIT,
   durable DECLINE, or closed absence that is actually true. *)
FrontierSafety == Serving =>
  /\ "c1" \in s.selected
  /\ Cardinality(s.selected \cap {"g2commit", "g2decline", "g2absent"}) = 1
  /\ ("g2absent" \in s.selected => s.disk["W"] \cap G2Records = {})
  /\ ("g2decline" \in s.selected => "g2decline" \in s.disk["W"])
(* Cross-flow exclusion: no emergency policy or activation under loss_hold,
   every intent's plan observed no hold, and no loss step after L2 ran while
   an intent existed (RC04 check 2). *)
HoldSafety ==
  /\ ~(s.policy = "emergency" /\ s.hold)
  /\ (Serving => ~s.hold)
  /\ (s.intent => ~s.plan.sawHold)
  /\ ~s.lossUnderIntent
(* Serving requires every old domain, A's previous one included, fenced.
   Before exit only A serves, and only in emergency mode. *)
AdmissionSafety ==
 /\ (Serving => s.fenced = Nodes)
 /\ s.phase # "exited" =>
  /\ \A n \in Nodes: s.role[n] # "normal"
  /\ \A n \in Others: s.role[n] # "emergency"
  /\ s.remote = 0 /\ s.owner = 0
(* Exit installs normal only with the whole final graph on A and distinct B
   and an explicit restored S; post-exit completions meet all-origin gates. *)
ExitSafety == s.phase = "exited" =>
  /\ s.cut \subseteq s.disk["A"] /\ s.cut \subseteq s.disk["B"]
  /\ s.exitS = Nodes
  /\ (s.remote = 3 => s.remoteProof)
  /\ (s.owner = 3 => s.ownerProof)
Safety == EntrySafety /\ FrontierSafety /\ HoldSafety /\ AdmissionSafety /\ ExitSafety

WitnessReached == CASE
  Witness = "entry" -> s.phase = "active" /\ {"c1", "g2commit"} \subseteq s.disk["A"]
     /\ s.ram["A"] = {}
  [] Witness = "absence" -> s.phase = "active" /\ "g2absent" \in s.disk["A"]
  [] Witness = "exit" -> s.phase = "exited" /\ s.remote = 3 /\ s.owner = 3
     /\ "e1" \in s.disk["B"] /\ "c1" \in s.disk["B"]
  [] Witness = "remote" -> s.phase = "exited" /\ s.role["B"] = "crashed"
     /\ s.remote = 3 /\ s.owner = 1
  [] Witness = "blocked" -> s.wLost /\ "W" \notin s.surveyed /\ s.fenced = Nodes
     /\ s.policy = "emergency" /\ s.phase = "planned"
  [] Witness = "race" -> s.intent /\ s.loss = "halted" /\ s.hold
     /\ s.policy = "normal"
  [] OTHER -> FALSE
WitnessAbsent == ~WitnessReached
=============================================================================

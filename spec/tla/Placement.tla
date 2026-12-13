----------------------------- MODULE Placement -----------------------------
(* EM19 (nr3): bounded model of the joint node and replica-set admission     *)
(* section of docs/spec/Takeover.md ("Joint node and replica-set admission   *)
(* (nr3)").  Four nodes, S strictly larger than R after admission, admission *)
(* of the fourth node D, a one-volume placement move X -> D with catch-up,   *)
(* readiness, the I6 point of no return and the I4 activation (the fenced    *)
(* switch), crashes during catch-up and at the switch, and the F05 races on  *)
(* the closure reservation (promotion, partner replacement, re-install,      *)
(* admission, a second plan and a kz3 handoff).  Safety and reachability     *)
(* only; no liveness, no byte format, no slot-level all-origin protocol      *)
(* (AllOrigin.tla owns that).                                                *)
EXTENDS Integers, FiniteSets, TLC

CONSTANTS Mode,      \* "admit" | "move" | "race" | "pair" | "two"
          Mutation,  \* "none" | "pair" | "emptyD" | "unsynced" | "dropOrigin" | "race" | "quiesce"
                     \* | "fence" | "fenceX"
          Witness,   \* "none" or a witness name, see WitnessAbsent
          Faults,    \* crash/loss budget
          MaxSlot    \* published slots of the moved volume V1

Nodes == {"A", "B", "C", "D"}
InitR == {"A", "B", "C"}
Vols == IF Mode = "two" THEN {"V1", "V2"} ELSE {"V1"}
Slots == 1..MaxSlot
Pending == Mode \in {"admit", "race"}   \* D starts pending (not in S)

VARIABLES act,     \* the activated authority (etcd activations/<volume>)
          acts,    \* every activation ever made: one per epoch
          maxE,    \* highest reserved epoch (RC10 closure reservation)
          live,    \* live controller attempts of the closure
          quiesced,\* A's grant gate
          alive, inc, disk, stage, ram,
          pub, orig, joined, faults, h
vars == <<act, acts, maxE, live, quiesced, alive, inc, disk, stage, ram,
          pub, orig, joined, faults, h>>

Pub == 1..pub
A == act.pair[1]
B == act.pair[2]
\* Pair eligibility: in the installed R of every closure member.
Eligible == {n \in Nodes : \A v \in Vols : n \in act.R[v]}
PairPool == IF Mutation = "pair" THEN Nodes ELSE Eligible

InitAct == [epoch |-> 1, S |-> IF Pending THEN InitR ELSE Nodes,
            R |-> [v \in Vols |-> InitR], pair |-> <<"A", "B">>,
            bound |-> IF Pending THEN InitR ELSE Nodes, b |-> 0]

Init ==
 /\ act = InitAct
 /\ acts = {InitAct}
 /\ maxE = 1
 /\ live = {}
 /\ quiesced = FALSE
 /\ alive = [n \in Nodes |-> TRUE]
 /\ inc = [n \in Nodes |-> 0]
 /\ disk = [n \in Nodes |-> {}]
 /\ stage = [n \in Nodes |-> {}]
 /\ ram = [n \in Nodes |-> {}]
 /\ pub = 0
 /\ orig = [i \in Slots |-> "none"]
 /\ joined = [n \in Nodes |-> -1]     \* V1 boundary when n joined R(V1)
 /\ faults = 0
 /\ h = [catchupCrash |-> FALSE, switchCrash |-> FALSE, afterSwitch |-> FALSE,
         partnerEnd |-> FALSE, partnerSup |-> FALSE, reinstalled |-> FALSE,
         moved |-> 0, voided |-> FALSE, waited |-> FALSE, handoff |-> FALSE,
         rcpt |-> [n \in Nodes |-> 0]]   \* epoch of n's last accepted replica receipt

Activate(cfg) ==
 /\ act' = cfg
 /\ acts' = acts \cup {cfg}

Fresh(kind, v, x) == [kind |-> kind, epoch |-> maxE + 1, v |-> v, x |-> x,
                      phase |-> IF kind = "place" THEN "catchup" ELSE "reserved",
                      b |-> 0, ready |-> -1]

PastI6(a) == a.kind \in {"place", "admit"} /\ a.phase \notin {"catchup", "reserved"}

(* ---------------------------- workload --------------------------------- *)
\* One published slot of V1: origin durable plus its memory holder's RAM
\* (remote: origin + A, owner-origin: A + B).  Grants follow the activated
\* authority only and stop while A's gate is closed.
Write(o) ==
 LET m == IF o = A THEN B ELSE A
 IN /\ ~quiesced /\ pub < MaxSlot /\ o \in act.S /\ alive[o] /\ alive[m]
    /\ pub' = pub + 1
    /\ orig' = [orig EXCEPT ![pub + 1] = o]
    /\ disk' = [disk EXCEPT ![o] = @ \cup {pub + 1}]
    /\ ram' = [ram EXCEPT ![m] = @ \cup {pub + 1}]
    /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, inc, stage, joined, faults, h>>

\* Replica delivery: the sequencer accepts a replica receipt only from a
\* member of the activated R(V1), and stamps it with that activation's epoch.
\* After I4 the moved X is no longer in R, so its replica role is fenced by
\* authority mismatch.  The fence mutation accepts receipts from any node,
\* fenceX only from the moved X after I4.
Deliver(n) ==
 /\ n \in CASE Mutation = "fence" -> Nodes
          [] Mutation = "fenceX" -> act.R["V1"] \cup InitR   \* X keeps its old role
          [] OTHER -> act.R["V1"]
 /\ alive[n] /\ ~(Pub \subseteq disk[n])
 /\ disk' = [disk EXCEPT ![n] = @ \cup Pub]
 /\ h' = [h EXCEPT !.rcpt[n] = act.epoch]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, inc, stage, ram, pub, orig, joined, faults>>

\* Protected release of a former replica's V1 bytes: never before activation,
\* never its own origin fragments (X leaves R, not S).
Release(x) ==
 /\ x \notin act.R["V1"] /\ live = {}
 /\ \E i \in disk[x] : orig[i] # x
 /\ disk' = [disk EXCEPT ![x] = {i \in @ : orig[i] = x}]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, inc, stage, ram, pub, orig, joined, faults, h>>

(* ------------------------------ faults --------------------------------- *)
CatchingUp == \E a \in live : a.kind = "place" /\ a.phase = "catchup"
BetweenI8I4 == \E a \in live : a.kind = "place" /\ a.phase \in {"promised", "installed"}
ActivatedPlace == \E a \in live : a.kind = "place" /\ a.phase = "activated"

Crash(n) ==
 /\ faults < Faults /\ alive[n] /\ n # "C"
 /\ alive' = [alive EXCEPT ![n] = FALSE]
 /\ stage' = [stage EXCEPT ![n] = {}]
 /\ ram' = [ram EXCEPT ![n] = {}]
 /\ faults' = faults + 1
 /\ h' = [h EXCEPT !.catchupCrash = @ \/ (n = "D" /\ CatchingUp),
                   !.switchCrash = @ \/ (n = A /\ BetweenI8I4),
                   !.afterSwitch = @ \/ (n = A /\ ActivatedPlace)]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, inc, disk, pub, orig, joined>>

\* Only D restarts (a returning former A or B is the RC15 machine).
RestartD ==
 /\ ~alive["D"]
 /\ alive' = [alive EXCEPT !["D"] = TRUE]
 /\ inc' = [inc EXCEPT !["D"] = @ + 1]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, disk, stage, ram, pub, orig, joined, faults, h>>

\* D's disk is lost (or replaced) before D is a replica: a new, empty
\* incarnation.  D holds no unique origin fragment in this fault.
LoseD ==
 /\ faults < Faults /\ alive["D"] /\ "D" \notin act.R["V1"]
 /\ \A i \in Pub : orig[i] # "D"
 /\ disk' = [disk EXCEPT !["D"] = {}]
 /\ stage' = [stage EXCEPT !["D"] = {}]
 /\ inc' = [inc EXCEPT !["D"] = @ + 1]
 /\ faults' = faults + 1
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, ram, pub, orig, joined, h>>

(* ------------------------- operator plans ------------------------------ *)
\* Plans are refused while another attempt is live; the race mutation lets a
\* second plan reserve beside the live one.
Free == live = {} \/ Mutation = "race"

AdmitReserve ==
 /\ Free /\ "D" \notin act.S /\ alive["D"]
 /\ \A a \in live : a.kind # "admit"
 /\ live' = live \cup {Fresh("admit", "none", "none")}
 /\ maxE' = maxE + 1
 /\ UNCHANGED <<act, acts, quiesced, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

\* Placement plan: D in S, X in R(v), X not A or B, D not in R(v), |R| kept.
PlaceReserve(v, x) ==
 /\ Mode # "admit" /\ Free
 /\ "D" \in act.S /\ alive["D"]
 /\ x \in act.R[v] /\ x \notin {A, B} /\ "D" \notin act.R[v]
 /\ \A a \in live : a.v # v
 /\ live' = live \cup {Fresh("place", v, x)}
 /\ maxE' = maxE + 1
 /\ UNCHANGED <<act, acts, quiesced, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

(* ------------------------- placement profile --------------------------- *)
\* Catch-up: pinned checkpoint plus suffix into D's private staging (not
\* durable until synced); D's staging is never a recovery source.
Stage(a) ==
 /\ a \in live /\ a.kind = "place" /\ a.phase \in {"catchup", "quiesced"}
 /\ alive["D"] /\ alive[A] /\ Pub \ (disk["D"] \cup stage["D"]) # {}
 /\ stage' = [stage EXCEPT !["D"] = Pub \ disk["D"]]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, inc, disk, ram, pub, orig, joined, faults, h>>

Sync ==
 /\ alive["D"] /\ stage["D"] # {}
 /\ disk' = [disk EXCEPT !["D"] = @ \cup stage["D"]]
 /\ stage' = [stage EXCEPT !["D"] = {}]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, inc, ram, pub, orig, joined, faults, h>>

Replace(a, b) == live' = (live \ {a}) \cup {b}

\* I6: A quiesces grants of all origins; b is the last published slot (I7 is
\* implicit: slots publish atomically here).  Point of no return.
Quiesce(a) ==
 /\ a \in live /\ a.kind \in {"place", "admit"}
 /\ a.phase = IF a.kind = "place" THEN "catchup" ELSE "reserved"
 /\ alive[A]
 /\ Replace(a, [a EXCEPT !.phase = "quiesced", !.b = pub])
 /\ quiesced' = (Mutation # "quiesce" \/ a.kind = "admit")
 /\ UNCHANGED <<act, acts, maxE, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

Holds(n, b) == 1..b \subseteq (IF Mutation = "unsynced" THEN disk[n] \cup stage[n] ELSE disk[n])

Ready(a) ==
 /\ a \in live /\ a.kind = "place" /\ a.phase = "quiesced"
 /\ alive["D"] /\ Holds("D", a.b)
 /\ Replace(a, [a EXCEPT !.phase = "ready", !.ready = inc["D"]])
 /\ UNCHANGED <<act, acts, maxE, quiesced, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

StillReady(a) == Mutation = "emptyD" \/ a.ready = inc["D"]

\* A new D incarnation voids readiness until re-verified.
Void(a) ==
 /\ a \in live /\ a.kind = "place" /\ a.phase \in {"ready", "promised", "installed"}
 /\ ~StillReady(a)
 /\ Replace(a, [a EXCEPT !.phase = "quiesced", !.ready = -1])
 /\ h' = [h EXCEPT !.voided = TRUE]
 /\ UNCHANGED <<act, acts, maxE, quiesced, alive, inc, disk, stage, ram, pub, orig, joined, faults>>

\* I8 then I1-I3: A, B and D persist the promise, then install.
Advance(a) ==
 /\ a \in live /\ alive[A] /\ alive[B]
 /\ \/ /\ a.kind = "place" /\ a.phase \in {"ready", "promised"}
       /\ alive["D"] /\ StillReady(a)
    \/ a.kind = "admit" /\ a.phase \in {"quiesced", "promised"} /\ alive["D"]
    \/ a.kind = "reinstall" /\ a.phase = "reserved"
 /\ Replace(a, [a EXCEPT !.phase = CASE a.phase = "promised" -> "installed"
                                     [] a.phase = "reserved" -> "installed"
                                     [] OTHER -> "promised"])
 /\ UNCHANGED <<act, acts, maxE, quiesced, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

NewR(a) == [act.R EXCEPT ![a.v] = (@ \ {a.x}) \cup {"D"}]
Bound(a) == IF Mutation = "dropOrigin"
            THEN {n \in act.bound : \A v \in Vols : n \in NewR(a)[v]}
            ELSE act.bound

\* I4: the commit point, one etcd activation whose epoch exceeds the old one.
I4(a) ==
 /\ a \in live /\ a.phase = "installed" /\ a.epoch > act.epoch
 /\ a.kind = "place" => StillReady(a)
 /\ Activate(CASE a.kind = "place" ->
                    [act EXCEPT !.epoch = a.epoch, !.R = NewR(a), !.bound = Bound(a)]
               [] a.kind = "admit" ->
                    [act EXCEPT !.epoch = a.epoch, !.S = @ \cup {"D"}, !.bound = @ \cup {"D"}]
               [] OTHER -> [act EXCEPT !.epoch = a.epoch])
 /\ Replace(a, [a EXCEPT !.phase = "activated"])
 /\ joined' = IF a.kind = "place" /\ a.v = "V1"
              THEN [joined EXCEPT !["D"] = pub] ELSE joined
 /\ h' = [h EXCEPT !.moved = IF a.kind = "place" THEN @ + 1 ELSE @,
                   !.reinstalled = @ \/ a.kind = "reinstall"]
 /\ UNCHANGED <<maxE, quiesced, alive, inc, disk, stage, ram, pub, orig, faults>>

\* V1: A opens grants for the new manifest.  The only gate reopen.
V1(a) ==
 /\ a \in live /\ a.phase = "activated" /\ alive[A]
 /\ live' = live \ {a}
 /\ quiesced' = FALSE
 /\ UNCHANGED <<act, acts, maxE, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

(* ---------------- F05: crash path, partner, re-install ----------------- *)
\* Superseding attempts reserve above every live reservation; a live
\* placement/admit before I6 ends, from I6 on it is superseded.  Either way
\* the superseder closes or adopts A's gate and only its own V1 reopens it.
Supersede(kind) ==
 /\ live' = {Fresh(kind, "none", "none")}
 /\ maxE' = maxE + 1
 /\ quiesced' = TRUE

\* Recovery sources: an origin's own durable stream, a durable copy on a
\* member of the activated R(V1), or B's RAM tail.  D outside R is no source.
Source(i) == \E n \in Nodes :
   alive[n] /\ (\/ i \in disk[n] /\ (n = orig[i] \/ n \in act.R["V1"])
                \/ i \in ram[n] /\ n = B)

CrashReserve ==
 /\ ~alive[A] /\ \A a \in live : a.kind # "crash" \/ a.phase = "activated"
 /\ Supersede("crash")
 /\ UNCHANGED <<act, acts, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

PartnerReserve ==
 /\ alive[A] /\ ~alive[B] /\ \A a \in live : a.kind \notin {"crash", "partner"}
 /\ Supersede("partner")
 /\ h' = [h EXCEPT !.partnerEnd = @ \/ \E a \in live : a.kind = "place" /\ ~PastI6(a),
                   !.partnerSup = @ \/ \E a \in live : PastI6(a)]
 /\ UNCHANGED <<act, acts, alive, inc, disk, stage, ram, pub, orig, joined, faults>>

\* Operator stops a placement stuck after I6: R and S unchanged, A and B only.
ReinstallReserve ==
 /\ \E a \in live : a.kind = "place" /\ PastI6(a) /\ a.phase # "activated"
 /\ ~alive["D"]
 /\ Supersede("reinstall")
 /\ UNCHANGED <<act, acts, alive, inc, disk, stage, ram, pub, orig, joined, faults, h>>

\* Select, materialize and activate a pair from the installed R (atomic).
PairInstall(a, p1, p2) ==
 /\ a \in live /\ a.phase = "reserved" /\ a.kind \in {"crash", "partner"}
 /\ p1 # p2 /\ {p1, p2} \subseteq PairPool /\ alive[p1] /\ alive[p2]
 /\ a.kind = "partner" => p1 = A
 /\ \A i \in Pub : Source(i)
 /\ disk' = [disk EXCEPT ![p1] = @ \cup Pub, ![p2] = @ \cup Pub]
 /\ Activate([act EXCEPT !.epoch = a.epoch, !.pair = <<p1, p2>>, !.b = pub])
 /\ Replace(a, [a EXCEPT !.phase = "activated"])
 /\ UNCHANGED <<maxE, quiesced, alive, inc, stage, ram, pub, orig, joined, faults, h>>

\* A crash attempt with no eligible live pair waits (two arbitrary reachable
\* nodes never form a pair).
NoPair == \A p1, p2 \in Eligible : p1 = p2 \/ ~alive[p1] \/ ~alive[p2]
Wait ==
 /\ \E a \in live : a.kind = "crash" /\ a.phase = "reserved"
 /\ NoPair /\ ~h.waited
 /\ h' = [h EXCEPT !.waited = TRUE]
 /\ UNCHANGED <<act, acts, maxE, live, quiesced, alive, inc, disk, stage, ram, pub, orig, joined, faults>>

\* kz3 handoff (atomic here, the successor pair holds the selected cut):
\* refused while any attempt is live and to a node not in R of every member.
\* Bounded to one handoff per run.
Handoff(n) ==
 /\ Mode \in {"race", "two"} /\ live = {} /\ ~quiesced /\ ~h.handoff
 /\ n \in PairPool /\ n \notin {A, B} /\ alive[n] /\ alive[A] /\ alive[B]
 /\ disk' = [disk EXCEPT ![n] = @ \cup Pub, ![B] = @ \cup Pub]
 /\ maxE' = maxE + 1
 /\ Activate([act EXCEPT !.epoch = maxE + 1, !.pair = <<n, B>>, !.b = pub])
 /\ h' = [h EXCEPT !.handoff = TRUE]
 /\ UNCHANGED <<live, quiesced, alive, inc, stage, ram, pub, orig, joined, faults>>

Next ==
 \/ \E o \in Nodes : Write(o)
 \/ \E n \in Nodes : Deliver(n) \/ Release(n) \/ Crash(n) \/ Handoff(n)
 \/ RestartD \/ LoseD \/ Sync
 \/ AdmitReserve
 \/ \E v \in Vols, x \in Nodes : PlaceReserve(v, x)
 \/ \E a \in live : Stage(a) \/ Quiesce(a) \/ Ready(a) \/ Void(a) \/ Advance(a)
                    \/ I4(a) \/ V1(a)
 \/ CrashReserve \/ PartnerReserve \/ ReinstallReserve \/ Wait
 \/ \E a \in live, p1, p2 \in Nodes : PairInstall(a, p1, p2)

Spec == Init /\ [][Next]_vars

(* ------------------------------ safety --------------------------------- *)
\* F05: at most one live attempt; one activated authority per epoch.
SerialSafety ==
 /\ Cardinality(live) <= 1
 /\ act \in acts
 /\ \A x, y \in acts : x.epoch = y.epoch => x = y
 /\ \A x \in acts : x.epoch <= act.epoch /\ x.epoch <= maxE

\* Two arbitrary nodes never form a pair: the pair is in R of every member;
\* a move replaces, never adds; S never shrinks.
PairSafety ==
 /\ A # B
 /\ \A v \in Vols : {A, B} \subseteq act.R[v] /\ Cardinality(act.R[v]) = 3
 /\ InitR \subseteq act.S /\ \A v \in Vols : act.R[v] \subseteq act.S

\* Every node that joined R(V1) durably holds the cut through its activation
\* boundary, and every installed pair durably holds its own cut: an empty or
\* unsynced D is never counted as a recovered replica.
ReplicaSafety ==
 /\ \A n \in act.R["V1"] : joined[n] >= 0 => 1..joined[n] \subseteq disk[n]
 /\ 1..act.b \subseteq disk[A] /\ 1..act.b \subseteq disk[B]

\* Every origin stream the cut references stays bound with its source,
\* including origins outside R (X after the move) and D.
ObligationSafety ==
 \A i \in Pub : orig[i] \in act.bound /\ i \in disk[orig[i]]

\* Pending D holds nothing and is no replica.  (The I6 gate rule is checked
\* by its consequence, ReplicaSafety, so the Quiesce mutation shows a real
\* missing slot rather than a restated guard.)
AdmissionSafety ==
 "D" \notin act.S => (\A i \in Pub : orig[i] # "D") /\ \A v \in Vols : "D" \notin act.R[v]

\* Fenced switch: every accepted replica receipt came from a member of R(V1)
\* of the activation it was accepted under, so no receipt is accepted under
\* a configuration that does not name its sender (X after I4, D before I4).
FenceSafety ==
 \A n \in Nodes : h.rcpt[n] > 0 =>
    \E x \in acts : x.epoch = h.rcpt[n] /\ n \in x.R["V1"]

Safety == SerialSafety /\ PairSafety /\ ReplicaSafety /\ ObligationSafety /\ AdmissionSafety
          /\ FenceSafety

(* --------------------------- reachability ------------------------------ *)
Idle == live = {} /\ ~quiesced
WitnessReached ==
 CASE Witness = "admit" -> Idle /\ "D" \in act.S /\ \E i \in Pub : orig[i] = "D"
   [] Witness = "move" -> Idle /\ act.R["V1"] = {"A", "B", "D"}
                         /\ (\E i \in Pub : orig[i] = "C" /\ i > joined["D"])
                         /\ joined["D"] > 0
   [] Witness = "catchup" -> Idle /\ h.catchupCrash /\ act.R["V1"] = {"A", "B", "D"}
                            /\ joined["D"] > 0
   [] Witness = "void" -> Idle /\ h.voided /\ act.R["V1"] = {"A", "B", "D"} /\ joined["D"] > 0
   [] Witness = "switch" -> Idle /\ h.switchCrash /\ act.R["V1"] = InitR /\ act.pair[1] # "A"
   [] Witness = "after" -> Idle /\ h.afterSwitch /\ {act.pair[1], act.pair[2]} = {"B", "D"}
   [] Witness = "reinstall" -> Idle /\ h.reinstalled /\ act.R["V1"] = InitR /\ act.pair = <<"A", "B">>
   [] Witness = "partnerEnd" -> Idle /\ h.partnerEnd /\ act.pair = <<"A", "C">>
   [] Witness = "partnerSup" -> Idle /\ h.partnerSup /\ act.pair = <<"A", "C">>
   [] Witness = "full" -> Idle /\ "D" \in act.S /\ act.R["V1"] = {"A", "B", "D"} /\ pub > 0
   [] Witness = "eligible" -> Idle /\ "D" \in Eligible /\ act.pair[1] = "D"
   [] Witness = "wait" -> h.waited /\ alive["C"] /\ alive["D"]
   [] OTHER -> FALSE
WitnessAbsent == ~WitnessReached
=============================================================================

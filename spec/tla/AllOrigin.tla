-------------------------- MODULE AllOrigin --------------------------
(* Atomic complete-fragment model; see README for finite seeds and refinement limits. *)
EXTENDS Naturals, Sequences, FiniteSets, TLC
CONSTANTS MaxOps, Scenario, OwnerOrigin, ThirdOrigin, LossNode, DiskNode,
          Transition, Seed, Bug, Witness, PairA, After
(* RC06: PairA is the prospective A' ("atomic" keeps the dz3 abstraction in
   which B and C both receive the selected graph inside Activate and serve at
   once); After is the post-activation epilogue. Transition "reboot" is a cold
   boot of every node, "partner" is B loss under a continuous A. "unstaged"
   is the one restart of X under a continuous A with a launch-exact route for a
   grant that never reached X's disk; there DiskNode "X" sets X's disk back
   unnoticed instead of losing it. "twice" is the same with a second return. *)
ASSUME /\ MaxOps \in {2,3}
       /\ Scenario \in {"overwrite","append","create","rename","truncate","chmod","transaction"}
       /\ Transition \in {"none","crash","handoff","reboot","partner","unstaged","twice"}
       /\ PairA \in {"atomic","B","C"}
       /\ After \in {"none","return","loss"}
       /\ (Transition="reboot" => LossNode="none" /\ DiskNode="none")
       /\ (Transition="partner" => LossNode="B" /\ DiskNode="none" /\ OwnerOrigin /\ PairA="atomic" /\ After="none")
       /\ (Transition \in {"unstaged","twice"} => LossNode="X" /\ DiskNode \in {"none","X"} /\ MaxOps=2
              /\ ~OwnerOrigin /\ ~ThirdOrigin /\ PairA="atomic" /\ After="none")
       /\ (Seed="granted" => Transition \in {"unstaged","twice"})
       /\ (After="return" => Transition="crash" /\ LossNode="A")
       /\ (After="loss" => Transition \in {"crash","reboot"})
       /\ Seed \in {"fresh","published","replied","pending","decline","staged","result","granted"}
       /\ (Seed#"fresh" => MaxOps=2 /\ ~OwnerOrigin /\ ~ThirdOrigin /\ Scenario="overwrite")
       /\ LossNode \in {"none","A","B","C","X"}
       /\ DiskNode \in {"none","A","B","C","X"}
Ops == 1..MaxOps
Nodes == {"A","B","C","X"}
ReplicaPlacement == {"A","B","C"}
Domains == {"d1","d2"}
Origin(i) == IF i = 1 THEN IF OwnerOrigin THEN "A" ELSE "B"
             ELSE IF ThirdOrigin /\ i = 2 THEN "C" ELSE "X"
LocalIndex(i) == Cardinality({j \in 1..i: Origin(j)=Origin(i)})
(* Stream positions are per-origin; slot serials are separately assigned. *)
GrantPosition(i) == 3*LocalIndex(i)-2
ChoicePosition(i) == 3*LocalIndex(i)-1
ResultPosition(i) == 3*LocalIndex(i)
Initial == [bytes |-> IF Scenario="append" THEN <<>> ELSE <<"a","b","c","d">>,
            names |-> IF Scenario="create" THEN {} ELSE {"src"}, writable |-> TRUE]
Resize(b,n) == [j \in 1..n |-> IF j <= Len(b) THEN b[j] ELSE "0"]
Outcome(i,v) ==
    CASE Scenario="append" ->
         [after |-> [v EXCEPT !.bytes = @ \o (IF i=1 THEN <<"a","a">> ELSE <<"b","b">>)], result |-> Len(v.bytes)]
      [] Scenario="create" ->
         [after |-> [v EXCEPT !.names = @ \cup {"new"}], result |-> IF "new" \in v.names THEN "EEXIST" ELSE "created"]
      [] Scenario="rename" ->
         IF i=1 THEN [after |-> [v EXCEPT !.names = IF "src" \in @ THEN (@ \ {"src"}) \cup {"dst"} ELSE @], result |-> "rename"]
         ELSE [after |-> [v EXCEPT !.names = @ \ {"dst"}], result |-> IF "dst" \in v.names THEN "unlink" ELSE "ENOENT"]
      [] Scenario="chmod" ->
         IF i=1 THEN [after |-> [v EXCEPT !.writable=FALSE], result |-> "chmod"]
         ELSE [after |-> IF v.writable THEN [v EXCEPT !.bytes= <<"W">>] ELSE v,
               result |-> IF v.writable THEN "written" ELSE "EACCES"]
      [] Scenario="truncate" ->
         [after |-> [v EXCEPT !.bytes = CASE i=1 -> <<"a","X","Y","d">>
                                                  [] i=2 -> Resize(@,2)
                                                  [] OTHER -> Resize(@,4)], result |-> i]
      [] Scenario="transaction" ->
         IF i=1 THEN [after |-> [v EXCEPT !.bytes= <<"T">>, !.names={"dst"}], result |-> "transaction"]
         ELSE [after |-> [v EXCEPT !.writable=FALSE], result |-> "barrier-chmod"]
      [] OTHER -> [after |-> [v EXCEPT !.bytes=[j \in 1..Len(@) |-> IF j=2 THEN IF i=1 THEN "X" ELSE "Y" ELSE @[j]]], result |-> i]

Seeded == Seed#"fresh"
SeedVisible == IF Seed \in {"published","replied"} THEN 2 ELSE 1
SeedSelected == IF Seed \in {"published","replied","result"} THEN 2 ELSE 1
SeedPhase(i) == IF i=1 THEN 3 ELSE CASE Seed="staged" -> 1 [] Seed="granted" -> 0
                [] Seed \in {"pending","decline"} -> 2 [] OTHER -> 3
SeedChoice(i) == IF i=1 THEN "commit" ELSE CASE Seed \in {"staged","granted"} -> "none"
                 [] Seed="decline" -> "decline" [] OTHER -> "commit"
RECURSIVE SeedView(_)
SeedView(k) == IF k=0 THEN Initial ELSE Outcome(k,SeedView(k-1)).after

VARIABLES grant, base, plan, status, choice, disk, ram,
          sent, emitted, learned, stamp, selected, visible, view,
          backing, backingView, replied, acked, mapClosed, up, eligible,
          known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
          originFenced, transition, excluded, reports, archive, frontier, projection,
          activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut,
          readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK,
          partner, held, serving, ret, divergent, bootOrder, gen, regGen, lostOps,
          idRefused, marker, extOK, rt
(* RC06 state. partner: current owner-origin memory node. held: prospective
   pair members that durably hold the complete selected graph. serving: the
   node whose applied tree answers reads. ret: returning former A. divergent:
   its preserved divergent suffix. bootOrder: cold-boot restart order. gen and
   regGen: storage-side and registry-side recovery generation. lostOps: slots
   excluded by accept-loss. idRefused: an old-generation request was refused.
   marker: witness-only fact recorded at the interesting step. *)
extVars == <<partner, held, serving, ret, divergent, bootOrder, gen, regGen, lostOps,
             idRefused, marker, extOK>>
vars == <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut,
        readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK>> \o extVars \o <<rt>>


(* The owner-origin memory partner is a variable only so that the partner
   replacement profile (Transition = "partner") can install B' = C. *)
Memory(i) == IF Bug = "self-memory" THEN Origin(i)
             ELSE IF Origin(i) = "A" THEN partner ELSE "A"

(* choice is immutable external history; disk/ram are physical retained bytes.
   An emitted ACK remains in the network after RAM loss. Never consult up[M],
   ram or the actual incarnation to infer whether a remote old ACK is current. *)
Range(s) == {s[k]: k \in 1..Len(s)}
Granted == {i \in Ops: grant[i]>0}
SlotOp(s) == CHOOSE i \in Ops: grant[i]=s
GrantOrder == [s \in 1..Cardinality(Granted) |-> SlotOp(s)]
RECURSIVE Oracle(_)
Oracle(s) == IF Len(s)=0 THEN Initial
             ELSE LET i == s[Len(s)]
                      prior == Oracle(SubSeq(s,1,Len(s)-1))
                  IN IF choice[i]#"commit" THEN prior ELSE Outcome(i,prior).after
Expected(k) == Oracle(SubSeq(selected,1,k))
Current == {i \in Granted: grant[i]>visible}
OldActive == ~transition /\ ~activated
OwnerRunning == up["A"] /\ "A" \in eligible
KnownCurrent(i) == Memory(i) \notin known /\ Origin(i) \notin known
Matching(i) == stamp[i]= <<pin[Memory(i)],pin[Origin(i)]>> /\ KnownCurrent(i)
HasSource(i,l) == archive[i]>=l \/ \E n \in Nodes: disk[n][i]>=l
AllSources == \A i \in Granted: choice[i]="none" \/ HasSource(i,2)
EquivalentSource(i,n) == archive[i]>=2 \/ \E m \in Nodes \ {n}: disk[m][i]>=2
Covered(n) == n \in reports \/
    (frontier /\ n \in excluded /\
     \A i \in Granted: Origin(i)#n \/ (choice[i]#"none" /\ EquivalentSource(i,n)))
CompleteSurvey == \A n \in Nodes: Covered(n)
ClosedChoices == \A i \in Granted:
    IF choice[i]="none" THEN Origin(i) \in reports ELSE HasSource(i,2)
Max2(a,b) == IF a>b THEN a ELSE b
Save(n) == [i \in Ops |-> Max2(archive[i], Max2(disk[n][i],IF Memory(i)=n THEN ram[i] ELSE 0))]
SelectionEvidence(i) == IF Origin(i)="A" THEN learned[i]>=2 /\ Matching(i) ELSE ram[i]>=2 /\ KnownCurrent(i)
ResultEvidence(i) == IF Origin(i)="A" THEN learned[i]>=3 /\ Matching(i) ELSE ram[i]>=3 /\ KnownCurrent(i)
NoSelf == \A i \in Granted: Memory(i)#Origin(i)
(* RC06 helpers. *)
Ordered == PairA#"atomic"
PairB == IF PairA="B" THEN "C" ELSE "B"
Pair == {PairA, PairB}
ColdBoot == Transition \in {"crash","reboot"}
ALostRAM == ramLost /\ (LossNode="A" \/ Transition="reboot")
ServeReady == Pair \subseteq held /\ backing[PairA]=Len(selected)
Coverage(n) == Cardinality({i \in Granted: disk[n][i]>=2})
PrefixWhere(P(_)) == CHOOSE k \in 0..Cardinality(Granted):
    /\ \A s \in 1..k: P(GrantOrder[s])
    /\ (k=Cardinality(Granted) \/ ~P(GrantOrder[k+1]))
Recoverable(i) == IF choice[i]="none" THEN Origin(i) \in reports ELSE HasSource(i,2)
LossCut == SubSeq(GrantOrder,1,PrefixWhere(Recoverable))
Survivable == (excluded=Nodes \/ Bug="fence") /\ CompleteSurvey /\ ClosedChoices /\ AllSources /\ dependencyReady
HeadSlots == {i \in Granted: Origin(i)="A" /\ grant[i]>visible}

Init == /\ grant = (IF Seeded THEN ([i \in Ops |-> i]) ELSE ([i \in Ops |-> 0]))
        /\ base = (IF Seeded THEN ([i \in Ops |-> i-1]) ELSE ([i \in Ops |-> 0]))
        /\ plan = (IF Seeded THEN ([i \in Ops |-> SeedView(i)]) ELSE ([i \in Ops |-> Initial]))
        /\ status = (IF Seeded THEN ([i \in Ops |-> IF SeedChoice(i)="decline" THEN "NO_EFFECT" ELSE Outcome(i,SeedView(i-1)).result]) ELSE ([i \in Ops |-> "none"]))
        /\ choice = (IF Seeded THEN ([i \in Ops |-> SeedChoice(i)]) ELSE ([i \in Ops |-> "none"]))
        /\ disk = (IF Seeded THEN ([n \in Nodes |-> [i \in Ops |-> IF n=Origin(i) THEN SeedPhase(i) ELSE 0]]) ELSE ([n \in Nodes |-> [i \in Ops |-> 0]]))
        /\ ram = (IF Seeded THEN ([i \in Ops |-> SeedPhase(i)]) ELSE ([i \in Ops |-> 0]))
        /\ sent = (IF Seeded THEN ([i \in Ops |-> SeedPhase(i)]) ELSE ([i \in Ops |-> 0]))
        /\ emitted = (IF Seeded THEN ([i \in Ops |-> SeedPhase(i)]) ELSE ([i \in Ops |-> 0]))
        /\ learned = (IF Seeded THEN ([i \in Ops |-> SeedPhase(i)]) ELSE ([i \in Ops |-> 0]))
        /\ stamp = ([i \in Ops |-> <<0,0>>])
        /\ selected = (IF Seeded THEN ([i \in 1..SeedSelected |-> i]) ELSE (<<>>))
        /\ visible = (IF Seeded THEN (SeedVisible) ELSE (0))
        /\ view = (IF Seeded THEN (SeedView(SeedVisible)) ELSE (Initial))
        /\ backing = ([n \in Nodes |-> 0])
        /\ backingView = ([n \in Nodes |-> Initial])
        /\ replied = (IF Seeded THEN (IF Seed="replied" THEN Ops ELSE {}) ELSE ({}))
        /\ acked = ({})
        /\ mapClosed = (IF Seeded THEN (TRUE) ELSE (FALSE))
        /\ up = ([n \in Nodes |-> TRUE])
        /\ eligible = (Nodes)
        /\ known = ({})
        /\ inc = ([n \in Nodes |-> 0])
        /\ pin = ([n \in Nodes |-> 0])
        /\ ramLost = (FALSE)
        /\ diskLost = (FALSE)
        /\ originFenced = (FALSE)
        /\ lossCut = (0)
        /\ lossSelected = (0)
        /\ transition = (FALSE)
        /\ excluded = ({})
        /\ reports = ({})
        /\ archive = ([i \in Ops |-> 0])
        /\ frontier = (FALSE)
        /\ projection = (FALSE)
        /\ activated = (FALSE)
        /\ dependencyReady = (Scenario#"transaction")
        /\ retrySeen = (FALSE)
        /\ conflictSeen = (FALSE)
        /\ lateAck = (FALSE)
        /\ readCut = ([d \in Domains |-> 0])
        /\ readOnNewOwner = (FALSE)
        /\ readBeforeApply = (FALSE)
        /\ readOK = (TRUE)
        /\ publishOK = (TRUE)
        /\ selectionOK = (TRUE)
        /\ recoveryOK = (TRUE)
        /\ partner = "B"
        /\ held = {}
        /\ serving = "A"
        /\ ret = "none"
        /\ divergent = {}
        /\ bootOrder = <<>>
        /\ gen = 0
        /\ regGen = 0
        /\ lostOps = {}
        /\ idRefused = FALSE
        /\ marker = FALSE
        /\ extOK = TRUE
        /\ rt = [launch |-> [i \in Ops |-> 0], from |-> [i \in Ops |-> 0], says |-> [i \in Ops |-> "none"], level |-> [i \in Ops |-> 0],
                 frag |-> [i \in Ops |-> 0], by |-> [i \in Ops |-> 0], got |-> [i \in Ops |-> {}],
                 ack |-> [i \in Ops |-> 0], phase |-> 0, rep |-> [i \in Ops |-> 0],
                 first |-> [i \in Ops |-> 0], held |-> [i \in Ops |-> 0], strict |-> TRUE, unres |-> {}, inst |-> 0, ok |-> TRUE, seen |-> FALSE]

Grant(i) ==
    /\ (OldActive /\ OwnerRunning) = TRUE
    /\ (i \notin Granted /\ Origin(i) \notin known) = TRUE
    /\ (Transition#"partner" \/ Origin(i)#"A" \/ partner \notin known) = TRUE
    /\ (Current={} \/ Bug="skip-hole") = TRUE
    /\ (Len(selected)=visible) = TRUE
    /\ (Scenario#"truncate" \/ i=Cardinality(Granted)+1) = TRUE
    /\ grant' = ([grant EXCEPT ![i]=Cardinality(Granted)+1])
    /\ base' = ([base EXCEPT ![i]=IF Bug="stale-plan" THEN backing["A"] ELSE visible])
    /\ plan' = ([plan EXCEPT ![i]=Outcome(i,IF Bug="stale-plan" THEN backingView["A"] ELSE view).after])
    /\ status' = ([status EXCEPT ![i]=Outcome(i,view).result])
    /\ UNCHANGED <<choice, disk, ram, sent, emitted, learned, stamp,
        selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost,
        diskLost, lossCut, lossSelected, originFenced, transition, excluded, reports,
        archive, frontier, projection, activated, dependencyReady, retrySeen, conflictSeen,
        lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK>>
    /\ UNCHANGED extVars

Stage(i) ==
    /\ (~activated /\ i \in Granted /\ Origin(i) \notin excluded) = TRUE
    /\ (up[Origin(i)] /\ Origin(i) \in eligible) = TRUE
    /\ (disk[Origin(i)][i]=0) = TRUE
    /\ disk' = ([disk EXCEPT ![Origin(i)][i]=1])
    /\ sent' = ([sent EXCEPT ![i]=1])
    /\ UNCHANGED <<grant, base, plan, status, choice, ram, emitted,
        learned, stamp, selected, visible, view, backing, backingView,
        replied, acked, mapClosed, up, eligible, known, inc,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Retain(i,l) ==
    /\ (~activated /\ i \in Granted /\ up[Memory(i)] /\ Memory(i) \in eligible) = TRUE
    /\ (Memory(i) \notin excluded /\ ram[i]<l /\ sent[i]>=l) = TRUE
    /\ (l \in 1..3) = TRUE
    /\ (dependencyReady \/ Bug="dependencies") = TRUE
    /\ (Memory(i)#Origin(i) \/ Bug="self-memory") = TRUE
    /\ ram' = ([ram EXCEPT ![i]=l])
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, sent,
        emitted, learned, stamp, selected, visible, view, backing,
        backingView, replied, acked, mapClosed, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Emit(i) ==
    /\ (~activated /\ up[Memory(i)] /\ Memory(i) \in eligible) = TRUE
    /\ (ram[i]>0 /\ (emitted[i]<ram[i] \/ stamp[i]#<<inc[Memory(i)],inc[Origin(i)]>>)) = TRUE
    /\ (Memory(i) \notin excluded) = TRUE
    /\ emitted' = ([emitted EXCEPT ![i]=ram[i]])
    /\ stamp' = ([stamp EXCEPT ![i]= <<inc[Memory(i)],inc[Origin(i)]>>])
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, learned, selected, visible, view, backing, backingView,
        replied, acked, mapClosed, up, eligible, known, inc,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Deliver(i) ==
    /\ (~activated /\ emitted[i]>learned[i] /\ Matching(i)) = TRUE
    /\ (up[Origin(i)] /\ Origin(i) \in eligible /\ Origin(i) \notin excluded) = TRUE
    /\ learned' = ([learned EXCEPT ![i]=emitted[i]])
    /\ lateAck' = (IF Witness="late-ack" THEN lateAck \/ ~up[Memory(i)] ELSE lateAck)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, stamp, selected, visible, view, backing,
        backingView, replied, acked, mapClosed, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Commit(i) ==
    /\ (~activated /\ i \in Granted /\ Origin(i) \notin excluded) = TRUE
    /\ (up[Origin(i)] /\ Origin(i) \in eligible) = TRUE
    /\ (choice[i]="none" /\ disk[Origin(i)][i]=1 /\ learned[i]>=1 /\ Matching(i)) = TRUE
    /\ choice' = ([choice EXCEPT ![i]="commit"])
    /\ disk' = ([disk EXCEPT ![Origin(i)][i]=2])
    /\ sent' = ([sent EXCEPT ![i]=2])
    /\ UNCHANGED <<grant, base, plan, status, ram, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied,
        acked, mapClosed, up, eligible, known, inc, pin,
        ramLost, diskLost, lossCut, lossSelected, originFenced, transition, excluded,
        reports, archive, frontier, projection, activated, dependencyReady, retrySeen,
        conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, publishOK,
        selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Decline(i) ==
    /\ (~activated /\ i \in Granted /\ Origin(i) \notin excluded) = TRUE
    /\ (up[Origin(i)] /\ Origin(i) \in eligible) = TRUE
    /\ (choice[i]="none" /\ disk[Origin(i)][i]>=1) = TRUE
    /\ status' = ([status EXCEPT ![i]="NO_EFFECT"])
    /\ choice' = ([choice EXCEPT ![i]="decline"])
    /\ disk' = ([disk EXCEPT ![Origin(i)][i]=2])
    /\ sent' = ([sent EXCEPT ![i]=2])
    /\ UNCHANGED <<grant, base, plan, ram, emitted, learned, stamp,
        selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost,
        diskLost, lossCut, lossSelected, originFenced, transition, excluded, reports,
        archive, frontier, projection, activated, dependencyReady, retrySeen, conflictSeen,
        lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK>>
    /\ UNCHANGED extVars

Select(i) ==
    /\ (OldActive /\ OwnerRunning /\ i \in Granted) = TRUE
    /\ (grant[i]=Len(selected)+1 /\ choice[i]#"none") = TRUE
    /\ (SelectionEvidence(i) \/ Bug="prepare-commit") = TRUE
    /\ selected' = (Append(selected,i))
    /\ selectionOK' = (selectionOK /\ SelectionEvidence(i) /\ sent[i]>=2 /\ Memory(i)#Origin(i) /\ dependencyReady /\ base[i]=Len(selected))
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, visible, view, backing,
        backingView, replied, acked, mapClosed, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, recoveryOK>>
    /\ UNCHANGED extVars

Result(i) ==
    /\ (~activated /\ i \in Range(selected)) = TRUE
    /\ (up[Origin(i)] /\ Origin(i) \in eligible /\ Origin(i) \notin excluded) = TRUE
    /\ (disk[Origin(i)][i]=2) = TRUE
    /\ disk' = ([disk EXCEPT ![Origin(i)][i]=3])
    /\ sent' = ([sent EXCEPT ![i]=3])
    /\ UNCHANGED <<grant, base, plan, status, choice, ram, emitted,
        learned, stamp, selected, visible, view, backing, backingView,
        replied, acked, mapClosed, up, eligible, known, inc,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

CloseWritableMap ==
    /\ (OldActive /\ ~mapClosed) = TRUE
    /\ mapClosed' = (TRUE)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

ViewBarrier(d) ==
    /\ (OldActive /\ OwnerRunning /\ visible<Len(selected)) = TRUE
    /\ (d \notin acked /\ (d#"d2" \/ mapClosed)) = TRUE
    /\ (LET i == selected[visible+1] IN ResultEvidence(i) \/ Bug="result") = TRUE
    /\ acked' = (acked \cup {d})
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, mapClosed, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Publish ==
    /\ (OldActive /\ OwnerRunning /\ visible<Len(selected)) = TRUE
    /\ (LET i == selected[visible+1] IN ResultEvidence(i) \/ Bug="result") = TRUE
    /\ (acked=Domains \/ Bug="barrier") = TRUE
    /\ visible' = (visible+1)
    /\ view' = (IF choice[selected[visible+1]]="decline" THEN view ELSE plan[selected[visible+1]])
    /\ acked' = ({})
    /\ publishOK' = (publishOK /\ acked=Domains /\ ResultEvidence(selected[visible+1]))
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, backing, backingView,
        replied, mapClosed, up, eligible, known, inc, pin,
        ramLost, diskLost, lossCut, lossSelected, originFenced, transition, excluded,
        reports, archive, frontier, projection, activated, dependencyReady, retrySeen,
        conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, selectionOK,
        recoveryOK>>
    /\ UNCHANGED extVars

Reply(i) ==
    /\ (~activated /\ i \in Granted /\ grant[i]<=visible /\ i \notin replied /\ Origin(i) \notin excluded) = TRUE
    /\ (up[Origin(i)] /\ Origin(i) \in eligible /\ KnownCurrent(i)) = TRUE
    /\ (disk[Origin(i)][i]>=3 /\ learned[i]>=3) = TRUE
    /\ replied' = (replied \cup {i})
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, acked, mapClosed, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Apply(n) ==
    /\ (backing[n]<Len(selected)) = TRUE
    /\ (OldActive /\ n \in {"A","C"} /\ up[n] /\ n \in eligible) = TRUE
    /\ backing' = ([backing EXCEPT ![n]=@+1])
    /\ backingView' = ([backingView EXCEPT ![n]=Expected(backing[n]+1)])
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        replied, acked, mapClosed, up, eligible, known, inc,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

(* serving="A" after activation is reachable only through the Failback
   mutation; ExtSafety forbids it, the guard only lets
   such a mutated owner answer reads. *)
Read(d) ==
    /\ ((OldActive /\ OwnerRunning) \/ (activated /\ (~Ordered \/ ServeReady \/ Bug="lagging-serve" \/ serving="A"))) = TRUE
    /\ readOnNewOwner' = (IF Witness \in {"handoff","recovery","closed-absence","closed-decline","pair-choice","reboot","return","loss"} THEN readOnNewOwner \/ activated ELSE readOnNewOwner)
    /\ readCut' = (IF Witness="served" THEN [readCut EXCEPT ![d]=visible] ELSE readCut)
    /\ readOK' = (LET observed == IF Bug="stale-read" THEN backingView["A"] ELSE IF Bug="speculative-read" /\ Current#{} THEN plan[CHOOSE i \in Current: TRUE] ELSE IF activated /\ Ordered THEN backingView[serving] ELSE view IN readOK /\ observed=Expected(visible) /\ (\A i \in replied \ lostOps: grant[i]<=visible) /\ (activated /\ Ordered => Pair \subseteq held))
    /\ readBeforeApply' = (IF Witness="staged-hidden" THEN readBeforeApply \/ (Current#{} /\ visible=1 /\ visible>backing["A"]) ELSE IF Witness \in {"served","truncate","handoff"} THEN readBeforeApply \/ (visible>backing[IF activated THEN "C" ELSE "A"] /\ visible>0) ELSE readBeforeApply)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, retrySeen, conflictSeen, lateAck, publishOK, selectionOK,
        recoveryOK>>
    /\ UNCHANGED extVars

Retry(i,exact) ==
    /\ (i \in Granted) = TRUE
    /\ retrySeen' = (IF Witness \in {"append-order","unknown"} THEN retrySeen \/ exact ELSE retrySeen)
    /\ conflictSeen' = (IF Witness="unknown" THEN conflictSeen \/ ~exact ELSE conflictSeen)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

FetchDependency ==
    /\ (~dependencyReady) = TRUE
    /\ dependencyReady' = (TRUE)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

LoseRAM ==
    /\ (LossNode#"none" /\ ~ramLost /\ ~activated) = TRUE
    /\ lossCut' = (IF LossNode="A" THEN visible ELSE lossCut)
    /\ lossSelected' = (IF LossNode="A" THEN Len(selected) ELSE lossSelected)
    /\ ramLost' = (TRUE)
    /\ up' = ([up EXCEPT ![LossNode]=FALSE])
    /\ eligible' = (eligible \ {LossNode})
    /\ ram' = ([i \in Ops |-> IF Memory(i)=LossNode THEN 0 ELSE ram[i]])
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, sent,
        emitted, learned, stamp, selected, visible, view, backing,
        backingView, replied, acked, mapClosed, known, inc, pin,
        diskLost, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply,
        readCut, readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

LoseDisk ==
    /\ (DiskNode#"none" /\ ~diskLost /\ ~activated) = TRUE
    /\ diskLost' = (TRUE)
    /\ disk' = ([disk EXCEPT ![DiskNode]=[i \in Ops |-> 0]])
    /\ up' = ([up EXCEPT ![DiskNode]=FALSE])
    /\ eligible' = (eligible \ {DiskNode})
    /\ ram' = ([i \in Ops |-> IF Memory(i)=DiskNode THEN 0 ELSE ram[i]])
    /\ UNCHANGED <<grant, base, plan, status, choice, sent, emitted,
        learned, stamp, selected, visible, view, backing, backingView,
        replied, acked, mapClosed, known, inc, pin, ramLost,
        lossCut, lossSelected, originFenced, transition, excluded, reports, archive,
        frontier, projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

LearnLoss(n) ==
    /\ (~up[n] /\ n \notin known /\ ~activated) = TRUE
    /\ known' = (known \cup {n})
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

FenceOrigin ==
    /\ (OldActive /\ ~up["X"] /\ "X" \in known /\ ~originFenced) = TRUE
    /\ originFenced' = (TRUE)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

RestartOrigin ==
    /\ (~up["X"] /\ "X" \in known /\ inc["X"]=0 /\ ~diskLost /\ originFenced) = TRUE
    /\ (OldActive /\ OwnerRunning) = TRUE
    /\ up' = ([up EXCEPT !["X"]=TRUE])
    /\ inc' = ([inc EXCEPT !["X"]=1])
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, eligible, known,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

ReconcileOrigin ==
    /\ (up["X"] /\ "X" \notin eligible /\ inc["X"]=1) = TRUE
    /\ (OldActive /\ OwnerRunning) = TRUE
    /\ (\A i \in Granted: Origin(i)#"X" \/ disk["X"][i]>0) = TRUE
    /\ eligible' = (eligible \cup {"X"})
    /\ known' = (known \ {"X"})
    /\ pin' = ([pin EXCEPT !["X"]=1])
    /\ learned' = ([i \in Ops |-> IF Origin(i)="X" THEN 0 ELSE learned[i]])
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, stamp, selected, visible, view, backing,
        backingView, replied, acked, mapClosed, up, inc, ramLost,
        diskLost, lossCut, lossSelected, originFenced, transition, excluded, reports,
        archive, frontier, projection, activated, dependencyReady, retrySeen, conflictSeen,
        lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK>>
    /\ UNCHANGED extVars

BeginTransition ==
    /\ (Transition \in {"crash","handoff"} /\ ~transition /\ ~activated) = TRUE
    /\ transition' = (TRUE)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

TransferProjection ==
    /\ (transition /\ Transition="handoff" /\ up["A"] /\ "A" \notin excluded) = TRUE
    /\ (visible=Len(selected) /\ ~projection) = TRUE
    /\ projection' = (TRUE)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

SaveRAM(n) ==
    /\ (transition /\ up[n] /\ n \notin excluded) = TRUE
    /\ (archive#Save(n)) = TRUE
    /\ archive' = (Save(n))
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Exclude(n) ==
    /\ (transition /\ n \notin excluded) = TRUE
    /\ ((ColdBoot /\ (\A i \in Ops: Memory(i)#n \/ ~up[n] \/ archive[i]>=ram[i])) \/ (Transition="handoff" /\ up[n] /\ (n#"A" \/ projection))) = TRUE
    /\ excluded' = (excluded \cup {n})
    /\ archive' = (IF Transition="handoff" THEN Save(n) ELSE archive)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, reports, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

RecoverReporter(n) ==
    /\ (transition /\ ColdBoot /\ n \in excluded) = TRUE
    /\ (~up[n] /\ inc[n]=0 /\ ~(diskLost /\ DiskNode=n)) = TRUE
    /\ up' = ([up EXCEPT ![n]=TRUE])
    /\ inc' = ([inc EXCEPT ![n]=1])
    /\ bootOrder' = (IF Transition="reboot" THEN Append(bootOrder,n) ELSE bootOrder)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, eligible, known,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED <<partner, held, serving, ret, divergent, gen, regGen, lostOps, idRefused, marker, extOK>>

Report(n) ==
    /\ (transition /\ (n \in excluded \/ Bug="fence") /\ n \notin reports) = TRUE
    /\ (up[n] /\ ~(diskLost /\ DiskNode=n)) = TRUE
    /\ reports' = (reports \cup {n})
    /\ archive' = (Save(n))
    /\ frontier' = (frontier \/ (n="A" /\ ~(ALostRAM \/ (diskLost /\ DiskNode="A"))))
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram,
        sent, emitted, learned, stamp, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, projection, activated, dependencyReady, retrySeen,
        conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, publishOK,
        selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

AsyncPersist(i,n) ==
    /\ ((Transition#"none" \/ LossNode#"none" \/ DiskNode#"none") /\ ~activated) = TRUE
    /\ (n="C" /\ i \in Granted /\ sent[i]>=3 /\ up[n] /\ n \notin excluded) = TRUE
    /\ (HasSource(i,3) /\ disk[n][i]<3) = TRUE
    /\ disk' = ([disk EXCEPT ![n][i]=3])
    /\ UNCHANGED <<grant, base, plan, status, choice, ram, sent,
        emitted, learned, stamp, selected, visible, view, backing,
        backingView, replied, acked, mapClosed, up, eligible, known,
        inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars

Activate ==
    /\ (transition /\ ~activated) = TRUE
    /\ (Survivable \/ (Bug="majority" /\ excluded=Nodes /\ ramLost /\ diskLost)) = TRUE
    /\ (Transition#"handoff" \/ projection) = TRUE
    /\ status' = ([i \in Ops |-> IF i \in Granted /\ choice[i]="none" THEN "NO_EFFECT" ELSE status[i]])
    /\ activated' = (TRUE)
    /\ transition' = (FALSE)
    /\ selected' = (GrantOrder)
    /\ choice' = ([i \in Ops |-> IF i \in Granted /\ choice[i]="none" THEN "decline" ELSE choice[i]])
    /\ visible' = (Cardinality(Granted))
    /\ view' = (Oracle(GrantOrder))
    /\ disk' = (IF Transition="handoff" \/ Ordered THEN disk ELSE [n \in Nodes |-> IF n \in {"B","C"} THEN [i \in Ops |-> IF i \in Granted THEN 3 ELSE disk[n][i]] ELSE disk[n]])
    /\ recoveryOK' = (recoveryOK /\ excluded=Nodes /\ CompleteSurvey /\ ClosedChoices /\ AllSources /\ dependencyReady)
    /\ serving' = (IF Ordered THEN PairA ELSE "B")
    /\ marker' = (IF Ordered THEN backing[PairA]<Cardinality(Granted) ELSE marker)
    /\ UNCHANGED <<grant, base, plan, ram, sent, emitted, learned,
        stamp, backing, backingView, replied, acked, mapClosed, up,
        eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, excluded, reports, archive, frontier, projection,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK>>
    /\ UNCHANGED <<partner, held, ret, divergent, bootOrder, gen, regGen, lostOps, idRefused, extOK>>

(* ---- RC06 extensions ---------------------------------------------------- *)
(* Cold boot of every node at once (gr3): RAM lost everywhere, disks intact.
   Restart order is the interleaving of RecoverReporter, which records it. *)
RebootAll ==
    /\ (Transition="reboot" /\ ~transition /\ ~activated) = TRUE
    /\ up' = [n \in Nodes |-> FALSE]
    /\ eligible' = {}
    /\ ram' = [i \in Ops |-> 0]
    /\ known' = Nodes
    /\ ramLost' = TRUE
    /\ lossCut' = visible
    /\ lossSelected' = Len(selected)
    /\ transition' = TRUE
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, sent, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, inc, pin, diskLost, originFenced, excluded, reports, archive,
        frontier, projection, activated, dependencyReady, retrySeen, conflictSeen,
        lateAck, readBeforeApply, readCut, readOnNewOwner, readOK, publishOK,
        selectionOK, recoveryOK, partner, held, serving, ret, divergent, bootOrder,
        gen, regGen, lostOps, idRefused, marker, extOK>>

(* MATERIALIZING for an ordered pair: a member of (A', B') durably receives the
   selected graph from the surveyed sources. Lost slots are never imported. *)
Materialize(n) ==
    /\ (activated /\ Ordered /\ n \in Pair /\ n \notin held /\ up[n]) = TRUE
    /\ (\A i \in Range(selected): choice[i]="decline" \/ HasSource(i,2)) = TRUE
    /\ disk' = [disk EXCEPT ![n]=[i \in Ops |-> IF i \in Range(selected) THEN 3 ELSE disk[n][i]]]
    /\ held' = held \cup {n}
    /\ UNCHANGED <<grant, base, plan, status, choice, ram, sent, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, serving, ret, divergent, bootOrder, gen, regGen, lostOps,
        idRefused, marker, extOK>>

(* A' applies the selected graph from its own durable copy. *)
ApplyNew ==
    /\ (activated /\ Ordered /\ PairA \in held /\ up[PairA] /\ backing[PairA]<Len(selected)) = TRUE
    /\ backing' = [backing EXCEPT ![PairA]=@+1]
    /\ backingView' = [backingView EXCEPT ![PairA]=Expected(backing[PairA]+1)]
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, replied, acked, mapClosed, up,
        eligible, known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply,
        readCut, readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK, partner,
        held, serving, ret, divergent, bootOrder, gen, regGen, lostOps, idRefused,
        marker, extOK>>

(* Mutation "max-sequence": once two nodes have reported, promote the reporter
   with the longest durable coverage and serve its local prefix. The promoted
   node is never the old A, so the counterexample comes from the cut alone. *)
PromoteMax ==
    /\ (Bug="max-sequence" /\ transition /\ ~activated /\ Cardinality(reports)>=2) = TRUE
    /\ \E n \in reports \ {"A"}:
         /\ \A m \in reports \ {"A"}: Coverage(m)<=Coverage(n)
         /\ LET cut == SubSeq(GrantOrder,1,PrefixWhere(LAMBDA i: disk[n][i]>=2))
            IN /\ selected' = cut
               /\ visible' = Len(cut)
               /\ view' = Oracle(cut)
         /\ serving' = n
    /\ activated' = TRUE
    /\ transition' = FALSE
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, backing, backingView, replied, acked, mapClosed, up, eligible,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        excluded, reports, archive, frontier, projection, dependencyReady, retrySeen,
        conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK, partner, held, ret, divergent,
        bootOrder, gen, regGen, lostOps, idRefused, marker, extOK>>

(* Partner replacement profile (fr3): A stays continuous, B is lost, B' = C.
   Every unpublished slot is owner-origin with A's durable choice; B' retains
   A's durable ledger for it and old-B acceptances stop counting. *)
InstallPartner ==
    /\ (Transition="partner" /\ partner="B" /\ "B" \in known /\ ~transition /\ ~activated) = TRUE
    /\ (up["A"] /\ "A" \in eligible /\ "A" \notin known /\ up["C"] /\ "C" \in eligible /\ "C" \notin known) = TRUE
    /\ (Current \subseteq HeadSlots /\ \A i \in HeadSlots: choice[i]#"none") = TRUE
    /\ partner' = "C"
    /\ marker' = (\E i \in HeadSlots: learned[i]<3)
    /\ disk' = [disk EXCEPT !["C"]=[i \in Ops |-> IF i \in Granted /\ Origin(i)="A" THEN Max2(disk["C"][i],disk["A"][i]) ELSE disk["C"][i]]]
    /\ ram' = [i \in Ops |-> IF i \in HeadSlots THEN disk["A"][i] ELSE IF Origin(i)="A" THEN 0 ELSE ram[i]]
    /\ learned' = [i \in Ops |-> IF Origin(i)="A" /\ i \in HeadSlots THEN 0 ELSE learned[i]]
    /\ emitted' = [i \in Ops |-> IF Origin(i)="A" THEN 0 ELSE emitted[i]]
    /\ stamp' = [i \in Ops |-> IF Origin(i)="A" THEN <<0,0>> ELSE stamp[i]]
    /\ UNCHANGED <<grant, base, plan, status, choice, sent, selected, visible, view,
        backing, backingView, replied, acked, mapClosed, up, eligible, known, inc, pin,
        ramLost, diskLost, lossCut, lossSelected, originFenced, transition, excluded,
        reports, archive, frontier, projection, activated, dependencyReady, retrySeen,
        conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK, held, serving, ret, divergent, bootOrder,
        gen, regGen, lostOps, idRefused, extOK>>

(* Returning former A (R07): RECOVERING, per-frame classification against the
   installed successor, catch-up from current authority, then passive replica. *)
Divergent(i) == i \in Granted /\ Origin(i)="A" /\ disk["A"][i]=1 /\ choice[i]="decline"
ReturnA ==
    /\ (After="return" /\ activated /\ ret="none" /\ up["A"]) = TRUE
    /\ ret' = "recovering"
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, held, serving, divergent, bootOrder, gen, regGen, lostOps,
        idRefused, marker, extOK>>

ClassifyReturn ==
    /\ (ret="recovering") = TRUE
    /\ ret' = "classified"
    /\ divergent' = {i \in Ops: Divergent(i)}
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, held, serving, bootOrder, gen, regGen, lostOps, idRefused,
        marker, extOK>>

CatchUpReturn ==
    /\ (ret="classified" /\ (~Ordered \/ ServeReady)) = TRUE
    /\ ret' = "replica"
    /\ backing' = [backing EXCEPT !["A"]=Len(selected)]
    /\ backingView' = [backingView EXCEPT !["A"]=Expected(Len(selected))]
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, replied, acked, mapClosed, up,
        eligible, known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply,
        readCut, readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK, partner,
        held, serving, divergent, bootOrder, gen, regGen, lostOps, idRefused, marker,
        extOK>>

(* Mutation "failback": the returned former owner resumes A by itself. *)
Failback ==
    /\ (Bug="failback" /\ ret#"none" /\ serving#"A") = TRUE
    /\ serving' = "A"
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, held, ret, divergent, bootOrder, gen, regGen, lostOps,
        idRefused, marker, extOK>>

(* Explicit accept-loss (gr3, RC04): only from a blocked survey with every old
   launch positively excluded. A fresh generation is installed in storage and
   in the registry; slots past the recoverable prefix are excluded, never
   rewritten as NO_EFFECT. extOK records the L4/L5 oracle independently of the
   guard: every old launch excluded and every selected slot recoverable.
   Mutations "loss-unexcluded" (skip the exclusion guard) and "loss-past-cut"
   (select the whole grant order) break it. *)
AcceptLoss ==
    /\ (After="loss" /\ transition /\ ~activated /\ ~Survivable) = TRUE
    /\ (excluded=Nodes \/ Bug="loss-unexcluded") = TRUE
    /\ LET cut == IF Bug="loss-past-cut" THEN GrantOrder ELSE LossCut
           closed == {i \in Range(cut): choice[i]="none"}
       IN /\ extOK' = (extOK /\ excluded=Nodes /\ \A i \in Range(cut): Recoverable(i))
          /\ disk' = IF Ordered THEN disk ELSE [n \in Nodes |-> IF n \in {"B","C"} THEN [i \in Ops |-> IF i \in Range(cut) THEN 3 ELSE disk[n][i]] ELSE disk[n]]
          /\ choice' = [i \in Ops |-> IF i \in closed THEN "decline" ELSE choice[i]]
          /\ status' = [i \in Ops |-> IF i \in closed THEN "NO_EFFECT" ELSE status[i]]
          /\ selected' = cut
          /\ visible' = Len(cut)
          /\ view' = Oracle(cut)
          /\ lostOps' = Granted \ Range(cut)
          (* L3/L5: an applied tree past the cut is preserved aside, and the
             node restarts from a fresh root. *)
          /\ backing' = [n \in Nodes |-> IF backing[n]>Len(cut) THEN 0 ELSE backing[n]]
          /\ backingView' = [n \in Nodes |-> IF backing[n]>Len(cut) THEN Initial ELSE backingView[n]]
    /\ activated' = TRUE
    /\ transition' = FALSE
    /\ gen' = 1
    /\ regGen' = 1
    /\ serving' = IF Ordered THEN PairA ELSE "B"
    /\ UNCHANGED <<grant, base, plan, ram, sent, emitted, learned, stamp, replied, acked, mapClosed, up, eligible, known, inc, pin, ramLost,
        diskLost, lossCut, lossSelected, originFenced, excluded, reports, archive,
        frontier, projection, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, held, ret, divergent, bootOrder, idRefused, marker>>

(* An etcd snapshot restore rolls the registry back to the old generation.
   The storage-side generation (promise store, kind-19 record) is unaffected. *)
RestoreRegistry ==
    /\ (gen=1 /\ regGen=1) = TRUE
    /\ regGen' = 0
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, held, serving, ret, divergent, bootOrder, gen, lostOps,
        idRefused, marker, extOK>>

(* A request carrying an old-generation (tag-1) identity arrives after a loss.
   It must be refused before any lookup; mutation "registry-ids" admits it
   whenever the registry, rather than storage, still names the old generation. *)
OldRequest(i) ==
    /\ (gen=1) = TRUE
    /\ LET admitted == IF Bug="registry-ids" THEN regGen=0 ELSE gen=0
       IN /\ extOK' = (extOK /\ ~admitted)
          /\ idRefused' = (idRefused \/ ~admitted)
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted,
        learned, stamp, selected, visible, view, backing, backingView, replied, acked,
        mapClosed, up, eligible, known, inc, pin, ramLost, diskLost, lossCut,
        lossSelected, originFenced, transition, excluded, reports, archive, frontier,
        projection, activated, dependencyReady, retrySeen, conflictSeen, lateAck,
        readBeforeApply, readCut, readOnNewOwner, readOK, publishOK, selectionOK,
        recoveryOK, partner, held, serving, ret, divergent, bootOrder, gen, regGen,
        lostOps, marker>>

(* ---- X restart with an unstaged grant (Transition "unstaged") ---------------
   The dz3 actions RestartOrigin and ReconcileOrigin do not tell launches
   apart and refuse a grant that is not on X's disk. These profiles replace
   X's own steps by launch-exact ones. Launch k of X is the one with inc=k.
   rt.launch: launch a grant was issued to. rt.from, rt.level,
   rt.says: launch, level and choice of X's message in flight about a slot
   (sent stays the highest level ever asserted). rt.frag, rt.by: launch that made
   the fragment, the choice. rt.held: 1 + the launch whose fragment A's memory
   role holds, 0 for none; A takes no other one beside it. rt.got: choices A ever retained. rt.phase:
   0 none, 1 reported, 2 sealed, 3 installed. rt.rep: disk levels the
   reconciling launch works from, its report plus its own later frames; the
   real disk is never consulted again. rt.first: the report alone, the only one
   of the attempt: an earlier launch has nothing open, see ReturnsAgain. rt.unres: the seal's Unresolved.
   rt.inst: newest installed launch. rt.ack:
   under "unexcluded", the acceptances the old launch still holds. rt.ok: no DECLINE contradicted a durable
   COMMIT. rt.strict: see RouteStrict. rt.seen: witness-only fact. *)
Route == Transition \in {"unstaged","twice"}
LastLaunch == IF Transition="twice" THEN 2 ELSE 1
XOps == {i \in Granted: Origin(i)="X"}
(* A lost launch may go on writing until it is positively excluded; under the
   mutation "unexcluded" it does so beside its successor. *)
Lingers(z) == ~originFenced /\ rt.inst>=z /\ (IF up["X"] THEN z+1=inc["X"] ELSE z=inc["X"])
Lives(z) == (up["X"] /\ "X" \in eligible /\ z=inc["X"]) \/ Lingers(z)
(* Revocation at A is part of the exclusion: from then on A refuses whatever
   an older launch sent, whenever it arrives. *)
Revoked(z) == IF up["X"] THEN z+1<inc["X"] \/ (z<inc["X"] /\ originFenced)
              ELSE z<inc["X"] \/ originFenced
(* A's own statements against the report. A PREPARED acceptance (ram=1) states
   nothing about X's disk; a CHOICE or RESULT acceptance does. *)
LedgerAgrees == \A i \in XOps: ram[i]>=2 => rt.rep[i]>=ram[i]
XWrite(i,level,said,says) ==
    /\ disk' = [disk EXCEPT !["X"][i]=Max2(@,level)]
    /\ sent' = [sent EXCEPT ![i]=Max2(@,said)]
    /\ choice' = (IF says="none" THEN choice ELSE [choice EXCEPT ![i]=says])
    /\ status' = (IF says="decline" THEN [status EXCEPT ![i]="NO_EFFECT"] ELSE status)
    /\ UNCHANGED <<grant, base, plan, ram, emitted, learned, stamp, selected, visible,
        view, backing, backingView, replied, acked, mapClosed, up, eligible, known, inc,
        pin, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars
(* Steps for a grant of the launch's own lifetime. *)
XOwn(i,z) == i \in XOps /\ Lives(z) /\ rt.launch[i]=z
XCandidate(i,z) == (* the prepare is sent before the fragment is synced *)
    /\ (XOwn(i,z) /\ disk["X"][i]=0 /\ rt.level[i]=0) = TRUE
    /\ XWrite(i,0,1,"none")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=1, !.frag[i]=z]
XStage(i,z) ==
    /\ (XOwn(i,z) /\ disk["X"][i]=0) = TRUE
    /\ XWrite(i,1,1,"none")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=1, !.frag[i]=z]
XCommit(i,z) ==
    /\ (XOwn(i,z) /\ disk["X"][i]=1 /\ choice[i]="none") = TRUE
    /\ (IF Lingers(z) THEN (IF up["X"] THEN rt.ack[i] ELSE learned[i])>=1
        ELSE learned[i]>=1 /\ Matching(i)) = TRUE
    /\ XWrite(i,2,2,"commit")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=2, !.says[i]="commit", !.by[i]=z]
XDecline(i,z) ==
    /\ (XOwn(i,z) /\ disk["X"][i]=1 /\ choice[i]="none") = TRUE
    /\ XWrite(i,2,2,"decline")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=2, !.says[i]="decline", !.by[i]=z]
(* Steps of a successor for a grant of an older lifetime: only one that the
   seal lists as unresolved, only after its own report is in the stream. It
   makes the missing fragment from A's exact grant bytes, then the DECLINE. *)
XOld(i,z) == i \in XOps /\ Lives(z) /\ rt.launch[i]<z /\ rt.phase=3 /\ i \in rt.unres
(* A mutation has to fail on the new route, not on the staged one. *)
Restaged(i) == Bug="none" \/ rt.frag[i]>rt.launch[i]
XRestage(i,z) ==
    /\ (XOld(i,z) /\ (rt.rep[i]=0 \/ (Bug="restage-held" /\ rt.rep[i]=1 /\ rt.frag[i]<z))) = TRUE
    /\ XWrite(i,1,1,"none")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=1, !.says[i]="none", !.frag[i]=z, !.rep[i]=1,
              !.strict=@ /\ disk["X"][i]=0 /\ rt.first[i]=0,
              !.seen=@ \/ (Witness="unstaged-accepted" /\ ram[i]=1)]
XOldDecline(i,z) ==
    /\ (XOld(i,z) /\ rt.rep[i]=1 /\ Restaged(i)) = TRUE
    /\ XWrite(i,2,2,"decline")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=2, !.says[i]="decline", !.by[i]=z, !.rep[i]=2,
              !.strict=@ /\ disk["X"][i]=1 /\ rt.first[i]<=1 /\ (rt.first[i]=0 <=> rt.frag[i]=z),
              !.ok=@ /\ (choice[i]#"commit" \/ (diskLost /\ rt.got[i]={}))]
(* Mutation "successor-commit": the successor chooses for an old lifetime. *)
XOldCommit(i,z) ==
    /\ (Bug="successor-commit" /\ XOld(i,z) /\ rt.rep[i]=1 /\ Restaged(i) /\ learned[i]>=1 /\ Matching(i)) = TRUE
    /\ XWrite(i,2,2,"commit")
    /\ rt' = [rt EXCEPT !.from[i]=z, !.level[i]=2, !.says[i]="commit", !.by[i]=z, !.rep[i]=2]
XRetain(i,l) ==
    /\ (Origin(i)#"X" \/ (l<=rt.level[i] /\ (~Revoked(rt.from[i]) \/ Bug="late-message")
                                      /\ rt.held[i] \in {0,rt.frag[i]+1})) = TRUE
    /\ Retain(i,l)
    /\ rt' = (IF Origin(i)#"X" THEN rt
              ELSE [rt EXCEPT !.held[i]=rt.frag[i]+1, !.got[i]=IF l>=2 THEN @ \cup {rt.says[i]} ELSE @])
(* X's disk is set back, or loses its synced end, and does not say so. It shows
   when the stream is next opened, so only after the old launch is excluded. *)
SetBack ==
    /\ (DiskNode="X" /\ ~diskLost /\ ~up["X"] /\ originFenced /\ inc["X"]<LastLaunch) = TRUE
    /\ \E i \in XOps: \E level \in 0..2:
         /\ (level<disk["X"][i]) = TRUE
         /\ disk' = [disk EXCEPT !["X"][i]=level]
    /\ diskLost' = TRUE
    /\ UNCHANGED <<grant, base, plan, status, choice, ram, sent, emitted, learned, stamp,
        selected, visible, view, backing, backingView, replied, acked, mapClosed, up,
        eligible, known, inc, pin, ramLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut,
        readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK, rt>>
    /\ UNCHANGED extVars
(* X returns again only if its last return was completed: A installed that launch, and
   every slot of the launches before it is published. Mutation "any-return" skips that. *)
ReturnsAgain == Bug="any-return" \/ inc["X"]=0 \/ (rt.phase=3 /\ \A i \in XOps: rt.launch[i]<inc["X"] => grant[i]<=visible)
XRestart ==
    /\ (~up["X"] /\ "X" \in known /\ inc["X"]<LastLaunch /\ ReturnsAgain) = TRUE
    /\ (OldActive /\ OwnerRunning /\ (originFenced \/ Bug="unexcluded")) = TRUE
    /\ up' = [up EXCEPT !["X"]=TRUE]
    /\ inc' = [inc EXCEPT !["X"]=@+1]
    /\ rt' = [rt EXCEPT !.phase=0, !.rep=[i \in Ops |-> 0], !.unres={},
              !.ack=IF Bug="unexcluded" THEN learned ELSE @]
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied, acked, mapClosed,
        eligible, known, pin, ramLost, diskLost, lossCut, lossSelected, originFenced,
        transition, excluded, reports, archive, frontier, projection, activated,
        dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply, readCut,
        readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars
(* The verified report, held in memory. Mutation "hidden-choice" shows a disk
   without the choices that are on it. *)
XReport ==
    /\ (up["X"] /\ "X" \notin eligible /\ rt.phase=0) = TRUE
    /\ LET levels == [i \in Ops |-> IF i \notin XOps THEN 0
                 ELSE IF Bug="hidden-choice" /\ disk["X"][i]>=2 THEN 0 ELSE disk["X"][i]]
       IN rt' = [rt EXCEPT !.phase=1, !.rep=levels, !.first=levels]
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied, acked, mapClosed,
        up, eligible, known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply,
        readCut, readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars
(* A's seal. A report below A's own statement is QUARANTINED: no step here.
   Mutation "short-seal" drops that comparison. *)
XSeal ==
    /\ (rt.phase=1 /\ OldActive /\ OwnerRunning /\ (LedgerAgrees \/ Bug="short-seal")) = TRUE
    /\ rt' = [rt EXCEPT !.phase=2, !.unres={i \in XOps: rt.rep[i]<2}]
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied, acked, mapClosed,
        up, eligible, known, inc, pin, ramLost, diskLost, lossCut, lossSelected,
        originFenced, transition, excluded, reports, archive, frontier, projection,
        activated, dependencyReady, retrySeen, conflictSeen, lateAck, readBeforeApply,
        readCut, readOnNewOwner, readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars
(* INSTALLING: the report is appended, the new launch is pinned, acceptances
   of the old one are void, and what the disk holds is sent again. A forgets
   the old launch's fragment of a grant that the report does not have, unless it
   holds a choice for it; its PREPARED receipt (ram) stays. Under
   "late-message" the old launch's message stays the one in flight. *)
XInstall ==
    /\ (rt.phase=2 /\ up["X"] /\ OldActive /\ OwnerRunning) = TRUE
    /\ eligible' = eligible \cup {"X"}
    /\ known' = known \ {"X"}
    /\ pin' = [pin EXCEPT !["X"]=inc["X"]]
    /\ learned' = [i \in Ops |-> IF Origin(i)="X" THEN 0 ELSE learned[i]]
    /\ rt' = [rt EXCEPT !.phase=3, !.inst=inc["X"],
              !.held=[i \in Ops |-> IF i \in rt.unres /\ rt.rep[i]=0 /\ ram[i]<=1 THEN 0 ELSE @[i]],
              !.from=[i \in Ops |-> IF i \in XOps /\ Bug#"late-message" THEN inc["X"] ELSE @[i]],
              !.level=[i \in Ops |-> IF i \in XOps /\ Bug#"late-message" THEN rt.rep[i] ELSE @[i]],
              !.says=[i \in Ops |-> IF i \in XOps /\ rt.rep[i]<2 /\ Bug#"late-message" THEN "none" ELSE @[i]]]
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted, stamp,
        selected, visible, view, backing, backingView, replied, acked, mapClosed, up,
        inc, ramLost, diskLost, lossCut, lossSelected, originFenced, transition,
        excluded, reports, archive, frontier, projection, activated, dependencyReady,
        retrySeen, conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner,
        readOK, publishOK, selectionOK, recoveryOK>>
    /\ UNCHANGED extVars
(* A successor is lost too, at any of its steps. X returns again only under
   ReturnsAgain; else what it left open stays open and keeps its slot. *)
XLoseAgain ==
    /\ (up["X"] /\ inc["X"]>=1) = TRUE
    /\ up' = [up EXCEPT !["X"]=FALSE]
    /\ eligible' = eligible \ {"X"}
    /\ originFenced' = FALSE
    /\ UNCHANGED <<grant, base, plan, status, choice, disk, ram, sent, emitted, learned,
        stamp, selected, visible, view, backing, backingView, replied, acked, mapClosed,
        known, inc, pin, ramLost, diskLost, lossCut, lossSelected, transition, excluded,
        reports, archive, frontier, projection, activated, dependencyReady, retrySeen,
        conflictSeen, lateAck, readBeforeApply, readCut, readOnNewOwner, readOK,
        publishOK, selectionOK, recoveryOK, rt>>
    /\ UNCHANGED extVars
RouteNext ==
    \/ \E i \in Ops: \/ Grant(i) /\ rt' = [rt EXCEPT !.launch[i]=IF Origin(i)="X" THEN inc["X"] ELSE 0]
                     \/ Origin(i)#"X" /\ (Stage(i) \/ Commit(i) \/ Decline(i)) /\ UNCHANGED rt
                     \/ (Emit(i) \/ Deliver(i) \/ Select(i) \/ Reply(i)) /\ UNCHANGED rt
                     \/ Result(i) /\ (Origin(i)#"X" \/ rt.launch[i]=inc["X"] \/ rt.rep[i]>=2)
                          /\ rt' = (IF Origin(i)="X" THEN [rt EXCEPT !.from[i]=inc["X"], !.level[i]=3] ELSE rt)
                     \/ \E l \in 1..3: XRetain(i,l)
                     \/ \E z \in 0..LastLaunch: \/ XCandidate(i,z) \/ XStage(i,z) \/ XCommit(i,z)
                                                \/ XDecline(i,z) \/ XRestage(i,z)
                                                \/ XOldDecline(i,z) \/ XOldCommit(i,z)
    \/ (\E n \in Nodes: Apply(n) \/ LearnLoss(n)) /\ UNCHANGED rt
    \/ (\E i \in Ops, n \in Nodes: AsyncPersist(i,n)) /\ UNCHANGED rt
    \/ (\E d \in Domains: ViewBarrier(d) \/ Read(d)) /\ UNCHANGED rt
    \/ (Publish \/ CloseWritableMap \/ LoseRAM \/ FenceOrigin) /\ UNCHANGED rt
    \/ SetBack \/ XRestart \/ XReport \/ XSeal \/ XInstall \/ XLoseAgain
(* A never holds a choice X's history does not have, a DECLINE never overrides
   a durable COMMIT, and only a grant's own launch COMMITs it. *)
RouteSafety == /\ rt.ok
               /\ \A i \in Ops: /\ rt.got[i] \subseteq {choice[i]}
                                /\ (choice[i]="commit" => rt.by[i]=rt.launch[i])
(* How the route gets there, stronger than what Safety needs. The successor makes
   a fragment only where neither the disk nor any report of the attempt has a
   frame for the grant, and a DECLINE only behind exactly one fragment: its own
   if the report has none, else the reported one. The fragment that A holds is
   the one that a retained choice names. *)
RouteStrict == /\ rt.strict
               /\ \A i \in Ops: rt.got[i]#{} => rt.held[i]=rt.frag[i]+1

BaseNext ==
        \/ \E i \in Ops: Grant(i) \/ Stage(i) \/ Emit(i) \/ Deliver(i)
                  \/ Commit(i) \/ Decline(i) \/ Select(i) \/ Result(i) \/ Reply(i)
                  \/ \E l \in 1..3: Retain(i,l)
        \/ \E n \in Nodes: Apply(n) \/ LearnLoss(n) \/ Exclude(n) \/ Report(n) \/ SaveRAM(n) \/ RecoverReporter(n)
        \/ \E i \in Ops, n \in Nodes: AsyncPersist(i,n)
        \/ \E d \in Domains: ViewBarrier(d) \/ Read(d)
        \/ \E i \in Ops, exact \in BOOLEAN: Retry(i,exact)
        \/ Publish \/ CloseWritableMap \/ FetchDependency \/ LoseRAM \/ LoseDisk
        \/ FenceOrigin \/ RestartOrigin \/ ReconcileOrigin \/ BeginTransition \/ TransferProjection \/ Activate
        \/ RebootAll \/ ApplyNew \/ PromoteMax \/ InstallPartner \/ ReturnA \/ ClassifyReturn
        \/ CatchUpReturn \/ Failback \/ AcceptLoss \/ RestoreRegistry
        \/ \E n \in Nodes: Materialize(n)
        \/ \E i \in Ops: OldRequest(i)
Next == IF Route THEN RouteNext ELSE BaseNext /\ UNCHANGED rt
Spec == Init /\ [][Next]_vars
(* RC06 safety. Only an accept-loss generation may exclude slots and an
   excluded slot is never selected (AcceptLoss leaves its choice untouched);
   no old-generation identity is ever admitted after a loss; a returned former
   A never serves by itself; its divergent suffix stays preserved and
   unadopted. *)
ExtSafety == /\ extOK
             /\ (lostOps#{} => gen=1 /\ lostOps \cap Range(selected)={})
             /\ (activated => serving#"A")
             /\ \A i \in divergent: disk["A"][i]=1 /\ choice[i]="decline"
ResultCorrect(i) == IF choice[i]="decline" THEN status[i]="NO_EFFECT"
                    ELSE status[i]=Outcome(i,Expected(grant[i]-1)).result
Safety == /\ selectionOK /\ publishOK /\ readOK /\ recoveryOK
          /\ visible<=Len(selected)
          /\ view=Expected(visible)
          /\ Cardinality(Range(selected))=Len(selected)
          /\ \A k \in 1..Len(selected): grant[selected[k]]=k
          /\ \A n \in Nodes: backing[n]<=Len(selected)
          /\ \A i \in replied \ lostOps: i \in Range(selected) /\ grant[i]<=visible /\ ResultCorrect(i)
          /\ ExtSafety
          /\ RouteSafety
          /\ \A i \in Granted: base[i]=grant[i]-1
          /\ \A i,j \in Granted: i=j \/ grant[i]#grant[j]
(* Reachability checks are expected WitnessAbsent failures, never safety proofs. *)
WitnessReached ==
    CASE Witness="served" -> visible=MaxOps /\ readBeforeApply /\ (\A d \in Domains: readCut[d]=MaxOps) /\ Cardinality(replied)=MaxOps /\ \A i \in Ops: choice[i]="commit"
      [] Witness="append-order" -> Scenario="append" /\ visible=2 /\ selected= <<2,1>> /\ view.bytes= <<"b","b","a","a">> /\ status[2]=0 /\ status[1]=2 /\ retrySeen
      [] Witness="truncate" -> Scenario="truncate" /\ visible=3 /\ view.bytes= <<"a","X","0","0">> /\ readBeforeApply
      [] Witness="permission" -> Scenario="chmod" /\ selected= <<1,2>> /\ visible=2 /\ status[2]="EACCES" /\ choice[1]="commit" /\ choice[2]="commit"
      [] Witness="decline" -> visible=MaxOps /\ choice[1]="decline" /\ status[1]="NO_EFFECT" /\ choice[2]="commit"
      [] Witness="staged-hidden" -> visible=1 /\ Current#{} /\ readBeforeApply
      [] Witness="late-ack" -> lateAck /\ OwnerOrigin /\ 1 \in Range(selected) /\ choice[1]="commit" /\ visible>=grant[1] /\ ~up["B"]
      [] Witness="loss-gap" -> ramLost /\ diskLost /\ \E i \in Range(selected): choice[i]="commit" /\ ~HasSource(i,2) /\ ram[i]=0
      [] Witness="unknown" -> Len(selected)>0 /\ replied={} /\ retrySeen /\ conflictSeen
      [] Witness="restart" -> inc["X"]=1 /\ "X" \in eligible /\ visible=MaxOps
      [] Witness="blocked-survey" -> transition /\ excluded=Nodes /\ ~CompleteSurvey /\ "X" \notin reports /\ ~frontier /\ \E i \in Granted: Origin(i)="X" /\ choice[i]="commit"
      [] Witness="recovery" -> activated /\ Transition="crash" /\ ramLost /\ inc["A"]=1 /\ readOnNewOwner /\ visible=MaxOps /\ lossCut=SeedVisible /\ lossSelected=SeedSelected /\ \A i \in Ops: choice[i]="commit" /\ disk["B"][i]=3 /\ disk["C"][i]=3
      [] Witness="closed-absence" -> activated /\ ramLost /\ inc["A"]=1 /\ readOnNewOwner /\ lossCut=1 /\ choice[2]="decline" /\ disk["X"][2]=1
      [] Witness="closed-decline" -> activated /\ ramLost /\ inc["A"]=1 /\ readOnNewOwner /\ lossCut=1 /\ choice[2]="decline" /\ disk["X"][2]=2
      [] Witness="handoff" -> activated /\ Transition="handoff" /\ visible=MaxOps /\ readBeforeApply /\ readOnNewOwner /\ \A i \in Ops: choice[i]="commit" /\ disk["C"][i]=0
      [] Witness="equivalent" -> activated /\ diskLost /\ "X" \notin reports /\ frontier /\ \E i \in Granted: Origin(i)="X" /\ choice[i]="commit"
      [] Witness="pair-choice" -> activated /\ PairA="C" /\ marker /\ readOnNewOwner /\ held=Pair /\ visible=MaxOps
      [] Witness="partner" -> partner="C" /\ marker /\ visible=MaxOps /\ \E i \in Range(selected): Origin(i)="A" /\ choice[i]="commit"
      [] Witness="return" -> ret="replica" /\ ALostRAM /\ divergent#{} /\ readOnNewOwner /\ backing["A"]=Len(selected)
      [] Witness="reboot" -> activated /\ Transition="reboot" /\ Len(bootOrder)=4 /\ bootOrder[4]="A" /\ readOnNewOwner /\ visible=MaxOps
      [] Witness="loss" -> gen=1 /\ lostOps#{} /\ regGen=0 /\ idRefused /\ readOnNewOwner
      [] Witness \in {"unstaged","unstaged-accepted"} -> visible=MaxOps /\ (Witness="unstaged-accepted" => rt.seen) /\ \E i \in Ops: rt.launch[i]=0 /\ rt.frag[i]=1 /\ rt.by[i]=1 /\ choice[i]="decline" /\ status[i]="NO_EFFECT" /\ i \in replied
      [] Witness="unstaged-lost" -> ~up["X"] /\ inc["X"]=1 /\ originFenced /\ visible=1 /\ \E i \in XOps: rt.launch[i]=0 /\ rt.frag[i]=1 /\ rt.first[i]=0 /\ disk["X"][i]=1 /\ choice[i]="none" /\ i \in Current
      [] Witness="twice" -> visible=MaxOps /\ \E i \in Ops: rt.launch[i]=1 /\ rt.frag[i]=2 /\ rt.by[i]=2 /\ choice[i]="decline" /\ status[i]="NO_EFFECT" /\ i \in replied
      [] Witness="twice-late" -> visible=MaxOps /\ inc["X"]=2 /\ "X" \in eligible /\ \E i \in Ops: rt.launch[i]=0 /\ rt.frag[i]=1 /\ rt.by[i]=1 /\ i \in replied
      [] Witness="unstaged-short" -> diskLost /\ rt.phase=1 /\ ~LedgerAgrees /\ \E i \in XOps: rt.rep[i]=0 /\ choice[i]="commit" /\ ram[i]=2
      [] OTHER -> FALSE
WitnessAbsent == ~WitnessReached
=====================================================================

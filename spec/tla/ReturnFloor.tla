----------------------------- MODULE ReturnFloor -----------------------------
(* Node C comes back with its data while A forgets what a checkpoint covers     *)
(* (docs/spec/Takeover/20-return-above-a-floor.md). One stream: C's. A write is *)
(* two frames, "open" (fragment and choice) and "result"; A publishes a slot    *)
(* when C called its result durable. A keeps the frames of the newest retired   *)
(* slot and of all later ones; below that it keeps the floor: a position and    *)
(* the digest of C's stream up to there, taken from A's own copy.               *)
(* A digest is the prefix itself: equal digests mean equal prefixes.            *)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS MaxSlot, MaxLaunch, MaxFaults,
          Mutation   \* "none", or the rule that a negative profile leaves out

VARIABLES disk,      \* C's journal, synced
          tail,      \* written by C, not synced: a crash may keep a prefix of it
          stated,    \* how far C called its stream durable (A's memory)
          copy,      \* A's copy of C's stream, on A's disk
          known,     \* what A remembers: position -> frame
          floor,     \* [at |-> position, digest |-> prefix]
          frozen,    \* A gave the floor to a returning C, and moves it no more
          given,     \* the floor that the returning C got
          published, \* the newest published slot
          launch,    \* of C
          state,     \* "up", "down", "asked", "out"
          faults,
          truth,     \* ghost: what C called durable, or A made of the open slot
          last       \* ghost: what the last return did
vars == <<disk, tail, stated, copy, known, floor, frozen, given, published, launch, state, faults, truth, last>>

Frame(s, k) == [slot |-> s, kind |-> k, by |-> launch]
Report == [slot |-> 0, kind |-> "report", by |-> launch + 1]
Damaged == [slot |-> 0, kind |-> "damaged", by |-> 0]
Prefix(s, n) == SubSeq(s, 1, n)
IsPrefix(s, t) == Len(s) <= Len(t) /\ Prefix(t, Len(s)) = s
Min(a, b) == IF a < b THEN a ELSE b
NoFloor == [at |-> 0, digest |-> <<>>]
Open == published + 1
Extend(f, n, x) == [i \in DOMAIN f \cup {n} |-> IF i = n THEN x ELSE f[i]]
All == disk \o tail

Init == /\ disk = <<>> /\ tail = <<>> /\ stated = 0 /\ copy = <<>> /\ known = <<>>
        /\ floor = NoFloor /\ frozen = FALSE /\ given = NoFloor
        /\ published = 0 /\ launch = 1 /\ state = "up" /\ faults = 0 /\ truth = <<>> /\ last = "none"

\* C writes the next frame. It goes to A at once; only DURABLE says that it is synced.
\* The next slot begins once A has published this one.
Write == /\ state = "up" /\ Len(tail) = 0 /\ Open <= MaxSlot
         /\ Len(disk) > 0 => ~(disk[Len(disk)].kind = "result" /\ disk[Len(disk)].slot = Open)
         /\ LET opened == Len(disk) > 0 /\ disk[Len(disk)].kind = "open" /\ disk[Len(disk)].slot = Open
                f == Frame(Open, IF opened THEN "result" ELSE "open")
            IN /\ tail' = <<f>>
               /\ known' = Extend(known, Len(disk) + 1, f)
         /\ UNCHANGED <<disk, stated, copy, floor, frozen, given, published, launch, state, faults, truth, last>>

Sync == /\ state = "up" /\ tail # <<>>
        /\ disk' = All /\ tail' = <<>>
        /\ UNCHANGED <<stated, copy, known, floor, frozen, given, published, launch, state, faults, truth, last>>

\* A takes C's DURABLE, and publishes the slot if it is for a result.
Durable == /\ state = "up" /\ stated < Len(disk)
           /\ stated' = Len(disk) /\ truth' = disk
           /\ published' = IF disk[Len(disk)].kind = "result" THEN disk[Len(disk)].slot ELSE published
           /\ UNCHANGED <<disk, tail, copy, known, floor, frozen, given, launch, state, faults, last>>

Deliver == /\ state = "up" /\ Len(copy) < Len(disk)
           /\ copy' = Append(copy, disk[Len(copy) + 1])
           /\ UNCHANGED <<disk, tail, stated, known, floor, frozen, given, published, launch, state, faults, truth, last>>

First(k) == CHOOSE i \in DOMAIN known : known[i].slot = k /\ \A j \in DOMAIN known : known[j].slot = k => i <= j
Has(k, kind) == \E i \in DOMAIN known : known[i].slot = k /\ known[i].kind = kind

\* A checkpoint at slot k: A read its copy up to k's result in this very pass.
Retire(k) == LET at == First(k) - 1 IN
             /\ k \in 2..published /\ Has(k, "open") /\ Has(k, "result")
             /\ at > floor.at
             /\ (frozen => Mutation = "thaw")
             /\ Mutation = "nocopy" \/ \E i \in 1..Len(copy) : copy[i].slot = k /\ copy[i].kind = "result"
             /\ floor' = [at |-> at, digest |-> IF Mutation = "nocopy" THEN [i \in 1..at |-> truth[i]] ELSE Prefix(copy, at)]
             /\ known' = [i \in {j \in DOMAIN known : j > at} |-> known[i]]
             /\ UNCHANGED <<disk, tail, stated, copy, frozen, given, published, launch, state, faults, truth, last>>

\* The disk keeps some of the unsynced frames.
Crash == /\ state = "up" /\ launch < MaxLaunch
         /\ \E n \in 0..Len(tail) : disk' = disk \o Prefix(tail, n)
         /\ tail' = <<>> /\ state' = "down"
         /\ UNCHANGED <<stated, copy, known, floor, frozen, given, published, launch, faults, truth, last>>

\* The disk of C loses its end, or a frame anywhere is another one.
Fault == /\ state = "down" /\ faults < MaxFaults /\ Len(disk) > 0
         /\ \/ \E n \in 0..Len(disk) - 1 : disk' = Prefix(disk, n)
            \/ \E i \in 1..Len(disk) : disk' = [disk EXCEPT ![i] = Damaged]
         /\ faults' = faults + 1
         /\ UNCHANGED <<tail, stated, copy, known, floor, frozen, given, published, launch, state, truth, last>>

\* A shut the old launch out, and tells the new one its floor.
Ask == /\ state = "down"
       /\ state' = "asked" /\ frozen' = TRUE /\ given' = floor
       /\ UNCHANGED <<disk, tail, stated, copy, known, floor, published, launch, faults, truth, last>>

\* What C can say: that the frames up to the floor are the ones of the digest, and
\* the frames behind it. In "cfloor" C names a floor of its own and nobody compares.
Said == IF Mutation = "cfloor" THEN [at |-> Min(given.at, Len(disk)), digest |-> Prefix(disk, Min(given.at, Len(disk)))] ELSE given
Agrees == \/ Mutation \in {"nodigest", "cfloor"}
          \/ Len(disk) >= given.at /\ Prefix(disk, given.at) = given.digest
Above == {i \in DOMAIN disk : i > Said.at}
\* A's check. Every frame behind the floor is one that A knows, and A knows no other one
\* but the last, which C may never have saved: it never called it durable, and A did not
\* publish it, nor take it from a return. A's copy may have
\* more than C called durable: it must not have more than C has. Only its end is compared;
\* the frames before are ones that A compares anyway, or below the floor.
CopyEnds == IF Len(copy) = 0 THEN TRUE ELSE Len(copy) <= Len(disk) /\ disk[Len(copy)] = copy[Len(copy)]
Accepts == /\ Agrees
           /\ (Mutation \in {"thaw", "cfloor"} \/ Said = floor)
           /\ (Mutation = "stated" \/ Len(disk) >= stated)
           /\ (Mutation = "statedabove" /\ stated > 0 => stated \in Above) \* wrong: a return can end the floor's slot
           /\ (Mutation = "copyend" \/ CopyEnds)
           /\ \A i \in Above : \/ i \in DOMAIN known /\ known[i] = disk[i]
                               \/ Mutation = "thaw" /\ i \notin DOMAIN known
           /\ \A i \in DOMAIN known : i > Said.at /\ i \notin DOMAIN disk =>
                                    i = Len(disk) + 1 /\ (Mutation = "stated" \/ (i > stated /\ known[i].slot > published))

\* The frames that end the open slot: nothing if none was granted a frame.
Ends == LET n == Len(disk) IN
        IF n > 0 /\ disk[n].kind = "open" /\ disk[n].slot = Open
        THEN <<[slot |-> Open, kind |-> "result", by |-> launch + 1]>> ELSE <<>>
Return == /\ state = "asked" /\ Accepts
          /\ LET s == disk \o <<Report>> \o Ends IN
             /\ disk' = s /\ truth' = truth \o [i \in 1..Len(s) - Len(truth) |-> s[Len(truth) + i]]
             /\ known' = [i \in {j \in DOMAIN known : j <= Len(disk)} \cup (Len(disk) + 1)..Len(s) |-> IF i <= Len(disk) THEN known[i] ELSE s[i]]
             /\ published' = IF s[Len(s)].kind = "result" THEN s[Len(s)].slot
                             ELSE IF Len(disk) > 0 /\ disk[Len(disk)].kind = "result" THEN disk[Len(disk)].slot ELSE published
             /\ last' = IF floor.at = 0 THEN "whole" ELSE IF Ends # <<>> THEN "open" ELSE IF launch > 1 THEN "again" ELSE "floor"
          /\ launch' = launch + 1 /\ state' = "up" /\ frozen' = FALSE /\ given' = NoFloor
          /\ UNCHANGED <<tail, stated, copy, floor, faults>> \* no DURABLE names what a return wrote

\* A failed return is final.
Refuse == /\ state = "asked" /\ ~Accepts
          /\ state' = "out" /\ last' = "refused"
          /\ UNCHANGED <<disk, tail, stated, copy, known, floor, frozen, given, published, launch, faults, truth>>

Next == Write \/ Sync \/ Durable \/ Deliver \/ (\E k \in 2..MaxSlot : Retire(k)) \/ Crash \/ Fault \/ Ask \/ Return \/ Refuse
Spec == Init /\ [][Next]_vars
\* The profiles without a witness do not tell states apart by what the last return did.
View == <<disk, tail, stated, copy, known, floor, frozen, given, published, launch, state, faults, truth>>

\* A C that A serves with has everything it ever called durable, in the right order.
NothingLost == state = "up" => IsPrefix(truth, disk)
\* What A forgot is on A's own disk, and it is what C called durable.
FloorHeld == IsPrefix(floor.digest, copy) /\ IsPrefix(floor.digest, truth) /\ Len(floor.digest) = floor.at
\* A copy never holds what an admitted C lacks: the next launch goes on behind it.
CopyFits == state = "up" => IsPrefix(copy, disk)
\* No undamaged C is refused: what A knows is enough for every return.
NoFalseRefusal == state = "out" => faults > 0
\* The frames of A's newest retired slot stay, so A can check from there on.
KnownAbove == \A i \in 1..Len(truth) : i > floor.at => i \in DOMAIN known /\ known[i] = truth[i]
Safety == FloorHeld /\ KnownAbove /\ CopyFits /\ NothingLost /\ NoFalseRefusal

NoFloorReturn == last # "floor"
NoSecond == last # "again"
NoOpen == last # "open"
NoRefusal == ~(last = "refused" /\ floor.at > 0 /\ Len(disk) > floor.at /\ \A i \in DOMAIN disk : i > floor.at => disk[i].kind # "damaged")
=============================================================================

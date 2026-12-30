# Ownership, fencing and takeover, part 11: the broker process

> **What:** part 11 of [Ownership, fencing and takeover](../Takeover.md), moved on 2026-12-24 from
> [Takeover in the real daemon](../../design/Takeover-in-the-daemon.md): the process that runs the fence broker, before it is built, and its first two commands (`mb5` step 8);
> and what a node does with the broker's answers (`C3`, task `ad5` T10), which a daemon asks only with [two keys](19-the-successor.md#the-keys-of-a-whole-takeover).
> **When:** before building, reviewing or running either. **Sections:** The broker process, before it is built; C3 at the node. This summary is not normative; the text below decides.

## The broker process, before it is built

Step 8 of [mb5](09-v1-authority-and-fence.md#broker-state-machine-sn19). **Proposal of 2026-12-24, its three open points decided below. Built are only the two commands of the first slice; neither has run on f3.**
While it holds the store no guest starts ([limits](../Fence-store.md#limits)). So it is a command that ends, not a service: one operation per run.

**At its start,** in this order. Until step 4 it takes no lock, reads no key and writes nothing, so a wait costs nothing: guests start,
and the [120 s of a recorded exit](../Fence-store.md#looks-and-ends) do not run yet, because they count from `New`.

1. **Clock.** It must be synchronized by the kernel's own word, which must also put the largest possible error at 1 s or less, and not be earlier than the newest time in the records. Else it refuses.
   The limit (`maxClockError`) is provisional: a healthy `ntpd` that polls rarely can pass it for a while, which only makes the run refuse. A day of readings on f3 decides it (Q3).
   FreeBSD's kernel goes on saying *synchronized* after its source is gone; only its `maxerror` grows, by 0.5 ms a second, so a lost source is noticed after about half an hour. **What neither can see:** a clock
   that somebody set by hand, for state and `maxerror` stay as they are. The comparison with the newest time in the records stays the guard for that, and a small step, or one forward, passes it.
   A clock that is behind makes one refusal final (`TestAClockThatIsBehindMakesOneRefusalFinal`). If the
   records are ahead because the clock was wrong when they were written, a flag says so; the operations begun then end at once. *Measured* on FreeBSD 15.1 in a VM: *not synchronized* after a boot without `ntpd` and for more than 150 s
   while it settled (`maxerror` 16 s), then 12 ms; still *synchronized* after `ntpd` stopped and after `date` set the clock back an hour. On f3 `ntpd` runs, with 131 ms.
2. **Store,** read without a lock by `filestore.Read` and `CheckRecords`, never through a `Broker`, which would write an incident. Damage or a newer build's record: it refuses
   and names it. Damage counts only if it is still there [with the broker stopped](../Fence-store.md#reading-beside-the-broker). Required are the plans of the **recorded exits** only: every other operation ends
   without its plan. Damage is looked for at every enrolled guest and at every other one with an open operation. **Guest by guest** (P4): records of one guest that contradict each other, a lost
   plan, a recorded exit that must wait, and an operation accepted under another allowlist or policy are obstacles of that guest. The run names them, leaves that guest alone with all its operations, for the broker ends by guest (Q1), and ends the others; it refuses to start only if
   nothing else is open. A clock, a plans file or a store that cannot be read at all refuses for all. `EndExpired` never completes an exit under another allowlist or policy. The operator puts the old allowlist back; the policy is part of the build, so only the build that accepted the operation can end it. `New` wants one plan at least, so the plans file must hold one, of any approved run.
3. **Inventory and Authorizer,** only if a recorded exit **without a stored proof** is open or a request is to be submitted: both must answer, and the inventory must be of that run.
   It waits, says for what, and ends when the operator ends it. A readable document can still refuse the request; the 120 s are for that.
   To end an exit whose documents never come back, the operator says so with a flag of its own; it then ends UNKNOWN after its 120 s.
   The flag does not help if the exit's **plan** is lost: nothing ends that exit, and its guest stays blocked until the same plan is back.
4. **Lock,** then steps 1 **and** 2 again under it, because the clock may have lost its source and the store may have changed while step 3 waited, and **once more the look for a recorded exit without a stored proof**. If there is one that step 3 did not
   wait for, it gives the lock back and begins again at step 3 (the first slice refuses): `New` would start its 120 s. Only then key, `New` and `EndExpired`, before anything else.

After that it submits its one request, if it has one, and calls `EndExpired` every 10 s while an operation is open that it can end. On `ErrOpen` it sends the same bytes again, at the same pace.
It ends when nothing is open **that it can end**, releases the lock and names what stays: records that contradict each other never close, and holding the store beside them would keep all three guests down. If it is killed, the next run goes on; until then every launch of that guest stays refused.

**Who may call it:** root on f3, by hand, on the command line. No socket, no network, no node, no daemon in a guest, no timer and no start script of f3. The
request, the plan and the enrolment are files that the operator names. How the calls of `C3` travel between the controller's node and here is built and not wired: `internal/recovery/exclusion/brokerfiles`, one file per ask and one per answer, which a person or a script carries. `broker-run` does not read them yet. The command line must not name a
guest: the helper would count the process as that guest, and no exit could be proven. A second run is refused by the lock.

**What it refuses,** besides what the broker refuses already:

- any start that fails step 1, 2 or 4;
- a new request while an operation of any guest is open: that one is ended first;
- a new request while the [launch guard](../Fence-store.md#closing-the-open-paths) is not closed for every enrolled guest. Without 5c it can only refuse;
- a plan or request with a role, view or guest that the inventory does not show, and an Authorizer that is missing. Today there is none, so it can submit nothing;
- to print or copy the key, to repair the store, to retry with other bytes, and to stop by any way but the graceful one.

Recovery grants, `GiveUpProof` and `RecordedStop` are commands of their own, later; each needs a review.

**First slice, without any power action,** in two commands.

- **Built:** [`hfs-fence broker-show`](../../lab/Fence-store.md#what-is-open) `-store DIR -copy DIR`. It looks once, never waits, never refuses for the clock, and prints each open operation, its
  time left, what a run would do, which run's plan a recorded exit needs, and why a run would refuse. It needs no plans file.
- **Built, not run on f3:** `hfs-fence broker-end -store DIR -copy DIR -plans FILE -apply`; without `-apply` it does nothing. It does steps 1, 2 and 4 and calls `EndExpiredOf` for each guest with an open operation that it can end, until there is none.
  It ends what is over without a recorded exit. **A recorded exit without a stored proof it never touches**, because no Authorizer exists that could say yes, and a run would lose its proof: the 120 s of an exit
  count from the start of each broker, and only a call about its guest can end it. If there is nothing that it can end, it takes no lock and opens no key. It looks at the clock, the records and the plans again before and after each round.
- **What ended is always printed**, also beside an error. What a look refuses stays open, but **a call itself may end an operation early:** if the clock goes back, below the start of the operation, between the look and the
  call, the broker ends it UNKNOWN before its 120 s. That end is final and harmless: this command can end such an operation only UNKNOWN, and a new request can still prove the end of the guest. If a call about
  one guest fails, the run leaves that guest alone from then on and goes on with the others. It exits with 0 only if nothing is open and nothing is wrong.
- **Not in it:** the flag of step 1 for records from a clock that was ahead. Until it is built such a guest waits until the time has caught up. That is the safe side.
- Such an exit stays on purpose, and its guest stays down. Nothing is lost, and without `Submit` no exit can arise.
  **So the Authorizer and the flag of step 3 must be built before `Submit`.**
- **An exit whose proof is stored it completes** (decided 2026-12-24 under the owner's delegation; the owner may override). A look had said yes before the proof was stored, only the last step is
  missing, and `EndExpired` does it without another look. It needs the exit's plan; without it the command refuses in step 2. *Stored* means exactly the bytes that the broker would sign
  (`OpenOperations`); any other proof does not count. If the bytes under its name are damaged, nothing ends and nothing is written ([damaged proof](../Fence-store.md#record-checks)).
- Its `Executor` answers an error to `Stop` and `Observe`, and the command never makes the one of the local helper. It has no `Submit`, no grant and no request file.
- **The plans file** is strict JSON, root's and writable by nobody else: `{"plans":[{"run":UUID,"recovery":UUID,"form":1,"plan_sha256":HEX,"targets":[{"vm":UUID,"collateral":[{"kind":"mount","subject":UUID}]}]}]}`.
  A plan of form 2 has `"plan_object":{"kind":2,"length":N,"sha256":HEX}` in place of `plan_sha256`. Kinds are `sequencer`, `partner`, `replica`, `etcd`, `mount` and `workload`. Nothing writes this file yet: that is step 7.
- Tests (`end_test.go`), with fakes and real files: no call reaches the executor at any step of any operation; a clock not
  synchronized, behind the records, or set back during the run; a kill at each write; two runs at once; a guard that waits meanwhile; a recorded exit, also one that
  comes between step 2 and the lock, is still there afterwards; one with a stored proof is completed without a look; a lost plan; another allowlist; records that contradict each other.
- It proves the start, the lock and the end of a run. It proves nothing about a stop. Next come the Authorizer and the flag, then `Submit` over a fake helper; a real stop only after 5c, in a lab window.

**Decided 2026-12-24 by the owner:** (a) no service and no start at boot, so after a reboot of f3 a person has to run it before a guest with an
open operation starts; (b) how long to wait in step 3: without limit; (c) a clock that the kernel does not call synchronized: refuse, with no flag for that. The price:
without a time source on f3 a guest with an open operation stays down.

## C3 at the node

T10 of `ad5`, built 2026-12-30, off without [two keys](19-the-successor.md#the-keys-of-a-whole-takeover): `internal/recovery/exclusion`, with a stored place in
`participant` (`ask_broker.go`, `floor_store.go`) and its side of the controller in `takeover/exclude.go`. It enforces the
[duties 1 to 6](../../design/Takeover-in-the-daemon.md#what-the-node-owes-the-brokers-answers) of the node.
*Decided under the owner's delegation, the safest default each time; the owner may override.*

1. **Only what the broker signed closes a launch that did not answer.** There is no way round it: no force, no word of a person that a guest is off, no timeout. A broker that is away, silent or refuses is `WAITING(close:<node>)`, and a stop that nobody approved `WAITING(approval:<node>)`.
2. **The recorded stop is asked for first,** for every guest launch, in the first attempt too: it stops nothing. A stop is ordered only if the broker itself says that it recorded none of this launch. Silence never says that.
3. **Bytes first.** A question and a request are each a record in the log of the asks before they leave, and what the broker signed is one before it counts. A nonce that any attempt in that log used is refused. A question gets one answer, and only the last one about a launch can get it. A question is sent once; if its answer is lost, another one is asked, more and more slowly (30 s to 1 h, 1024 for a launch in one attempt). A request is sent again as it is until the broker says how it ended.
4. **A further INTENT for each request.** Whether a stop is needed is known only after the question, so the first INTENT of `C3` may name no bytes. A request is stored in one call of the step, the INTENT that names it and all before it is synced, and only a later call sends it. A question is in no INTENT: it has no effect.
5. **After `UNKNOWN`,** the broker's own word, comes the question again, and then a request with a new nonce and an approval of its own. The approval of the stop before is refused.
6. **The pair is never stopped.** A stop is only ever ordered for the node outside the pair. An old launch of B or C is closed by a recorded stop alone, and such launches come first, so that A is not stopped for an attempt that cannot go on. **If an old launch ran in the very guest in which the pair lives, the attempt waits:** a daemon that was started again in its guest needs a stop of that guest, and then another attempt. If B's or C's own launch has no join record, nobody is stopped.
7. **Two launches of one guest** are proven each for itself. If neither has a recorded stop, only one can still run, and nobody can show how the other one ended: no stop is ordered. If the end of the first is proven by a recorded stop, its own request, whose answer was lost, is not open any more, and the second one gets a request of its own.
8. **Which launches there were** comes from the join records of all nodes and the creators of the frames in the own journals. One that cannot be read, A or B without a record, or a creator without one is an error, and `C3` and `C4` wait with `discovery`, as they do for a launch that a node told of and no record has. Such a launch held every later attempt; once its record is there, `C3` covers it.
9. **An attestation** counts if the request in it is byte for byte the stored one, it is signed by the key of the own allowlist, its guard is current at the first check (the broker is asked) and it is not below the floor. If the guard went on since, or it is of no higher revision than the floor, a recorded stop is asked for instead, against the same floor: an attestation has no history, so at the revision of the floor it can be true and cannot show it. That happens behind a stop that ended `UNKNOWN`, as the next one of that launch revokes nothing anew. `C4` checks the bytes again and asks nobody: the question before `V1` is T12's.
10. **The floor** is kept as the very bytes that the broker signed, for each guest, in `fence-floor-v1/<cluster>/<vm>/` of the control root and so outside the attempts. It is synced at **both nodes of the pair** before a proof counts, and the higher of their two is used. Any two pairs of three nodes have a node in common, so the next attempt finds it.
11. **A lost floor** is `WAITING(floor-lost:<node>)`: never written, damaged, or signed by another key. It can be taken only from **both** other nodes, the higher one (`FloorStore.Settle`), and never over damage, which a person moves away first. For a guest that is new to all three, a person says so once. A node that does not say its floor is `floor-unknown:<node>`, two that contradict each other `floor-conflict:<node>`.

**What it cannot see.** A floor directory that was put back whole to an earlier state, at every node of the next pair that had the floor: one node is enough if the other one of that pair never had it. A view that the broker's inventory has in A and no record names: it ends with the guest, but it gets no record of its close, and the next attempt's recorded stop is refused for it. A request that the broker refuses for good stays open: the attempt waits, and a person gives a new command.

**A launch that is open behind `C3`,** as when the guest of A was started again between its proof and `C4`: `C3` is over for its node, and nobody asks about it any more. `C4` then waits with `WAITING(open-after-C3:<node>)` and names the launch, and a person gives a new command. It is a name of its own, as a broker that answers does not end this wait. `C3` has one too, `WAITING(new-command:<node>)`: the broker was asked 1024 times about the launch, or the launch ran in the guest in which the pair lives. For both the status says in `needs` what a person does; for every other wait it says that the attempt tries again by itself.

**A guest that ended by itself, as by a power cut, before anybody had its end recorded,** cannot be proven once a later launch runs. So an old B or C has to be stopped, or its end seen, by the broker before its guest starts again. Else each takeover waits for it.

Shown, with the broker's state machine and signatures over a host that only pretends to run guests: a living A, the next attempt, `UNKNOWN`, lost, late and doubled replies, each wrong field and key, stores that were put back, and a write that fails or a power cut at each write from the question to the records of the closes. **Not shown:** a real broker process, guest, join record or way between the nodes.

**Open before a daemon can use it.** The [join record](08-rc01-close-and-notes.md#t2-launch-join), its format and its way into the guest, and what reads it at all nodes (`Config.Runs`); the reader of the creators (`Config.Creators`); messages that read and write the floor of the other node (`Config.Floors`); the barrier close of a view at a node that lives, which `C3` does not do: such a view waits.

**Open after [the review of T10](../../reviews/REVIEW-ad5-t10.md),** by its numbers. 1, 5, 7 and 9 are cured, and `K1`, `K4` and `K5` of [the review of the cures](../../reviews/REVIEW-ad5-t10.md#the-cures).

| # | What is missing | Due |
| --- | --- | --- |
| 2 | A view that A opened after the request was stored blocks every later takeover: the rule of the [recorded stop](../Fence-store.md#recorded-stop) for more or fewer views, and no first send of a request that lacks a view | before a view is in a join record |
| 3 | A daemon of B or C that was started again in its guest, or a guest that ended unseen, blocks every later takeover: ends that the launch guard records, `host-boot-succession`, a command that stops and records a guest | before a real use |
| 4 | Join records outlive their node, and are there before the launch gets a right. An answer that names another launch of the guest, which no record has, is a wait for `discovery` | with the join record |
| 6 | A person settles a lost floor from one node and names the other one as gone; an order for a new key of the broker | before a real use |
| 8 | What stands in the join record of a launch without a serving generation, so that it can be stopped | with the join record |
| 10 | At the node [cured](19-the-successor.md#the-keys-of-a-whole-takeover): a file for one attempt, launch and number. The broker's `Authorizer` has to check the same bytes | with the `Authorizer` |
| K2 | `C4` keeps each launch that `Domains` gave, like one that a node told of (`StoreTold`). One that is missing later is `discovery`, and does not let `C4` pass | with the join record |
| K3 | `C3` asks for the recorded stop also behind an error of `Submit`. Until then a request that the broker refuses for good, as a person had the launch stopped meanwhile, needs a new command | before a real use |

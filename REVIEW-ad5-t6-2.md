# Review of ad5, T6, second file: who may ask

> **What:** independent safety review of slice 6d of T6 (201bc680), with verdict, conditions C45 and C46 and findings 42 and 43.
> **When:** before slice 6h or 6i is built, or when a condition from C42 on is closed.
> **Sections:** the two tables; Part 8 (201bc680); Do the attacks notice anything?; What ran; Not checked.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t6.md`, which is full; parts, findings and conditions
go on from there. Report only: no product code or text changed. Tests: branch `ad5-review-t6-6d-tests`,
`review_t6_6d_test.go` in `internal/recovery/participant` and `internal/daemoncli`, `review_t6_6d_linux_test.go` in
`internal/coord`. A test with "Shows" in its name passes while its finding is open.

| Part | What | Verdict |
|---|---|---|
| 8 | `ad5-t6-6d`, 201bc680 against 3dc41ec6, slice 6d with C42 and C44 | **PASS with conditions**, C45 and C46 |

| Condition | Due | State |
|---|---|---|
| **C19**, the node itself asks etcd who asks, before the first effect, at `D3` too | 6d | **met** |
| **C42**, without the right, only the look at etcd decides what is said | 6d | **met** |
| **C43**, a refusal for the revision does not hide a worse one | 6h | open; it stands in part 13 |
| **C44**, the way out says all that part 12 says | 6h | **met**; what part 12 itself leaves out is C46 |
| **C45**, an ask ends when its time ends, also before etcd is read | 6i | new |
| **C46**, the way out can be done with all guests stopped, and says what stays stopped | 6h | new |

The other open conditions (C30 to C41) are in the table of the first file. None changed.

## Part 8: 201bc680, slice 6d, who may ask

**PASS with two conditions.** I found no way for an asker who is not the controller of the attempt to get a step, an answer or
a refusal by name. Nothing asks a door yet, so neither finding can happen today.

### Finding 42: an ask outlives its own time

The reads of who may ask share the client of the grants (`reopeningGrants`) with the startup floor and with all other askers. A read that
etcd did not answer wants a new client and takes the lock for writing. That waits for every read that runs, and from then on no
new read gets in. **The wait for this lock does not look at the context.** Steps: one read hangs, a second one fails, a third ask comes with
20 ms left. It is still there after 500 ms, and goes on until the first read ends. With 5 s for a read, one ask can wait 5 s before its read and
5 s after a failed one, both without a look at its time. The node has 20 s to reply and the asker listens for 30 s. So the reply can come
too late to a true controller that has nothing wrong but an etcd that is away: it costs a session and a repeat.
Once the right was shown, the same wait for a reservation also holds the door, and so every install.
The right is asked before the place is taken. So nothing limits how many looks run at once, and an admitted node that asks for nothing real
can bring the wait about. Test: `TestReviewT66dShowsAnAskOutlivesItsTime`.

### Finding 43: the way out stops half way

`WayOut` has the order that C44 asks for. I went through it as an operator, one step at a time:

| Step | One mistake, or doing just what it says | What comes of it |
|---|---|---|
| Read `Kept` everywhere | One node is not asked, or is off (after the loss of A that is the usual case) | One more round with all guests stopped. No data is at risk |
| Stop all guests | One is forgotten | Its launch ends with the restart of its daemon and needs its exclusion later. Safe |
| **Raise the registry, in etcd's policy and at every node** | **Done as written, it cannot be done:** the daemon and its configuration are in the guest, and in the lab a member of etcd may be too. All guests are off | The operator starts guests by hand to get at the files, before the step that says "under the guard". The guard has no record of that boot, and a later proof that a guest was stopped hangs on it. **This is the wrong step that the text itself leads to.** It costs the proof, and so an attempt; it opens nothing |
| Raise it | A number too high is typed | Never taken back. The text says so, and says which number |
| Raise it | One node is left out | No session with it. It shows |
| Start the guests, `COLD` | The attempt starts too early | It waits |
| The promise was wrong: "end the attempt, raise nothing" | The healthy nodes still serve nothing, as `D3` came before the promise. **The text does not say so.** The nearest thing to try is a restart of the daemons | A restart opens no gate that has a stored answer. It ends the launches, and each then needs its exclusion: from a fault in one attempt to a stop of all guests |

The first gap is older than this slice: part 12 has the same order. Test: `TestReviewT66dShowsTheWayOutStopsHalfWay`.

### The attacks

| Question | Result |
|---|---|
| An asker that is not the controller | **Nothing.** 4,700 asks in 150 random histories: up to four attempts that supersede each other, asked by their controllers, by each other's, by the controller's next launch and by the node itself, with etcd going away and the node starting again. 2,247 came from a wrong launch: no answer, no name, no right stopped, nothing stored |
| A dead attempt | It never does its **first** step at a launch of the node: 451 refusals. If it had begun there, it may go on, as the text says |
| The attempt ends between the look and the effect | Another attempt is reserved right after the last read, at each of the four steps. The step of the dead one goes through. **It does no harm:** the later attempt then gets all four answers done, the floor is its own, and the dead one gets no further promise |
| Is the read linearizable | **Yes.** Both reads go to etcd without `Serializable` and without a revision, seen at the client's own operation. A read through a member without a quorum fails, and that is a wait |
| And if it were not | A member that is behind does not know the living attempt, or names the one before: the living one is refused, without an effect, and the wrong word is not kept, so the next ask gets through. If it makes a dead attempt look alive, that is the row above. So a stale read costs an attempt, no safety |
| Predecessors, members, counters, trigger that do not fit | 600 records with one to three things wrong at once, at all steps: an effect only if everything that the step needs is right. Else `NEVER(attempt-differs)`, and nothing stopped, written or noted |
| The generation of a reservation is not compared | No gap: the hash of the predecessor has it, and the predecessor must be listed |
| The bare reply | Two bodies, by the look alone (C42). The author's test compares bytes and reads in ten states of the node; I did not repeat it |
| Its timing | One read of etcd, whatever the node's state is; what is in RAM serves the controller only. **One rest:** the wait of finding 42 shows that some read of this node hangs, which says that etcd is slow and nothing of an attempt |
| Many asks at once, with a door that shuts | With the race detector: only the controller gets answers |
| A node that is stopped while it reads | I suspected `PERSON` for a true controller, as a bare `Canceled` is taken for a damaged record. **Not so:** a closed client says "away", and `Canceled` comes only from the ask's own time, which is seen |

### The changed rule: a stored answer goes to the controller only

**Can a takeover stand still for ever by it? No.** While etcd is away a restarted node hands on nothing; with etcd back it gives the same bytes, after
three restarts too. The end of a takeover needs etcd anyway (`I4`). If etcd is put back from a copy without the attempt, the controller is
refused for good. But that attempt could not be activated either, and the next one gets all four answers as soon as its counters are above the floor that
the lost one left. The controller has every answer that it once got in its own log.

**Can two controllers each hold half of the answers? No, less than before.** An attempt has one controller, a launch, and its record never changes.
A restarted controller gets nothing any more, not even what was answered. Before this slice it could gather the stored half.

So the rule is good. It costs time, and it no longer shows a stranger what a node answered. Parts 7, 12 and the design say the same.

### Does anything act with the key off?

**No.** The client that can read attempts, the answer store and the door are made only with `all_origin_takeover`. Without it
the daemon opens the same client of the grants as before. With the key the door has its reader, and no product code calls `Door.Ask`; the
only callers are tests and the simulator. A node without a client for etcd answers nobody.

### Conditions

- **C45, due in 6i,** with the limit of an ask: the wait for the client of etcd ends with the ask's own time, before and after the read. And
  the looks for askers without the right have a limit of their own, so that they cannot hold up a true controller, an install or the startup floor.
- **C46, due in 6h, before `WayOut` has a caller,** in part 12 and in the function: how the configuration and etcd's policy are changed while all guests are
  stopped, with every boot under the guard (for example: the guests start under the guard with the daemon held back, then the registry is raised, then the
  daemons start). And after a wrong promise: the gates that this attempt stopped stay stopped until another attempt installs a successor; do not restart
  the daemons for it.

## Do the attacks notice anything?

Thirteen changes in a copy of 201bc680, all noticed by my tests: what is in RAM serves any asker; only the node of the controller is compared; no
controller is compared; trigger, predecessors, members, both counters, only the term not compared; a reservation of another attempt is taken; no
reservation is read; the comparison comes after the stop; "away" needs a person; the read is serializable.

## What ran

- My tests, three times with the race detector: pass.
- Quick set of the tests branch against 3dc41ec6: **PASS**, 104 s. A first run failed at the vet for FreeBSD, by a test file of mine that needs Linux.
- `internal/normalnode` and `internal/daemoncli` whole: by the author, not repeated.

## Not checked

- A real etcd of three members with one that lags: the reads were looked at in the client, and the lag was played by a fake.
- An ask over a real session (6j), the header of the request against the session (6i), an emergency in a real daemon while etcd is read.
- FreeBSD and the lab.

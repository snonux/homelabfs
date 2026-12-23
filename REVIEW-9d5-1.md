**PASS with conditions for the merge** of `dfe2d050` (round 2): close the window R1, or
record it in the design as open for slice 2a.

# Round 2: the cures in `dfe2d050`

Reviewed: the hunks of `dfe2d050` and the conflict resolution of the merge `bc3410da`.
Report only. The text from "Round 1" on is history.

**R1 (the condition). A session that closes while A is inside a step still gets a
slot.** `CloseSession` runs on a socket reader. It ends the session first and then
waits for the stream lock to withdraw. The step that holds the lock goes on, and its
`pump` grants the queued request of the closed session. The grant cannot be sent, and the
slot stays open: all writers hang.

- *Steps (simulated network):* hold B's grant; C queues a CREATE; release B's grant.
  When A sends PUBLISHED to B, close A-C from another goroutine and wait until the
  carrier has dropped the link; then let the Send return. B's write is OK, C's call
  `IO`, A holds a slot for C, B's next write hangs. 3 of 3 with `-race`.
- *Real daemons:* C writes alone and stops. In 2 of 12 trials A's last error was "send
  grant: … no session": the slot was granted after the link had gone. The same window
  exists while A handles C's own REQUEST.
- *Why it does not block:* nothing false is acknowledged, B's published write is
  answered, and the result is the known rest, reached a few milliseconds earlier. But it
  is avoidable, and the protocol's sentence does not hold yet.
- *Cure, tried:* `sessionClosed` notes the ID in the closure before it takes the lock, and
  `pump` withdraws the noted sessions before each `Step`. The steps above then pass, and so
  do the author's `TestClient…` tests. A small window inside one `Step` remains.

## The questions

1. **Is F1 closed on every way a session ends?** Its original steps, yes: both round 1
   tests pass. Socket end, refused message, full inbox, a newer session of the peer,
   install and `Close` all reach the same hook, and a request that comes late is taken
   back by `enqueue`. Only R1 is left. A request whose candidate the view already holds
   also stays; that needs a journal that refuses after it admitted, and is documented in
   the code.
2. **A slot used twice, a write lost or answered wrongly?** No. `Withdraw` never touches a
   granted or staged request, gives each lease back once, and matches the session, not
   the node. A withdrawn request has no serial and no grant, so C's `IO` is true.
   The model found no violation in 200 seeds. B's write in flight ended with `IO` in 0 of
   12 trials (round 1: 2 of 6); 8 went on, 4 waited behind C's slot.
3. **Does `dependenciesLocked` acknowledge too early?** No. It changes only who is admitted.
   O's durable COMMIT and result and A's retained acceptances are still required, and the
   spec names no third host. The promise floor is still asked. A's own writes stay refused,
   and `OwnerOriginReady` still needs B. The daemon redials B whether A is READY or not.
4. **Default path unchanged?** Yes in what it answers and sends, by reading. `clients`
   is set only by the key, and no REQUEST reaches the Machine without it. One trace: closing
   a session on A now waits for A's stream lock, also without the key.

The loss table is right, and "no tool brings the data back today" is plain enough.

## Not blocking

- **R2.** `pump` forgives only a lost grant or denial. Another failure of C's request, a
  transient planning or staging error, still ends B's step, and B's published write would
  end with `IO`. By reading; no healthy client was found to cause it.
- **R3.** `withdraw` does not dispatch. If it takes back a request that waited for journal
  room, a request behind it waits until the next message. By reading.

## Runs

Own attacks only: the tests above, the model, `WriterStops` (24 trials), and `OnlyCWrites`:
all 58 writes passed in 4 of 4 runs without B's session; after a pause C was refused, as
the design says. Not run: the author's suites, except the tests named with R1's cure;
wire bytes without the key; the lab.

# Round 1: client I/O through the distributed core

Verdict of round 1, at `c64ec9fc`: **BLOCKED** by F1.

Independent durability and exclusivity review, report only. Drop this file at the
merge. Reviewed: `origin/9d5-core-client-io` at `c64ec9fc` against `5f493364`. The
slice itself is the diff from the merge `7238cf5b`; the rest came with main and was
not reviewed. No code was changed. The reviewer's tests (`TestR9d5…`), prototypes and
mutants are not committed; the text says what each did.

Roles: A sequencer, B owner partner, C the third node, O the origin of a write.

## Verdict

**BLOCKED**, by one finding (F1). A request that waits at A outlives its session.
When its node is gone, A grants it all the same. That stops all writers, and the
write of a healthy node, already published, ends with `IO`.

**No false success was found.** No write was acknowledged and lost, applied twice or
reordered, no read was stale or torn, and no `Unavailable` was given for a write
that took effect. The acknowledgement rule is the rule of the specs.

## Blocking finding

**F1. A grants the queued request of a node that is gone.**

The spec says: "Closing a session withdraws its queued ungranted requests"
(`01-roles-grants-commit.md:361`). Nothing does it: `roleState.sessionClosed`
(`roles.go:223`) drops only early DURABLEs, and `Machine.Cancel` has no caller in
`normalnode`. Before this slice no REQUEST reached the Machine in the daemon, so this
slice is the first to expose it.

*Steps, in the simulated network:*

1. B writes. Hold A's grant to B, so that B's slot stays open.
2. C sends a CREATE. It waits in A's queue.
3. Close the session A-C. C's call ends with `IO`.
4. Release B's grant. B's operation commits, and A publishes it.

*Result.* In `closure.accept` (`inbound.go:195`), `pump` runs before B's
RESULT_ACCEPT is sent. It grants slot 2 to C and fails: "send grant: … no session".
That error belongs to C's request but ends the handling of **B's** message:

- B never gets its RESULT_ACCEPT. On sockets A closes B's session, and B's published
  write ends with `IO`. B is then gated until the next install.
- Slot 2 stays open for a node that will never answer. B's next write waits forever.
- If C is back on a new session in time, B's first write is answered, but the next
  one still waits forever.

*Steps, on three real daemons:* B and C write without a pause; stop C at a random
moment. Six trials:

| B's write in flight | B's writes afterwards | Trials |
| --- | --- | --- |
| `IO` | refused, `Unavailable` | 2 |
| waits | wait | 2 |
| ok | wait | 1 |
| ok | ok | 1 |

"Wait" means no answer within 3 s; by the code no timer ends it. The two trials with
`IO` match F1. The trials that only wait can also be the known case, a slot granted before C stopped. The design accepts only that case ("whose
origin went away after the grant").

*Smallest cure, tried as a prototype:* when a session closes, withdraw the queued
requests of that peer, under the stream lock; and do not let a failed grant or denial
to one node end the step of another. With it both simulated cases pass: B's write is
answered and its next slot is free.

## Other findings, not blocking

**F2. `all_origin_readiness` does not help when B is away, contrary to the design.**
The table says that writes "go on with `all_origin_readiness`". In the daemon that
key keeps every node unready: no command runs the formation step that reports
SERVING (`FormationCommit` has no caller outside tests), and the restart pass never
opens the gate. With the key on, three daemons
were not READY after 30 s (one run). So today C cannot write without B in any
configuration, although the spec says that B is "not an extra synchronous
dependency". This is safe, but the table must be corrected. **It also corrects the
1d5 review**, which recommended that key as one of two ways out.

**F3. No test holds the trust delegate shut.** Accepting every phase, or mounted
domains, in `clientTrust` survives the author's tests. A small table test is enough.

**F4. A wrong code in a rare race.** If the authority changes between
`clientAuthority()` and `session()` in `mutate`, the caller gets `Invalid` instead of
`Unavailable`. By reading only; the write has no effect.

**F5. A full budget at A closes the session** instead of answering BUSY. By reading;
one mutation at a time per node does not reach it.

## The six questions

**1. Is it the rule of the specs?** Yes, for both.

- *Write:* the protocol asks for a valid grant, O's durable COMMIT and M's retained
  COMMIT_ACCEPT, with M = A and without B. The slice waits for more: O's durable
  result, A's RESULT_ACCEPT and PUBLISHED. "O's disk and A's memory only" is
  exactly what the durability contract promises, including its accepted loss.
- *Read:* A publishes in its view before it sends PUBLISHED, and O replies after that.
  A read that starts later finds the write. A checks its promise floor for each read,
  so a fenced A refuses. `AtLeast` is only a second guard, as the design says.

*Is a loss described plainly enough?* Almost. The facts are there, in three places.
The design should have this one table:

| Lost | Acknowledged writes | Service today |
| --- | --- | --- |
| O alone | A's memory has them, its disk soon after | O's slot may stop all writers |
| A alone | on O's disk | nothing until a new authority, then an **empty** volume |
| O's disk and A's memory, before delivery | **lost**, accepted by the contract | the same |
| any restart of A or B | on disk, but no daemon shows them | the same |

"Not lost, but not visible until slice 6" is easy to read as "safe". It should say
that no tool brings the data back today.

**2. Wrong answers?** None found, apart from F1's `IO` for a published write. `IO`
means "in doubt", so that is not a lie, but it is avoidable.

| Attempt | Result |
| --- | --- |
| cut, delay, duplicate, reordering of messages | model, below |
| two writers on one object | model: one order, the same for every reader |
| the same REQUEST delivered again after publication, CREATE and WRITE | no second effect, session stays, B goes on |
| C restarted between writes | B reads the first write and goes on; C `Unavailable` |
| B restarted | reads at B and C `Unavailable`; C's next write `IO` |
| A restarted | not run: the old process keeps its lock after `Busy`. A stopped: author's test |
| 2000 reads, each with a handle at A | no exhaustion |
| 3000 denied CREATEs | writes still work, with the test's journal limits |

A client's own second try is not recognised: a repeated CREATE is another operation.
The design says so. It must be solved before NFS.

**3. The bugs fixed on the way.** All three are right.

- *`NoSpace`:* the view refuses before it keeps anything and before a grant exists, so
  a denial is true. This change is **not** behind the key, but without the key no
  REQUEST reaches the Machine.
- *A's memory role:* three acceptances per claim cover the view. Only with the key.
- *A reply that cancels its own send:* the send now outlives the call and is bounded
  by the transport's deadline. New code only.

**4. One write in doubt stops all writers.** In ordinary use this is not rare.

- *Idle partner.* Only C writes, every 150 ms, transport timeout 2 s. In 3 of 6 runs a
  write ended in doubt after 5 to 13 s, and C was then refused for good. When A-B ends for
  idleness, A is not READY and closes C's session. In the other 3 runs all 58 writes
  passed, but C was refused after a pause of 3 s. The real timeout is 30 s; it was not
  waited for.
- *All idle.* After an idle time the first write is `Unavailable`, and stays so (no 1d5).
- *C stops while it writes.* Alone and without a pause, it blocked B in 4 of 6 runs.
  A write takes 20 to 24 ms, with two writers 46 to 57 ms. So the chance per lost
  connection is about the write rate times that time.

*Smallest safe cure, in this order:*

1. F1's cure.
2. A does not depend on B for the writes of others. Prototype: every one of 58 writes
   succeeded in 6 of 6 runs. After 3 s of silence C was still gated, which is 1d5's part.
3. The origin returns (1d5), **and** resumes what is in doubt: on a new READY session
   of the same launches under the same authority, A repeats its phase message
   (`Machine.Resend` exists) and O repeats its durable frames. The spec allows this
   ("exact retained continuity").

With all three as a prototype, the idle runs passed 6 of 6, and the model with resume
found no violation in 200 seeds. The prototype is not a patch to merge: it
was not run against the author's `normalnode` tests.

**A real restart of C stays uncured.** B was still blocked in 5 of 6 trials with both
writing, and in 6 of 6 with C alone. That needs exclusion of the old lifetime (ad5).

The next slice should contain 1 to 3.

**5. Without the key.** As before, by reading the diff and by the author's tests: no
client, planner or observer; roles, root ID and limits as they were; the key is
left out of the JSON when it is false. No wire format changed. Wire bytes were not
compared by a run. Two traces remain: the `NoSpace` rule above, and the wording of one
start-up refusal.

**6. The next slices.** The order should change. Put the return of the origin first
and alone:

| # | Content |
| --- | --- |
| 2a | F1, A without B, 1d5 with resume. Nothing else is worth testing for long before this |
| 2b | the other mutations, READDIR, room given back after a denial |
| 3 | O is A |
| 4 | `Sync` and CANCEL |
| 6 before 5 | committed store, retirement, restart |
| 5, 7 | NFS front end, FUSE |

Slice 5 before slice 6 is fine for a loopback demonstration, but not for a mount that
anyone uses: 63 mutations and 64 KiB per authority end within seconds.

Missing from the list until a mount works:

- a client's request ID carried to A, so that an NFS retry of a CREATE is recognised;
- a limit or an operator's way out for a write that waits forever;
- what an NFS client sees for `IO` in doubt: applications treat it as failed.

## Random model

Three nodes; B and C write two files, create names and read. Messages are delayed,
doubled and reordered; connections are cut on one or both sides; the same authority is
installed again. Each run is compared with A's ledger: an acknowledged write is in
exactly one slot, a refused one in none, answers keep real-time order, and a read
shows a state no older than any earlier answer.

200 seeds, no violation: 1382 writes acknowledged, 733 in doubt, 2854 refused, 2328
reads, 990 cuts. 29 of the writes in doubt had been applied. In 130 runs a call still
waited at the end. The model does not restart processes; that was done on real daemons.

## Mutants: each new rule undone

36 mutants of the client path, `Outcome` and the `NoSpace` rule, 4 of the daemon part.
Author's tests in `normalnode`, `daemoncli` and `sequencer` fail for 23 of the 40.
The 17 survivors:

| Rule undone | Judgement |
| --- | --- |
| trust: any phase; mounted domains | needs a test (F3) |
| session checked again after the call registered (`current`) | needs a test: without it a call can wait forever |
| `AtLeast`: not sent; oldest instead of newest; not noted after a write, or a read | second guard, but untested |
| outcome: no-effect and byte-count checks, `NoEffect` flag; journal full as `NoSpace` | untested |
| WRITE size limit at O; handle released after the plan; check of a read's reply | untested |
| denial after a grant; result refused by `fsapi`; client without the wiring | by reading, not reachable from the daemon |

The model catches an early reply and `Unavailable` for a write in doubt. It misses the
others that were tried on it.

## Checks run

- `go test -race`, each alone: `normalnode` (13 min) and `daemoncli` (6 min) pass. So do
  `logicalview` and, under `replication`, `allorigin`, `authz`, `delivery`, `memory`,
  `origin`, `receiver`, `sequencer` and `verify`.
- `replication/simtest` passes without the race detector. With it, the run hit the
  reviewer's own 9 min limit: no result.
- `go vet`, also for FreeBSD; linter on the new code; documentation index at
  `c64ec9fc`: clean.

## Not run or not checked

- Not run (no result): `replication/simtest` with `-race`; `fsservice` with `-race`. A
  first `fsservice` run ended with a failure whose cause was cut from the output,
  probably the 9 min limit; a second was stopped before its end. The slice changes
  nothing in that package.
- The 30 s timeout in real time, SIGKILL, power loss, FreeBSD at run time, the lab.
- Production journal limits against many denied requests.
- A restarted A, and restarts in the random model.
- What main brought in with the merge.

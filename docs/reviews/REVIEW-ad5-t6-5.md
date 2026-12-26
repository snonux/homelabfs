# Review of ad5, T6, fifth file: the session at the node, and the door of a serving node

> **What:** independent safety reviews of slices 6i-4 (be944be7), 6i-5a (e47d4a66), 6i-5b (b23b29d9), 6i-6 (777a4bba) and 6j (db1d263f) of T6. Conditions C82 to C91, findings 80 to 89; what is open of all parts.
> **When:** before the key is set on any node, or when a condition from C82 on is closed.
> **Sections:** the two tables; Part 19: the session at the node; Part 20: one set of rights and the exchange at an install; Part 21: the steps at a serving node; Part 22: a promise and the close there; Part 23: the daemon reads asks; What is open of T6. Each part: the attacks, the default configuration, the findings, the conditions, what ran, what was not checked.

Independent safety reviews of 2026-12-25 and 2026-12-26. They continue `REVIEW-ad5-t6-4.md`, which is on the branch of part 19; parts, findings and conditions go on from there. Report only: no product code or text changed.
Tests: branch `ad5-review-t6-6i-4-tests` for part 19, `ad5-review-t6-6i-5a-tests` for part 20 (`review_t6_6i5a_test.go` in `internal/normalnode` and in `internal/recovery/participant`), `ad5-review-t6-6i-5b-tests` for part 21 (`internal/normalnode/review_t6_6i5b_test.go`), `ad5-review-t6-6i-6-tests` for part 22 (`review_t6_6i6_test.go` in `internal/normalnode` and in `internal/recovery/participant`), `ad5-review-t6-6j-tests` for part 23 (`review_t6_6j_test.go` in `internal/daemoncli` and in `internal/emergency/hostreg`, `review_t6_6j_live_linux_test.go` in `internal/daemoncli`).

| Part | What | Verdict |
|---|---|---|
| 19 | 6i-4, `ad5-t6-6i-4`, be944be7 against c2cf313a: the session at the node; C80, C81 | **PASS with conditions**, C82 to C85 |
| 20 | 6i-5a, `ad5-t6-6i-5a`, e47d4a66 against 2da51b03: one set of rights, and the exchange at the install; C82 to C85 | **PASS with one condition**, C86 |
| 21 | 6i-5b, `ad5-t6-6i-5b`, b23b29d9 against e47d4a66: `D3` and `D4` at a node that serves; C86 | **PASS with one condition**, C87 |
| 22 | 6i-6, `claude/ad5-takeover-daemon-6i-6-1im076`, 777a4bba against 95669e71: `C1` and `C2` at a node that serves or served; C87 | **PASS with one condition**, C88 |
| 23 | 6j, `ad5-t6-6j`, db1d263f against c8ffc9ff: the daemon reads asks; C33, C40, C85 | **PASS with conditions**, C89 to C91, none due for the merge |

| Condition | Due before |
|---|---|
| **C80**, the mark of an `I3` is not taken back by the node's own try | **closed** by a54605b2 |
| **C81**, the text says how soon a controller repeats after `BUSY` | **closed** by dca1aa09 |
| **C82**, a bad message is told whatever else ended the session, over the real transport too | **closed** by 7d5bc711 and 8cae338a |
| **C83**, one node cannot take the log of refusals away from all others | **closed** by 7d5bc711 and 8cae338a |
| **C84**, an ask with a wrong closure does not look like an answered one | **closed** by 7d5bc711 and 8cae338a |
| **C85**, 6j says what bounds the number of sessions, and ends them before what they use | **closed** by 28c48167 |
| **C70**, for slice 6i-5a; **C73** | **closed** by 82cc35a9; the refusal of C70 is gone with 6i-6, as planned |
| **C86**, the log tells how many refusals it left out, also if nobody asks again | **closed** by b23b29d9, by its text |
| **C87**, the status does not promise that a restart helps the volume at A or B | **closed** in 777a4bba |
| **C88**, a test says again that an asker is answered while others ask | **closed** by 7a7666f8, my test is on main |
| **C33**, no build before 6a; **C40**, an emergency that begins later | **closed** by 34a5b8a6 and c039279e, but see C89 |
| **C89**, an operator meets the rule on older builds where they roll back | the key is set on any node |
| **C90**, a mark that a build before 6a obeys | the key is set on a volume that may not be lost |
| **C91**, a successor is activated only if its controller sees no emergency either | T9 |

## Part 19: be944be7, slice 6i-4, with C80 and C81

**PASS with conditions**, C82 to C85. It may be merged now: all four are due only with 6j, as no daemon has a session before it. I found no reply that reached another asker, nothing told to one without the right, no step that a bad message began, and nothing left behind by a session that ended.

| Point | Cured? |
|---|---|
| C80, a mark for each way to install | **Yes** |
| C81, the pause after `BUSY` (text) | **Yes**: from 1 s, doubling to 30 s, and `BUSY` never ends an attempt |

### The attacks

| Attack | Result |
|---|---|
| Who may open a session | Any admitted peer; the session gives no right. The transport checks who it is |
| Is the right checked only at the start? | No, for each message. On one session a controller got its own answers and, in between, `PERSON(refused)` for the attempt of another, also when the node had that attempt in RAM. As another launch of its node it lost the session |
| A session that hangs or sends half a message | Over a real session it ends with the read timeout. Asks that nobody reads the replies of end it after the time of one ask |
| A message too large, one that does not decode, a frame or a header of another session | The session ends at once and nothing is looked at. But nobody is told: finding 81 |
| Bytes after the end | Not read. No reply is sent once `Serve` has returned |
| Two sessions of one asker, and three askers, all with the same names for their asks: 40 lives, ends at any time | Each reply was one to an open ask of that very session. The one without a right heard the two bare refusals only |
| The end of a session beside a step, an install of either way, and the end of the daemon | The same 40 lives, the daemon ending in ten of them. No goroutine, no taken place and no mark was left |
| What one asker can cost | 60 sessions one after the other, four asks on each, beside a step or a look at etcd that hangs: one step or one look in all, and no goroutine of an ended session. By the code a session holds at most four requests of 1 MiB, a copy of each for a true controller, and 2 MiB queued |
| Is a bad message named? | Yes if it is the first thing that ends the session. If not, it is hidden: finding 80 |
| C80: one way ends the mark of the other | Only an install that succeeds, which takes all marks, as the text says. 400 lives against a model |
| C80: a mark that stays for good | None. It is in memory only, and goes by its time after the last try. An install that fails before it comes to the door for another reason, such as earlier data, keeps its mark for that time at most |

### With the default configuration

**Nothing is on.** No code outside of tests makes a `Sessions` or takes a session from the transport, with the key either. Without `all_origin_takeover` the transport offers and accepts none, so there is no new listener, and there is no door. What does run without the key is one value in the context of the node's own install, which only a node with a door reads, and a new name in the list of security events.

### Finding 80: the first cause of an end hides a bad message

`Serve` keeps only the first reason why the session ended. A bad message that is found second is lost: no `ErrProtocol`, no event, no line in the log. Two ways: a controller sends a header with a wrong closure and hangs up while the node still asks etcd, and then `Serve` even returns nil; or a reply cannot be sent while the bad message is read. 1950061e cured this for a message that `Serve` itself sees first. **No harm to the node:** nothing was stopped. Tests: `TestReviewT66i4ShowsAWrongClosureThatIsHiddenByTheEnd`, `TestReviewT66i4ShowsABadMessageBehindALostReply`.

### Finding 81: over the real transport most bad messages never come to `Serve`

The reader of the transport ends the session itself at a body that does not decode, at one too large and at a wrong header. `Serve` then hears of an end and calls it *closed by the other end*. Neither package emits an event. Rule 2 of the session asks for `takeover-ask-refused` for just these, and the test of the slice shows it with a fake carrier that hands the error in. A reply that goes the way of an ask is told, as `transport-stream-denied`. Test: `TestReviewT66i4ShowsBytesThatNobodyIsToldOf`.

### Finding 82: one node can take the whole log of refusals

The log has 256 different refusals in a minute, counted by launch. A launch is what the greeting of the peer claims, and a takeover session compares it with no pin. So one admitted node without any right that comes back under 256 names has all the lines. What the true controller is told, `PERSON(store-failed)` for example, is then in no log, and nothing says that lines were left out. The status still shows it. Test: `TestReviewT66i4ShowsOneNodeThatTakesTheWholeLog`.

### Finding 83: a wrong closure looks like an answer

If the first ask of an attempt has a wrong closure, `Door.Asked` has the attempt with a time and without a refusal, which is what it has after an answer. The status shows that only for an attempt that has other traces at this node, for example after a restart: *last asked* then, and no refusal. Test: `TestReviewT66i4ShowsAWrongClosureThatLooksAnswered`.

### Conditions

- **C82, before 6j:** a bad message is kept apart from the other causes and is told in any order. For what the transport refuses, the transport emits an event, or `Serve` learns of it; or rule 2 says which of them nobody is told of, and why. My three tests turned round.
- **C83, before 6j:** the bound counts by node, or each node has a part of it, and the log says once a minute that lines were left out. My test turned round.
- **C84, before 6j:** such an ask leaves no trace, or one that says what it was. My test turned round.
- **C85, before 6j, in its text and code:** `Sessions` itself has no bound. What bounds it is that the transport keeps one session for each peer and direction and ends an idle one, so 6j may serve no other carrier. And the end of the daemon waits for each `Serve` before it closes what the door uses; `Door.End` waits for the steps only.

### What ran

- 200 times each with the race detector, eight processes at a time on four cores: my nine tests in `participant` and two in `transport`. All pass.
- Once, without the race detector: every package that uses `participant`, `normalnode` or `secevent`, also those that do so only in their tests. All pass. By name in parts, with the names compared with `-test.list`: `normalnode` 1135 of 1135, of which 2 skip themselves; `daemoncli` 672 of 672, 24 skip; `csihost` 112 of 112. All `TestWho...` tests are green.
- Fourteen changes that break the code on purpose. The author's tests see thirteen. The other one, a `Serve` that does not wait for its answers, is seen by mine. Mine do not see a time that is not counted from the receipt, nor a missing bound of the asks on a session.
- golangci-lint 2.15.0 on my new lines, with both limits at 0: nothing.
- The quick set, of my tests branch against c2cf313a, so with the slice in it: PASS in 258 s, no test skipped. Its two notes: a test of part 18 has another name, as C80 turned it round, which is right; and `internal/secevent` got a name without a test of its own, which the tests of the session use.

### Not checked in part 19

- The lab, FreeBSD, a real etcd, a disk that really hangs.
- The memory of a session was read from the code and not measured.
- How the daemon will take sessions from the transport and end them: that is 6j.
- The author's long runs were not repeated, and no full suite was run.

## Part 20: e47d4a66, slice 6i-5a, with C82 to C85

**PASS with one condition**, C86, due before 6j. It may be merged now. I found no way in which a role and the steps have different rights, no install that harms the authority that serves without having taken its place, and no moment at which a launch that acted under an authority still answers about it.

### The attacks, in the order asked

| Attack | Result |
|---|---|
| 1. Different objects for a role and the steps | None found. The node has one map of rights, under one lock; the roles and the steps both ask it, and nothing removes an entry. A held node that failed to install for its floor, a successor, its context, another install and its steps, one after the other, kept the same objects, open. The `D3` that then came through the real door stopped just what a role would get. Twelve callers at once got one set, 20 times |
| 1. At a restart | The next launch has rights of its own. Those under an authority that was answered about are stopped before any role could have them, and the install is refused |
| 2. The making of the steps stops something for good too soon | It stops the rights of the authority **that is to be installed**, if the floor closes that one, and does so before the install has succeeded. That is harmless: every such cause (a failed store, quarantine, a loss record, a higher floor, another generation) lasts as long as the launch, and a floor that is only incomplete is left out. `Admit` would refuse all the same |
| 2. Is the serving authority harmed | No. With a quarantined volume of the successor, and with the serving authority itself installed again, an install that ended right behind its steps left the node serving, with open rights. An install that goes further and fails takes the authority away, as before this slice; its rights stay open and it can be installed again |
| 3. When *served* begins at B and C | When the transport lets the authority in. Before that nothing of B or C is built, and the door is shut all the time. B whose role then could not be built was held, and refused all four steps |
| 3. Between A's closure and the install | *Served* already. If A's closure cannot be built at all, nothing was granted, and the held node goes on answering |
| 4. An install that fails for its steps | It is said: the error begins *no takeover steps for the authority to install*, the status of a node that runs has it as the reason `HeldOther`, and the daemon reports each try. It is the safe side: the node serves nothing, or goes on with what it had. By the code I found no cause that a healthy disk or etcd could bring about, only a fault of the program |
| 5. C82 | Closed. A bad message read at the very end of the daemon is told too, and the end is still named. The transport tells once of what it refuses |
| 5. C83 | Closed. The number that the log tells is another matter: finding 84 |
| 5. C84 | Closed |
| 5. C85, the text in part 13 | **It says what I meant:** no other carrier, the wait for each `Serve`, and `Door.End` for the steps only. *At most two for each peer* is right but for a moment: a session that has ended can wait up to a hundredth of an ask for its step and another one for its look, so three. I tried to pile up ten in that time and could not, as the door has one look for each node |
| 6. Does the program ever swap the promise store | No. It is set in one place, once, at the start, before the takeover starts and so before any right. The same holds for the reader of the grants. So the repair of the two tests is right. Two more tests put in another store, `TestTheEndNamesItsOwnWriteThatHangs` and one of part 18: both look at the startup floor only, which no right goes through, so they still test what they say |
| Told to one without the right | The same bare refusal, whether the launch served, is held or has no steps |

**One thing to know for 6i-5b, no fault now:** with transactions, which no daemon has, the build of A writes its reserve into the journal before the closure counts as built. If the build fails after that, the launch is not *served*. No grant and no answer to a client comes from there, and the ledger reads the journal itself.

### With the default configuration

**Nothing changes.** Without `all_origin_takeover` no right, no step and no door is made, and nobody is told of *served*. The transport's new event is for takeover sessions only, and an end of a normal session is as before. With the key the exchange runs at every install, and nobody asks.

### Finding 84: the log tells the first line that it leaves out, and not the others

Part 16 says that the log tells the number of the lines left out, once a minute. The first line that is left out is told at once, as *left out=1*. The others are counted, and told only when the same node is refused again after the minute. A node that is refused 200 times under other names and goes away leaves *left out=1* in the log, where 168 were left out. **No harm to the node, and the lines of the other nodes are safe.** But a person who reads it takes a flood for a single line. Test: `TestReviewT66i5aShowsTheNumberThatIsLeftOut`.

### Condition

- **C86, before 6j:** the rest of the number is told without another ask of that node, or the line and part 16 say that it is only what was left out so far. My test turned round.

### What ran

- With the race detector, eight processes at a time on four cores: my six tests in `normalnode` 204 times and my three in `participant` 200 times. All pass.
- Once, without the race detector: every package that uses `participant`, `normalnode`, `transport` or `secevent`, also those that do so only in their tests. By name in parts, with the names compared with `-test.list`: `normalnode` 1150 of 1150, of which 2 skip themselves; `daemoncli` 672 of 672, 24 skip. The 26 others that have tests pass. All pass but one, `TestLeavingBytes`.
- **`TestLeavingBytes` depends on the load of the machine, and did before this slice.** It takes the peak of the heap beside the garbage collector. Under the same load it failed 9 times in 75 at be944be7 with the tests of part 19, and 6 in 75 here. The next full suite can meet it.
- Eighteen changes that break the code on purpose. One has no effect that anybody could see, as an error without a name is told as `PERSON(other)` too. Each other one is seen by the author's tests of this slice or by mine. Four only by mine: the rights without their lock, *served* only at the end of a whole install, and steps that do not stop what a stored answer or a closed floor has closed. For these four I ran the author's tests of the slice and of the door, not all tests of the packages. Five are seen by the author's only.
- golangci-lint 2.15.0 on the three changed packages with their tests, with both limits at 0: nothing.
- The quick set, of my tests branch against 2da51b03, so with the slice in it: PASS in 181 s, no test skipped. Its note on a test with another name is right: C70 turned it round.
- The documentation checks, with this file in `docs/Index.md`. **The index has 43 bytes left** of its 24576, and the five earlier review files have no line in it, so they cannot be merged as they are.

### Not checked in part 20

- The lab, FreeBSD, a real etcd, a disk that really hangs, and the real daemon with the key on.
- Transactions at a serving node beyond the failure of B's role above.
- That a step at a serving node stops all that it should: nothing lets one through before 6i-5b.
- The author's long runs were not repeated, and no full suite was run.

## Part 21: b23b29d9, slice 6i-5b, with C86

**PASS with one condition**, C87, due with 6j. It may be merged now. I found no client that was told something false, no right that stopped for one who may not ask, and no answer whose stop was not held by the next start. C86 is closed: the line says *left out so far*, and what it does not tell.

### The attacks, in the order asked

| Attack | Result |
|---|---|
| 1. Does a step stop all that it should | Yes. By the code it stops every right that this launch has under the authority, and the roles got those same objects. After it no write that was in flight at the stopped node was told as done |
| 1. Nothing before the asker is entitled | Sixteen kinds of a wrong ask, at A, B and C, with `D3` and `D4`: another node or launch, no such attempt, etcd away at each of its two reads or denied, no reservation or that of another, a predecessor or volume that is not the attempt's, another trigger, closure or launch of ours, an emergency, a time that is over. Each is refused, every right stays open, nothing is stored, and the status names no stop |
| 2. A client's write in flight | One writer at B and one at C at the same time, and the step at each message and disk step of that life: 234 points at A, 83 at B, 83 at C. Every call ends. `OK` only with a published slot, `Unavailable` only without a claim at A, else `IO` (in doubt). No call of a client at the stopped node that was still open when the answer was begun was told `OK`. The author's test ignores what the calls return once somebody has asked, so this was open |
| 2. The others, after a step at B or C | See *A step at one node can hold up the volume* below |
| 2. Work that hangs | A right that a role still holds, at A, B and C: `D4` is not answered and nothing is stored, also when the time of the ask ends. The repeat behind the end of that work is answered |
| 3. Two at once, and a lost answer | The first asker goes away at each step of the disk, and another attempt asks just then: `BUSY`. Later four repeats of each at once, over a new door: both attempts are answered, each with the same bytes every time |
| 4. A crash between the stored answer and the rest | The power goes at each step of the disk. Whoever had an answer finds the node held at its next start. `GATES_STOPPED_UNANSWERED` was said only where no answer is stored, `GATES_STOPPED` only where one is, and `STORE_FAILED` where nobody can know |
| 5. A build of A that fails behind its reserve | **My note in part 20 was wrong.** The reserve is a count in RAM, not a frame. I made the build fail right behind it, with transactions: the launch is not *served*, the journal is empty, and `D4` says just that. Nothing to do |
| 6. Stopped by one who never takes over | **Yes, for good, and that is the rule** of part 12: the answer is on the disk, and the attempt can come back. It holds at A, B and C over two restarts, and also without the key. The operator sees `GATES_STOPPED`, that only a successor helps and no restart, the attempt with its step, and after ten minutes `NOBODY_ASKS`. The command for a successor is not there yet, so 6j must not come to a volume that matters before it is |

**A step at one node can hold up the volume.** If `D3` comes to B or C while a write is open there, that slot never ends, and A refuses the writes of every node until a new authority. After 58 of the 83 points at B and as many at C the other node got `Unavailable`; after the others it went on writing. **That is no fault:** a slot that may have been chosen cannot be left out. A says it, as `WAITING(slot-holder)`, with the node and the slot, but not that a takeover stopped that node; this is in the status of the node itself.

### With the default configuration

**Nothing changes.** Without `all_origin_takeover` there is no door, no step and no status of a takeover. With the key the status gets the new field `takeover.stopped`, which is empty as long as nobody asks, and before 6j nobody can. The new text in the log is for takeover sessions only.

### Finding 85: the status promises a restart that gives no A back

A step at A stops the rights, and its answer cannot be stored. The status says *once it is given up, restart this daemon*, and part 15 says *a restart is said only where it helps*. But the authority names this very launch of A. The next launch installs the same authority and gets no right of a sequencer, so the volume still has no A. With B it is the same for the partner. Only at C does the restart end the stop. Then the takeover status is silent: neither `stopped` nor `not_installed`, only a readiness that does not come. `WAITING(sequencer-transition)` is reported only by a daemon with `--restart`.

**No data is at risk,** and nothing is lost by the restart that was not lost by the stop. But a person who does what the status says takes the matter for done, and the volume needs a takeover. `STORE_FAILED` gives the same advice; there the restart does find out what is on the disk, but it does not bring A back either. Texts of before this slice, for a held node, are right, as that one served nothing; it is this slice that shows them at a node that serves. Test: `TestReviewT66i5bShowsThatARestartGivesNoABack`.

### Condition

- **C87, before 6j:** at the node of A and of B the texts of `takeover.stopped`, and part 15, say that a restart does not make it A or B again and that the volume needs a successor. After such a restart the status says so too, without `--restart`. My test turned round.

### What ran

- With the race detector, on four cores: the clients' test 200 times in ten processes at once, each with a tenth of the points, so 10886 single points; the test of the lost answer 200 times beside it; the test of the work that hangs 200 times in eight processes, beside the variants. All pass. My other tests start no goroutine of their own; without the race detector they passed each time.
- **My test of the clients was wrong three times before that, and the code never was.** It waited 100 ms, which a slow machine needs; it did not try again when A denied the later of two creates whose plans met, a rule older than this slice; and it could stop one node twice. The runs before the last form do not count.
- Twelve changes that break the code on purpose, against my tests and those of the author for this slice and the door. Each is seen: one of them only by mine, where the end of the wait for running work is taken for the end of that work; then `D4` would store a false answer. `TestReviewT66i5bWorkThatHangsBehindD4` was added for it. Four are seen only by the author's tests. The two that leave a right open show as a test that hangs until its time limit.
- golangci-lint 2.15.0 on `normalnode` with its tests, with both limits at 0: nothing.
- The quick set, of my tests branch against e47d4a66, so with the slice in it: PASS in 171 s, no test skipped. Its note on `TestALaunchThatServedAnswersNothing` is right: that was the rule of 6i-5a, and `TestALaunchThatServedKeepsNoPromise` has what is left of it.
- The documentation checks. `docs/Index.md` is as before, 43 bytes below its limit.

### Not checked in part 21

- The lab, FreeBSD, a real etcd, a disk that really hangs, and the real daemon with the key on.
- `C1` and `C2` at a serving node, beyond the refusal that they get until 6i-6.
- A step at A in the middle of a transaction: the author's tests of 6i-5a and before have it, and no daemon has transactions.
- An attempt whose reservation goes away after the node saw it: the node keeps what it saw for its launch, as part 12 says, and I found nothing in the code that takes a reservation away without another attempt.
- The author's long runs were not repeated, no full suite was run, and I did not look at `TestWriteFloor`.

## Part 22: 777a4bba, slice 6i-6, with C87

**PASS with one condition**, C88, a test only, due with 6j. It may be merged now. I found no write that a client was told is done and that a successor would not have, no grant past the count or behind the frontier, and no answer without its promise. C87 is closed.

### The attacks, in the order asked

| Attack | Result |
|---|---|
| 1. A grant without the count | None. Both writers of a grant, that of a write and that of a phase of a transaction, go through the one count; A is not built if its right has none. Over installs that fail, and one of the same authority again, the count, the right and the steps stay the same objects |
| 1. A grant behind the frontier | None. Two writers at once, at B and at C, and `C2` at all three nodes at each point of that life of A, about 235 points. The cut that a successor selects from the disks ends at the frontier and has every write that was told as done |
| 1. The same with transactions, which no daemon has | A rename, and the close at each of 180 steps of A's journal. The frontier is each time the highest slot that a grant has on the disk behind a power cut, a phase grant too |
| 2. Between the promise and the answer | The same lives: whenever an `OK` reached a client, before, during or behind the close, its slot is in the cut. With work that hangs, `C1` is answered beside it and `C2` is not, also when its time ends; nothing is stored, and the status says `CLOSED`. When the work ends, the repeat is answered |
| 3. It served, and lost its authority to an install that failed | Its rights and journals are still those that its roles used. The author's tests of this have no grant and a frontier of 0. Mine loses the authority in the middle of a life with writes, at each point, about 160 at A and 58 each at B and C, and `C2` comes just then. Frontier, last frame and every told write are right, and nothing that needs a right was written or sent behind the answer |
| 4. The end at each sync, then a second attempt | At A, B and C, `C1` and `C2`, a power cut or only the end of the process: 216 ends. If the promise was kept, a lower attempt is *superseded* and a higher one *done*; if not, either is *done*. A stored answer comes back byte for byte. The next launch of A names no right of a sequencer and no frontier, so the successor needs the first answer or the survey, as parts 7 and 8 say |
| 4. Two at once | The higher one always ends *done*. The lower one is *done* if it was first, else *superseded*. Two that are done have the same frontier |
| 5. The refusal that is gone, and its marker | Nobody else used it: no code, no text of the present and no message on the wire. It was in RAM only, and answers and promises have the same form as before. So by reading, an older build on the same disk is held by the promise, and gives the stored answers again |
| 6. With the key off | See below |
| 7. `TestTwoAskersOnTheirSessions` | It holds more at the end and less in the middle: finding 86 |

My older tests that this slice changed hold what they held, or were turned round because the refusal is gone.

**C87 is closed.** Each text that names a restart, and no other, says at A and at B that it brings neither back. After such a restart the status says `EARLIER_LAUNCH` and that only a successor helps, also without `--restart`. The gap that part 15 names, a promise that is being written at a disk that hangs, is safe: the next start says `CLOSED`.

**To know, no fault:** all rights stop before the promise is tried. An attempt that has the reservation and whose promise is then refused, or waits for etcd, has stopped a healthy node all the same, and the status says so. `D3` does that too, and comes first.

### With the default configuration

**Nothing changes.** By reading: without `all_origin_takeover` there is no door, no right, no count of the node and no status of a takeover. The field that is gone was empty there, and the new one for the place of the promises is for tests only. With the key a daemon still reads no ask before 6j; what one can see today is the new text, and `EARLIER_LAUNCH` after any restart of A or B.

### Finding 86: nothing says any more that somebody is answered while others ask

The test demanded one answer to the first attempt while three asked. That depended on the speed of the machine, so it was right to change it. Now each step is asked once when all others are silent, which is stronger for the end. But a door that says `BUSY` to everybody as long as two ask would pass. **The code does not do that:** in my test the attempt with the reservation got all four answers beside two others that asked without a pause, after a few repeats. That test ends when it is answered and not after a time, so it does not depend on the machine.

### Condition

- **C88, before 6j:** `TestReviewT66i6AnAskerIsAnsweredBesideTheOthers`, or one like it, is in the tree.

### What ran

- With the race detector, on four cores: the three tests over a life (lost authority, all three nodes at once, transactions) 200 times each, four processes at once, each run with a tenth of the points, so 14283 single points. Two attempts at once, work that hangs, the one set of rights, and the asker beside the others: 200 times each, beside other load. All pass, no race.
- **A first round of the three did not pass, and does not count.** Ten processes ran at once, and my test with transactions left what watches a right behind in each run, so the container had no memory left: five processes were killed, and 189 lines of failure came, each for a time limit of two minutes or for sessions that did not settle in time. None was a lost write or a wrong frontier. The test now ends that watcher, which in a node ends with the next install. With that, and four processes at once, no time limit was reached.
- The quick set, of my tests branch against f377421c, where the branch left main: PASS, no failure. My tests of all parts and four of the author's also pass on the state merged with main at 95669e71, which merges without a conflict.
- **One of my checks was wrong, and the code was not:** it looked for the writes in the view of A, which goes with the authority. It now looks at the grants on the disk and at the selected cut.
- Eleven changes that break the code on purpose, against my tests only. Nine are seen, one of them by a test that hangs until its limit. Two change nothing by themselves, a new count at each asking and new rights at each install, as the node and its roles each keep the same objects.
- golangci-lint 2.15.0 on both packages with their tests, with both limits at 0: nothing.
- The documentation checks, on this branch. **It is based on the branch of part 21, not on 777a4bba:** there `docs/Index.md` has 6 bytes left, and the line of this file does not fit. Whoever merges this file must first make room for about 125 bytes.

### Not checked in part 22

- The lab, FreeBSD, a real etcd, a disk that really hangs, and the real daemon with the key on.
- An older build was not run on such a disk; that row is by reading.
- What a controller does with these answers: there is none before T9.
- The author's long runs were not repeated, and no full suite was run.

## Part 23: db1d263f, slice 6j, with C33, C40 and C85

**PASS with conditions**, C89 to C91. It may be merged: none of them is due for that. With the key on I found no answer that was given and then not held, no node that serves beside an answer, and no answer in an emergency that the registry on the disk shows. With the key off nothing changes.

### The attacks, in the order asked

| Attack | Result |
|---|---|
| 1. The end in the middle of a step | A real daemon, all four steps, a wrong asker beside: `SIGTERM` right behind the ask, two of them once the step is on the disk, and `kill -9` right behind one. What the controller got every later launch gives, byte for byte; what it did not get is `OTHER_LAUNCH`, or was stored. The node never serves beside it, and ends cleanly |
| 1. A second signal | It does nothing: both are caught until everything is closed. One that comes behind that ends a process that had nothing left to do. Only `kill -9` cuts the end short, and that is a crash like any other |
| 1. A disk that hangs, an answer after the close | By reading: each wait has a limit, and on a limit the process ends with everything open. The sessions are through before the store closes, so no answer leaves later. The author's tests hold a session and a step for this; I repeated neither |
| 2. A registry that is damaged, cut, gone, or put back in part | Behind an emergency, each of the 8 files of both stores alone, 228 ways: never *normal*. A pipe in place of a file is refused at once and holds nobody |
| 2. An emergency that begins during looks | Eight at once beside the operator's command: once one look has refused, or the command is through, none says *normal* again |
| 2. The whole registry put back to the start, as from a snapshot | *Normal* again, though this process saw the emergency: finding 88 |
| 2. Is the look under the lock of what it decides? | **No,** and it cannot be: another process writes the registry. Between the second look and the answer the third one catches it: the answer is kept and not given. Behind the third look it goes out, which is the same as an answer from just before the emergency: finding 89 |
| 3. Many and bad sessions | One node opens session after session with four asks on each and reads nothing. Another one is answered each time; at most one session for each peer is served, and none behind the end |
| 3. Two candidates at once | etcd takes one attempt for a volume. The second one, asking beside the first at all four steps, hears `PERSON(refused)` each time, and the first one gets the same bytes at each repeat |
| 4. `kill -9` | Row 1, at points other than the author's |
| 5. The older build | The author is right, and the text is in `Configuration.md`. It is missing where one rolls back: finding 87. A mark is possible: C90 |
| 6. Can a flood hide the line that matters? | Not that of another node, nor another reason: names come from certificates, so there are fewer lines than places for them. **Within one node and one reason yes:** only the last event is shown, the others are in the count. That is enough to know which node it is; no condition. Test: `TestReviewT66jShowsWhatAFloodHides` |

### With the default configuration

**Nothing changes.** By reading: without the key there is no log of refusals and so no hook at the transport, `serveAsks` starts nothing, the node is given no look, and the two new calls at the end return at once. `barred` has the same two questions in the same order. The author's test compares sessions, goroutines and log with the key on and off. The default of the key is still off.

### Finding 87: the rule on older builds is not where one rolls back

`Configuration.md` and part 12 have it. The comment at the key in `config.go`, new in this slice, does not. Nor does the runbook part of `Versioning.md`, which names only the coming `participant-v2`, where the older build refuses by itself; here it does not. And `Packaging-and-rollout.md` tells one to keep a *known-good rollback set*, which is the very mistake. There are no release notes.

### Finding 88: the look forgets that it saw an emergency

`StillNormal` compares with the record of the start and remembers nothing. If host store and audit store are both put back while the daemon runs, it gives answers again. The next start does not find it either, as its witness is of that same record, unless one start saw the emergency with the boot gate on. To put back a registry is a grave mistake whatever this node answers. So **low**, and no condition; one word in RAM, *refused once, refused until the next start*, would end it for the running daemon. Test: `TestReviewT66jShowsALookForgetsAnEmergency`.

### Finding 89: an answer from just before an emergency is still good after it

A controller that has all its answers can go on although this node is in an emergency now. The look at the node cannot prevent that. What prevents it is the end of the takeover: `Activate` compares the policy in etcd, its mode and its revision. But an emergency begins just when etcd may be away, and then its policy is still the normal one. There is no controller today, so nobody can do this yet.

### Conditions

- **C89, text, before the key is set on any node:** the comment at the key, the runbook in `Versioning.md` and step 3 of the rollout in `Packaging-and-rollout.md` say that behind an answer no build before 6a may start, so the rollback set has none.
- **C90, before the key is set on a volume that may not be lost:** a node that stored an answer also leaves a mark that a build before 6a obeys. **There is one:** that build refuses a volume in whose directory of `promise-v1` it finds a name that it does not know. I ran the real build of `4109aad2e^` behind a `D3` with such a file: `QUARANTINED`, where it installs without it. This build has to know the name first, and to write it before the answer. It helps only while the older build runs with the promise keys, and not against a control directory from before the answer, so the text stays. For a volume that may be lost the order of the upgrade is enough: a later build can write the mark for answers that are there already. Test: `TestReviewT66jAMarkThatTheOlderBuildObeys`.
- **C91, before a controller activates a successor (T9):** it looks at the registry of its own node, as the door does, right before that; and T12 before `I3` at each node. Or the spec says why the policy in etcd is enough while etcd was away.

### What ran

- With the race detector, four cores, eight processes at once: the end in the middle of a step 200 times for each of the four steps, each with three ways to end; two candidates, many sessions, the pipe, and the looks beside a publish 200 times each. All pass, no race.
- **A first round of the end failed in some runs, and does not count.** My test wanted a clean exit after two signals. The second one can come when the daemon has closed everything and catches none any more. The test now takes that only if the admin socket, which goes before the node is closed, is gone.
- The quick set of my tests branch against c8ffc9ff: PASS, 295 s. It ran before that one change of a test.
- Without the race detector, once, whole: `daemoncli`, `hostreg`, `normalnode`, `participant`, `transition`, `sequencer`, `simtest` and `transport`. All pass, and all `TestWho...` with them.
- Eight changes that break the code on purpose. All are seen: three of them by my tests, the others by the author's, among them an end that does not wait for the sessions and a door that never looks.
- golangci-lint 2.15.0 with both limits at 0 on `daemoncli` and `hostreg`: nothing in what 6j or I wrote. It names two older places, `supervise_refuse.go:134` and `launch.go:22`.
- The documentation checks, on this branch, which is based on that of part 22, as `docs/Index.md` has little room.

### Not checked in part 23

- The lab, FreeBSD, a disk that really hangs, several nodes that are not on one machine.
- How long a look takes at a registry with a long history. If it is over a sixth of the read timeout, 5 s by default, the node answers nobody: safe, but a takeover then needs a person.
- An emergency entered by the real operator's command beside a real daemon in the moment between two looks; the tests write the registry by its library.
- The author's runs were not repeated, and no full suite was run.

## What is open of T6, parts 1 to 23

**T6 is not done with 6j.** It is the last slice of step 6. Step 7, the asker's side, and step 8, the proof over three daemons, are still to be built.

| Due | Open |
|---|---|
| **The merge of 6j** | Nothing |
| **The key, on any node** | **C89.** Until T9 and T12 are there each step ends the volume for good, as `Configuration.md` says |
| **The key, on a volume that may not be lost** | **C90** |
| **The lab** | Nothing of its own: with the key on, C89 first. No part was ever run there |
| **Step 7 of T6** | **C18**, an ask goes only on a session that will live long enough: built at both ends, unused; **C20**, the asker reads its reservation again before each repeat; **C21**, it does not read the reason of an unknown verdict. C22, `OTHER_LAUNCH` from the launch that was asked, is in the codec already |
| **T7, or before `WayOut` has a caller** | **C66**, code: `worse` still does not ask for a retirement. **C49, C46**: a way to read `Kept` and one to end an attempt |
| **T8** | **C61**, the seal of a stopped A that lives, before anybody hands in evidence. **The node's own stream promises** go to `Startup` before the first report is written |
| **T9** | **C2**, `C4` asks for later launches too; **C5**, what completes a `C2` without a last frame; **C14**, `fence.Closer` goes on after *rediscover*, still so today; **C15**, the start of the next attempt; **C32**, the last frame is no frontier; **C91** |
| **A second version of the store, or another step** | **C6** of the second file: the rule for a newer build that writes to another directory |

All others of C1 to C88 are closed. This list is from my reports and the condition tables of the spec; C14 and C66 I looked up in the code again.

**The two gaps that the author names** do not belong to T7, which is a library that makes a view.

- **A controller cannot ask its own node.** Step 7 of T6: it needs a second carrier into the same door, with the launch of this node as the asker, so etcd is asked for it as for all others. At the latest before T9, whose controller is on B or C and must stop its own node too.
- **No daemon reports a closure as SERVING**, so none with the key takes a write. The report for the successor is T12's (`V1`). But the first authority, which no takeover made, needs one as well, and no row has that: **T17 should get it,** as it puts that authority into etcd and can say that nothing is to be recovered. Until then the key can be shown in tests only. That is a gap of use and not of safety: it fails closed.

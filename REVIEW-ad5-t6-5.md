# Review of ad5, T6, fifth file: the session at the node, and the door of a serving node

> **What:** independent safety reviews of slices 6i-4 (be944be7) and 6i-5a (e47d4a66) of T6. Conditions C82 to C86, findings 80 to 84.
> **When:** before slice 6i-5b lets a serving node answer, before 6j gives a daemon the session, or when a condition from C82 on is closed.
> **Sections:** the two tables; Part 19: the session at the node; Part 20: one set of rights and the exchange at an install. Each part: the attacks, the default configuration, the findings, the conditions, what ran, what was not checked.

Independent safety reviews of 2026-12-25. They continue `REVIEW-ad5-t6-4.md`, which is on the branch of part 19; parts, findings and conditions go on from there. Report only: no product code or text changed.
Tests: branch `ad5-review-t6-6i-4-tests` for part 19, `ad5-review-t6-6i-5a-tests` for part 20 (`review_t6_6i5a_test.go` in `internal/normalnode` and in `internal/recovery/participant`).

| Part | What | Verdict |
|---|---|---|
| 19 | 6i-4, `ad5-t6-6i-4`, be944be7 against c2cf313a: the session at the node; C80, C81 | **PASS with conditions**, C82 to C85 |
| 20 | 6i-5a, `ad5-t6-6i-5a`, e47d4a66 against 2da51b03: one set of rights, and the exchange at the install; C82 to C85 | **PASS with one condition**, C86 |

| Condition | Due before |
|---|---|
| **C80**, the mark of an `I3` is not taken back by the node's own try | **closed** by a54605b2 |
| **C81**, the text says how soon a controller repeats after `BUSY` | **closed** by dca1aa09 |
| **C82**, a bad message is told whatever else ended the session, over the real transport too | **closed** by 7d5bc711 and 8cae338a |
| **C83**, one node cannot take the log of refusals away from all others | **closed** by 7d5bc711 and 8cae338a |
| **C84**, an ask with a wrong closure does not look like an answered one | **closed** by 7d5bc711 and 8cae338a |
| **C85**, 6j says what bounds the number of sessions, and ends them before what they use | the text **closed**; the code 6j |
| **C70**, for slice 6i-5a; **C73** | **closed** by 82cc35a9 (C70: `C1` and `C2` stay refused until 6i-6) |
| **C86**, the log tells how many refusals it left out, also if nobody asks again | 6j |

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

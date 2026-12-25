# Review of ad5, T6, fifth file: the session at the node

> **What:** independent safety review of slice 6i-4 of T6 (be944be7): the takeover session at a node, with C80 and C81. Conditions C82 to C85, findings 80 to 83.
> **When:** before slice 6j gives a daemon this session, or when a condition from C82 on is closed.
> **Sections:** the two tables; Part 19: the attacks, the default configuration, the findings, the conditions, what ran, what was not checked.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t6-4.md`; parts, findings and conditions go on from there. Report only: no product code or text changed.
Tests: branch `ad5-review-t6-6i-4-tests`, `review_t6_6i4_test.go` in `internal/recovery/participant` and in `internal/transport`.

| Part | What | Verdict |
|---|---|---|
| 19 | 6i-4, `ad5-t6-6i-4`, be944be7 against c2cf313a: the session at the node; C80, C81 | **PASS with conditions**, C82 to C85 |

| Condition | Due before |
|---|---|
| **C80**, the mark of an `I3` is not taken back by the node's own try | **closed** by a54605b2 |
| **C81**, the text says how soon a controller repeats after `BUSY` | **closed** by dca1aa09 |
| **C82**, a bad message is told whatever else ended the session, over the real transport too | 6j |
| **C83**, one node cannot take the log of refusals away from all others | 6j |
| **C84**, an ask with a wrong closure does not look like an answered one | 6j |
| **C85**, 6j says what bounds the number of sessions, and ends them before what they use | 6j |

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

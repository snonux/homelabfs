# Review of ad5, T6, fourth file: the steps at a serving node

> **What:** independent safety review of slice 6i of T6: its text before any code (4fb885cc), and its first four slices of code, 6i-1 (18fb7058), 6i-2a (f7c2db6b), 6i-2b (936f3379) and 6i-3 (865110e5), each with a verdict of its own. Conditions C67 to C81, findings 66 to 79.
> **When:** before a further slice of 6i is built or merged, or when a condition from C67 on is closed.
> **Sections:** the two tables; Part 14 (4fb885cc): the attacks, the findings, the conditions of before, the cut, what may go first, the new conditions; What ran and Not checked for it; Part 15 (6i-1); Part 16 (6i-2a); The text after its review (08c0608a); What ran for parts 15 and 16; Not checked in them; Part 17 (6i-2b and C74) and Part 18 (6i-3), each with what ran and what was not checked.

**Part 19 (slice 6i-4) and what comes after it are in `REVIEW-ad5-t6-5.md`,** which also closes C80 and C81.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t6-3.md`; parts, findings and conditions go on from there. Report only: no product code or text changed.
Tests: branch `ad5-review-t6-6i-text-tests`, `review_t6_6i_test.go` in `internal/normalnode`. Each shows what the code does today where a rule of part 16 decides. For part 15 `ad5-review-t6-6i-1-tests` (`review_t6_6i1_test.go` in three packages), for part 16 `ad5-review-t6-6i-2a-tests` (`review_t6_6i2a_test.go` in `internal/daemoncli`), for part 17 `ad5-review-t6-6i-2b-tests` (`review_t6_6i2b*_test.go` in four packages), for part 18 `ad5-review-t6-6i-3-tests` (`review_t6_6i3_test.go` in three packages).

| Part | What | Verdict |
|---|---|---|
| 14 | `ad5-t6-6i`, 4fb885cc against ba69f72f: part 16, its conditions and its cut; the texts of parts 7, 12 to 15 that came with it | **PASS with conditions**, C67 to C73 |
| 15 | 6i-1, `ad5-t6-6i-1`, 18fb7058 against 08c0608a: C47 and C52 | **PASS with conditions**, C74 and C75 |
| 16 | 6i-2a, `ad5-t6-6i-2a`, f7c2db6b against 08c0608a: the client of etcd | **PASS with a condition**, C76 |
| 17 | 6i-2b and C74, `ad5-t6-6i-2b`, 936f3379 against af8560b3: an ask ends with its time | **PASS with conditions**, C77 and C78 |
| 18 | 6i-3, `ad5-t6-6i-3`, 865110e5 against a33aed8a: an install that waits goes first; C69, C75, C77, C78 | **PASS with conditions**, C79 to C81 |

The text 08c0608a meets C67 to C73 [as texts](#the-text-after-its-review-08c0608a). What is due as code stays due with the slices of its table, where 6i-2 is now 6i-2b, and 6i-5 is 6i-5a and 6i-5b.

| Condition | Due before |
|---|---|
| **C67**, no step begins after the end of its ask | **closed** by 6i-2b |
| **C68**, the disk that hangs for ever: the end of the daemon, and the other locks of the status | **closed** by 6i-2a and 6i-2b, but see C78 |
| **C69**, an install really does not wait, and leaves no mark if it is refused anyway | **closed** by 6i-3 |
| **C70**, `C1` and `C2` are refused wherever this launch served, not only where it serves now | 6i-5 |
| **C71**, 6i-5 in two; its row names what a false `D4` costs | 6i-5 |
| **C72**, a person at a stopped node that serves is told what ends it | 6i-5; for a kept promise 6i-6 |
| **C73**, small contradictions in the texts | 6i-5 |
| **C74**, no return of a session lifts a bar under a stopped right | **closed** by c02306b3 |
| **C75**, part 14 names the open that makes a moved pointer durable | **closed** by 2149b4ac |
| **C76**, a client that nobody can open is told as long as that lasts | **closed** by 6i-2b |
| **C77**, a step has its own copy of the request | **closed** by 4e7f6cee |
| **C78**, the end of the daemon beside a hanging write of its own | **closed** by 50c4945a |
| **C79**, the test helper `ended` waits for an ask that has not come to the place yet | the merge of 6i-3 |
| **C80**, the mark of an `I3` is not taken back by the node's own try | a daemon that takes an `I3` |
| **C81**, the text says how soon a controller repeats after `BUSY` | 6i-4, text |

## Part 14: 4fb885cc, the text of slice 6i

**PASS with conditions.** I found no order of steps in the rules in which an acknowledged write is lost or two nodes serve. The reason is one sentence of the part: only `C2` closes, and a `C2` answers only after stop, drain and
the count of grants, all on **one** set of rights. Two gaps can cost an outage (findings 66 and 70), one lets the dangerous answer in one slice too early (finding 68). Each is cheap to close in the text now.

### The attacks

| Between the steps | Result by the rules |
|---|---|
| A crash after the stop, before the answer is stored | Nothing was answered. After `D3` or `D4` the next launch installs again, which is right; after a kept `C1` the floor holds it |
| A crash between promise, close and answer of `C2` | The promise is synced first, the answer last. The repeat finds the promise again. The old launch needs its exclusion |
| A message lost, doubled or late | The key and the bytes name the request; a repeat gets the stored bytes or `BUSY`. **A late one can still stop a node: finding 66** |
| A session that ends or is replaced in a step | The waits end, the step ends, nobody gets a second reply |
| A disk that hangs in the step | Place and door stay taken, so no second step and no install passes it. **The install itself hangs: finding 67. The end of the daemon too: finding 69** |
| A clock that jumps | No rule proves anything by time. Time only ends waits and marks, so a jump costs a repeat. The part does not say *monotonic* (C73) |
| An install that fails | The steps of before stay, with the rights of the released roles, so what they say is true. **But see finding 68** |
| Steps and roles with two sets of rights | Excluded by rule 1 of the door. Today there are two: `stepsUnder` makes fresh ones and `takeRights` others. Nobody asks yet |
| A right of the shared set that the making of the steps stops by mistake | `newNode` stops what the floor closes. I read each error of `Closed` but *incomplete*, which is left out: none passes in the life of a launch. So a shared right is never stopped for a cause that goes away |
| Two attempts, or two askers | One place, `BUSY` for the others. Etcd and the promises decide who wins |
| Asks without a pause beside an install, and the reverse | The mark lets one install in, then asks again. An install tries each second, and the mark lives 13.3 s, so it is not missed |
| Somebody without the right | Learns only what etcd says. Its looks hold up its own node only |

**What an answer proves, and for how long.** `D3`: the gates of that launch are stopped; stored, it holds later launches of the node too, until a successor. `D4`: what was in the RAM of **that** launch at that time. Writers without a right go on after it,
and it is worth nothing from a later launch. `C1`: the promise is kept, for good. `C2`: the rights of that launch are closed, for good, and the frontier is final. Parts 8, 12 and 14 say all of this, and part 16 contradicts none of it.

### Finding 66: a step can begin after its ask has ended

Part 16 says what a step does that **runs** when the time ends. It does not say that none may **begin** then. Today one can: where the attempt is known no read of etcd is left that would notice the end, and the place is free. Steps: the controller asks and gives up, or its session ends; the
node comes to that ask late, for a disk or a lock held it up; it stops the gates and stores the answer. In my test 12 of 20 asks whose time was over **before they came** were answered with a stored `D3`. At a serving node that is a healthy node stopped for good, for a controller that was told
*not yet* and may have given the attempt up. No write is lost. Test: `TestReviewT66iShowsAStepThatBeginsAfterItsTime`.

### Finding 67: an install does wait for a step that hangs

Part 16: *the install does not wait itself*. Today `installOrHold` asks the stored answers **before** it comes to the door, and `Held` takes the lock that a step holds over the syncs of its answer. So `InstallAuthority` hangs as long as that disk does, with its own lock held, and with it the loop
of the daemon that calls it each second. By reading, the same holds for a `C1`: the try completes the startup floor, and `Startup` waits for the lock that `Promise` holds over its sync. C64 frees only what the *status* shows. Test: `TestReviewT66iShowsAnInstallThatWaitsForTheDisk`.

The other way round for `I3`: it comes to the door first and to the stored answers after that. So an `I3` that an unreadable answer refuses each time **does** leave a mark, against the rule, and keeps askers out for one turn at each try.

### Finding 68: `C1` and `C2` get in one slice early

6i-5 refuses `C1` and `C2` *at a serving node*. A node that served and lost its authority to an install that failed is a **held** one, and there they are answered. It keeps the steps of before by rule 3 of the door, or gets them by its next try. But its launch granted, chose and wrote. So a
`C2` with a real frontier is possible before 6i-6 and its review, which is what the cut is there to prevent. Today it is so too: such a node keeps a promise when it is asked, and with a set of rights that its roles never had. No daemon asks, and in a daemon nothing runs an `I3`. Test: `TestReviewT66iShowsAPromiseAtANodeThatServed`.

### Finding 69: a disk that never comes back

- **The end of the daemon** waits for the step. If the disk never returns, neither does the daemon. That is no worse than today, but the texts of the status answer a bad disk with *restart this daemon*. To end the process without closing anything is a crash, and each step is built for that.
  The part should say so, or give the wait an end.
- **C64 is wider than the answer store.** `Held`, `AdminTakeover` and `RestartWait` take the lock of the installed authority or that of the roles. An install holds both while it releases the old roles, which waits for a publication that runs, so for a sync. So *no lock that is held over a sync* would still be false during an install.
- A new client of etcd reads certificate files. Beside a disk that hangs, *a read puts a new one in place at once* needs that this happens outside of the shared lock.

### Finding 70: a stopped node that serves tells nobody what ends it

`not_installed` with its `needs` exists only at a node **without** an authority. By rule 5 a node stopped by a `D3` keeps its authority. There a person sees a line of the attempt with `unanswered`, whose `needs` speaks of refusals only, and `WAITING(sequencer-gate)` at A. Nothing says whether a
restart helps (no answer is stored) or only a successor does. So C41 is met for held nodes only. And after `C1` or `C2` without an answer the sentence *holds the node only until its next start* in `Configuration.md` is false: the promise may be kept, and then a restart turns a node that waits into one that is `CLOSED`.

### Finding 71: a false `D4` is not only an outage

The row of 6i-5 says *no split history, as neither is a close*. The first table of the same part says better: after a false `D4` a successor *does not wait for a frame that it needs*. *Nothing was pending* is evidence (6), and if that node is lost afterwards nobody can correct it. At B it would be the only word on an acknowledged write. So `D4` belongs to what 6i-5 can lose, and to its tests.

### The conditions of before

| Condition | In the text | Right place? |
|---|---|---|
| C33, C34 | Parts 12 and 15, `Configuration.md` | **Met.** The way over a proved successor holds: the record names the attempt's predecessors, and an authority that is one of them closes the way |
| C39 | *The place*, 6i-3 | Yes, with C69 |
| C45 | *An ask and its time*, 6i-2 | Yes |
| C47, C52 | Part 14, 6i-1 | Yes, in code, the stricter of the two ways that I had left open |
| C51, C57, C59 | Part 14 | **Met** as texts |
| C54 | *An ask and its time*, 6i-2 | Yes, with C67 |
| C61, C66 | Parts 14 and 15 | The texts are **met**; the code stays due in T8, and before T7 or a caller of `WayOut` |
| C64 | Part 15, 6i-2 | Yes, but narrower than its own sentence (C68) |
| C63, C65 | ab6baa43 | **Met.** They are not in the table of part 16, and need not be |
| C40 | Part 13, 6j | Yes |
| C28, C29, C31, C38 | Built. Rule 2 of the door keeps C28 and C38 | Yes |

### The cut and its order

**The order is right, `C2` last.** Each slice is off on main: no daemon reads an ask before 6j, and the two that touch what runs with the key or without it say so in their rows (6i-1 the pointer, 6i-5 each install).

| Slice | Alone on main | Small enough |
|---|---|---|
| 6i-1 | Yes. Its risk is the path without the key | Yes |
| 6i-2 | Yes | It has six things. The client of etcd shares no code with the others; better as a change of its own |
| 6i-3 | Yes, after 6i-2 | Yes |
| 6i-4 | Yes: held nodes, fake carrier | Yes |
| 6i-5 | Only with C70 | **No: two** (C71). The exchange runs at every install with the key and can keep a node from starting; `D3` and `D4` need somebody who asks. One set of rights is also what every later answer hangs on |
| 6i-6 | Yes | Yes, once the exchange is behind it |

### What may go first

**Without the key nothing of 6i-1 to 6i-3 improves what runs today.** 6i-1 changes code that runs there, for a right that nobody can stop yet, so it is no hurry and may go at any time. With the key:

- **The client of etcd (6i-2): yes, this one first.** The startup floor of a held node and, since 6h, the reader of the status share it now. A failed read makes the others wait. It needs nothing else.
- C64 (6i-2): no gain yet, as no daemon stores an answer.
- 6i-3: a name for two installs that meet helps the tests of today. A daemon has one installer, so there nothing changes. The mark needs 6i-2.

### The new conditions

- **C67, before 6i-2 is built:** a rule that nothing has its first effect after the end of the ask, also with the attempt known and the place free: the time is looked at once more right before the rights stop. My test turned round.
- **C68, before 6i-2 is built:** the part says what the end of the daemon does beside a disk that never returns. The status waits for no install that waits for a disk, or part 15 names that case. No file is read under the lock of the client.
- **C69, before 6i-3 is built:** an install comes to the door, or back, without the locks that a step holds over a sync, those of the answers and of the promises. `I3` looks at the stored answers before the door too, and again behind it. An install that is refused before the door takes back a mark that it left. My test turned round.
- **C70, before 6i-5 is built:** until 6i-6, `C1` and `C2` are refused under an authority that a role of this launch was ever built on. My test turned round.
- **C71, before 6i-5 is built:** first one set of rights and the exchange at the install, where a serving node still refuses all four steps; then `D3` and `D4`. The row of the second names a false *nothing was pending*, with a test at B and A that a frame which came after the answer would fail.
- **C72, before 6i-5 is built:** the status of a stopped node **with** an authority says whether the answer is stored, and what ends it, as for a held one. *Before 6i-6:* the texts that say *a restart helps* leave out a kept promise.
- **C73, with 6i-5 at the latest, texts:** the time of an ask and of a mark is monotonic. Rule 3 of the door says which steps win after a failed install, those *of before* or those of the authority on the disk, for the next try of today puts the latter in. A stored `D3` or `D4` about a predecessor that is gone is given or refused like a stored `C2`; today the first is given and the second is `PERSON(unknown-predecessor)`.

## What ran

On 4f829a56, which is 4fb885cc with my tests:

- My three tests, five times with the race detector: pass, so the three findings are open.
- Of my tests of 6h those of findings 61 and 62 still pass, as C66 and C64 say. `TestReviewT66bAskOrInstall` eight times: it did not fail here, so its rare refusal is the author's report.
- golangci-lint 2.15.0 on my new lines: nothing. No suite, no quick set: nothing of the product changed.

## Not checked

- Any code of 6i: there is none. Findings 69, 70 and 71, and the part of finding 67 about promises, are by reading.
- How T7 to T9 use `D4` and the frontier, beyond what the parts say.
- The lab, FreeBSD, a real etcd.

## Part 15: 18fb7058, slice 6i-1

**PASS with conditions**, C74 and C75. I found no acknowledged write at risk and nothing that changes without the key. It may be merged now.

### What runs today: the pointer without the key

| Attack | Result |
|---|---|
| A new wait or lock | None. The permit asks what it asked before, in the same order: the install, the floor, the closure of A. Without rights it gives back a function that does nothing |
| Other calls to the disk | None: the diff touches only what stands around the rename. The right covers the rename and one sync of the directory, and the removal of the spool if the rename fails |
| The rename or its sync hangs | A write and a read of another node, and the status, go on beside it, with the key and without |
| The right is not given back | It is, once, for a failure of every step of a publication, before and after its effect. It goes back before the lock of the store does |
| A node that is not A, or a closure that is gone | As before: nothing to hold |

### With the right

| Attack | Result |
|---|---|
| A stop around each step of the pointer, whole, with a rename that fails, a sync that fails, a file that goes bad | `Drain` ended each time. No pointer moved after it; a damaged one got back the bytes that this launch had made current |
| `Drain` beside a disk that hangs | It waits as long as its own time and says so, and ends once the disk goes on. The ask then gets no answer, which is right |
| A repair without a right undoes what a successor did | No. The store has one user from open to close, by the lock of its directory. A whole pointer to a checkpoint that this launch does not know is refused and left. Only a damaged pointer, or one to the checkpoint before, is written again. A later authority in the same process uses the same memory of what is current |
| A stopped origin beside one that is not, 500 random lives | It writes a DECLINE only where the other does, and always if only the stop is in the way. After another reason that it noted, none |

### Finding 72: an open can make a pointer durable after `Drain`

The rename of a pointer takes effect and its sync fails. The right is given back, as it must be. The next pass opens the store again, which syncs the directory and takes that checkpoint as current, under no right. It looks at the right before the open, so this needs a stop between the two. The pointer does not
move on the disk, and the checkpoint is true and whole, so nothing is lost. But part 14 names as the only exception what *this launch had made current before the stop*, and this one was not current yet. Test: `TestReviewT66i1ShowsAPointerThatAnOpenMakesDurable`, in the store alone.

### Finding 73: a session that returns lifts the bar if the stop was not heard yet

Part 14: *nothing lifts it again under this authority*. The steps: the right is stopped and drained, and the origin has not asked it since; the session ends, which bars the DECLINE; the session comes back. `Return` looks only at what the origin noted, finds *away* and opens the origin. Then a cancelled operation
gets its DECLINE. That needs `Config.Resume`, which every origin with clients has; the author's test has it off, so there `Return` refuses for the operation in doubt. **No harm:** the session is back, an origin without a stop writes the same frame, and it only rules a COMMIT out. A COMMIT or a new request
is still refused. If the stop was heard first, the bar stays. Test: `TestReviewT66i1ShowsAReturnUnderAStoppedRight`.

### Conditions

- **C74, before 6i-5b:** `Return` asks for the right first and notes the stop, so an origin whose right is stopped never comes back. Or part 14 says that a session that returns before the origin hears of the stop does lift it, and why that is harmless. My test turned round, or kept with that text.
- **C75, text, before 6i-5b:** part 14, point 7 of the sequencer's gate, also names the open after an uncertain rename.

C47 is met but for finding 73, and C52 is met.

## Part 16: f7c2db6b, slice 6i-2a

**PASS with a condition**, C76. It may be merged now, and it helps a held node of today.

| Attack | Result |
|---|---|
| An older answer after a newer one | Not for one who asks again: each read is a linearizable one of etcd, whichever client carries it, and the floor and the status each ask in one goroutine, one read after the other. A read that began earlier can end later with an older answer. That was so with one client too, for reads beside each other |
| A client closed under a reader, or twice | No. The count and the choice of the client are under one lock. Six readers, openings that fail or are slow, and the end at a random moment, 30 lives: none closed under a read, none used after its end, none closed twice, none left open |
| Clients without a bound while etcd is away | Never more than one for each running read, the one in place and the one that is opened. A read ends after 5 s by default. With real clients many failed reads left no goroutine behind |
| A certificate changed half way | Half a file, or a new certificate with the old key, opens nothing: the old client stays and the error says why. Once both files are there the next failed read takes them. New trust roots with an old pair do open, fail at the handshake, and are replaced after that read |
| A caller that relied on `Close` waiting | None. The daemon closes the clients after the node, and the node waits for its own readers first. What an opening leaves behind the end closes itself |
| An opening that never ends | The others go on with the old client. No second one is opened, so there is no new client until that disk answers. Before, everybody hung there |
| etcd refuses the user of the certificate | No new client, so new files are not read until a restart. That is unchanged, as it is no *unavailable* |

### Finding 74: an opening that hangs is told once

Only the read that began the opening says *opening one takes longer than this read*. Every later one says that etcd is away and nothing else, for as long as the disk with the certificates hangs. So the status of a held node sends a person to etcd, and the bad disk is at this node. Test: `TestReviewT66i2aShowsAnOpeningThatHangsIsToldOnce`.

- **C76, with 6i-2b:** while an opening runs longer than `openingWait`, each read that fails says so. My test turned round.

C45 is met for the client, and so is the sentence of C68 about it.

## The text after its review: 08c0608a

**Yes, it meets C67 to C73 as texts.** C67 is a rule of its own, with the look right before the rights stop. C68 gives the end of the daemon the time of one ask and calls what follows a crash, takes the files out of the lock, and part 15 names the install as what the status still waits for. C69 names both locks, and `I3` looks before
the door and behind it. C70 refuses by what this launch ever built, not by what is installed now. C71 cut 6i-5 in two, and the row of 6i-5b names the write that a false `D4` can cost, with its test at A and B. C72 has a table for the stopped node that serves, and the kept promise is out of *a restart helps* in part 15 and in `Configuration.md`. C73
says monotonic, *until the next try of the node*, and one answer for a stored step about a predecessor that is gone. I found no new contradiction; the sentence *or by the end of the daemon* about the old client is put right by 6i-2a. The code of C67 to C73 stays due as the table of part 16 says.

**For the merge:** both slices change neighbouring rows of the cut in part 16, so git reports a conflict there. Both sides are to be kept. The code does not touch.

## What ran for parts 15 and 16

- **Part 16, with the race detector under load, 200 times:** my five tests and the author's six of the client (`TestAnOpeningThatHangs`, `TestTheEndBesideReads`, both `TestReopeningGrants`, `TestReviewT66dAnAskWaitsForNoOtherRead`, `TestReviewT63NoClientAfterClose`): all pass.
- **Part 15, the same, 200 times:** my two tests with goroutines and the author's `TestReviewT66fNoPointerMovesAfterTheDrain`: all pass, on 81e2ba44. A first run found a race of my own test, which listed the directory beside a pass that removes its spools; that is cured, and it was no fault of the product.
- My tests of the origin and of the store have no goroutines. The store's ran 20 times with the race detector.
- Eleven changes that break the code on purpose, five in 6i-1 and six in 6i-2a: the author's tests see each one. Mine see nine: not a stop that clears the bar of an earlier reason, nor an old client whose last reader had gone.
- golangci-lint 2.15.0 on my new lines: nothing.

## Not checked in them

- The lab, FreeBSD, a real etcd that answers: its reads were judged by the code of `internal/coord`.
- No suite and no quick set. Finding 72 was shown in the store alone, not in a node with a stop between the look and the open.
- That nobody but the producer opens the store to write is by a search of the code.

## Part 17: 936f3379, slice 6i-2b, with C74

**PASS with conditions**, C77 and C78. It may be merged now. I found no yes that is not on the disk, no lasting no for something that was granted, and no step that begins after its time.

| Point | Cured? |
|---|---|
| C45, one look for each asking node, and an ask ends with its time | **Yes** |
| C54, the waits of a step end with the ask; what cannot end keeps place and door | **Yes** |
| C64, the status waits for no answer that is being stored | **Yes** |
| C67, nothing has its first effect after the end of the ask | **Yes** |
| C68, the end of the daemon beside a step at a disk that hangs | **Yes, as it was asked.** A hanging write of the daemon itself is another case: finding 76 |
| C76, an opening that hangs is told by each read that fails | **Yes**, for as long as it lasts and no longer |
| C74, no return under a stopped right | **Yes**, in every order |

### With the default configuration

**Nothing of the takeover is on.** Without `all_origin_takeover` there is no door, no store of answers and no goroutine of either, and `EndSteps` returns at once. Three changes do run without the key:

1. **`run` of the daemon.** The dial loop has a goroutine of its own. The order is that of before: end of the loops, admin socket, node, journals. An end that comes in the middle of an install closes nothing until that install is through. One test of both orders passes on this branch and, unchanged, on main af8560b3. **I see no difference for a node of today.**
2. **The locks of the journals** (`Journal`, `Earlier`) are tried every 5 ms and no longer queued for. A free lock is taken as before, also by a caller whose time is over. Beside four writers without any pause it took 0.34 s on average, where a queue took 0.4 ms (race detector, each sync 1 ms). It always came. Only the catch-up (`all_origin_retention`) asks so beside writers, once for each install, so I ask for nothing here.
3. **`Return` of the origin** asks for a right. Without the key there is none, and it does what it did.

### The attacks

| Attack | Result |
|---|---|
| An ask that ends at a random time, by its limit, its session or the end of the daemon, 60 lives with a disk of uneven speed | A yes is always the bytes on the disk. A no was always `NOT_YET` or `BUSY`. If the rights had stopped, the status showed it |
| The late answer, once and twice, and at the next launch | The same bytes each time |
| The disk hangs at each call and **fails** after the asker has gone | 36 repeats got their answer, 60 were told `PERSON(store-failed)`; none a no for good. The next launch had what was given |
| A limit that is set too late: the look takes half the time, then the step hangs | One end for both together, with a session that is longer and with none. The place stayed taken, and nothing had begun when the read came back |
| `C1` or `C2` over two predecessors that keeps the promise for the first one only | See below |
| The end of a node beside asks of all steps, installs and looks at the status | It ends, no goroutine outlives it, a later ask is told `NOT_YET`, and the next launch has every answer that was given |
| A look at etcd whose client hears nothing, at the end of the daemon | The end does not wait for it. That goroutine does outlive the node until the client answers; it touches nothing but its own notes |
| An opening of the client that hangs, five readers at a time | Silent for the first 2 s, then told by each. Silent after it ended, with a client or without, and at the end of the daemon. The next opening counts from its own begin |
| C74: all 720 orders of a stop, its news, the end of the session, two returns and a revoke, with `Config.Resume` and without; and a return beside a stop | No return came back under a stopped right, and no DECLINE passed another bar. What a return did was done before `Drain` ended |

A free place can be called `BUSY` if the time is over at that moment. That costs a repeat and nothing else.

**A promise for one of two is right as it is.** It is the state that a power cut between the two writes always could leave. 104 times I ended the ask there. The same launch did the rest at the repeat. After a restart the first authority was closed, no answer was there, and the new launch answered both. If another attempt with
higher counters came in between, before or after a restart, it got both, and the first attempt was told *superseded* for both, never *done* for one.

**20 s is the right number.** The daemon's transport has a read timeout of 30 s, `run` gives it to the node, and the node takes two thirds. Part 14 of this review still says 13.3 s; that was the text of then.

**The tests that were turned round** still attack what they attacked, by reading their changes; none got weaker. My test of 6b now asks again on `NOT_YET`, which one look for each node makes necessary.

### Finding 75: a step goes on reading the request of an asker that has left

`Ask` returns while its step still runs, and the step reads the same bytes on. If the caller reads its next message into them, the step cannot finish its own answer: with the disk hanging at each call of `C1` and `C2`, the repeat had to write 52 times and not 39. **No harm today:** no session asks yet, no promise of the other message was kept and no wrong answer was
stored, as nothing with a promise begins after the end. It is a data race all the same, and nothing tells a caller of it. Test: `TestReviewT66i2bABufferThatIsUsedAgain`.

### Finding 76: the end still waits without a limit for a write of the daemon itself

The steps: a node without an authority writes its startup floor, or installs, and the disk hangs in that write. No step runs, or one that waited for that lock has given up. So `EndSteps` finds nothing, and `run` then waits for the dial loop without a limit. That was so before, and nothing is lost. But part 15 sends a person to *restart this daemon* for just such a disk, and
rule 6 of part 16 gives a limit for a step only. Test: `TestReviewT66i2bShowsAnEndThatWaitsForTheDialLoop`, where a read of etcd without an end stands for the write.

### Conditions

- **C77, before 6i-4**, which reads asks from a session: the door copies the request before the step begins, or `Ask` says that the caller leaves the bytes alone for good, and the session does.
- **C78, before 6i-5b:** with the key, the end waits for the dial loop no longer than for a step and then ends the process in the same way; or parts 15 and 16 say that such a daemon has to be killed, and why that is safe.

### What ran for part 17

- With the race detector, up to nine of these processes at a time, 200 times each: the random asks, the look at the end, one end for both, the failing calls, the bytes used again, the end of a node, the return beside a stop, the order of the end without the key. The promise for one of two ran 60 times. The two of the daemon (the opening, the dial loop) ran 200 times too. All pass.
- A first run of the end of a node failed because my build cache had filled the disk; it was repeated whole and passed.
- Eleven changes that break the code on purpose. Mine see eight, and the author's see one more. **Two are seen by nobody:** a `Return` that gives the right back at once instead of at its end, and an opening that is still told after the end of the daemon. Neither does harm by reading: the origin has its own lock, and a read after the end is refused before.
- golangci-lint 2.15.0 on my new lines: nothing.

### Not checked in part 17

- The lab, FreeBSD, a real etcd, a real disk that hangs. A process whose thread is in such a call may not end before the disk returns, whatever the daemon does.
- No suite and no quick set. `TestRetentionCompactsAnchors`, which failed once in the author's run and is said to be flaky on main: **I could not make it fail**, in 960 runs on this branch and 960 on main, with the race detector and partly under load. By a search, the retention files that it tests call none of the changed functions. So the reason is still open, and *flaky on main* is not confirmed here.

## Part 18: 865110e5, slice 6i-3, with C69, C75, C77 and C78

**PASS with conditions**, C79 to C81. It may be merged with C79, which changes a test only. An install and an ask never wait for each other, no mark stays for good, and I found no way in which `BUSY` becomes an answer or an end.

| Point | Cured? |
|---|---|
| C69, an install waits for no step, and leaves no mark if it has no chance | **Yes**, but see finding 77 for an `I3` |
| C75, the open that makes a moved pointer durable (text) | **Yes** |
| C77, a step has its own copy of the request | **Yes** |
| C78, the end of the daemon beside a write of its own | **Yes**, for the start, the startup floor and the install |

### The attacks

| Attack | Result |
|---|---|
| The place against a model of it: 400 lives of 200 moves in any order, with three installs and one without a chance | One has it at a time. An ask is refused if the place is taken or a mark is alive, and never else. No mark was lost, and none was there without a cause |
| Two installs and eight askers without a pause, over a slow disk | All get 15 turns or answers each. After an install was refused, no other step went before it |
| Can an install be kept waiting for ever? | Only by a step whose disk never returns. Else it has the place at its next try after that step |
| Can an ask? | An ask comes in as soon as the place is free and no mark is alive. Only a step that runs makes marks, so each waiting install has one turn between two asks |
| Can both wait for each other? | No. Neither waits: each is refused at once and comes again |
| A mark left behind by a cancel, a refusal before the door, or an installer that is gone | It ends after the time of one ask from its last try. After a crash there is none, as it is in memory only |
| The controller is told `BUSY` while its own first sending hangs, with eight repeats | Always `BUSY`, with the step that runs, never *never* or *a person*. When the disk returns all nine get the same bytes |
| The copy: every byte of the request is used again as soon as `Ask` returns, 40 lives with asks that end at any time | The race detector is silent, and the answer is that of the request |
| The bound of the copy | The count grows byte for byte as the message does. The largest that a message can carry is copied; one byte more is `NEVER(answer-too-large)`, only for an asker with the right |
| The end comes while the startup floor hangs, at each of 14 changes of the disk, before and behind it | The error names the floor. A copy of the disk at that moment opens, and the floor is completed to the same counters |
| The start hangs and comes back within the limit | It ends there, without another try, so there is no second limit |
| An `I3` that hangs before the lock of the roles while the node closes | The end does not wait for it. It finds the node closed and changes nothing |

**Nothing is closed under a writer** after an end by the limit: `run` returns the error, and the process ends.

### With the default configuration

**Nothing of the slice is on.** Without the key there is no door, no mark, no copy and no limit. What does change:

1. The start has a goroutine of its own. An end in the middle of it waits for it without a limit, as before.
2. The error of a refused `I3` keeps the names of its causes. No daemon takes an `I3`, and nobody in the product asks for these names.

### Finding 77: the node's own try takes back the mark of an `I3`

There is one mark for each authority, and two ways to install it. An `I3` that waits has its mark. If the node's own try for the same authority then fails before the door, for example only because etcd is away, it takes that mark back. The next ask goes first, though the `I3` would have got in. No harm today, as no daemon takes an `I3`, and the `I3` can come again. Test: `TestReviewT66i3ShowsATryThatTakesTheMarkOfAnI3`.

### Finding 78: an ask can come to the place after its time

The goroutine of a step may start late on a busy machine. The asker has gone, the place looks free, and then the late one takes it for a moment. It touches nothing. But whoever comes in that moment is told `BUSY`, where he waited before this slice. For a controller that is one repeat more. For the tests it is a red run now and then: the helper `ended` looks only for a free place, and the ask after it is told `BUSY`. That was 1 of 200 under load in `TestReviewT66i2bAnAskThatEndsAtAnyTime`. Test, with fixed steps: `TestReviewT66i3AnAskThatComesLateToThePlace`.

### Finding 79: nothing says how soon a controller repeats

Part 12 says that the controller *repeats* after `BUSY` and `NOT_YET`. Until now the node held it for a while; now `BUSY` comes at once. A controller without a pause would ask as fast as the network lets it, for as long as a disk hangs. It never closes and never gives up because of `BUSY`, which is right.

### Conditions

- **C79, with the merge:** `ended` also waits until no step is counted. The change is in my tests branch, in `ask_time_test.go`.
- **C80, before a daemon takes an `I3`:** the two ways have marks of their own, or part 16 says that the own try may cost an `I3` its turn.
- **C81, before 6i-4, text:** a pause between two repeats, for example a second.

### The tests that were changed

- **They still demand an answer.** `TestReviewT66dTogether` now ends with asks of the controller alone, which must have their answers. The branch asks all four steps there and 5506bc57 one: at the merge, keep the four. `TestAsksInstallsAndTheEnd` waits until an answer is stored and fails without one. `TestReviewT66bAskOrInstall` takes `BUSY` as one more way to be refused.
- **9ad9bf42 is right, and one kind was left.** It makes *not begun* and *in time* certain. The test also counts *stored late*, and only the speed of the machine decided that. In my branch three asks end while their answer is being renamed, so all three counted kinds are certain: those nine asks alone gave 3, 3 and 3 in five of five runs. My branch has your change in it.

### What ran for part 18

- 200 times each with the race detector, six processes at a time: the turns, the mark of an install that is gone, `BUSY` for the holder, the bytes used again, the three tests of the node (finding 77, the `I3`, the disk after the end) and the two of the start. All pass. The asks that end at any time failed once in 200 (finding 78). With the new helper they ran 400 times, with `TestReviewT66dTogether`, `TestAsksInstallsAndTheEnd` and the test of finding 78, five processes at a time: all pass.
- Once, without the race detector: `authz`, `origin` and `sequencer`, which use a changed package only in their tests; also `exit`, `fence`, `loss`, `placement`, `promotion`, `simtest`, `transition`, `promise` and `participant`. All pass.
- Eleven changes that break the code on purpose. My tests see eight, the author's the other three.
- golangci-lint 2.15.0 on my new lines: nothing.

### Not checked in part 18

- The lab, FreeBSD, a real etcd, a disk that really hangs.
- `normalnode` and `daemoncli` as a whole; the author's runs of them were still going.
- A journal that an install has begun when the end comes by its limit. I read only that it is as after any crash.

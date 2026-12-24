# PASS with conditions: the write floor on every node, `hb5-floor` 28917bd5 (first look: 8149f405)

> **What:** independent review of the write floor, the cure of H1 (a full disk after the grant ends all writing for
> good). **When:** before the merge, and before a node with `all_origin_client_io` runs on a disk that can fill.
> **Sections:** `hb5-floor-trim` (a change of its own, with its own verdict); Last look at `hb5-floor` before the merge (this decides for it); then the first look: Verdict; Conditions; Findings; The attacks; Not checked; What ran.

## hb5-floor-trim, 35e123a4

**PASS with conditions.** D1 is done: a release asks for room, for all three kinds of streams, and without room it writes nothing.

| | Condition | Due |
| --- | --- | --- |
| T1 | with trims off a copy takes no checkpoint below what is kept | with the merge of `hb5-floor-trim` |
| T2 | a low node can trim its copies too: it keeps the newest checkpoint of a replica that it can compare with its own frames | before the first trim |
| T3 | the question before a release covers the checkpoints in front of it, the intent and the anchor as well (below) | before the first trim |

**T1. The addition acts with trims off (test).** `trimWaits` goes by the kind of the frame alone. In a world without a lease holder and without a
reserve, B at the kept mark took 10 checkpoints of A. They come only in front of an ordinary frame, so they are few, and they stop at one slot;
but nothing ever gives that room back. A release needs no switch, there is none without trims. *Cure:* a checkpoint counts only if this node's own
stream has its reserve on (`trimmed(Own.Reserve())`, as `flushTurn` does); ask that only after the ordinary question said no, since `Reserve` is slow
with many streams. `TestReviewShowsCopiesGoDownWithTrimsOff`.

**What the open write can lose: nothing (test).** 60 small checkpoints one after the other, each taking 130 KiB: 16 are taken, then one whole slot is
left. The question and the write are one step under the receiver's lock, for copies, own checkpoints and releases alike. The second slot in doubt can lose all
of its room, as before. But the checkpoints can also take the room of what they make way for: **the release behind those 16 found none**, and then nothing
frees any. With real files of some KiB it takes far more of them. `TestReviewManyCopiedCheckpointsBeforeARelease`.

**Lock order: right (test, also with the race detector).** Own stream, then receiver, everywhere: flush, a copy's trim and `releaseRoom`; `Ingest` takes only the
receiver's lock and never the own stream's (read). Trims of all kinds, flushes, copies, writes, looks at the state and a disk that comes and goes,
for 3 s: nothing hung, no race, and all trims ended. A stop while the question hangs ends once the disk answers. New: the receiver is held
during the question, so with a hanging disk its status waits too (F3 again). `TestReviewReleaseRoomLockOrder`.

**A release that fails (test).** Each step from the spool on failed once with a full disk. Before the rename: no frame, no file left in the spool, the stream
goes on, and the trim ends later. The rename itself and the directory syncs after it close the own stream until a restart, as for any append, and the trims
stop with it. The question makes that rare; it cannot rule it out. `TestReviewAReleaseFailsAtEachStep`.

### A simple rule for what stays open

**Not "only when every node reports room".** A low node gets room only from trims, so one such node would end all trims for good, its own too. A report is
also old by the time it is used. The rule is the other way round: **a low node trims for itself first, and that needs nothing that it lacks.**

1. *Its own streams: works today (test).* B at the kept mark, without the last ordinary frames of A and C, trimmed its own and its earlier stream: the others
   take B's release. Then it has room, takes the ordinary frames, and the others' releases behind them.
2. *Its copies: does not work (test), and they are most of its disk.* A has confirmed more of C's stream than B holds. B cannot compare that checkpoint
   with a frame, so A counts as "UNKNOWN: no durable receiver checkpoint". If B's own stream has nothing sealed either, B is stuck. *Cure (T2):* B keeps, beside
   the newest checkpoint of each replica, the newest one within its own copy. It stays true, since what a launch has confirmed only grows. With that
   fed in by the test, B trimmed its copy with no more room. `TestReviewALowNodeFreesItself`.
3. *Intent and anchor (T3):* ask once, before the release, for all three files, and leave some room for a release when checkpoints are copied (one more frame
   is enough). Do not ask again before the intent: at that point waiting helps nobody, both are small, and the unlinks that free the room follow at once (read).

With 1 to 3 the ordinary frame needs no rule of its own. What is left is a node whose streams have nothing sealed that a checkpoint covers: only more disk helps there, and
the text should say so. `TestReviewShowsAnOrdinaryFrameHoldsUpTheOthersTrims` shows today's state.

**Text:** right against the code, but "What a trim waits for goes on down to one slot" must say "only with trims on" once T1 is in.

**Not checked:** real ZFS, a real small disk with trims, the size of real releases on disk, two low nodes at once. **D3** is not in this branch; it comes with my tests.
**Ran:** tests on `hb5-review-floor-tests` (`internal/normalnode/review_floor_trim_test.go`, `internal/replication/receiver/review_floor_test.go`), which has 35e123a4
merged in: for `hb5-floor` alone take 662cd261. Quick set of 278a3a8a: PASS, 234 s. Full race suite: not run, by the rule.

## Last look before the merge, 28917bd5

**PASS with conditions.** Nothing holds up the merge. C1 and C3 are done. C2 is answered by your measurement, which I have not seen as raw output.

| | Condition | Due |
| --- | --- | --- |
| D1 | G1: the trimming node asks for room before it begins a *release* of its own | before the first trim |
| D2 | G2: file the output of the ZFS measurement, and measure once with 2 to 4 MiB left too | before the first trim, or before a lab window relies on the floor, whichever is first |
| D3 | take `internal/daemoncli/review_floor_test.go` from `hb5-review-floor-tests` | with the merge |

**D3 is a fault of my own test, which you merged.** `TestReviewShowsAnOldAnswerPassesTheFloor` raced the machine against 5 s and
failed here in the quick set under load (528 KiB were left when the answer was renewed); the code is not at fault. Now the answer is renewed only
after the disk is full: 4 of 4 runs pass, after 11 s each. So "an answer 5 s old" in your text is what I measured in the first look, not what the test does now.

**Many awaited checkpoints cannot eat the room of an open write (test).** 300 streams with a release each, a node with only what it keeps, each frame
taking the most that one may take (130 KiB): 16 are written, then the rest wait, and exactly one whole slot is left, also when
the open write has none of its frames yet. If it goes on in between, more is left. If each answer is one frame old (0.13 MiB, about your 0.12 MiB
with a quota) the slot lacks one frame of 130 KiB; the largest real slot I found was 70 KiB of these 2 MiB. Five passes later nothing is
written twice, and with room all the others follow. `TestReviewManyAwaitedCheckpoints`. Why it holds: the question and the write of a
checkpoint are under the locks that copies and this node's other frames of that stream need too (read). A second slot in doubt can lose
its room, as the text says. With real sizes both fit into the one that stays. Without a lease holder no reserve is on, so nothing counts as
awaited: until the first trim F2 changes nothing in a running daemon (read).

**The order in `client_plan.go` is right (test).** Ledger, floor, then the comparison with the request, on every path. Below the floor a wrong
request and a right one get NO_SPACE, and at the floor the wrong one UNAVAILABLE. None leaves a slot, a frame or an ID behind, and the same ID is
granted afterwards. The disk is asked once for a plan. `TestReviewLedgerThenFloorThenComparison`; it fails with the floor before the ledger, and without the comparison.

**G1. A release asks nobody (test).** The retention of a node appends its release to its own stream with 0 bytes free by the answer. Now that awaited
checkpoints go down to one slot, that is the only frame that can wait and still takes from the open write. It is one frame for a stream, not
one for each pass, so small; but on a disk that is really full a failed append of one's own ends the writing (H1).
`TestReviewShowsAReleaseIsWrittenWithoutRoom`. *Cure:* the same question as for an awaited checkpoint.

**G2. The numbers cover 4 to 8 MiB, and F2 now works at 2 to 4 MiB.** I expect nothing worse there, but the margin above the slot is 0.13 MiB and
the measured lateness 0.12 MiB. I found no output of the measurement in the repository, only the table.

**Text against code.** The numbers (2.0, 4.1, 8.1 MiB), F1, F3 and the open point about a release that a node does not have yet are right. Three
small things, no condition:

- "it confirms a release this node has, or moves the pin of an old one": the first checkpoint of each stream after a start counts as awaited too (`awaited`).
- The table under "The write floor" still says that a receiver checkpoint waits, without the exception.
- "A known operation hears first that it is known" (`client_plan.go`) holds only with the permanent ledger. Without it a known ID gets NO_SPACE
  below the floor, not STALE (test). Harmless: an origin never sends a request twice.

**Not checked:** real ZFS; a real trim on a small disk; two slots really in doubt at one slot of room. **Ran:** the tests above and five wrong variants
of the code, each noticed by a test. They are on `hb5-review-floor-tests`: `internal/normalnode/review_floor_test.go`,
`internal/replication/receiver/review_floor_test.go`. Quick set of 662cd261: PASS, 416 s (more than the 5 minutes of the rule, since it covers all that `hb5-floor` has beyond the `main` I had here); the run before it failed on D3 alone. Full race suite: not run, by the rule.

# The first look, 8149f405

## Verdict

**PASS with conditions.** With a current answer about the free space the floor holds, and its numbers are generous. With
an answer that is some seconds old it does not, and H1 is back unchanged (F1). ZFS is reported to answer that way. The merge
makes nothing worse and nearly every case better, so F1 does not hold it up, but H1 is **not closed** for ZFS by this alone.

## Conditions

| | Condition | Due |
| --- | --- | --- |
| C1 | F1: in the documents, "The floor prevents that, unless somebody else fills the disk" is too strong. Say that the node's own writes can pass it too, and that H1 stays open on ZFS | with the merge, text only |
| C2 | F1: count what this node wrote lately against the free space, and measure on FreeBSD with ZFS how late the answer is | before H1 counts as cured, and before a lab window relies on the floor |
| C3 | F2: a node below what is kept can still write the small checkpoint that a trim waits for | before the first trim |

## Findings

**F1. The node's own writes pass the floor while the answer is old (test).** `diskRoom` believes each answer. A file system
that writes in groups counts new blocks only when the group ends. On ZFS that is reported to take several seconds
([FreeBSD bug 210671](https://bugs.freebsd.org/bugzilla/show_bug.cgi?id=210671),
[FreeBSD forum](https://forums.freebsd.org/threads/zfs-size-reporting-cache-coherency.92765/)); I did not measure it. With an
answer renewed each 5 s, B's disk 256 KiB above the floor, retirement on, and B and C writing 16 KiB at a time: in 3 of 3 runs B's
disk went to **0 bytes** and B's write ended with IO. After the ballast was gone C still got UNAVAILABLE: the slot stays open. That is
H1, with nobody else on the disk. `TestReviewShowsAnOldAnswerPassesTheFloor`.

- The floor is 8.1 MiB. One 16 KiB write takes about 115 KiB on each node, so some 75 writes within one group are enough.
- The copies that a returning node catches up on are worse in principle: they come as fast as the network, and ask the same old answer (read, not run).
- The text names an old answer as open, and trusts the second half of the floor for it. That half is 4.1 MiB, not seconds of writing.

*Cure:* remember what this node wrote to the journal disk (own frames, copies, checkpoints) for longer than one group lasts, and take it
off the answer. A floor in seconds of writing would also do, but depends on the disk. The reservation that the text asks for does not help here.

**F2. Below what is kept, a node cannot help itself by a trim (read; the waiting is in the author's test).** `Permitted` now refuses receiver
checkpoints below 4.1 MiB. `own.go` says why that matters: a trim needs the checkpoint of every replica, and a node that writes none
blocks "every other node's trims for good". So one node at that mark would stop trims everywhere, its own too, which are what frees room.
Nothing trims yet. *Cure:* let the checkpoints that a trim waits for (2 KiB each) go down to one slot.

**F3. A question that hangs (test; the text admits most of it).** `TestReviewHangingQuestion`.

| Hangs at | Goes on | Does not |
| --- | --- | --- |
| B | reads at B and C, writes at C | B's write waits without an end; a stop of B did not end within 12 s, and ended once the disk answered |
| A | nothing | reads at B and C: UNAVAILABLE after 5 s; C's write: longer than 8 s, or IO |

No slot stays open, and with an answer all goes on by itself. That is better than a hanging append after the grant. Two things to
add to the text: a stop waits for the disk as well, and the status socket of the hung node failed after 2 s in some runs, so
the reason may not be seen there. A hang at A before any grant need not take the reads away; a limit on the question outside of the stream
lock would do it. No condition.

## The attacks

1. **Are eight frames of 260 KiB the most?** Yes, for all that a client can send. RENAME, UNLINK and RMDIR are refused as unsupported before
   anything is asked, and so is every client call on A, so a barrier or O = A does not come up. I sent CREATE, WRITE and LINK
   with 1024 groups and names of 255 bytes, with retirement: at most 8 frames in a slot on every node, the largest frame 32.6 KiB
   of 132 KiB, the largest slot 70 KiB of 2 MiB. SYMLINK with the longest text and 1024 groups is refused before a grant: too large for a claim.
   A DENY writes no frame at all; a DECLINE takes the place of the COMMIT (read). A repeated step gets A's old acceptance
   again, no new frame (read). Retirement releases memory only. Checkpoints and copies stop at two slots and ask by themselves.
   `TestReviewLargestSlots`.
2. **Several writes at once.** All three disks 1 MiB above the floor, B and C writing side by side: 9 writes, then only NO_SPACE; at least 8.4 MB
   free on every disk, no open slot. With half a floor, and with 64 KiB too little, still NO_SPACE; with room all goes on and
   converges. `TestReviewThreeDisksAtTheFloor`.
3. **The look passes and the recipient is then full.** With a current answer A stops at four slots and copies at two, so one granted write
   has more than it needs. Only another user of the pool or F1 takes that room.
4. **A's question under its lock:** F3.
5. **Falling behind without limit.** B took no copy while C wrote 200 times 16 KiB, three views full, with retirement. C never had to stop, B
   read the last write, its disk lost less than 256 KiB, and its own write got NO_SPACE. With room it had all again within 1 s.
   The other nodes' journals grow for it meanwhile, as the text says. `TestReviewANodeFallsFarBehind`.
6. **The way back.** Copies go on with three slots free and new writes with four, so no node writes while it refuses copies. In
   between a copy that was once refused waits: harmless, and it saves repeated sends.

## Not checked

- Real ZFS: the age of its answer, what a frame really takes there, and whether a nearly full pool ends a group early. All small disks were tmpfs.
- A session that is lost several times during one slot, with a disk at the floor; the second slot that is kept for it was only read.
- Two daemons on one file system; the text rules it out.

## What ran

Linux, Go tests, no lab. Tests: branch `hb5-review-floor-tests`, `internal/daemoncli/review_floor_test.go`; they need a tmpfs, else they
skip. Quick set with them: PASS, 221 s. Full race suite: not run, by the rule. The author's runs were not repeated, except as the quick set
contains them.

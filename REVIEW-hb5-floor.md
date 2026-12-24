# PASS with conditions: the write floor on every node, `hb5-floor` 8149f405

> **What:** independent review of the write floor, the cure of H1 (a full disk after the grant ends all writing for
> good). **When:** before the merge, and before a node with `all_origin_client_io` runs on a disk that can fill.
> **Sections:** Verdict; Conditions; Findings; The attacks; Not checked; What ran.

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

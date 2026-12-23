# Second durability review of gb5

**PASS for merging `gb5-retention-wiring` at `cef220f8`.** The key is off by
default, no daemon has a lease holder, and so nothing is deleted.

**A lease holder stays BLOCKED**: the open points of
[the first review](https://github.com/snonux/homelabfs/blob/gb5-review-1/REVIEW-gb5.md)
remain, and there is one new point, 16 (F7 below).

> **What:** report-only review of `305a36e9..cef220f8`, then of the lease-holder
> design. **When:** before merging gb5, before fixing F7, before building hb5.
> **Sections:** answers, F7, what was run, limits of this review; part 2 is the
> design.

2026-12-23. No lab run and no real disk: simulated disks, in-memory and loopback
networks. candidate-3 was not looked at. No product code is changed here.

## Part 1: the branch

| Question | Answer |
|---|---|
| F1, F2, F3 closed? | Yes. |
| The author's two bugs (trims that stop after a restart) gone? | Yes, in every restart order tried. |
| A third of that kind? | No further stall of the trims. But one restart bug that can lose a confirmed copy: **F7**. |
| Can a trim remove a frame still needed? | Not seen with F7 fixed. With F7, yes, once a lease holder exists. |
| Seven high rules undone | All seven tests fail, as they should. |
| Default without the key | Same files and sizes, log lines, dialed peers and admin replies as main. |
| Merge with ab5 and ib5 | Correct. |

### F7 (new, point 16): a copy's directory may not be durable

`mkdirAll` in `internal/replication/receiver/paths.go` syncs the parent only when
its own `Mkdir` created the directory. If the directory is already there, it skips
the sync.

1. B makes the directory of its copy of C's stream and dies before the sync of the
   parent. A kill is enough; the disk keeps running.
2. B's next lifetime finds the directory, skips the sync, writes and syncs C's
   frames, and confirms them to C.
3. The power fails. The directory's name was never durable, so the whole copy is
   gone, although B confirmed it.

A directed test shows it: B confirmed 5 frames and holds 0 afterwards. With an
unconditional sync the same test passes. The random test hit it too, at several
seeds.

- **Today:** nothing is trimmed, so the creator still has every frame, and the F1
  alarm reports the loss. That is why it does not block the merge.
- **With a lease holder:** the creator may have trimmed those frames because of
  B's confirmation. Then a confirmed copy is really lost.
- **On ZFS** a later fsync may well make the name durable too. I did not test that,
  and the code elsewhere does not rely on it: `makeOriginDirectory`, `makeSpool`
  and `makeReclaimDirectory` sync always.
- The function is older than gb5, but gb5's key is the first to run it in a daemon.

**Fix:** remove the `if err == nil` around the `SyncDir`, and add a test that dies
between the two steps, restarts, confirms, and then loses power. I recommend it as
the next commit after the merge. `mkdirPrivate` in
`internal/journal/segment/origin_source_torn.go` has the same pattern for evidence
directories (from reading, not tested).

### 1. F1 to F3, and restarts

- **Restarts:** three daemons over loopback, three restarts each, with each node as
  the writer, session timeouts of 20 s and 1.5 s, quiet lifetimes in between, and
  the lease holder only from the second lifetime on. Copies were trimmed at both
  other nodes every time, and no copy was reported lost.
- **One node without the key**, each in turn: nothing is trimmed beside it, sessions
  stay up, and trims go on once it has the key.
- **A full copy** whose bulk connection is lost once, twice, on both sides, or right
  after the trim: it goes on. So does one whose node restarts while it is full, with
  and without a power cut.
- **The first bulk connection is lost** before the service sees it: the node still
  gets the others' checkpoints.
- **"One by one" has a limit that is older than gb5.** A restart of A or B needs a
  new authority, and a running daemon installs only once. So the daemon tests
  restart all nodes. Real one-by-one restarts were only tried in the node model.

### 2. Random orders, kills and power cuts

24 seeds, with about 10 to 25 restarts and 2400 to 3700 unlinked frames each in the
runs that logged them. Each mixes writes, trims of all nodes at once, snapshot pins,
lost connections, new installs, kills at a random disk step and power cuts. Before
each unlink the test checks that the frame is archived, not pinned, and that every
other replica has it or already trimmed it. After each restart it checks that no
confirmed frame is missing. At the end everything must converge and every node must
trim again.

- With F7 fixed: **no check failed in any run.** 22 of 24 seeds ran to the end.
- The other two (10 and 21) were stopped by my harness: it waits for a session with
  a node that it had already killed. They count as not finished.
- Without that fix, seeds 6, 15 and 19 hit F7 in earlier runs of the same test.
- Kills in the middle of an own frame are left out: that is the known point 12.

### 3. The seven high rules

Each was undone alone, and its test failed for the right reason:

| Undone | Test |
|---|---|
| checkpoint under the own lock | `TestCheckpointHoldsOwnLock` |
| trim of a copy under the own lock | `TestCopyTrimHoldsOwnLock` |
| end of a round waits for trims | `TestRoundEndWaitsForTrims` |
| reserve before the first trim | `TestReserveBeforeTrims` |
| retention needs the promise floor | `TestCatchUpRetentionNeedsPromiseFloor` |
| nothing without permission | `TestCatchUpNeedsPermission` |
| failed reopen keeps the spool | `TestFailedReopenKeepsSpool` |

### 4. Default without the key

The same probe ran on main (`707aadfe`) and on the branch: three daemons with the
admin socket, started, READY, asked and stopped. File names, modes and sizes, log
lines, dialed peers and the replies to `status`, `readiness` and `replication-lag`
are the same. Only the audit logs of two nodes swapped 2 bytes, so not a pattern of
the branch. Random identities, times and ports were masked, so equal file contents
are not shown by this; the frame writers of the default path are unchanged by
reading. The probe did no guest writes.

Two differences by reading, neither on disk: the restart driver's errors for a
foreign name now begin with `normalnode:` instead of `restart driver:`, and an
install calls a list of hooks that is empty without the key.

### 5. The merge

- **Both keys** (`all_origin_snapshot_signer`, `all_origin_retention`) are in the
  struct, the field list, `hasW1Key` and the checks.
- **Peers at every install:** undone, `TestCatchUpPeersFollowAuthority` fails.
- **`departedBehind` in the sorted list:** undone, three tests in `keep_test.go` fail.
- **`CompactAnchors` under the own lock:** undone, `TestAnchorsCompactedUnderOwnLock`
  fails. For a copy it also runs inside `TrimCopy`, so the receiver is excluded.

### What was run

- `go vet` for `internal` and `cmd`: clean.
- Full tests of `normalnode`, `replication`, `retention`, `journal/segment`, `admin`,
  `daemoncli` and `snapshot`: pass.
- The retention tests of `normalnode` with the race detector: pass.
- Not run: the lab, a real disk, the rest of the repository's tests.

## Part 2: the lease-holder design

`docs/spec/Checkpoints-W3-lease-holder.md` on `hb5-design`, `40f39380`. This part is
from reading the design and the code. Nothing was built or simulated, and the red
test was read but not run.

**Verdict: a good base; steps 1 to 6 may be built once D1 to D3 below are settled.
Step 7, the first real trim, stays BLOCKED** until open question 1 has rules in the
code and a simulation. The best decisions are an archive on every replica, UNKNOWN
for whatever was not looked at, and two steps that only report before one deletes.

### What must change in the design

**D1. After the first restart of A or B no trim ever runs again.** An authority
names the launches of A and B, so each such restart needs a new one with another
hash. Two rules then stop everything:

- the producer refuses to continue a checkpoint of another authority
  (`errCheckpointLineage`; producer, "Not done" 4). A restart that keeps the
  closure, as in the daemon tests, so publishes nothing any more;
- the survey answers `REPLICA` for removed nodes and `MEMBERSHIP` only "under the
  first authority of the volume".

This is safe, but it is a stall like the two that the author fixed in `07c20c79`.
The design leaves "trims after a transition" out of hb5, but an ordinary restart is
one. Producer item 4 belongs in the "needed first" list. The second rule should ask
whether **S and R are unchanged since the first authority**, proven from the chain
of authorities, and not whether it is the first.

**D2. A trimmed stream cannot be recovered today.** `recovery.ScanStream` reads
from frame 1, so it fails on every trimmed stream. That is fail-closed, but refusing
the transition keys together with `all_origin_reclaim` is not enough: whoever trims
once and then turns the key off cannot use those paths either. So the first trim is
a one-way door. Either recovery learns to start at an anchor plus the archive, or a
volume that was ever trimmed must be refused there by a named error, and the
operator must be told before turning the key on.

**D3. hc5 must remove the limit, not only name it.** An earlier own stream keeps its
evidence for good (qb5, wiring limit 3), so earlier journals never go. The 65th
restart then stops all trims, whatever is reported. The evidence of earlier streams
has to move to the current one, so that they can be trimmed and removed.

**D4. sc5's loan is renewed by every daemon restart.** The loan is counted per
stream, and each lifetime writes a new journal, which is a new stream. The claim
"a restart does not renew it" holds only for reopening the same journal, which is
what the red test does. Each stream stays within its bound, so nothing breaks, but
the text should say it, and the bound over all journals then comes from hc5.

**D5. "Look at the disk" is not enough for every category.** Active delivery
sessions and a running transfer (`CATCHUP`) are in memory. A live answer is needed
there. The design also names no source for `ORIGIN`, `HOME`, `TRANSACTION`, `RESULT`
and `RECOVERY` on **copies and earlier streams**; `CheckpointLeaser` answers only for
A's current own stream. Add a table: category, stream kind, who answers, from what.

**D6. Never ask another node while holding the own stream's lock.** The survey and
the wait for A's lease must be over before `Exclusive`. Otherwise a lost connection
stops all writes of that node.

### The 15 points and the new one

| Point | In the design | Judgement |
|---|---|---|
| 1 survey | asked of every node of S | right idea; D1 and D5 are open |
| 2 installs excluded | "there already" on the trimming node | **right**: every install and `AttachReads` takes the authority lease before the state lock, and a pass holds it to its end. Other nodes: question 1 |
| 3 archive on more than A | on every replica, read back there | right, stronger than I asked. E1 itself must be changed too |
| 4 producer 1, 2, 3, 7, 10 | listed | right, but **4 is missing** (D1), and 14 belongs to the survey: one transaction frame stops the trims for good |
| 5 to 8 (F1, F3, F2, ib5 merge) | done | confirmed in part 1 |
| 9 denials, barrier room | both first | right. Counting the whole set at `REQUESTED`, and two release records per `CUT`, closes the case where only a trim could make room for the record that allows the trim |
| 10 sc5, hc5 | both first | sc5 right with D4; hc5 too weak (D3) |
| 11 qb5 | in part | right for the current stream; earlier streams are missing (D3) |
| 12 torn earlier journal | before the lab | **too late**: any kill in the middle of an own frame leaves one, so the crash tests of step 7 will meet it |
| 13 tests of the high rules | done | confirmed in part 1 |
| 14 F6, back to no key | with the wiring | right; test the way back at step 5 and again after step 7 (D2) |
| 15 lab run | step 8 | right |
| 16 F7 | not known to the author | **before everything else**: the answer to question 1 relies on copies that B and A confirmed |

### Order

Right in its main idea. I would change this:

1. New step 0: fix F7.
2. Step 3 takes hc5 with D3, and point 12.
3. Before step 5: a producer that continues after a restart of A or B (D1).
4. New step between 6 and 7: the simulation for question 1, with the rules below and
   D2. The design demands it in the text, but its table does not show it.
5. Step 7 starts with one stream kind, the current own streams, then earlier ones,
   then copies.

Steps 1 to 4 are independent, as the design says.

### The four open questions

**1. Can a successor authority be installed while a cut-off node still trims?**

**Yes.** Nothing prevents it, and a lease cannot:

- In the scope of hb5, a restart of A and B with a new authority file is enough. The
  cut-off C keeps running under the old one, because a running daemon does not take
  a new one.
- A partner or placement change needs a promise and an install only from A and B (and
  D for a placement change). An unreachable other node does not block it. The
  controller's code asks every admitted node at `I3`, so it is stricter than the spec
  today; do not rely on that.
- Only after the loss of A does the spec ask every old node to close (`C1`, `C2`,
  `S5`). There a cut-off C blocks the takeover until it answers or is excluded with
  equivalent evidence.
- C may already have its lease and every discharge, and no message can stop it.

**It is safe only if the trim takes nothing that a successor could need.** That
holds with these five rules:

1. **No unlink before the archive is on every replica**, verified there, as designed.
2. **No unlink before every replica has confirmed the release frame.** The code does
   this already (`ErrNotDischarged`). It is the key to the answer: each old replica
   then has C's release durably in its copy of C's stream before the first frame
   goes. So a successor can find out what may be gone without asking C. This needs
   F7 fixed, or the copy with that release can vanish.
3. **A successor reads those releases first.** Before it captures, begins a snapshot
   set or serves a takeover, it treats every frame up to the highest release in its
   copies as gone at that node. It takes such frames from its own archive, or
   refuses. A pin at or below a release is refused, not accepted.
4. **A forgets nothing when C is silent.** After A gave C a lease and lost the
   session, A must not wait for C, or one cut-off node blocks every install. It
   frees its own lease, but counts everything it granted as released. A's memory of
   that need not be durable: after a restart rule 3 gives it.
5. **A node without the old copies or the archive** (a new member, a replaced disk)
   counts as a replica only after a resync from an archive. Until then all trims
   stop.

Discharges that C learned before the cut stay valid, because they are facts on disks.
After the cut C gets no new ones, so it can finish the releases it had, and no more.

**What must be shown in a simulation before step 7:** cut C off at each step of its
trim; install a successor at A and B, with and without a power cut there; start a
capture and a snapshot set at once; bring C back at each step. No needed frame may
be missing from both the streams and the archive, and every pin must be readable.
Recovery reads no archive today (D2), so rule 3 does not exist in code yet.

**2. Is 1/4 of a stream for checkpoints acceptable?** For safety yes: 3/4 stays for
own writes, and the count comes from the disk. For cost I would begin smaller. Every
frame is a file, so the default loan adds up to 524,288 files per journal, and every
open and every reopen after a trim reads them all. Begin with 1/32 of the stream.
That is 131,072 checkpoints, about 18 hours with two busy foreign streams instead of
3 days. Raise it once the open time was measured.

**3. Who removes superseded archives, and when?** Nobody in hb5, and the design should
say so plainly:

- Archive artifacts are the only source of trimmed frames, and E1 keeps every prefix
  frame. They may never go without a new rule for compaction.
- Old manifests are still needed: `VerifyArchive` walks back through them, and a
  release that is not finished names its own checkpoint.
- Only old **baselines**, `tmp-` files and artifacts that no manifest names can go
  later: by each node on its own disk, and never one that a release, a snapshot set or
  a running stage still names.
- What is needed now is a **limit**: archives and journals share a disk. Below a set
  amount of free space the producer must stop, with a named reason in
  `replication-lag`, before it takes the room for writes.

**4. Two new control messages.** Yes, name them as an exception in Direction, item 5,
and keep it to exactly these two. Do not hide them in PROGRESS or in an existing
message. Conditions: a version and a strict decoder; an answer bound to asker,
launch, authority and D; pieces of a stage on the bulk connection; and nothing sent
to a node that has not shown it knows them, since an unknown message ends the session
(that was F2).

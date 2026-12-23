# Review of the 9c5 design (torn tail repair), round 1

Report only. `docs/design/Torn-tail-repair.md` on `origin/9c5-design`
(612c21ae). Code read at `candidate-vb5` (f481a488), `0c5-guard-on-blocked-close`
(c6ae5da5) and `2c5-remove-when-full` (9fd0cbd3). Probes are throwaway tests
on a worktree of `candidate-vb5`. They are not committed; the code is quoted
where it matters.

**Verdict: BLOCKED** on B1, a false claim in the proof that one probe shows.
The rest of the design is sound and carefully argued. My main recommendation
is to prevent the ENOSPC case in the writer first (section E). That fix is
small and safe without the fsync contract.

## BLOCKING

### B1. A Reuse start commits an index record that names unsynced frames (Lemma 5 and "Reuse" are false with Trim off)

The design says (section "No acknowledged write is lost", **Reuse**): "The
record commits frames that are synced and applied, so `Through` < n in every
fault above, and C7 only confirms it". Lemma 5 says: "no payload, index record
or redo holds its effect". Lemma 4 says: "Before serving, `NewWriter` syncs the
open segment".

That is true while the service runs. It is not true for a start with Reuse
on and Trim off:

- `fsservice.New` calls `replayOrReuse` → `apply.Recover` → `redoSuffix`
  and then `s.RecoverDone` (R8: "one commit at the journal's end"). Only
  after that does it call `segment.NewWriter`, which syncs the open segment.
- J0 (`Service.syncSuffix`) runs only from `startAnchor`, and only when the
  kept record names a floor (`trim.go`: it returns before J0 when
  `MarkSequence(floor) == 0`). With Trim off there is no floor, so no
  sync precedes the redo commit.

So after a kill that leaves the in-flight frames written but unsynced, the
next start redoes them and commits P+1 naming them (in the kept workspace)
before anything syncs them. A power cut in that window then leaves the
journal shorter or torn under a record that names the lost frame.

**Probe P-B1** (`TestZZ9c5StartCommitsUnsynced`): `midRun` with Trim off and
Reuse on. The killed run's last frame (153, 495 bytes) is left unsynced on a
`vfs.Simulator`. A start is blocked at `recover.serving` (after P+1), the
simulator crashes, and the next start runs.

| Loss mode | Record after P+1 | Journal after the cut | Next start |
| --- | --- | --- | --- |
| Lose | names 153 | ends at 152 | reuse refused, rebuilt from genesis in a fresh workspace: opens (the write was never acknowledged, so this is fine) |
| Tear, seeds 2, 3 | names 153 | **torn tail at 35329** (inside frame 153) | `incomplete journal tail …` |
| Tear, seeds 1, 4-6 | names 153 | full length, zeros: `journal format 2: magic` | refused for good, not a torn tail (zeros cannot appear on ZFS; see N5) |

In the torn rows all of C1-C6 and C8-C10 hold, but **C7 refuses**: the record
names frame n. The design's message for that case is
`C7: checkpoint 76 names frame 261, the torn frame is 261: an acknowledged
frame is damaged; keep the volume`. That message is wrong here: frame 153 was
never acknowledged. Every acknowledged write is before B, and the cut would
be safe. The command never helps, and the volume stays refused for good. So this is
the "reverse" case you asked for. It takes two ordinary faults (a kill, then
a power cut during the next start's redo). It is narrow but real, and the
proof as written claims it cannot happen.

The same order makes Lemma 5's "no payload … holds its effect" false for the
kept workspace: the redo's payload writes for frame 153 are in the kept
workspace too.

**Fix (small, outside 9c5's own code, but the design depends on it):** run
J0, `SyncAfter` the kept record's mark, for every Reuse start, not only a
floored one, before the first frame is read. That is a one-line move in
`startAnchor` plus a test, `TestRedoAfterUnsyncedTailDropped` with Trim off.
Then "Through < n" holds after every single fault and after this pair. The
alternative, keeping the code and weakening C7's text ("the record names
the torn frame; it was acknowledged, or a start redid it before a power
cut"), leaves a refused healthy volume. The design should name the fix in
"Implementation order", step 0.

## NON-BLOCKING

### N1. C6 refuses a harmless tail it could accept

C6 refuses if any later magic in the tail decodes as a complete frame of this
stream. A harmless way to get one: frame n is a MUTATION whose Write payload
holds bytes of this volume's own journal. Examples: a user or backup job
copies a segment file (or a torn-tail evidence file) into the volume. Then a
torn copy of that write refuses for good, and the command cannot help. The
design accepts this as "the safe direction".

It can be refined without weakening P3. The danger in P3 is a complete
frame that **follows** frame n in the chain, so its sequence is n+1, n+2, …
A copied frame has a sequence below n. Refine C6: refuse if an inner frame
of this stream has sequence **at least n**. Frames with sequence below n are
payload bytes. My P3 probe shows the inner frames are exactly n+1, n+2, n+3,
so the refined rule still refuses P3.

### N2. The evidence copy on a full pool

S3 needs space for the tail (at most about 1 MiB for a big Write frame, the
I/O limit; the design says "less than 8 MiB, usually a few KiB"), one JSON
file, temporary names and directory entries. On ENOSPC nothing has changed,
which is correct. But the text "The operator must free space first" hides the
real difficulty. On a pool or quota that holds only this volume, nothing
inside the volume can be deleted, because the volume does not start. The
operator must raise the quota, delete a snapshot or add a vdev. ZFS
truncation on a full pool usually works (frees use the slop reserve), but
evidence writes do not.

Two options:

- An `--evidence-dir` on another filesystem, with the same sync and
  read-back, and its path recorded in the JSON.
- A runbook line in the operator section that names those three remedies.

Section E removes most of this case anyway.

### N3. C3 "share `startAnchor`" against C7 "strict reader"

`startAnchor` reads `storage.KeptRecord`, which answers "not found" without
an error for a damaged or unopenable index (P4). It would then scan from
genesis on a trimmed journal. `startAnchor` also runs J0 (`syncSuffix`),
which the R1 dry run, with "a backend that refuses every write", may refuse.
The implementation has to split the anchor choice from J0 and feed it the
strict reader of C7. State that in C3, or the shared code will quietly use
the lenient reader.

### N4. C7 with Reuse off: the operator text

The design is honest that only the fsync contract is left ("C7: no record
evidence, Reuse is off"). The text should still say what is at stake, in one
sentence: "if this storage ever reported a sync it did not keep, this cut can
drop the last acknowledged writes, and nothing on disk will show it." It
should also make the checks concrete:

- **The lab case:** the guests' pools sit on bhyve virtual disks. Whether
  bhyve honours flushes to the host is unverified (`Local-io.md`, "Assumed
  storage contract"). That is the likeliest real lie, and the checklist
  should name it next to `sync=disabled`.
- **"No fsync error was logged":** the operator can answer this only if the
  daemon logs a failed journal sync distinctly and the log survived. Name
  the line to look for (the service's block cause), or have the command say
  it cannot know.

### N5. Zeros after a power cut

On a filesystem without ZFS's transaction groups, a power cut can leave a full-length last
frame with zeros or a bad magic. The simulator's `Tear` mode produced exactly
that in 4 of 5 torn seeds. That state is "refused as today" by the design.
On ZFS it should not occur. The design states this in its table ("Power cut
that leaves zeros or a hole"), but the "Not verified" list should say that
the command covers ZFS only, and that the tests running on other filesystems
(CI hosts) will see the zero case.

### N6. Summary against the text

The summary block matches the sections and their order. One small gap: the
first line says "one full pool or power cut", while the text covers a kill
too. That changes nothing normative.

## A. Lemmas 1-5 against the code

| Lemma | Verdict | Where |
| --- | --- | --- |
| 1, one torn frame, the last write | holds | `Writer.write` writes at `state.offset`; any error or short count returns, and `Append`, `seal`, `create` call `fail`; `usable` returns the sticky `w.err` for every later call (vb5 `writer.go`). |
| 2, its command was not answered | holds | `journalProtected` appends, then `Flush`, then `advanceSource`, then answers. One subtlety: in a rotation, `seal` syncs and `finish(nil)` completes the receipts of the command's earlier frames (a MUTATION) before the COMMIT is written in the next segment. Those frames are durable, the command is still unanswered, and the design's "earlier frames may be complete" covers it. 2c5 adds no effect before the frames: a reclaim that does not fit leaves the orphan (`reapObject`), and `unused` only forgets IDs. |
| 3, an answered frame cannot become torn | holds under the contract | `create` syncs the file and the directory before any record goes into a new segment. |
| 4, a served frame is durable | holds for serving, but see B1 | `NewWriter` syncs the open segment and the directory before `New` serves. The index commit P+1 comes before that. |
| 5, nothing else depends on frame n | **false with Reuse on and Trim off** (B1) | during the run: true (apply follows `Flush`; vb5 removes reservation files after `NewWriter`). At a start without a floor: R8 commits redone frames before any sync. |

## B. Crash table of the steps

I checked each row against the step list. It holds, with two notes:

- "in or after S4, before S5, at B: it opens": the next start syncs the
  segment in `NewWriter` (Trim off), or in J0 first (Trim on), before
  anything depends on the shorter file. Correct. With Trim off and Reuse
  on, B1's order applies again, but every frame the redo commits is below
  B and was synced by the killed run, so the cut cannot be undone. Fine.
- "S5 … today `Recover` with `Repair` syncs no directory (P11)": a truncate
  changes only the inode, and the file sync covers it. The directory sync is
  harmless extra, not a gap.

## C. Reverse cases: an ordinary single fault after which a condition refuses for good

| Fault | Conditions | Result |
| --- | --- | --- |
| Full pool, ENOSPC inside a write | C1-C10 hold; S3 needs space (N2) | the command helps once space is freed elsewhere |
| kill -9 | C7: the killed run committed only synced frames; C8: the guard was put at the start; the flock is released by the kernel | helps |
| Power cut between two ZFS transactions of one write | as kill | helps |
| A kill, then a power cut during the next start's redo, Trim off | **C7 refuses with a false message** | B1 |
| Power cut on a non-ZFS filesystem | zeros, not a torn tail | out of scope (N5) |
| A torn write whose payload holds a frame of this journal | C6 refuses | N1 |

## D. Probes repeated

| Probe | Design says | I found |
| --- | --- | --- |
| P3 | both lengths of the first record after OPEN raised by 4096, three complete frames behind: torn tail at that record | **confirmed** (`TestZZ9c5P3`, segment package, 1 MiB segments): torn tail at 184 of 1100, B = end of OPEN. C6 as stated finds complete frames of this stream at 413, 642 and 871, sequences 3, 4 and 5 (n = 2), so it refuses. With test segments of the default tiny size the same edit gives `incomplete frame exceeds segment capacity` instead. |
| P5 | Reuse off serves without the write; Reuse with a fresh workspace falls back and serves without it; Trim refuses | **confirmed** (`TestZZ9c5P5`, the last acknowledged Write's COMMIT cut out after a clean stop). Reuse off: file `"ab"`, 3 bytes acknowledged, no message. Reuse: `checkpoint 7 names frame 13, not a selected frame of this journal (12 frames after 0)`, fallback 1, serves `"ab"`; the only sign is the start's log line. Trim: refused, `checkpoint 177 names frame 429 …`. |
| P9 | a bucket naming the torn frame: after a cut, `redo suffix changed between attempts` | **confirmed** (`TestZZ9c5P9`, pass 1 failed at `apply.before_apply`, bucket present, then the last frame cut). Message: `redo suffix changed between attempts: a redo bucket with no suffix` (the cut frame was the whole suffix; the design's `end 155, now 154` is the case with more frames). The bucket stays, the volume refuses, and C8 would refuse before the cut. |

## E. Operator command, or prevent the ENOSPC case?

**For the ENOSPC case the decision is not the best first step.** That case can
be prevented in the writer, without the fsync contract.

**Proposal.** In `Writer.write`, when `WriteAt` returns an error or a short
count, truncate the file back to `state.offset` (the verified end, i.e. B)
and sync it, then return the original error (joined with any truncate or
sync error). `fail` stays sticky as now.

**Why it is safe:**

- It removes only bytes at or after `state.offset`. Every one of them belongs
  to the write that just failed. This writer has written nothing after them
  (Lemma 1) and answered nothing that depends on them (Lemma 2).
- It touches no byte before B, so it does not rely on the fsync contract.
  Even on storage that lies, it drops nothing that was ever reported as
  written. This is the decisive difference from a cut at start or by
  command: the writer **knows** where its own last successful write ended.
  Nobody has to infer that later from the file.
- If the truncate or its sync fails, or a kill or power cut comes first, the
  state is today's torn tail and the command (if built) still applies.
- On ZFS a truncate frees space, and frees are admitted on a full pool
  (slop reserve; to confirm in the quota test the design already plans).
- It covers every writer step: a failed OPEN write in `create` truncates the
  new file to 0 (b65 already removes an empty file after a SEAL). A failed
  SEAL write truncates back to the last record. A short write without an
  error (`io.ErrShortWrite`) is covered too.
- Nothing else changes: the service still blocks, 0c5 keeps the guard
  (`End` is not ok because `w.err` is set), and the next start takes the
  crash path over a clean tail after freeing space. The operator only frees
  space and restarts; no command and no confirmation are needed.

Size: about ten lines in `writer.go`, plus tests. Tests to add:

- a `segment` test with a `WriteAt` that writes half and fails, for a
  record, a SEAL and an OPEN;
- a variant where the truncate fails;
- 0c5's `TestBlockedCloseTornFrame` turned around: after the fix the next
  start opens, with Trim on and off;
- the P6 `RLIMIT_FSIZE` child as a real kernel short write.

**Reservation instead:** not viable on ZFS. Copy-on-write means a
preallocated range does not guarantee space for the next write, and
`posix_fallocate` is not supported on FreeBSD ZFS. A writer-side check of
free space before each append would race and still not cover quotas exactly.

**Recommendation.** Make the writer-side truncate a new small task and merge
it first. Keep 9c5 as designed (offline command, disposable profile, C1-C10
with B1 fixed) for the kill and power-cut tears. Then reconsider building the
command once the o55 power cuts show how often a torn tail occurs on ZFS. A
kill does not obviously tear on ZFS either; the design lists that as not
verified. The command stays the right shape for those cases: the reasons in
"Where it is started" hold for them, and an automatic cut at start would be
wrong.

## Verdict

B1 blocks: Lemma 5 and the Reuse paragraph claim `Through` < n always, and
P-B1 shows a kill followed by a power cut during the next start, with Trim
off, where C7 then refuses a healthy volume with a false "acknowledged"
message. Fix: J0 at every Reuse start (or rewrite C7 and the lemma). N1-N6
are improvements. Section E is a recommendation for the order of work.

**BLOCKED**

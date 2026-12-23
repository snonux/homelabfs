# Durability review of rc5 (the key `trim`)

> **What:** independent review of `origin/rc5-trim-key` 89687880, merge base with
> `origin/main` 2a268269. **When:** before rc5 is merged, and before the key is set
> anywhere. **Sections:** Verdict; Blocking; Not blocking; The five questions; Tests;
> Not checked.

## Verdict

**FAIL: one blocking finding (B1), narrow, with a small fix.** With B1 fixed and its
test green I would pass the merge, with the key off by default.

- **B1 blocks.** With the key off, a start over a trimmed volume removes the record's
  second anchor. If the index had lost its newest commit, that start works and every
  later one is refused, with any key. The journal's beginning is gone by then.
- Everything else held: 180 real SIGKILLs with the key changed at random, the bound,
  off as today, and the runbook's main path with NFS limits.
- N1 to N6 do not block the merge. N1, and N4's missing warning, should be done
  before the key is set anywhere.

Nothing was fixed. Tests: branch `rc5-review-tests`.

## Blocking

### B1. Key off after a lost index commit: one start works, the next never does

**Rule broken.** D4 and R2: the floor trails by one record, so that a volume whose
newest index commit is lost still starts, from the older record's `next_floor`. I7:
the commit of a redo keeps that `next_floor`. With `trim` on both hold.

**Cause.** `chooseFloor` (`internal/storage/committer.go:487`) asks `!Trim` before it
asks `job.redo`, and writes `NextFloor` as none. The redo commit of the first start
with the key off therefore replaces the record (floor F, next_floor N) by (floor F,
none), while the journal starts at N+1.

**Sequence** (`TestRC5ReviewLostCommitThenKeyOff`, the same in every run):

1. Record P has floor 582 and next_floor 596. Commit P+1 raises the floor to 596, and
   its trim drops the journal up to 596.
2. Commit P+1 is lost: the index is at P again.
3. A start with the key off works and serves everything.
4. The next start, with the key off or on, is refused:
   `the journal starts at 597, after neither the floor 582 nor the next floor 0 of the
   kept checkpoint: stale index`.

| Keys of the starts after the loss | Result |
|---|---|
| on, on, on | all serve |
| on, off, off | all serve |
| off, off | the second is refused |
| off, on | the second is refused |

**How likely.** Rare. It needs a commit lost after its fsync: storage that lied about
a sync, or a damaged newest meta page of the index. A SIGKILL alone does not do it.
But this is the case D4 exists for, and an operator whose machine just had a storage
fault is likely to switch the key off.

**Why it blocks.**

- The first start turns a volume that would start into one that does not. It also
  overwrites the only copy of the mark at N (its chain digest and slot count).
- The text of the branch promises the opposite: "the volume still starts from its kept
  workspace" (runbook, Switch it off again).
- The line in `committer.go` is older than rc5. Until now only `nfsdev.OpenReusing`
  reached it; the key gives it to every operator.

**Direction.** Keep the previous `next_floor` in records written with the key off. As
a trial I did only that, and all four sequences passed; the change is not committed.
It touches the rule "no record written with Trim off authorizes a trim"
(`TestTrimFloorTrailsByOne` pins it), so the spec needs a sentence. No trim can run
while the key is off. I did not check the first floor choice after the key comes back
beyond the "off, on" case.

## Not blocking

### N1. The same loss at the very first trim is refused with both keys

`TestRC5ReviewLostCommitOfFirstTrim`. Record P has floor 0 and next_floor 11, and the
first trim dropped the journal up to 11. If commit P+1 is lost, `chooseAnchor`
(`internal/fsservice/trim.go:266`) sees floor 0, returns "genesis" and never looks at
`next_floor`. The start says `segment gap/overlap at ...`.

- Older than rc5, and independent of the key.
- It fails closed and changes nothing: the record still names 11, so a later version
  can start the volume. That is why it does not block the merge.
- It belongs on the check list before the key is set: every volume passes its first
  trim once.

### N2. A trimmed volume that does not start: the runbook lacks the likely messages

The page says it is for "when a trimmed volume does not start". It has only the
message for a suffix over the bound. Missing are:

- `journal stream corruption: segment gap/overlap at SEGMENT`: what a missing `REUSE`,
  a damaged `index.db` or N1 give. It reads like a damaged journal, and the journal
  is whole.
- `the journal starts at N, after neither the floor N nor the next floor N of the kept
  checkpoint: stale index`: B1.

In both of my cases (pointer gone, index zeroed) the starts with the key on and off
were refused, the first segment stayed, and with the file put back the volume served
everything (`TestRC5ReviewLostPointerOrIndex`). So the behaviour is right and only the
advice is missing. A tired operator may start to "repair" the journal.

### N3. Replication: two ways past the refusal

- **A race.** `replication-serve` looks for `REUSE` only when it reads its
  configuration, and takes no lock of the volume. The first start with `trim` looks
  for `normal-journal` early and writes `REUSE` at its end, after the whole replay.
  A `replication-serve` with a second configuration file, started in between, passes,
  and both run (`TestRC5ReviewReplicationStartsDuringFirstTrimStart`; it makes the
  journal root by the daemon's own function and does not start the whole server).
- **The pointer decides, not the journal.** If `REUSE` was removed, against the
  runbook, `all_origin` is accepted for a volume whose journal starts at frame 259
  (`TestRC5ReviewReplicationWithoutPointer`).

Neither loses data today: `replication-serve` never opens the volume's own journal,
and the next start with `trim` is refused. It matters as soon as replication reads
that journal. A second look from `replication-serve` after it made `normal-journal`,
and a look at the first segment, would close both.

### N4. Runbook: "go back to the snapshot" does not say what that costs

Refusals, last row: "Keep it, or go back to the snapshot". The snapshot is from before
the first trim. Going back discards **every write acknowledged since**, possibly weeks,
where only half a frame is torn. `zfs rollback -r` also destroys newer snapshots, and
the lab's replication owns some. The row should say so, say "keep it" first, and say
to clone the snapshot instead of rolling back. This is the one place where following
the page loses data.

### N5. Runbook: small mismatches, all on the safe side

- Step 4, "Creates are still refused": with NFS limits a create worked at once after
  2,867 creates and removes, and after one change after 14,333 one-byte writes. The
  replay already frees most operations.
- The author's tests of the page open the volume with `serve`'s limits (4,096 frames),
  not those of `nfs-serve`, for which the page is mostly written.
- A volume that removes filled over NFS limits did not log `a trim may never come`,
  and it recovered within 100 changes. "If it stays full" is a case of `serve`.

### N6. `REUSE` as a link to nothing: attacked, and it holds

Known to the author and to be fixed after this report: `reuseptr.Read` takes such a
link for "no pointer". Can the volume then start fresh, or rebuild from a trimmed
journal? No (`TestRC5ReviewDanglingPointerTrimmed`, `TestRC5ReviewDanglingPointerWhole`):

- **Trimmed journal:** refused with the key on and off, by the gap at the journal's
  start. The first segment and the link stay, and with the target back the volume
  serves everything. The message is the misleading one of N2, and each try leaves one
  more new workspace.
- **Whole journal:** the start is fresh, which is right there. With the key off the
  link stays, so the old pointer can come back behind the volume. After 299 more writes
  it did, and starts with the key on and off both served the last one.

The fix is still worth making: only the gap in the journal stands behind this check.
I did not look for the second reader of `REUSE`.

## The five questions

1. **Off is today: yes**, by reading each changed line and by the author's assertions.
   Without `REUSE` the start only tries to read that file. No pace, wait, cut, pointer
   or log line follows, and the new ready field is absent.
   - "Trimmed once" is told twice: the start looks at `REUSE` and at the first
     segment; the pace looks at the floor of the kept record.
   - Wrong towards "trimmed": harmless. A kill between the first floor and the first
     unlink leaves a floor and a whole journal. With the key off the volume is rebuilt
     from genesis, and the pointer goes only once that start can serve.
   - Wrong towards "never trimmed": N1, or a missing pointer or index. All are refused.
     I found no start that serves and forgets the pace.
2. **The redo bound holds.** A step waits for the pending commit, and the start commits
   its own suffix before it appends. Kills in the start add nothing up.
   - The soak: four volumes, 45 SIGKILLs each, a bound of 2.5 MiB, 64 KiB bursts and
     small frames, half of the runs with slow commits, the key random at every start.
     Of the kills 38 fell into a start; 63 starts ran with the key off over a trimmed
     journal. Nothing was refused and no acknowledged write was missing.
   - It can fail: without the new pace three of the four volumes end refused.
   - Hung and failed commits I judged from the code and the author's tests, and did not
     repeat them.
3. **Replication:** refused for both keys, for old replication data, by the controlled
   runtime and by `configure`; `nfs-supervise` reads the same check. Gaps: N3.
4. **On, off, on:** no start rebuilt from a trimmed journal. The fallback to a rebuild
   is closed by the floor, and without a floor by the gap at the journal's start. The
   exception to "everything is served" is B1.
5. **The runbook:** its order is right (stop, snapshot, key), and its main path works
   with NFS limits. No step of the main path loses data; N4 does. Without room for a
   checkpoint the volume blocks and nothing is dropped (code and the author's test).

## Tests

On `rc5-review-tests`, over 89687880, on Linux:

| Test | Result | Time |
|---|---|---|
| `TestRC5ReviewLostCommitThenKeyOff` | **red**: B1 (two of four sequences) | 3 s |
| `TestRC5ReviewLostCommitOfFirstTrim` | **red**: N1 | 1 s |
| `TestRC5ReviewReplicationStartsDuringFirstTrimStart` | **red**: N3 | 1 s |
| `TestRC5ReviewReplicationWithoutPointer` | **red**: N3 | 1 s |
| `TestRC5ReviewLostPointerOrIndex` | green, logs the messages of N2 | 2 s |
| `TestRC5ReviewDanglingPointerTrimmed`, `...Whole` | green: N6 | 3 s |
| `TestRC5ReviewKeyChangedKills` | green; red without the pace | 110 s |
| `TestRC5ReviewRunbookCountOverNFS` | green | 120 s |
| `TestRC5ReviewFilledByRemovesOverNFS` | green, N5 | 62 s |

The last three are too slow for the quick set. A trial merge with `origin/main`
bb8bc37a has no conflicts.

## Not checked

- 1b4d55d5, the branch after it merged `main` 43700adb: this review is of 89687880.
- FreeBSD, ZFS, a power cut, a really full dataset: no lab host was used. o55 decides.
- A real NFS or FUSE mount: the tests call the service with `nfs-serve`'s limits.
- `nfs-supervise` as a running process: its check was only read.
- The full suite and the race detector.
- The author's tests were read, not run again.
- A torn frame at the journal's end after a trim (9c5): known, open, and on the
  branch's own check list.

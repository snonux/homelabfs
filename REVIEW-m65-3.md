# REVIEW m65, round 3: B1's fix, the key audit, the long runs and T2

- Reviewed: `origin/claude/m65-s6b-harness-gaps-lcgy7t` at 97e4f2a1 (the B1
  fix), on the merge eecc0814 of main. Round 2 is REVIEW-m65-2.md on
  `m65-review-2`.
- Report only; no code changed on the task branch. `uname -n`: `vm`. No
  lab hosts were used.
- This round also takes up the refused reopen of
  `truncate-cut#up/redo2/reuse/trim/entry-before_apply#last/extend`,
  reported by a scheduled message during the round.

## BLOCKING

**B2. A redone Truncate keeps a stale sum and the next pass refuses a
consistent volume (product defect, since 2bc414d; plan row T2 is wrong).**
This is the refused reopen of `truncate-cut#up/redo2/.../extend`:
`reopen refused: ... payload block checksum mismatch: block 0 (... kept byte
0 is not below L0, Lpass and this pass's cut (0) ...)`.

*Reproduced.*
- With a scratch runner that repeats only this case through `runCase`:
  - 97e4f2a1: 2 of 300 runs, then 5 of 400;
  - c2ef95af, before the B1 fix: 3 of 400.
- So it predates the B1 fix and is not caused by it.
- In every failure, the scratch details added to the refusal show the same
  state:
  - an object of the seeded script, not the tail's `ex`;
  - pass 2, at the Write `[142, 4971)`, with catalog size 191;
  - L0 4971, Lpass 191, cut_i 0;
  - the plan's only Truncate of the object is to 191.

*The sequence, from the code.*
- Kept record P: the object has catalog size `si` (0 in the harness runs).
- Suffix: op k, Truncate to s = 191 (**up** in the catalog, `si < s`); then
  a Write `[142, 4971)`.
- The killed first run applied both: the file is 4971 bytes, with block
  0's sum for that content.
- Pass 1: L0 = 4971. In `truncatePayload` (`blocks.go:607`),
  `oldSize = max(fileLen 4971, si) > s`, so the redo takes the **cut**
  branch. The child is killed at `storage.truncate-cut` (`blocks.go:682`),
  after `f.Truncate(191)` and before `writeGroups`. The file is now 191
  bytes, and block 0 still has the 4971-byte content's sum.
- Pass 2:
  - Lpass = 191. The redone Truncate has `oldSize = max(191, si) = 191 = s`,
    so it takes the **extend** branch (`size >= oldSize`). That branch only
    calls `f.Truncate(s)` and `writeGroups(id, s, nil, nil)`. It neither
    verifies nor rehashes the cut block, so the stale sum stays.
  - `noteCut(min(s, si))` sets cut_i = `si` (0).
  - The redone Write's block 0 then fails its sum. The bound is
    `min(L0, Lpass, cut_i) = si`, the kept bytes `[0, 142)` are not below
    it, and no later op discards them. The start is refused.

*Why it rarely happens.* The case's kill is `storage.truncate-cut`, hit 1.
In a `redo2` child the label `up` is ignored: `child.arm` takes the
`default` branch (`child_test.go:284`). So the kill lands at the redo's
**first** Truncate, whichever it is. The defect shows only when the
entry's kept record makes that first Truncate a script Truncate that goes
up in the catalog but down in the killed run's longer file. Which record
is kept depends on committer timing, hence about 1 run in 80, or 1 in 17
full table runs on tmpfs.

*Deterministic proof.* A scratch test in `internal/storage`, not committed:
- Build: `tornFixture` (x of 100 bytes at P). The killed run applies
  Truncate x to 191 and Write x `[142, 4971)`. Pass 1 calls `BeginRedo`,
  `Abandon`, then `os.Truncate(payload, 191)`; that is the state the kill
  at `truncate-cut` leaves, because the failpoint's error is ignored at
  `blocks.go:682` and cannot stop the branch in process.
- Result: `Reopen`, then pass 2's Truncate gives `cut_i 100`. Pass 2's Write
  is refused with `kept byte 100 is not below L0, Lpass and this pass's
  cut (100)`.

*Data and impact.*
- No data is wrong. The file is correct for the journal at op k: the bytes
  `[si, 142)` are the zeros of the killed run's own Truncate up, and
  `[142, 191)` are overwritten by the Write.
- The refusal is fail-closed but false: a volume that acknowledged its
  saves does not reopen (task b65's rule; the harness fails any refusal).
- A trimmed journal cannot fall back to a rebuild, so the volume stays
  refused until an operator acts.
- If no later Write covers the cut block, the stale sums can also stay on
  blocks at or above s (the extend branch drops nothing). A later
  extension and read of such a block would then fail its sum.

*Scratch fix checked (not committed).* At `blocks.go:613`, in a redo, take
the cut branch when `size == oldSize` too:
`if size > oldSize || size == oldSize && !s.redo`.
- The cut branch then verifies block 0 against the stale sum. The kept
  bytes are below `si`, and `t = min(L0, Lpass, cut_i)` is still ≥ s at
  that point, so the merge accepts by T (or keeps nothing when `si = 0`).
  It then rehashes and drops the sums above s.
- With it: the deterministic test passes; `go test ./internal/storage` is
  ok; this case passes 400 of 400 repeats; `go test
  ./internal/storage/storagecrash` is ok.
- The worker should still argue the general rule. The branch must go by
  the sums' extent as well as the file's length and the catalog's size, so
  any file cut by an interrupted earlier pass is handled.

*Required.*
1. A product fix, and a deterministic in-process test of exactly this
   sequence (a Truncate up in the catalog and down in the file, killed in
   the cut branch).
2. Plan 02 row T2 (and T1's analysis) corrected for this state.
3. A T2 crash case that kills at the Truncate it names. Today
   `truncate-cut#up/redo2` kills at the first Truncate of the redo. The
   `up` label is a name only in a `redo2` child, so row T2 has no case
   that reliably reaches its kill point. Add a per-op arm for redo
   children, or a state check after child 2 that proves which Truncate it
   was.

## NON-BLOCKING

**N1. B1 is resolved.**
- `lastRedoValue` now takes only keys of `acceptKeyLen` under the `0x01`
  prefix, for both Total and digest. That is the same rule `loadRedo`
  uses. The format is unchanged.
- Red first, with the fix reverted in a scratch worktree:
  - `TestLastRedoCountsAcceptancesOnly` fails for first byte 1 with 0, 1
    and 2 acceptances (`Total 1, want 0`, `Total 2, want 1`, `Total 3,
    want 2`), and the digest fails in each;
  - five `TestRedoMergeRule` rows fail with `Total:2, want total 1`.
- Green with the fix. `commitObject`, which now starts with `0x01`, puts
  such a key into every floored redo fixture.

**N2. Key audit: I agree with the worker.** Buckets S6b touches are
`redo`, `s6b-open`, `meta` and `sum`. Every `Scan` in non-test code under
`internal`, `cmd` and `tools` (`grep '\.Scan('`):
- `redo`:
  - `loadRedo` scans the whole bucket and tells kinds apart by exact key
    or by length.
  - `rereadL0` compares the whole bucket with the map it wrote, at a time
    when nothing else is in it.
  - `lastRedoValue` is now fixed. No other code reads `redo` by prefix.
  - The only deleter is `DeleteBucket(redo)` in the redo commit.
- `s6b-open`: `Get` and `Put` of one exact key, and `DeleteBucket`.
- `meta`: `Get`, `Put` and `Delete` of exact keys only (`StateKey`,
  `RedoUnverifiedKey`, `S6bEpochKey`).
- `sum`: one key kind (allocation + group, 24 bytes; `loadSums` refuses
  any other length). Prefix scans by a whole 16-byte allocation
  (`blocks.go:317`, `dropAllSums`) cannot catch another kind.
- `index/digest.go` and `layer.go` scan whole buckets or catalog prefixes.
  They do not tell kinds apart.
- The crash harness's own helpers (`t3State`, `s6b_l0_test`,
  `s6b_merge_test`, `s6b_recreate_test`, `s6b_damage_test`) check the key
  length, and `checkUnverified` uses the product's report. No helper
  counts by prefix alone.

**N3. A volume that already stored a wrong value.**
- Meta `redo-unverified` keeps the over-counted Total, and a digest that
  includes the L0 entry. Every start shows it as the last redo
  (`last_redo_unverified=N`, `ReuseStatus.LastRedo`).
- Nothing compares it with anything, so it never refuses or changes data.
- The next redo commit overwrites it with a correct value.
- That is acceptable here. S6b is off by default: only tests turn Trim on
  (`nfsdev.OpenTrimming` has test callers only), and no lab volume has run
  it.
- Suggest one sentence in plan 03's B1 note: a value written before
  97e4f2a1 may be too high until the next redo commit.

**N4. Merges.**
- eecc0814 brings nothing into `internal/storage`, `apply`, `index`,
  `journal` or `fsservice`.
- `git merge-tree --write-tree origin/main(ec4237a7) 97e4f2a1` is clean.

**N5.** The short-entry flake (`redo entry left a suffix outside the
bounds`) is task db5, as stated. It failed none of the package runs below.
In the 256 repeats it was 5 of 256, which my runner counts as not failed.

## Runs (97e4f2a1; one at a time, idle machine)

| Command | Result |
|---|---|
| `recover.serving#1/redo2/reuse/trim` x256, `-race -parallel 16` (run twice; the second with `-v`) | both exit 0. With `-v`: 251 ok and 5 short entries (db5, which my runner counts as not failed); no B1 failure |
| `go test -race ./internal/storage ./internal/fsservice/... ./internal/apply/... ./internal/index/... ./internal/journal/...` | all ok (storage 151 s, fsservice 774 s, apply, index, journal/emergency, record, segment) |
| `go test -v ./internal/storage/storagecrash` | ok, 343 s; `TestCrashCoverage` 175 cases |
| `go test -race -v ./internal/storage/storagecrash` | ok, 626 s; no data race |
| B1 tests with the fix reverted | red as in N1 |
| `truncate-cut#up/redo2/.../extend` repeated alone | 97e4f2a1: 2/300 and 5/400 refused; c2ef95af: 3/400; with the scratch fix of B2: 0/400 |
| Deterministic scratch test of B2 | refused at 97e4f2a1; passes with the scratch fix |

My scratch worktrees in the session's scratchpad are kept; none were
deleted.

## Verdict

**BLOCKED** on B2: a product defect from 2bc414d that the K4, T3 and B1
work did not cause, together with plan row T2 and the T2 case that does
not reach its kill point.

B1 is resolved, with tests that fail without the fix. The key audit holds.
A stored wrong value only misreports until the next redo commit, which is
acceptable for a format nobody runs yet. All requested long runs passed.

# Review round 1 for task n55 (storage core design)

Reviewed: `origin/n55-storage-design` (0ee575a) against `origin/main`
(merge base d51bbda). Diff: `docs/design/Storage-core.md` (new, 579 lines) and
`README.md` (+10). Reviewer host: `vm` (cloud container), 2026-12-17.

This is an adversarial design review of the crash and recovery argument. The
design is mostly sound. The core redo lemma holds, the one-interval redo is
idempotent, acknowledged-write durability is unchanged, and the "stale data
dataset" case works for a crash-consistent ZFS snapshot. Six findings break a
claim or leave a step without a mechanism. All six can be fixed inside the
design document.

## Checks run

- `git fetch origin n55-storage-design main`; `git diff origin/main...origin/n55-storage-design`:
  docs only (design and README). No code, tests, goldens or formats changed.
  No test that existed at the merge base is gone.
- Build, lint, test, `-race`, mutants and CRAP: not applicable, because no code
  changed (reviewer card: skip 2, 4–6). There is no `ask` CLI and no
  `crap-check.sh` in the cloud. Neither counts as a blocker.
- I read AGENTS.md, `docs/Direction.md` ("Current direction") and
  `docs/NFS-guest-path.md` ("Cache domain rule"). The diff does not touch
  `Takeover.md` or takeover code, so the cache-domain check does not apply.
  Later, Takeover L5 "fresh private roots" (`Takeover.md:1850`) must be
  rewritten, as the design already says in 4.2.
- I checked the design's citations against the code: `fsservice/service.go`
  (`journalProtected` :387–455, the `PreviousSeal` refusal :564, the single
  worker queue in `Dispatch` :143–163), `storage/catalog.go` (the receipt checks
  in `Apply` :30–81, `Read` :199), `storage/format.go` (defaults :110,
  `ensureObject` :167), `storage/publication.go:372`, `storage/image.go:388–400`,
  `apply/replay.go` (`Authorization` :29, digest :235), `apply/operation.go:110`,
  `apply/restart.go`, `fsservice/controlled_restart.go`,
  `controlledruntime/restart.go`, `fsservice/mutation.go:526`,
  `vfs/simulator.go:113–116`, `journal/segment/recovery.go:54,220`,
  `writer.go:266`, `Checkpoints.md` l.20–21, 38–39, 640 (E6), and
  `Emergency-format.md` l.866–873.
- Goldens: `find . -type d -name testdata`. I compared the result with the list
  in 4.2 (see N8).
- f55: `origin/claude/commit-cost-journal-history-r16bgk` contains only the root
  cause and the red test (Performance.md and `commit_history_test.go`). It has
  no code that the chain digest would collide with.

## BLOCKING

**B1. A new pre-image log's name is never made durable before the log is used
(5.2 W3, I3).** W3 appends pre-images and `fdatasync`s the log. The only
directory sync for pre-images is the one per checkpoint in C6 / "pre-image
directory (1)". The first partial write of an interval creates `PRE(e)`. Under
the project's own crash model, a name is not durable even after the new file
itself is synced (`vfs/simulator.go:114–116`: "even syncing the new file does
not make its name durable"). POSIX gives the same rule.

Scenario:
- At K, block B of file X holds acknowledged data `c_K(B)` from an earlier
  interval. Its frames are below the floor and trimmed (S6).
- A 100-byte write at offset 0 of B runs. W3 creates `PRE(e)`, appends the old
  B and `fdatasync`s the log. W4 runs. W6 `pwrite`s the merged block.
- Power cut. The simulator keeps the log's data but drops its name, and tears
  B.
- Recovery: R5 finds B ≠ `c_K`, finds no pre-image and refuses.
- Result: bytes 100–4095 of B are acknowledged data that now exists nowhere.
  This is data loss, not just a fail-closed stop.

Fix: create the next interval's log and sync its directory inside the
checkpoint, before C4. Alternatively, sync the directory when the log is created
and before any W6. Add a crash test for this ordering.

**B2. "Redo from K-1 works" after a lost index commit is false once C6 has
removed `del` files (5.5 "Lost fsync … index commit K"; I5; C6).** I5 lets C6
unlink payload files as soon as the commit that records their reclaim has run.
That commit is exactly the one this case assumes was lost.

Scenario:
- Interval K-1→K: op o1 partially writes object X, block 0. A pre-image is
  taken. Op o2 reclaims X, so `del` gets X.
- Commit K's fdatasync is lost (the device lied). C5 passes because it reads
  the page cache.
- C6 unlinks X's payload and syncs the directory. That sync is real.
- Crash. bbolt opens at K-1, where X is live.
- Redo of o1 must `pwrite` into a payload file that does not exist. R5 errors
  and the volume is refused.

This is the case the design names as the reason the floor trails by one
checkpoint. Fix: give `del` the same one-checkpoint lag. Unlink the files that
were recorded in `del` by commit K-1, after commit K. Alternatively, let redo
recreate a missing payload file for an object that redo later reclaims.

**B3. S4 breaks the frozen 9p / controlled restart path, so "each step leaves
main usable" is false (9, S4; 4.1 "Progress root … Removed").** The path is:
- `fsservice.SuspendControlled` (`controlled_restart.go:42–52`) calls
  `apply.Result.SuspendRestart`.
- `SuspendRestart` reads `APPLIED` and the per-commit progress catalog image
  (`apply/restart.go`, `readFile(... "APPLIED" ...)`, `readCatalog`).
- `Reopen` then calls `storage.Open` on that image (`restart.go:102`).
- `controlledruntime/restart.go:38,134` uses this path.

S4 removes `APPLIED` and the images. The design keeps only the catalog image
codec "for the frozen 9p paths". The codec is not enough, because the path needs
the progress root that `publish` writes on every commit. Direction item 2
requires the 9p code to "stay unchanged as the way back". Fix: say which of
these S4 does:
- keeps writing a progress image on the controlled path only;
- makes `SuspendRestart` produce its own image from the index at suspend time;
- moves the removal of the controlled restart to NFS10.

In each case, the controlled-restart tests must stay green at S4.

**B4. The E6 digest mapping weakens an authenticated field (4.2 "Replication
messages: none change"; 4.1 set digest; V5).**
- `Checkpoints.md` l.20–21 says the closure manifest records **authenticated**
  catalog and payload digests. l.640 defines `Catalog, Payload, Ledgers`.
- The design fills these fields from the XOR set digests and itself calls those
  "not proof against a chosen-input attacker".
- File names and file contents are chosen by clients. The XOR of per-record
  SHA-256 values is linear over GF(2): with about 257 records of attacker-chosen
  content, Gaussian elimination finds a subset whose XOR is any target
  (Bellare–Micciancio, XHASH).
- So a catch-up base could match `Catalog` without matching the catalog.

"A text change, not a byte change" is true for the bytes and false for the
safety property. Fix: keep the XOR digests local, for accident detection only.
For E6, compute a canonical SHA-256 or Merkle root over an ordered index read
transaction at capture time, or use a collision-resistant incremental multiset
hash (for example LtHash with vetted parameters). Record this as a decision.

**B5. The background pass can stall the worker for a time that grows with
stored data, so section 8's per-command bounds are false (6, D6, D7, V1/V2/V5
compensating checks).**
- The pass "walks all buckets and all blocks" and recomputes the set digests.
  To compare those with `meta/state`, it needs one consistent view: one bbolt
  read transaction that is held for up to 24 h and "pauses under load".
- In bbolt 1.4, every read transaction holds `mmaplock.RLock()`.
- A write transaction that has to grow the file calls `db.mmap` during
  allocation in `Commit`, and that takes `mmaplock.Lock()`.
- So the checkpoint's C4 on the worker blocks until the pass ends. Every queued
  NFS command waits with it, because `Dispatch` serialises all commands on one
  queue (`service.go:156`).
- A long read transaction also pins every page freed in the meantime, so the
  file grows with churn × pass duration.

Fix:
- Run the pass in short read transactions that resume by key.
- Keep a "scanned-range digest" that W7 updates for keys that fall in the range
  already scanned. With XOR this is cheap.
- Alternatively, run the pass in bounded slices on the worker, inside the write
  transaction.
- Set `InitialMmapSize` with headroom.
- Name this hazard as a fact that D1's model index cannot show.

**B6. D3 (bounded receipt window): not agreed as written. The proof cites the
wrong code, and "can never apply twice" is not shown (6 V4, 10 D3).**
- V4 cites `operation.go:110`. That is `prior()`, the lookup of an *exact prior
  dependency frame* by sequence. It is not the duplicate-operation check.
- The identity check today is in `storage.Apply`: `receipts[slot]` for an exact
  retry (`catalog.go:30–37`, :72–76), and a scan of all receipts for "operation
  identity reused" (:77–81).
- After D3, a receipt below the floor is deleted, so reuse of that operation ID
  is no longer detected.
- In single-node `fsservice`, IDs are server-generated (`newUUID`,
  `mutation.go:36`, `execute.go:283`, :339), so reuse needs a bug or a duplicate
  from replication.
- "Its pin or object state no longer matches" must hold for **every** operation
  kind (`storage.Create … Reclaim`, `HandlePin`, `HandleRelease`, no-op
  `Rename`). The design gives no table for that.

`Checkpoints.md` l.38–39 asks for a "separate specified and proved replacement".
Fix: give a per-kind table that shows which precondition (expected revision,
allocation in `obj` or `ret`, pin generation, or similar) rejects a second apply
once the receipt is gone. Alternatively, keep `opid` permanently (16 bytes per
operation, the same growth class as `ret`) and bound only `op`. Until then D3
stays open, and S6 cannot trim receipts.

## NON-BLOCKING

- **N1. Pre-image file naming is ambiguous.**
  - C6 says "Delete `PRE(epoch-1)`". The row "after C4" says "`PRE(K)` and
    `PRE(K+1)` are both still there". The lost-commit case needs the
    pre-images of interval K-1→K.
  - These agree only if `PRE(e)` holds the pre-images of the interval that ends
    at checkpoint e. They are wrong under the other reading, in which an
    interval's log is named by the checkpoint it starts from.
  - Fix: state the convention and the deletion rule in one place.
- **N2. Hidden growth inside bbolt.**
  - The default array freelist in bbolt 1.4 is written in full on every commit,
    and `allocate` scans it linearly. Neither cost is in the estimates of 2 or
    the bounds of 8.3.
  - Fix: choose `FreelistMapType`. `NoFreelistSync` would make open an O(n)
    scan.
  - `ret` and `tomb` are permanent, so the index (`n`), the background pass and
    a set-digest recount grow with history, not only with stored data.
- **N3. The `Objects` budget still grows with history.** `admitPlan` counts
  `objects + Retired` against `Limits.Objects` (4096 by default,
  `mutation.go:537`). `ret` is permanent. So a volume reaches NoSpace after 4096
  creates in its whole life, whatever it holds now. The limits table in 4.1
  should say what `Objects` (and `Entries` with `tomb`) means after the change.
- **N4. A failed bbolt commit or fsync is not specified.**
  - A failed `Commit` (ENOSPC on growth, EIO) rolls back the whole open
    transaction, which is the whole interval's catalog state in memory.
  - Fix: state that this blocks the service, that the store is reopened
    through R1–R7, and that an fsync is never retried after an error.
  - A full data dataset stops checkpoints, and therefore trim, so the journal
    then fills too. Reserve space or define the order in which they are
    refused.
- **N5. Checkpoints cause tail latency.** A checkpoint runs on the worker:
  - C2 verifies up to 48 MiB;
  - C3 runs up to about 3,400 fsyncs;
  - C5 reads the dirty set back.

  The per-command bounds are amortised. One NFS call can wait seconds, so
  measure p99 against NFS timeouts. Until trim exists (S3–S5), C2 verifies the
  whole journal since genesis on every checkpoint, at least every 60 s when
  dirty. Each checkpoint therefore stalls writes for a time that grows with
  history, until S6.
- **N6. "Verified" in C5 checks no durability.** C5 reads the page cache. It
  catches our own bugs, not a lost fsync. The trim margin is what protects
  against a lost fsync. Say that, so that later readers do not trim at the
  newest checkpoint "because it is verified".
- **N7. Dependencies on trimmed frames are not covered.**
  - Every COMMIT depends on the previous `Through` position (`service.go:398`).
    After a trim, the oldest retained COMMIT always depends on a trimmed frame.
  - `prior()` (`operation.go:110`) indexes `h.entries[n-1]` as if history began
    at sequence 1.
  - T1 lowers the floor only for frames that a pin still needs.
  - Fix: state the rule for validating a retained frame whose dependency is at
    or below the floor (it is covered by the checkpoint record), and list
    `prior()` and the history indexing as code that S6 changes.
- **N8. Golden and testdata list is incomplete.** Not named in 4.2:
  - `internal/metrics/testdata/*.prom` would change if checkpoint or index
    counters are exported;
  - `internal/viewcontrol/testdata/`, `internal/controlledruntime/testdata/`,
    `internal/runtimeprep/testdata/` (`zq3-spec.json`) and
    `tools/lab/{,directlaunch,retained9p}/testdata/`, which look unaffected.

  Say "checked, unaffected" for each.
- **N9. Directory syncs for a new object.** C3's "sync the directories of
  created objects" must also sync `objects/` when a new `<aa>` directory is
  created (two levels: `ensureObject`, `format.go:167`).
- **N10. D1 (in-memory model index) leaves these unproven:**
  - bbolt API use: transaction lifetime across commands, the remap/reader
    interaction (B5), rollback on a failed commit (N4), freelist growth (N2),
    SIGBUS;
  - the real ordering between the bbolt file, payload and journal under power
    loss. The `SIGKILL` tests keep the page cache, so they cannot drop unsynced
    data.

  Only S7 (lab power cut) checks these, and S7 runs beside S6 and gates only
  canaries. Recommend that S5 reuse and S6 trim stay off by default until S7
  passes. That is the spirit of Direction item 4, and the plan does not say
  whether either has a switch.
- **N11. D5 (chain digest): the claim holds.** Only `apply` computes
  `HistorySHA256`. `validationAuthorizer` ignores it. `BarrieredRestart` stores
  `h.sum` and compares it only in-process (`restart.go:34`). No file or message
  carries it. E6 has no history-digest field. f55 has no code yet. Its verified
  tail should adopt the chain directly (S1 before S5), or S5 rewrites it.
- **N12. The stale-checkpoint row holds.** I checked "stale checkpoint +
  untrimmed journal: redo brings the store forward". It holds for a
  crash-consistent ZFS snapshot of the data dataset: the snapshot's payload
  and pre-images are older than, or consistent with, its index. A journal
  rolled back to a point after `through(K)` (an acknowledged tail lost) leaves
  payload blocks that are ahead of the index. They are caught on read, by W3's
  verify and by the pass, not by R3. Say so in 5.5.
- **N13. Durability is unchanged (checked).** The reply comes after the journal
  flush and `Protect`, as in `journalProtected` (`service.go:415–437`). Every
  fsync removed from the command path protects state that the retained journal
  can redo. W6 must also wait for W3's `fdatasync`, not only for W4. The table
  says W3 runs "in parallel" with W4. Make the dependency explicit.

## Answers to the focus questions

- **Durability.** Unchanged. No reply is sent for data that a crash could lose,
  except through B1: data that was acknowledged earlier, in the old part of a
  partially rewritten block.
- **One-interval redo.** Sufficient and idempotent under the lemma, given I3,
  except for the gaps in B1 and B2.
- **Bounds.**
  - History, file size and files: bounded per command, apart from N2, N3, B5
    and N5.
  - Stored data: bounded per command.
  - Checkpoint cost grows with the dirty set, and with history before S6
    (N5).
  - Startup: one interval, plus the bbolt freelist load.
- **`fsapi.Filesystem`.** Unchanged. The design touches nothing above
  `fsservice`.
- **Weaker points V1–V6.** Each has a reason and a compensating check. V4 rests
  on the D3 proof (B6). V1, V2 and V5 rest on the background pass (B5).
- **Step plan.** Main stays usable, except S4 (B3).

## Verdict

BLOCKED (B1–B6). All six fixes are changes to the design text. None needs a
new option.

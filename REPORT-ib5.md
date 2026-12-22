# REPORT ib5: W3 bounds and cleanup, first slice, with the fix for review B1

> **What:** what this branch changes, the proof, the decisions and what is left.
> **When:** for the second durability review and the merge; drop it at merge.
> **Sections:** Branch, What changed for B1, Red first, Checks, 105 "Not done" 5
> to 9 and P1, Crash points, Decisions, Limits for the reviewer, Left open.

## Branch

- `claude/homelab-fs-task-tpout9`: `3a7b638` first slice, `ddfc933` fix for B1
  and N1 to N3, then this report.
- `uname -n`: `vm` (cloud container, 4 CPUs). No lab host, no production data.
- Needs an independent durability review again before merge.
- Not merged with `origin/main`. A trial merge of `ddfc933` with `fc30ad6` had
  no conflict; the merged tree was not built or tested.

## What changed for B1

1. **Frames are classed by kind and by the grant they name**, read from the
   bytes. A frame that an open slot owes is always taken, because its room was
   counted when the slot opened. Uncounted finishing frames must leave what is
   owed and one release frame. New work must leave what is owed and 16 release
   frames. The only word taken from a caller is `ExpectGrants(n)`, since a
   remote origin has nothing in its stream when it asks for a grant; the spec
   says what a wrong n does.
2. **Every open slot is counted**, also those found when retention is switched
   on in a stream that is already inside the reserve.
3. **Bound and proof** are in `docs/spec/Checkpoints-W3-cleanup.md` ("Bound and
   proof"). The packing step is tested against brute force (60,000 random
   cases). The whole claim is tested on 200 random streams with real frames,
   trims and restarts.
4. **A refusal before a write is `segment.ErrNoRoom`** (still an `ErrLimit`).
   `StreamAllocator.place` and `Origin.place` do not gate on it. `Origin`
   returns `ErrFull`; the operation keeps the state of its durable frames, is
   not reported committed or lost, and the same message can be repeated.
   `Machine` keeps the request waiting before it stages a grant.
5. **N1:** tests for the survivors, the `ErrExist` one first. **N2:** in
   `RetentionOptions` and the spec. **N3:** `RetentionObservation.Reserve`
   (`Withheld`, `Full`, `Short`, `TooSmall`), from the start on.

Found while fixing: with two instances and an instance of at most 16 frames or
16 KiB, new work stopped before anything was sealed, so nothing could ever be
trimmed. `ReserveRelease` now refuses such limits, and with them the start.

## Red first

With inert stubs for the new functions, before the implementation:

```
normalnode  TestRetentionChoiceResolvesGrantInsideReserve (reviewer's probe 1)
  the choice that resolves the grant: origin source: no room for the frame
origin      TestReserveLetsOpenOperationFinish (reviewer's probe 2)
  origin: durable outcome uncertain: origin source: no room for the frame
origin      TestOwnerOriginRefusalDoesNotGate
  durable outcome uncertain: replication sequencer: shared stream gated: uncertain sync at position 2
sequencer   TestStreamAllocatorKeepsStreamAfterRefusal
  install: shared stream gated: uncertain sync at position 1
sequencer   TestMachineWaitsForRoom
  ledger poisoned: replication sequencer: shared stream gated
retention   TestReserveModelAlwaysFinishesAndTrims
  a frame that finishes an open slot was refused at 4
```

Two more were red during the work: `TestReserveRecipientOfDecline` (15 open
slots, 0 counted) and `TestMachineRetriesGrantRefusedByAppend` (`ledger
poisoned: frame at position 1, next is 2`).

First slice, unchanged from before: segment `ordinary appends stop at 10, want
7`, receiver `origin cursor below the released base`, retention `retired 0
intents, want 2`, normalnode `creator stopped at 13, want 10`.

## Checks

- `go test -race -count=1` on `ddfc933`, all five changed packages and every
  importer: 49 packages ok, none failed; 6 importers have no test files.
  Changed: segment 66.585s, retention 63.534s, normalnode 50.440s, origin
  1.517s, sequencer 43.349s. Longest importers: controlledruntime 1486.389s,
  viewcontrol 1105.449s, fsservice 1007.054s, simtest 738.886s,
  storage/storagecrash 576.221s, sim 445.801s, guestbridge 225.115s, nfsfront
  202.670s, controlledvalidation 86.604s, apply 74.656s, transactions 65.976s.
  All others: cmd/hfs-nfs1-dev 1.066s, checkpoint 37.055s, checkpoint/closure
  5.208s, daemoncli 28.470s, emergency/activation 2.372s, emergency/admit
  2.270s, emergency/exit 2.369s, emergency/gate 1.083s, emergency/hostreg
  1.392s, emergency/local 4.607s, emergency/registry 1.920s, emergency/retain
  8.718s, fuseadapter 6.829s, journal/emergency 2.046s, metrics 1.564s,
  nfsbudget 1.017s, recovery 2.709s, recovery/evidence 1.146s,
  recovery/fullrestart 2.021s, recovery/loss 10.910s, recovery/placement 5.722s,
  recovery/promotion 1.021s, recovery/rejoin 1.015s, recovery/selection 1.031s,
  recovery/transition 6.501s, allorigin 1.028s, delivery 1.644s, receiver
  1.134s, retained9plab 1.278s, runtimeprep 2.310s, snapshot 1.043s,
  snapshot/barrier 10.533s, snapshot/restore 2.450s. `controlledruntime` was
  started twice to save time; the result is of the run that finished, the
  duplicate was stopped.
- The older runs on `3a7b638` were stopped as instructed and count for nothing.

- Linux build and `GOOS=freebsd GOARCH=amd64` build of `./...`: exit 0.
- `go vet ./...`: clean. `golangci-lint` on the five changed packages: 0 issues.
- Docs: `doc_index.py check`, `check_doc_size.py --base origin/main`,
  `check_readme_size.py`, `check_links.py --live`: OK. `tools/docs`: 62 tests OK.
- Mutants of this change: 73, through build overlays. All are killed. The first
  round left 19 alive, which led to eleven more tests. The 73 include the six
  survivors that the review marked "test missing".
- First slice, on `3a7b638`: 25 mutants, all killed; not repeated.
- Not run: `crap-check.sh`, anything on the lab.

## 105 "Not done" 5 to 9 and P1

| Item | State |
|---|---|
| Replica floor in the v1 local trim | not done: needs a mapping from v1 journal frames to v3 frames, which does not exist |
| Old reclaim intents | done |
| Superseded stages and spool files | trim spool files done; superseded resync stages and spool files of crashed resync installs not done |
| Anchor compaction after 4096 releases | not done; a resync install at the bounds now refuses before it writes |
| Room for the release frame | done, with B1 fixed; receiver checkpoints not covered |
| `OriginCursor` below a trimmed base | done: `ErrReleased`, and the receiver goes on from the new base |
| P1: the two syncs in `matchExisting` | done: a test that passes on the old code and kills 3 mutants |

## Crash points

Tested, in the file system simulator:

- each step of retiring intents and spool files, then a crash and a retry;
- the intent's write, sync and directory sync failing, and cancellation there;
- a trim cut after 0, 1, 6 and 7 unlinks, with cleanup before and after;
- P1's two syncs;
- by the reviewer: 732 cases of two failed releases with cleanup at each
  mutating step, in three data-loss modes, on `3a7b638`;
- for the reserve: restarts at random points in the model, which rebuild the
  open slots from the retained frames. These are clean reopens without data
  loss.

Not tested:

- data loss in the middle of an append while the reserve is on. The reserve
  adds no write and no file; it only decides before the existing append;
- real disks, real power loss, the lab, FreeBSD at run time (built only);
- retention together with the real `Machine` and `Origin` on one stream (see
  Left open 1).

## Decisions

- Classed frames and counted slots, not "nothing is admitted unless all fits",
  because it also covers slots that were open before retention.
- A stream too full at switch-on still starts and reports `Short`: refusing the
  start would stop the node, and no rule can make room in it.
- A full stream makes `Machine` wait and not deny: a denial does not reach the
  origin yet.
- A refusal after the fragment was already sent to M stays uncertain and gates.
- Outside retention one thing changes: at the hard bound of a stream a refusal
  no longer gates.
- From the first slice: at most one undischarged release frame; the current
  anchor's intents and everything that cannot be judged stay; a cleanup failure
  never blocks a trim; one trimmer per backend.

## Limits for the reviewer

- The proof assumes that replicas discharge the release and that the lease
  holder's checkpoint covers finished slots, unchanged for two passes.
- The recipient role on another node (M = B) and transaction frames are not
  wired. They are classed; the number of slots B is given is not bounded.
- A denied request keeps its room until the `Origin` is replaced.
- A grant too large ever to fit holds up its closure (`TooSmall` warns for
  grants of 4096 bytes only).

## Left open

1. **Before roles and retention share a stream:** a trim's release frame moves
   the source on, but `Origin` and `StreamAllocator` keep their own next
   position and would gate. This is older than this change.
2. Room for receiver checkpoints when several nodes are full at once, and for
   the recipient role.
3. Superseded resync stages and spool files of crashed resync installs.
4. Anchor compaction.
5. The replica floor in the v1 local trim.

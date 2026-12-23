PASS

# Review of task 4d5: the redo completes an unfinished identity.json

Reviewed: `e2478f12` (red tests `f944a874`) against `5eb6cfba`. Report only:
no file of the author was changed. No blocking finding.

## Answers

### 1. Can the redo hide real damage? No case found

`finishIdentity` runs only with `reset && s.redo` (`format.go:220`).

- **Is the object never in the checkpoint?** `s.redo` is set only by `Reopen`
  and cleared only by `RecoverDone`, which every recovery calls, also one
  with an empty suffix. `ensureObject(..., true)` is called only by `apply`,
  after `stage` accepted the operation against the catalog of the record.
  `installObjects` refuses (`Stale`) a creation of a live object and of a
  retired one, before any file is touched.
- **Object ID used again:** refused as above. A creation that was never made
  durable leaves an orphan directory; its random ID is not issued again.
- **Frame applied twice:** within one redo, `seen` and the receipts stop it.
  After a redo that was cut, the record is still the old one, so the same
  frame creates the object again. That is correct.
- **Complete, truncated later:** if the object is not in the checkpoint, the
  file is completed silently. Nothing is lost: all its bytes come from the
  frame, and the payload is written again from the frames too. If the object
  is in the checkpoint, the file is not written.
- **Other lifetime or other creation:** `creation_operation` is in the file.
  A complete one is refused. One cut before that field cannot be told apart,
  but `checkThrough` and the floor check tie the store to this journal first.
- **Creation rolled back:** its frame is gone, so no redo reaches the file.
  Only a controlled restart (`loadImage`) walks all object directories.
- **Trim and ub5:** the floor does not change the argument, since it is always
  at or below the mark. ub5 changes neither `format.go`, `catalog.go` nor
  `reopen.go`; its `WorkspaceReady` and start sweep run after `RecoverDone`.
- **Snapshot barrier:** its checkpoint is the same index record. The file and
  its directory are synced in `ensureObject`, before the catalog holds the
  object, so before any commit can.
- **Rebuild:** it starts in an empty workspace with `s.redo` false. One that is
  cut has no usable record or pointer, or is reopened by the rule above.

### 2. Checks before the write

- Symlink (file or object directory), FIFO, directory, other owner, other
  mode and a second link are refused, and the target stays unchanged. The
  author tests mode and link; I tested the others.
- Another opener: the roots are private and one process holds the volume
  lock. Between the check and the open there is a gap only for a process of
  the same user that ignores the lock. This is so for every file here.
- No append flag; the missing bytes go to the explicit offset `n`.
- Short write, ENOSPC and EIO leave a beginning of the file. The start is
  refused and the next one completes it (tested with 0, 1, 60 and all but
  one byte written).
- Order seen in a trace: write, fsync of the file, fsync of its directory,
  payload, then the redo commit. A failed fsync refuses the start.

### 3. A cut during the repair

Every step leaves the file missing, empty, short or whole, and one rule covers
all four. I cut the repair twice in a row at each kind of step (write with
nothing, some or most bytes; fsync), Trim off and on. The third start always
completed the file and committed. The author's harness also cuts in the redo.

### 4. Zeros at the end

Right for ZFS. The file is about 220 bytes and is written by one call, so
contents and size are in one transaction group; the creation can be in an
earlier one (empty file). A replay of the intent log gives the creation with
or without the write. So: missing, empty or whole; after a repair, also the
earlier beginning. Zeros at the end would be real damage. This is reasoning
from how ZFS works, not a test on a ZFS pool.

For ext4 a note is enough. If a file system does show zeros there, the start
is refused: a rebuild without Trim, a volume that does not open with Trim. It
fails closed.

### 5. Other files with the same pattern

The statement about `StageCheckpoint`, `PublishCurrent` (no caller outside
tests) and `internal/checkpoint` (no importer) is right. The list is not
complete; see N1 and N2.

### 6. Damage to the identity.json of an object in the checkpoint

The observation is right, and it is also not found later in normal operation.
Only `verifyDescriptor` and `walkPrivate` read the file, both through
`loadImage`, so only in `Open` and `Restore` (controlled restart, baseline).
The background pass checks the index and payload blocks, not this file.
Service does not depend on it: the index holds the same descriptor. It should
be a small task of low priority; see N3.

## Findings, all NON-BLOCKING

- **N1, start files with the same pattern (older than this change).**
  - `cluster.json` (`internal/cluster/lifetime.go`, `bindCluster`): with an
    empty file every later start of that node ends with `EOF` until the file is
    removed by hand. This one **is** read by a start. It can only happen at
    the first start of a control directory. Worth a task.
  - `volume.json` (`nfsdev.Init`): a cut before its fsync leaves a volume that
    `Open` refuses (`EOF`) and `Init` refuses (directory exists). `Init` had
    not reported success, so no data is lost; the folder must be removed by
    hand. ub5 adds the missing directory syncs, not this. A clearer error
    message would do.
- **N2, more files for the list in `Storage-crash-harness.md`.**
  - `staging/*/allocation.json` (`Allocate`): an empty one makes every
    creation fail, also in the redo. No production code calls `Allocate`.
  - `preserve` in the replication receiver: its own empty file is refused
    as "differs" for good, and the stream stays failed (fails closed).
  - The record logs of `placement/handoff` and the progress image of
    `apply.SuspendRestart` are also created directly under their final name
    and refused when unfinished (read, not tested).
- **N3, task proposed:** the background pass compares each `identity.json`
  with the descriptor in the index and reports a difference.
- **N4, tests that are missing:** short write, write error, second cut,
  symlink, FIFO and owner have no test of the author. The code is right in
  all of them.

## Mutants

| Undone | Result with the author's tests |
|---|---|
| the whole call | fails |
| only during the redo (`s.redo`) | fails |
| private file check | fails |
| comparison of the beginning | fails |
| overwrite any file | fails |
| write at offset 0 | fails |
| comparison in `immutable` | fails |
| fsync in `immutable` | fails (older test of a retried creation) |
| `reset` | survives: no caller has `s.redo` without `reset` |
| `n == len(raw)` | survives: it would write zero bytes |
| short write, write error, read error ignored | survive, also my tests: `immutable` reads and compares the file next and refuses it |

The survivors change no result, so they are no gap.

## Runs

| Tree | `internal/storage` with `-race` | `storagecrash` |
|---|---|---|
| `e2478f12` | ok, 160 s | ok, 284 s |
| merged with main `8203bd29` | ok, 166 s | ok, 298 s |
| merged with ub5 `5591270c` | ok, 172 s | ok, 310 s |

Both merges are free of conflicts, and `go vet` is clean on both. My own tests
also pass on the merge with ub5. ub5 and main were not merged together. The
trial merges and my tests are not pushed. No lab host was used.

# txconformance: transaction and alias conformance (SN25, local half)

Status: the suite has two targets: the in-process `Fake` with its planted
defects, and since 2026-12-31 (task u15) a real volume with two mounts
(`MountSuite`, see "Two real mounts" below). FUSE mounts of several nodes are
not a target: the guest path is a local NFS mount (`docs/NFS-guest-path.md`).

## Pieces

- `Target`: `fsapi.TransactionService` plus `Snapshot` (the visible namespace)
  and optional `AliasOps` (ordinary per-mount read, write, chmod, unlink, lock,
  open, map) and `Faults` (hold apply, crash after decision, restart). A case
  that needs a missing capability reports SKIP with a reason, never PASS.
- `Oracle`: the external anchored-ID/result oracle of Transactions.md
  "Failure cases and verification obligations". It computes the expected
  namespace from its own flat path model, never from target structures, and
  checks:
  - one protected digest per anchored ID. Every submitted original is kept
    by digest, and a COMMITTED outcome applies the original whose digest won
    the claim, whichever origin submitted first;
  - one immutable terminal outcome per claim (PENDING never follows it);
  - ID_CONFLICT exactly for foreign-digest replies;
  - receipt object and replacement IDs;
  - an effect applied once;
  - every snapshot equal to the expected state, with no partial install, no
    premature reclaim, no leak, and a visibility generation that never
    decreases.
- `Cases()`: 25 cases in seven families: `rename` (file, symlink, directory,
  there and back, replace), `hardlink` (shared bytes and metadata, locks, open-unlink,
  same-object rename), `negatives` (rejections, cross-volume cycle,
  expected objects and revisions, permissions, another user, read-only views), `duplicates` (same-ID retry, ID conflict, concurrent origins,
  unknown and retired IDs), `delayed-apply` (held commit invisible, cancel
  before and after commit), `closure-recovery` (crash after decision) and
  `cache` (alias write coherence, mmap across restart).
- `CrossMountPOSIX(dirA, dirB)`: ordinary cross-mount rename and link of a
  file, directory and symlink must return EXDEV with both sides unchanged.

`go test ./internal/txconformance` runs the suite against the fake, and proves
that each planted bug fails its cases. The planted bugs are non-atomic install,
re-executed duplicates, no alias invalidation, skipped permissions,
premature reclaim and a wrong rejection code. `TestConcurrentOriginsWithLatency`
delays the first origin's Execute by 50 ms so that the later submission wins
the claim. `TestCrossMountPOSIXReportsEXDEV` reads
`HOMELABFS_TXCONF_EXDEV_DIRS=dirA:dirB`. Nothing sets it today. Without it,
the test is a plain local baseline (the test temporary directory against
`/dev/shm`) that involves no FUSE, and it skips when both are on one
filesystem. Two real mounts of one volume run
these cases in `TestTransactionSuiteThreeVMs`.

## Two real mounts

`MountSuite` (`mounts.go`) runs the cases on one volume of three real daemons.
The fixture's two volumes are two folders of it. The first is used through the
mount at A and the second through the mount at C, and every transaction goes by
the command `homelabfs transaction`. Each snapshot is a walk through both mounts,
which have to show the same, C first. A name in any other place of the volume is an
error, and so is a change that comes only when the numbers of a case are given up. The
oracle is the same one.

- `TestTransactionSuiteOverTwoMounts` (`internal/daemoncli`): three daemons in one
  process and plain NFS calls. 18 cases pass in 20 s, and `negatives/permissions`
  too if the test runs as another user than root.
- `TestTransactionSuiteThreeVMs` (`tools/cloud/transactions.sh`): daemons on three
  FreeBSD VMs as an ordinary user, and two mounts of a Linux kernel in
  a fourth. `Folders` does the file operations there, in `cmd/hfs-mount-ops`.
- `TestMountSuiteOverAFolder`: `MountSuite` itself, with a stand-in for the command
  that is right, and with three that are wrong and have to fail.
  `TestReviewC1TheSuiteNoticesAWrongCommand` has 18 more of these.

What it skips, with the reason in the result: locks (the mounts have `nolock`),
views, expected objects and other users (the command has no words for them), and
the four cases that hold or crash the service inside a transaction. The last ones
run against the service itself in `internal/fsservice`, and a crash of A under a
real mount is `TestLabTakeoverMountTransactionsThreeVMs`. What it cannot prove: the
decision, the positions and the replaced object of a receipt, which the command
does not tell. `MountSuite` fills them in. Nothing here looks at times, and two
requests with one number are not at work at once: the command refuses the second as
busy until the first is over (`internal/fsservice` has that case).

One tree serves all cases: what a case changed is put back with ordinary changes,
as a lab volume keeps the room of every file it ever had, about 45.

## Decided result-code mapping

Transactions.md lists the pre-admission codes but leaves some cases open. The
choices below are *decided 2026-12-13 under the owner's delegation; the owner
may override*. Transactions.md should adopt them when SN23 implements the
engine.

| Case | Outcome |
|---|---|
| File or symlink onto a directory, or a directory onto a non-directory, with `Replace` | `REJECTED(DESTINATION_EXISTS)`: a forbidden replacement |
| `Link` of a directory or symlink | `REJECTED(UNSUPPORTED_OPERATION)` |
| An intermediate symlink in an endpoint path | `REJECTED(INVALID_INPUT)` |
| An intermediate non-directory or a missing parent | `REJECTED(MISSING_OBJECT)` |
| An endpoint view that does not belong to its volume | `REJECTED(INVALID_INPUT)` |
| `Rename` onto a name of the same object with `Replace` | `COMMITTED`, no-op, no `Replaced`. With `NoReplace` it is `DESTINATION_EXISTS` |
| `GetStatus` or `Cancel` of a number never claimed (authority available) | `REJECTED(UNKNOWN_ID)`, unclaimed, no effect |
| Execute or GetStatus at or below the retirement floor | `RETIRED_ID` |
| Execute, GetStatus or Cancel while the anchor is down | `INDETERMINATE(MISSING_AUTHORITY)` |
| Reply to a request whose COMMIT was protected before a crash | `INDETERMINATE`; after recovery the same ID returns `COMMITTED` |

Every rejection consumes its ID. A same-bytes retry returns the identical
rejection.

## Fake simplifications

The fake is a test target, not an engine:

- The anchor coordinates every transaction.
- Every volume is one mount.
- Directory link counts are fixed at 1, so the oracle compares link counts
  for regular files and symlinks only.
- Sticky-bit, policy-version and name-revision locking are not modelled.

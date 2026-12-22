# Durability review: fix of task fb5, first slice

Review round 2 for fb5, slice 1. Reviewed: 1820799c, 8674682d, e8545d4a,
e5747a92 and merge 702df860 on `fb5-slice1-fix`, on top of 901164a0. Round 1 is
`REVIEW-fb5.md` on `fb5-review-1`. Report only; no code was changed.

**Verdict: PASS.** B1 is fixed. A promise never waits for a pass, and after it
at most the one unlink already in flight completes. I found no order in which
that loses data. Two sentences of the stated reason are not exact, though the
conclusion holds (N1, N2).

## BLOCKING

None.

## B1: the four steps again

A pass holds the lease, X waits for it, Y waits behind X, Y's caller cancels.

- Y now returns at once with `context.Canceled`; X installs and stays installed.
- `Answer` with a 50 ms deadline returns `DeadlineExceeded` on time.
- 2000 I3 with random deadlines beside passes that come and go: the number of
  installs equalled the number of answered I3 exactly, and the lease was left
  clean. Also under `-race`.

The context is checked after each of the three waits: the participant's lock,
the lease change and Replication's lock. Removing any one check fails a test.

## N2: what a pass may still delete after a promise is durable

**One journal file: the unlink already in flight, and only below an anchor that
is already durable.** It may also remove its own spool file after a failed
publication. I checked this from the code and with these probes:

| Probe | Result |
|---|---|
| The promise arrives inside each of the 8 unlinks of a trim, and that unlink completes late. Each with and without a second promise, a waiting successor install, and a crash: 64 cases | only that file went; no later unlink began |
| The same 64, restarted on the same control directory with the old authority file | the journal opens and nothing more goes |
| Promise at a random moment, unlinks of 2 ms, 200 runs | 157 fell inside a trim; never more than the unlink in flight |
| Pass hung in `Acquire`, `VerifyArchive`, `Exclusive` or `Release` | the promise returns; afterwards nothing is written |

By order of events:

- **Promise against the start of a pass.** The pass registers as holder and then
  asks the floor; the store publishes the floor and then looks for a holder. One
  of the two always sees the other.
- **Second promise.** It finds a canceled pass, or none. No effect.
- **Install.** It waits for the slow unlink; the promise does not. The successor
  has another epoch, so its passes refuse the old stream.
- **Crash.** The anchor was durable before the first unlink, so the stream opens
  whether or not the last unlink survived.
- **Restart.** The floor is read back. With the old authority file the node
  **refuses to start**, so no pass runs at all. That is not new.
- **Failed write of the promise.** The store then closes everything, and the
  hook stops the pass.
- **Between the promise's last sync and the hook** (no wait lies between) the
  pass is not canceled yet. The promise is not answered at that point, and the
  release conditions still hold.

The guarantee needs a backend that checks its context before each operation, as
`vfs.OS` does: `unlinkInstance` has no check of its own (see N3).

## NOT BLOCKING

### N1. "A promise makes none of them untrue" is too strong

The promise begins a promotion, and RECOVERY is one of the floors that "allowed
it". A survey taken after the promise could hold more. What makes the unlink
safe is the other half of the argument: the anchor is durable, every replica
holds the frames, and the archive was verified. Say that instead.

For the same reason, name the **anchor** beside the release frame in the
paragraph on the close handshake. An anchor in progress can move the stream's
first frame after the promise. The proposed `Admit` covers both.

### N2. "The stream already starts above it for every reader" is not exact

It holds for whoever opens the stream. Inside the process, the shared
`OriginSource` keeps its old first frame until the reopen. Main's new
`SnapshotCut` reads A's own stream from the start without excluding a trim, so
beside one it can hit a missing file. From reading, it then fails and does not
capture a wrong cut. The capture must take the lease or `Exclusive` before both
are wired.

### N3. Tests

Three real changes survive the suite:

- **`Release` under the canceled context of the pass.** A leaser that honors its
  context would then never release after a promise or an install.
- **`ReleaseTimeout` left at zero** instead of the 10 s default: every `Release`
  would start with an expired context. The fake leaser ignores its context, so
  neither of these two shows. Let the fake check it.
- **The snapshot gate told of an install before the context check.** The merge
  message promises that a canceled I3 leaves the gate alone; no test holds it.

Also, `TestRetentionPromiseAtAnyStep` never completes the unlink in flight,
because its disk sees the canceled context first. The spec's item 1, "one
unlink", is therefore untested, and so is a restart that keeps the promise: the
next lifetime in that test gets a new control directory. My probes cover both.

An explicit context check in `unlinkInstance` would remove the dependence on the
backend.

### N4. A canceled I3 can report a refusal

When the context ends at Replication's lock, `InstallLocal` wraps the error with
`%v`. The caller then sees `ErrInstallLocal`, "local installation refused", and
`errors.Is(err, context.DeadlineExceeded)` is false. Nothing is installed, and
no caller tells the two apart today.

## The other questions

- **N3, bound and context.** Two delivery passes is right: the Go mutex hands
  over after one overtaking. `Release` gets its own 10 s, also in a canceled
  pass. `Retention` without `Promises` refuses the start, and a waiting change is
  visible. The list of what has no bound is complete as far as I can see.
- **N1, N4 and N5 of round 1, wording.** Correct now. The spec says that appends
  stop with `ErrLimit` and requires qb5 before wiring.
- **The six mutants of round 1.** All six now fail an assertion.
- **Merge.** No conflict, and nothing was changed by hand. The snapshot gate
  learns of an install after the context check and under Replication's lock.
  Placement and the snapshot service take neither the lease nor the store's hook.
- **Default path.** Unchanged. Nothing outside tests sets `Retention` or builds
  a participant. With `Promises` on, each floor change makes one extra call that
  finds no pass. The daemon changes in this range all come from main.

## Mutants

22, run through an overlay with the retention, authority, participant, promise
and snapshot tests of `internal/normalnode`, or with the `promise` package. An
unmutated control passed.

| Mutants | Result |
|---|---|
| the six of round 1 | killed |
| no hook; the hook waits for the pass; the hook runs before the floor is published | killed; the first two by the time limit |
| no floor check at the start of a pass, or before the first unlink | killed |
| participant lock ignores the context; no check after that lock, the change or Replication's lock; I3 with a background context | killed |
| `Release` without a bound; `Retention` without `Promises`; the count of waiting changes never falls | killed |
| `Release` under the canceled context; default timeout unset; gate told too early | **survived**, N3 |

## Checks

| Check | Result |
|---|---|
| `go build ./...`, linux and freebsd | ok |
| `go vet` of the affected packages | ok |
| `gofmt`; `golangci-lint` on `promise` and `authz` | clean |
| `golangci-lint` on `normalnode`, without tests | 2 `unused`, both in functions this fix does not touch |
| `doc_index.py check`, `check_links.py --live`, `check_doc_size.py`, `check_readme_size.py` | ok |
| `-race`: `normalnode` 99 s, `recovery/...`, `replication/...`, `retention`, `journal/segment`, `snapshot/...`, `daemoncli` | ok |

## Not checked

- The CRAP coverage check: its script is not in this environment.
- Lint of the test files of `normalnode` and of the rest of the repository.
- Importers beyond the packages above, such as `controlledruntime`.
- A real disk: all probes use the simulated one. Nothing ran on the lab.

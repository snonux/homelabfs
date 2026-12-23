# Review round 3 of fb5, parts 1 to 3, and of its merge with main

- **What:** independent durability review of two heads: `d4657f35`
  (`claude/fb5-checkpoint-producer`; new: `da018864`, `cb5bc0ba`, `f73dead5`,
  `d4657f35`) and `5f00716d` (`fb5-merge`: merge `a12c8495` and one fix).
- **Read it when:** you fix or land either head, or wire the producer.
- **Sections:** verdict; round 2 again; reads outside the mutex; one store per
  directory; the closed gate; the tests; the merge; non-blocking; checks.

Report only. The producer stays unwired. Nothing here ran on the lab.

## Verdict

BLOCKING: none.

- `d4657f35`: **PASS**
- `5f00716d` (with `a12c8495`): **PASS**

## Round 2 again

| Round 2 | State now | How checked |
|---|---|---|
| B1, race in the admission bound's test | fixed | `-race -count=5` passes |
| NB2, a hung read stops writes | fixed for reads | a hang at each of 47 read and 40 store places stops no append |
| NB3, the view copied after the gate opened | fixed | timer before the copy: refused in all four cases |
| NB5, two stores on one directory | fixed | "One store per directory" |
| Surviving mutants of the producer | fixed | all die now ("The tests") |
| NB6 and NB7, text | fixed | read |
| N2, where a write waits | decided | spec item 7 has the conditions of round 2 |

N2: in the probe a request at a closed gate gets `BUSY` at once and the drain still
ends. A wait before the carrier is still required before wiring.

## Reads outside the mutex (`cb5bc0ba`, default path)

I found no way for a reader to see anything but the exact bytes of a durable
frame, or an error.

- **Not durable, half written:** `next` moves only after the frame's file and its
  directory are synced, and the bounds are read under the mutex.
- **Failed append:** it poisons the source before `next` moves. Durable frames stay
  readable; the failed one is never returned.
- **Sealed:** a seal writes a new file. No published frame file is renamed or
  rewritten.
- **Trimmed, reused name or descriptor:** a sequence is never written twice, and
  each read opens its own descriptor. An open file keeps its bytes after unlink.
- **Close:** `OriginSource` has no `Close` and keeps no descriptor for reads.
- **Order:** a cursor has its own mutex, always taken before the source's.
- **Who relied on the old lock:** nobody, for exclusion against a trim. `Trim` never
  held it for its unlinks. The lease, `Exclusive` and `sender.Maintain` do that and
  are unchanged.

A stress test (60 seeds, `-race`: appends, failed appends, seals, trims with
`Reopen`, slow and failing reads) read 32,406 frames beside 218 trims and 60
poisoned sources: no early frame, no other bytes, no gap, no race. On the code
before `cb5bc0ba` it reports a race in `OriginCursor.Position`, which the commit
removes.

A trim that overtakes a read on a real disk gives "not exist" at `open`,
`ErrCorrupt` at `stat` (link count 0) and the exact bytes at `read`. The old code
gives the same three, so "same bytes and errors" holds.

## One store per directory

- A second process is refused with `ErrLocked`, in both directions and through a
  linked parent directory.
- `kill -9` leaves no lock; there is no mark on the disk that could stay.
- Never two holders in 480 racing opens.
- A linked store directory, and a mode that lets group or others write, are refused.

## The closed gate for the view

The capture checks its own hold after it copied the view. The variants "no check",
"any hold will do" and "the wrong owner" each fail a test.

## The tests

They still prove what they did. The longer drain bound hides nothing: the tests of
the bound set 50 ms themselves, and a capture that opens the gate too early, too
late or never fails a test. Of 31 mutants of the producer, the store, the lock and
the gate, one survives: a timer that is not stopped, which changes no behaviour
because its function runs once.

Of 13 mutants of `internal/journal/segment`, five survive the package's own tests:

| Mutant | Meaning |
|---|---|
| `bounds()` without the mutex | real gap; my stress test finds it |
| `Next` without the cursor's mutex | real gap; my stress test finds it |
| `Position` without the cursor's mutex | real gap; my stress test finds it |
| `Read` without the lower bound | the file is gone or still exact; no wrong bytes |
| `Next` without the check of the frame's identity | old defence, not new here |

## The merge, `a12c8495` and `5f00716d`

I read both commits and ran the merged tree from an exported copy.

### The five conflicts

All five keep both sides. Besides them the merge changes only tests and the wording
of the docs index; I compared it with an automatic merge.

- **`OriginCursor.Next`:** base and end come from one look; after any failed read it
  asks for the base again. With a real trim and `Reopen` on a real disk, a read
  overtaken at `open` or at `stat` gives `ErrReleased`, and at `read` the exact
  bytes. The `ErrCorrupt` at `stat` no longer reaches a cursor's user. The stress
  test (30 seeds, `-race`, 107 trims) passes. Between unlink and `Reopen` the cursor
  still reports a missing file, as before.
- **`node.go`, `retention.go`, `retention_test.go`, the retention spec:** right.
  The reserve is turned on after every refusal that can still stop the start.
- **ib5's counts:** slots and rooms are read and written under the mutex only, and
  nothing under it calls `bounds()`.

### The three questions about `5f00716d`

1. **Can a request that was granted, staged or sent get `BUSY`? No.** `DenyWaiting`
   needs the phase before the grant, a refusal for want of room, and nothing staged.
   A grant is sent only after its phase has changed. An uncertain install poisons
   the Machine, and then it denies nothing. Checked by a probe for the staged case
   and by the author's test for the granted one.
2. **Can the cut move? No.** Denying touches neither the view nor the stream. The cut
   is taken under the stream lock, with the own hold and a quiescent Machine checked
   again. A step of an earlier capture cannot run beside a later one, because only
   one step runs at a time.
3. **Does the ordinary path change without the gate? No.** Only `drainStep` calls
   `DenyWaiting`, and it needs the gate. `machine.go` is unchanged by this commit.

### Non-blocking for the merge

1. **A late drain step refuses a request at an open gate.** The step outlives its
   capture. *Steps:* fill A's stream, let one request wait, hold the serial stream's
   lock, run a pass with a drain bound of 50 ms, release the lock. *Seen:* the pass
   fails with "accepted work is not drained", the gate is open, and the waiting
   request then gets `BUSY` although no capture follows. No data is at risk and it
   was never granted, but the write fails for nothing. Check inside `Sequence`, before
   `DenyWaiting`, that a hold still closes the gate.
2. **The guards of `DenyWaiting` are not tested.** The tests pass without
   `|| s.staged`, without `!s.waited` and without `m.poisoned`. The code is right
   today; the first is what makes answer 1 true, so it deserves a test. `blindSource`
   in `room_test.go` reaches it: `Step` fails with `ErrNoRoom`, then `DenyWaiting`
   must say no.
3. **A staged request without room would still hold up the drain.** It happens only if
   another frame takes the room between `Admits` and `Install`. I see no way while
   every append to A's stream runs under the stream lock. Write that down as a
   condition for the wiring of the receiver and the trim.
4. **Each `BUSY` keeps room at its origin (before wiring).** A denial does not reach
   `Origin` yet, so an operation denied here stays counted by `ExpectGrants` (three
   frames of up to 8 MiB) until its `Origin` is replaced. ib5 says this for denials
   in general. With the producer each capture can add some, so a remote origin's
   stream can come to refuse new work with nothing in it to finish. From reading, not
   run. The producer's spec, item 7, should name it.
5. **One checkpoint for two retention passes:** recorded as the leaser's duty. The
   stream that is full at an install is recorded too ("Not done", 10).

## Non-blocking, `d4657f35`

1. **A fork can keep the store's lock for a moment.** A child holds the descriptor
   between fork and exec. *Steps:* close and reopen the store while other goroutines
   start processes. *Seen:* 45 to 108 of 300 opens failed with `ErrLocked`. The
   producer's reopen after an uncertain publication loses one pass and retries; a
   barrier's capture fails once. A few short retries would do. No data is at risk.
2. **No concurrent test of the reads** in `internal/journal/segment` (three rows in
   "The tests"). This is the one change on the default path, so a small test with a
   reader beside an appender under `-race` is worth adding.
3. **`ErrCorrupt` for a file that a trim unlinked.** Older than this branch. After the
   merge only `Read`, a resumed `Cursor` and `SealedInstance` can still show it.
4. **A duplicate append still reads under the mutex** (`origin_source.go:223`), so a
   hung read there stops writes. The spec should name it.
5. The storage root itself and the owner of the store's directories are not checked.

## Checks

`crap-check.sh` is not available here.

On `d4657f35`:

- `go test -race`: journal, normalnode, checkpoint, vfs, retention, snapshot,
  logicalview, recovery, emergency, daemoncli; replication receiver, delivery,
  sequencer and origin: pass. Without `-race`: simtest, authz, `cmd/...`: pass.
- Probes of rounds 1 and 2: random store faults (780 crashes, 975 publications,
  37,293 archive proofs), random captures (336 passes, 158 published, 102 crashes),
  round trip, authority lost during each of 28 reads: pass.
- `go vet` of the changed packages and `go build ./...` for FreeBSD, `gofmt -l`,
  `golangci-lint` of the changed packages: clean.
- Docs: links, sizes and README pass. The index check, and the one unit test that
  runs it, fail only because this report is not in the index.

On `5f00716d`:

- `go test -race`: journal, retention, vfs, normalnode, daemoncli, snapshot,
  checkpoint; replication sequencer, origin, receiver and delivery: pass. Without
  `-race`: simtest, logicalview, recovery: pass. My probes for the merge ran beside
  the author's tests.
- `go build ./...` for FreeBSD, `go vet` of normalnode, sequencer and segment, and
  the link check of the docs: clean. I did not run its linter or other docs checks.
- 8 mutants of the merge: four die. The three guards above survive, and so does
  "deny one request per step", which only makes the drain slower.

Verdict: PASS for `d4657f35` and for `5f00716d`.

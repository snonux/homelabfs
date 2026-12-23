# PASS for the merge: durability review of hc5 (many earlier journals)

> **What:** independent review of `hc5-many-journals` (30108572) against main e840dd35; report only. **When:** before merging hc5, and before any lease holder exists. **Sections:** Verdict, Default path, Questions 1 to 5, Findings, Mutants, The three tests that time out, Race runs, Before a lease holder, Reproduce.

## Verdict

**PASS. hc5 can be merged alone.** No blocking finding.

- With the keys off, nothing changes that I could observe.
- I found no way to lose a confirmed frame, and no node that is READY, trimmed or
  counted as a holder on incomplete knowledge.
- H1 to H3 are about cost and availability at many restarts. They need retention
  or catch-up to be on, so they do not block the merge. They must be solved
  before a lease holder exists.

"Shown" below means that a test or probe ran. "By reading" means that it did not.

## Default path

Three daemons without the new keys; compared were all files with mode and size,
the logs and the admin replies (71 lines), 15 times each for main and hc5.

- Main differs from itself in the size of the audit files (584 to 586 bytes), in
  who dials whom first, and in one "fault ended" line of that start race.
- hc5 shows the same two outcomes of the race. Without these lines and sizes all
  pictures of main and hc5 are identical byte for byte.
- No new file, key, log line or reply. The metric `homelabfs_journals_left`
  has no sample unless a catch-up round runs (`TestJournalsLeft`).
- `ErrNoRoom` can only arise on a source on which `ReserveRelease` was called.
  Only retention calls it (by reading).

## Question 1: no limit of 64 restarts

**Incomplete knowledge: no.** Shown for 200, 1000 and 4000 earlier journals. One
journal that cannot be read keeps its name in the report and stops every trim
("retention needs every earlier journal"). A round refuses before it exists, so a
holder is never counted from half a scan.

Cost, on an in-memory disk with one frame per journal, the race run beside it:

| Earlier journals | Open all | Relaunch | One trim pass | One `Reserve()` | Idle `Flush` |
|---|---|---|---|---|---|
| 200 | 25 to 35 ms | 75 ms | 0.15 to 0.21 s | 0.2 ms | 41 to 110 ms |
| 1000 | 0.22 s | 0.15 s | 0.66 s | 1.6 ms | 0.59 s |
| 4000 | 4 to 6 s | 0.6 to 1.0 s | 3.3 to 5.8 s | 6 to 7 ms | **26 to 36 s** |

- Memory was at most about 5 MiB at 4000. Real journals are larger and a real
  disk is slower, so the times are lower bounds.
- 200 and 1000 converged. At 4000 my test network ended its sessions first, so I
  claim nothing about convergence there.
- A trim pass costs all frames per target, and a round has one target per
  journal. At 4000 that is 4005 passes, or about 4 to 6 hours (calculated).

**End of an epoch.** No loss. `StreamsLeft` counts down, and at 0 the receiver
writes no checkpoint for a further stream and says so. But the 4097th stream
also ends the session, again and again: finding H2.

## Question 2: a discharged release is used first

No frame that is still needed can go. By reading and by the mutants:

- The release is reused only under the **same** closure checkpoint, only for a
  prefix **shorter** than the one granted now, and only when it is discharged.
  Every floor (replica, snapshot, checkpoint, recovery) was computed now for the
  longer prefix, so it holds for the shorter one.
- The trim then goes to the end of the release, never to the longer prefix.
- A release of another checkpoint is ignored.

## Question 3: REQUESTED reserves its whole set

- **Twice:** no. A repeated REQUESTED is refused more strictly, then counted once.
- **Crash:** the sets are found again from the stream, also after a trim.
- **Abort:** without a CUT everything is given back. With one, room for one
  release stays until the DISCARD, because that set still has pins.
- **Starve:** a set holds back up to 260 frames and about 7.3 MB. Ordinary writes
  are refused earlier by that much, by name. A second set still fits in a stream
  of 200 frames per instance, a third is refused before anything is written (shown).
- **Authority change (low, by reading):** if the sequencer moves in the middle of
  a set, its end is written into another node's stream. The old stream keeps the
  room until its lifetime ends. `Reserve().Sets` shows it. A restart frees it.
- **Sets of an earlier lifetime:** their end goes into the present stream and
  needs free room. If refused, the book ends with `ErrRefused` as before hc5: the
  pins stay, nothing is lost, and the end can be written after a trim.

## Question 4: stops

Every stop that I provoked has a name: `Full`, `NoCheckpoints`,
`TooManyJournals`, `StreamsLeft`, a refused set, an unreadable journal. They end
with a trim, a DISCARD or a new lifetime. Three do not end or have no good name:

- a torn earlier journal stops all trims and has no way out yet (already
  documented as "Not done" 12);
- the end of an epoch as lost sessions (H2);
- the checkpoint budget: see "The three tests".

## Question 5: crash at every step

- **Start of a new journal:** a power loss at each of 40 disk steps. In all 40 the
  next start knew every journal, no confirmed frame was gone, and trims went on.
- **The new trim:** `TestTrimOfShorterReleaseSurvivesFaults` covers a fault and a
  crash at each step. I read it, agree with what it checks, and it passed with
  `-race`.

## Findings

### H1 (high, no loss): `Flush` is quadratic and holds the lock of the own stream

`internal/replication/receiver/own.go`, `Flush` calls `Own.Reserve()` once per
foreign stream, inside the loop. hc5 makes `Reserve()` 3 to 4 times dearer:

| Streams | main | hc5 |
|---|---|---|
| 64 | 12 µs | 47 µs |
| 200 | 38 µs | 162 µs |
| 1000 | 197 µs | 841 µs |
| 4000 | 847 µs | 2573 µs |

An idle `Flush` at 4000 copies holds the lock for 26 to 36 s, and it is due every
second. Role writes then get almost no turn. With one `Reserve()` per `Flush`,
read again only after a write, the same `Flush` took 33 ms. The first one, which
writes 4000 checkpoints, still took about 20 s.

### H2 (high, no loss): the 4097th stream ends the session, for good

More than 4096 streams from one lifetime are an error in
`internal/normalnode/progress.go`, and the carrier closes the session. The next
session starts from nothing and ends at the same place. So at the end of an epoch
the two nodes lose replication, not only trims. Main has this at 1024 already, so
hc5 is better. But the alert, the metric text and the table in
Checkpoints-W3-cleanup speak only of "no checkpoint, no trim". Only
Checkpoints-W3-daemon-wiring, "Limits" 11, names it. Wanted: refuse the stream
and keep the session, or say it in all three places.

### H3 (medium, no loss): a push can overflow the inbox of its receiver

A new session pushes one PROGRESS per stream, now up to 4096. The inbox takes
1024, and a full one closes the session. Shown: with the receiving worker held for
600 ms, 1000 streams survive and 4090 do not. An idle worker survives 4090. H1 is
what can hold a worker that long (the combination is by reading). Before hc5 the
push could not be larger than 1024.

### H4 (low): room of a set after an authority change

See question 3.

### Older, not from hc5

- **F7** of the second gb5 review is still open: `mkdirAll` in
  `internal/replication/receiver/paths.go` syncs the parent only when it created
  the directory itself.
- **A quiet session ends.** Nothing sends a ping, so a live connection without a
  frame ends after `Timeout` (30 s in replication-serve) and takes the session
  along. The daemon dials again after 1 s (by reading) and pushes everything
  again. This makes H2 and H3 frequent instead of rare.

## Mutants

29 mutants, 26 killed. Three survived:

| Mutant | Judgement |
|---|---|
| `usable` does not compare the release with the files | Second line of defence against a release that does not fit its own stream. A test is missing. |
| `usable` accepts a release below the anchor | Not shown to be harmful here. It could stop progress, not lose data. A test is missing. |
| a set record larger than its bound still counts as reserved | The bounds are the largest encodings, so valid records cannot reach it. A test of the bounds against the codec would close it. |

## The three tests that time out

- `TestTrimFailedStepEachKind`: I only saw it as slow. With raised limits it passed
  under load, in 1432 s.
- `TestAnchorsCompactedUnderOwnLock`, `TestTrimEachKind`: **load starts it, but
  then it is a real wait that nothing ends.** With 240 s instead of 20 s they still
  fail under the same load.

There are two causes, both in the test world:

1. **The session is gone.** Under load a live connection is silent for longer than
   the test's `Timeout` of 10 s, ends, and takes the session along. The test
   never dials again. At the end there were 0 READY sessions. The daemon does
   dial again.
2. **The checkpoint budget is used up.** With a redial added,
   `TestAnchorsCompactedUnderOwnLock` still stopped: the copies were complete to
   406 and `Blocked`, with checkpoints at 217 to 332. Slow delivery splits what is
   one checkpoint without load into many. The limits allow 16 per instance, and a
   node that writes nothing else never begins a new instance. This is limit 1 of
   Checkpoints-W3-daemon-wiring (task sc5). In the daemon the next release frees
   it, because a checkpoint that a trim waits for is not held to the budget. The
   test waits for convergence without a release.

Neither loses data, and neither comes from hc5. The tests should dial again as the
daemon does, and should wait for a trim instead of for convergence. The third test
uses the same world, so the same can happen to it; its passing run had half the
load of the others (6 busy processes, not 12).

## Race runs

`-race`, one package after another, on 30108572, which contains main e840dd35:

- ok: `journal/segment`, `retention`, `snapshot`, `snapshot/barrier`,
  `snapshot/book`, `snapshot/restore`, `metrics`, `replication/receiver`,
  `daemoncli`.
- `normalnode`: no race. One failure, `TestAnchorsCompactedUnderOwnLock`, cause 1
  or 2 above; my probes ran beside it. Without `-race` it passed 5 of 5.

Main has moved to bc809382 since. hc5 merges with it without a conflict. On that
merge all of these packages passed with `-race`, `normalnode` and the three tests
above included, and also all of `replication/...`. I did not test a later main.

## Before a lease holder exists

1. H1: one `Reserve()` per `Flush`, and a bound on how long a `Flush` holds the lock.
2. H2: the session survives the 4097th stream, or metric, alert and table say it.
3. H3: the push is paced to the inbox.
4. A trim round that does not read every journal again for each target.
5. F7.
6. A way out of a torn earlier journal.
7. The budget of a node that writes nothing else (sc5).
8. H4, and tests for the three mutants that survived.

## Reproduce

The probes are in `docs/reviews/hc5/` as text. Copy each without `.txt` to the
package named here, on 30108572.

| Finding | Package | Command |
|---|---|---|
| H1, table | `internal/normalnode` | `ZZ_N=4000 go test -run 'TestZZScale$' -v ./internal/normalnode` |
| H1, `Reserve` | `internal/journal/segment` | `go test -run NONE -bench ZZReserve ./internal/journal/segment` |
| H2 | `internal/normalnode` | `ZZ_N=4097 go test -run 'TestZZPushBurst$' -v ./internal/normalnode` |
| H3 | `internal/normalnode` | the same with `ZZ_N=4090 ZZ_BUSY=600ms` |
| Question 5 | `internal/normalnode` | `go test -run 'TestZZStartCrash$' -v ./internal/normalnode` |
| Timeouts | `internal/normalnode` | build with `go test -race -c`, then `python3 load.py 12 3 . <binary> -test.run 'TestAnchorsCompactedUnderOwnLock'` |

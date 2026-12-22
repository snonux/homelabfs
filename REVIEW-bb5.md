# Review round 1 for bb5 and the 9b5 note fixes

> **What:** independent durability and exclusivity review of bb5 and
> `dbcbbe55`, head `6dca320f`, merge base `afbd2fd5`. **When:** before merging
> bb5. **Sections:** Checks run; Blocking; Non-blocking;
> Answers; Verdict; Reproduction of B1.
> Drop this file at merge.

No code was changed and no lab host was contacted. The worker left no report,
so the commit messages were read as claims.

## Checks run

| Check | Result |
|---|---|
| Build and vet, linux and freebsd/amd64 | clean |
| `golangci-lint` | 10 findings, none in a file this branch changes |
| README size, doc size with `--base`, index, live links, `tools/docs` tests | pass |
| `-race` of the changed packages and all other importers | all 85 pass or have no tests; no race reported |
| `-race` of `internal/controlledruntime` | its 180 tests ran in two halves, both pass; skipped tests were not counted |
| `TestNFSServeConnectionLimit`, `-race`, 66 runs here and 66 on `afbd2fd5`, on a loaded machine | 0 failures on both; the worker's failure was not reproduced |
| Own fault test, three nodes, real books, streams and barrier machines | finds B1 |
| 50 mutants of the guards | survivors in N4; one (`Service.Pins` never fails) did not build and says nothing |
| `crap-check.sh` | not installed, not run |

## BLOCKING

**B1. Two sequencers can end one set differently, and then no service opens.**
Reproduced with three real daemons, and with real books, streams and machines
in a simulator. Each pair keeps a node of the pair before it, and only one
node is missing at a time.

1. A is node 0, B is node 1. All hold-acks are in. B records the permit, but A
   does not get the answer, and B goes away.
2. The next pair is A = 0, B = 2. Neither has the permit, so `Machine.end`
   (`internal/snapshot/barrier/machine.go`) writes and reports `ABORTED`. The
   record is not sent to B first; B gets it only at the next exchange.
3. Node 0 goes away and node 1 returns. The next pair is A = 2, B = 1. Node 2
   fetches the permit and reports the same set `RELEASED`.
4. Node 0 returns as B of node 2. The exchange brings both ends together:
   `replay: a set ended both RELEASED and ABORTED`. No service opens, and
   admission stays closed (hold `install`) for every pair with node 0.

The operator sees an aborted set become a captured one. If its snapshots were
destroyed after the abort, the set is reported as captured without them.
The fault test hit this in 14 of 4,365 random runs, 11 of them with admission
closed for good. In 3,260 runs without lost messages it never happened, so the
lost permit answer is the cause. The daemon has no checkpoint producer yet, so
no deployed node can reach it today.

Direction for a fix, not tested: get the abort decision durable on B before
writing or reporting it, as with `RELEASED`, and let the decision of the later
authority win over an older permit. Sending the finished `ABORTED` record
afterwards is not enough, because A can die between the two.

**B2. A slow book write delays a promise without limit, and can end promises on
that node.** `promise.Store.WhileOpen` holds the store lock while B writes the
permit: one write and one sync, plus a truncate and a sync after a failed
append. None has a time limit. `Store.Promise` waits for that lock without
looking at its context.

- Measured with a 3 s write: a promise with a 200 ms deadline returned after
  3 s with `UNKNOWN: promise store failed`.
- The expired context then counts as a failed store. The same promise without
  a deadline also failed, and `Closed` returned an error. Only a restart
  clears it.
- Worst case: as long as the disk hangs. A slow peer cannot cause it, because
  nothing under the lock waits for the network.

This fails closed, and `control_dir` holds both files, so a disk that hangs
completely would stop the promise anyway. The sticky failure after an expired
context is older than bb5. New is that a slow permit can trigger it. You asked
for any such delay to block. The daemon does not run the promise participant
yet. A fix could give the promise its context check before it marks the store
failed, and keep the permit's disk write out of the store lock.

## NON-BLOCKING

- **N1. A damaged book can open empty.** One flipped bit in the length of the
  first entry is taken for a torn tail: a book of 3 items opened with 0, no
  error, and the file was cut. The spec says that a damaged book refuses the
  start. The exchange restores the items while the other node has them. The
  rule is `damagedBeforeTail` in `barrier/log.go`, older than bb5.
- **N2. An interrupted exchange can need the lost node.** If A dies for good
  while it sends B two or more items after an install, every later pair
  without A reports missing records and admits nothing. The spec says so. The
  only way out is to turn the key off.
- **N3. Growth.** The book is never trimmed, each install fetches every item
  of B one at a time, and each start reads all own earlier streams. The spec
  names the first and the last, but not the cost of an install.
- **N4. Guards without a test.** These mutants survive:
  - `Records.send` ignores that B did not store a record. This one matters
    most: every effect relies on it.
  - `Book.check` accepts a second, different permit for a set.
  - `whileOpen` does not check that B still holds its roles.
  - `snapshotControl` does not compare the header with its session.
  - `HoldAck` accepts an ack after B was asked.
  - Replay accepts a `CUT` that does not follow its `REQUESTED`.
  - Replay accepts a `BackupRelease` that names another record than the end.
  - `Scan` also reads the current journal (probably equivalent at start).
- **N5. The key has no safe rolling start.** B without the key, or of an older
  version, closes the session on the first ask, so A admits nothing until B
  has it. The spec says that B needs the key, but not in which order to turn
  it on.
- **N6. Older binaries cannot read the stream.** Once a node has written a
  kind 24 to 26 frame, an older version rejects it. Going back to one is not
  possible for that node. Say so next to the key.

## Answers to the questions

1. **Unaware A.** It cannot end a set `RELEASED` without B's durable permit; I
   found no order that does. Two sequencers can still end one set differently:
   B1.
2. **`WhileOpen`.** B2.
3. **Book and stream.** Every cut of the file kept whole leading entries and
   opened. A lost or failed write is recovered from A's stream. An uncertain
   stream write stops all further records of that service. If both books are
   gone and the stream was trimmed below a set's `REQUESTED`, replay fails
   closed (by reading, not run). See N1 to N3.
4. **B away.** Admission is closed until B answers and opens when it does. With
   B replaced, the next install decides. Ordinary writes need B as well, so
   this is acceptable for an optional key, except for B1 and N2, where it stays
   closed for good. With the key off there is no gate, book or exchange
   (`TestSnapshotKeyAbsent`).
5. **Record union.** No existing golden test or vector file changed, and they
   pass. An older node rejects kind 24 ("normal version") and control kind 12
   ("normal control kind"). A key-off node decodes the frames, and its
   Authorizer denies kinds 12 and 13, which closes the session.
6. **9b5 notes.** N1, N4 and N5 are fixed. N2 has tests now: the mutants for
   the `Pins` marks are killed. So are the ones for the wiring of
   `Current`, `Conflict`, the admission after an install and `Pins` on A.

**q15.** No clash in kinds or meaning: q15 uses control kind 20, bb5 uses 12
and 13. Seven files conflict in the text, because both add lines at the same
places. Keeping both sides compiles, and the record, authz, admin and the
snapshot and placement tests of `normalnode` and `daemoncli` pass.

## Verdict

BLOCKED on B1 and B2.

## Reproduction of B1

Put this in `internal/daemoncli` and run `go test -run ProbeSplitDaemons -v`.
B's recorded permit reaches A as `BUSY`, which A treats like a lost answer. All
three daemons run throughout; the node outside the pair is not asked.

```go
package daemoncli

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The split over three real daemons: each pair keeps a node of the one before.
func TestProbeSplitDaemons(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	b := s.serves[1]
	b.node.Replication().AnswerSnapshots(func(ctx context.Context, ask record.SnapshotAsk, while func(func() error) error) (record.SnapshotAnswer, error) {
		a, err := b.snapshot.book.Answer(ctx, ask, while)
		if ask.Op == record.SnapshotPermit { // recorded, but A does not get the OK
			t.Logf("B permits: state %d %v", a.State, err)
			a.State = record.SnapshotBusy
		}
		return a, err
	})
	for _, e := range s.allow.Entries {
		if _, err := s.ack(set, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]int{{0, 2}, {2, 1}} {
		s.restarted(pair[0], pair[1], withFixedCapture)
		r, err := s.status(pair[0], set)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("A=%d B=%d reports %s", pair[0], pair[1], r.Status.Phase)
	}
	s.stop()
	opts := defaultServeOptions
	opts.tick, opts.capture = opts.tick/20, withFixedCapture
	for _, c := range s.configs {
		if err := os.Remove(c.AllOriginAuthority); err != nil {
			t.Fatal(err)
		}
	}
	s.start(opts)
	s.auth = s.install(2, 0)
	time.Sleep(4 * time.Second)
	v, _ := s.serves[2].snapshot.current()
	t.Logf("A=2 B=0: service %v, holds %v", v != nil, s.serves[2].node.Replication().SnapshotHolds())
	for _, l := range strings.Split(s.logs[2].String(), "\n") {
		if strings.Contains(l, "ended both") {
			t.Log(l)
		}
	}
	if v == nil {
		t.Error("no service")
	}
}
```

# Review round 2 for bb5

> **What:** independent durability review of the fixes `b1c6cea` and
> `766686e` on `bb5-fix` (head `0aab09b`). **When:** before merging bb5.
> **Sections:** Result; Checks run; Blocking; Non-blocking; Answers; Clashes;
> Verdict; Reproduction. Drop this file at merge.

No code was changed and no lab host was contacted. The author's report was
read as claims.

## Result

Round 1's B1 and B2 are fixed. I found no order in which one set is reported
both `RELEASED` and `ABORTED`. But in two other orders a set ends once, and
later no pair opens a service again: B3 and B4. Both fail closed. Both need
only single faults, and no disk is lost.

## Checks run

| Check | Result |
|---|---|
| Round 1's B1 steps on three real daemons, then five more pairs with rising epochs | every pair reports `ABORTED` and opens a service |
| B2 with B's real book on a hung disk and a real promise store, 5 runs, `-race` | a promise with a 200 ms deadline is accepted in about 0.5 ms; the store stays usable |
| The book of B hangs while B becomes A, three real daemons, 1 run | the installs return in 4 ms; no READY in 5 s; READY 5 ms after the disk goes on (N1) |
| Own fault orders on real books and machines | find B3 and B4 |
| B4 on three real daemons, with the uncertain write simulated | same failure; all three pairs tried have no service |
| `-race` tests of `snapshot/...`, `journal/record`, `recovery/promise`, `normalnode`, `daemoncli` | pass |
| `go build` and `go vet` of `./...` for freebsd | clean |
| `golangci-lint` of `snapshot/...`, `normalnode`, `recovery/promise`, `journal/record` | 0 issues |
| Merge with `origin/main` at `67795a07`, and at `47494423` | no text conflict |
| Merge of the first of these with q15 (`a453d917`) | five files conflict, see Clashes; `go vet ./internal/...` clean; tests of `record`, `authz`, `normalnode`, `daemoncli`, `barrier`, `placement/...` pass |
| Merge with ab5 (`38472c8d`) | nine files conflict; not resolved or built |

**Not run:** mutants, `crap-check.sh`, the doc checks, the `controlledruntime`
and simulation suites, lint of `daemoncli`, tests on the merge with the newer
`main`. A real disk error was never injected under a daemon. The new orders
were not run on the old code.

## BLOCKING

**B3. bb5, `internal/snapshot/barrier/replay.go:36` (`rank`) and
`internal/snapshot/barrier/machine.go:224` (`end`): a set requested at two
sequencers can be decided along one request and replayed along the other.
Then no pair opens a service.**

One node is away at a time, and there is no uncertain write:

1. Node 2 is A and requests the set. The record reaches nobody.
2. The next pair is A = 0, B = 1. The set is requested again. Node 0 dies right
   after its `CUT`, before B has it.
3. The next pair is A = 2, B = 1. Node 2 picks its own first request, decides
   along it and reports `ABORTED`.
4. Node 0 returns. Its chain has a `CUT` and ranks 3; the chain with the end
   ranks 2. So the `CUT` chain wins, but the recorded decision names the other
   chain, and `Open` fails for good:
   `the decision for set …: kind 24 chain: unknown set or changed request values`.

*How to see it:* `TestProbeTwoChains` below. All 6 ordered pairs fail, twice
round. Admission stays closed. By reading, the old code would have written a
second `ABORTED` along the `CUT` chain and opened, so this looks like a
regression of the fix.

*Direction, not tested:* a chain that a decision or a terminal record names
must win before the rank counts. Or the sequencer decides the same outcome
again, in its own epoch, along the winning chain.

**B4. bb5, `internal/snapshot/book/records.go:97` and `book.go:125` (`Scan`):
a `REQUESTED` whose write was uncertain but is durable stays unknown until the
process restarts. The set can be requested and released meanwhile, and after
the restart no pair opens a service.**

1. The write of `REQUESTED` ends uncertain, and the frame is in A's stream.
   The book does not get it, and admission closes. This is right.
2. The same process is installed again in a later epoch. Its stream is new, so
   it can write again. `Scan` runs only at process start and skips the current
   journal, so the set is `unknown-set`.
3. The operator requests the set again. It is accepted and reported
   `RELEASED`.
4. After an ordinary restart `Scan` finds both. Two requests of one creator
   are refused (`replay.go:153`): `replay: second REQUESTED for set …`.

*How to see it:* `TestProbeUncertainRequest` below. All 6 pairs fail, twice
round. `04-how-a-set-ends.md` says at lines 108-110 that the next install reads
the stream; it does not. By reading, the rule for one creator is older than
the fix; round 1 did not find this.

*Direction, not tested:* each install scans this process's own earlier streams
before it opens, or the book keeps the uncertain frame and settles it at the
next install. Also check the other record kinds: a lost `CUT` or terminal
record takes the same path.

## NON-BLOCKING

- **N1. A hung book stops B's whole carrier.** `Book.Answer` runs on the one
  worker that handles all of B's inbound messages. While the write hangs, a
  new authority installs, but B does not become READY; by reading, data and
  votes wait too. The spec speaks only of promises. Say this, or move the
  book's write off the worker. Safe, but it delays a takeover.
- **N2. A promise's wait for another promise's write has no limit.**
  `Store.Promise` looks at its context only after it has the lock. The author's
  report says so. The spec should say that the error too comes only when that
  write ends.
- **N3. A damaged last entry can be a confirmed decision.** An entry whose
  checksum fails at the end of the file is dropped as torn. A torn write was
  never confirmed, so that case is safe. But B's last entry stays the decision
  until the next exchange, and `Decide` does not raise the expected count. Bit
  damage there plus loss of A could end a reported `RELEASED` as `ABORTED`,
  without an error. This takes two faults, one of them missed by ZFS. The
  spec's "It was never confirmed" is too strong. By reading.
- **N4. Epochs are compared without the recovery generation.** `Book.epoch`
  and the highest-epoch rule use the bare number. I did not settle whether
  recovery after a loss always raises it. If it can restart lower, B refuses
  the new sequencer until it restarts, and an old decision outranks a new one.
  State the rule or compare both.
- **N5. The promise store changes for everybody.** The context check and the
  uncancelled write apply with the snapshot key off too. Both look right; name
  them in the merge message.

## Answers to the questions

1. **One end only?** Yes, as far as I could find. A reports only after B and
   then A hold the decision. The next sequencer reads one of them first, and
   that read shuts out earlier epochs. Late, doubled and lost messages, a
   repeat of a known decision and an install in the same epoch all hold. This
   rests on reading, the author's fault test and my orders; it is no proof.
2. **Can a lost record flip the answer?** Not by a single fault that I found.
   See N3 for two. B3 and B4 stop the service instead.
3. **Lock order.** I found no cycle. The book's lock comes first, then the
   replication's or the stream's; nothing takes the book's lock while holding
   those. The promise check under it takes no lock.
4. **Slow or hung book.** No promise waits for it. `Install` returns, but READY
   waits (N1).
5. **Admission after an uncertain write.** It stays closed until the next
   install. I found no wrong opening. It can stay closed for good through B4.
6. **Key off.** No gate, book or exchange (`TestSnapshotKeyAbsent` passes),
   apart from N5.

## Clashes

**q15.** No kinds clash. Text conflicts, each solved by keeping both sides:
`docs/spec/Transport.md`, `record/normal_types.go`,
`normalnode/carrier_recv.go`, `authz/authz.go`, `authz/rules.go`. In meaning:
both use B's one carrier worker, so a slow book delays the placement ack. By
reading, two such waits over 30 s before the first ack stop q15's reporter for
an hour.

**ab5.** It must be reworked on top of this fix, not only merged:

- It uses `WhileOpen` and `Permit`, and both are gone.
- Its kind 26 permits have no epoch and no decision. They need the same scheme,
  or they keep round 1's B1 for releases.
- It must handle `ErrUncertain`. An uncertain kind 26 write follows B4's path.
- Its operation and item numbers do not clash.

## Verdict

BLOCKED on B3 and B4.

## Reproduction

Put this in `internal/snapshot/book` and run `go test -run TestProbe -v`.

```go
package book

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// everyPair installs every ordered pair twice and counts the last failures.
func (w *endsWorld) everyPair() (bad int) {
	for range 2 {
		bad = 0
		for _, p := range [][2]int{{0, 1}, {1, 2}, {2, 0}, {1, 0}, {2, 1}, {0, 2}} {
			err := w.install(p[0], p[1], false).open()
			w.t.Logf("pair A=%d B=%d: %v", p[0], p[1], err)
			if err != nil {
				bad++
			}
		}
	}
	return bad
}

// B3
func TestProbeTwoChains(t *testing.T) {
	w := newEndsWorld(t)
	lone := w.install(2, 0, false)
	w.must(lone.open())
	w.must(lone.request(set)) // reaches nobody

	next := w.install(0, 1, false) // node 2 is away
	w.crash = func(p barrier.Point) bool { return p == barrier.PointCut }
	w.must(next.open())
	w.must(next.request(set))
	if _, err := next.m.Advance(t.Context()); !errors.Is(err, barrier.ErrCrash) {
		t.Fatalf("advance: %v", err)
	}
	w.crash = nil
	w.nodes[0].crash()
	w.installed[0] = installed{}

	third := w.install(2, 1, false) // node 0 is away
	w.must(third.open())
	st, err := third.m.Status(set)
	t.Logf("A=2 B=1 reports %s %v", st.Phase, err)
	if bad := w.everyPair(); bad > 0 {
		t.Errorf("%d of 6 pairs open no service", bad)
	}
}

// B4
func TestProbeUncertainRequest(t *testing.T) {
	w := newEndsWorld(t)
	first := w.install(0, 1, false)
	w.must(first.open())
	w.place = func() (bool, bool) { return true, false } // durable, but reported uncertain
	t.Logf("first request: %v", first.request(set))
	w.place = nil

	next := w.install(0, 1, false) // same process, next epoch
	w.must(next.open())
	_, err := next.m.Status(set)
	t.Logf("the next install knows the set: %v", err)
	w.must(next.request(set))
	_, err = next.m.Advance(t.Context())
	w.must(err)
	for range 9 {
		w.must(next.ack(set))
	}
	st, _ := next.m.Status(set)
	t.Logf("the set is reported %s", st.Phase)

	w.nodes[0].crash() // an ordinary restart
	w.installed[0] = installed{}
	if bad := w.everyPair(); bad > 0 {
		t.Errorf("%d of 6 pairs open no service", bad)
	}
}
```

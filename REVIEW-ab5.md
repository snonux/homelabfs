# Review round 1 for ab5

> **What:** independent durability and security review of ab5's own commits
> `26b6d8d`, `a2b3c5d` and `99a34cc` on bb5 `6dca320`. Report only; drop at merge.
> **When:** before fixing, rebasing or merging ab5.
> **Sections:** Checks run, BLOCKING, NON-BLOCKING, Answers to the review
> questions, What bb5's fix changes, Reproduction, Verdict.

"Reproduced" means a probe in this review showed it. "By reading" means that I
followed the code and ran nothing for it.

## Checks run

| Check | Result |
|---|---|
| `go vet ./...` | clean |
| `GOOS=freebsd GOARCH=amd64 go vet ./internal/... ./cmd/...` | clean |
| `golangci-lint run` on snapshot, admin, journal/record, daemoncli | 0 issues |
| `go test -race` on snapshot, barrier, book, restore, journal/record, admin, normalnode, and daemoncli in two halves without my probes | pass |
| `go test -race ./internal/replication/simtest`, all tests, in parts | pass |
| README size; doc size with `--base 6dca320f`; `check_links.py --live` | OK |
| `tools/docs` unit tests; `doc_index.py check` | fail only because `REPORT-ab5.md` and this file are not in the index; both are dropped at merge |
| `crap-check.sh` | not run: not installed here |
| Two probes over three real daemons (code below) | both fail: B1 and B2 |
| Mutant: creator check in `applyRelease` removed | caught by `TestOpenRefusesReleaseOutOfOrder` |
| Mutant: last `Settle` in `commitRelease` removed | caught by `TestSnapshotBackupRelease` |
| Mutant: `Book.check` does not track recorded kind 26 | **survives** the book tests, see N4 |

The first simtest runs hit my own 9-minute limit, so I split the suite. No test
had failed.

## BLOCKING

### B1. A release reported as done is undone at the next sequencer

- **Task, place:** ab5, `internal/snapshot/barrier/release.go:303`
  (`_ = m.log.Settle(ctx)`), with `complete` at `release.go:333`.
- **Reproduced:** `TestProbeReportedReleaseIsUndone`.

| Pair | What happens |
|---|---|
| A=0, B=1 | DISCARD. Node 1 records the permit and its answer is lost: `release-pending`. |
| A=0, B=2 | The operator asks again. Node 2 permits the new payload (a new approval, so other bytes) and A writes kind 26. B then stops answering, so the last `Settle` fails. A drops that error and reports success, `pinned false`, no pins. |
| A=2, B=1 | Node 2 holds the second permit, node 1 the first, neither the record. Two open permits change nothing: `pinned true`, one pin. A new request gets `release-pending`. |

The last state stays until node 0 returns with its record, and for good if it
never does (by reading). Such a set also counts toward the limit of two pinned
sets (by reading).

This fails safe for data: pins are kept, not lost. It blocks because the
operator was told "released", and because the spec says the opposite: "A request
for what a record already did returns that record's result, on any later
sequencer" (`02-restore-plan-and-barrier.md:450`). The comment at line 303, "its
permit already decides a recovery", is false when another permit is open.

By reading, a reported REPLACE is undone the same way by an older, lost DISCARD
permit. The set then keeps its SNAPSHOT pins instead of its BACKUP pins.

**Direction, not tested.** Either should be enough for this sequence:

- Report success only once B holds the record; otherwise answer
  `release-pending`. Any later pair then finds the record, which settles the
  older permits.
- Give the release permit the epoch and authority, as `bb5-fix` does for the
  end of a set: the highest epoch counts, and `complete` decides again in its
  own epoch before it writes. This also removes the state with two open permits.

### B2. One uncertain write of kind 26 can close the volume's service for good

- **Task, place:** ab5, `internal/snapshot/barrier/release.go:395`: a second
  kind 26 with the same payload is refused when the same creator wrote it. But
  `complete` (`release.go:333`) can write exactly that one.
- **Reproduced:** `TestProbeUncertainReleaseWrite`. The write error is injected.

1. The write of kind 26 returns an error although the record is durable. The
   call answers `release-pending`, which is right.
2. The next install in the same process does not scan its own stream. It knows
   the permit but not the record, so it writes kind 26 again.
3. After a restart, the scan finds both records:
   `barrier: replay: second kind 26 of one mode for a set`. No service opens and
   admission stays closed.

By reading, `Join` copies both records to B, so later pairs with either node
fail as well, and I found nothing in the product that repairs it.

**Direction.** With the creator check removed, the probe passes. But
`TestOpenRefusesReleaseOutOfOrder` (`barrier/review_test.go`, modes `[1 1]`)
then fails, because it demands the refusal. So either change that test on
purpose, with the reason stated, or have an install scan its own stream after
an uncertain write, before `complete` runs. I prefer the scan: the draft of
round 2 on `bb5-fix` reports what looks like the same cause for `REQUESTED`
(its B4), so one fix could serve both.

## NON-BLOCKING

- **N1. A lost RETIRE permit is invisible to a pair without that B.** The spec
  says a survey "must count a permitted RETIRE as final" (line 455). A pair that
  lacks the old B cannot know the permit. A restore could start there, and a
  later pair would drop the BACKUP pins without a new survey. By reading. Today's
  daemon refuses every RETIRE, so nothing can hit it. Solve it before RETIRE
  gets its survey, and note it in the spec now.
- **N2. A lost DISCARD permit takes effect late.** In between, a pair without
  that B shows the set as pinned with no release open. The audit shows a
  rejected request and no `applied` event. The report admits the missing event;
  the misleading status deserves a sentence in the spec.
- **N3. No Recovery peer can reach the socket.** The socket is 0600 in a 0700
  directory of the daemon UID, and the policy never gives that UID Recovery. Only
  root could connect, and only if the daemon is not root and the policy lists
  UID 0. The report names the missing client (EW4); the socket's own mode
  blocks it as well.
- **N4. A guard in `book.go` has no test.** `Book.check` tracks recorded kind 26,
  so that B refuses a permit that contradicts a record. With that tracking
  removed, all book tests pass. Add a case.
- **N5. Large frames are read before the level check.** Up to 8 MiB per
  connection and 16 connections at once. Only the daemon UID and root can
  connect, so the exposure is small.
- **N6. Client.** `snapshot release --abort` on a set that ended `RELEASED`
  prints that state and exits 0. The client also does not check that the reply
  names the requested set.
- **N7. A clear refusal by B still blocks the set** for other releases until the
  next open, because `st.asked` stays. This fails closed; a sentence would do.
- **N8. Do not close ab5 as complete.** The task names `rollback-preview`, and it
  is not delivered. The report and the spec say so openly, and the operation
  stays denied and audited. Keep the task open for it or split it off.
- **N9. Tests after code.** The machine, book, admin and daemon tests of slice 1
  were written after the code. The report says so and gives three mutants. By
  the report, the codec, the client and the 10 s deadline were red first.

## Answers to the review questions

| Question | Answer |
|---|---|
| Can a pin be released, replaced or discarded without the exact permitted record durable on both nodes? | I found no way without the exact **permit** durable on both. B's permit and A's copy come before the record, and pins change only after it. The **record** itself may be on A alone when success is reported: B1. |
| A lost answer from B, then the next sequencer | One open permit is completed. Two leave the set pinned, even after a reported success: B1. |
| Repeated, late or conflicting release | A repeat with the record known returns its result, before the authority check. Other content gets `release-conflict`. A stale REPLACE or DISCARD permit is settled by any record. By reading, I found no order that records two conflicting releases. |
| Who may call it? | Only peers of the policy's Recovery level, never the daemon UID. Without a policy, nobody. |
| Can the approval be replayed or forged? | I found no way. The server makes the token from the peer it observed and a new nonce. It is bound to the exact request, mode, closure and set. A token sent by a client makes the request invalid. A resumed release reports the approval that was recorded first. |
| REPLACE's signer key and size bounds | The key must be 64 lowercase hex digits (32 bytes). It is checked in the config and again in `VerifySeal`, so `ed25519.Verify` cannot panic. Without it, REPLACE is refused. Manifest at most 4 MiB, inventory record 64 KiB, frame 8 MiB. |
| Without the holder key: denied and audited unchanged? | Yes: no hook is set and the old path runs. By reading; the existing tests for the absent key and hook pass. |
| Can the client say "released" when it is not? | It prints only what the daemon reports, after it checked the server's UID. The daemon can report a release that is later undone: B1. |

Existing tests that ab5 edited: new cases and a new "unknown operation" number
in `normal_snapshot_test.go`, and a helper in `book_test.go`. I saw no assertion
weakened.

## What bb5's fix changes for ab5

I read the code diff of `bb5-fix` (`b1c6cea`, `766686e`) for `barrier`, `book`,
the record types and `snapshot_partner.go`. That branch has its own review, whose
round 2 draft says BLOCKED so far, so it may still change.

- **Permits become decisions.** `Permit` and `Permitted` are replaced by `Decide`
  and `Decided`: epoch, authority and end, on B and then on A, highest epoch
  first. ab5's `PermitRelease`, `openReleases` and `complete` still follow the
  old model. If they move to the new one, B1's sequence should end correctly.
- **`while` is gone.** `Book.permitRelease` (`book.go:396`) takes it, but the
  fixed `Answer` no longer has one to pass. Until it moves to the new check under
  the book's lock, it also keeps bb5's old B2: a slow book write delays a promise.
- **`barrier.ErrUncertain`** now marks A's own failed write. ab5's
  `commitRelease` must handle it. By reading, it does not fix this review's B2:
  the next install in the same process still does not scan the stream.
- **Conflicts.** A trial merge conflicts in 9 files: two `docs/spec` parts
  (`Backup-policy/03-…`, `Normal-format/02-…`), `Configuration.md`,
  `normal_snapshot_types.go` and its test, `barrier/machine.go`,
  `barrier/records.go`, `book/book.go` and `book/records.go`.
- **Numbers.** Both branches change the `SnapshotAsk` operations and items. Check
  ab5's operation 4 and item 3 again after the rebase.

These parts of ab5 need a new review after the rebase.

## Reproduction

Save as `internal/daemoncli/ab5probe_test.go` on `99a34cc` and run
`go test -run TestProbe -v ./internal/daemoncli`. It is not committed as a test.

```go
package daemoncli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// abortedSet ends one set INCOMPLETE on A = 0.
func (s *snapshotCluster) abortedSet(set record.UUID) {
	s.t.Helper()
	s.hold(set, s.auth)
	if r, err := s.call(0, admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRelease, Set: set.String(), Abort: true}); err != nil {
		s.t.Fatalf("abort: %+v %v", r, err)
	}
}

// answers lets daemon m answer A's asks through busy: true turns the answer
// into BUSY, before (drop) or after the book handled it.
func (s *snapshotCluster) answers(m int, busy func(record.SnapshotAsk) (hide, drop bool)) {
	b := s.serves[m]
	b.node.Replication().AnswerSnapshots(func(ctx context.Context, ask record.SnapshotAsk, while func(func() error) error) (record.SnapshotAnswer, error) {
		hide, drop := busy(ask)
		if drop {
			return record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotBusy}, nil
		}
		a, err := b.snapshot.book.Answer(ctx, ask, while)
		if hide {
			a.State = record.SnapshotBusy
		}
		return a, err
	})
}

// A release that A reported as done is not done at the next sequencer.
func TestProbeReportedReleaseIsUndone(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.abortedSet(set)
	// A = 0, B = 1: B records the permit, A does not get the answer.
	s.answers(1, func(a record.SnapshotAsk) (bool, bool) { return a.Op == record.SnapshotPermitRelease, false })
	_, err := s.serves[0].snapshot.BackupRelease(t.Context(), s.discard(set, "INCOMPLETE"))
	t.Logf("A=0 B=1 first DISCARD: %v", err)
	// A = 0, B = 2: the operator asks again under the new authority.
	s.restarted(0, 2, withFixedCapture)
	permitted := false
	s.answers(2, func(a record.SnapshotAsk) (bool, bool) { // B goes away after the permit
		if a.Op == record.SnapshotPermitRelease {
			permitted = true
			return false, false
		}
		return false, permitted
	})
	in := s.discard(set, "INCOMPLETE")
	out, err := s.serves[0].snapshot.BackupRelease(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("A=0 B=2 reports success, pinned %v", out.Status.Pinned)
	s.wantPins(0, 0)
	// A = 2, B = 1.
	s.restarted(2, 1, withFixedCapture)
	r, err := s.status(2, set)
	if err != nil {
		t.Fatal(err)
	}
	pins, _ := s.serves[2].snapshot.Pins()
	_, again := s.serves[2].snapshot.BackupRelease(t.Context(), in)
	_, fresh := s.serves[2].snapshot.BackupRelease(t.Context(), s.discard(set, "INCOMPLETE"))
	t.Logf("A=2 B=1: pinned %v, %d pins, same request: %v, new request: %v", r.Status.Pinned, len(pins), again, fresh)
	if r.Status.Pinned {
		t.Error("the reported release is undone")
	}
}

type uncertainLink struct{ normalnode.SnapshotLink }

func (l uncertainLink) Place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	if _, err := l.SnapshotLink.Place(ctx, set, payload); err != nil {
		return nil, err
	}
	return nil, errors.New("sync reported an error after the frame was durable")
}

// A kind 26 whose write failed although it is durable is written again by the
// next service of the same process; then no later start opens a service.
func TestProbeUncertainReleaseWrite(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.abortedSet(set)
	a := s.serves[0].snapshot
	in, _ := a.repl.SnapshotInstalled()
	records, err := a.book.Join(t.Context(), uncertainLink{a.repl.SnapshotLink(in)})
	if err != nil {
		t.Fatal(err)
	}
	service, err := barrier.NewService(t.Context(), records, a.config(in, &barrier.MemPins{}), func(err error) { t.Log(err) })
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.BackupRelease(t.Context(), s.discard(set, "INCOMPLETE"))
	t.Logf("uncertain write: %v", err)
	service.Close()
	old, _ := a.current()
	next := s.auth
	next.ManifestVersion++
	if err := errors.Join(s.serves[1].node.Replication().Install(next), a.repl.Install(next)); err != nil {
		t.Fatal(err)
	}
	s.await("the next service of this process", func() bool { v, _ := a.current(); return v != nil && v != old })
	r, err := s.status(0, set)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("next install, same process: pinned %v", r.Status.Pinned)
	s.stop()
	opts := defaultServeOptions
	opts.tick, opts.capture = opts.tick/20, withFixedCapture
	for _, c := range s.configs {
		if err := os.Remove(c.AllOriginAuthority); err != nil {
			t.Fatal(err)
		}
	}
	s.start(opts)
	s.auth = s.install(0, 1)
	time.Sleep(4 * time.Second)
	v, _ := s.serves[0].snapshot.current()
	t.Logf("after a restart: service %v, holds %v", v != nil, s.serves[0].node.Replication().SnapshotHolds())
	for _, l := range strings.Split(s.logs[0].String(), "\n") {
		if strings.Contains(l, "kind 26") {
			t.Log(l)
		}
	}
	if v == nil {
		t.Error("no service")
	}
}
```

Output, shortened:

```text
A=0 B=1 first DISCARD: release-pending: ... B did not permit the release
A=0 B=2 reports success, pinned false
A=2 B=1: pinned true, 1 pins, same request: authority-changed, new request: release-pending
--- FAIL: TestProbeReportedReleaseIsUndone
uncertain write: release-pending: ... a record may or may not be in A's stream
next install, same process: pinned false
after a restart: service false, holds [install]
"snapshot barrier: barrier: replay: second kind 26 of one mode for a set"
--- FAIL: TestProbeUncertainReleaseWrite
```

## Verdict

```text
Review round 1 for ab5
Checks run: see the table; all pass except the two probes of this review.
  crap-check.sh not run (not installed). The docs index check fails only for
  the two report files.
BLOCKING:
  ab5, internal/snapshot/barrier/release.go:303: a release reported as done is
    undone at the next sequencer; TestProbeReportedReleaseIsUndone
  ab5, internal/snapshot/barrier/release.go:395: an uncertain but durable kind 26
    is written twice and no service opens again; TestProbeUncertainReleaseWrite
NON-BLOCKING: N1 to N9
Verdict: BLOCKED
```

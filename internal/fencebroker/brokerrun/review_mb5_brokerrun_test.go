package brokerrun_test

// Attacks of the independent review of broker-run (docs/reviews/REVIEW-mb5-broker-run.md). Each says what should be true.

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerrun"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/transport"
)

// reviewLimit is far more than any run with one operation needs: 15 minutes in rounds of 10 s.
const reviewLimit = 90

// reviewEnds runs with an approval reader of its own, and says whether the run ended by itself within reviewLimit sleeps.
func (b *bench) reviewEnds(approval func(string) ([]byte, error)) (err error, itself bool) { //nolint:revive // the test reads better so
	b.t.Helper()
	b.out.Reset()
	ctx, cancel := context.WithCancel(b.t.Context())
	defer cancel()
	from := b.sleeps
	b.onSleep = func(n int) {
		if n-from >= reviewLimit*20 { // a look in stop() sleeps for 1 s
			cancel()
		}
	}
	defer func() { b.onSleep = nil }()
	r := brokerrun.Run{Out: &b.out, Clock: b, Synchronized: func() error { return nil }, Plans: b.plans, Host: b.Host(), Inventory: b, Calls: b.calls, Unproven: b.unproven, Approval: approval,
		Kernel: func() (fencebroker.Kernel, error) { return b.Kernel, nil },
		Read:   func() (fencebroker.Reader, error) { return b.store(), nil },
		Open: func() (brokerend.Store, error) {
			b.opens++
			b.held = true
			return held{b.store(), b}, nil
		},
		Key: func() (ed25519.PrivateKey, error) { return b.Key, nil }}
	err = r.Do(ctx)
	return err, ctx.Err() == nil
}

func (b *bench) reviewPapers(name string) ([]byte, error) {
	if raw := b.papers[name]; raw != nil {
		return raw, nil
	}
	return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
}

func (b *bench) reviewTail() string {
	all := strings.Split(strings.TrimSpace(b.out.String()), "\n")
	return strings.Join(all[max(0, len(all)-4):], "\n")
}

// A request was accepted and the run killed. The operator makes the plan of that run anew, so it has another digest. The broker refuses the request
// at each round, nobody calls EndExpired for it, as "the same request goes on with it", and the run holds the lock for good.
func TestReviewAPlanMadeAnewDoesNotHoldTheLockForGood(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.asks(b.request(0, b.approve(0, 1)))
	b.Store.CrashAfter(2)
	if err := b.interrupted(1); err == nil {
		t.Fatal("not killed")
	}
	b.Store.Restart()
	b.plans[0].PlanSHA256[0]++
	from := b.Now()
	err, itself := b.reviewEnds(b.reviewPapers)
	if !itself {
		t.Errorf("the run held the lock for %v and did not end: %v\n%s", b.Now().Sub(from), err, b.reviewTail())
	}
	open, _, err := fencebroker.OpenOperations(b.store(), b.Now())
	if err != nil || len(open) != 0 {
		t.Errorf("%d operations are open long after their 120 s, %v", len(open), err)
	}
	b.stops(0, 0, 0)
}

// The same with a store that takes no write any more, as a full pool: broker-end leaves such a guest alone and ends.
func TestReviewAStoreThatTakesNoWriteDoesNotHoldTheLockForGood(t *testing.T) {
	t.Parallel()
	for n := 1; n < 12; n++ {
		b := newBench(t)
		b.asks(b.request(0, b.approve(0, 1)))
		b.Store.CrashAfter(n)
		from := b.Now()
		if err, itself := b.reviewEnds(b.reviewPapers); !itself {
			t.Fatalf("%d writes: the run held the lock for %v and did not end: %v\n%s", n, b.Now().Sub(from), err, b.reviewTail())
		}
	}
}

// reviewCarry puts a request of another client (an older attempt, a controller on another node) into the folder, as the carrier does.
func (b *bench) reviewCarry(raw []byte, name string) {
	b.t.Helper()
	dir := b.t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		b.t.Fatal(err)
	}
	other, err := brokerfiles.NewClient(b.t.Context(), dir, transport.WallClock())
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := (waiter{other}).Submit(b.t.Context(), raw); !errors.Is(err, exclusion.ErrStillAsked) {
		b.t.Fatal(err)
	}
	all, err := filepath.Glob(filepath.Join(dir, "ask", "submit-*"))
	if err != nil || len(all) != 1 {
		b.t.Fatal(all, err)
	}
	file, err := os.ReadFile(all[0])
	if err != nil {
		b.t.Fatal(err)
	}
	was := filepath.Base(all[0])
	file = []byte(strings.Replace(string(file), was, name, 1))
	if err := os.WriteFile(filepath.Join(b.calls, "ask", name), file, 0o600); err != nil {
		b.t.Fatal(err)
	}
}

// Two requests lie there, each with its approval. The first stop is sent and its approval goes away before the proof, so its operation stays open.
// "a new request while an operation of any guest is open: that one is ended first": the second guest must not be stopped beside it.
func TestReviewNoSecondStopBesideAnOpenOperation(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.reviewCarry(b.request(0, b.approve(0, 1)), "submit-"+strings.Repeat("0", 32))
	b.reviewCarry(b.request(1, b.approve(1, 2)), "submit-"+strings.Repeat("1", 32))
	first := b.Guests[0].Target.Launch.Node
	_, _ = b.reviewEnds(func(name string) ([]byte, error) {
		if strings.HasSuffix(name, "-1") && b.Stops(first) > 0 {
			return nil, fs.ErrNotExist
		}
		return b.reviewPapers(name)
	})
	b.stops(1, 0, 0)
}

// Without -approvals an exit whose proof is missing stays, and this run cannot end it. A question about its guest then has no end to wait for.
func TestReviewAQuestionBehindAnExitWithoutApprovalsEnds(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.loses()
	b.lost = nil
	if _, err := b.node.RecordedStop(t.Context(), b.question(0)); !errors.Is(err, exclusion.ErrStillAsked) {
		t.Fatal(err)
	}
	if err, itself := b.reviewEnds(nil); !itself {
		t.Errorf("it waits for ever for what it cannot do: %v\n%s", err, b.reviewTail())
	}
}

// -end-unproven is the word that a recorded exit gets no documents. Of an operation without a recorded exit it says nothing, so it must be refused, or at
// least not count for an exit that arises in this very run.
func TestReviewGivingUpNeedsARecordedExit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	raw := b.request(0, b.approve(0, 1))
	b.asks(raw)
	b.Store.CrashAfter(2)
	if err := b.interrupted(1); err == nil {
		t.Fatal("not killed")
	}
	b.Store.Restart()
	open, _, err := fencebroker.OpenOperations(b.store(), b.Now())
	if err != nil || len(open) != 1 || open[0].Exit {
		t.Fatalf("%+v, %v", open, err)
	}
	b.unproven = hex.EncodeToString(open[0].Request[:8])
	first := b.Guests[0].Target.Launch.Node
	_, _ = b.reviewEnds(func(name string) ([]byte, error) {
		if b.Stops(first) > 0 {
			return nil, fs.ErrNotExist
		}
		return b.reviewPapers(name)
	})
	if step, err := fencebroker.StepOf(b.store(), open[0].Request); err != nil || step == fencebroker.StepUnknown {
		t.Errorf("the proof of an exit that nobody gave up is lost: %v, %v\n%s", step, err, b.reviewTail())
	}
}

// An ask is read while the carrier writes it, and is whole at the next look: it is answered, and nothing is left.
func TestReviewAHalfAskThatBecomesWhole(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	_, a := b.paper(0, 1, nil)
	raw := b.request(0, a)
	name := "submit-" + strings.Repeat("0", 32)
	b.reviewCarry(raw, name)
	second := "submit-" + strings.Repeat("1", 32)
	if err := os.WriteFile(filepath.Join(b.calls, "ask", second), []byte(`{"version":2,"na`), 0o600); err != nil {
		t.Fatal(err)
	}
	b.onSleep = func(n int) {
		if n == 2 {
			b.reviewCarry(raw, second)
			b.approve(0, 1)
		}
	}
	if err := b.run(); err != nil {
		t.Errorf("all is answered, and it says: %v\n%s", err, b.out.String())
	}
	b.stops(1, 0, 0)
}

// reviewMore is an inventory that finds one role more once the guest is down.
type reviewMore struct{ *bench }

func (m reviewMore) Roles(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, r codec.Request) (fencebroker.Found, error) {
	f, err := m.bench.Roles(ctx, a, t, r)
	if m.Stops(r.Target.Launch.Node) > 0 {
		f.Roles = append(f.Roles, fencebroker.Role{Kind: fencebroker.RoleMount, Subject: id(8, 8)})
	}
	return f, err
}

// What the broker refuses and Ready does not see: the inventory answers, with a role that the plan has not. Shown is what happens (a note, no attack that
// fails): the exit is no wait then, and its proof is given up 120 s later without -end-unproven.
func TestReviewAnInventoryWithMoreGivesTheProofUp(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	raw := b.request(0, b.approve(0, 1))
	b.asks(raw)
	r := brokerrun.Run{Out: &b.out, Clock: b, Synchronized: func() error { return nil }, Plans: b.plans, Host: b.Host(), Inventory: reviewMore{b}, Calls: b.calls, Approval: b.reviewPapers,
		Kernel: func() (fencebroker.Kernel, error) { return b.Kernel, nil }, Read: func() (fencebroker.Reader, error) { return b.store(), nil },
		Open: func() (brokerend.Store, error) { b.opens++; return held{b.store(), b}, nil }, Key: func() (ed25519.PrivateKey, error) { return b.Key, nil }}
	from := b.Now()
	err := r.Do(t.Context())
	t.Logf("after %v, %d locks: %v\n%s", b.Now().Sub(from), b.opens, err, b.reviewTail())
	if took := b.Now().Sub(from); took > fencebroker.TotalBudget+time.Minute {
		t.Errorf("it took %v", took)
	}
	if got, err := b.node.Submit(t.Context(), raw); err != nil || !got.Unknown {
		t.Errorf("%+v, %v", got, err)
	}
}

// Killed at every write, with a second run at once and a third request under the used approval: never a second operation, and each kill leaves the proof reachable.
func TestReviewASwappedApprovalOverKills(t *testing.T) {
	t.Parallel()
	for n := range 14 {
		b := newBench(t)
		raw := b.request(0, b.approve(0, 1))
		b.asks(raw)
		b.Store.CrashAfter(n)
		_ = b.interrupted(1)
		b.Store.Restart()
		was := b.Stops(b.Guests[0].Target.Launch.Node)
		accepted, err := fencebroker.Requests(b.store())
		if err != nil {
			t.Fatal(err)
		}
		// The file is another one now, for guest 1, under the same number: neither guest gets a stop by it, and none by the old request.
		file, a := b.paper(1, 1, nil)
		b.papers[reviewName(1)] = file
		b.reviewCarry(b.request(1, a), "submit-"+strings.Repeat("f", 32))
		_ = b.interrupted(400)
		if len(accepted) > 0 {
			b.stops(was, 0, 0)
		} else if got := b.Stops(b.Guests[0].Target.Launch.Node); got != 0 {
			t.Errorf("write %d: guest 0 got %d stops under an approval of guest 1", n, got)
		}
	}
}

func reviewName(n int) string { return fmt.Sprintf("%v-%d", record.UUID(id(5, 1)), n) }

// The second look. An older request of the same guest lies there without its answer: its operation ended UNKNOWN, and its run is not in the plans any more.
// The broker cannot say that again. But nothing of it is under way, so it is no reason to leave the guest alone: the new request, killed between the exit
// and its proof, goes on.
func TestReviewAnOldAskDoesNotHoldTheNewOneUp(t *testing.T) {
	t.Parallel()
	for _, killed := range []bool{false, true} {
		t.Run(fmt.Sprint("killed ", killed), func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			file, a := b.paper(0, 1, func(p *approvals.Approval) { p.Run = id(4, 9).String() })
			b.papers[reviewName(1)] = file
			req, err := codec.DecodeRequest(b.request(0, a), codec.Form1)
			if err != nil {
				t.Fatal(err)
			}
			req.Run = id(4, 9)
			old, err := codec.EncodeRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			now := b.plans
			b.plans = []fencebroker.Plan{b.plan(id(4, 9), id(5, 1))}
			b.Guests[0].Hangs = true
			name := "submit-" + strings.Repeat("0", 32)
			b.reviewCarry(old, name)
			b.refuses(b.run(), "UNKNOWN")
			ask, answer := filepath.Join(b.calls, "ask", name), filepath.Join(b.calls, "answer", name)
			if err := errors.Join(os.Rename(ask, ask+".away"), os.Remove(answer)); err != nil { // killed before the answer had its name
				t.Fatal(err)
			}
			b.Guests[0].Hangs = false
			b.plans = now
			raw := b.request(0, b.approve(0, 2))
			second := "submit-" + strings.Repeat("f", 32)
			b.reviewCarry(raw, second)
			if killed {
				for n := 1; ; n++ {
					if n > 20 {
						t.Fatal("no exit without its proof")
					}
					b.Store.CrashAfter(1 + n%2)
					_ = b.run()
					b.Store.Restart()
					if open, _, err := fencebroker.OpenOperations(b.store(), b.Now()); err == nil && len(open) == 1 && open[0].Exit && !open[0].Proof {
						break
					}
				}
			}
			if err := os.Rename(ask+".away", ask); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				err = b.run()
			}
			if _, bad := os.Stat(filepath.Join(b.calls, "answer", second)); bad != nil {
				t.Errorf("the new request has no answer after three runs: %v\n%s", err, b.out.String())
			}
		})
	}
}

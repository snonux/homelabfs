package brokerrun_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/transport"
)

func id(kind, n byte) record.UUID {
	return record.UUID{0: 0x42, 1: kind, 6: 0x40, 8: 0x80, 15: n}
}

// hasty ends each call of the node long before anybody carries anything: the ask stays.
type hasty struct{ transport.Clock }

func (h hasty) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 5*time.Millisecond)
}

// bench is a host with three guests, the store of its broker, the folder of the calls, and the node that asks.
type bench struct {
	*exclusiontest.Rig
	t        *testing.T
	calls    string
	node     exclusion.Broker
	papers   map[string][]byte // the folder of the approvals
	lost     error             // why the inventory does not answer
	plans    []fencebroker.Plan
	unproven string
	stopless bool // no folder of approvals
	synced   error
	out      bytes.Buffer
	opens    int // of the lock
	held     bool
	sleeps   int
	onSleep  func(n int)
	nonce    byte
}

// newBench has every guest running.
func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, Rig: exclusiontest.New(t, id(1, 1), id(2, 1), id(2, 2), id(2, 3)), calls: t.TempDir(), papers: map[string][]byte{}}
	b.Volume = id(3, 1)
	b.plans = []fencebroker.Plan{b.plan(id(4, 1), id(5, 1))}
	if err := os.Chmod(b.calls, 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := brokerfiles.NewClient(t.Context(), b.calls, hasty{transport.WallClock()})
	if err != nil {
		t.Fatal(err)
	}
	b.node = waiter{files}
	return b
}

// waiter gives each call of the node 5 ms to wait for its answer. On a loaded machine they can be over before the ask lies there; nothing was
// asked then, so it asks again with more time, as a node does.
type waiter struct{ exclusion.Broker }

func patient[T any](ctx context.Context, call func(context.Context) (T, error)) (T, error) {
	for limit := 5 * time.Millisecond; ; limit *= 2 {
		short, cancel := context.WithTimeout(ctx, limit)
		got, err := call(short)
		cancel()
		if ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exclusion.ErrStillAsked) {
			return got, err
		}
	}
}

func (w waiter) Submit(ctx context.Context, raw []byte) (exclusion.Result, error) {
	return patient(ctx, func(ctx context.Context) (exclusion.Result, error) { return w.Broker.Submit(ctx, raw) })
}

func (w waiter) RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error) {
	return patient(ctx, func(ctx context.Context) ([]byte, error) { return w.Broker.RecordedStop(ctx, q) })
}

func (b *bench) plan(run, attempt record.UUID) fencebroker.Plan {
	p := fencebroker.Plan{Run: run, Recovery: attempt, Form: codec.Form1, PlanSHA256: exclusiontest.PlanDigest}
	for _, g := range b.Guests {
		p.Targets = append(p.Targets, fencebroker.PlanTarget{VM: g.Target.VM, Collateral: []fencebroker.Role{{Kind: fencebroker.RoleReplica, Subject: b.Volume}}})
	}
	return p
}

// Now and Sleep are the clock of the broker.
func (b *bench) Now() time.Time { return b.Clock.Now() }
func (b *bench) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.Clock.Advance(d)
	if b.sleeps++; b.onSleep != nil {
		b.onSleep(b.sleeps)
	}
	if b.sleeps > 2000 {
		b.t.Fatal("this run does not end")
	}
	return ctx.Err()
}

// Roles and Present are the inventory.
func (b *bench) Roles(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, r codec.Request) (fencebroker.Found, error) {
	if b.lost != nil {
		return fencebroker.Found{}, b.lost
	}
	return b.Host().Roles(ctx, a, t, r)
}

func (b *bench) Present(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, run record.UUID) ([]codec.GuestViews, string, error) {
	if b.lost != nil {
		return nil, "", b.lost
	}
	return b.Host().Present(ctx, a, t, run)
}

type held struct {
	fencebroker.Store
	b *bench
}

func (h held) HasCopy() bool { return true }
func (h held) Close() error  { h.b.held = false; return nil }

func (b *bench) store() fencebroker.Store {
	s, err := fencebroker.WithCopy(b.Store, b.Copy)
	if err != nil {
		b.t.Fatal(err)
	}
	return s
}

func (b *bench) run() error { return b.runWith(b.t.Context()) }
func (b *bench) runWith(ctx context.Context) error {
	b.t.Helper()
	b.out.Reset()
	r := brokerrun.Run{Out: &b.out, Clock: b, Synchronized: func() error { return b.synced }, Plans: b.plans, Host: b.Host(), Inventory: b, Calls: b.calls, Unproven: b.unproven,
		Kernel: func() (fencebroker.Kernel, error) { return b.Kernel, nil },
		Read:   func() (fencebroker.Reader, error) { return b.store(), nil },
		Open: func() (brokerend.Store, error) {
			if b.held {
				return nil, errors.New("locked")
			}
			b.opens++
			b.held = true
			return held{b.store(), b}, nil
		},
		Key: func() (ed25519.PrivateKey, error) {
			if !b.held {
				b.t.Error("the key is read without the lock")
			}
			return b.Key, nil
		}}
	if !b.stopless {
		r.Approval = func(name string) ([]byte, error) {
			if raw := b.papers[name]; raw != nil {
				return raw, nil
			}
			return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
		}
	}
	err := r.Do(ctx)
	if b.held {
		b.t.Error("the lock is still held")
	}
	return err
}

// paper is the approval n of a stop of guest g, as change left it, and what a request names.
func (b *bench) paper(g, n int, change func(*approvals.Approval)) ([]byte, record.Artifact) {
	b.t.Helper()
	a := approvals.Approval{Version: 1, Attempt: id(5, 1).String(), Number: n, Run: id(4, 1).String(), PlanSHA256: hex.EncodeToString(exclusiontest.PlanDigest[:]), Target: approvals.TargetOf(b.Guests[g].Target)}
	if change != nil {
		change(&a)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		b.t.Fatal(err)
	}
	p, err := approvals.Read(raw, id(5, 1), n)
	if err != nil && change == nil {
		b.t.Fatal(err)
	}
	return raw, p.Authorization
}

// approve puts approval n of guest g on the host and gives what a request names.
func (b *bench) approve(g, n int) record.Artifact {
	b.t.Helper()
	raw, a := b.paper(g, n, nil)
	b.papers[approvals.FileName(id(5, 1), n)] = raw
	return a
}

// request is a stop of guest g under an authorization, with a new nonce.
func (b *bench) request(g int, a record.Artifact) []byte {
	b.t.Helper()
	b.nonce++
	old := record.Authority{Volume: b.Volume, Generation: id(6, 1), Configuration: id(6, 2), Epoch: 4, Owner: id(2, 1), Partner: id(2, 2), Members: []record.UUID{id(2, 1), id(2, 2), id(2, 3)},
		CoordinatorTerm: 7, OwnerIncarnation: id(6, 3), PartnerIncarnation: id(6, 4)}
	next := old
	next.Epoch, next.CoordinatorTerm = 5, 8
	raw, err := codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: id(4, 1), PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(b.Allowlist), Recovery: id(5, 1), Target: b.Guests[g].Target,
		Form1:              codec.Form1Binding{PlanSHA256: exclusiontest.PlanDigest, Predecessors: []record.Authority{old}, Successors: []record.Authority{next}},
		ServingGenerations: []record.UUID{id(6, 5)}, Nonce: record.Hash{9, b.nonce}, Authorization: a})
	if err != nil {
		b.t.Fatal(err)
	}
	return raw
}

func (b *bench) question(g int) codec.StopQuestion {
	b.nonce++
	return codec.StopQuestion{Run: id(4, 1), Attempt: id(5, 1), Promise: record.Hash{7}, Target: b.Guests[g].Target, Nonce: record.Hash{8, b.nonce}}
}

// asks has the node ask, and fails unless the ask lies there without an answer.
func (b *bench) asks(raw []byte) {
	b.t.Helper()
	if _, err := b.node.Submit(b.t.Context(), raw); !errors.Is(err, exclusion.ErrStillAsked) {
		b.t.Fatalf("the ask does not stay: %v", err)
	}
}

func (b *bench) stops(want ...int) {
	b.t.Helper()
	for g, n := range want {
		if got := b.Stops(b.Guests[g].Target.Launch.Node); got != n {
			b.t.Errorf("guest %d got %d stops, want %d", g, got, n)
		}
	}
}

// proven is that the node has the attestation of its request.
func (b *bench) proven(raw []byte) {
	b.t.Helper()
	r, err := b.node.Submit(b.t.Context(), raw)
	if err != nil || r.Unknown {
		b.t.Fatalf("%+v, %v\n%s", r, err, b.out.String())
	}
	a, err := codec.OpenAttestation(r.Attestation, b.Key.Public().(ed25519.PublicKey))
	if err != nil || !bytes.Equal(a.Body.Request, raw) {
		b.t.Fatal("this is no proof of the stop: ", err)
	}
}

func (b *bench) refuses(err error, say ...string) {
	b.t.Helper()
	for _, s := range say {
		if err == nil || !strings.Contains(err.Error()+b.out.String(), s) {
			b.t.Errorf("no %q in: %v\n%s", s, err, b.out.String())
		}
	}
}

// interrupted runs until the run has slept n times, and then the operator ends it.
func (b *bench) interrupted(n int) error {
	b.t.Helper()
	ctx, cancel := context.WithCancel(b.t.Context())
	defer cancel()
	from := b.sleeps
	b.onSleep = func(now int) {
		if now-from >= n {
			cancel()
		}
	}
	defer func() { b.onSleep = nil }()
	return b.runWith(ctx)
}

// One takeover as the broker sees it: a question without a recorded stop, a request that waits for its approval, the stop, the word about the guard and the
// recorded stop.
func TestTheAsksOfATakeover(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	if err := b.run(); err != nil || b.opens != 0 || b.out.String() != "nothing is open, and nothing is asked\n" {
		t.Fatalf("nothing to do: %v, %d locks\n%s", err, b.opens, b.out.String())
	}
	q := b.question(0)
	if _, err := b.node.RecordedStop(t.Context(), q); !errors.Is(err, exclusion.ErrStillAsked) {
		t.Fatal(err)
	}
	if err := b.run(); err != nil {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	if _, err := b.node.RecordedStop(t.Context(), q); !errors.Is(err, exclusion.ErrNotStopped) {
		t.Fatal(err)
	}
	_, a := b.paper(0, 1, nil)
	raw := b.request(0, a)
	b.asks(raw)
	b.stopless = true
	opens := b.opens
	b.refuses(b.run(), "no folder of approvals")
	b.stopless = false
	b.refuses(b.interrupted(3), "ended while it waited", "approval", "file does not exist")
	if b.stops(0, 0, 0); b.opens != opens {
		t.Errorf("the lock was taken for a wait")
	}
	b.approve(0, 1)
	if err := b.run(); err != nil {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	b.proven(raw)
	b.stops(1, 0, 0)
	if b.Guests[0].Running {
		t.Error("the guest runs")
	}
	r, _ := b.answered(raw)
	guard := make(chan error, 1)
	go func() { guard <- b.node.Current(t.Context(), b.Guests[0].Target.VM, b.Guests[0].Target.Launch, r) }()
	b.untilAsked("current-")
	if err := errors.Join(b.run(), <-guard); err != nil {
		t.Fatal(err)
	}
	q = b.question(0)
	if _, err := b.node.RecordedStop(t.Context(), q); !errors.Is(err, exclusion.ErrStillAsked) {
		t.Fatal(err)
	}
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if signed, err := b.node.RecordedStop(t.Context(), q); err != nil || len(signed) == 0 {
		t.Fatal(err)
	}
	b.stops(1, 0, 0)
}

// answered is the guard of the attestation that lies in the folder.
func (b *bench) answered(raw []byte) (codec.GuardBinding, []byte) {
	b.t.Helper()
	r, err := b.node.Submit(b.t.Context(), raw)
	if errors.Is(err, exclusion.ErrStillAsked) { // the answer went with the first reading of it: ask once more
		if err := b.run(); err != nil {
			b.t.Fatal(err)
		}
		r, err = b.node.Submit(b.t.Context(), raw)
	}
	if err != nil {
		b.t.Fatal(err)
	}
	a, err := codec.OpenAttestation(r.Attestation, b.Key.Public().(ed25519.PublicKey))
	if err != nil {
		b.t.Fatal(err)
	}
	return a.Body.Guard, r.Attestation
}

func (b *bench) untilAsked(kind string) {
	b.t.Helper()
	for range 2000 {
		if all, _ := filepath.Glob(filepath.Join(b.calls, "ask", kind+"*")); len(all) > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	b.t.Fatal("nobody asks")
}

// Every approval but the one that the request names, for exactly that stop, stops nothing, and the run waits without the lock.
func TestAnotherApprovalStopsNothing(t *testing.T) {
	t.Parallel()
	other := func(f func(*approvals.Approval)) func(b *bench) { // the request names this very file
		return func(b *bench) {
			raw, _ := b.paper(0, 1, f)
			b.papers[approvals.FileName(id(5, 1), 1)] = raw
		}
	}
	for name, c := range map[string]struct {
		put func(b *bench)
		say string
	}{
		"none":            {func(*bench) {}, "file does not exist"},
		"another guest":   {other(func(a *approvals.Approval) { a.Target.VM = id(9, 9).String() }), "it is for launch"},
		"another launch":  {other(func(a *approvals.Approval) { a.Target.Launch = id(9, 9).String() }), "it is for launch"},
		"another run":     {other(func(a *approvals.Approval) { a.Run = id(9, 9).String() }), "it is for run"},
		"another plan":    {other(func(a *approvals.Approval) { a.PlanSHA256 = strings.Repeat("ab", 32) }), "another plan"},
		"another attempt": {other(func(a *approvals.Approval) { a.Attempt = id(9, 9).String() }), "it is for attempt"},
		"another number":  {other(func(a *approvals.Approval) { a.Number = 2 }), "it says number 2"},
		"no JSON":         {func(b *bench) { b.papers[approvals.FileName(id(5, 1), 1)] = []byte("yes") }, "refused"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			c.put(b)
			names := func() record.Artifact { // what the node would name if it had this file
				raw := b.papers[approvals.FileName(id(5, 1), 1)]
				if p, err := approvals.Read(raw, id(5, 1), 1); err == nil {
					return p.Authorization
				}
				_, a := b.paper(0, 1, nil)
				return a
			}()
			b.asks(b.request(0, names))
			b.refuses(b.interrupted(2), c.say)
			if b.stops(0, 0, 0); b.opens != 0 {
				t.Error("the lock was taken")
			}
		})
	}
	// The file on the host is good, and the node had other bytes.
	b := newBench(t)
	b.approve(0, 1)
	_, a := b.paper(0, 1, nil)
	a.Length++
	b.asks(b.request(0, a))
	b.refuses(b.interrupted(2), "other bytes")
	b.stops(0, 0, 0)
}

// An approval that comes while the run waits lets it go on.
func TestAnApprovalThatComes(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	_, a := b.paper(0, 1, nil)
	raw := b.request(0, a)
	b.asks(raw)
	b.onSleep = func(n int) {
		if n == 3 {
			b.approve(0, 1)
		}
	}
	if err := b.run(); err != nil || strings.Count(b.out.String(), "waits, without the lock") != 1 {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	b.proven(raw)
	b.stops(1, 0, 0)
}

// A guest that does not follow ends UNKNOWN. Its approval is used up: a second request under it stops nothing, and one with a new approval does.
func TestAnApprovalCountsOnce(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.Guests[0].Hangs = true
	raw := b.request(0, b.approve(0, 1))
	b.asks(raw)
	b.refuses(b.run(), "UNKNOWN")
	if r, err := b.node.Submit(t.Context(), raw); err != nil || !r.Unknown {
		t.Fatalf("%+v, %v", r, err)
	}
	b.stops(1, 0, 0)
	b.Guests[0].Hangs = false
	b.asks(b.request(0, b.approve(0, 1)))
	b.refuses(b.interrupted(2), "one approval is for one stop")
	// Also not if the file with that number has other bytes now.
	file, _ := b.paper(0, 1, nil)
	file = append(file, '\n')
	p, err := approvals.Read(file, id(5, 1), 1)
	if err != nil {
		t.Fatal(err)
	}
	b.papers[approvals.FileName(id(5, 1), 1)] = file
	b.asks(b.request(0, p.Authorization))
	b.refuses(b.interrupted(2), "one approval is for one stop")
	b.stops(1, 0, 0)
	raw = b.request(0, b.approve(0, 2))
	b.asks(raw)
	if err := b.run(); err != nil {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	b.proven(raw)
}

// What the host says against a stop is an answer, before anything is recorded or sent.
func TestTheHostRefuses(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		host func(b *bench)
		say  string
	}{
		"an open guard at another guest": {func(b *bench) { b.Guests[2].Open = true }, "the launch guard of hfs-test2 is not closed"},
		"an end that nobody saw":         {func(b *bench) { b.Guests[0].Running, b.Guests[0].Unseen = false, true }, "nobody watches launch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			c.host(b)
			raw := b.request(0, b.approve(0, 1))
			b.asks(raw)
			b.refuses(b.run(), c.say)
			if _, err := b.node.Submit(t.Context(), raw); !errors.Is(err, exclusion.ErrRefused) {
				t.Error("the node was told ", err)
			}
			b.stops(0, 0, 0)
			if all, err := fencebroker.Requests(b.store()); err != nil || len(all) != 0 {
				t.Errorf("%d requests accepted, %v", len(all), err)
			}
		})
	}
	// An end that was seen is proven without a stop that does anything.
	b := newBench(t)
	b.Guests[0].Running = false
	raw := b.request(0, b.approve(0, 1))
	b.asks(raw)
	if err := b.run(); err != nil {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	b.proven(raw)
}

// Killed at any write, the next run goes on with the ask that is still there. The guest is never stopped more often than the policy allows, and the end is proven.
func TestAKillAtEachWrite(t *testing.T) {
	t.Parallel()
	for n := range 30 {
		b := newBench(t)
		raw := b.request(0, b.approve(0, 1))
		b.asks(raw)
		b.Store.CrashAfter(n)
		err := b.run() // it ends by itself over a broken store
		b.Store.Restart()
		if err == nil {
			if n < 8 {
				t.Errorf("only %d writes", n)
			}
			return
		}
		if err := b.run(); err != nil {
			t.Fatalf("write %d: %v\n%s", n, err, b.out.String())
		}
		b.proven(raw)
		if got := b.Stops(b.Guests[0].Target.Launch.Node); got < 1 || got > fencebroker.Attempts {
			t.Errorf("write %d: %d stops", n, got)
		}
	}
	t.Error("no run without a kill")
}

// loses has the inventory go after the stop, before the proof, and ends that run.
func (b *bench) loses() (raw []byte, operation string) {
	b.t.Helper()
	raw = b.request(0, b.approve(0, 1))
	b.asks(raw)
	b.Store.CrashAfter(b.untilObserved(raw))
	if err := b.interrupted(1); err == nil {
		b.t.Fatal("not killed")
	}
	b.Store.Restart()
	b.lost = errors.New("no inventory")
	open, _, err := fencebroker.OpenOperations(b.store(), b.Now())
	if err != nil || len(open) != 1 || !open[0].Exit || open[0].Proof {
		b.t.Fatalf("%+v, %v", open, err)
	}
	return raw, hex.EncodeToString(open[0].Request[:8])
}

// untilObserved is the number of writes up to the record of the exit, tried on another bench.
func (b *bench) untilObserved([]byte) int {
	b.t.Helper()
	for n := range 30 {
		x := newBench(b.t)
		raw := x.request(0, x.approve(0, 1))
		x.asks(raw)
		x.Store.CrashAfter(n)
		_ = x.interrupted(1)
		x.Store.Restart()
		if open, _, err := fencebroker.OpenOperations(x.store(), x.Now()); err == nil && len(open) == 1 && open[0].Exit && !open[0].Proof {
			return n
		}
	}
	b.t.Fatal("no exit is ever recorded")
	return 0
}

// The exit is recorded and the inventory is gone: the run waits as long as it takes, without the lock, and the proof is made when the inventory is back.
func TestARecordedExitWaitsForItsDocuments(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	raw, operation := b.loses()
	opens, from := b.opens, b.sleeps
	b.onSleep = func(n int) {
		if n-from < 200 && b.opens != opens {
			t.Error("the lock was taken while the inventory was away")
		}
		if n-from == 200 {
			b.lost = nil
		}
	}
	if err := b.run(); err != nil || !strings.Contains(b.out.String(), operation) {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	b.proven(raw)
	b.stops(1, 0, 0)
}

// Only if the operator names it, the exit whose inventory does not come back ends UNKNOWN, after its 120 s.
func TestTheOperatorGivesUpAnExit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	raw, operation := b.loses()
	b.unproven = "0123456789abcdef"
	b.refuses(b.run(), "no operation 0123456789abcdef is open whose exit is recorded")
	b.unproven = operation
	from := b.Now()
	b.refuses(b.run(), "UNKNOWN")
	if took := b.Now().Sub(from); took < fencebroker.TotalBudget || took > fencebroker.TotalBudget+time.Minute {
		t.Errorf("it took %v", took)
	}
	if r, err := b.node.Submit(t.Context(), raw); err != nil || !r.Unknown {
		t.Fatalf("%+v, %v", r, err)
	}
	b.stops(1, 0, 0)
}

// An operation of another guest that is open is ended first, and nothing is asked of that guest.
func TestAnotherOperationIsEndedFirst(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.asks(b.request(1, b.approve(1, 1)))
	b.Store.CrashAfter(1) // accepted, and no more
	if err := b.interrupted(1); err == nil {
		t.Fatal("not killed")
	}
	b.Store.Restart()
	raw := b.request(0, b.approve(0, 2))
	b.asks(raw)
	from := b.Now()
	if err := b.run(); err != nil {
		t.Fatalf("%v\n%s", err, b.out.String())
	}
	if took := b.Now().Sub(from); took < fencebroker.TotalBudget {
		t.Errorf("the other one had %v", took)
	}
	b.proven(raw)
	b.stops(1, 0, 0)
}

// What a person can still bring leaves the ask where it is, and a clock that nobody can trust refuses all.
func TestWhatIsLeft(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	raw := b.request(0, b.approve(0, 1))
	b.asks(raw)
	b.synced = errors.New("not synchronized")
	b.refuses(b.run(), "not synchronized")
	b.synced = nil
	plans := b.plans
	b.plans = []fencebroker.Plan{b.plan(id(4, 9), id(5, 9))}
	b.refuses(b.run(), "the plans file: ")
	b.plans = plans
	if b.stops(0, 0, 0); b.opens != 0 {
		t.Error("the lock was taken")
	}
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	b.proven(raw)
	// The same of a question whose inventory is away.
	q := b.question(0)
	if _, err := b.node.RecordedStop(t.Context(), q); !errors.Is(err, exclusion.ErrStillAsked) {
		t.Fatal(err)
	}
	b.lost = errors.New("no inventory")
	b.refuses(b.run(), "no inventory")
	b.lost = nil
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if signed, err := b.node.RecordedStop(t.Context(), q); err != nil || len(signed) == 0 {
		t.Fatal(err)
	}
}

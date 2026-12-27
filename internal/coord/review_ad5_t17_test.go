package coord

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// Attacks of the independent review of ad5, slice T17 (docs/reviews/REVIEW-ad5-t18.md, part T17). A test
// that names a finding holds what the code does today; its cure turns the test round.

// lateStore answers its first commit with "unknown" and carries it out only when asked.
type lateStore struct {
	backend
	late func() error
}

func (l *lateStore) commit(ctx context.Context, checks []condition, updates []update) (int64, error) {
	if l.late != nil {
		return l.backend.commit(ctx, checks, updates)
	}
	l.late = func() error { _, err := l.backend.commit(context.WithoutCancel(ctx), checks, updates); return err }
	return 0, fmt.Errorf("%w: no answer", ErrUnavailable)
}

// The transaction of a call that gave up commits at any later moment. It then finds what came
// between, and never puts the first authority over it.
func TestReviewAd5T17LateTransaction(t *testing.T) {
	p := policy(id(1))
	x := firstOf(p)
	takeover := func(t *testing.T, ctl *Client, activate bool) {
		s, err := ctl.GetPolicy(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		r, err := ctl.Reserve(t.Context(), reserveRequest(40, s.Revision, id(5)))
		if err != nil {
			t.Fatal(err)
		}
		if h := r.Attempt.Reserved[0].History; h.Epoch != 2 || h.CoordinatorTerm != 2 {
			t.Fatalf("reserved %+v", h)
		}
		if activate {
			if _, err := ctl.Activate(t.Context(), activateRequest(r)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, between := range map[string]func(*testing.T, *Client, *Client){
		"a reservation": func(t *testing.T, _, ctl *Client) { takeover(t, ctl, false) },
		"a takeover":    func(t *testing.T, _, ctl *Client) { takeover(t, ctl, true) },
		"the same call": func(t *testing.T, op, ctl *Client) {
			if _, err := RegisterFirst(t.Context(), op, ctl, p, x); err != nil {
				t.Fatal(err)
			}
		},
		"another policy": func(t *testing.T, op, _ *Client) {
			s, err := op.GetPolicy(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s.Policy.Registry.Revision++
			if _, err := op.PutPolicy(t.Context(), s.Revision, s.Policy); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, op, ctl := firstMemory(t)
			slow := *ctl.Client
			store := &lateStore{backend: ctl.store}
			slow.store = store
			if _, err := RegisterFirst(t.Context(), op.Client, &slow, p, x); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("a call without an answer: %v", err)
			}
			between(t, op.Client, ctl.Client)
			before, err := ctl.Observe(t.Context(), id(5))
			if err != nil {
				t.Fatal(err)
			}
			if err := store.late(); !errors.Is(err, ErrConflict) {
				t.Fatalf("the late transaction: %v", err)
			}
			after, err := ctl.Observe(t.Context(), id(5))
			if err != nil || (before.Grant == nil) != (after.Grant == nil) || after.Grant != nil && *before.Grant != *after.Grant {
				t.Fatalf("it changed %+v into %+v, %v", before, after, err)
			}
		})
	}
}

// It commits between the reads and the transaction of a Reserve that saw no grant: that attempt fails.
func TestReviewAd5T17LateTransactionInsideReserve(t *testing.T) {
	_, op, ctl := firstMemory(t)
	p := policy(id(1))
	slow := *ctl.Client
	store := &lateStore{backend: ctl.store}
	slow.store = store
	if _, err := RegisterFirst(t.Context(), op.Client, &slow, p, firstOf(p)); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	s, err := op.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	hook := ctl.store.(*memoryBackend)
	hook.beforeCommit = func() {
		hook.beforeCommit = nil
		if err := store.late(); err != nil {
			t.Error(err)
		}
	}
	if _, err := ctl.Reserve(t.Context(), reserveRequest(40, s.Revision, id(5))); !errors.Is(err, ErrConflict) {
		t.Fatalf("reserved without the grant that is there: %v", err)
	}
	if o, err := ctl.Observe(t.Context(), id(5)); err != nil || o.Activation == nil || o.Activation.Activation.Authority != hash(0xa1) {
		t.Fatalf("%+v, %v", o, err)
	}
}

// Finding 1. A volume with an activation had a reservation until now, which closes the per-volume
// Allocate. A registered first authority has none, so Allocate puts a grant of epoch 2 above an
// activated authority of epoch 1 without a transition. A node that starts then writes the floor
// 2 and closes the authority that etcd names, and there is no successor.
func TestReviewAd5T17AllocateOverTheFirstAuthority(t *testing.T) {
	_, op, ctl := firstMemory(t)
	p := policy(id(1))
	x := firstOf(p)
	o, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, x)
	if err != nil {
		t.Fatal(err)
	}
	a, err := ctl.Allocate(t.Context(), Request{Volume: id(5), Owner: id(3), Incarnation: id(9), PolicyRevision: o.Grant.Grant.PolicyRevision, ExpectedGrant: o.Grant.Revision})
	if err != nil {
		t.Fatalf("cured: Allocate refuses a volume with an activation: %v", err)
	}
	if a.Grant.History.Epoch != 2 {
		t.Fatalf("%+v", a)
	}
	now, err := ctl.Observe(t.Context(), id(5))
	if err != nil || now.Activation.Activation.Authority != x.Authority || now.Grant.Revision == now.Activation.Revision {
		t.Fatalf("%+v, %v", now, err)
	}
	if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, x); !errors.Is(err, ErrOtherAuthority) {
		t.Fatal(err)
	}
}

// Finding 3. The policy of a call that was cut before the authority admits one file for good. Another
// build of the same formation has a new configuration, and another volume is not in it.
func TestReviewAd5T17ThePolicyLeftAlone(t *testing.T) {
	m, op, ctl := firstMemory(t)
	p := policy(id(1))
	hook := ctl.store.(*memoryBackend)
	hook.beforeCommit = func() { m.SetQuorum(false) }
	if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); err == nil {
		t.Fatal("not cut")
	}
	hook.beforeCommit = nil
	m.SetQuorum(true)
	for name, change := range map[string]func(*Policy, *First){
		"built again": func(p *Policy, x *First) {
			p.Registry.Volumes[0].History.Configuration = id(77)
			x.Authority = hash(0xa2)
		},
		"another volume": func(p *Policy, x *First) { p.Registry.Volumes[0].ID, x.Volume = id(55), id(55) },
	} {
		q := policy(id(1))
		y := firstOf(q)
		change(&q, &y)
		y.History = q.Registry.Volumes[0].History
		if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, q, y); !errors.Is(err, ErrOtherPolicy) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); err != nil {
		t.Fatalf("the same file: %v", err)
	}
}

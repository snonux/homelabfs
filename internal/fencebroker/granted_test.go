package fencebroker

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func grantedLaunch(n byte) codec.NodeLaunch {
	return codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0xb0 + n), Launch: uid(0xc0 + n)}
}

// grantLost fails the next audit write once: a broker killed between a
// tombstone and its audit record.
type grantLost struct{ *MemStore }

func (g grantLost) Put(name string, data []byte) error {
	if len(name) > 6 && name[:6] == "audit/" {
		return errors.New("killed")
	}
	return g.MemStore.Put(name, data)
}

// stoppedRig has one completed stop of the first VM.
func stoppedRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.exec.exitAfter = 1
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); err != nil || res.Outcome != Completed {
		t.Fatalf("Submit: %+v %v", res, err)
	}
	return r
}

func (r *rig) grant(l codec.NodeLaunch) {
	r.t.Helper()
	if err := r.b.AuthorizeRecoveryLaunch(r.t.Context(), uid(0x10), l, recovery); err != nil {
		r.t.Fatal(err)
	}
}

// Review of lb5, R2, in its three steps. Grant A is killed before its audit
// record, then granted again as number 2, then replaced by B as number 3. The
// tombstone alone is put back to number 2. The audit holds only two grants, so
// the records do not contradict each other; that B's record is the newest is
// all that refuses A.
func TestReplacedGrantIsRefusedAfterTheTombstoneAloneIsPutBack(t *testing.T) {
	r := stoppedRig(t)
	vm, a, b := uid(0x10), grantedLaunch(0), grantedLaunch(1)
	cfg := r.config()
	cfg.Store = grantLost{r.store}
	killed, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := killed.AuthorizeRecoveryLaunch(t.Context(), vm, a, recovery); err == nil {
		t.Fatal("the first grant of A was not killed")
	}
	r.restart()
	if err := r.b.grantAgain(vm, a, recovery); err != nil {
		t.Fatal(err)
	}
	if err := PermitLaunch(r.store, vm, a); err != nil {
		t.Fatalf("A as the newest grant: %v", err)
	}
	second, err := r.store.Get(guardPath(vm))
	if err != nil {
		t.Fatal(err)
	}
	r.grant(b)
	if err := PermitLaunch(r.store, vm, b); err != nil {
		t.Fatalf("B as the newest grant: %v", err)
	}
	if err := r.store.Put(guardPath(vm), second); err != nil {
		t.Fatal(err)
	}
	if err := CheckRecords(r.store, vm); err != nil {
		t.Fatalf("this test needs records that agree: %v", err)
	}
	for _, l := range []codec.NodeLaunch{a, b, oldLaunch(0)} {
		if err := PermitLaunch(r.store, vm, l); !errors.Is(err, ErrInhibited) {
			t.Errorf("launch %v after the rollback: %v", l.Launch, err)
		}
	}
}

// Every value of the newest grant record counts, not only its number.
func TestGrantRecordOfOtherValuesPermitsNothing(t *testing.T) {
	l, other := grantedLaunch(0), grantedLaunch(1)
	for name, change := range map[string]func(*AuditRecord, tombstone){
		"unchanged":     func(*AuditRecord, tombstone) {},
		"authorization": func(a *AuditRecord, _ tombstone) { a.Request = record.Hash{1} },
		"launch": func(a *AuditRecord, g tombstone) {
			g.Recovery = &recoveryGrant{Launch: codec.NodeLaunch{Incarnation: l.Incarnation, Launch: other.Launch}}
			a.Detail = g.grantDetail()
		},
		"incarnation": func(a *AuditRecord, g tombstone) {
			g.Recovery = &recoveryGrant{Launch: codec.NodeLaunch{Incarnation: other.Incarnation, Launch: l.Launch}}
			a.Detail = g.grantDetail()
		},
		"number": func(a *AuditRecord, g tombstone) { g.Revision++; a.Detail = g.grantDetail() },
	} {
		r := stoppedRig(t)
		r.grant(l)
		v, err := checkVM(r.store, uid(0x10))
		if err != nil {
			t.Fatal(err)
		}
		a := slices.Clone(v.audits)[len(v.audits)-1]
		change(&a, v.guard)
		raw, err := encodeAudit(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.store.Put(auditPath(a.Sequence), raw); err != nil {
			t.Fatal(err)
		}
		if err := PermitLaunch(r.store, uid(0x10), l); (err == nil) != (name == "unchanged") || err != nil && !errors.Is(err, ErrInhibited) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

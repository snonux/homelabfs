package emergencyadmin

import (
	"errors"
	"strings"
	"testing"
)

// memReplay is a replay store that outlives a guard, as a file does.
type memReplay struct {
	recs    []ConsumedApproval
	loadErr error
	failAt  int // Consume call that fails (1-based); 0 never
	calls   int
}

func (m *memReplay) Load() ([]ConsumedApproval, error) {
	return append([]ConsumedApproval(nil), m.recs...), m.loadErr
}

func (m *memReplay) Consume(c ConsumedApproval) error {
	m.calls++
	if m.calls == m.failAt {
		return errors.New("sync failed")
	}
	m.recs = append(m.recs, c)
	return nil
}

func openGuard(t *testing.T, store ApprovalReplayStore, capacity int) *EmergencyApprovalGuard {
	t.Helper()
	g, err := OpenEmergencyApprovalGuard(tPolicy(), capacity, store)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A consumed approval stays consumed in a fresh process: the second
// lifetime refuses the replay and the second apply, and still resumes.
func TestApprovalReplayRefusedAfterRestart(t *testing.T) {
	f := newGuardFixture(t, 8)
	store := &memReplay{}
	first := f.approve(tUUID1, "5")
	if err := openGuard(t, store, 8).Admit(OpEmergencyApply, f.plan, first, tInWindow); err != nil {
		t.Fatal(err)
	}
	g := openGuard(t, store, 8) // the restart
	if err := g.Admit(OpEmergencyApply, f.plan, first, tInWindow); err == nil {
		t.Fatal("a consumed approval was admitted again by a fresh process")
	}
	if err := g.Admit(OpEmergencyApply, f.plan, f.approve(tUUID2, "6"), tInWindow); err == nil {
		t.Fatal("a second apply of the transition was admitted after a restart")
	}
	if err := g.Admit(OpEmergencyResume, f.plan, f.approve(tUUID3, "5"), tInWindow); err == nil {
		t.Fatal("an audit ordinal equal to the last one was admitted after a restart")
	}
	if err := g.Admit(OpEmergencyResume, f.plan, f.approve(tUUID3, "4"), tInWindow); err == nil {
		t.Fatal("a lower audit ordinal was admitted after a restart")
	}
	if err := g.Admit(OpEmergencyResume, f.plan, first, tInWindow); err != nil {
		t.Fatalf("resume with the recorded approval refused after a restart: %v", err)
	}
	if len(store.recs) != 1 {
		t.Fatalf("%d replay records, want 1: a refusal or an identical resume consumes nothing", len(store.recs))
	}
}

// The record is durable before the approval is admitted: a failed sync
// refuses, records nothing in memory and keeps the guard closed.
func TestReplayRecordSyncedBeforeAdmit(t *testing.T) {
	f := newGuardFixture(t, 8)
	store := &memReplay{failAt: 1}
	g := openGuard(t, store, 8)
	first := f.approve(tUUID1, "1")
	if err := g.Admit(OpEmergencyApply, f.plan, first, tInWindow); err == nil {
		t.Fatal("admitted although the replay record was not durable")
	}
	if err := g.Admit(OpEmergencyApply, f.plan, first, tInWindow); err == nil || !strings.Contains(err.Error(), "replay state") {
		t.Fatalf("after an ambiguous sync the guard must stay closed, got %v", err)
	}
	// The next process decides from what is durable: nothing was.
	if err := openGuard(t, store, 8).Admit(OpEmergencyApply, f.plan, first, tInWindow); err != nil {
		t.Fatal(err)
	}
}

// A replay state that cannot be loaded, is over capacity or contradicts
// itself opens no guard: nothing is forgotten.
func TestReplayLoadRefusals(t *testing.T) {
	f := newGuardFixture(t, 8)
	rec := func(nonce, plan string, ordinal uint64) ConsumedApproval {
		return ConsumedApproval{Nonce: nonce, Transition: f.planDoc.Transition, PlanSHA256: plan, ApprovalSHA256: strings.Repeat("ab", 32), Ordinal: ordinal}
	}
	other := strings.Repeat("cd", 32)
	for name, store := range map[string]*memReplay{
		"unreadable":                {loadErr: errors.New("torn file")},
		"over capacity":             {recs: []ConsumedApproval{rec(tUUID1, f.planDoc.PlanSHA256, 1), rec(tUUID2, f.planDoc.PlanSHA256, 2), rec(tUUID3, f.planDoc.PlanSHA256, 3)}},
		"duplicate nonce":           {recs: []ConsumedApproval{rec(tUUID1, f.planDoc.PlanSHA256, 1), rec(tUUID1, f.planDoc.PlanSHA256, 2)}},
		"duplicate ordinal":         {recs: []ConsumedApproval{rec(tUUID1, f.planDoc.PlanSHA256, 1), rec(tUUID2, f.planDoc.PlanSHA256, 1)}},
		"two plans, one transition": {recs: []ConsumedApproval{rec(tUUID1, f.planDoc.PlanSHA256, 1), rec(tUUID2, other, 2)}},
		"invalid record":            {recs: []ConsumedApproval{rec("not-a-uuid", f.planDoc.PlanSHA256, 1)}},
		"ordinal zero":              {recs: []ConsumedApproval{rec(tUUID1, f.planDoc.PlanSHA256, 0)}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := OpenEmergencyApprovalGuard(tPolicy(), 2, store); err == nil {
				t.Fatal("guard opened")
			}
		})
	}
	if _, err := OpenEmergencyApprovalGuard(tPolicy(), 2, nil); err == nil {
		t.Fatal("durable guard opened without a store")
	}
}

// A full durable guard refuses a new approval and forgets nothing, in
// this lifetime and the next.
func TestReplayStoreFullRefuses(t *testing.T) {
	f := newGuardFixture(t, 8)
	store := &memReplay{}
	g := openGuard(t, store, 1)
	first := f.approve(tUUID1, "1")
	if err := g.Admit(OpEmergencyApply, f.plan, first, tInWindow); err != nil {
		t.Fatal(err)
	}
	for _, g := range []*EmergencyApprovalGuard{g, openGuard(t, store, 1)} {
		if err := g.Admit(OpEmergencyResume, f.plan, f.approve(tUUID2, "2"), tInWindow); err == nil {
			t.Fatal("a full guard admitted a new approval")
		}
		if err := g.Admit(OpEmergencyResume, f.plan, first, tInWindow); err != nil {
			t.Fatalf("a full guard forgot its recorded approval: %v", err)
		}
	}
}

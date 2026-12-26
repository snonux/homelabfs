package recovery_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// One pending COMMIT needs two resend frames. A second grant needs
// a DECLINE after the report. An unavailable plan store must see the
// identical proposal on retry, even if it retained the old arguments.
func TestReviewInstallPlanMixedRetry(t *testing.T) {
	w := newWorld(t)
	committed, staged := w.newClaim(0x31, false), w.newClaim(0x32, false)
	if err := w.runTo(committed, phaseSelected); err != nil {
		t.Fatal(err)
	}
	if err := w.runTo(staged, phaseStage); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	hints := recovery.Hints{Candidate: &w.authority, Pointer: w.pointer()}
	c := inventoryConfig(w, w.harness(hints), hints)
	c.PriorOrder = map[record.Launch]int{w.previous(): 1}
	c.ListStreams = func(context.Context) ([]record.OriginStream, error) { return []record.OriginStream{w.stream}, nil }
	c.SaveExclusion = func(context.Context, record.Hash, []byte) error { return nil }
	c.SaveReportIntent = func(context.Context, recovery.ReportIntent) error { return nil }
	c.Sequencer = decisionReply{w, func(*recovery.Reconciliation) {}}
	var plans []recovery.InstallPlan
	busy := errors.New("plan store busy")
	c.SaveInstallPlan = func(_ context.Context, p recovery.InstallPlan) error {
		saved := p
		saved.Reports.Attestation = slices.Clone(p.Reports.Attestation)
		plans = append(plans, saved)
		p.Reports.Attestation[0] ^= 1
		return busy
	}
	m, err := recovery.New(c)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		st, err := m.Run(t.Context())
		if !errors.Is(err, busy) || st.Phase != recovery.Installing || len(plans) != i || contains(w.log, "intent:INSTALLING") {
			t.Fatalf("retry %d: %+v %v %v", i, st, err, w.log)
		}
	}
	if !reflect.DeepEqual(plans[0], plans[1]) {
		t.Fatal("retry changed the saved plan")
	}
	reviewMixedPlan(t, plans[0], committed, staged, w)
}

func reviewMixedPlan(t *testing.T, p recovery.InstallPlan, first, second *claim, w *world) {
	t.Helper()
	resend := sha256.Sum256(slices.Concat(first.fragment.SHA256[:], first.choice.SHA256[:]))
	choice := record.OriginChoice{Grant: second.grantRef, Slot: second.grant.Slot, Choice: 2, Fragment: []record.NormalRef{*second.fragment}}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: w.stream, Creator: w.current(),
		Sequence: w.oNext + 1, Observed: record.Time{Seconds: 3}, Operation: second.op, Payload: choice})
	if err != nil {
		t.Fatal(err)
	}
	ref := sha256.Sum256(raw)
	if p.Seals != 1 || p.Resend != 2 || p.ResendDigest != resend || p.Declines != 1 || p.DeclineDigest != sha256.Sum256(ref[:]) {
		t.Fatal("plan does not cover the expected ordered resend pair and successor DECLINE")
	}
}

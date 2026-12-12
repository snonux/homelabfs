package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestReadinessByPhase(t *testing.T) {
	cases := []struct {
		status                 recovery.Status
		recoveryReady, serving bool
		admin, reason          string
	}{
		{recovery.Status{Phase: recovery.Starting}, false, false, "RECOVERING", "STARTING"},
		{recovery.Status{Phase: recovery.Excluding}, false, false, "RECOVERING", "EXCLUDING"},
		{recovery.Status{Phase: recovery.LocalVerify}, false, false, "RECOVERING", "LOCAL_VERIFY"},
		{recovery.Status{Phase: recovery.Discovering, RecoveryReady: true}, true, false, "RECOVERING", "DISCOVERING"},
		{recovery.Status{Phase: recovery.Installing, RecoveryReady: true}, true, false, "RECOVERING", "INSTALLING"},
		{recovery.Status{Phase: recovery.Serving, RecoveryReady: true}, true, true, "SERVING", ""},
		{recovery.Status{Phase: recovery.Excluding, Hold: recovery.Waiting, Reason: recovery.ReasonExclusion}, false, false, "RECOVERING", "exclusion"},
		{recovery.Status{Phase: recovery.Reconciling, Hold: recovery.Waiting, Reason: "seal", RecoveryReady: true}, true, false, "RECOVERING", "seal"},
		{recovery.Status{Phase: recovery.Discovering, Hold: recovery.NeedsOperator, Reason: "x"}, true, false, "BLOCKED", "x"},
		{recovery.Status{Phase: recovery.LocalVerify, Hold: recovery.NeedsOperator, Reason: recovery.ReasonLocalStorage}, false, false, "BLOCKED", "local-storage"},
		{recovery.Status{Phase: recovery.LocalVerify, Hold: recovery.Quarantined, Reason: "local-stream", LocalEvidence: true}, false, false, "BLOCKED", "quarantined:local-stream"},
		{recovery.Status{Phase: recovery.Reconciling, Hold: recovery.Quarantined, Reason: "choice-differs", RecoveryReady: true}, true, false, "BLOCKED", "quarantined:choice-differs"},
	}
	for _, c := range cases {
		r := c.status.Readiness()
		if !r.Alive || r.RecoveryReady != c.recoveryReady || r.ServingReady != c.serving || r.Admin != c.admin || r.WaitReason != c.reason {
			t.Errorf("%+v: readiness %+v", c.status, r)
		}
	}
}

func TestSummarizeOrdersClosures(t *testing.T) {
	a, b := uid(0x01), uid(0x02)
	serving := recovery.Status{Closure: a, Phase: recovery.Serving}
	if admin, reason := recovery.Summarize([]recovery.Status{serving}); admin != "SERVING" || reason != "" {
		t.Fatalf("all serving: %s %q", admin, reason)
	}
	waiting := recovery.Status{Closure: b, Phase: recovery.Excluding, Hold: recovery.Waiting, Reason: "exclusion"}
	blocked := recovery.Status{Closure: a, Phase: recovery.Reconciling, Hold: recovery.Quarantined, Reason: "torn-asserted-durable"}
	admin, reason := recovery.Summarize([]recovery.Status{waiting, blocked})
	if admin != "BLOCKED" || reason != a.String()+" quarantined:torn-asserted-durable" {
		t.Fatalf("summary %s %q", admin, reason)
	}
	admin, reason = recovery.Summarize([]recovery.Status{waiting, serving})
	if admin != "RECOVERING" || reason != b.String()+" exclusion" {
		t.Fatalf("summary %s %q", admin, reason)
	}
}

func TestScopeOf(t *testing.T) {
	w := newWorld(t)
	a := w.authority
	cases := []struct {
		node    record.UUID
		path    recovery.Path
		replica bool
	}{
		{nodeO, recovery.Restart, false},
		{nodeC, recovery.Restart, true},
		{a.Sequencer.Node, recovery.SequencerTransition, true},
		{a.OwnerPartner.Node, recovery.PartnerTransition, true},
		{uid(0xee), recovery.NotMember, false},
	}
	for _, c := range cases {
		if got := recovery.ScopeOf(a, c.node); got.Path != c.path || got.Replica != c.replica {
			t.Errorf("ScopeOf(%v) = %+v", c.node, got)
		}
	}
}

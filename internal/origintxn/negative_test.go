package origintxn

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The Negative* profiles of OriginTransactions.tla, as engine bugs. Each
// test first shows the unbroken engine satisfies the property, then that the
// bug breaks exactly it. The externally visible ones are refuted again by
// the history oracle in the simtest suite.

func TestNegativePrepareIsRefutedByTheGraph(t *testing.T) {
	r := newRig(t, BugPrepare)
	r.setup(r.lw)
	r.execute(r.lw, 1, "b")
	r.run()
	if len(r.planner.installed) != 1 || len(r.planner.published) != 1 {
		t.Fatalf("installed %v published %v: the bug publishes one participant only", r.planner.installed, r.planner.published)
	}
	if err := r.seq.Verify(); err == nil || !strings.Contains(err.Error(), "COMMIT requires every participant's prepare") {
		t.Fatalf("G-T5 did not refute a COMMIT without every prepare: %v", err)
	}
}

func TestNegativeVisibilityPublishesAPartialInstall(t *testing.T) {
	r := newRig(t, BugVisibility)
	r.setup(r.lw)
	r.execute(r.lw, 1, "b")
	r.run()
	if got := strings.Join(r.planner.events, ""); !strings.HasPrefix(got, "ipip") {
		t.Fatalf("events %q: the bug publishes after each install", got)
	}
}

func TestNegativeResultRepliesBeforeTheResultIsProtected(t *testing.T) {
	r := newRig(t, BugResult)
	r.setup(r.lw)
	r.hold = func(m Message) bool { return m.Kind == MsgGrant && m.Grant.Kind == record.TxnBeginKind }
	rid := r.execute(r.lw, 1, "b")
	r.run()
	if reply := r.reply(rid); reply == nil || reply.State != Committed || len(r.planner.published) != 0 {
		t.Fatalf("reply %+v published %v: the bug replies before publication", reply, r.planner.published)
	}
	good := newRig(t, BugNone)
	good.setup(good.lw)
	good.hold = func(m Message) bool { return m.Kind == MsgGrant && m.Grant.Kind == record.TxnResultKind }
	rid = good.execute(good.lw, 1, "b")
	good.run()
	if good.reply(rid) != nil {
		t.Fatal("reply before the anchor result is protected")
	}
}

func TestNegativeSelfIsRefusedByTheRecipientRule(t *testing.T) {
	r := newRig(t, BugSelf)
	op := r.op()
	if err := r.seq.OpenSession(r.lw, op, r.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if err := r.seq.Err(); err == nil || len(r.kinds()) != 0 {
		t.Fatalf("O's own memory counted as the second holder: err %v kinds %v", err, r.kinds())
	}
}

func TestNegativeSyncLeavesNoDurableEvidence(t *testing.T) {
	r := newRig(t, BugNone)
	r.org[r.lw].NoSync = true
	r.setup(r.lw)
	rid := r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	if reply := r.reply(rid); reply == nil || reply.State != Committed {
		t.Fatalf("reply %+v", reply)
	}
	// O and M lose their RAM: only O's synced frames survive.
	evidence, err := Survey(r.logs[r.lw].durable)
	if err != nil || evidence[rid].Committed() {
		t.Fatalf("an unsynced COMMIT survived: %+v %v", evidence[rid], err)
	}
}

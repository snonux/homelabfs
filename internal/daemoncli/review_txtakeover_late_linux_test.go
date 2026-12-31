//go:build linux

package daemoncli

// An attack of the review of all_origin_takeover beside all_origin_transactions (r15): B ends behind its report, as its set is whole in the
// journals, and starts again in another guest. A cold start then has what it needs (part 16, item 4).

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

func TestReviewTxBLate(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	first := l.moves("one", "three")
	c := &coldLab{wholeLab: l.wholeLab, root: x.root(2)}
	c.goesDown(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	at := l.comesTo(2, "a step behind S1", func(c *admin.TakeoverController) bool {
		return c.Over || c.Step != "" && c.Step[0] != 'C' && c.Step != "S1"
	})
	l.stopOne(1)
	now := l.controller(2)
	t.Logf("B ended at %s to %s %s", at.Step, now.Step, now.State)
	if now.Over || now.Step[0] == 'I' || now.Step[0] == 'V' {
		t.Skip("too late: the successor is in etcd")
	}
	c.isRecorded(1)
	c.rises(1, 41)
	c.joined(1)
	second := c.cold(2, "--supersede", attempt)
	l.approvesEach(second)
	l.takenOver(second)
	x.register()
	l.repeats(1, "one", "three", first)
	x.shows(2, "three", "of B")
	if out := x.rename("three", "four"); out.State != fsapi.Committed && x.number > 1 {
		t.Fatalf("%+v", out)
	}
}

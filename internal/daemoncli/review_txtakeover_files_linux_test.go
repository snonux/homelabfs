//go:build linux

package daemoncli

// An attack of the review of all_origin_takeover beside all_origin_transactions (r15): a volume whose files A still takes, and which its
// successor does not, as the recovered image has a receipt for each change since the start and the live one gave those up.

import (
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// F1 of the review, cured (docs/spec/Transactions/15-memory-below-a-start.md, item 8): 42 empty files and 60 writes, all answered. The recovered image had
// a receipt for each, so V1 waited for good behind the commit: "committed view: NO_SPACE" at B. With retirement in place of the key it always finished.
func TestReviewTxFiles(t *testing.T) {
	for name, set := range map[string]func(int, *Config){"key": withTransactionsInstead, "retire": nil} {
		t.Run(name, func(t *testing.T) {
			l := newWholeLabWith(t, set)
			var file fsapi.ObjectID
			for n := range 42 {
				l.p.await("a file", func() bool {
					r, err := l.p.call(1, clientRoot, createCommand(l.p.root(1), "f"+itoa(n)))
					if err == nil {
						file = r.Attr.Object
					}
					return err == nil
				})
			}
			for n := range 60 {
				l.p.await("a write", func() bool {
					_, err := l.p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(itoa(n))})
					return err == nil
				})
			}
			for _, m := range []int{1, 2} {
				if got := planNamesOf(l.plan(m, l.named()...).Blocks); len(got) != 0 {
					t.Fatalf("the plan of daemon %d has %v", m, got)
				}
			}
			l.stopOne(0)
			attempt := l.begins(2)
			l.approves(l.waitsForAPerson(), attempt)
			full := 0
			for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				c := l.controller(2)
				if c.Over {
					t.Logf("%s, with %d looks at a full view", c.State, full)
					if c.State != "FINISHED" {
						t.Errorf("%+v", c)
					}
					return
				}
				if strings.Contains(c.Detail+c.LastError, "NO_SPACE") {
					full++
				}
			}
			c := l.controller(2)
			t.Errorf("behind 40 s: %s %s %s; %d looks at a full view", c.Step, c.State, c.Detail, full)
		})
	}
}

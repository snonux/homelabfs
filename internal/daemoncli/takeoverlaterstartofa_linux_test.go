//go:build linux

package daemoncli

// The lost node is started again and only tries to come back, before and while a takeover runs (task ad5).

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The authority names the launch of A that has its rights, so no node takes a session of a later one: neither C, which knows the first one, nor a
// C that was started again and knows none. So no controller hears of a start of A that has no join record, and no takeover waits for that record.
// Here the later A has not even the keys of the fence broker: it never brings one.
func TestALaterAIsNotSeen(t *testing.T) {
	for _, again := range []bool{false, true} {
		t.Run(map[bool]string{false: "one-C", true: "two-Cs"}[again], func(t *testing.T) {
			l := newWholeLab(t)
			l.stopOne(0)
			if again {
				l.stopOne(2)
				l.startOne(2, l.opts())
			}
			l.set(0, func(c *Config) { c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = "", "" })
			l.p.ontoCopy(0)
			l.startOne(0, l.opts())
			later := launchOf(l.serves[0])
			l.p.await("a refusal of B or C", func() bool {
				return strings.Contains(l.logs[0].String()+l.logs[1].String()+l.logs[2].String(), "negotiation-refused") || strings.Contains(l.logs[2].String(), "unexpected peer incarnation")
			})
			for _, m := range []int{1, 2} {
				for _, s := range l.plan(m, l.named()...).Found.Sessions {
					if s.Launch == fsapi.UUID(later.Incarnation).String() {
						t.Fatalf("daemon %d has a session with the later start of A", m)
					}
				}
			}
			var attempt string
			l.p.await("a command that is taken", func() bool {
				r, _, err := l.give(2, "takeover-start", l.named()...)
				attempt = r.Attempt
				return err == nil && attempt != ""
			})
			want := l.waitsForAPerson()
			l.stopOne(0) // with its guest, which the approval lets the broker stop
			l.approves(want, attempt)
			if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
				t.Fatalf("%+v", c)
			}
			l.nowStops(1, 0, 0)
		})
	}
}

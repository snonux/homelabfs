//go:build linux

package daemoncli

import "testing"

// Only C's guest goes down and starts again, and B lives in the launch that the authority names. A takeover with the present launch of C,
// and not a cold start, makes the volume serve again with every write that a client was told of. So it is if A is lost too, and if A
// lives: then the broker stops A's guest first.
func TestATakeoverBringsBackOnlyC(t *testing.T) {
	for name, aLives := range map[string]bool{"A lives": true, "A is lost next": false} {
		t.Run(name, func(t *testing.T) {
			l := newColdLab(t)
			l.goesDown(2)
			l.rises(2, 42)
			if !aLives {
				l.goesDown(0)
			}
			attempt := ""
			l.p.await("the start of the attempt", func() bool {
				r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded")...)
				attempt = r.Attempt
				return err == nil
			})
			if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.servesAgain()
		})
	}
}

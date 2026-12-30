package transport

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/secevent"
)

// Attack of the independent review of pr3 on the event for a bad message of a normal session: no way in which a
// good session ends is one, also in the middle of a frame.
func TestReviewPR3NoEndIsABadMessage(t *testing.T) {
	for name, end := range map[string]func(a, b *Endpoint, c, d *Conn){
		"closed by the peer":     func(_, _ *Endpoint, c, _ *Conn) { _ = c.Close() },
		"closed here":            func(_, _ *Endpoint, _, d *Conn) { _ = d.Close() },
		"in a length":            func(_, _ *Endpoint, c, _ *Conn) { _, _ = c.raw.Write([]byte{0, 0}); _ = c.raw.Close() },
		"in a frame":             func(_, _ *Endpoint, c, _ *Conn) { _, _ = c.raw.Write([]byte{0, 0, 1, 0, 'H', 'F'}); _ = c.raw.Close() },
		"the peer's daemon ends": func(a, _ *Endpoint, _, _ *Conn) { _ = a.Close() },
		"this daemon ends":       func(_, b *Endpoint, _, _ *Conn) { _ = b.Close() },
		"revoked":                func(_, b *Endpoint, _, _ *Conn) { b.Revoke(uid(2)) },
		"another lifetime":       func(_, b *Endpoint, _, _ *Conn) { _ = b.ExpectIncarnation(uid(2), uid(99)) },
		"another registry":       func(_, b *Endpoint, _, _ *Conn) { _ = b.InstallRegistry(registry(t, 2)) },
	} {
		for _, features := range []uint64{3, 15} {
			for range 5 {
				var ev events
				mine, theirs := normalConfig(t, 2, features), normalConfig(t, 3, features)
				mine.SecurityEvents, theirs.SecurityEvents = ev.hook, ev.hook
				a, b := endpoint(t, mine), endpoint(t, theirs)
				c, d := connect(t, a, b, Control)
				connect(t, a, b, Live)
				stop, gone := make(chan struct{}), make(chan struct{})
				go func() { // messages all the time, so that the end meets some
					defer close(gone)
					for {
						select {
						case <-stop:
							return
						default:
							_, _ = c.raw.Write(nil)
							_ = c.Send(t.Context(), Close, uid(0), uid(70), nil)
							time.Sleep(50 * time.Microsecond)
						}
					}
				}()
				if name == "in a length" || name == "in a frame" {
					close(stop)
					<-gone
				}
				end(a, b, c, d)
				<-c.done
				<-d.done
				if name != "in a length" && name != "in a frame" {
					close(stop)
					<-gone
				}
				time.Sleep(2 * time.Millisecond)
				for _, e := range ev.take() {
					if e.Reason == secevent.TransportStreamDenied {
						t.Errorf("%s: %v", name, e)
					}
				}
			}
		}
	}
}

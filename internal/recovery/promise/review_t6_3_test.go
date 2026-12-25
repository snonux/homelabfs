package promise

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
)

// slow passes each connection on to endpoint only after a while.
func slow(t *testing.T, endpoint string, wait time.Duration) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			from, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = from.Close() }()
				time.Sleep(wait)
				to, err := net.Dial("tcp", strings.TrimPrefix(endpoint, "https://"))
				if err != nil {
					return
				}
				defer func() { _ = to.Close() }()
				go func() {
					_, _ = io.Copy(to, from)
					_ = to.Close() // or the server waits two minutes for the handshake
				}()
				_, _ = io.Copy(from, to)
			}()
		}
	}()
	return "https://" + l.Addr().String()
}

// refusals.everywhere with members that differ: in time and in cause.
func TestReviewT63EveryEndpointRefuses(t *testing.T) {
	own, other := newAuthority(t), newAuthority(t)
	refusing := serve(t, own, other, &member{}) // etcd refuses this node
	stranger := serve(t, other, own, &member{}) // this node refuses etcd
	good := serve(t, own, own, &member{})
	for name, c := range map[string]struct {
		endpoints []string
		named     bool
		says      string // of the read; empty is an answer
	}{
		"two causes":                       {[]string{refusing, stranger}, true, "every endpoint refused"},
		"one refuses in time, one late":    {[]string{refusing, slow(t, refusing, 300*time.Millisecond)}, true, "every endpoint refused"},
		"one refuses after the read ended": {[]string{refusing, slow(t, refusing, 2*time.Second)}, false, "1 of 2 endpoints refused"},
		"one bad member, one that is late": {[]string{refusing, stranger, slow(t, good, 300*time.Millisecond)}, false, ""},
		"a bad member and a good one":      {[]string{stranger, good}, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// As a held node: a new client for each read. A refusal can get lost: a member that closes
			// at once resets the connection, and the alert with it. The library tries again after 1 s,
			// which is more than this test's 700 ms, but not more than a daemon's 5 s. So a name may
			// be missing once. It must not be missing always, and never be there without its cause.
			named := 0
			for range 5 {
				st, err := startupError(t, reader(t, own, true, c.endpoints...))
				if errors.Is(err, ErrGrantDenied) {
					named++
				}
				if (st == StartupReady) != (c.says == "") {
					t.Fatalf("Startup %d, %v", st, err)
				}
			}
			if (named > 0) != c.named {
				t.Fatalf("named %d times", named)
			}
			t.Logf("named %d of 5 times", named)
			_, err := reader(t, own, true, c.endpoints...).GetGrant(t.Context(), l1.Volume)
			if c.says == "" && !errors.Is(err, coord.ErrNotFound) || c.says != "" && !strings.Contains(err.Error(), "endpoint") {
				t.Fatalf("the read says %v", err)
			}
		})
	}
}

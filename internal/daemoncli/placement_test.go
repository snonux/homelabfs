package daemoncli

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// all_origin_placement (task q15, W6) needs all_origin.
func TestPlacementKeyNeedsAllOrigin(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"placement": func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginPlacement = false, "", true },
	})
}

// Without the key a started replication-serve has no counters; with it, it
// has them and the exchange loop, one goroutine that ends with the daemon,
// and the start opens no further file or listener. The default path without any
// key is TestW1KeysAbsentChangeNothing.
func TestPlacementKeyTurnsTheCountersOn(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	var files [2][]string
	var fds [2]int
	for i, on := range []bool{false, true} {
		s := newServeCluster(t)
		before, fd := goroutines(), len(stableFDs(t))
		serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginPlacement = on })
		want := 2
		if on {
			want++ // the exchange loop
		}
		started := newGoroutines(before, want)
		fds[i] = len(stableFDs(t)) - fd
		if got := serveReplication(s.configs[0], nil, nil).Placement; (got != nil) != on || on && !reflect.DeepEqual(*got, normalnode.PlacementOptions{}) {
			t.Fatalf("key %v: wiring %+v", on, got)
		}
		soloAuthority(t, s, 0)
		if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
			t.Fatalf("install: %v %v", installed, err)
		}
		if v, err := serve.node.AdminPlacement(t.Context()); (err == nil) != on || v.Enabled != on {
			t.Fatalf("key %v: view %+v, %v", on, v, err)
		}
		if serve.admin != nil || serve.grants != nil || len(started) != want {
			t.Fatalf("key %v: %d new goroutines, want %d, admin %v, grants %v:\n%s", on, len(started), want, serve.admin, serve.grants, strings.Join(started, "\n\n"))
		}
		id := serve.node.Identity().Incarnation.String()
		for _, f := range listing(t, s.configs[0].ControlDir) {
			if !strings.HasPrefix(f, "normal-journal/") { // stream names are random
				files[i] = append(files[i], strings.ReplaceAll(f, id, "ID"))
			}
		}
		closeSolo(t, serve)
		if left := newGoroutines(before, 0); len(left) != 0 {
			t.Fatalf("key %v: %d goroutines left:\n%s", on, len(left), strings.Join(left, "\n\n"))
		}
	}
	if !slices.Equal(files[0], files[1]) || fds[0] != fds[1] {
		t.Fatalf("control directory %v, with the key %v; open files %v", files[0], files[1], fds)
	}
}

// Three replication-serve daemons with the key exchange summaries over their
// real sockets: A hears every host in one round, B and C report, and the
// sessions stay READY. The operator reads it on the admin socket; without
// all_origin_placement that name stays denied (TestServeAdminSocket).
func TestPlacementExchangeBetweenDaemons(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		c := &s.configs[m]
		c.AllOriginPlacement, c.AllOriginAdmin = true, true
		writeAllOrigin(t, configName(*c), *c)
	}
	s.start(serveOptions{timeout: 30 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 200 * time.Millisecond, etcdTimeout: time.Second})
	auth := s.install(0, 1)
	view := func(m int) *admin.Placement {
		r, err := admin.Call(t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "placement"})
		if err != nil || r.Placement == nil {
			t.Fatalf("daemon %d: %+v %v", m, r, err)
		}
		return r.Placement
	}
	s.await("one round to hear every host", func() bool {
		for _, o := range view(0).Open {
			if len(o.Received) == 3 {
				return true
			}
		}
		return false
	})
	// A's acknowledgement can overtake the end of the reporter's own send, which
	// notes the window: wait for both.
	reported := func(m int) bool { v := view(m); return v.Accepted && v.SentWindow != 0 }
	s.await("A's acknowledgements", func() bool { return reported(1) && reported(2) })
	for m, role := range []string{"collector", "reporter", "reporter"} {
		v := view(m)
		if v.Role != role || v.Closure != auth.Closure.String() || (v.SentWindow != 0) != (m > 0) || v.Refused || v.Rejected != 0 {
			t.Fatalf("daemon %d: %+v", m, v)
		}
	}
	if !s.allReady() {
		t.Fatal("a session was lost")
	}
}

// With the key on C only, A drops C's summary and every session stays. That C
// stops after the second one without an answer is
// TestPlacementSummaryWithoutTheKeyIsDropped in normalnode.
func TestPlacementKeyOnOneDaemonOnly(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		s.configs[m].AllOriginPlacement = m == 2
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.start(serveOptions{timeout: 30 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 200 * time.Millisecond, etcdTimeout: time.Second})
	s.install(0, 1)
	view := func() admin.Placement {
		v, err := s.serves[2].node.AdminPlacement(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	s.await("C's first summary", func() bool { return view().SentWindow != 0 })
	time.Sleep(200 * time.Millisecond) // a refusal would close the session at once
	if err := s.serves[0].node.Carrier().LastError(); err != nil || view().Accepted || !s.allReady() {
		t.Fatalf("A: %v, C's view %+v, all READY %v", err, view(), s.allReady())
	}
}

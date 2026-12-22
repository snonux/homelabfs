package daemoncli

import (
	"path/filepath"
	"reflect"
	"runtime"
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
	var files [2][]string
	var fds [2]int
	for i, on := range []bool{false, true} {
		s := newServeCluster(t)
		before, fd := runtime.NumGoroutine(), len(stableFDs(t))
		serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginPlacement = on })
		want := before + 2
		if on {
			want++ // the exchange loop
		}
		started := settledGoroutines(want)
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
		if serve.admin != nil || serve.grants != nil || started != want {
			t.Fatalf("key %v: goroutines %d -> %d, admin %v, grants %v", on, before, started, serve.admin, serve.grants)
		}
		id := serve.node.Identity().Incarnation.String()
		for _, f := range listing(t, s.configs[0].ControlDir) {
			if !strings.HasPrefix(f, "normal-journal/") { // stream names are random
				files[i] = append(files[i], strings.ReplaceAll(f, id, "ID"))
			}
		}
		closeSolo(t, serve)
		if after := settledGoroutines(before); after != before {
			t.Fatalf("key %v: %d goroutines left of %d", on, after, before)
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
	s.start(serveOptions{timeout: 5 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 200 * time.Millisecond, etcdTimeout: time.Second})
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

// With the key on C only, A refuses C's summary as it refuses any unknown
// message: the session closes and comes back READY. That C stops after the
// second such loss is TestPlacementExchangeStopsForAPeerThatRefuses.
func TestPlacementKeyOnOneDaemonOnly(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		s.configs[m].AllOriginPlacement = m == 2
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.start(serveOptions{timeout: 5 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 200 * time.Millisecond, etcdTimeout: time.Second})
	s.install(0, 1)
	s.await("A to refuse a summary", func() bool {
		v, err := s.serves[2].node.AdminPlacement(t.Context())
		return err == nil && v.Refusals > 0
	})
	s.await("every session READY", s.allReady)
}

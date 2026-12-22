package daemoncli

import (
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// all_origin_placement (task q15, W6) needs all_origin.
func TestPlacementKeyNeedsAllOrigin(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"placement": func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginPlacement = false, "", true },
	})
}

// Without the key a started replication-serve has no counters; with it, it
// has them, and the start opens no further file, listener or goroutine. The
// default path without any key is TestW1KeysAbsentChangeNothing.
func TestPlacementKeyTurnsTheCountersOn(t *testing.T) {
	var files [2][]string
	var fds [2]int
	for i, on := range []bool{false, true} {
		s := newServeCluster(t)
		before, fd := runtime.NumGoroutine(), len(stableFDs(t))
		serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginPlacement = on })
		started := settledGoroutines(before + 2)
		fds[i] = len(stableFDs(t)) - fd
		if got := serveReplication(s.configs[0], nil, nil).Placement; (got != nil) != on || on && !reflect.DeepEqual(*got, normalnode.PlacementOptions{}) {
			t.Fatalf("key %v: wiring %+v", on, got)
		}
		soloAuthority(t, s, 0)
		if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
			t.Fatalf("install: %v %v", installed, err)
		}
		frame, sum, err := serve.node.PlacementSummary(fsapi.UUID{})
		if (err == nil) != on || (len(frame) > 0) != on || on && sum.Requests() != 0 {
			t.Fatalf("key %v: summary of %d bytes, %v", on, len(frame), err)
		}
		if serve.admin != nil || serve.grants != nil || started != before+2 {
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

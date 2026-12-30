package smokeadapter

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// Attacks of the independent review of live.daemon_facts on three nodes and of collect that the
// adapter withstands. Those that it does not are in collect_red_test.go.

// Whenever the daemon of a node began, and however the times are cut: it counts as the one of
// create if, and only if, it is, but for a doubt of two seconds that ends in a refusal.
func TestReviewUptimeAgainstTheClock(t *testing.T) {
	t.Parallel()
	total, free, age := uint64(9<<30), uint64(5<<30), uint64(0)
	host := func(uptime time.Duration) *admin.Host {
		return &admin.Host{BootID: strings.Repeat("0a", 16), UptimeSeconds: uint64(uptime / time.Second), FSTotalBytes: &total, FSFreeBytes: &free, FSAgeSeconds: &age}
	}
	const step = 250 * time.Millisecond
	for ran := 10 * time.Second; ran < 12*time.Second; ran += step { // before create asked
		for passed := time.Duration(0); passed < 40*time.Second; passed += step {
			seconds := int64((passed + time.Second - 1) / time.Second)
			c := hostCompared{Before: &hostBefore{Generation: "g", Host: host(ran)}, After: hostBefore{Generation: "g", Host: host(ran + passed)}, Passed: &seconds}
			if err := c.sameRun(); err != nil {
				t.Fatalf("the same daemon, %s and %s later: %v", ran, passed, err)
			}
			for up := time.Duration(0); up < passed; up += step { // it began after create asked
				if c.After.Host = host(up); c.sameRun() == nil {
					t.Fatalf("a daemon that runs for %s counts as the one that create asked %s ago", up, passed)
				}
			}
		}
	}
}

// A look at the file system that began before create's answer is never taken for a new one.
func TestReviewNoOldLookIsNew(t *testing.T) {
	t.Parallel()
	const step = 250 * time.Millisecond
	total, free := uint64(9<<30), uint64(5<<30)
	at := func(uptime, age time.Duration) *admin.Host {
		a := uint64(age / time.Second)
		return &admin.Host{BootID: strings.Repeat("0a", 16), UptimeSeconds: uint64(uptime / time.Second), FSTotalBytes: &total, FSFreeBytes: &free, FSAgeSeconds: &a}
	}
	for first := 100 * time.Second; first < 102*time.Second; first += step {
		for later := first; later < first+30*time.Second; later += step {
			for look := first - 3*time.Second; look <= first; look += step {
				c := hostCompared{Before: &hostBefore{Generation: "g", Host: at(first, 0)}, After: hostBefore{Generation: "g", Host: at(later, later-look)}, MinFreeBytes: 1, MaxLessBytes: math.MaxInt64}
				if c.space() == nil {
					t.Fatalf("answers at %s and %s: a look at %s passes", first, later, look)
				}
			}
		}
	}
}

// The real health in collect, of a volume on three nodes: it only reads, it fits into the evidence,
// and a silent node is named.
func TestReviewCollectOfAFormedVolume(t *testing.T) {
	m := threeFacts(t).hosts(t)
	m.nodesSay(t, laterFacts())
	m.req.Plan.Steps = labrunner.SmokeSteps(m.req.Plan, 60)
	m.journal(t, "passed")
	const short = (askSeconds - 1) * time.Second // no replica is asked
	r, err := m.gathers(t, short)
	if err != nil || !slices.Contains(r.Checks, "health") || !slices.Contains(r.Checks, "versions") {
		t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
	}
	t.Logf("%d bytes of health", len(r.Evidence["health"]))
	// Three volumes with the longest names must fit too.
	if n := 3 * (len(r.Evidence["health"]) + 64 + 9*20); n > maxSeen {
		t.Errorf("three volumes have about %d bytes of evidence, %d are allowed", n, maxSeen)
	}
	var seen map[string]map[string]hostCompared
	must(t, json.Unmarshal(r.Evidence["health"], &seen))
	if n := seen["hfs-smoke-run-f0 f0"]; len(n) != 3 {
		t.Errorf("health of %d nodes: %s", len(n), r.Evidence["health"])
	}

	silent(t, m, "f2")
	r, err = m.gathers(t, short)
	if err != nil || slices.Contains(r.Checks, "health") || !strings.Contains(r.Message, "f2: ") {
		t.Errorf("B is silent: %q, %q, %v", r.Checks, r.Message, err)
	}
}

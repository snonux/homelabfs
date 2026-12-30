package smokeadapter

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The commands of preflight, answered by fake programs of FreeBSD on each of three nodes. The
// lines around them run for real.

// hosts gives the machines the programs that a storage host and the guest are asked for before
// the run. A file "pool" at a node is what zpool status says there instead of the good words.
func (m *machines) hosts(t *testing.T) *machines {
	t.Helper()
	for name, body := range map[string]string{
		"rpm":    `printf 'b-0:1-1.x\na-0:1-1.x\n'`,
		"sysctl": `case "$*" in "-b kern.boot_id") printf '\001\002\003\004\005\006\007\010\011\012\013\014\015\016\017\020';; "-n hw.pagesize vm.stats.vm.v_free_count") cat "$T/memory" 2>/dev/null || printf '4096\n1048576\n';; *) exit 1;; esac`,
		"df": `for d; do :; done; echo "$d" >>"$T/places"; case "$1" in -PkT) echo "Filesystem Type 1024-blocks Used Avail Capacity Mounted on"; echo "zroot/var zfs 9999999 1 1048576 1% /var";; ` +
			`-Pk) printf 'Filesystem 1024-blocks Used Avail Capacity Mounted on\nzroot/var 9999999 1 1048576 1%% /var\n';; *) exit 64;; esac`,
		"zpool": `case "$1" in list) [ "$*" = "list -H -o name,health zroot" ] || exit 1; printf 'zroot\tONLINE\n';; status) [ "$2 $3" = "-x zroot" ] || exit 1; cat "$T/pool" 2>/dev/null || echo "pool 'zroot' is healthy";; *) exit 2;; esac`,
	} {
		must(t, writeProgram(m.path("bin", name), "#!/bin/sh\n"+body+"\n"))
	}
	return m
}

func (m *machines) text(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(m.path(name))
	must(t, err)
	return string(raw)
}

func TestPreflightLooksAtEveryNode(t *testing.T) {
	m := threeNodes(t).hosts(t)
	must(t, os.Mkdir(m.path("nodes/f2/formed"), 0o700)) // of an earlier run
	r, err := m.step(t, "preflight")
	if err != nil || !r.Success || !slices.Equal(r.Checks, labrunner.SmokeChecks(m.req)) {
		t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
	}
	for _, check := range []string{"versions", "pinned-ssh", "headroom", "health-before"} {
		for _, name := range []string{"f0", "f1", "f2"} {
			if !strings.Contains(string(r.Evidence[check]), `"`+name+`":{`) {
				t.Errorf("%s says nothing of %s: %s", check, name, r.Evidence[check])
			}
		}
	}
	if n := strings.Count(string(r.Evidence["health-before"]), `"directory":"`+labrunner.SmokeFormedRoot+`"`); n != 3 {
		t.Errorf("%d control roots: %s", n, r.Evidence["health-before"])
	}
	// The nearest directory that is there: only f2 has the control root already.
	for at, want := range map[string]string{"": m.dir, "nodes/f1/": m.path("nodes/f1"), "nodes/f2/": m.path("nodes/f2/formed")} {
		if got := strings.Fields(m.text(t, at+"places")); !slices.Equal(got[len(got)-1:], []string{want}) {
			t.Errorf("%s: asked for %q, want %s last", at, got, want)
		}
	}
	if sent := m.sent(t); len(sent) != 0 {
		t.Errorf("scripts: %q", sent)
	}
}

// One node that is not as it must be keeps its check open, by its name, and the look goes on.
func TestPreflightRefusesANode(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		file, text, check, want string
	}{
		"a degraded pool": {"pool", "  pool: zroot\n state: DEGRADED\nstatus: One or more devices are faulted\n", "health-before", "f1: pool zroot is not healthy"},
		"a known error":   {"pool", "  pool: zroot\n state: ONLINE\nerrors: List of errors unavailable: permission denied\n", "health-before", "List of errors unavailable"},
		"little memory":   {"memory", "4096\n1\n", "headroom", "f1: the replica f1 has 4096 bytes of memory"},
	} {
		t.Run(name, func(t *testing.T) {
			m := threeNodes(t).hosts(t)
			m.file(t, "nodes/f1/"+tc.file, tc.text)
			r, err := m.step(t, "preflight")
			want := slices.DeleteFunc(labrunner.SmokeChecks(m.req), func(c string) bool { return c == tc.check })
			if err != nil || r.Success || !slices.Equal(r.Checks, want) || !strings.Contains(r.Message, tc.want) || !strings.Contains(string(r.Evidence[tc.check]), `"f2":{`) {
				t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
			}
		})
	}
}

// Two volumes of one plan whose nodes are the same: each host is looked at once, for all that
// the run puts there.
func TestPreflightLooksAtAHostOnce(t *testing.T) {
	m := threeNodes(t).hosts(t)
	p := &m.req.Plan
	second := p.Live.Volumes[0]
	second.ID, second.Guest, second.GuestSSH.HostKeyAlias, second.Owner = "hfs-smoke-run-f1", "r0b", "r0b", "f1"
	second.HostSSH = second.ReplicaSSH[0]
	p.Live.Volumes = append(p.Live.Volumes, second)
	p.Targets = append(p.Targets, p.Targets[0])
	m.pin(t, "keys", "r0 "+hostKey(0)+"\nr0b "+hostKey(4)+"\nf0 "+hostKey(1)+"\nf1 "+hostKey(2)+"\nf2 "+hostKey(3)+"\n")
	m.authorize(t)
	if r, err := m.step(t, "preflight"); err != nil || !r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	n := 0
	for _, c := range m.calls(t) {
		if strings.Contains(c, "zpool status") {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d looks at a pool", n)
	}
}

// The lines go through the login shell, csh too, so they have no byte that it would change.
func TestHealthQueriesAreForEveryShell(t *testing.T) {
	for _, line := range []string{bootQuery, placeQuery, poolQuery} {
		if strings.Count(line, "'") != 2 || strings.ContainsAny(line, "!\\\n`") {
			t.Errorf("%q", line)
		}
	}
	out, err := exec.CommandContext(within(t, time.Minute), "sh", "-c", placeQuery+"/no-such-directory/below").Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(out)), "\n")) != 2 || !strings.HasSuffix(strings.TrimSpace(string(out)), " /") {
		t.Errorf("the root is above all: %q, %v", out, err)
	}
}

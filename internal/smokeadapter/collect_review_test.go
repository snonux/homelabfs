package smokeadapter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// Attacks of the independent review that collect and preflight did not withstand at first.

func TestReviewCollect(t *testing.T) {
	t.Parallel()
	m := collected(t)
	const id = "hfs-smoke-run-f0"
	state := func(name string) string { return filepath.Join(m.req.Plan.StateDir, name) }
	lost := func(names ...string) func(*testing.T) func() {
		return func(t *testing.T) func() {
			for _, n := range names {
				must(t, os.Rename(state(n), filepath.Join(m.dir, "aside-"+n)))
			}
			return func() {
				for _, n := range names {
					must(t, os.Rename(filepath.Join(m.dir, "aside-"+n), state(n)))
				}
			}
		}
	}
	answers := func(first string) func(*testing.T) func() {
		return func(t *testing.T) func() {
			old := m.text(t, "replica")
			m.file(t, "replica", strings.Replace(old, "\nnewest=31\n", "\nnewest=31\n"+first+"\n", 1))
			return func() { m.file(t, "replica", old) }
		}
	}
	for name, tc := range map[string]struct {
		change func(*testing.T) func()
		check  string // must not be proven
	}{
		// A selected slot 31 with two frames: the nodes do not have one history.
		"another certificate at the newest slot": {func(t *testing.T) func() {
			old := m.text(t, "replica")
			m.file(t, "replica", strings.Replace(old, "\necho '{", "\nseq=900; [ $1 = f1 ] && seq=700\necho '{", 1))
			m.file(t, "replica", strings.Replace(m.text(t, "replica"), `"sequence":900,"sha256":"s"`, `"sequence":'$seq',"sha256":"s'$seq'"`, 1))
			return func() { m.file(t, "replica", old) }
		}, "replication-positions"},
		// The owner now shows another tree at L07's checkpoint than it showed to L07.
		"the owner's checkpoint has changed": {answers(`[ $3 = 26 ] && digest=` + strings.Repeat("c", 64)), "replication-positions"},
		// The start of the daemon is on no record any more.
		"a command of create is lost": {lost("smoke-sent."+id+".create-0.serve.json", "smoke-ended."+id+".create-0.serve.json"), "operation-history"},
		// L08 never ran, by the runner's own journal.
		"L08 did not run": {func(t *testing.T) func() {
			raw, err := os.ReadFile(state(journalName))
			must(t, err)
			var s labrunner.State
			must(t, labrunner.ReadJSON(state(journalName), &s))
			for i := range s.Results {
				if s.Results[i].ID == "L08-0" {
					s.Results[i].Status = "pending"
				}
			}
			must(t, os.Remove(state(journalName)))
			must(t, labrunner.WriteJSON(state(journalName), s))
			return func() { must(t, os.WriteFile(state(journalName), raw, 0o600)) }
		}, "operation-history"},
		"the journal names no step": {func(t *testing.T) func() {
			raw, err := os.ReadFile(state(journalName))
			must(t, err)
			must(t, os.Remove(state(journalName)))
			must(t, labrunner.WriteJSON(state(journalName), labrunner.State{PlanHash: m.req.PlanHash}))
			return func() { must(t, os.WriteFile(state(journalName), raw, 0o600)) }
		}, "operation-history"},
		// Only L06 reads anything back that no plan determines.
		"a read-back of L03": {func(t *testing.T) func() {
			m.stateFile(t, "smoke-seen."+id+".L03-0.json", "{}")
			return func() { must(t, os.Remove(state("smoke-seen."+id+".L03-0.json"))) }
		}, "checksums"},
	} {
		t.Run(name, func(t *testing.T) {
			defer tc.change(t)()
			r, err := m.gathers(t, wholeCollect)
			if err != nil || r.Success || slices.Contains(r.Checks, tc.check) {
				t.Errorf("%s is proven: success %v, %q, %v", tc.check, r.Success, r.Message, err)
			}
		})
	}
}

// The journals of a volume on three nodes are below /var/db/hfs-smoke. If that is a file system
// of its own without room, the run cannot have disk_bytes there.
func TestReviewHeadroomWhereTheJournalsGo(t *testing.T) {
	m := threeNodes(t).hosts(t)
	must(t, os.Mkdir(m.path("nodes/f2/formed"), 0o700))
	old := m.text(t, "bin/df")
	must(t, writeProgram(m.path("bin/df"), strings.Replace(old, "#!/bin/sh\n", `#!/bin/sh
for d; do :; done
case "$d" in */formed*) [ "$1" = -PkT ] && t=" zfs" h=" Type"; echo "Filesystem$h 1024-blocks Used Avail Capacity Mounted on"; echo "zroot/full$t 9999999 9999999 0 100% /var/db/hfs-smoke"; exit;; esac
`, 1)))
	r, err := m.step(t, "preflight")
	if err != nil || slices.Contains(r.Checks, "headroom") {
		t.Errorf("headroom is proven with 0 bytes for the journals of f2: success %v, %s, %v", r.Success, r.Evidence["headroom"], err)
	}
}

// What zpool status -x says of a pool without any fault whose disk has larger sectors than the
// pool was made with, as in a guest whose disk is a volume of the host's pool. The query must
// ask zpool to leave that out: ZPOOL_STATUS_NON_NATIVE_ASHIFT_IGNORE, see zpool-status(8).
func TestReviewAPoolWithLargerSectorsIsHealthy(t *testing.T) {
	m := threeNodes(t).hosts(t)
	old := m.text(t, "bin/zpool")
	must(t, writeProgram(m.path("bin/zpool"), strings.Replace(old, "#!/bin/sh\n", `#!/bin/sh
[ "$1" = status ] && [ -z "$ZPOOL_STATUS_NON_NATIVE_ASHIFT_IGNORE" ] && { cat <<'E'
  pool: zroot
 state: ONLINE
status: One or more devices are configured to use a non-native block size.
	Expect reduced performance.
action: Replace affected devices with devices that support the
	configured block size, or migrate data to a properly configured
	pool.
config:

	NAME        STATE     READ WRITE CKSUM
	zroot       ONLINE       0     0     0
	  vtbd0p4   ONLINE       0     0     0  block size: 4096B configured, 16384B native

errors: No known data errors
E
exit; }
`, 1)))
	r, err := m.step(t, "preflight")
	if err != nil || !slices.Contains(r.Checks, "health-before") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

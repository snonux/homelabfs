package daemoncli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A Linux client has the volume mounted at A, at B and at C (key all_origin_nfs_lab_partner), and a program changes it through each mount. The
// calls at A go to C. The programs pause, and C loses its power. The programs at A and B go on without an error and without any command.
func TestLabMountWithoutCThreeVMs(t *testing.T) {
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover, c.AllOriginNFSLabPartner, c.AllOriginNamelessEnd = true, true, true
	}, false)
	x.opened()
	names := []string{"a", "b", "c"}
	var dirs []string
	for m, name := range names {
		x.logged(m, labReady)
		dirs = append(dirs, x.dir+"/"+name)
	}
	x.on(3, nil, "umask 022; mkdir -p -m 700 "+x.dir+" && mkdir "+strings.Join(dirs, " "))
	t.Cleanup(func() { // C's mount has no server any more, so nobody can unmount it well
		_, _ = x.try(3, nil, "pkill -KILL -f "+x.dir+"/stop; umount -f -l "+strings.Join(dirs, " "))
	})
	x.put(3, "rounds.py", strings.NewReader(labRounds))
	for m, dir := range dirs {
		x.on(3, nil, "mount -t nfs -o "+labMountOptions+" "+x.addresses[m]+":/ "+dir)
		x.on(3, nil, "cd "+x.dir+" && mkdir "+dir+"/"+names[m]+" && : >rounds-"+names[m]+" && { setsid nohup env ROUND_TIMES=50 python3 rounds.py "+
			dir+"/"+names[m]+" "+x.dir+"/stop-"+names[m]+" >rounds-"+names[m]+" 2>&1 </dev/null & }")
	}
	more := func(what string, n int, of ...string) {
		t.Helper()
		want := map[string]int{}
		for _, name := range of {
			took, _ := x.roundsIn("rounds-" + name)
			want[name] = len(took) + n
		}
		x.until(what, func() error {
			for name, n := range want {
				if took, _ := x.roundsIn("rounds-" + name); len(took) < n {
					return fmt.Errorf("%s: %d of %d", name, len(took), n)
				}
			}
			return nil
		})
	}
	goesTo := func(m int) bool {
		lines := strings.Split(x.logs[0].String(), "\n")
		for _, line := range slices.Backward(lines) {
			if strings.Contains(line, "the calls of this node's clients go to another node") {
				return strings.Contains(line, x.configs[m].NodeID)
			}
		}
		return false
	}
	more("rounds at all three nodes", 3, names...)
	if !goesTo(2) { // B served first
		x.on(3, nil, "touch "+x.dir+"/stop-b")
		x.until("the end of the program at B", func() error {
			if _, all := x.roundsIn("rounds-b"); !all {
				return fmt.Errorf("it runs")
			}
			return nil
		})
		x.cuts(1, wireOff)
		x.until("the calls of A's clients at C", func() error {
			if !goesTo(2) {
				return fmt.Errorf("they go elsewhere")
			}
			return nil
		})
		more("rounds at A and C without B", 2, "a", "c")
		x.heals(1, wireOff)
		x.on(3, nil, "cd "+x.dir+" && rm stop-b && mv rounds-b rounds-b1 && mkdir "+dirs[1]+"/b2 && : >rounds-b && { setsid nohup env ROUND_TIMES=50 python3 rounds.py "+
			dirs[1]+"/b2 "+x.dir+"/stop-b >rounds-b 2>&1 </dev/null & }")
		more("rounds at all three nodes again", 2, names...)
	}

	programs := "$(pgrep -f '^python3 rounds.py')"
	x.on(3, nil, "kill -STOP "+programs+" && for i in $(seq 120); do ps -o stat= -p $(echo "+programs+" | tr ' ' ,) | grep -qv '^T' || exit 0; sleep 1; done; exit 1")
	time.Sleep(5 * time.Second) // the kernel of the client may still write
	if !goesTo(2) {
		t.Fatal("the calls of A's clients do not go to C")
	}
	t.Log("C loses its power")
	x.gone[2] = true
	x.host("cut", 2)
	began := time.Now()
	x.on(3, nil, "kill -CONT "+programs)
	more("a round at A and B without C", 1, "a", "b")
	t.Logf("the clients at A and B went on %v behind the loss of C", time.Since(began).Round(time.Second))
	more("rounds at A and B without C", 5, "a", "b")
	if !goesTo(1) {
		t.Error("A does not say that the calls go to B")
	}
	x.on(3, nil, "touch "+x.dir+"/stop-a "+x.dir+"/stop-b")
	for _, name := range names[:2] {
		x.until("the end of the program at "+name, func() error {
			if took, all := x.roundsIn("rounds-" + name); !all {
				return fmt.Errorf("%d rounds", len(took))
			}
			return nil
		})
		took, _ := x.roundsIn("rounds-" + name)
		t.Logf("%s: %d rounds, and the slowest took %.0f s", name, len(took), slices.Max(took))
	}
	tree := "find . -type f | sort | xargs sha256sum"
	if a, b := string(x.on(3, nil, "cd "+dirs[0]+" && "+tree)), string(x.on(3, nil, "cd "+dirs[1]+" && "+tree)); a != b || strings.Count(a, "\n") < 6 {
		t.Errorf("at A:\n%sat B:\n%s", a, b)
	}
	x.on(3, nil, "umount "+dirs[0]+" "+dirs[1])
}

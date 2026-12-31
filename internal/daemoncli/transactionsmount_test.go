package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func withLabTransactions(c *Config) { c.AllOriginTransactions, c.AllOriginRetention = true, true }

// finds is LOOKUP in the root.
func (x *labMounts) finds(m int, name string) (st uint32, file []byte) {
	x.t.Helper()
	st, body := x.nfs(m, 3, opaque(opaque(nil, x.root), []byte(name)))
	if st == 0 {
		n := int(body[3])
		file = body[4 : 4+n]
	}
	return st, file
}

// mountTransactions is a volume with transactions that is mounted at A and at C.
func mountTransactions(t *testing.T, o serveOptions) (*labMounts, *txnCluster) {
	t.Helper()
	x := newLabMounts(t, withLabTransactions)
	x.settings = record.RunsManifest()
	x.waitsLonger()
	if proofRace {
		x.limit = 10 * time.Minute // for a start on a loaded machine
	}
	x.mounted(o)
	s := &txnCluster{catchUpCluster: x.catchUpCluster, session: txnSession}
	t.Cleanup(func() {
		if t.Failed() {
			s.tells()
		}
	})
	s.register()
	return x, s
}

// comesAgain is what a client hears while the nodes agree on the next start. With -race that takes longer than the minute behind which A says that
// there is no room (part 15 of the transactions, item 5).
func comesAgain(st uint32) bool { return st == nfsJukebox || proofRace && st == nfsNoSpace }

// changesOver is a number of changes that takes n starts, or fewer with -race.
func changesOver(n int) int {
	if proofRace {
		return int(serveViewLimits.Claims) * 5 / 4
	}
	return n * int(serveViewLimits.Claims)
}

const nfsNoSpace = 28

func (x *labMounts) neverOver() {
	x.t.Helper()
	for _, m := range []int{0, 2} {
		if strings.Contains(x.logs[m].String(), labOver) {
			x.t.Errorf("daemon %d calls a good run over", m)
		}
	}
}

// The volume with transactions is mounted at A and at C. More changes than the view has room for, through both mounts, each synced, with transactions
// between them. The mounts see each transaction at once, and the handle of a file that one moved stays good.
func TestAMountGoesWithTransactions(t *testing.T) {
	x, s := mountTransactions(t, txnServeOptions())
	file, name, later := x.create(0, "file"), "file", 0
	for n := range changesOver(3) {
		m, data := n%2*2, "turn "+itoa(n)
		for end := time.Now().Add(max(x.limit, time.Minute)); ; later++ {
			st := x.write(m, file, data)
			if st == 0 {
				break
			}
			if !comesAgain(st) || time.Now().After(end) {
				t.Fatalf("WRITE %d at daemon %d: %d", n, m, st)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if st, got := x.read(2-m, file); st != 0 || !strings.HasPrefix(got, data) {
			t.Fatalf("READ %d at daemon %d: %d %q", n, 2-m, st, got)
		}
		if n%8 != 7 {
			continue
		}
		to := "n" + itoa(n)
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Fatalf("change %d: %+v", n, out)
		}
		for _, m := range []int{0, 2} {
			if st, got := x.finds(m, to); st != 0 || string(got) != string(file) {
				t.Fatalf("LOOKUP of %s at daemon %d: %d", to, m, st)
			}
			if st, _ := x.finds(m, name); st != 2 {
				t.Fatalf("LOOKUP of %s at daemon %d, which is gone: %d", name, m, st)
			}
		}
		name = to
	}
	x.neverOver()
	t.Logf("%d answers to come again", later)
}

// Clients of both mounts write and sync while transactions go on beside them, so a sync meets a transaction at each of its steps. Each answered write
// is there, also behind the next change of the same file.
func TestASyncMeetsTransactions(t *testing.T) {
	x, s := mountTransactions(t, txnServeOptions())
	files := [3][]byte{0: x.create(0, "of A"), 2: x.create(2, "of C")}
	x.create(0, "moved")
	var clients sync.WaitGroup
	stop := make(chan struct{})
	var wrote [3]int
	for _, m := range []int{0, 2} {
		clients.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				data := strings.Repeat(string(rune('a'+n%26)), 100)
				st := x.write(m, files[m], data)
				if comesAgain(st) {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				if st != 0 {
					t.Errorf("WRITE %d at daemon %d: %d", n, m, st)
					return
				}
				if st, got := x.read(m, files[m]); st != 0 || got != data {
					t.Errorf("READ %d at daemon %d: %d %q", n, m, st, got)
					return
				}
				wrote[m]++
			}
		})
	}
	name := "moved"
	for n := range changesOver(2) {
		to := "to" + itoa(n)
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Errorf("transaction %d: %+v", n, out)
			break
		}
		name = to
	}
	close(stop)
	clients.Wait()
	if st, _ := x.finds(2, name); st != 0 || wrote[0] < 10 || wrote[2] < 10 {
		t.Fatalf("LOOKUP %d, %d and %d writes", st, wrote[0], wrote[2])
	}
	x.neverOver()
	t.Logf("%d and %d writes", wrote[0], wrote[2])
}

// C is cut off right behind a sync, whose frame is the last of its journal. That ends the mounts, as without transactions, but not the volume: A and B
// have all of C's frames, so transactions go on over their starts. (B takes no client beside a mount, so nobody reads here.)
func TestTransactionsBehindTheLastSyncOfC(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	next := 0
	o.network = func(_ Config, below transport.Network) transport.Network {
		if next++; next == 3 { // they start in order
			return cutNet{below, mark}
		}
		return below
	}
	x, s := mountTransactions(t, o)
	file := x.create(2, "file")
	for n := range 10 {
		if st := x.write(2, file, "turn "+itoa(n)); st != 0 {
			t.Fatalf("WRITE: %d", st)
		}
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	name := "file"
	for n := range changesOver(2) {
		to := "to" + itoa(n)
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Fatalf("transaction %d without C: %+v", n, out)
		}
		name = to
	}
}

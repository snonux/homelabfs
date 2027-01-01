package daemoncli

import (
	"encoding/binary"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of files that end with their last name beside transactions (r15), as a client of each mount sees it. A program writes through the
// handle of a file again and again while a transaction replaces that file: each write is done or hears STALE, and none lands in the new file.
// A file with a second name does not end, and its handle stays good at both mounts.
func TestReviewNamelessHandlesOfReplacedFiles(t *testing.T) {
	x := newLabMounts(t, withLabTransactions, func(c *Config) { c.AllOriginNamelessEnd = true })
	x.settings = record.RunsNamelessManifest()
	x.waitsLonger()
	x.mounted(txnServeOptions())
	s := &txnCluster{catchUpCluster: x.catchUpCluster, session: txnSession, replacement: fsapi.Replace}
	s.register()
	put := func(m int, file []byte, data string) {
		t.Helper()
		if later := x.untilRoom("WRITE", func() uint32 { return x.write(m, file, data) }); later > 0 {
			t.Logf("%d answers to come again", later)
		}
	}
	document := x.create(0, "document")
	put(0, document, "first")
	met := 0
	rpcs := [2]*rpcClient{dialRPC(t, x.configs[0].AllOriginNFSLabListen), dialRPC(t, x.configs[2].AllOriginNFSLabListen)}
	for n := range 12 {
		next := x.create(n%2*2, "tmp")
		put(n%2*2, next, "new "+itoa(n))
		linked := n%3 == 2
		if linked {
			x.untilRoom("LINK", func() uint32 {
				st, _ := x.nfs(2, 15, append(opaque(nil, document), opaque(opaque(nil, x.root), []byte("kept"+itoa(n)))...))
				return st
			})
		}
		stop := make(chan struct{})
		var writers sync.WaitGroup
		var stale [2]int
		for i, m := range []int{0, 2} {
			rpc := rpcs[i]
			args := opaque(be32(be32(be32(be32(opaque(nil, document), 0), 0), 3), 2), []byte("old"))
			writers.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					_ = rpc.conn.SetDeadline(time.Now().Add(time.Minute))
					body, err := rpc.call(100003, 3, 7, args)
					if err != nil || len(body) < 4 {
						t.Errorf("WRITE at daemon %d: %v", m, err)
						return
					}
					switch st := binary.BigEndian.Uint32(body); {
					case st == 70:
						stale[i]++
					case st != 0 && !comesAgain(st), st == 0 && stale[i] > 0:
						t.Errorf("WRITE at daemon %d: %d, behind %d times STALE", m, st, stale[i])
						return
					}
				}
			})
		}
		if out := s.rename("tmp", "document"); out.State != fsapi.Committed {
			t.Fatalf("round %d: %+v", n, out)
		}
		for _, m := range []int{0, 2} {
			st, _ := x.read(m, document)
			if want := map[bool]uint32{true: 0, false: 70}[linked]; st != want {
				t.Errorf("round %d: READ of the old file at daemon %d: %d, and not %d", n, m, st, want)
			}
			if st, file := x.finds(m, "document"); st != 0 || string(file) != string(next) {
				t.Errorf("round %d: daemon %d finds another file: %d", n, m, st)
			}
		}
		time.Sleep(50 * time.Millisecond)
		close(stop)
		writers.Wait()
		if linked && stale != [2]int{} || !linked && (stale[0] == 0 || stale[1] == 0) {
			t.Errorf("round %d, with another name %t: STALE %v times", n, linked, stale)
		}
		met += stale[0] + stale[1]
		for _, m := range []int{0, 2} {
			if st, got := x.read(m, next); st != 0 || !strings.HasPrefix(got, "new "+itoa(n)) {
				t.Errorf("round %d: the new file at daemon %d: %d %q", n, m, st, got)
			}
		}
		document = next
	}
	x.neverOver()
	t.Logf("%d writes heard STALE", met)
}

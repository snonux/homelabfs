//go:build linux

package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const cuts9m = 6

// C is cut off while its client writes and syncs, at any moment. Either transactions go on, or A's status says who holds them up. Once the network is
// back they go on, and so does the client of C, whose call that was under way is done once. A client of A has an error, as without transactions.
func TestReview9mCutInASync(t *testing.T) {
	stuck := 0
	for n := range cuts9m {
		t.Run(itoa(n), func(t *testing.T) {
			mark := filepath.Join(t.TempDir(), "cut")
			o := txnServeOptions()
			cutThird9m(&o, 2, mark)
			x, s := mountTransactions(t, o)
			file := x.create(2, "file")
			x.create(0, "a")
			stop, done, last := make(chan struct{}), make(chan error, 1), 0
			go func() {
				for i := 0; ; i++ {
					select {
					case <-stop:
						done <- nil
						return
					default:
					}
					st := x.write(2, file, strings.Repeat("w", 100+i))
					if st == 0 {
						for st = nfsJukebox; comesAgain(st); { // a second time would be NFS3ERR_EXIST
							st, _ = x.nfs(2, 9, append(opaque(opaque(nil, x.root), []byte("d"+itoa(i))), make([]byte, 6*4)...))
						}
					}
					switch {
					case comesAgain(st):
						time.Sleep(20 * time.Millisecond)
						i--
					case st != 0:
						done <- errors.New("WRITE or MKDIR " + itoa(i) + ": " + itoa(int(st)))
						return
					default:
						last = i
					}
				}
			}()
			time.Sleep(100*time.Millisecond + time.Duration(n)*7*time.Millisecond)
			if err := os.WriteFile(mark, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			s.number++
			q := s.request(s.number, "a", "b")
			var out fsapi.TransactionOutcome
			for end := time.Now().Add(7 * time.Second); out.State != fsapi.Committed && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				out = waitFor(s, s.service().Execute(q))
			}
			if out.State != fsapi.Committed {
				stuck++
				if word := s.serves[0].node.Replication().SlotWait(); word == nil {
					t.Error("no transaction is taken, and the status says nothing")
				} else {
					t.Log(word)
				}
			}
			if err := os.Remove(mark); err != nil {
				t.Fatal(err)
			}
			s.await("a transaction with the network back", func() bool {
				out = waitFor(s, s.service().Execute(q))
				return out.State == fsapi.Committed
			})
			close(stop)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if st, got := x.read(2, file); st != 0 || len(got) != 100+last {
				t.Fatalf("READ %d: %d bytes instead of %d", st, len(got), 100+last)
			}
			if st := x.write(0, file, "of A"); st != 5 {
				t.Fatalf("a WRITE at A, whose mount ended: %d", st)
			}
			if a, c := s.logs[0].String(), s.logs[2].String(); !strings.Contains(a, labOutlived) || strings.Contains(a+c, labOver) || strings.Contains(c, labOutlived) {
				t.Error("not only the export of A is over")
			}
		})
	}
	t.Logf("%d of %d cuts stopped the volume", stuck, cuts9m)
}

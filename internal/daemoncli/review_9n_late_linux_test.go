//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A client of A writes, C falls off the network, and the client hears an error. It goes to C, as its log says, and writes the file again: that is
// answered. What it was told to have failed may not come over that later on.
func TestReview9nACallOfALandsBehindALaterOne(t *testing.T) {
	late, met := 0, 0
	for n := range 14 {
		t.Run(itoa(n), func(t *testing.T) {
			mark := filepath.Join(t.TempDir(), "cut")
			o := txnServeOptions()
			cutThird9m(&o, 2, mark)
			x, _ := mountTransactions(t, o)
			file := x.create(2, "file")
			told := make(chan uint32, 1)
			go func() { told <- x.write(0, file, "old") }()
			time.Sleep(time.Duration(n) * 400 * time.Microsecond)
			if err := os.WriteFile(mark, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			st := <-told
			if st != 5 {
				t.Logf("A's client was answered %d", st)
				return
			}
			met++
			if err := os.Remove(mark); err != nil {
				t.Fatal(err)
			}
			x.untilRoom("the later WRITE", func() uint32 { return x.write(2, file, "new") })
			if st, got := x.read(2, file); st != 0 || got != "new" {
				t.Fatal(st, got)
			}
			for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if st, got := x.read(2, file); st != 0 || got != "new" {
					late++
					t.Logf("the answered WRITE is gone: %d %q", st, got)
					return
				}
			}
		})
	}
	t.Logf("%d of %d calls of A that failed came over a later answered one", late, met)
	if late > 0 {
		t.Error("a WRITE that its client was told to have failed replaced a later one that was answered")
	}
}

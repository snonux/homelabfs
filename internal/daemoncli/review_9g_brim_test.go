package daemoncli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// nearlyFull9g fills the volume until no create goes, and removes some files again: about 2 to 3 KiB are free then, without receipts.
func nearlyFull9g(t *testing.T, removed int) (*txnCluster, fsapi.ObjectID) {
	t.Helper()
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	long := func(n int) string { return "f" + itoa(n) + strings.Repeat("x", 170) }
	s.file(1, "f1", "1")
	s.file(1, "steady", "1")
	files := 0
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
		if _, err := s.call(1, clientRoot, createCommand(s.root(1), long(files))); err != nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		files++
		end = time.Now().Add(4 * time.Second)
	}
	for n := range removed {
		s.await("a file to go", func() bool {
			_, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Unlink, Parent: s.root(1), Name: long(n)})
			return err == nil
		})
	}
	time.Sleep(1500 * time.Millisecond)
	t.Logf("%d files, %d of them removed", files, removed)
	return s, s.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(2), Name: "steady"}).Attr.Object
}

// starts9g counts the starts that A made so far, by the highest number of their files.
func (s *txnCluster) starts9g() (n int) {
	_ = filepath.WalkDir(filepath.Dir(configName(s.configs[0])), func(name string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && strings.HasSuffix(name, ".kept") && strings.Contains(name, "digests") {
			n++
		}
		return nil
	})
	return n
}

// Renames that fit, one behind the other, beside a client that writes one byte again and again, and alone. How many go in fifteen seconds? With the race
// detector, and other tests beside it, that says little of the product: there ten of them have to go in the end.
func TestReview9gRenamesNearTheBrim(t *testing.T) {
	s, file := nearlyFull9g(t, 3)
	at, pause, again := "f1", 250*time.Millisecond, 20*time.Millisecond
	if v, err := time.ParseDuration(os.Getenv("R9G")); err == nil {
		again = v
	}
	for _, writes := range []bool{false, true} {
		stop, done := make(chan struct{}), make(chan [2]int, 1)
		go func() {
			var n [2]int
			for writes {
				select {
				case <-stop:
					done <- n
					return
				case <-time.After(pause):
				}
				if _, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")}); err == nil {
					n[0]++
				} else {
					n[1]++
				}
			}
			done <- n
		}()
		went, refused, longest := 0, map[string]int{}, time.Duration(0)
		for began := time.Now(); time.Since(began) < 15*time.Second || proofRace && went < 10 && time.Since(began) < 20*time.Minute; {
			s.number++
			to := "g" + itoa(int(s.number%10))
			q, asked := s.request(s.number, at, to), time.Now()
			for {
				out := waitFor(s, s.service().Execute(q))
				if out.State == fsapi.Committed {
					at = to
					went++
				} else {
					refused[itoa(int(out.State))+"/"+itoa(int(out.Code))]++
				}
				if out.Claimed || out.Code != fsapi.AuthorityUnavailable || time.Since(asked) > 20*time.Second {
					break
				}
				time.Sleep(again)
			}
			longest = max(longest, time.Since(asked))
		}
		close(stop)
		n := <-done
		t.Logf("writes beside %v: %d renames went, the longest took %v, refused %v; %d writes went, %d not; starts %d", writes, went, longest, refused, n[0], n[1], s.starts9g())
		if went < 10 {
			t.Errorf("writes beside %v: only %d renames, which all fit, in the time", writes, went)
		}
	}
	s.stop()
}

// A write that goes only while the volume is quiet, beside a client that writes one byte four times a second: the one byte's receipts are always in
// its way. Does it ever get an end?
func TestReview9gALargeWriteBesideSmallOnes(t *testing.T) {
	s, file := nearlyFull9g(t, 3)
	large := s.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(2), Name: "f1"}).Attr.Object
	write := func(size int) error {
		_, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: large, Data: []byte(strings.Repeat("L", size))})
		return err
	}
	size := 4500
	for ; size > 0; size -= 100 {
		err := write(size)
		for end := time.Now().Add(3 * time.Second); err != nil && !errors.Is(err, fsapi.NoSpace) && time.Now().Before(end); err = write(size) {
			time.Sleep(50 * time.Millisecond)
		}
		if err == nil {
			break
		}
	}
	s.await("the file to be small again", func() bool {
		_, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Truncate, Object: large, Size: 1})
		return err == nil
	})
	time.Sleep(2 * time.Second)
	stop, done := make(chan struct{}), make(chan int, 1)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				done <- n
				return
			case <-time.After(250 * time.Millisecond):
			}
			if _, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")}); err == nil {
				n++
			}
		}
	}()
	time.Sleep(time.Second)
	said, went, began := map[string]int{}, false, time.Now()
	for !went && time.Since(began) < 40*time.Second {
		if err := write(size); err != nil {
			said[err.Error()]++
			time.Sleep(200 * time.Millisecond)
		} else {
			went = true
		}
	}
	close(stop)
	t.Logf("%d bytes: went %v in %v, refused before %v; %d small writes went", size, went, time.Since(began), said, <-done)
	if !went && said[fsapi.NoSpace.Error()] == 0 {
		t.Errorf("a write was told to try again for %v, and nothing else", time.Since(began))
	}
	s.stop()
}

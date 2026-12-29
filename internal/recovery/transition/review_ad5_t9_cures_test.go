//go:build linux || freebsd

package transition

// Second part of the review of T9a and T9b: the lock of a log, on real directories.

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func osStore(t testing.TB, root string) (*vfs.OS, *Store) {
	t.Helper()
	disk, err := vfs.NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	s, err := NewStore(disk, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	return disk, s
}

// Two Stores with a root of their own begin at the same moment. One has the volume, and its log is whole.
func TestReviewT9TwoStoresAtOnceOnARealDisk(t *testing.T) {
	for range 60 {
		root := t.TempDir()
		ids := []record.UUID{testAttempt, fill[record.UUID](0x21)}
		h := testHeader(TriggerSequencer)
		h.Members = h.Members[:1]
		_, a := osStore(t, root)
		_, b := osStore(t, root)
		var wg sync.WaitGroup
		var errs [2]error
		begin := make(chan struct{})
		for i, s := range []*Store{a, b} {
			wg.Go(func() {
				<-begin
				_, errs[i] = s.Create(t.Context(), ids[i], launch1, h)
			})
		}
		close(begin)
		wg.Wait()
		_, fresh := osStore(t, root)
		by, ok, err := fresh.Owner(t.Context(), h.Members[0])
		if err != nil {
			t.Fatal(err, errs)
		}
		if errs[0] == nil && errs[1] == nil {
			t.Fatal("both have the volume")
		}
		for i := range errs {
			if errs[i] == nil && (!ok || by != ids[i]) {
				t.Fatalf("%v was told that it has the volume, and %v has it", ids[i], by)
			}
		}
	}
}

// Another process holds the lock and hangs: a write is refused at once, and nothing is written. It is killed: the next one goes on.
func TestReviewT9AHolderThatHangsAndIsKilled(t *testing.T) {
	if root := os.Getenv("REVIEW_T9_HOLD"); root != "" {
		disk, err := vfs.NewOS(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := disk.LockDir(t.Context(), os.Getenv("REVIEW_T9_DIR")); err != nil {
			t.Fatal(err)
		}
		_, _ = os.Stdout.WriteString("held\n")
		select {}
	}
	root := t.TempDir()
	_, s := osStore(t, root)
	l, err := s.Create(t.Context(), testAttempt, launch1, testHeader(TriggerSequencer))
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestReviewT9AHolderThatHangsAndIsKilled$")
	child.Env = append(os.Environ(), "REVIEW_T9_HOLD="+root, "REVIEW_T9_DIR="+l.dir)
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatal(line, err)
	}
	if err := l.commit(t.Context(), Record{Type: TypeIntent, Step: 17}); !errors.Is(err, vfs.ErrLocked) {
		t.Fatal(err)
	}
	if l, err = s.Load(t.Context(), testAttempt, launch1); err != nil || len(l.Records()) != 1 {
		t.Fatal(err)
	}
	_ = child.Process.Kill()
	_ = child.Wait()
	if err := l.commit(t.Context(), Record{Type: TypeIntent, Step: 17}); err != nil {
		t.Fatal(err)
	}
}

//go:build linux

package daemoncli

import (
	"encoding/binary"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// The disk of A hangs, and A keeps its sessions. A client at C waits for a change. The daemon at C has to come to an end all the same.
func TestReviewMountDaemonStopsWhileTheDiskOfAHangs(t *testing.T) {
	l := newMountLab(t, false, &atomic.Bool{}, &atomic.Bool{})
	one := l.mountAt(2, "one")
	if one.ask("MKDIR", 9, append(dirop(one.root, "before"), make([]byte, 24)...)) == nil {
		t.Fatal("no change at all")
	}
	j, err := l.serves[0].roles.Journals.(*normalnode.SharedJournals).Journal(t.Context(), l.own(0))
	if err != nil {
		t.Fatal(err)
	}
	held, free := make(chan struct{}), make(chan struct{})
	go func() { _ = j.Exclusive(t.Context(), func() error { close(held); <-free; return nil }) }() // as a sync that does not return
	<-held
	told := make(chan struct{})
	began := time.Now()
	go func() {
		defer close(told)
		_ = one.rpc.conn.SetDeadline(time.Now().Add(3 * time.Minute))
		body, err := one.rpc.call(100003, 3, 9, append(dirop(one.root, "during"), make([]byte, 24)...))
		if err == nil && len(body) >= 4 {
			t.Logf("the MKDIR: status %d after %v", binary.BigEndian.Uint32(body), time.Since(began))
		} else {
			t.Logf("the MKDIR: %v after %v", err, time.Since(began))
		}
	}()
	time.Sleep(12 * time.Second) // more than labReplyTimeout, the bound without the key
	t.Logf("C lost its session with A: %v", strings.Contains(l.logs[2].String(), "no session with a leading node"))
	l.cancels[2]()
	stopped, ended := time.Now(), false
	select {
	case err := <-l.done[2]:
		ended = true
		t.Logf("daemon C ended after %v: %v", time.Since(stopped), err)
	case <-time.After(40 * time.Second):
		t.Errorf("daemon C still runs %v after its stop", time.Since(stopped))
	}
	close(free)
	if !ended {
		_ = <-l.done[2]
		t.Logf("daemon C ended after %v, once the disk of A answered", time.Since(stopped))
	}
	l.done[2] = nil
	<-told
}

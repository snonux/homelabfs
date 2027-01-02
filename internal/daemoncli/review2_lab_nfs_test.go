package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// Second review of the lab export: 0cbebd1.

func rv2Told(x *labExports, m int) bool { return strings.Contains(x.logs[m].String(), labOver) }

// rv2OnDisk reports whether the journal files of node m hold data.
func rv2OnDisk(t *testing.T, x *labExports, m int, data string) bool {
	t.Helper()
	found := false
	_ = filepath.WalkDir(x.configs[m].ControlDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		found = found || err == nil && bytes.Contains(b, []byte(data))
		return nil
	})
	return found
}

// C (or its disk) hangs inside a step of A while its process, its sockets and
// so its PINGs live on. A's client gets an answer, and A says that the run is over.
func TestReview2HungStepAtC(t *testing.T) {
	x := rlnShort(t) // transport limit 2 s
	var xid uint32
	a := rlnNew(t, x.conn[0], &xid)
	fh := a.create("file")
	gate, err := x.serves[2].node.Client().LabOrigin()
	if err != nil {
		t.Fatal(err)
	}
	mu := rv2Mutex(gate)
	mu.Lock()
	done := make(chan error, 1)
	began := time.Now()
	go func() {
		_, _, err := a.ask(100003, 7, rlnWrite(fh, 0, []byte("held")))
		done <- err
	}()
	select {
	case err := <-done:
		t.Logf("A answers after %v (%v)", time.Since(began), err)
	case <-time.After(4 * labReplyTimeout):
		t.Errorf("no answer from A after %v", time.Since(began))
	}
	_ = x.conn[0].Close() // the client gives up
	time.Sleep(3 * time.Second)
	if !rv2Told(x, 0) { // C cannot say anything while it hangs
		t.Error("A does not say that the run is over")
	}
	began = time.Now()
	err = x.end(0)
	t.Logf("A stops after %v: %v", time.Since(began), err)
	mu.Unlock()
}

func rv2Mutex(l *normalnode.LabOrigin) *sync.Mutex {
	return (*sync.Mutex)(unsafe.Pointer(reflect.ValueOf(l).Elem().FieldByName("mu").UnsafeAddr()))
}

// A client that finished confirms its last answer and goes at once, without
// reading the word about the confirmation. That is no end in doubt.
func TestReview2ClientLeavesAfterItsLastReceipt(t *testing.T) {
	for _, m := range []int{0, 2} {
		x, a, c := rlnPair(t)
		r := map[int]*rlnClient{0: a, 2: c}[m]
		fh := r.create("file")
		b, _, err := r.ask(100003, 7, rlnWrite(fh, 0, []byte("the last")))
		if err != nil || b[3] != 0 {
			t.Fatal(b, err)
		}
		// the receipt, and gone
		rec := rv2Receipt(r, xidOf(r), b)
		if _, err := r.conn.Write(rec); err != nil {
			t.Fatal(err)
		}
		_ = r.conn.Close()
		time.Sleep(1500 * time.Millisecond)
		if rv2Told(x, 0) || rv2Told(x, 2) {
			t.Errorf("client at %d: over; A %v, C %v", m, rv2Told(x, 0), rv2Told(x, 2))
		}
		other := map[int]*rlnClient{0: c, 2: a}[m]
		st, d, err := other.call(100003, 6, rlnRead(fh, 0, 16))
		if err != nil || st != 0 || !bytes.Contains(d, []byte("the last")) {
			t.Errorf("client at %d: the other end reads %d %v", m, st, err)
		}
		for _, n := range []int{m, 2 - m} {
			began := time.Now()
			err := x.end(n)
			t.Logf("daemon %d stops after %v: %v", n, time.Since(began), err)
		}
	}
}

func xidOf(r *rlnClient) uint32 { return *r.xid }

// What the client was told is on A's disk too, after the run has ended at once
// behind it: C closes the session on which that copy travels.
func TestReview2CopyAtAAfterTheEnd(t *testing.T) {
	for _, lost := range []bool{false, true} {
		x, a, c := rlnPair(t)
		_ = a
		fh := c.create("file")
		const mark = "rv2-confirmed-mark"
		if st, _, err := c.call(100003, 7, rlnWrite(fh, 0, []byte(mark))); err != nil || st != 0 {
			t.Fatal(st, err)
		}
		began := time.Now()
		if lost {
			if _, _, err := c.ask(100003, 1, rlnOpaque(fh)); err != nil { // a read, unconfirmed
				t.Fatal(err)
			}
			_ = x.conn[2].Close()
		}
		for time.Since(began) < 8*time.Second && !rv2OnDisk(t, x, 0, mark) {
			time.Sleep(10 * time.Millisecond)
		}
		t.Logf("lost %v: on A's disk %v after %v, on C's %v, on B's %v; over: A %v C %v", lost, rv2OnDisk(t, x, 0, mark), time.Since(began),
			rv2OnDisk(t, x, 2, mark), rv2OnDisk(t, x, 1, mark), rv2Told(x, 0), rv2Told(x, 2))
		if !rv2OnDisk(t, x, 0, mark) {
			t.Error("not on A's disk")
		}
		for _, m := range []int{2, 0} {
			t.Logf("daemon %d: %v", m, x.end(m))
		}
	}
}

func rv2Receipt(r *rlnClient, xid uint32, body []byte) []byte {
	r.priv++
	raw := append(rlnWords(xid, 1, 0, 0, 0, 0), body...)
	sum := sha256.Sum256(raw)
	msg := append(rlnWords(1<<31|r.priv, 0, 2, 0x40004d31, 1, 1, 0, 0, 0, 0, xid), sum[:]...)
	return append(rlnWords(1<<31|uint32(len(msg))), msg...)
}

// The front end of one node reports that its listener failed: both ends say so,
// a call at the other end gets an error, and both stop in time.
func TestReview2ListenerFailsWhileServing(t *testing.T) {
	for _, m := range []int{0, 2} {
		x, a, c := rlnPair(t)
		fh := c.create("file")
		l := x.serves[m].lab
		l.mu.Lock()
		l.served <- net.ErrClosed
		l.mu.Unlock()
		x.await("both ends' word", func() bool { return rv2Told(x, 0) && rv2Told(x, 2) })
		// The true end comes too when the daemon stops. With room for one, close, which puts back what it took, would wait for ever.
		l.mu.Lock()
		first := l.served
		l.served = make(chan error, 2)
		l.served <- <-first
		l.mu.Unlock()
		for _, r := range []*rlnClient{a, c} {
			if st, _, err := r.call(100003, 7, rlnWrite(fh, 0, []byte("late"))); err == nil || st == 0 {
				t.Errorf("a WRITE after the end: %d %v", st, err)
			}
		}
		if n := strings.Count(x.logs[m].String(), labOver); n != 1 {
			t.Errorf("node %d says it %d times", m, n)
		}
		for _, n := range []int{m, 2 - m} {
			began := time.Now()
			err := x.end(n)
			if err == nil || time.Since(began) > 5*time.Second {
				t.Errorf("daemon %d: %v after %v", n, err, time.Since(began))
			}
		}
	}
}

package daemoncli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Tests of the independent review of 9d5, slice 1, over real daemons.

func r9Trials(t *testing.T, n int) int {
	t.Helper()
	if v, err := strconv.Atoi(os.Getenv("R9TRIALS")); err == nil {
		return v
	}
	return n
}

// r9Write is one WRITE at daemon m that waits at most d.
func (s *catchUpCluster) r9Write(m int, file fsapi.ObjectID, d time.Duration) string {
	request := fsapi.NewRequest(clientRoot)
	c := fsapi.Command{Operation: fsapi.Write, Mount: uuidN(7), Object: file, Data: []byte("x")}
	if err := s.serves[m].node.Client().Dispatch(s.t.Context(), request, c); err != nil {
		var code fsapi.Errno
		errors.As(err, &code)
		return "refused " + code.Error()
	}
	done := make(chan fsapi.Result, 1)
	go func() { r, _ := request.Completion().Wait(s.t.Context()); done <- r }()
	select {
	case r := <-done:
		if r.Code == fsapi.OK {
			return "ok"
		}
		return r.Code.Error()
	case <-time.After(d):
		return "waits"
	}
}

// Writers on B and C (or on C alone) write without a pause, and C stops at a
// random moment. How is B's write in flight answered, and can B go on?
func TestR9d5WriterStops(t *testing.T) {
	for _, busyB := range []bool{true, false} {
		tally := map[string]int{}
		for i := range r9Trials(t, 6) {
			s := newClientCluster(t)
			s.run(retentionServeOptions)
			file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
			var stop atomic.Bool
			var wg sync.WaitGroup
			var bs, took []string
			wg.Go(func() {
				for !stop.Load() {
					began := time.Now()
					if s.r9Write(2, file, 3*time.Second) != "ok" {
						return
					}
					took = append(took, time.Since(began).Round(time.Millisecond).String())
				}
			})
			if busyB {
				wg.Go(func() {
					for !stop.Load() {
						bs = append(bs, s.r9Write(1, file, 3*time.Second))
						if bs[len(bs)-1] != "ok" {
							return
						}
					}
				})
			}
			time.Sleep(time.Duration(150+37*i%100) * time.Millisecond)
			stop.Store(true)
			s.stopOne(2)
			wg.Wait()
			slices.Sort(took)
			last := "-"
			if len(bs) > 0 {
				last = bs[len(bs)-1]
			}
			after := s.r9Write(1, file, 3*time.Second)
			if len(took) > 0 {
				t.Logf("C wrote %d (median %s), B wrote %d; B in flight: %s; B after: %s; A: %v", len(took), took[len(took)/2], len(bs), last, after, s.serves[0].node.Carrier().LastError())
			}
			tally[fmt.Sprintf("in flight %s, after %s", last, after)]++
			s.stop()
		}
		t.Logf("B busy %v: %v", busyB, tally)
	}
}

// Denied requests keep their room in O's stream: how many refused CREATEs until
// every write of the node is refused?
func TestR9d5DenialsUseUpRoom(t *testing.T) {
	s := newClientCluster(t)
	opts := retentionServeOptions
	opts.timeout = time.Minute
	s.run(opts)
	root := s.root(2)
	file := s.must(2, createCommand(root, "file")).Attr.Object
	for n := 1; n <= 3000; n++ {
		_, err := s.call(2, clientRoot, createCommand(root, "file"))
		if errors.Is(err, fsapi.Exists) {
			continue
		}
		t.Logf("denied CREATE %d: %v", n, err)
		break
	}
	_, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("x")})
	t.Logf("then a write at C: %v", err)
	_, err = s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("x")})
	t.Logf("and at B: %v", err)
}

// Reads open and release a handle of A's view each; so does every WRITE's plan.
func TestR9d5ManyReads(t *testing.T) {
	s := newClientCluster(t)
	opts := retentionServeOptions
	opts.timeout = time.Minute
	s.run(opts)
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("data")})
	for range 2000 {
		if r := s.must(2, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 10}); string(r.Data) != "data" {
			t.Fatalf("%q", r.Data)
		}
	}
	s.must(1, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("DATA")})
	if r := s.must(2, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 10}); string(r.Data) != "DATA" {
		t.Fatalf("%q", r.Data)
	}
}

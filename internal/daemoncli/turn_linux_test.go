//go:build linux

package daemoncli

import (
	"runtime"
	"strings"
	"sync"
	"testing"
)

// Three daemons, an etcd and clients keep more than one CPU busy under the race detector. The tests that have them are
// parallel, as they wait a lot, but with one for each CPU a plan or a write takes longer than the product gives it. So
// half as many run at once.
var turnsTaken = struct {
	sync.Mutex
	free  *sync.Cond
	names map[string]bool // of the tests that have a place
}{names: map[string]bool{}}

func init() { turnsTaken.free = sync.NewCond(&turnsTaken.Mutex) }

// takesTurn waits for a place and keeps it until the test has cleaned up. It comes before anything that the test starts or
// measures. Within a test that has a place, also in its subtests, it does nothing: it could wait for its own test then.
func takesTurn(t *testing.T) {
	t.Helper()
	x := &turnsTaken
	x.Lock()
	defer x.Unlock()
	for name := t.Name(); ; {
		if x.names[name] {
			return
		}
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			break
		}
		name = name[:i]
	}
	for len(x.names) >= max(1, runtime.GOMAXPROCS(0)/2) {
		x.free.Wait()
	}
	x.names[t.Name()] = true
	t.Cleanup(func() {
		x.Lock()
		defer x.Unlock()
		delete(x.names, t.Name())
		x.free.Signal()
	})
}

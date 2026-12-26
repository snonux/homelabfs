package fsservice

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The last complete verification meets what no reading before it met, and none after it (task 6m5,
// condition C1 of the review): the start is refused, and on the commit path the service stops.

// A last frame that is right in itself, and not the one that was applied. The readings that compare
// nothing with the history pass it, as they always did; the last one, which pins what is served, does not.
func TestTheLastCheckOfAStartComparesWithTheHistory(t *testing.T) {
	for _, m := range turnModes {
		t.Run(m.name, func(t *testing.T) {
			x := turnedVolume(t, m)
			other, refused := x.damages()[2], 0
			for n := int64(1); n <= mostOpenings; n++ {
				src, err := x.turn(other, n, n)
				if err != nil && strings.Contains(err.Error(), "differs from the applied history") {
					refused++
				}
				if src.opened.Load() < n {
					break
				}
			}
			if refused != 1 {
				t.Fatalf("the last reading refused another frame than was applied %d times, want once", refused)
			}
		})
	}
}

// commitTurned is a service whose next commit verifies everything anew, over a disk that answers
// so when the tail is read for the last time.
func commitTurned(t *testing.T, which int) (*turningSource, fsapi.Result) {
	t.Helper()
	x := &turning{setup(t, "os"), turnModes[0]}
	src := &turningSource{Filesystem: x.c.Source, from: never, to: never}
	x.c.Source = src
	x.start()
	h := x.create(x.c.Storage.Root, "f").Handle
	for i := range 40 {
		x.writeCommit(h, i)
	}
	x.service.stopPrefixCheck() // it reads the same files
	tail := &x.service.tail
	tail.mu.Lock()
	tail.cursor.Invalidate()
	tail.stage = func(at string) error {
		if at == "read-back" && src.name == "" {
			d := x.damages()[which]
			src.opened.Store(0)
			src.name, src.whole, src.fail, src.from, src.to = d.name, d.raw, d.fail, 1, 1
		}
		return nil
	}
	tail.mu.Unlock()
	r := x.request(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("after")})
	if err := x.service.Close(); err != nil {
		t.Log(err)
	}
	return src, r
}

func TestTheLastCheckOfACommit(t *testing.T) {
	for i, name := range []string{"an I/O error", "a wrong checksum", "another frame than was applied"} {
		t.Run(name, func(t *testing.T) {
			src, r := commitTurned(t, i)
			if src.hits.Load() == 0 || r.Code == 0 {
				t.Fatalf("%d reads met it, and the command got %v", src.hits.Load(), r.Code)
			}
		})
	}
}

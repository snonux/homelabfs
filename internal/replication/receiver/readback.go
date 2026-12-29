package receiver

import (
	"sync"
	"time"
)

// InstalledRecheck is for how long a complete readback of an installed checkpoint counts for
// those who ask at each step. A checkpoint can be a GiB, and a step comes each second.
const InstalledRecheck = 10 * time.Minute

// InstalledReadback remembers for one disk which installed checkpoint was read whole last, and
// when. It is in RAM only. Two things rest on it: that B's copies of the other nodes' frames
// may go, for the checkpoint has them, and that nothing is left to install.
//
//   - Another checkpoint, another install, an Open and a new lifetime read every byte before
//     they credit the first frame.
//   - Damage behind a readback is found by the next one, InstalledRecheck later at most. Until
//     then the frames that the checkpoint covers count as covered. A trim right behind a
//     readback has the same gap: no readback says what the disk does afterwards.
//   - After any error nothing is remembered, so nothing is credited before a whole readback.
//
// The zero value is ready. A nil one remembers nothing.
type InstalledReadback struct {
	// Now is the clock, nil for time.Now. Only tests set it, before the first use.
	Now func() time.Time

	mu    sync.Mutex
	dir   string    // the install root that was read whole, "" for none
	at    time.Time // when that readback began
	drops uint64    // calls of forget
}

func (b *InstalledReadback) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// within reports whether a readback of dir began less than limit ago.
func (b *InstalledReadback) within(dir string, limit time.Duration) bool {
	if b == nil || limit <= 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	age := b.now().Sub(b.at)
	return b.dir == dir && age >= 0 && age < limit
}

// begin starts a readback of dir. The caller calls whole once every byte was right. That
// counts only if no other reader found an error meanwhile.
func (b *InstalledReadback) begin(dir string) (whole func()) {
	if b == nil {
		return func() {}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at, drops := b.now(), b.drops
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.drops == drops {
			b.dir, b.at = dir, at
		}
	}
}

func (b *InstalledReadback) forget() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dir = ""
	b.drops++
}

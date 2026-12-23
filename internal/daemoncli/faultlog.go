package daemoncli

import (
	"crypto/sha256"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const (
	// faultRepeat is how long a lasting fault is silent before it is logged
	// again.
	faultRepeat = time.Hour
	// maxFaultTexts bounds the different errors one fault logs in that time.
	// A fault can alternate between a few causes, and an error can name a
	// port that differs in every try.
	maxFaultTexts = 4
	// maxFaults bounds the memories. Beyond it a peer's failures go to one
	// memory for each operation.
	maxFaults = 64
)

// faultLog logs the failures of operations that are retried without end. It
// has one memory for each operation and peer, from the first failure until the
// operation succeeds there. Each error is logged when it is new in this memory
// and again after faultRepeat if it still occurs, with the number of failures
// that were not logged in between. It is safe for concurrent use.
type faultLog struct {
	log func(op string, peer fsapi.UUID, err error, suppressed int)
	now func() time.Time

	mu     sync.Mutex
	faults map[faultKey]*fault
}

type faultKey struct {
	op   string
	peer fsapi.UUID // zero: the operation has no peer, or shares its memory
}

type fault struct {
	since      time.Time // of texts
	texts      map[[sha256.Size]byte]struct{}
	suppressed int
}

func newFaultLog(now func() time.Time, log func(op string, peer fsapi.UUID, err error, suppressed int)) *faultLog {
	return &faultLog{log: log, now: now, faults: map[faultKey]*fault{}}
}

// report takes the result of one try of op with peer; the zero peer is none. A
// nil err is a success, and the next failure is a new fault.
func (l *faultLog) report(op string, peer fsapi.UUID, err error) {
	key := faultKey{op, peer}
	if err == nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.faults, key)
		return
	}
	if suppressed, ok := l.failed(key, sha256.Sum256([]byte(err.Error()))); ok {
		l.log(op, peer, err, suppressed)
	}
}

// suppressedAttr adds the number of failures that were not logged, if any, under
// the name that limitedLog uses too.
func suppressedAttr(attrs []any, suppressed int) []any {
	if suppressed == 0 {
		return attrs
	}
	return append(attrs, "suppressed_before", suppressed)
}

// failed notes one failure and reports whether to log it, and how many were
// not logged since the last line.
func (l *faultLog) failed(key faultKey, text [sha256.Size]byte) (suppressed int, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.faults[key]
	if f == nil && len(l.faults) >= maxFaults {
		// No room: the operation's peers beyond the bound share one memory,
		// which only time clears. The operations are few and fixed.
		key.peer = fsapi.UUID{}
		f = l.faults[key]
	}
	if f == nil {
		f = &fault{}
		l.faults[key] = f
	}
	if now := l.now(); f.texts == nil || now.Sub(f.since) >= faultRepeat {
		f.since, f.texts = now, map[[sha256.Size]byte]struct{}{}
	}
	if _, known := f.texts[text]; known || len(f.texts) >= maxFaultTexts {
		f.suppressed++
		return 0, false
	}
	f.texts[text] = struct{}{}
	suppressed, f.suppressed = f.suppressed, 0
	return suppressed, true
}

package daemoncli

import (
	"crypto/sha256"
	"regexp"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const (
	// faultRepeat is how long a lasting fault is silent before it is logged
	// again.
	faultRepeat = time.Hour
	// maxFaultLines bounds the failures one memory logs in that time. A fault
	// can alternate between a few causes or with successes, and an error can
	// name a port that differs in every try.
	maxFaultLines = 4
	// longFault is how long an outage lasts before its first line does not
	// depend on maxFaultLines any more.
	longFault = 5 * time.Minute
	// maxFaults bounds the memories. Beyond it a peer's failures go to one
	// memory for each operation.
	maxFaults = 64
	// checkpointProducer is the operation whose errors name slots and files.
	checkpointProducer = "checkpoint producer"
)

// changing are the slots, sizes and digests in an error of checkpointProducer.
var changing = regexp.MustCompile(`\b(?:[0-9]+|[0-9a-f]{16,})\b`)

// cause is what tells two errors of op apart. The checkpoint producer meets the
// same damage at another slot and in another file each time: by the whole text
// each would be a new cause, and four of them would silence every other one.
func cause(op string, err error) [sha256.Size]byte {
	text := err.Error()
	if op == checkpointProducer {
		text = changing.ReplaceAllString(text, "#")
	}
	return sha256.Sum256([]byte(text))
}

// faultLog logs the failures of operations that are retried without end. It
// has one memory for each operation and peer. An error is logged when it is new
// since the last success, and again after faultRepeat if it still occurs, but
// at most maxFaultLines failures in each faultRepeat. A success ends a fault of
// which something was logged with one line. Every line has the number of
// failures that were not logged since the line before.
//
// An outage that began beyond maxFaultLines is not silent for the rest of the
// time: its first failure from longFault on is logged anyway. Such a line needs
// longFault without a success, so these lines are few too.
//
// A memory outlives the success until its faultRepeat is over, so that a fault
// that comes and goes keeps to the limit too. The success that ends it logs a
// count that is still open. It is safe for concurrent use.
type faultLog struct {
	// log writes one line: a failure, or with a nil err the end of a fault.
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
	since      time.Time                      // start of the faultRepeat that lines counts in
	lines      int                            // failures logged from since on
	last       time.Time                      // the last report
	texts      map[[sha256.Size]byte]struct{} // the errors among them since the last success
	failing    time.Time                      // the first failure since the last success, or zero
	open       bool                           // a failure was logged since the last success
	suppressed int                            // failures since the last line
}

func newFaultLog(now func() time.Time, log func(op string, peer fsapi.UUID, err error, suppressed int)) *faultLog {
	return &faultLog{log: log, now: now, faults: map[faultKey]*fault{}}
}

// report takes the result of one try of op with peer; the zero peer is none. A
// nil err is a success, and the next failure is a new fault.
func (l *faultLog) report(op string, peer fsapi.UUID, err error) {
	key := faultKey{op, peer}
	var suppressed int
	var ok bool
	if err == nil {
		suppressed, ok = l.succeeded(key)
	} else {
		suppressed, ok = l.failed(key, cause(op, err))
	}
	if ok {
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

// succeeded notes one success and reports whether to log the end of a fault,
// and how many failures were not logged since the last line.
func (l *faultLog) succeeded(key faultKey) (suppressed int, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.faults[key]
	if f == nil {
		return 0, false
	}
	f.last = l.now()
	over := f.last.Sub(f.since) >= faultRepeat
	if f.open || over && f.suppressed > 0 {
		suppressed, ok = f.suppressed, true
		f.suppressed = 0
	}
	f.open, f.failing = false, time.Time{}
	clear(f.texts)
	if over {
		delete(l.faults, key)
	}
	return suppressed, ok
}

// failed notes one failure and reports whether to log it, and how many were
// not logged since the last line.
func (l *faultLog) failed(key faultKey, text [sha256.Size]byte) (suppressed int, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	f := l.memory(key, now)
	f.last = now
	if now.Sub(f.since) >= faultRepeat {
		f.since, f.lines = now, 0
		clear(f.texts)
	}
	if f.failing.IsZero() {
		f.failing = now
	}
	long := !f.open && now.Sub(f.failing) >= longFault
	if _, known := f.texts[text]; known || f.lines >= maxFaultLines && !long {
		f.suppressed++
		return 0, false
	}
	f.texts[text] = struct{}{}
	f.lines++
	f.open = true
	suppressed, f.suppressed = f.suppressed, 0
	return suppressed, true
}

// memory returns the memory of key, a new one if there is none. The caller
// holds mu.
func (l *faultLog) memory(key faultKey, now time.Time) *fault {
	if f := l.faults[key]; f != nil {
		return f
	}
	if len(l.faults) >= maxFaults {
		// Peers without a report for so long are no longer tried. Their open
		// counts are lost.
		for k, f := range l.faults {
			if now.Sub(f.last) >= faultRepeat {
				delete(l.faults, k)
			}
		}
	}
	if len(l.faults) >= maxFaults {
		// No room: the operation's peers beyond the bound share one memory,
		// which only time clears. The operations are few and fixed.
		key.peer = fsapi.UUID{}
		if f := l.faults[key]; f != nil {
			return f
		}
	}
	f := &fault{since: now, texts: map[[sha256.Size]byte]struct{}{}}
	l.faults[key] = f
	return f
}

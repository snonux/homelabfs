package rollback

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

// Log is the step store of loss.Machine on a disk. Each entry is a file of its own, written whole and synced before Append returns, and has the
// SHA-256 of the one before it. So there is no torn end, and all that is not as it was written is an error: nothing is repaired or left out.
// The loss of the last entries cannot be seen, no more than the loss of the whole directory; each step finds what it did when it is made again.
type Log struct {
	in *folder

	next int         // of the next entry, from 1. 0: not read yet
	last record.Hash // of the entry before it
	all  []loss.Entry
}

// ErrLog: the log is damaged. The rollback begins again, with a plan that supersedes this one.
var ErrLog = errors.New("rollback: the log of this rollback is damaged")

const (
	logMagic = "HOMELABFS-ROLLBACK-LOG/1\n"
	logName  = "step-"
)

type logEntry struct {
	Before record.Hash
	Entry  loss.Entry
}

func entryName(n int) string { return fmt.Sprintf("%s%06d", logName, n) }

func (l *Log) read() error {
	if l.next > 0 {
		return nil
	}
	names, err := os.ReadDir(l.in.path)
	if err != nil {
		return err
	}
	count := 0
	for _, e := range names {
		if strings.HasPrefix(e.Name(), logName) {
			count++
		}
	}
	var last record.Hash
	var all []loss.Entry
	for n := 1; n <= count; n++ { // a gap is a missing file at some n
		raw, ok, err := l.in.get(entryName(n))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrLog, err)
		}
		var e logEntry
		if !ok {
			return fmt.Errorf("%w: there are %d entries and no %s", ErrLog, count, entryName(n))
		}
		if err := unseal(logMagic, raw, &e); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrLog, entryName(n), err)
		}
		if e.Before != last {
			return fmt.Errorf("%w: %s does not follow the entry before it", ErrLog, entryName(n))
		}
		last, all = sha256.Sum256(raw), append(all, e.Entry)
	}
	if count > 0 { // whoever wrote the last one may have died before its name was durable
		if err := l.in.synced(entryName(count)); err != nil {
			return err
		}
	}
	l.next, l.last, l.all = count+1, last, all
	return nil
}

// Append returns only after the entry is durable. After an error nothing is known, and the next call reads the directory again.
func (l *Log) Append(ctx context.Context, e loss.Entry) error {
	if err := l.read(); err != nil {
		return err
	}
	raw, err := seal(logMagic, logEntry{Before: l.last, Entry: e})
	if err != nil {
		return err
	}
	if err := l.in.put(ctx, entryName(l.next), raw); err != nil {
		l.next = 0
		return err
	}
	l.next, l.last, l.all = l.next+1, sha256.Sum256(raw), append(l.all, e)
	return nil
}

// Load gives the entries in the order in which they were written. The directory is of one rollback.
func (l *Log) Load(_ context.Context, transition record.UUID) ([]loss.Entry, error) {
	if err := l.read(); err != nil {
		return nil, err
	}
	for _, e := range l.all {
		if e.Transition != transition {
			return nil, fmt.Errorf("%w: it is of transition %s and not of %s", ErrLog, e.Transition, transition)
		}
	}
	return l.all, nil
}

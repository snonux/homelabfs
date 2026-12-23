package handoff

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

var hold = Record{Type: TypeHold, Phase: Reserve, Hold: Waiting, Reason: "x"}

func cutStore(t *testing.T, c *vfstest.Cut) *Store {
	t.Helper()
	s, err := NewStore(c, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestLogCutAnywhere (7d5): wherever the power goes while a record is written,
// the log loads again, with or without that record, and takes the next one.
func TestLogCutAnywhere(t *testing.T) {
	ctx := context.Background()
	var log *Log
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		var err error
		if log, err = cutStore(t, c).Create(ctx, testAttempt, testClosure, ctl1, testHeader()); err != nil {
			t.Fatal(err)
		}
	}, func(_ *testing.T, _ *vfstest.Cut) error {
		return log.commit(ctx, Record{Type: TypeIntent, Phase: Reserve})
	}, func(t *testing.T, c *vfstest.Cut) {
		l, err := cutStore(t, c).Load(ctx, testAttempt, testClosure, ctl2)
		if err != nil {
			t.Fatalf("the log after the cut: %v", err)
		}
		if n := len(l.Records()); n == 1 {
			err = l.commit(ctx, Record{Type: TypeIntent, Phase: Reserve})
		} else if n != 2 {
			t.Fatalf("%d records", n)
		}
		if err == nil {
			err = l.commit(ctx, hold)
		}
		if err != nil {
			t.Fatalf("the next record: %v", err)
		}
		if got := cutStore(t, c).mustLoad(t, testClosure).Records(); len(got) != 3 {
			t.Fatalf("%d records, want 3", len(got))
		}
	})
}

// TestUnfinishedRecordIsNamed (7d5): the log of an older version can end in an
// unfinished record. It stays refused and unchanged; the refusal names the file
// and what to do.
func TestUnfinishedRecordIsNamed(t *testing.T) {
	ctx := context.Background()
	for _, last := range []uint64{1, 2} {
		for _, state := range []string{"empty", "short", "missing"} {
			if last == 2 && state == "missing" {
				continue // that is the log without the record
			}
			t.Run(recordName(last)+" "+state, func(t *testing.T) {
				w := newWorld(t)
				l, err := w.store.Create(ctx, testAttempt, testClosure, ctl1, testHeader())
				if err == nil && last == 2 {
					err = l.commit(ctx, Record{Type: TypeIntent, Phase: Reserve})
				}
				if err != nil {
					t.Fatal(err)
				}
				name := l.dir + "/" + recordName(last)
				if err := cutRecord(w, name, state); err != nil {
					t.Fatal(err)
				}
				_, err = w.store.Load(ctx, testAttempt, testClosure, ctl2)
				if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), name) {
					t.Fatalf("load does not name %s: %v", name, err)
				}
				want := "new attempt"
				if last == 2 {
					want = "move that file"
				}
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("load does not say %q: %v", want, err)
				}
			})
		}
	}
}

func cutRecord(w *world, name, state string) error {
	ctx := context.Background()
	if state == "missing" {
		return w.disk.Unlink(ctx, name)
	}
	f, err := w.disk.Open(ctx, name, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	size := int64(0)
	if state == "short" {
		size = 60
	}
	return errors.Join(f.Truncate(ctx, size), f.Close())
}

// TestStaleLogDoesNotReplaceARecord (7d5): the rename of a publication would
// replace a record, so a log that another launch continued must be refused.
func TestStaleLogDoesNotReplaceARecord(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	old, err := w.store.Create(ctx, testAttempt, testClosure, ctl1, testHeader())
	if err != nil {
		t.Fatal(err)
	}
	next, err := w.store.Load(ctx, testAttempt, testClosure, ctl2)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.commit(ctx, Record{Type: TypeIntent, Phase: Reserve}); err != nil {
		t.Fatal(err)
	}
	if err := old.commit(ctx, Record{Type: TypeIntent, Phase: Reserve}); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("the stale log wrote over a record: %v", err)
	}
	if got := w.store.mustLoad(t, testClosure).Records(); len(got) != 2 || got[1].Controller != ctl2 {
		t.Fatalf("the records after it: %+v", got)
	}
}

// TestDamagedRecordIsNotCalledUnfinished (7d5): a record that can have been
// confirmed must never get the advice to move it away.
func TestDamagedRecordIsNotCalledUnfinished(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		ordinal uint64
		short   bool
		at      int64
	}{
		{"short, but not the last", 1, true, 0},
		{"last, but whole with another byte", 2, false, 60},
		// Review N2: the length then promises more than the file holds.
		{"last, but whole with another total length", 2, false, 17},
		{"last, but whole with another body length", 2, false, 21},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			l, err := w.store.Create(ctx, testAttempt, testClosure, ctl1, testHeader())
			if err == nil {
				err = l.commit(ctx, Record{Type: TypeIntent, Phase: Reserve})
			}
			name := l.dir + "/" + recordName(tc.ordinal)
			if err == nil && tc.short {
				err = cutRecord(w, name, "short")
			} else if err == nil {
				err = flipByte(w, name, tc.at)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = w.store.Load(ctx, testAttempt, testClosure, ctl2)
			if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), name+" is damaged") || strings.Contains(err.Error(), "unfinished") {
				t.Fatalf("load should call %s damaged: %v", name, err)
			}
		})
	}
}

func flipByte(w *world, name string, at int64) error {
	ctx := context.Background()
	f, err := w.disk.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	var b [1]byte
	if _, err := f.ReadAt(ctx, b[:], at); err != nil {
		return errors.Join(err, f.Close())
	}
	b[0] ^= 1
	_, err = f.WriteAt(ctx, b[:], at)
	return errors.Join(err, f.Close())
}

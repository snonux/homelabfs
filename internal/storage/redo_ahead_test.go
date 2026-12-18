package storage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestRedoOverAPayloadAhead (S6; found by the trim crash cases): the killed
// run applied payload operations the record does not cover, so the
// payload file and its sums (written straight to the index, K18) are
// ahead of the record when the redo repeats them. The redo verifies each
// block it reads against the sums with the file's own length and keeps
// sums and file in step, so it ends in the journal's state instead of
// refusing the reuse, which a trimmed journal cannot fall back from.
func TestRedoOverAPayloadAhead(t *testing.T) {
	a := bytes.Repeat([]byte("A"), 100)
	b := bytes.Repeat([]byte("B"), 100)
	cases := map[string]struct {
		lost func(f *fixture, x fsapi.ObjectID) []Operation
		want []byte
		// torn: the last lost operation's bytes reached the file, its sums
		// did not (a kill between pwrite and the sum update).
		torn bool
	}{
		"extended": {func(f *fixture, x fsapi.ObjectID) []Operation {
			return []Operation{f.write(x, 50, b)}
		}, append(a[:50:50], b...), false},
		"extended then cut": {func(f *fixture, x fsapi.ObjectID) []Operation {
			w := f.write(x, 50, b)
			f.apply(w)
			return []Operation{w, f.truncate(x, 70)}
		}, append(a[:50:50], b[:20]...), false},
		"cut then extended": {func(f *fixture, x fsapi.ObjectID) []Operation {
			c := f.truncate(x, 30)
			f.apply(c)
			return []Operation{c, f.write(x, BlockSize+10, b)}
		}, append(append(a[:30:30], make([]byte, BlockSize+10-30)...), b...), false},
		// The killed run wrote, unlinked and reclaimed: the redo of the
		// write meets no payload file (want: the object is gone).
		"written then reclaimed": {func(f *fixture, x fsapi.ObjectID) []Operation {
			w := f.write(x, 50, b)
			f.apply(w)
			u := f.unlink("x")
			f.apply(u)
			return []Operation{w, u, f.op(Reclaim, x)}
		}, nil, false},
		"torn": {func(f *fixture, x fsapi.ObjectID) []Operation {
			return []Operation{f.write(x, 50, b)}
		}, append(a[:50:50], b...), true},
		"applied then torn": {func(f *fixture, x fsapi.ObjectID) []Operation {
			w := f.write(x, 100, b[:10])
			f.apply(w)
			return []Operation{w, f.write(x, 110, b[:10])}
		}, append(a, b[:20]...), true},
	}
	t.Run("torn without trim", func(t *testing.T) {
		f := reuseOSFixture(t)
		x := objectID(30)
		f.apply(f.create("x", fsapi.Regular, x))
		f.apply(f.write(x, 0, a))
		f.store.Note(journalMark(f, 3, 2))
		if err := f.store.flushLayer(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		w := f.write(x, 50, b)
		p, err := os.OpenFile(filepath.Join(f.dataDir, objectPath(x), "payload"), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = p.WriteAt(w.Data, w.Offset); err != nil {
			t.Fatal(err)
		}
		_ = p.Close()
		if err = f.store.Abandon(); err != nil {
			t.Fatal(err)
		}
		s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Abandon() }()
		if err = s.ApplyAt(t.Context(), w, journalMark(f, 4, 3)); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("torn block merged with Trim off: %v", err)
		}
	})
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := reuseOSFixture(t)
			x := objectID(30)
			f.apply(f.create("x", fsapi.Regular, x))
			f.apply(f.write(x, 0, a))
			f.store.Note(journalMark(f, 3, 2))
			if err := f.store.flushLayer(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			// The torn block is merged only with Trim on (S6); with Reuse
			// alone the redo refuses it and the service rebuilds.
			f.config.Trim = c.torn
			lost := c.lost(f, x)
			if last := lost[len(lost)-1]; c.torn {
				p, err := os.OpenFile(filepath.Join(f.dataDir, objectPath(x), "payload"), os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = p.WriteAt(last.Data, last.Offset); err != nil {
					t.Fatal(err)
				}
				_ = p.Close()
			} else {
				f.apply(last)
			}
			if err := f.store.Abandon(); err != nil {
				t.Fatal(err)
			}
			s, rec, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			if rec.Through.Frame.Position.Sequence != 3 {
				t.Fatalf("reopened at frame %d, want 3", rec.Through.Frame.Position.Sequence)
			}
			f.store = s
			for i, op := range lost {
				if err = s.ApplyAt(t.Context(), op, journalMark(f, uint64(4+i), uint64(3+i))); err != nil {
					t.Fatalf("redo %d: %v", i, err)
				}
			}
			if n := s.RedoUnverified(); (n != 0) != c.torn {
				t.Fatalf("%d blocks merged unverified, torn %v", n, c.torn)
			}
			if err = s.RecoverDone(t.Context()); err != nil {
				t.Fatal(err)
			}
			if c.want == nil {
				if _, err = s.Stat(t.Context(), x); !errors.Is(err, fsapi.NotFound) {
					t.Fatalf("reclaimed object: %v", err)
				}
				_ = s.Close()
				return
			}
			got := make([]byte, len(c.want)+1)
			n, err := s.Read(t.Context(), x, got, 0)
			if err != nil && !errors.Is(err, io.EOF) || !bytes.Equal(got[:n], c.want) {
				t.Fatalf("read %d bytes %q, %v", n, got[:min(n, 64)], err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestRedoRefusesALostPayload (S6 review k55s6 round 1, BLOCKING 1; the
// reviewer's probe): a payload lost outside the store is a loss, not a
// kill the redo can finish, with Trim on or off. A missing payload file is
// recreated only when the object has no sum records (the trace of a
// Reclaim the killed run applied: "written then reclaimed" above), and a
// block counts as torn only when every byte the record gives it is inside
// the file ("torn" and "applied then torn" above): zeros read past the end
// of the file are a loss.
func TestRedoRefusesALostPayload(t *testing.T) {
	cases := map[string]func(t *testing.T, payload string){
		"payload removed": func(t *testing.T, payload string) {
			if err := os.Remove(payload); err != nil {
				t.Fatal(err)
			}
		},
		"payload cut short": func(t *testing.T, payload string) {
			if err := os.Truncate(payload, BlockSize+10); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, lose := range cases {
		for _, trim := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/trim=%v", name, trim), func(t *testing.T) {
				f := reuseOSFixture(t)
				x := objectID(30)
				f.apply(f.create("x", fsapi.Regular, x))
				f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
				f.store.Note(journalMark(f, 3, 2))
				if err := f.store.flushLayer(t.Context(), false); err != nil {
					t.Fatal(err)
				}
				w := f.write(x, 2*BlockSize-10, []byte("BBBBBBBBBB"))
				if err := f.store.Abandon(); err != nil {
					t.Fatal(err)
				}
				lose(t, filepath.Join(f.dataDir, objectPath(x), "payload"))
				f.config.Trim = trim
				s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = s.Abandon() }()
				err = s.ApplyAt(t.Context(), w, journalMark(f, 4, 3))
				if !errors.Is(err, ErrIntegrity) || s.RedoUnverified() != 0 {
					t.Fatalf("redo write err=%v unverified=%d, want a refusal", err, s.RedoUnverified())
				}
			})
		}
	}
}

// TestRedoRefusesALossAnEarlierRedoHides (S6, review k55s6 round 2,
// BLOCKING 1 and 2; the reviewer's appendix B probes): the suffix holds w1,
// a write that extends the file (the killed run applied it), then w2, a
// partial write into block 1. The payload is lost outside the store before
// the reopen: cut short, or removed. w1's redo extends the file again, so
// a rule bounded by the current length would take block 1's lost bytes as
// a torn write. The redo must refuse, with Trim on and off:
//   - "cut then extended": rule 1b is bounded by L0, the payload's length
//     when the redo first opened it (lowered by a Truncate the redo
//     applies), not by the length the redo itself has grown;
//   - "removed then extended": rule 1a alone refuses (the object still has
//     sums), before w1 can recreate and extend the file.
func TestRedoRefusesALossAnEarlierRedoHides(t *testing.T) {
	cases := map[string]func(t *testing.T, payload string){
		"cut then extended": func(t *testing.T, payload string) {
			if err := os.Truncate(payload, BlockSize+10); err != nil {
				t.Fatal(err)
			}
		},
		"removed then extended": func(t *testing.T, payload string) {
			if err := os.Remove(payload); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, lose := range cases {
		for _, trim := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/trim=%v", name, trim), func(t *testing.T) {
				f := reuseOSFixture(t)
				x := objectID(30)
				f.apply(f.create("x", fsapi.Regular, x))
				f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
				f.store.Note(journalMark(f, 3, 2))
				if err := f.store.flushLayer(t.Context(), false); err != nil {
					t.Fatal(err)
				}
				w1 := f.write(x, 3*BlockSize, []byte("CCCCCCCCCC"))
				f.apply(w1)
				w2 := f.write(x, 2*BlockSize-10, []byte("BBBBBBBBBB"))
				if err := f.store.Abandon(); err != nil {
					t.Fatal(err)
				}
				lose(t, filepath.Join(f.dataDir, objectPath(x), "payload"))
				f.config.Trim = trim
				s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = s.Abandon() }()
				err = s.ApplyAt(t.Context(), w1, journalMark(f, 4, 3))
				if err == nil {
					err = s.ApplyAt(t.Context(), w2, journalMark(f, 5, 4))
				}
				if !errors.Is(err, ErrIntegrity) || s.RedoUnverified() != 0 {
					t.Fatalf("redo err=%v unverified=%d, want a refusal", err, s.RedoUnverified())
				}
			})
		}
	}
}

// TestRedoRefusesARemovedPayloadWithSums (S6, review k55s6 round 2,
// BLOCKING 1): rule 1a on its own. The payload is removed outside the
// store and the suffix's write covers block 1 whole, so the redo merges
// no block and rule 1b never runs. Only the sums the object still has
// show that the file was lost (a Reclaim drops them first): the redo
// refuses, with Trim on and off, instead of recreating an empty payload
// whose block 0 then reads as damage.
func TestRedoRefusesARemovedPayloadWithSums(t *testing.T) {
	for _, trim := range []bool{false, true} {
		t.Run(fmt.Sprintf("trim=%v", trim), func(t *testing.T) {
			f := reuseOSFixture(t)
			x := objectID(30)
			f.apply(f.create("x", fsapi.Regular, x))
			f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
			f.store.Note(journalMark(f, 3, 2))
			if err := f.store.flushLayer(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			w := f.write(x, BlockSize, bytes.Repeat([]byte("B"), BlockSize))
			if err := f.store.Abandon(); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(f.dataDir, objectPath(x), "payload")); err != nil {
				t.Fatal(err)
			}
			f.config.Trim = trim
			s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Abandon() }()
			if err = s.ApplyAt(t.Context(), w, journalMark(f, 4, 3)); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("redo over a removed payload with sums: %v", err)
			}
		})
	}
}

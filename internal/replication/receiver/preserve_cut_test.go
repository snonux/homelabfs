package receiver

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// TestPreserveCutAnywhere (7d5): wherever the power goes while a conflicting
// frame is kept, no file under a final name is unfinished, and the frame can be
// kept again.
func TestPreserveCutAnywhere(t *testing.T) {
	ctx, dir, data := context.Background(), "q/s", []byte("the frame that differs")
	vfstest.Sweep(t, func(*testing.T, *vfstest.Cut) {}, func(_ *testing.T, c *vfstest.Cut) error {
		_, err := preserve(ctx, c, dir, "s1", data)
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		names, err := listNames(ctx, c, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if stageTemp.MatchString(name) {
				continue
			}
			if got, err := readWhole(ctx, c, dir+"/"+name); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("the cut shows %s unfinished: %q %v", name, got, err)
			}
		}
		name, err := preserve(ctx, c, dir, "s1", data)
		if err != nil {
			t.Fatalf("keeping the frame again: %v", err)
		}
		if got, err := readWhole(ctx, c, name); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("kept %q, %v", got, err)
		}
	})
}

// TestUnfinishedQuarantineBlocksAndIsNamed (7d5): a cut can leave the kept
// frame unfinished: under its name by an older version, under a temporary name
// now. The conflict is known, so the stream stays blocked after the restart; an
// unfinished frame is never returned as evidence.
func TestUnfinishedQuarantineBlocksAndIsNamed(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"empty", "short", "temporary", "missing"} {
		t.Run(state, func(t *testing.T) {
			l := newLab(t, segment.OriginLimits{})
			f := newForeign(t, origins[0])
			l.ingest(f.next())
			r := f.record(1)
			r.Operation = id(99)
			l.ingest(f.encode(r))
			dir := quarantineRoot + "/" + streamSuffix(f.stream)
			names, err := listNames(ctx, l.sim, dir)
			if err != nil || len(names) != 1 {
				t.Fatal(names, err)
			}
			cutQuarantine(t, l, dir, names[0], state)
			l.sim.Crash()
			l.self.Incarnation = id(61)
			l.open()
			want := StateConflict
			if state == "missing" { // the cut came before anything was written
				want = StateOK
			}
			if st := l.rcv.Status(f.stream); st.State != want {
				t.Fatalf("state after the restart %+v, want %v", st, want)
			}
			got, err := l.rcv.Quarantined(ctx, f.stream)
			if state == "empty" || state == "short" {
				if err == nil || !strings.Contains(err.Error(), names[0]) || !strings.Contains(err.Error(), "unfinished") {
					t.Fatalf("the unfinished %s is not named: %q, %v", names[0], got, err)
				}
			} else if err != nil || len(got) != 0 {
				t.Fatalf("evidence %q, %v", got, err)
			}
		})
	}
}

func cutQuarantine(t *testing.T, l *lab, dir, name, state string) {
	t.Helper()
	ctx := context.Background()
	switch state {
	case "missing":
		if err := l.sim.Unlink(ctx, dir+"/"+name); err != nil {
			t.Fatal(err)
		}
	case "temporary":
		if err := l.sim.Rename(ctx, dir+"/"+name, dir+"/tmp-"+strings.Repeat("0a", 16)); err != nil {
			t.Fatal(err)
		}
	default:
		f, err := l.sim.Open(ctx, dir+"/"+name, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		size := map[string]int64{"empty": 0, "short": 20}[state]
		if err := f.Truncate(ctx, size); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.sim.SyncDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
}

// TestPublishVerifiedKeepsTheFinalFile (7d5): a differing final file is refused
// and stays; an equal one is accepted without another write.
func TestPublishVerifiedKeepsTheFinalFile(t *testing.T) {
	ctx := context.Background()
	l := newLab(t, segment.OriginLimits{})
	if err := l.sim.Mkdir(ctx, "d", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := publishVerified(ctx, l.sim, "d", "f", []byte("first"), nil); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"other", "fir", "first and more"} {
		if err := publishVerified(ctx, l.sim, "d", "f", []byte(other), nil); !errors.Is(err, ErrStagingBlocked) {
			t.Fatalf("a differing final file %q: %v", other, err)
		}
		if got, err := readWhole(ctx, l.sim, "d/f"); err != nil || string(got) != "first" {
			t.Fatalf("the final file holds %q, %v", got, err)
		}
	}
	write := func(string) error { return errors.New("written again") }
	if err := publishVerified(ctx, l.sim, "d", "f", []byte("first"), write); err != nil {
		t.Fatalf("the equal final file: %v", err)
	}
}

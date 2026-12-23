package segment

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of gc5 on a full ZFS dataset (REVIEW-gc5-zfs.md, question 4): a start
// on a dataset that is still full opens and serves every acknowledged record,
// although its truncate to the open segment's own size fails.
func TestReviewStartOnStillFullDataset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w, before, _ := fullWriter(t, z, s, 3, false)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		truncates := z.truncates
		if _, err := SyncAfter(context.Background(), z, s, defaultLimits(Limits{}), 0); err != nil {
			t.Fatalf("J0 on the full dataset: %v", err)
		}
		w, err := NewWriter(context.Background(), z, s, bigOptions(s, 50))
		if err != nil {
			t.Fatalf("a start on the still full dataset: %v", err)
		}
		if z.truncates != truncates+1 {
			t.Errorf("the start made %d truncates, want its one logSize", z.truncates-truncates)
		}
		if _, err := w.Append(context.Background(), testRecord(s)); err == nil {
			t.Error("an append found room on the full dataset")
		}
		_ = w.Close()
		if got, want := records(readAll(t, z, s)), records(before); got != want {
			t.Fatalf("%d records readable, want the %d acknowledged", got, want)
		}
	})
}

// Question 4, the rest: the start's logSize fails on the still full dataset,
// so its J0 has logged the half frame's writes with no size behind them. Room
// comes back within the same transaction group, one short frame is
// acknowledged, and the power fails. Wanted: the journal opens, or ends in a
// torn tail behind the acknowledged bytes (9c5's case). On 4727e20b it fails:
// the rest of the half frame follows the acknowledged frame without a frame
// start ("journal format 2: magic"), which is corruption, not a torn tail
// (finding B1). It passes once the writer repeats the failed logSize before
// its first write.
func TestReviewStillFullStartThenRoom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w, _, _ := fullWriter(t, z, s, 3, false)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := SyncAfter(context.Background(), z, s, defaultLimits(Limits{}), 0); err != nil {
			t.Fatal(err)
		}
		w = mustWriter(t, z, s, bigOptions(s, 50))
		z.setQuota(false, 0)
		mustAppend(t, w, s)
		acked := int64(len(z.contents(w.path)))
		z.powerLoss(t)
		_ = w.Close()
		var tail *TornTail
		_, err := Recover(context.Background(), z, s, RecoveryOptions{})
		switch {
		case err == nil:
			t.Log("the journal opens: the gap did not show")
		case errors.As(err, &tail):
			if tail.Boundary < acked {
				t.Fatalf("the torn tail begins at %d, inside the acknowledged bytes (%d)", tail.Boundary, acked)
			}
			t.Logf("refused: torn tail from %d to %d behind %d acknowledged bytes", tail.Boundary, tail.Size, acked)
		default:
			t.Fatalf("recover: %v", err)
		}
	})
}

// sized is a write record whose frame, appended next by w, has exactly size
// bytes. TestZFSFull uses it so that every frame begins and ends on a ZFS
// record: only such frames left half a frame behind on FreeBSD 15.1.
func sized(t *testing.T, w *Writer, s Stream, size int) record.Record {
	t.Helper()
	n := size
	for range 64 {
		r := bigRecord(s, n)
		r.Header.Sequence = w.next
		data, err := record.Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == size {
			return bigRecord(s, n)
		}
		n += size - len(data)
	}
	t.Fatalf("no record makes a frame of %d bytes", size)
	return record.Record{}
}

// alignZFS appends one record that ends on a ZFS record.
func alignZFS(t *testing.T, w *Writer, s Stream) {
	t.Helper()
	pad := zfsRecord - int(w.state.offset%zfsRecord)
	if pad < 4<<10 {
		pad += zfsRecord
	}
	if _, err := w.Append(context.Background(), sized(t, w, s, pad)); err != nil {
		t.Fatal(err)
	}
}

// TestAlignedFrames: after alignZFS every frame of sized(1 MiB) begins and
// ends on a ZFS record.
func TestAlignedFrames(t *testing.T) {
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	o := testOptionsFrom(s, 10)
	o.MaximumBytes = 64 << 20
	w := mustWriter(t, sim, s, o)
	mustAppend(t, w, s)
	alignZFS(t, w, s)
	for i := range 4 {
		if w.state.offset%zfsRecord != 0 {
			t.Fatalf("frame %d begins at %d", i, w.state.offset)
		}
		if _, err := w.Append(context.Background(), sized(t, w, s, 8*zfsRecord)); err != nil {
			t.Fatal(err)
		}
	}
	if w.state.offset%zfsRecord != 0 {
		t.Fatalf("the last frame ends at %d", w.state.offset)
	}
}

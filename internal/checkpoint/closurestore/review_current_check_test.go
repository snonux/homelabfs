package closurestore

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Fail the baseline read on every attempt. A mismatch in CURRENT should
// still be found without needing the baseline. A concurrent replacement
// must make the reader try CURRENT again and keep the last error's cause.
type reviewCurrentDisk struct {
	*witness
	opened, attempts int
}

func (d *reviewCurrentDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	switch {
	case strings.HasSuffix(name, "/"+pointerName):
		d.opened++
	case strings.Contains(name, "/"+artifactPrefix):
		d.attempts++
		if d.attempts <= 2 {
			return nil, errMeanwhile
		}
		return nil, errInjected
	}
	return d.witness.Open(ctx, name, flag, mode)
}

func TestReviewCurrentBoundBeforeArtifact(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 4)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	d := &reviewCurrentDisk{witness: f.w}
	right := f.s.pointerTo(f.s.current)
	short := right
	short.length = 1 << 63
	f.overwrite(pointerName, short.encode())
	read := func(want error) {
		t.Helper()
		m, raw, err := ReadCurrent(t.Context(), d, f.s.cluster, f.s.closure)
		if !errors.Is(err, want) || raw != nil || !reflect.DeepEqual(m, record.ClosureCheckpoint{}) {
			t.Fatalf("returned manifest %v baseline length %d error %v", m.Closure, len(raw), err)
		}
	}
	read(ErrCorrupt)
	if d.opened != 1 || d.attempts != 0 {
		t.Fatalf("reads %d/%d before length check", d.opened, d.attempts)
	}
	f.overwrite(pointerName, right.encode())
	read(errInjected)
	if d.opened != 4 || d.attempts != 3 {
		t.Fatalf("reads %d/%d after replacement", d.opened, d.attempts)
	}
}

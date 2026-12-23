package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/index"
)

// KeptEvidence is what the index in a data root says about the journal (task
// 9c5, conditions C7 and C8 of docs/design/Torn-tail-repair.md).
type KeptEvidence struct {
	Record index.Checkpoint
	guard  guardState
	redo   bool
}

// ReadKeptEvidence is KeptRecord for a caller that must not guess. KeptRecord
// answers "not found" for an index it cannot read, and a start then rebuilds or
// refuses; the repair of a journal would take that for "nothing was
// acknowledged". So here found is false only for a root that holds no store at
// all, and everything unreadable is an error, as is the store of another volume
// than c's. It changes nothing, and opens the index so that it cannot.
func ReadKeptEvidence(ctx context.Context, data Filesystem, c Config) (e KeptEvidence, found bool, err error) {
	some := false
	for _, name := range []string{"format.json", indexFile} {
		switch _, err := data.Stat(ctx, name); {
		case err == nil:
			some = true
		case !errors.Is(err, fs.ErrNotExist):
			return e, false, err
		}
	}
	if !some {
		return e, false, nil
	}
	if err := checkDataMarker(ctx, data, c); err != nil {
		return e, false, fmt.Errorf("format.json: %w", err)
	}
	host, ok := data.(interface{ HostPath() string })
	if !ok || host.HostPath() == "" {
		return e, false, errors.New("the index cannot be read on this backend")
	}
	ix, err := index.OpenBolt(filepath.Join(host.HostPath(), indexFile), index.BoltOptions{Layout: index.V2, ReadOnly: true})
	if err != nil {
		return e, false, err
	}
	defer func() { err = errors.Join(err, ix.Close()) }()
	rec, ok, err := loadRecord(ix)
	switch {
	case err != nil:
		return e, false, fmt.Errorf("checkpoint record: %w", err)
	case !ok:
		return e, false, errors.New("the index has no checkpoint record")
	case rec.Through.Frame.StreamKind != 1 || rec.Applied != rec.Through.Frame:
		return e, false, fmt.Errorf("checkpoint %d names no journal frame", rec.Epoch)
	}
	e.Record = rec
	err = ix.View(func(r index.Reader) (err error) {
		if e.guard, err = readGuard(r); err != nil {
			return err
		}
		st, err := loadRedo(r)
		e.redo = st.present
		if st.present {
			return nil // also if it is damaged: its presence decides
		}
		return err
	})
	return e, err == nil, err
}

// CheckTorn is C8: whether a run of this code can have left half a frame beside
// this index. A start writes the redo bucket after a clean read of the journal
// and drops it before its writer opens, and over a floor it puts the guard first.
func (e KeptEvidence) CheckTorn() error {
	g, rec := e.guard, e.Record
	floor := MarkSequence(rec.Floor)
	switch {
	case e.redo:
		return fmt.Errorf("checkpoint %d has a redo bucket, so a start had read this journal to its end without a torn frame", rec.Epoch)
	case floor == 0 && g.open:
		return fmt.Errorf("checkpoint %d names no floor, and the guard is on for checkpoint %d", rec.Epoch, g.openEpoch)
	case floor != 0 && (!g.open || !g.epochKey || g.openEpoch != rec.Epoch || g.epochValue != rec.Epoch):
		return fmt.Errorf("checkpoint %d names floor %d, and the guard is not on for it (s6b-open %v %d, s6b-epoch %v %d)", rec.Epoch, floor, g.open, g.openEpoch, g.epochKey, g.epochValue)
	}
	return nil
}

// Guard tells whether the S6b guard is on.
func (e KeptEvidence) Guard() bool { return e.guard.open }

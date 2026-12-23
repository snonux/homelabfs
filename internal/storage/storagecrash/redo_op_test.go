package storagecrash

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// The per-op arm of a redo child (task db5; m65 code review round 3, B2):
// a case with a RedoOp kills at its hook inside the redo of that op and of
// no other. Before, a redo2 child killed at the hook's first hit of the
// whole redo, whichever op that was, and the case's label was only a name.

// redoTarget is the redone op a child is armed for.
type redoTarget struct {
	frame  uint64 // its number among the suffix's applied frames, from 1
	object []byte
	size   int64 // the payload's length at the kill
}

// redoTargetOf finds o in the suffix of the kept record: the one Truncate to
// o.Size, or the one Write at o.Off. It counts the frames that the redo
// applies (fsservice's selection), each a hit of apply.before_apply.
func redoTargetOf(t *testing.T, v volume, o op) (redoTarget, error) {
	t.Helper()
	frames, rec := sourceFrames(t, v)
	through := storage.MarkSequence(rec.record.Through)
	mutations := map[uint64]record.Mutation{}
	var found []redoTarget
	var n uint64
	for _, f := range frames {
		r, err := record.Decode(f.data)
		if err != nil {
			return redoTarget{}, fmt.Errorf("frame %d: %w", f.seq, err)
		}
		switch p := r.Payload.(type) {
		case record.Mutation:
			mutations[f.seq] = p
			continue
		case record.Commit:
			if f.seq <= through {
				continue
			}
			n++
			switch a := mutations[p.Mutation.Position.Sequence].Intent.Arguments.(type) {
			case record.Truncate:
				if o.Kind == "truncate" && int64(a.Size) == o.Size {
					found = append(found, redoTarget{n, a.Object.Allocation[:], o.Size})
				}
			case record.Write:
				// truncate-cut in a Write past the end: the gap is there,
				// the write is not. Another kill names its own length (Size).
				if o.Kind == "write" && int64(a.Offset) == o.Off {
					size := o.Off
					if o.Size != 0 {
						size = o.Size
					}
					found = append(found, redoTarget{n, a.Object.Allocation[:], size})
				}
			}
		case record.HandlePin, record.HandleRelease, record.Reclaim:
			if f.seq > through {
				n++
			}
		}
	}
	if len(found) != 1 {
		return redoTarget{}, fmt.Errorf("%d ops of the suffix are %v, want 1", len(found), o)
	}
	return found[0], nil
}

// reached proves, after the child's kill, which op it was in: the payload of
// the op's object has the length only that op's cut and extension give.
func (r redoTarget) reached(v volume) error {
	info, err := os.Stat(payloadPath(filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data"), r.object))
	if err != nil {
		return err
	}
	if info.Size() != r.size {
		return fmt.Errorf("killed with the armed op's payload at %d bytes, want %d", info.Size(), r.size)
	}
	return nil
}

// armAtFrame arms the kill right before the redo applies the case's frame.
func (ch *child) armAtFrame() {
	ch.frames++
	if ch.frames == ch.c.AtFrame {
		ch.arm()
	}
}

// TestRedoOpArmHitsItsOp: the arm is not the first hit. On the gap entry the
// suffix is the write past the end; on the extend entry a write past the end
// comes before the Truncate up, so the first hit of truncate-cut is another
// op's, and the state check tells the two apart.
func TestRedoOpArmHitsItsOp(t *testing.T) {
	c := redoCase(armRedo2, failpoint.StorageTruncateCut, 1, "", nil)
	c.EntryHook, c.EntryLabel, c.Workload = failpoint.ApplyBeforeApply, "last", "extend"
	v := format(t, t.TempDir())
	v.Reuse, v.Trim, v.Interval = true, true, tailInterval
	var up redoTarget
	c.ExpectEach = func(v volume, child int) (err error) {
		if child == 1 {
			up, err = redoTargetOf(t, v, op{Kind: "truncate", Size: 12000})
			return err
		}
		if up.reached(v) == nil {
			return errors.New("the first hit is already the Truncate up: the case proves nothing")
		}
		return nil
	}
	if rep, err := crash(t, v, c); err != nil || !rep.killed {
		t.Fatalf("killed %v, %v", rep.killed, err)
	}
}

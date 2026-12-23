package storagecrash

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// The two rows of plan section 3 that no case reached (task m65, code
// review round 1): K4, a kill inside T2 of the first normal commit P+2
// after a redo commit P+1, and T3, a kill after a redone Truncate's sums
// and before the next step.

// A K4 case's script and entry. With tailInterval (runCase) the entry
// killed before its 95th apply, during op 31 (a client's Truncate), with
// the commits held from op 29 on, leaves record P with a next_floor above
// its floor (floorDue; checkEntry requires it). The second child runs the
// rest in lockstep, so no P+3 overtakes the trim of P+2 before the kill.
const (
	k4Entry = 95
	k4Hold  = 29
	k4Ops   = 200
)

// floorDue reports whether the kept record P names a next_floor above its
// floor. The redo commit P+1 keeps both (I7), so P+2 raises the floor and
// its T2 has a segment to unlink.
func floorDue(t *testing.T, v volume) bool {
	t.Helper()
	g, err := readGuard(indexPath(v, 0))
	if err != nil {
		t.Fatal(err)
	}
	return storage.MarkSequence(g.record.NextFloor) > storage.MarkSequence(g.record.Floor)
}

// s6bGapCases are the K4 and T3 cases.
func s6bGapCases() []crashCase {
	k4 := func(h failpoint.Name, unlinked bool) crashCase {
		c := redoCase(armRedo2, h, 1, "", k4State(unlinked))
		c.Ops, c.EntryNth, c.EntryHold, c.Serve = k4Ops, k4Entry, k4Hold, true
		return c
	}
	// redo-write#last kills at the redo commit's cut: the Truncate, the
	// suffix's last op, has its sums and nothing after it has run.
	t3 := redoCase(armRedo2, failpoint.RecoverRedoWrite, 0, "last", t3State)
	t3.EntryHook, t3.EntryLabel, t3.Workload, t3.Unverified = failpoint.StorageTruncateCut, "cut", "truncate", "D"
	return []crashCase{k4(failpoint.StorageTrimBeforeUnlink, false), k4(failpoint.StorageTrimUnlinked, true), t3}
}

// k4State checks, after child 2, the state K4 names: the kept record is
// P+2, the first commit after the redo commit P+1 that Meta redo-unverified
// names, with P's next_floor as its floor; the redo bucket is gone; the
// guard names P+2; and T2 of P+2 stands before (or, with unlinked, right
// after) its first unlink.
func k4State(unlinked bool) func(volume, int) error {
	var oldest string
	var next uint64
	return func(v volume, child int) error {
		path := indexPath(v, 0)
		first, err := oldestSegment(v)
		if err != nil {
			return err
		}
		g, err := readGuard(path)
		if err != nil {
			return err
		}
		if child == 1 {
			oldest, next = first, storage.MarkSequence(g.record.NextFloor)
			return nil
		}
		if err = errors.Join(guardOn(path), noBucket(v, child)); err != nil {
			return err
		}
		redo, err := lastRedoEpoch(path)
		switch {
		case err != nil:
			return err
		case g.record.Epoch != redo+1:
			return fmt.Errorf("killed at record %d, want P+2 = %d", g.record.Epoch, redo+1)
		case unlinked == (first == oldest):
			return fmt.Errorf("oldest segment %s, before the redo %s (unlinked %v)", first, oldest, unlinked)
		case storage.MarkSequence(g.record.Floor) != next:
			return fmt.Errorf("P+2 names floor %d, want P's next_floor %d", storage.MarkSequence(g.record.Floor), next)
		}
		return nil
	}
}

// oldestSegment is the name of the volume's oldest segment file.
func oldestSegment(v volume) (string, error) {
	entries, err := os.ReadDir(filepath.Join(v.Base, "source", baseConfig().Stream.Directory()))
	if err != nil || len(entries) == 0 {
		return "", fmt.Errorf("no journal segment: %v", err)
	}
	return entries[0].Name(), nil // ReadDir sorts by name
}

// lastRedoEpoch is the redo commit's epoch in Meta redo-unverified.
func lastRedoEpoch(path string) (epoch uint64, err error) {
	err = readIndexCopy(path, index.V2, func(ix index.Index) error {
		return ix.View(func(r index.Reader) error {
			b, _, e := r.Get(index.Meta, index.RedoUnverifiedKey)
			if e == nil && len(b) < 8 {
				e = fmt.Errorf("Meta redo-unverified %x", b)
			}
			if e == nil {
				epoch = binary.BigEndian.Uint64(b)
			}
			return e
		})
	})
	return epoch, err
}

// t3State checks, after child 2, the state T3 names: the write's clause D
// acceptance is durable, and the Truncate redone after it has cut the
// payload to 1000 bytes and its sums (block 0 rehashed, block 1 dropped).
// At the write's own storage.sum-updated the redone write has filled the
// cut block again: 4096 bytes. Only the length and block 1's sum tell T3
// from the states before it. Block 0's sum cannot in this workload: the
// redone write merges the block from the 1000-byte file, zeros above, so
// its sum already equals the cut block's; that check is for consistency.
func t3State(v volume, child int) error {
	if child != 2 {
		return nil
	}
	rec, _, err := redoBucket(indexPath(v, 0))
	if err != nil {
		return err
	}
	var object []byte
	for k, a := range rec {
		if len(k) == 1+16+8 && k[0] == 1 && len(a) > 0 && a[0] == storage.ClauseD {
			object = []byte(k[1:17])
		}
	}
	if object == nil {
		return errors.New("no clause D acceptance record after pass 1")
	}
	data, err := os.ReadFile(payloadPath(filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data"), object))
	if err != nil {
		return err
	}
	if len(data) != 1000 {
		return fmt.Errorf("payload of %d bytes, want the Truncate's 1000", len(data))
	}
	want := sha256.Sum256(append(data, make([]byte, storage.BlockSize-len(data))...))
	return readIndexCopy(indexPath(v, 0), index.V2, func(ix index.Index) error {
		return ix.View(func(r index.Reader) error {
			sums, _, e := r.Get(index.Sum, append(bytes.Clone(object), make([]byte, 8)...))
			switch {
			case e != nil:
				return e
			case len(sums) < 64 || !bytes.Equal(sums[:32], want[:]):
				return errors.New("the cut block's sum does not match the payload")
			case !bytes.Equal(sums[32:64], make([]byte, 32)):
				return errors.New("block 1 still has its sum: the Truncate's sums are not written")
			}
			return nil
		})
	})
}

// TestT3StateRejectsTheWritesSum: t3State is not satisfied where the
// former T3 case was killed, at the write's storage.sum-updated. The kill is
// armed in the redo of that write: which other writes the suffix holds before
// it depends on where the service cut (the pace of the history, task ub5).
func TestT3StateRejectsTheWritesSum(t *testing.T) {
	c := s6bGapCases()[2]
	c.Hook, c.Nth, c.Label = failpoint.StorageSumUpdated, 1, ""
	c.RedoOp = &op{Kind: "write", Off: 100, Size: 4096}
	r := runCase(t, c, false)
	if r.outcome != outFailed || r.err == nil || !strings.Contains(r.err.Error(), "want the Truncate's 1000") {
		t.Fatalf("outcome %q (%v), want t3State to refuse the state before the Truncate", r.outcome, r.err)
	}
}

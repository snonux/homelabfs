package participant

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What nodes told of launches is there for every later attempt: also of one that is over, and in the next process. A launch
// is noted once, before D2 too, and nothing is written for one that is there.
func TestAskStoreKeepsWhatWasTold(t *testing.T) {
	ctx, disk := t.Context(), newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	x, y := launch(nodeA, life2), launch(nodeC, life2)
	if err := s.StoreTold(ctx, id(9), []record.Launch{x}); !errors.Is(err, ErrNoAsk) {
		t.Fatal(err)
	}
	if err := s.Found(ctx, id(9), foundHere(t)); err != nil {
		t.Fatal(err)
	}
	for _, told := range [][]record.Launch{{x}, {x, y, y}, {y, x}, nil} {
		if err := s.StoreTold(ctx, id(9), told); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(filesOf(t, disk, s.attemptDir(id(9)))); n != 3 {
		t.Fatalf("%d records", n)
	}
	if err := s.StoreTold(ctx, id(9), []record.Launch{{Node: id(nodeA)}}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := s.End(ctx, id(9), AskSuperseded, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.StoreTold(ctx, id(9), []record.Launch{launch(nodeB, life2)}); !errors.Is(err, ErrAttemptOver) {
		t.Fatal(err)
	}
	_ = s.Close()
	disk.Crash()
	for _, read := range []func() ([]AskedAttempt, error){
		func() ([]AskedAttempt, error) { return ReadAsks(ctx, disk, cluster) },
		openAsks(t, disk, launch(nodeB, life2)).Attempts,
	} {
		if all, err := read(); err != nil || len(all) != 1 || !slices.Equal(all[0].Told, []record.Launch{x, y}) || !all[0].Restarted {
			t.Fatalf("%+v, %v", all, err)
		}
	}
}

// Whoever only reads takes no lock, makes no directory, and does not take damage or a newer log for nothing.
func TestReadAsksChangesNothing(t *testing.T) {
	ctx, disk := t.Context(), newDisk(t, 1, vfs.Lose)
	if all, err := ReadAsks(ctx, disk, cluster); err != nil || len(all) != 0 {
		t.Fatal(all, err)
	}
	if _, err := disk.Stat(ctx, AskDirectory); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	s := openAsks(t, disk, controller)
	if err := s.Found(ctx, id(9), foundHere(t)); err != nil {
		t.Fatal(err)
	}
	if all, err := ReadAsks(ctx, disk, cluster); err != nil || len(all) != 1 { // beside the writer
		t.Fatal(all, err)
	}
	if err := disk.Simulator.Rename(ctx, s.attemptDir(id(9))+"/"+askName(1), s.attemptDir(id(9))+"/"+askName(2)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAsks(ctx, disk, cluster); !errors.As(err, new(*Damaged)) {
		t.Fatal(err)
	}
	other := newDisk(t, 1, vfs.Lose)
	if err := other.Mkdir(ctx, "asks-v2", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAsks(ctx, other, cluster); !errors.Is(err, ErrNewer) {
		t.Fatal(err)
	}
}

// The bytes on the disk: a change of them needs another version.
func TestToldRecordBytes(t *testing.T) {
	r := askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 8, Previous: record.Hash{1}, Kind: askTold, Told: []record.Launch{launch(nodeC, life2), launch(nodeB, life2)}}
	b, err := encodeAsk(r)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if got := hex.EncodeToString(sum[:8]); got != "a07e229d584af684" {
		t.Error(got)
	}
	again, err := decodeAsk(b)
	if err != nil || !slices.Equal(again.Told, r.Told) {
		t.Fatal(again, err)
	}
	r.Told = nil
	if _, err := encodeAsk(r); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	r.Told = slices.Repeat([]record.Launch{launch(nodeC, life2)}, maxAskTold+1)
	if _, err := encodeAsk(r); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	r.Told = r.Told[:maxAskTold]
	if _, err := encodeAsk(r); err != nil {
		t.Fatalf("the most that is allowed does not fit: %v", err)
	}
}

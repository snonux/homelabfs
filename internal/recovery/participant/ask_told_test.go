package participant

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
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

// D1 waits, and a node told of a launch: the attempt begins without a find. Then D1 finds, for the same volume and predecessor
// only, and nothing of D2 comes before. Each power cut leaves a log that opens, and the next process has the launch.
func TestAnAttemptIsToldBeforeD1Finds(t *testing.T) {
	ctx, f, x := t.Context(), foundHere(t), launch(nodeA, life2)
	begin := func(s *AskStore) error { return s.Begin(ctx, id(9), f.Members, f.Predecessors) }
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	if err := errors.Join(begin(s), begin(s), s.StoreTold(ctx, id(9), []record.Launch{x})); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserved(ctx, id(9), AskReserved{Epoch: 2, Term: 2, Revision: 7}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("D2 before D1: %v", err)
	}
	other := f
	other.Predecessors = []record.Hash{{0xee}}
	if err := s.Found(ctx, id(9), other); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a find of another attempt: %v", err)
	}
	if all, err := s.Attempts(); err != nil || len(all) != 1 || all[0].Finds() || all[0].Restarted || !slices.Equal(all[0].Told, []record.Launch{x}) || !slices.Equal(all[0].Found.Predecessors, f.Predecessors) {
		t.Fatalf("%+v, %v", all, err)
	}
	if err := errors.Join(s.Found(ctx, id(9), f), begin(s), s.Reserved(ctx, id(9), AskReserved{Epoch: 2, Term: 2, Revision: 7})); err != nil {
		t.Fatal(err)
	}
	if err := s.Found(ctx, id(9), other); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a second find: %v", err)
	}
	if n := len(filesOf(t, disk, s.attemptDir(id(9)))); n != 4 {
		t.Fatalf("%d records", n)
	}
	_ = s.Close()
	disk.Crash()
	all, err := openAsks(t, disk, launch(nodeC, life2)).Attempts()
	if err != nil || len(all) != 1 || !all[0].Finds() || !all[0].Restarted || !slices.Equal(all[0].Told, []record.Launch{x}) || all[0].Reserved == nil {
		t.Fatalf("%+v, %v", all, err)
	}
}

// What is new since version 1.0 has another minor version, so that a build without it says "newer" and not "damage". A
// record of a version that this build does not know is newer for it too, and what is in both kept its bytes.
func TestTheVersionOfAnAskRecord(t *testing.T) {
	for kind, want := range map[askKind]uint16{askFound: 0, askEnd: 0, askClosed: 0, askTold: 1, askBegun: 1} {
		if kind.minor() != want {
			t.Errorf("kind %d is of version 1.%d", kind, kind.minor())
		}
	}
	r := askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 1, Kind: askBegun, Found: foundHere(t).begins()}
	b, err := encodeAsk(r)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeAsk(b); err != nil || !slices.Equal(got.Found.Members, r.Found.Members) {
		t.Fatal(got, err)
	}
	again := func(minor uint16) []byte {
		b := slices.Clone(b)
		binary.BigEndian.PutUint16(b[10:], minor)
		return binary.BigEndian.AppendUint32(b[:len(b)-4], crc32.Checksum(b[:len(b)-4], castagnoli))
	}
	if _, err := decodeAsk(again(newestMinor(askMagic) + 1)); !errors.Is(err, ErrNewer) || errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	if _, err := decodeAsk(again(0)); !errors.Is(err, ErrCorrupt) { // no build wrote that
		t.Fatal(err)
	}
	if b, err = sealAs(answerMagic, askMinorTold, []byte("body")); err != nil {
		t.Fatal(err)
	}
	if _, err := unseal(answerMagic, b); !errors.Is(err, ErrNewer) {
		t.Fatalf("only the log of the asks has a version 1.1: %v", err)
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
	if got := hex.EncodeToString(sum[:8]); got != "06844e5c868eba38" {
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

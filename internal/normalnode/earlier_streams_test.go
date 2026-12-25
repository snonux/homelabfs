package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// syncDisk counts file and directory syncs and fails the failAt-th of them.
type syncDisk struct {
	*vfs.Simulator
	syncs, failAt int
	before        func() // each sync, or nil
}

type syncDiskFile struct {
	vfs.File
	d *syncDisk
}

func (d *syncDisk) sync() error {
	if d.before != nil {
		d.before()
	}
	if d.syncs++; d.syncs == d.failAt {
		return errInjected
	}
	return nil
}

func (d *syncDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return syncDiskFile{f, d}, nil
}

func (d *syncDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.sync(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

func (f syncDiskFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f syncDiskFile) Sync(ctx context.Context) error {
	if err := f.d.sync(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

func newSyncDisk(t *testing.T) *syncDisk {
	t.Helper()
	s, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	return &syncDisk{Simulator: s}
}

// earlierJournal is a journal of id(2) in the fixture authority.
func earlierJournal(journal record.UUID) record.OriginStream {
	s := deliveryStream(id(2))
	s.Journal = journal
	return s
}

// ownFrame is a frame of stream that may follow any other.
func ownFrame(t *testing.T, stream record.OriginStream, n uint64) []byte {
	t.Helper()
	return ownFrameOf(t, stream, n, record.Launch{Node: stream.Origin, Incarnation: id(98)})
}

func ownFrameOf(t *testing.T, stream record.OriginStream, n uint64, creator record.Launch) []byte {
	t.Helper()
	r := record.NormalRecord{Stream: stream, Sequence: n, Operation: id(byte(1 + (79+n)%255)),
		Creator: creator, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
	if n > 1 {
		r.Payload = record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// writeJournal writes frames frames of stream as an earlier lifetime did.
func writeJournal(t *testing.T, disk segment.Backend, stream record.OriginStream, frames uint64) {
	t.Helper()
	j, err := NewSharedJournals(disk, sharedLimits).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= frames; n++ {
		if _, err := j.Append(t.Context(), ownFrame(t, stream, n)); err != nil {
			t.Fatal(err)
		}
	}
}

// tear leaves a half frame as the last file of stream.
func tear(t *testing.T, disk vfs.FS, stream record.OriginStream, n uint64) {
	t.Helper()
	raw := ownFrame(t, stream, n)
	name := segment.OriginDirectory(stream) + "/s0000000000000000000" + string(rune('0'+n)) + ".hfsn"
	f, err := disk.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), raw[:len(raw)/2], 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func streamsOf(js []*SharedJournal) (out []record.OriginStream) {
	for _, j := range js {
		out = append(out, j.Stream())
	}
	return out
}

// Earlier hands out the node's nonempty journals of the authority except the
// current one, open and once each.
func TestEarlierJournals(t *testing.T) {
	disk := newSyncDisk(t)
	other := earlierJournal(id(62))
	other.Configuration = id(16) // another configuration's stream is not this one's
	writeJournal(t, disk, earlierJournal(id(61)), 4)
	writeJournal(t, disk, earlierJournal(id(60)), 2)
	writeJournal(t, disk, earlierJournal(id(63)), 0)
	writeJournal(t, disk, earlierJournal(id(50)), 1)
	writeJournal(t, disk, other, 1)
	js := NewSharedJournals(disk, sharedLimits)
	got, err := js.Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if s := streamsOf(got); err != nil || len(s) != 2 || s[0] != earlierJournal(id(60)) || s[1] != earlierJournal(id(61)) {
		t.Fatalf("earlier journals %v, %v", s, err)
	}
	if n := got[1].Next(); n != 5 {
		t.Fatalf("next %d", n)
	}
	again, err := js.Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if err != nil || len(again) != 2 || again[0] != got[0] || again[1] != got[1] {
		t.Fatalf("a second source on the same directory: %v", err)
	}
}

// A listing is no evidence (review 105-3, P2). Whatever Earlier hands out
// survives a crash right after it, and a failed sync anywhere hands out
// nothing.
func TestEarlierJournalsAreDurable(t *testing.T) {
	stream := earlierJournal(id(60))
	// uncertain is what a lifetime leaves whose last append failed at its
	// file sync: complete bytes that no sync covered.
	uncertain := func() *syncDisk {
		disk := newSyncDisk(t)
		writeJournal(t, disk, stream, 1)
		j, err := NewSharedJournals(disk, sharedLimits).Journal(t.Context(), stream)
		if err != nil {
			t.Fatal(err)
		}
		disk.failAt = disk.syncs + 1
		if _, err := j.Append(t.Context(), ownFrame(t, stream, 2)); !errors.Is(err, errInjected) {
			t.Fatalf("append: %v", err)
		}
		disk.syncs, disk.failAt = 0, 0
		return disk
	}
	disk := uncertain()
	got, err := NewSharedJournals(disk, sharedLimits).Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if err != nil || len(got) != 1 || got[0].Next() != 3 {
		t.Fatalf("earlier: %d, %v", len(got), err)
	}
	disk.Crash()
	after, err := NewSharedJournals(disk, sharedLimits).Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if err != nil || len(after) != 1 || after[0].Next() != 3 {
		t.Fatalf("a crash took back a frame that was handed out: %d, %v", len(after), err)
	}
	steps := disk.syncs
	for step := 1; ; step++ {
		disk := uncertain()
		disk.failAt = step
		got, err := NewSharedJournals(disk, sharedLimits).Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
		if disk.syncs < step {
			if err != nil || step < 5 || steps == 0 {
				t.Fatalf("only %d syncs, %v", step-1, err)
			}
			break
		}
		if !errors.Is(err, errInjected) || len(got) != 0 {
			t.Fatalf("sync %d failed: %d journals, %v", step, len(got), err)
		}
	}
}

// One bad journal does not hold back the others, and is named.
func TestEarlierJournalsOneTorn(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(60)), 2)
	writeJournal(t, disk, earlierJournal(id(61)), 2)
	tear(t, disk, earlierJournal(id(60)), 3)
	got, err := NewSharedJournals(disk, sharedLimits).Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if s := streamsOf(got); len(s) != 1 || s[0] != earlierJournal(id(61)) {
		t.Fatalf("journals %v", s)
	}
	if err == nil || !strings.Contains(err.Error(), id(60).String()) {
		t.Fatalf("the torn journal is not named: %v", err)
	}
}

// A foreign name refuses the listing. The number of journals does not: each
// restart begins one, and one that is left out would stop every trim.
func TestEarlierJournalsRefusals(t *testing.T) {
	disk := newSyncDisk(t)
	const journals = 100
	for i := range journals {
		writeJournal(t, disk, earlierJournal(id(byte(100+i))), 1)
	}
	js := NewSharedJournals(disk, sharedLimits)
	got, err := js.Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if len(got) != journals || err != nil {
		t.Fatalf("%d journals, %v", len(got), err)
	}
	if err := disk.Mkdir(t.Context(), path.Dir(segment.OriginDirectory(earlierJournal(id(60))))+"/lost+found", 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err = js.Earlier(t.Context(), testAuthorityValue(), id(2), id(50)); err == nil || len(got) != 0 {
		t.Fatalf("a foreign name was passed over: %d journals, %v", len(got), err)
	}
}

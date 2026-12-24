package segment

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// setFixture is a source with the reserve on and no peers, in instances of the
// default size.
func setFixture(t *testing.T, frames uint32, instances int) (*anchorFixture, *OriginSource) {
	t.Helper()
	f := newAnchorFixture(t)
	f.limit = OriginLimits{Instance: Limits{Segments: int(frames)}, Instances: instances}
	s := f.mustOpen(t)
	if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	return f, s
}

func setFrame(t *testing.T, n uint64, payload any) []byte {
	t.Helper()
	r := originFixture()
	r.Sequence, r.Payload = n, payload
	r.Operation, _ = setStepOf(payload)
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func setRef(n uint64, kind uint16) record.NormalRef {
	r := originFixture()
	return record.NormalRef{Stream: r.Stream, Sequence: n, Creator: r.Creator, Kind: kind, SHA256: record.Hash{byte(n), byte(n >> 8), 1}}
}

func barrierOf(set byte, phase record.SnapshotPhase) record.SnapshotBarrier {
	b := record.SnapshotBarrier{Closure: id(0xc2), Set: id(set), Phase: phase, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	previous := setRef(1, record.NormalSnapshotBarrierKind)
	if phase != record.SnapshotRequested {
		b.Previous = &previous
	}
	switch phase {
	case record.SnapshotCutTaken:
		b.Checkpoint = &record.Hash{5}
		b.Cuts = []record.NormalCut{cutOf(1)}
		b.Floors = setFloors(1)
	case record.SnapshotReleased:
		b.Acks = []record.NormalRef{setRef(3, record.NormalSnapshotHoldAckKind)}
	case record.SnapshotAborted:
		b.Reason = 1
	}
	return b
}

func cutOf(volume uint16) record.NormalCut {
	ref := setRef(3, record.NormalSelectionKind)
	return record.NormalCut{Volume: record.UUID{0: 1, 14: byte(volume >> 8), 15: byte(volume)}, Selected: record.SelectedRef{
		Slot: record.OrderedSlot{Authority: record.Hash{4}, Sequencer: ref.Creator, Serial: 1}, Certificate: ref}}
}

func setFloors(n int) (out []record.SnapshotFloor) {
	for i := range n {
		s := originFixture().Stream
		s.Journal = record.UUID{0: 1, 14: byte(i >> 8), 15: byte(i)}
		out = append(out, record.SnapshotFloor{Stream: s, Floor: 1})
	}
	return out
}

func ackOf(set byte) record.SnapshotHoldAck {
	return record.SnapshotHoldAck{Closure: id(0xc2), Set: id(set), Node: id(3), Barrier: setRef(2, record.NormalSnapshotBarrierKind), Dataset: "p/d", DatasetGUID: 1,
		Snapshot: "p/d@t", SnapshotGUID: 2, CreateTXG: 3, HoldTag: "t", Holder: "h", Entry: record.Hash{9}}
}

func releaseOf(set byte, mode record.SnapshotReleaseMode, floors int) record.BackupRelease {
	r := record.BackupRelease{Closure: id(0xc2), Set: id(set), Mode: mode, Barrier: setRef(4, record.NormalSnapshotBarrierKind), Released: setFloors(floors)}
	hash, previous := record.Hash{7}, setRef(5, record.NormalBackupReleaseKind)
	switch mode {
	case record.ReleaseReplace:
		r.SetDigest, r.Inventory, r.Installed = &hash, &record.InventoryRef{Sequence: 1, Digest: hash}, setFloors(floors)
	case record.ReleaseDiscard:
		r.Approval = &hash
	case record.ReleaseRetire:
		r.Approval, r.Previous = &hash, &previous
	}
	return r
}

func (f *anchorFixture) put(t *testing.T, s *OriginSource, payload any) error {
	t.Helper()
	b := setFrame(t, s.next, payload)
	next, admits := s.next, s.Admits(b)
	_, err := s.Append(f.ctx, b)
	if (err == nil) != (admits == nil) {
		t.Fatalf("admits %v, append %v", admits, err)
	}
	if err != nil && (!errors.Is(err, ErrNoRoom) || s.next != next || s.err != nil) {
		t.Fatalf("refusal at %d: %v", next, err)
	}
	return err
}

func (f *anchorFixture) mustPut(t *testing.T, s *OriginSource, payload any) {
	t.Helper()
	if err := f.put(t, s, payload); err != nil {
		t.Fatalf("%T at %d: %v", payload, s.next, err)
	}
}

// fillUp appends new work until the source refuses it.
func (f *anchorFixture) fillUp(t *testing.T, s *OriginSource) {
	t.Helper()
	for {
		_, err := s.Append(f.ctx, originFrame(t, s.next))
		if errors.Is(err, ErrNoRoom) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// The bounds that the room is counted with hold for the largest records.
func TestSetRecordsFitTheirRoom(t *testing.T) {
	long := func(n int) string { return strings.Repeat("d", n) }
	cut, end, ack := barrierOf(1, record.SnapshotCutTaken), barrierOf(1, record.SnapshotReleased), ackOf(1)
	cut.Floors, cut.Cuts, end.Acks = setFloors(4096), nil, nil
	for i := range uint16(64) {
		cut.Cuts = append(cut.Cuts, cutOf(i))
		ack.Children = append(ack.Children, record.SnapshotChild{Dataset: long(253) + string([]byte{'a' + byte(i/26), 'a' + byte(i%26)}), DatasetGUID: 1, SnapshotGUID: 1})
	}
	for i := range uint64(setAcks) {
		end.Acks = append(end.Acks, setRef(i+1, record.NormalSnapshotHoldAckKind))
	}
	ack.Dataset, ack.Snapshot, ack.HoldTag, ack.Holder = long(255), long(255)+"@"+long(255), long(255), long(255)
	for _, c := range []struct {
		name    string
		payload any
		room    int64
	}{
		{"cut", cut, setCutBytes}, {"ack", ack, setAckBytes}, {"end", end, setEndBytes},
		{"replace", releaseOf(1, record.ReleaseReplace, 4096), setReleaseBytes}, {"retire", releaseOf(1, record.ReleaseRetire, 4096), setReleaseBytes},
	} {
		if n := int64(len(setFrame(t, 1<<40, c.payload))); n > c.room || n < c.room*8/10 && c.name != "retire" {
			t.Errorf("%s: %d bytes in a room of %d", c.name, n, c.room)
		}
	}
}

// A set that began ends whatever else fills the stream: each of its records is
// taken, both ways to release it too, and new work gets the room back.
func TestSetEndsInAFullStream(t *testing.T) {
	aborted, released := barrierOf(1, record.SnapshotAborted), barrierOf(1, record.SnapshotReleased)
	for name, c := range map[string]struct {
		records []any
		left    []int // frames owed after each
	}{
		"replaced":  {[]any{barrierOf(1, record.SnapshotCutTaken), ackOf(1), released, releaseOf(1, record.ReleaseReplace, 1), releaseOf(1, record.ReleaseRetire, 1)}, []int{259, 258, 2, 1, 0}},
		"discarded": {[]any{barrierOf(1, record.SnapshotCutTaken), released, releaseOf(1, record.ReleaseDiscard, 1)}, []int{259, 2, 0}},
		"aborted":   {[]any{barrierOf(1, record.SnapshotCutTaken), aborted, releaseOf(1, record.ReleaseDiscard, 1)}, []int{259, 1, 0}},
		"no cut":    {[]any{aborted}, []int{0}},
	} {
		t.Run(name, func(t *testing.T) {
			f, s := setFixture(t, 40, 9)
			f.fillTo(t, s, 2)
			f.mustPut(t, s, barrierOf(1, record.SnapshotRequested))
			if got := s.Reserve(); got.Owed != 260 || got.Sets != 1 {
				t.Fatalf("after REQUESTED: %+v", got)
			}
			for i, p := range c.records {
				f.fillUp(t, s)
				f.mustPut(t, s, p)
				if got := s.Reserve(); got.Owed != c.left[i] || got.Short || (got.Sets == 0) != (c.left[i] == 0) {
					t.Fatalf("after record %d: %+v, want %d owed", i, got, c.left[i])
				}
			}
			f.fillUp(t, s)
			if want := uint64(9*40 - releaseRoomFrames + 1); s.next != want {
				t.Fatalf("new work stops at %d, without a set at %d", s.next, want)
			}
		})
	}
}

// fillTo appends new work up to position n.
func (f *anchorFixture) fillTo(t *testing.T, s *OriginSource, n uint64) {
	t.Helper()
	for s.next <= n {
		if _, err := s.Append(f.ctx, originFrame(t, s.next)); err != nil {
			t.Fatal(err)
		}
	}
}

// A set that might not end is not begun: without room for all of it, and where
// an instance is smaller than its largest record.
func TestSetWithoutRoomIsNotBegun(t *testing.T) {
	f, s := setFixture(t, 40, 9)
	f.fillTo(t, s, 90)
	if err := f.put(t, s, barrierOf(1, record.SnapshotRequested)); err == nil {
		t.Fatal("REQUESTED taken without room for its set")
	}
	if got := s.Reserve(); got.Full || got.Sets != 0 || got.Owed != 0 {
		t.Fatalf("after the refusal: %+v", got)
	}
	f.fillTo(t, s, 91) // other new work goes on

	small := newAnchorFixture(t)
	small.limit = OriginLimits{Instance: Limits{Segments: 400, Bytes: setReleaseBytes - 1}, Instances: 1024}
	s = small.mustOpen(t)
	if err := s.ReserveRelease(small.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	small.fillTo(t, s, 1)
	if err := small.put(t, s, barrierOf(1, record.SnapshotRequested)); err == nil {
		t.Fatal("REQUESTED taken although a release may not fit into an instance")
	}
}

// Records of sets that began in another stream are taken like others that
// finish something: they leave what is owed, but not all release frames.
func TestRecordsOfAnotherStreamsSet(t *testing.T) {
	for name, p := range map[string]any{"end": barrierOf(1, record.SnapshotAborted), "release": releaseOf(1, record.ReleaseDiscard, 1)} {
		f, s := setFixture(t, 40, 2)
		f.fillUp(t, s)
		if f.mustPut(t, s, p); s.Reserve().Sets != 0 {
			t.Fatalf("%s: a set was opened: %+v", name, s.Reserve())
		}
		if err := f.put(t, s, ackOf(1)); err == nil {
			t.Fatalf("%s: a hold-ack without its CUT taken as finishing", name)
		}
	}
}

// ReserveRelease finds the sets in the stream, and one whose REQUESTED a trim
// removed keeps its room: its end does not depend on that frame.
func TestSetsOutliveATrimAndAreFoundAgain(t *testing.T) {
	f, s := setFixture(t, 40, 12)
	f.mustPut(t, s, barrierOf(1, record.SnapshotRequested))
	f.fillTo(t, s, 41)
	f.mustPut(t, s, barrierOf(1, record.SnapshotCutTaken))
	want := s.Reserve()
	if want.Sets != 1 || want.Owed != 259 {
		t.Fatalf("after CUT: %+v", want)
	}
	again := f.mustOpen(t)
	if err := again.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	if got := again.Reserve(); got != want {
		t.Fatalf("found again: %+v, want %+v", got, want)
	}
	f.trimFirst(t, s)
	if err := s.Reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Reserve(); s.first == 1 || got.Sets != 1 || got.Owed != 259 {
		t.Fatalf("after a trim to %d: %+v", s.first, got)
	}
	again = f.mustOpen(t)
	if err := again.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	if got := again.Reserve(); got.Sets != 1 || got.Owed != 259 {
		t.Fatalf("found from its CUT: %+v", got)
	}
}

// A record of a set takes the set's room only up to the size that was counted for
// it. A larger one would eat the room of the records behind it.
func TestLargerSetRecordIsNotCounted(t *testing.T) {
	_, s := setFixture(t, 4096, 4)
	s.sets[id(1)] = setRequested.begins()
	for step, size := range map[setStep]int64{setCut: setCutBytes, setAck: setAckBytes, setReleased: setEndBytes, setAborted: setEndBytes, setReplaced: setReleaseBytes, setDropped: setReleaseBytes} {
		f := slotFrame{set: id(1), setStep: step, size: size}
		if !s.countedSet(f) {
			t.Errorf("step %d: a record of the counted size is not counted", step)
		}
		if f.size++; s.countedSet(f) {
			t.Errorf("step %d: a record of %d bytes takes a room of %d", step, f.size, size)
		}
	}
}

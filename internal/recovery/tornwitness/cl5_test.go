package tornwitness

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func cl5Anchor(t *testing.T, stream record.OriginStream, basis uint8, kind uint16) []byte {
	t.Helper()
	raw, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 1, First: 3, Basis: basis, LastHash: record.Hash{4}, Checkpoint: record.Hash{5},
		Ref: record.NormalRef{Stream: stream, Sequence: 2, Creator: record.Launch{Node: stream.Origin, Incarnation: id(91)}, Kind: kind, SHA256: record.Hash{6}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Task cl5, C8: the scan says what the emergency tools left, of the journal in question and of
// any other. A copy that was trimmed is none of it.
func TestCl5WhatTheEmergencyToolsLeave(t *testing.T) {
	peer := streamBy(11, 21)
	d := newDisk(t)
	d.put(fileOf("replica-v3", torn, segment.OriginAnchorName(1)), cl5Anchor(t, torn, segment.AnchorRelease, record.NormalSourceReleaseKind))
	if r, err := d.scan(nil); err != nil || len(r.Emergency) != 0 {
		t.Fatalf("a trimmed copy: %+v, %v", r.Emergency, err)
	}
	d = newDisk(t)
	name := fileOf("replica-v3", torn, segment.OriginAnchorName(1))
	d.put(name, cl5Anchor(t, torn, segment.AnchorResync, record.NormalReplicaPolicyKind))
	r, err := d.scan(nil)
	if want := []Emergency{{Journal: StreamText(torn), Path: name, Kind: EmergencyResync}}; err != nil || !slices.Equal(r.Emergency, want) {
		t.Fatalf("a resynced copy: %+v, %v", r.Emergency, err)
	}
	// Of another journal the frames before the anchor could have named the frame, and nothing has them.
	d = newDisk(t)
	d.put(fileOf("replica-v3", peer, segment.OriginAnchorName(1)), cl5Anchor(t, peer, segment.AnchorResync, record.NormalReplicaPolicyKind))
	if _, err := d.scan(nil); !errors.Is(err, ErrUnread) || !strings.Contains(err.Error(), "a copy that was resynced") || !strings.Contains(err.Error(), "from 1 to 2") {
		t.Fatalf("a resynced copy of another journal: %v", err)
	}
	for _, stream := range []record.OriginStream{torn, peer} {
		for _, file := range []string{fmt.Sprintf("s%020d.%064x.frame", 2, 7), fmt.Sprintf("s%020d.%064x.partial", 2, 7)} {
			d = newDisk(t)
			name = fileOf("origin-v3/divergent-evidence", stream, file)
			d.put(name, encode(t, stream, 2, record.NormalFrontier{Stream: peer, Received: 1, Durable: 1}))
			r, err = d.scan(nil)
			if want := []Emergency{{Journal: StreamText(stream), Path: name, Kind: EmergencySetAside}}; err != nil || !slices.Equal(r.Emergency, want) {
				t.Fatalf("%s: %+v, %v", name, r.Emergency, err)
			}
		}
	}
}

// What was set aside where no journal can be told makes the disk unreadable, and the list is bounded.
func TestCl5SetAsideWithoutAJournal(t *testing.T) {
	d := newDisk(t)
	d.put("origin-v3/divergent-evidence/stray", []byte("x"))
	if _, err := d.scan(nil); err == nil || !strings.Contains(err.Error(), "set aside outside of a stream's directory") {
		t.Fatal(err)
	}
	d = newDisk(t)
	for n := range maxEmergency + 5 {
		d.put(fileOf("origin-v3/divergent-evidence", streamBy(11, 21), fmt.Sprintf("s%020d.%064x.frame", n+1, 7)), []byte("x"))
	}
	if r, err := d.scan(nil); err != nil || len(r.Emergency) != maxEmergency {
		t.Fatalf("%d listed, %v", len(r.Emergency), err)
	}
}

// REVIEW-cl5.md, L1: a disk with the note of a loss says so, and its copy of the journal in
// question proves to be younger only by a whole frame of the live copy, before the cut one, that
// names an own journal of this disk's node which is on the disk and has no note.
func TestCl5L1TheProofOfAYoungerCopy(t *testing.T) {
	own, noted, gone, other := streamBy(11, 21), streamBy(11, 22), streamBy(11, 23), streamBy(12, 24)
	base := func(t *testing.T) disk {
		d := newDisk(t)
		d.copyOf("origin-v3", own, 2)
		d.copyOf("origin-v3", noted, 2)
		d.copyOf("replica-v3", other, 2)
		d.put(fileOf("replica-lost-v3", noted, "lost"), []byte("why\n"))
		d.put(fileOf("replica-lost-v3", other, "lost"), []byte("why\n"))
		d.copyOf("replica-v3", torn, 2)
		return d
	}
	names := func(n uint64, stream record.OriginStream) []byte {
		return encode(t, torn, n, record.NormalFrontier{Stream: stream, Received: 1, Durable: 1})
	}
	for name, c := range map[string]struct {
		put  func(d disk)
		want *Younger
	}{
		"no frame names a journal of this node":       {func(disk) {}, nil},
		"frame 3 names an own journal without a note": {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, own)) }, &Younger{Frame: 3, Journal: StreamText(own)}},
		"it names an own journal with a note":         {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, noted)) }, nil},
		"it names an own journal that is not here":    {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, gone)) }, nil},
		"it names a journal of another node":          {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, other)) }, nil},
		"the frame is in another tree than the copy":  {func(d disk) { d.put(fileOf("replica-quarantine-v3", torn, frameName(1)), names(1, own)) }, nil},
		"the own journal got its note later": {func(d disk) {
			d.put(fileOf("replica-v3", torn, frameName(3)), names(3, own))
			d.put(fileOf("replica-lost-v3", own, "tmp-1"), nil)
		}, nil},
	} {
		d := base(t)
		c.put(d)
		r, err := d.scan(nil)
		if err != nil || r.Noted < 2 {
			t.Fatalf("%s: %d noted, %v", name, r.Noted, err)
		}
		if (r.Younger == nil) != (c.want == nil) || c.want != nil && *r.Younger != *c.want {
			t.Errorf("%s: %+v, want %+v", name, r.Younger, c.want)
		}
	}
	d := newDisk(t)
	d.copyOf("origin-v3", own, 2)
	d.copyOf("replica-v3", torn, 2)
	if r, err := d.scan(nil); err != nil || r.Noted != 0 {
		t.Fatalf("a disk without a note: %d noted, %v", r.Noted, err)
	}
}

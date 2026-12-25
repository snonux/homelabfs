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

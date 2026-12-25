package tornwitness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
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

// cl5NotedOwn is the file replica-lost-v3/noted-own as the spec has it, written here by hand so
// that the test says what the format is.
func cl5NotedOwn(own ...record.OriginStream) []byte {
	names := make([]string, 0, len(own))
	for _, s := range own {
		names = append(names, StreamText(s))
	}
	slices.Sort(names)
	const format = "homelabfs.journal-noted-own/1"
	sum := sha256.Sum256([]byte(format + "\n" + strings.Join(names, "\n") + "\n"))
	raw, _ := json.MarshalIndent(struct {
		Format string   `json:"format"`
		Own    []string `json:"own"`
		Check  string   `json:"check"`
	}{format, names, hex.EncodeToString(sum[:])}, "", " ")
	return append(raw, '\n')
}

// REVIEW-cl5.md, L1 and M1: a disk with the note of a loss says so, and its copy of the journal
// in question proves to be younger only by a whole frame of the live copy, before the cut one,
// that names an own journal of this disk's node which is on the disk and has no note; and only
// if the file noted-own is whole, each name in it has its note, and each own journal with a
// note is in it. M2: a disk without a note has nothing to prove and is given no proof.
func TestCl5L1TheProofOfAYoungerCopy(t *testing.T) {
	own, noted, gone, other := streamBy(11, 21), streamBy(11, 22), streamBy(11, 23), streamBy(12, 24)
	list := "replica-lost-v3/noted-own"
	base := func(t *testing.T) disk {
		d := newDisk(t)
		d.copyOf("origin-v3", own, 2)
		d.copyOf("origin-v3", noted, 2)
		d.copyOf("replica-v3", other, 2)
		d.put(fileOf("replica-lost-v3", noted, "lost"), []byte("why\n"))
		d.put(fileOf("replica-lost-v3", other, "lost"), []byte("why\n"))
		d.put(list, cl5NotedOwn(noted))
		d.copyOf("replica-v3", torn, 2)
		return d
	}
	names := func(n uint64, stream record.OriginStream) []byte {
		return encode(t, torn, n, record.NormalFrontier{Stream: stream, Received: 1, Durable: 1})
	}
	proof := func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, own)) }
	with := func(more func(d disk)) func(d disk) { return func(d disk) { proof(d); more(d) } }
	half := cl5NotedOwn(noted)
	for name, c := range map[string]struct {
		put  func(d disk)
		want *Younger
	}{
		"no frame names a journal of this node":       {func(disk) {}, nil},
		"frame 3 names an own journal without a note": {proof, &Younger{Frame: 3, Journal: StreamText(own)}},
		"it names an own journal with a note":         {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, noted)) }, nil},
		"it names an own journal that is not here":    {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, gone)) }, nil},
		"it names a journal of another node":          {func(d disk) { d.put(fileOf("replica-v3", torn, frameName(3)), names(3, other)) }, nil},
		"the frame is in another tree than the copy":  {func(d disk) { d.put(fileOf("replica-quarantine-v3", torn, frameName(1)), names(1, own)) }, nil},
		"the own journal got its note later":          {with(func(d disk) { d.put(fileOf("replica-lost-v3", own, "tmp-1"), nil) }), nil},
		"M1: the list is not there, as with every build before it": {with(func(d disk) {
			if err := d.Unlink(t.Context(), list); err != nil {
				t.Fatal(err)
			}
		}), nil},
		"M1: only the temporary file of the list":         {with(func(d disk) { _ = d.Unlink(t.Context(), list); d.put("replica-lost-v3/tmp-1", cl5NotedOwn(noted)) }), nil},
		"M1: a temporary file beside the whole list":      {with(func(d disk) { d.put("replica-lost-v3/tmp-1", nil) }), &Younger{Frame: 3, Journal: StreamText(own)}},
		"M1: the list is half":                            {with(func(d disk) { d.put(list, half[:len(half)/2]) }), nil},
		"M1: the list is empty":                           {with(func(d disk) { d.put(list, nil) }), nil},
		"M1: the list has another check":                  {with(func(d disk) { d.put(list, []byte(strings.Replace(string(half), "\"check\": \"", "\"check\": \"0", 1))) }), nil},
		"M1: the list is of a later format":               {with(func(d disk) { d.put(list, []byte(strings.Replace(string(half), "noted-own/1", "noted-own/2", 1))) }), nil},
		"M1: the list lacks an own journal with a note":   {with(func(d disk) { d.put(list, cl5NotedOwn()) }), nil},
		"M1: the list names a journal whose note is gone": {with(func(d disk) { d.put(list, cl5NotedOwn(noted, gone)) }), nil},
		"M1: the list names the journal that proves":      {with(func(d disk) { d.put(list, cl5NotedOwn(noted, own)) }), nil},
		"M1: a note was begun for the journal that proves, and only its directory is there": {with(func(d disk) {
			if err := d.Mkdir(t.Context(), path.Dir(fileOf("replica-lost-v3", own, "lost")), 0o700); err != nil {
				t.Fatal(err)
			}
		}), nil},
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
	proof(d)
	if r, err := d.scan(nil); err != nil || r.Noted != 0 || r.Younger != nil {
		t.Fatalf("M2, a disk without a note: %d noted, proof %+v, %v", r.Noted, r.Younger, err)
	}
}

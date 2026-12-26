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
	const format = "homelabfs.journal-noted-own/2"
	sum := sha256.Sum256([]byte(format + "\n" + strings.Join(names, "\n") + "\n"))
	raw, _ := json.MarshalIndent(struct {
		Format string   `json:"format"`
		Own    []string `json:"noted"`
		Check  string   `json:"check"`
	}{format, names, hex.EncodeToString(sum[:])}, "", " ")
	return append(raw, '\n')
}

// cl5Was marks the cases in which the rule of cl5-l1 before 2026-12-25 gave a proof that a
// copy was younger than the noting (REVIEW-cl5.md, L1 and M1).
type cl5Was struct{}

// Turned round on 2026-12-25 (docs/spec/Checkpoints-W3-noted-disks.md): the proof of a younger
// copy is not built any more. Each of its cases, with a proof then or without, is a disk with
// the trace of a loss and counts for nothing; with the list file of those builds it cannot
// even be read. A disk without replica-lost-v3 counts, whatever its frames name (M2).
func TestCl5L1TheProofOfAYoungerCopy(t *testing.T) {
	j := cl5Proof{t: t, own: streamBy(11, 21), noted: streamBy(11, 22), gone: streamBy(11, 23), other: streamBy(12, 24)}
	read := 0
	for name, c := range j.cases() {
		for _, list := range []bool{true, false} {
			d := j.base()
			c.put(d)
			if !list {
				_ = d.Unlink(t.Context(), cl5List)
			}
			r, err := d.scan(nil)
			if err == nil && (r.Trace == "" || r.Unproved() == "") {
				t.Errorf("%s (with the list: %v): the disk counts: %+v", name, list, r)
			}
			if err == nil {
				read++
			}
		}
	}
	if read == 0 {
		t.Error("no case was read")
	}
	d := newDisk(t)
	d.copyOf("origin-v3", j.own, 2)
	d.copyOf("replica-v3", torn, 2)
	j.proof(d)
	if r, err := d.scan(nil); err != nil || r.Trace != "" || r.Unproved() != "" {
		t.Fatalf("M2, a disk without a note: %+v, %v", r, err)
	}
}

// cl5Proof has the journals of TestCl5L1TheProofOfAYoungerCopy: three of this disk's node, one
// without a note, one with a note and one that is not on the disk, and one of another node.
type cl5Proof struct {
	t                       *testing.T
	own, noted, gone, other record.OriginStream
}

const cl5List = "replica-lost-v3/noted-own"

// base is a disk whose noting is whole, with a copy of the journal in question.
func (j cl5Proof) base() disk {
	d := newDisk(j.t)
	d.copyOf("origin-v3", j.own, 2)
	d.copyOf("origin-v3", j.noted, 2)
	d.copyOf("replica-v3", j.other, 2)
	d.put(fileOf("replica-lost-v3", j.noted, "lost"), []byte("why\n"))
	d.put(fileOf("replica-lost-v3", j.other, "lost"), []byte("why\n"))
	d.put(cl5List, cl5NotedOwn(j.noted, j.other))
	d.copyOf("replica-v3", torn, 2)
	return d
}

// names puts frame n of the copy, or of another tree, which names stream.
func (j cl5Proof) names(d disk, tree string, n uint64, stream record.OriginStream) {
	d.put(fileOf(tree, torn, frameName(n)), encode(j.t, torn, n, record.NormalFrontier{Stream: stream, Received: 1, Durable: 1}))
}

func (j cl5Proof) proof(d disk) { j.names(d, "replica-v3", 3, j.own) }

type cl5ProofCase struct {
	put  func(d disk)
	want *cl5Was
}

// cases: the names with "M1: " have the proving frame and a noting that is not whole.
func (j cl5Proof) cases() map[string]cl5ProofCase {
	yes := &cl5Was{}
	with := func(more func(d disk)) func(d disk) { return func(d disk) { j.proof(d); more(d) } }
	list := func(raw []byte) cl5ProofCase { return cl5ProofCase{with(func(d disk) { d.put(cl5List, raw) }), nil} }
	whole := cl5NotedOwn(j.noted, j.other)
	gone := func(d disk) {
		if err := d.Unlink(j.t.Context(), cl5List); err != nil {
			j.t.Fatal(err)
		}
	}
	return map[string]cl5ProofCase{
		"no frame names a journal of this node":                    {func(disk) {}, nil},
		"frame 3 names an own journal without a note":              {j.proof, yes},
		"it names an own journal with a note":                      {func(d disk) { j.names(d, "replica-v3", 3, j.noted) }, nil},
		"it names an own journal that is not here":                 {func(d disk) { j.names(d, "replica-v3", 3, j.gone) }, nil},
		"it names a journal of another node":                       {func(d disk) { j.names(d, "replica-v3", 3, j.other) }, nil},
		"the frame is in another tree than the copy":               {func(d disk) { j.names(d, "replica-quarantine-v3", 1, j.own) }, nil},
		"a temporary file beside the whole list":                   {with(func(d disk) { d.put("replica-lost-v3/tmp-1", nil) }), yes},
		"M1: the list is not there, as with every build before it": {with(gone), nil},
		"M1: only the temporary file of the list":                  {with(func(d disk) { gone(d); d.put("replica-lost-v3/tmp-1", whole) }), nil},
		"M1: the list is half":                                     list(whole[:len(whole)/2]),
		"M1: the list is empty":                                    list(nil),
		"M1: the list has another check":                           list([]byte(strings.Replace(string(whole), "\"check\": \"", "\"check\": \"0", 1))),
		"M1: the list is of a later format":                        list([]byte(strings.Replace(string(whole), "noted-own/2", "noted-own/3", 1))),
		"M1: the list lacks an own journal with a note":            list(cl5NotedOwn(j.other)),
		"M1: the list lacks a copy with a note (P1)":               list(cl5NotedOwn(j.noted)),
		"M1: the list is of format 1, own journals only":           list(cl5ListFile("homelabfs.journal-noted-own/1", "own", []record.OriginStream{j.noted})),
		"M1: the list names a journal whose note is gone":          list(cl5NotedOwn(j.noted, j.other, j.gone)),
		"M1: the list names the journal that proves":               list(cl5NotedOwn(j.noted, j.other, j.own)),
		"M1: a note is an empty file":                              {with(func(d disk) { d.put(fileOf("replica-lost-v3", j.other, "lost"), nil) }), nil},
		"it names an own journal up to 0, before its first frame (P3)": {func(d disk) {
			d.put(fileOf("replica-v3", torn, frameName(3)), encode(j.t, torn, 3, record.NormalFrontier{Stream: j.own}))
		}, nil},
		"M1: the own journal got its note later": {with(func(d disk) { d.put(fileOf("replica-lost-v3", j.own, "tmp-1"), nil) }), nil},
		"M1: a note was begun for the journal that proves, and only its directory is there": {with(func(d disk) {
			if err := d.Mkdir(j.t.Context(), path.Dir(fileOf("replica-lost-v3", j.own, "lost")), 0o700); err != nil {
				j.t.Fatal(err)
			}
		}), nil},
	}
}

// The list of noted journals of the builds of cl5-l1 before 2026-12-25 is not written or read
// any more (its codec went out with the proof). Whole, half or of either format it is a file
// outside of a journal's directory, and the disk cannot be read: fail closed.
func TestCl5M1TheListOfNotedOwnJournals(t *testing.T) {
	x, y := streamBy(11, 21), streamBy(11, 22)
	whole := cl5NotedOwn(x, y)
	for name, raw := range map[string][]byte{
		"whole":    whole,
		"half":     whole[:len(whole)/2],
		"nothing":  nil,
		"format 1": cl5ListFile("homelabfs.journal-noted-own/1", "own", []record.OriginStream{x, y}),
	} {
		d := newDisk(t)
		d.copyOf("replica-v3", torn, 2)
		d.put(cl5List, raw)
		if _, err := d.scan(nil); !errors.Is(err, ErrUnread) || !strings.Contains(err.Error(), cl5List) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

package survey

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// twoOf are the disks and sets of the nodes 1 and 2 as Pair gives them, with one copy of A's journal for both. Nothing of
// it is shared with another call.
func twoOf(t *testing.T, seed uint64) (record.NormalAuthority, []Disk, []Set) {
	t.Helper()
	h := newHistory(t, seed)
	h.run()
	var disks []Disk
	var sets []Set
	for n := 1; n <= 2; n++ {
		d, s := h.sealedDisk(n)
		disks, sets = append(disks, d), append(sets, s)
	}
	journals := []Journal{{Stream: streamOf(0)}}
	for i := range 6 {
		k := uint64(i + 1)
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(0), Sequence: k + 1, Operation: uid(1), Creator: launchOf(0), Payload: record.OriginSeal{Segment: uid(1), First: k, Last: k, Bytes: 1, SHA256: record.Hash{1}}})
		if err != nil {
			t.Fatal(err)
		}
		journals[0].Frames = append(journals[0].Frames, raw)
	}
	at := journals[0].Frames[1]
	ref, err := record.NormalReference(at)
	if err != nil {
		t.Fatal(err)
	}
	for i := range disks {
		disks[i].Journals = journals
		disks[i].Statements, disks[i].Selected = []selection.Statement{{Stream: streamOf(0), Through: 2, Frame: &ref}}, 3
	}
	return h.auth, disks, sets
}

// Whatever two surveys can differ in changes the digest, and the order in which a node has the two reports does not.
func TestTheDigestOfASurvey(t *testing.T) {
	digest := func(change func(disks []Disk, sets []Set)) record.Hash {
		a, disks, sets := twoOf(t, 5)
		change(disks, sets)
		out, err := Digest(a, Both{Disks: disks}, sets...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := digest(func([]Disk, []Set) {})
	if got := digest(func(_ []Disk, sets []Set) { slices.Reverse(sets) }); got != want || got == (record.Hash{}) {
		t.Fatal("the other node, which has the other report first, comes to another digest")
	}
	seen := map[record.Hash]string{want: "nothing"}
	first := func(disks []Disk) *Journal { return &disks[0].Journals[0] }
	for name, change := range map[string]func(disks []Disk, sets []Set){
		"a shorter journal":     func(d []Disk, _ []Set) { first(d).Frames = first(d).Frames[:5] },
		"no last journal":       func(d []Disk, _ []Set) { d[0].Journals = nil },
		"an empty journal more": func(d []Disk, _ []Set) { d[0].Journals = append(d[0].Journals, Journal{Stream: streamOf(1)}) },
		"another frame in the middle": func(d []Disk, _ []Set) {
			first(d).Frames[2] = bytes.ToUpper(slices.Concat(first(d).Frames[2], []byte("x")))
		},
		"two frames change places":    func(d []Disk, _ []Set) { f := first(d).Frames; f[2], f[3] = f[3], f[2] },
		"another report":              func(_ []Disk, s []Set) { s[1].Refs[0].SHA256[0]++ },
		"another launch":              func(d []Disk, _ []Set) { d[1].Reporter.Incarnation[0]++ },
		"another lifetime":            func(d []Disk, _ []Set) { d[1].Lifetimes[0].Incarnation[0]++ },
		"RAM that was kept":           func(d []Disk, _ []Set) { d[0].LostRAM = !d[0].LostRAM },
		"another slot":                func(d []Disk, _ []Set) { d[1].Selected++ },
		"a checkpoint with less":      func(d []Disk, _ []Set) { d[1].Statements[0].Through-- },
		"a checkpoint of another":     func(d []Disk, _ []Set) { r := *d[1].Statements[0].Frame; r.SHA256[0]++; d[1].Statements[0].Frame = &r },
		"a statement without a frame": func(d []Disk, _ []Set) { d[1].Statements[0].Frame = nil },
		"no statement":                func(d []Disk, _ []Set) { d[1].Statements = nil },
	} {
		got := digest(change)
		if as, ok := seen[got]; ok {
			t.Errorf("%s changes no more than %s", name, as)
		}
		seen[got] = name
	}
	for name, basis := range map[string]Basis{
		"A is given up":                      {GivenUp: []record.Launch{launchOf(nA)}, Own: selection.OwnNone},
		"with another proof":                 {GivenUp: []record.Launch{launchOf(nA)}, Own: selection.OwnUnaccepted},
		"another launch of A, and the first": {GivenUp: []record.Launch{launchOf(nA), launchOf(nO)}, Own: selection.OwnNone},
	} {
		a, disks, sets := twoOf(t, 5)
		got, err := Digest(a, Both{Disks: disks, Basis: basis}, sets...)
		if as, ok := seen[got]; ok || err != nil {
			t.Errorf("%s changes no more than %s: %v", name, as, err)
		}
		seen[got] = name
	}
}

// Of the copies only the ends of the keeper's own journals are said. What a recovery wrote behind its report comes at any time
// and is no word; work there is one.
func TestTheEndsOfCopies(t *testing.T) {
	h := threeNodes(t, 1)
	h.write(nC, true, 5)
	d, set := h.sealedDisk(nC)
	own := ownOf(&d, streamOf(nC)).Frames
	at := func(raw []byte) record.NormalRef {
		_, ref, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	through, _ := set.Through(streamOf(nC))
	end, report := at(own[through-1]), at(own[through])
	work := end
	work.Sequence += 4
	other := end
	other.Stream.Origin = launchOf(nA).Node
	empty := report
	empty.Stream.Journal = uid(0x99)
	for name, x := range map[string]struct{ last, want []record.NormalRef }{
		"the end of the report":     {[]record.NormalRef{end, other}, []record.NormalRef{end}},
		"a shorter copy":            {[]record.NormalRef{at(own[0])}, []record.NormalRef{at(own[0])}},
		"the report behind it":      {[]record.NormalRef{report}, []record.NormalRef{end}},
		"work behind it":            {[]record.NormalRef{work}, []record.NormalRef{work}},
		"a report in a later start": {[]record.NormalRef{empty}, nil},
	} {
		if got := EndsOfCopies(set, x.last); !slices.Equal(got, x.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// What is said to be proven of a lost A is held against the reports: a node takes no word that these deny, and gives no other.
func TestTheBasisIsHeldAgainstTheReports(t *testing.T) {
	for name, x := range map[string]struct {
		lives, accepted bool
		basis           Basis
		want            error
	}{
		"nobody is given up":          {true, false, Basis{}, nil},
		"B lives and accepted none":   {true, false, Basis{[]record.Launch{launchOf(nA)}, selection.OwnUnaccepted}, nil},
		"A had no clients":            {false, false, Basis{[]record.Launch{launchOf(nA)}, selection.OwnNone}, nil},
		"B was started again":         {false, false, Basis{[]record.Launch{launchOf(nA)}, selection.OwnUnaccepted}, ErrPair},
		"B lives and accepted one":    {true, true, Basis{[]record.Launch{launchOf(nA)}, selection.OwnNone}, ErrOwnDenied},
		"C is given up":               {true, false, Basis{[]record.Launch{launchOf(nC)}, selection.OwnUnaccepted}, ErrPair},
		"a proof of nobody":           {true, false, Basis{nil, selection.OwnNone}, ErrPair},
		"given up without its reason": {false, false, Basis{[]record.Launch{launchOf(nA)}, selection.OwnUnknown}, ErrPair},
	} {
		w := newLostWorld(t, 3, nC, 2, 0, x.lives)
		w.accepted = x.accepted
		_, reports := w.without()
		b := Both{Reports: reports, Basis: x.basis}
		if err := b.Check(w.auth, w.promise()); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A frame of another attempt's report is kept by its name alone. That is the same frame.
func TestTheDigestOfFramesThatAreLeft(t *testing.T) {
	a, disks, sets := twoOf(t, 6)
	whole, err := Digest(a, Both{Disks: disks}, sets...)
	if err != nil {
		t.Fatal(err)
	}
	j := disks[0].Journals[0]
	ref, err := record.NormalReference(j.Frames[3])
	if err != nil {
		t.Fatal(err)
	}
	j.Left, j.Frames = []Left{{Ref: ref}}, slices.Delete(slices.Clone(j.Frames), 3, 4)
	disks[0].Journals[0] = j
	if got, err := Digest(a, Both{Disks: disks}, sets...); err != nil || got != whole {
		t.Fatal(got, whole, err)
	}
}

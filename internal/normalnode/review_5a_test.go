package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 5a (r15-one-order-5, 370b0766), my own attacks: an answered write
// that a recovery reads as nothing, and two recoveries over other disks that decide
// otherwise. Report: REVIEW-r15-5a.md on r15-review-5a. A test that shows a finding logs
// it and says "cured" once it no longer occurs.

// look5aRead is what a recovery over in reads of C's writes: "waits" or "refused" with the
// error, else the outcomes in the order of the slots ("nothing" for none).
func look5aRead(in origintxn.RecoverInput) (string, error) {
	r, err := origintxn.Recover(in)
	switch {
	case errors.Is(err, origintxn.ErrWaiting):
		return "waits", err
	case err != nil:
		return "refused", err
	}
	var out []string
	for _, w := range r.OthersWrites() {
		if w.Commit {
			out = append(out, "COMMIT")
		} else {
			out = append(out, "DECLINE")
		}
	}
	if len(out) == 0 {
		return "nothing", nil
	}
	return strings.Join(out, " "), nil
}

// look5aGrantOfC is the place in A's journal of the n-th ordinary grant to another origin
// (from 1): the index of its frame and its sequence in A's stream.
func look5aGrantOfC(t *testing.T, in origintxn.RecoverInput, a record.Launch, n int) (index int, sequence uint64) {
	t.Helper()
	for _, j := range in.Journals {
		if j.Node != a.Node {
			continue
		}
		for k, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if g, ok := r.Payload.(record.NormalGrant); ok && g.OriginLaunch.Node != a.Node && g.Recipient.Node == a.Node {
				if n--; n == 0 {
					ref, err := record.NormalReference(raw)
					if err != nil {
						t.Fatal(err)
					}
					return k, ref.Sequence
				}
			}
		}
	}
	t.Fatalf("A's journal has no such grant")
	return 0, 0
}

// look5aOlderA is in with A's disk in an older state: its journal, its sealed disk and its
// ledger end before the frame at index, whose sequence is given. With lagging, no other
// disk says more of A's stream than that, as replicas that had not copied the rest.
func look5aOlderA(t *testing.T, in origintxn.RecoverInput, a record.UUID, index int, sequence uint64, lagging bool) origintxn.RecoverInput {
	t.Helper()
	out := in
	out.Journals = slices.Clone(in.Journals)
	kept := map[string]bool{}
	for i, j := range out.Journals {
		if j.Node == a {
			out.Journals[i].Frames = slices.Clone(j.Frames[:index])
			for _, raw := range out.Journals[i].Frames {
				kept[string(raw)] = true
			}
		}
	}
	out.Witnesses = slices.Clone(in.Witnesses)
	for i, wt := range out.Witnesses {
		d := wt.Disk
		if d.Node != a && !lagging {
			continue
		}
		d.Ends = slices.Clone(d.Ends)
		for k, e := range d.Ends {
			if e.Stream.Origin != a {
				continue
			}
			frames := map[uint64]record.NormalRef{}
			for q, ref := range e.Frames {
				if q < sequence {
					frames[q] = ref
				}
			}
			e.Frames, e.Through = frames, min(e.Through, sequence-1)
			d.Ends[k] = e
		}
		d.Statements = slices.Clone(d.Statements)
		for k, s := range d.Statements {
			if s.Stream.Origin != a {
				continue
			}
			s.Through = min(s.Through, sequence-1)
			if s.Frame != nil && s.Frame.Sequence >= sequence {
				s.Frame = nil
			}
			d.Statements[k] = s
		}
		if d.Node == a {
			wt.Ledger = slices.DeleteFunc(slices.Clone(wt.Ledger), func(raw []byte) bool { return !kept[string(raw)] })
			d.Selected = 0
		} else {
			d.Selected = 0 // it copied no certificate behind that
		}
		wt.Disk = d
		out.Witnesses[i] = wt
	}
	return out
}

// An answered write, A's disk in an older state, and the origin's disk not handed in.
// Before this slice a recovery without C's disk waited for it, whatever A's disk had. Now
// A's certificates stand for C's journal, and A's journal is believed for what A granted.
// If A's disk came back older than the write (a restored snapshot, a replica of the disk
// that is behind), its journal has neither grant nor certificate, nothing waits, and the
// recovery reads nothing where a client was answered (O1). With C's disk handed in, the
// same older disk of A is found out.
func TestLook5aAnOlderDiskOfAWithoutTheOriginsDisk(t *testing.T) {
	w := answeredOfC(t, 551)
	a, c := w.nodes[roleA].launch, w.nodes[roleC].launch.Node
	in := w.othersInput(true)
	if got, err := look5aRead(in); got != "COMMIT" {
		t.Fatalf("with every disk as it is: %s (%v)", got, err)
	}
	index, sequence := look5aGrantOfC(t, in, a, 1)
	lost := 0
	for _, x := range []struct {
		name    string
		lagging bool
		hideC   bool
	}{
		{"A older, C's disk handed in, the others as they are", false, false},
		{"A older, C's disk handed in, the others not ahead of A", true, false},
		{"A older, C's disk not handed in, B's disk as it is", false, true},
		{"A older, C's disk not handed in, B's disk not ahead of A", true, true},
	} {
		older := look5aOlderA(t, in, a.Node, index, sequence, x.lagging)
		if x.hideC {
			older = withoutC(older, c)
		}
		got, err := look5aRead(older)
		switch {
		case got == "nothing" && !x.hideC:
			t.Fatalf("%s: the recovery reads nothing although C's disk has the write", x.name)
		case got == "nothing":
			lost++
			t.Errorf("O1: %s: the recovery reads nothing of a write that C's client was answered for, and no error says so", x.name)
		case x.hideC && (got != "waits" || !strings.Contains(err.Error(), "A's certificates alone")):
			// Turned round with the cure (5b0): without C's disk the recovery waits, by a name.
			t.Errorf("%s: %s (%v), and not a wait that names why A's certificates are not enough", x.name, got, err)
		default:
			t.Logf("%s: %s (%v)", x.name, got, err)
		}
	}
	if lost == 0 {
		t.Log("O1 is cured: an older disk of A without C's disk is not read as a chain without the write")
	}
	// Certificates alone never let it go on: also with A's disk as it is.
	if got, err := look5aRead(withoutC(in, c)); got != "waits" || !strings.Contains(err.Error(), "A's certificates alone") {
		t.Fatalf("every disk as it is, C's disk not handed in: %s (%v)", got, err)
	}
}

// look5aLostChoice is in with C's journal and C's own journal on its sealed disk ending
// before C's first choice. What C's disk says of the other nodes' journals stays, unlike
// in the author's shortenDisk: a disk that lost the end of its own journal still has its
// copies.
func look5aLostChoice(t *testing.T, in origintxn.RecoverInput, c record.UUID) origintxn.RecoverInput {
	t.Helper()
	out := in
	out.Journals = slices.Clone(in.Journals)
	sequence := uint64(0)
	for i, j := range out.Journals {
		if j.Node != c {
			continue
		}
		for k, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, choice := r.Payload.(record.OriginChoice); choice {
				ref, err := record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				out.Journals[i].Frames, sequence = slices.Clone(j.Frames[:k]), ref.Sequence
				break
			}
		}
	}
	if sequence == 0 {
		t.Fatal("C's journal has no choice")
	}
	out.Witnesses = slices.Clone(in.Witnesses)
	for i, wt := range out.Witnesses {
		if wt.Disk.Node != c {
			continue
		}
		d := wt.Disk
		d.Ends = slices.Clone(d.Ends)
		for k, e := range d.Ends {
			if e.Stream.Origin != c {
				continue
			}
			frames := map[uint64]record.NormalRef{}
			for q, ref := range e.Frames {
				if q < sequence {
					frames[q] = ref
				}
			}
			e.Frames, e.Through = frames, min(e.Through, sequence-1)
			d.Ends[k] = e
		}
		wt.Disk = d
		out.Witnesses[i] = wt
	}
	return out
}

// The sealed disk that the survey drops. Two writes of C, both answered. A's disk comes
// back in the state before the second grant, and C's own journal lost its end before its
// first choice. C's disk is handed in, and it still says what it copied of A's stream and
// which slot it saw selected. Since C's journal lost a certified choice, C counts as a node
// without a disk, and its sealed disk is taken out of the survey whole, with what it says
// of A (O2). The test logs what the recovery reads, and what C's disk said that would
// have shown A's older state.
func TestLook5aTheSealedDiskOfAJournalThatLostItsChoice(t *testing.T) {
	w := newPowerWorld(t, 552, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	for _, name := range []string{"three", "four"} {
		if _, effect := w.toldC(w.asksOfC(name)); !effect {
			t.Fatalf("C's client was not answered for %q", name)
		}
	}
	w.cut(true)
	a, c := w.nodes[roleA].launch, w.nodes[roleC].launch.Node
	in := w.othersInput(true)
	if got, err := look5aRead(in); got != "COMMIT COMMIT" {
		t.Fatalf("with every disk as it is: %s (%v)", got, err)
	}
	if got, err := look5aRead(look5aLostChoice(t, in, c)); got != "COMMIT COMMIT" {
		t.Fatalf("C's journal lost its choices, A's certificates are there: %s (%v)", got, err)
	}
	index, sequence := look5aGrantOfC(t, in, a, 2)
	says := ""
	for _, wt := range in.Witnesses {
		if wt.Disk.Node != c {
			continue
		}
		through := uint64(0)
		for _, s := range wt.Disk.Statements {
			if s.Stream.Origin == a.Node {
				through = max(through, s.Through)
				if s.Frame != nil {
					through = max(through, s.Frame.Sequence)
				}
			}
		}
		for _, e := range wt.Disk.Ends {
			if e.Stream.Origin == a.Node {
				through = max(through, e.Through)
			}
		}
		says = fmt.Sprintf("C's disk speaks of A's stream up to frame %d and of slot %d as selected; A's older journal ends at frame %d", through, wt.Disk.Selected, sequence-1)
	}
	// A older; only A's own disk is changed, and B's as a replica that is not ahead of A.
	// C's disk keeps every word about A.
	older := look5aOlderA(t, in, a.Node, index, sequence, false)
	for i, wt := range older.Witnesses {
		if wt.Disk.Node != a.Node && wt.Disk.Node != c {
			lag := look5aOlderA(t, older, a.Node, index, sequence, true)
			older.Witnesses[i] = lag.Witnesses[i]
		}
	}
	whole, wholeErr := look5aRead(older)
	lostChoice, err := look5aRead(look5aLostChoice(t, older, c))
	t.Logf("A older, C's journal whole: %s (%v)", whole, wholeErr)
	t.Log(says)
	switch lostChoice {
	case "COMMIT":
		t.Fatalf("O2: A older, C's journal without its choices, C's disk handed in: the recovery reads one COMMIT and no second write, with no error; what C's disk says of A was dropped with it")
	case "COMMIT COMMIT":
		t.Fatal("the second write is read from nowhere")
	case "waits", "refused":
		// Turned round with the cure (5b0): what C's disk says of A stays in force.
		t.Logf("O2 is cured: A older, C's journal without its choices: %s (%v)", lostChoice, err)
	default:
		t.Fatalf("A older, C's journal without its choices: %s (%v)", lostChoice, err)
	}
}

// Pairs of recoveries over the same history with other disks handed in. A's power is cut
// at each sync behind C's request; then each recovery gets one of: every disk; C's disk
// not handed in; C's journal without its choice; C's disk in the state before its fragment;
// C's disk not handed in but the copy that a first recovery over every disk keeps (H3).
// An answered write is never read as no write, which the test asks. Two of them that say
// COMMIT and "no write" (nothing or DECLINE) for the same history are logged (O3): then
// what a successor shows depends on which state of C's disk its recovery was given, in
// either order. One that waits or refuses decides nothing.
func TestLook5aTwoRecoveriesWithOtherDisks(t *testing.T) {
	seen := map[string]int{}
	for at := 1; ; at++ {
		w := newPowerWorld(t, 553, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		operation := w.asksOfC("three")
		cut := w.dark()
		_, answered := w.toldC(operation)
		w.net.lose.set(nil)
		w.cut(true)
		c := w.nodes[roleC].launch.Node
		in := w.othersInput(true)
		variants := map[string]origintxn.RecoverInput{"every disk": in, "without C's disk": withoutC(in, c)}
		if lost, ok := w.withoutCsChoice(); ok {
			variants["C's journal without its choice"] = lost
		}
		if older, ok := look5aBeforeFragment(t, w.othersInput(true), c); ok { // an input of its own: shortenDisk changes it
			variants["C's disk before its fragment"] = older
		}
		// Turned round with the cure (5b0): the recoveries follow each other, in every order of
		// two, and the second has what the first kept (Recovered.Volatile), as a successor
		// keeps it before it serves. Then the second never says otherwise than the first.
		for x, vx := range variants {
			first, err := origintxn.Recover(vx)
			got, _ := look5aRead(vx)
			seen[x+": "+got]++
			if answered && (got == "nothing" || got == "DECLINE") {
				t.Fatalf("cut %d, %s: C's client was answered and the recovery reads %s", at, x, got)
			}
			if err != nil {
				continue
			}
			for y, vy := range variants {
				vy.Equivalents = append(slices.Clone(vy.Equivalents), first.Volatile()...)
				then, err := look5aRead(vy)
				if then != got && then != "waits" && then != "refused" {
					t.Errorf("O3: cut %d (answered: %v): %q reads %s, and behind it %q reads %s (%v)", at, answered, x, got, y, then, err)
					seen["O3"]++
				}
			}
		}
		if !cut {
			break
		}
	}
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range seen {
			if !yield(k) {
				return
			}
		}
	}) {
		t.Logf("%3d  %s", seen[k], k)
	}
	if seen["O3"] == 0 {
		t.Log("O3 does not occur: no two of these recoveries say COMMIT and no write for one history")
	}
}

// look5aBeforeFragment is in with C's journal and C's own journal on its sealed disk ending
// before C's first fragment of an ordinary write, as a disk that came back older than the
// write. ok is false if C's journal has none.
func look5aBeforeFragment(t *testing.T, in origintxn.RecoverInput, c record.UUID) (out origintxn.RecoverInput, ok bool) {
	t.Helper()
	out = in
	out.Journals = slices.Clone(in.Journals)
	for i, j := range out.Journals {
		if j.Node != c {
			continue
		}
		for k, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			f, fragment := r.Payload.(record.OriginFragment)
			if !fragment {
				continue
			}
			if g, err := record.DecodeNormal(f.GrantBytes); err != nil {
				continue
			} else if _, ordinary := g.Payload.(record.NormalGrant); !ordinary {
				continue
			}
			out.Journals[i].Frames = slices.Clone(j.Frames[:k])
			out.Witnesses = slices.Clone(in.Witnesses)
			shortenDisk(t, &out, c, uint64(k))
			return out, true
		}
	}
	return in, false
}

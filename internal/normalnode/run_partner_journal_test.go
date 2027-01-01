package normalnode

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What B kept in memory is in its journal before its report for a takeover (r15 slice 7a).

// keeping is a closure with transactions whose A lost its power, and B as the maker of its report.
type keeping struct {
	*powerWorld
	control *vfs.Simulator // of B
	ofC     *vfs.Simulator // the same of C
	ofA     *vfs.Simulator // and of an A that stays
	old     record.NormalAuthority
	promise record.TransitionPromise
	b       record.Launch
	before  *origintxn.Takeover // what old began from, nil for the first authority
	stays   bool                // A stays, and B is the lost node
	third   bool                // A stays and so does B, and C is the lost node
}

// lost is the role of the node that is lost.
func (k *keeping) lost() int {
	switch {
	case k.third:
		return roleC
	case k.stays:
		return roleB
	}
	return roleA
}

// pairRoles are the two nodes of a takeover, the next sequencer first.
func (k *keeping) pairRoles() []int {
	return slices.DeleteFunc([]int{roleA, roleB, roleC}, func(role int) bool { return role == k.lost() })
}

func (k *keeping) lostLaunch() record.Launch {
	switch {
	case k.third:
		return k.nodes[roleC].launch
	case k.stays:
		return k.old.OwnerPartner
	}
	return k.old.Sequencer
}

// newKeeping has as many transactions as renames, and one own write of A's if own.
func newKeeping(t *testing.T, seed uint64, renames int, own bool) *keeping {
	t.Helper()
	k := &keeping{powerWorld: newPowerWorld(t, seed, vfs.Lose)}
	if !k.begin() || renames > 0 && !k.work(renames) {
		t.Fatal("dark")
	}
	if own {
		w, _ := k.own("own")
		if err := k.accepted(w); err != nil {
			t.Fatal(err)
		}
	}
	return k.over(t)
}

// over makes the world one whose authority a takeover ends.
func (k *keeping) over(t *testing.T) *keeping {
	t.Helper()
	k.old, k.b, k.promise = k.authority, k.nodes[roleB].launch, attemptOver(t, k.authority)
	for _, d := range []**vfs.Simulator{&k.control, &k.ofC, &k.ofA} {
		var err error
		if *d, err = vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose}); err != nil {
			t.Fatal(err)
		}
	}
	if k.lost() == roleB {
		return k // it has nobody who could
	}
	if _, err := k.journals().Journal(t.Context(), k.ownOf()); err != nil { // a node that serves has one
		t.Fatal(err)
	}
	return k
}

func (k *keeping) journals() *SharedJournals { return k.journalsOf(roleB) }

func (k *keeping) journalsOf(role int) *SharedJournals {
	return k.nodes[role].r.roles.cfg.Journals.(*SharedJournals)
}

func (k *keeping) ownOf() record.OriginStream {
	return originStream(k.old, k.b.Node, k.nodes[roleB].r.roles.cfg.Journal)
}

// report is what newReport makes at B, of its launch that runs now.
func (k *keeping) report() *nodeReport { return k.reportOf(roleB) }

func (k *keeping) reportOf(role int) *nodeReport {
	k.t.Helper()
	repl, self, control := k.nodes[role].r, k.nodes[role].launch, k.control
	switch role {
	case roleA:
		control = k.ofA
	case roleC:
		control = k.ofC
	}
	still, err := NewReplication(self, nil) // the look is that of a node whose catch-up has no round
	if err != nil {
		k.t.Fatal(err)
	}
	still.roles = repl.roles
	n := &Node{repl: still, journal: k.power[role]}
	n.catchUp.Store(&CatchUp{self: self, repl: still, journals: k.journalsOf(role)})
	r := &nodeReport{authority: k.old, promise: k.promise, self: self, current: repl.roles.cfg.Journal, lifetimes: slices.Clone(k.launches[role]), lostRAM: true,
		journals: k.journalsOf(role), seals: reportSeals{control, k.promise.Transition},
		look: func(ctx context.Context) planDisk { return n.planDisk(ctx, k.old, k.promise.PredecessorAuthority) }, now: time.Now}
	if self == k.b { // as newReport asks it of the launch that lived
		_, ram, err := partnerLedger{streamLedger{k.journals(), k.old, self.Node, repl.roles.cfg.Journal}, &repl.roles.partners}.Preserve(k.t.Context())
		if err != nil {
			k.t.Fatal(err)
		}
		r.lostRAM = ram != participant.RAMEmpty
	}
	if role != roleB {
		return r
	}
	if err := r.keepsOf(k.t.Context(), &repl.roles.partners, k.promise.PredecessorAuthority); err != nil {
		k.t.Fatal(err)
	}
	return r
}

// kept is what B's journal has of the set.
func (k *keeping) kept(r *nodeReport) (frames [][]byte, whole bool) {
	k.t.Helper()
	d, err := r.read(k.t.Context())
	if err != nil {
		k.t.Fatal(err)
	}
	frames, whole, err = survey.Kept(k.old, d.disk.Journals)
	if err != nil {
		k.t.Fatal(err)
	}
	return frames, whole
}

func sameFrames(x, y [][]byte) bool {
	x, y = slices.Clone(x), slices.Clone(y)
	slices.SortFunc(x, bytes.Compare)
	slices.SortFunc(y, bytes.Compare)
	return slices.EqualFunc(x, y, bytes.Equal)
}

// The set is all that B's roles kept, also if that is nothing, and it is work that the report covers. Neither a repeat nor another
// attempt writes one more record of it.
func TestAPartnerReportsWhatItKept(t *testing.T) {
	for name, c := range map[string]struct {
		renames int
		own     bool
		most    int
	}{"nothing": {}, "an own write": {own: true, most: 4}, "transactions and an own write": {renames: 2, own: true, most: 100}} {
		t.Run(name, func(t *testing.T) {
			k := newKeeping(t, 9101, c.renames, c.own)
			sealed, err := k.nodes[roleB].r.roles.partners.Seal(k.promise.PredecessorAuthority)
			if err != nil || (len(sealed) == 0) != (c.most == 0) || len(sealed) > c.most {
				t.Fatalf("B kept %d frames: %v", len(sealed), err)
			}
			r := k.report()
			out, err := r.seal(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			frames, whole := k.kept(r)
			if !whole || !sameFrames(frames, sealed) {
				t.Fatalf("whole %v, %d of %d frames", whole, len(frames), len(sealed))
			}
			last := out.Set.Records[len(out.Set.Records)-1]
			if through, ok := out.Set.Through(k.ownOf()); !ok || through != uint64(len(sealed))+1 || last.LostRAM != (len(sealed) > 0) || last.Continuity == last.LostRAM || out.Set.Unknown() {
				t.Fatalf("the report has B's journal up to %d of %d, %+v", through, len(sealed)+1, last)
			}
			other := &nodeReport{} // also one that had taken the memory for empty has it lost, if there is a frame in the set
			if err := other.keepsOf(t.Context(), &k.nodes[roleB].r.roles.partners, k.promise.PredecessorAuthority); err != nil || other.kept == nil || other.lostRAM != (len(sealed) > 0) {
				t.Fatalf("lost %v of %d frames: %v", other.lostRAM, len(sealed), err)
			}
			said := map[record.NormalRef]bool{} // the report says of A's journal that these frames were on its disk
			for _, s := range out.Report.Disk.Statements {
				if s.Frame != nil && s.Through == s.Frame.Sequence {
					said[*s.Frame] = true
				}
			}
			for _, raw := range sealed {
				if ref, err := record.NormalReference(raw); err != nil || !said[ref] {
					t.Fatalf("nothing says that A had frame %d of kind %d: %v", ref.Sequence, ref.Kind, err)
				}
			}
			next := k.journals().opened(k.ownOf()).Next()
			if again, err := k.report().seal(t.Context()); err != nil || !slices.Equal(again.Set.Refs, out.Set.Refs) || k.journals().opened(k.ownOf()).Next() != next {
				t.Fatalf("a repeat wrote something: %v", err)
			}
			k.promise.Transition = id(202)
			if _, err := k.report().seal(t.Context()); err != nil {
				t.Fatal(err)
			}
			if now := k.journals().opened(k.ownOf()).Next(); now != next+uint64(len(out.Set.Frames)) {
				t.Fatalf("another attempt wrote %d frames and not only its report", now-next)
			}
			if again, whole := k.kept(k.report()); !whole || !slices.EqualFunc(again, frames, bytes.Equal) {
				t.Fatal("another attempt changed the set")
			}
		})
	}
}

// A successor recovers from what is in B's journal, with the reports beside it, exactly what it recovers from B's memory.
func TestARecoveryReadsTheSetOfTheJournal(t *testing.T) {
	k := newKeeping(t, 9102, 2, true)
	r := k.report()
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	frames, whole := k.kept(r)
	for i := range k.configs {
		k.configs[i].runs.ownWrites = true
	}
	k.cut(false)
	if len(k.sealed) != 1 || !whole || !sameFrames(frames, k.sealed[0].Frames) {
		t.Fatalf("%d seals, whole %v", len(k.sealed), whole)
	}
	k.sealed[0].Frames = frames
	if !k.begin() || !k.work(3) || !k.shows("own") {
		t.Fatal("the successor lost something")
	}
}

// B stops at each write of the set. Behind a write that nobody knows the end of this launch says no more, and the next one has a
// set that is not whole and says that the memory is lost. Behind the last one all is as if nothing had happened.
func TestACutWithinTheSetIsNoSet(t *testing.T) {
	for at, whole := 1, false; !whole; at++ {
		if at > 100 {
			t.Fatal("no end")
		}
		k := newKeeping(t, 9103, 1, true)
		r := k.report()
		of := r.kept.next.Of
		k.power[roleB].mu.Lock()
		k.power[roleB].at = k.power[roleB].syncs + at
		k.power[roleB].mu.Unlock()
		_, err := r.seal(t.Context())
		if err == nil {
			t.Fatalf("sync %d: the report is there", at)
		}
		if _, err := r.seal(t.Context()); err == nil {
			t.Fatalf("sync %d: a second try went on behind an unknown end", at)
		}
		written := r.kept.next.Place - 1
		k.boot(roleB)
		next := k.report()
		if next.kept != nil || !next.lostRAM {
			t.Fatalf("sync %d: the next launch has the memory of the last one", at)
		}
		out, err := next.seal(t.Context())
		if err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
		for _, c := range out.Set.Records {
			if !c.LostRAM {
				t.Fatalf("sync %d: %+v", at, c)
			}
		}
		var frames [][]byte
		if frames, whole = k.kept(next); whole != (written > of) || whole && len(frames) != int(of) || !whole && frames != nil {
			t.Fatalf("sync %d: %d of %d records were written, the set is whole %v with %d frames", at, written, of+1, whole, len(frames))
		}
	}
}

// Whoever waits for something no longer than its time goes on later where it ended.
func TestTheSetGoesOnWhereItEnded(t *testing.T) {
	var s keptSet
	if err := s.take(record.Hash{1}, [][]byte{{3}, {1}, {2}, {1}}); err != nil {
		t.Fatal(err)
	}
	var got []record.PartnerKept
	never := errors.New("never")
	for range 20 {
		n := 0
		err := s.write(func(p record.PartnerKept) error {
			if n++; n > 1 {
				return never
			}
			got = append(got, p)
			return nil
		})
		if err == nil {
			break
		}
		if !errors.Is(err, never) || !errors.Is(err, errKeptEnd) {
			t.Fatal(err)
		}
	}
	if len(got) != 4 || !got[3].Closes() || s.write(func(record.PartnerKept) error { return never }) != nil {
		t.Fatalf("%+v", got)
	}
	var frames [][]byte
	for i, p := range got {
		if p.Place != uint32(i+1) || p.Of != 3 || p.Set != got[0].Set {
			t.Fatalf("%+v", p)
		}
		if !p.Closes() {
			frames = append(frames, p.Frame)
		}
	}
	if !sameFrames(frames, [][]byte{{1}, {2}, {3}}) || record.PartnerSet(record.Hash{1}, frames) != got[0].Set {
		t.Fatalf("%x", frames)
	}
	var other keptSet
	if err := other.take(record.Hash{1}, [][]byte{{2}, {3}, {1}}); err != nil || other.next.Set != s.next.Set {
		t.Fatal("the order in which the roles give the frames changes the set")
	}
	for _, raw := range [][]byte{nil, make([]byte, record.MaxKeptFrame+1)} {
		if err := new(keptSet).take(record.Hash{1}, [][]byte{{1}, raw}); !errors.Is(err, survey.ErrTooLarge) {
			t.Fatalf("%d bytes: %v", len(raw), err)
		}
	}
}

// Kept takes a set as B writes it and nothing else.
func TestWhatIsNoSetOfThePartner(t *testing.T) {
	k := newKeeping(t, 9104, 1, true)
	r := k.report()
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	d, err := r.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nextview.FromDisks([]survey.Disk{d.disk}); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a takeover without transactions goes on over them: %v", err)
	}
	i := slices.IndexFunc(d.disk.Journals, func(j survey.Journal) bool { return j.Stream == k.ownOf() })
	frames, _, err := survey.Kept(k.old, d.disk.Journals)
	if err != nil {
		t.Fatal(err)
	}
	set := d.disk.Journals[i].Frames[:len(frames)+1]
	as := func(at int, change func(*record.NormalRecord, *record.PartnerKept)) []byte {
		rec, err := record.DecodeNormal(set[at])
		if err != nil {
			t.Fatal(err)
		}
		p := rec.Payload.(record.PartnerKept)
		change(&rec, &p)
		rec.Payload = p
		raw, err := record.EncodeNormal(rec)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	n := len(frames)
	for name, c := range map[string]struct {
		frames [][]byte
		wrong  bool
	}{
		"no record":             {nil, false},
		"without the last one":  {set[:n], false},
		"without the first one": {set[1:], true},
		"without one between":   {slices.Concat(set[:1], set[2:]), true},
		"the last one twice":    {slices.Concat(set, set[n:]), true},
		"too early to tell":     {[][]byte{set[1]}, true},
		"first of more frames":  {slices.Concat([][]byte{as(0, func(_ *record.NormalRecord, p *record.PartnerKept) { p.Of++ })}, set[1:]), true},
		"one twice":             {slices.Concat(set[:1], set), true},
		"two sets":              {slices.Concat(set, set), true},
		"in another order":      {slices.Concat([][]byte{set[1], set[0]}, set[2:]), true},
		"of another launch":     {slices.Concat(set[:n], [][]byte{as(n, func(r *record.NormalRecord, _ *record.PartnerKept) { r.Creator.Incarnation[0] ^= 1 })}), true},
		"of another authority":  {slices.Concat(set[:n], [][]byte{as(n, func(_ *record.NormalRecord, p *record.PartnerKept) { p.Authority[0] ^= 1 })}), true},
		"of another set":        {slices.Concat(set[:n], [][]byte{as(n, func(_ *record.NormalRecord, p *record.PartnerKept) { p.Set[0] ^= 1 })}), true},
		"of more frames":        {slices.Concat(set[:n], [][]byte{as(n, func(_ *record.NormalRecord, p *record.PartnerKept) { p.Of++; p.Place++ })}), true},
		"another frame":         {slices.Concat([][]byte{as(0, func(_ *record.NormalRecord, p *record.PartnerKept) { p.Frame = frames[1] })}, set[1:]), true},
	} {
		got, whole, err := survey.Kept(k.old, []survey.Journal{{Stream: k.ownOf(), Frames: c.frames}})
		if whole || got != nil || errors.Is(err, survey.ErrKept) != c.wrong || !c.wrong && err != nil {
			t.Errorf("%s: whole %v, %d frames, %v", name, whole, len(got), err)
		}
	}
	elsewhere := k.ownOf()
	elsewhere.Origin = k.nodes[roleC].launch.Node
	if _, whole, err := survey.Kept(k.old, []survey.Journal{{Stream: elsewhere, Frames: set}}); whole || err != nil {
		t.Errorf("in a journal of another node: %v, %v", whole, err)
	}
}

// A role that lost what it kept has no set, and so has a node without one: the report says that the memory is lost.
func TestAPartnerWithoutItsMemoryHasNoSet(t *testing.T) {
	k := newKeeping(t, 9105, 1, false)
	for name, hash := range map[string]record.Hash{"another authority": {9}, "a role that lost its memory": k.promise.PredecessorAuthority} {
		if name != "another authority" {
			p := k.nodes[roleB].r.roles.partners.of(hash)
			p.lock.Lock()
			p.Phases().Lose()
			p.lock.Unlock()
		}
		r := &nodeReport{lostRAM: true}
		if err := r.keepsOf(t.Context(), &k.nodes[roleB].r.roles.partners, hash); err != nil || r.kept != nil || !r.lostRAM {
			t.Errorf("%s: %+v, %v", name, r.kept, err)
		}
	}
}

// The report of a real node takes the roles of its own launch, and of the partner alone.
func TestANodeReportsTheSetOfItsRoles(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		h, n, _ := servesOn(t, role)
		js := n.repl.roles.cfg.Journals.(*SharedJournals)
		n.journal = js.backend
		n.catchUp.Store(&CatchUp{self: n.repl.local, repl: n.repl, roles: n.repl.roles.cfg, journals: js})
		own := originStream(h.auth, id(2), n.repl.roles.cfg.Journal)
		j, err := js.Journal(t.Context(), own)
		if err != nil {
			t.Fatal(err)
		}
		a := h.auth
		a.OwnerPartner = n.repl.local // C never has such a role; if it had one, it would not be asked for it
		partner, err := n.repl.roles.partners.For(memory.Config{Self: n.repl.local, Authority: a, Baseline: record.Hash{1}, Limits: n.repl.roles.memoryLimits()}, rand.Reader, func() {})
		if err != nil {
			t.Fatal(err)
		}
		n.repl.roles.partners.kept[h.hash()] = partner
		next, p := j.Next(), h.promiseBody(h.promise(5))
		h.closes(n, 0)
		out, err := n.sealReport(t.Context(), p)
		if err != nil {
			t.Fatalf("role %d: %v", role, err)
		}
		var ref record.NormalRef // the first new frame
		_, err = j.EachBack(t.Context(), func(_ []byte, at record.NormalRef) (bool, error) {
			if at.Sequence >= next {
				ref = at
			}
			return at.Sequence > next, nil
		})
		if err != nil || (ref.Kind == record.NormalPartnerKeptKind) != (role == roleB) || out.Set.Unknown() {
			t.Fatalf("role %d: the first new frame is of kind %d: %v", role, ref.Kind, err)
		}
	}
}

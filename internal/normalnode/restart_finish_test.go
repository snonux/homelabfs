package normalnode

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// openSeal is A and what node C's restart gives it, after C stopped at the k-th message
// of its second write.
type openSeal struct {
	c      *clientWorld
	a      *closure
	x      serialExclusion
	s      recovery.Submission
	tail   [][]byte
	ticket *RestartSeal
}

func openSealAt(t *testing.T, seed uint64, k int64) *openSeal {
	t.Helper()
	return openSealOf(t, seed, k, false)
}

// openSealOf is openSealAt. With cut, a power cut has taken a fragment at the end of C's
// disk: C sends it before it is synced, and A may have it.
func openSealOf(t *testing.T, seed uint64, k int64, cut bool) *openSeal {
	t.Helper()
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: 5 * time.Second}, simLimits, rolls, withRights)
	c.writes(roleC, "first")
	c.net.settle()
	at := c.lost(c.ac, k)
	if _, err := c.create(roleC, "second"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-at:
	case <-time.After(100 * time.Millisecond): // the write has fewer messages
	}
	c.net.settle()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	c.away(roleC, c.ac)
	c.net.settle()
	scan := scanOfC(t, c)
	if n := len(scan.Frames); cut && scan.Frames[n-1].Ref.Kind == record.NormalFragmentKind {
		scan.Frames = scan.Frames[:n-1]
		scan.Inspection.VerifiedThrough, scan.Inspection.Last = uint64(n-1), &scan.Frames[n-2].Ref
	}
	o := &openSeal{c: c, a: c.closureOfA(), s: clientSubmissionOf(t, c, scan)}
	next := c.nodes[roleC].identity()
	next.Incarnation = o.s.Successor.Incarnation
	sessions := RestartSessions{Node: c.hosts[roleA]}
	desc, err := sessions.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.Negotiate(cluster.Identity{Node: next.Node, Incarnation: next.Incarnation, Cluster: c.authority.Cluster}, id(198), desc); err != nil {
		t.Fatal(err)
	}
	r := c.nodes[roleA].r
	o.x = serialExclusion{authority: c.authority, old: c.nodes[roleC].launch, successor: o.s.Successor, attempt: o.s.Attempt, exclusion: o.s.Exclusion, continuous: true}
	o.ticket = &RestartSeal{sessions: sessions, prior: r.exclusion(next.Node), report: o.s.Reports[0].Ref, attestation: o.s.Attestation, exclusion: &o.x, proposal: o.s.Reports[0].Raw}
	o.tail = recovery.LastFrames(scan.Frames)
	return o
}

// seal reports whether A sealed the report with that tail.
func (o *openSeal) seal(tail [][]byte) bool {
	o.x.allowOpen(tail)
	out, err := o.a.firstPublishedSeal(o.c.t.Context(), o.x, o.s.Attestation, o.s.Reports[0].Raw, record.Time{})
	if err != nil {
		o.c.t.Fatal(err)
	}
	o.ticket.raw, o.ticket.unstaged = out.Seal, out.Grant
	return out.Durable && out.Hold == recovery.Running
}

func (o *openSeal) activate(decline []byte) error {
	if decline == nil {
		return o.activateWith()
	}
	return o.activateWith(decline)
}

func (o *openSeal) activateWith(added ...[]byte) error {
	return o.ticket.applyPublished(o.c.t.Context(), o.x, o.s.Reports[0].Raw, added, false)
}

func (o *openSeal) write() record.OpenWrite {
	w, ok := record.OpenWriteOf(o.tail)
	if !ok {
		o.c.t.Fatal("no open write")
	}
	return w
}

// choice is a choice of creator for w at position.
func (o *openSeal) choice(w record.OpenWrite, value uint8, position uint64, creator record.Launch) []byte {
	o.c.t.Helper()
	fragment, err := record.NormalReference(w.Fragment)
	if err != nil {
		o.c.t.Fatal(err)
	}
	p := record.OriginChoice{Grant: w.GrantRef, Slot: w.Grant.Slot, Choice: value, Fragment: []record.NormalRef{fragment}}
	if value == 1 {
		prepared := o.prepared(w)
		p.Prepared = &prepared
	}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: fragment.Stream, Sequence: position, Operation: w.Grant.Operation, Creator: creator, Payload: p})
	if err != nil {
		o.c.t.Fatal(err)
	}
	return raw
}

func (o *openSeal) prepared(w record.OpenWrite) (out record.NormalRef) {
	for _, ref := range o.a.frames.Refs() {
		if raw, _ := o.a.frames.Frame(ref); ref.Kind == record.NormalAcceptanceKind {
			if f, err := record.DecodeNormal(raw); err == nil && f.Operation == w.Grant.Operation {
				return ref
			}
		}
	}
	o.c.t.Fatal("A never accepted the write")
	return out
}

func (o *openSeal) result(w record.OpenWrite, choice []byte, position uint64, creator record.Launch) []byte {
	o.c.t.Helper()
	raw, err := w.EndFrame(o.ticket.Certificate(), choice, position, creator, record.Time{Seconds: 5})
	if err != nil {
		o.c.t.Fatal(err)
	}
	return raw
}

func (o *openSeal) latched() {
	o.c.t.Helper()
	if !o.c.nodes[roleA].r.excluding(o.x.old.Node) {
		o.c.t.Fatal("A lets C in")
	}
}

// Node C stops at every message of a write in turn. Whatever its disk then has, A seals
// it and ends the write as C had decided. If C never had it on its disk, C's new launch
// stages it and declines it.
func TestOpenWriteAtEveryMessage(t *testing.T) {
	seen := map[string]int{}
	for i := range int64(28) {
		k := i/2 + 1
		o := openSealOf(t, 9100+uint64(k), k, i%2 == 1)
		p := o.s.Reports[0].Payload
		open := len(o.tail) != 0 && len(p.Results) < 2 && len(p.Fragments) == 2
		told := false // C had said that the frame is durable, which the cut then took
		for _, said := range o.a.stated.assertions() {
			told = told || said.Through > p.VerifiedThrough
		}
		if told {
			if o.seal(o.tail) {
				t.Fatalf("message %d: A seals below C's word", k)
			}
			seen["told"]++
			o.latched()
			o.a.stated = statedDurable{} // now as if that word had been lost
		}
		if !o.seal(o.tail) {
			t.Fatalf("message %d: A refuses %d fragments, %d choices, %d results", k, len(p.Fragments), len(p.Choices), len(p.Results))
		}
		want, kind := []string{"first", "second"}, "decided"
		var decline []byte
		var added [][]byte
		var w record.OpenWrite
		if open {
			w = o.write()
		}
		next := p.VerifiedThrough + 2
		switch {
		case o.ticket.Unstaged() != nil:
			if len(p.Fragments) == 2 {
				t.Fatalf("message %d: A wants a second fragment", k)
			}
			kind, want, open = "unsaved", []string{"first", ""}, true
			if _, held := o.lostFragment(); held {
				kind = "unsaved, A has it"
			}
			w = o.stage(o.ticket.Unstaged(), next, o.x.successor)
			decline = o.choice(w, 2, next+1, o.x.successor)
			added = append(added, w.Fragment)
			next += 2
		case len(p.Fragments) < 2:
			kind, want = "none", want[:1]
		case len(p.Choices) < 2:
			kind, want = "saved", []string{"first", ""}
			decline = o.choice(w, 2, next, o.x.successor)
			next++
		case len(p.Results) == 2:
			kind = "finished"
		}
		seen[kind]++
		if decline != nil {
			added = append(added, decline)
		}
		if err := o.activateWith(added...); err != nil {
			t.Fatalf("message %d, %s: %v", k, kind, err)
		}
		if raw, held := o.lostFragment(); held {
			t.Fatalf("message %d, %s: A keeps the fragment that C lost: %d bytes", k, kind, len(raw))
		}
		if (o.ticket.Certificate() != nil) != open {
			t.Fatalf("message %d, %s: certificate %v", k, kind, o.ticket.Certificate() != nil)
		}
		if open {
			choice := decline
			if choice == nil {
				choice = w.Choice
			}
			raw := o.result(w, choice, next, o.x.successor)
			if err := o.ticket.finish(t.Context(), raw); err != nil {
				t.Fatalf("message %d, %s: %v", k, kind, err)
			}
			if err := o.ticket.finish(t.Context(), raw); err == nil {
				t.Fatal("finished twice")
			}
		}
		o.latched() // admission is a step of its own
		if got := o.c.slots(); !slices.Equal(got, want) || !o.c.quiescent() {
			t.Fatalf("message %d, %s: slots %q, want %q", k, kind, got, want)
		}
	}
	t.Log(seen)
	for _, kind := range []string{"unsaved", "unsaved, A has it", "saved", "decided", "finished"} {
		if seen[kind] == 0 {
			t.Errorf("no message leaves %q", kind)
		}
	}
}

// stage is the fragment of creator for grant at position.
func (o *openSeal) stage(grant []byte, position uint64, creator record.Launch) record.OpenWrite {
	o.c.t.Helper()
	f, err := record.DecodeNormal(grant)
	if err != nil {
		o.c.t.Fatal(err)
	}
	g := f.Payload.(record.NormalGrant)
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: g.Origin, Sequence: position, Operation: g.Operation, Creator: creator, Payload: record.OriginFragment{GrantBytes: grant}})
	if err != nil {
		o.c.t.Fatal(err)
	}
	w, ok := record.OpenWriteOf([][]byte{raw})
	if !ok {
		o.c.t.Fatal("no fragment")
	}
	return w
}

// lostFragment is the fragment of C's earlier launch behind the report's prefix, if A has it.
func (o *openSeal) lostFragment() ([]byte, bool) {
	for _, ref := range o.a.frames.Refs() {
		if ref.Kind == record.NormalFragmentKind && ref.Creator == o.x.old && ref.Sequence > o.s.Reports[0].Payload.VerifiedThrough {
			return o.a.frames.Frame(ref)
		}
	}
	return nil, false
}

// unsaved is a world in which A has the fragment of the second write and C's disk does not.
func unsaved(t *testing.T) *openSeal {
	t.Helper()
	for k := int64(1); k <= 14; k++ {
		o := openSealOf(t, 9100+uint64(k), k, true)
		if _, held := o.lostFragment(); held {
			o.a.stated = statedDurable{} // C's word for it may have come too, or not
			return o
		}
	}
	t.Fatal("no message leaves the fragment at A alone")
	return nil
}

// A takes one fragment of C's new launch for exactly its grant, and the DECLINE right
// behind it. Anything else keeps C out, and so does a word of A that C had saved more.
func TestUnsavedWriteRefuses(t *testing.T) {
	for what, added := range map[string]func(o *openSeal, w record.OpenWrite, at uint64) [][]byte{
		"nothing":           func(*openSeal, record.OpenWrite, uint64) [][]byte { return nil },
		"only the fragment": func(_ *openSeal, w record.OpenWrite, _ uint64) [][]byte { return [][]byte{w.Fragment} },
		"only the DECLINE": func(o *openSeal, w record.OpenWrite, at uint64) [][]byte {
			return [][]byte{o.choice(w, 2, at, o.x.successor)}
		},
		"a COMMIT": func(o *openSeal, w record.OpenWrite, at uint64) [][]byte {
			return [][]byte{w.Fragment, o.choice(w, 1, at+1, o.x.successor)}
		},
		"a DECLINE with a gap": func(o *openSeal, w record.OpenWrite, at uint64) [][]byte {
			return [][]byte{w.Fragment, o.choice(w, 2, at+2, o.x.successor)}
		},
		"a fragment with a gap": func(o *openSeal, w record.OpenWrite, at uint64) [][]byte {
			w = o.stage(o.ticket.Unstaged(), at+1, o.x.successor)
			return [][]byte{w.Fragment, o.choice(w, 2, at+2, o.x.successor)}
		},
		"the lost fragment": func(o *openSeal, _ record.OpenWrite, at uint64) [][]byte {
			raw, _ := o.lostFragment()
			w, _ := record.OpenWriteOf([][]byte{raw})
			return [][]byte{raw, o.choice(w, 2, at+1, o.x.successor)}
		},
		"a third frame": func(o *openSeal, w record.OpenWrite, at uint64) [][]byte {
			return [][]byte{w.Fragment, o.choice(w, 2, at+1, o.x.successor), o.choice(w, 2, at+2, o.x.successor)}
		},
	} {
		o := unsaved(t)
		if !o.seal(o.tail) || o.ticket.Unstaged() == nil {
			t.Fatal("no seal with a grant to stage")
		}
		at := o.ticket.report.Sequence + 1
		if err := o.activateWith(added(o, o.stage(o.ticket.Unstaged(), at, o.x.successor), at)...); err == nil || o.c.quiescent() {
			t.Errorf("%s: %v", what, err)
		}
		o.latched()
	}
	o := openSealWith(t, 0, 0) // C has saved it: a second fragment is one too many
	if !o.seal(o.tail) || o.ticket.Unstaged() != nil {
		t.Fatal("A wants a fragment that C has")
	}
	at, w := o.ticket.report.Sequence+1, o.write()
	grant := func() []byte {
		f, _ := record.DecodeNormal(w.Fragment)
		return f.Payload.(record.OriginFragment).GrantBytes
	}()
	w = o.stage(grant, at, o.x.successor)
	if err := o.activateWith(w.Fragment, o.choice(w, 2, at+1, o.x.successor)); err == nil || o.c.quiescent() {
		t.Errorf("a second fragment: %v", err)
	}
	o.latched()
}

// An ordinary session gives a fragment for a grant of another launch no right.
func TestUnsavedWriteOnlyByTheSeal(t *testing.T) {
	o := unsaved(t)
	left, ok := o.a.machine.LeftBy(o.x.old)
	if !ok || left.Grant == nil {
		t.Fatal("nothing is open")
	}
	w := o.stage(left.Grant, o.s.Reports[0].Payload.VerifiedThrough+2, o.x.successor)
	if _, err := o.a.recipient.Prepare(memory.Prepare{Fragment: w.Fragment}); err == nil {
		t.Fatal("A's memory took it without a seal")
	}
}

// openSealWith is a world whose disk of C has that many choices and results of the second write.
func openSealWith(t *testing.T, choices, results int) *openSeal {
	t.Helper()
	for k := int64(14); k > 0; k-- { // the last such one: A knows the most
		o := openSealAt(t, 9100+uint64(k), k)
		if p := o.s.Reports[0].Payload; len(p.Fragments) == 2 && len(p.Choices) == 1+choices && len(p.Results) == 1+results {
			return o
		}
	}
	t.Fatalf("no message leaves %d choices and %d results", choices, results)
	return nil
}

func retimed(t *testing.T, raw []byte) []byte {
	t.Helper()
	return reviewPublishedRetimed(t, raw)
}

// A takes only C's own frames, the DECLINE of C's new launch for a write without a
// choice, and the result that the grant fixed. After anything else C stays out.
func TestOpenWriteRefuses(t *testing.T) {
	refused := func(what string, o *openSeal, err error) {
		t.Helper()
		if err == nil || o.c.quiescent() {
			t.Errorf("%s: %v", what, err)
		}
		o.latched()
	}
	for i, change := range []func([][]byte) [][]byte{
		func(tail [][]byte) [][]byte { return nil },
		func(tail [][]byte) [][]byte { return [][]byte{retimed(t, tail[0])} },
		func(tail [][]byte) [][]byte { return [][]byte{tail[0][:len(tail[0])-1]} },
	} {
		o := openSealWith(t, 0, 0)
		if ref, err := record.NormalReference(o.tail[0]); err != nil {
			t.Fatal(err)
		} else if _, held := o.a.frames.Frame(ref); held {
			o.a.frames.Forget(ref) // as if the message was lost
		}
		if o.seal(change(o.tail)) {
			t.Errorf("sealed with the tail %d", i)
		}
	}
	for what, decline := range map[string]func(o *openSeal, w record.OpenWrite, at uint64) []byte{
		"no choice":         func(*openSeal, record.OpenWrite, uint64) []byte { return nil },
		"a COMMIT":          func(o *openSeal, w record.OpenWrite, at uint64) []byte { return o.choice(w, 1, at, o.x.successor) },
		"of the old launch": func(o *openSeal, w record.OpenWrite, at uint64) []byte { return o.choice(w, 2, at, o.x.old) },
		"before the report": func(o *openSeal, w record.OpenWrite, at uint64) []byte { return o.choice(w, 2, at-2, o.x.successor) },
		"with a gap":        func(o *openSeal, w record.OpenWrite, at uint64) []byte { return o.choice(w, 2, at+1, o.x.successor) },
		"for another fragment": func(o *openSeal, w record.OpenWrite, at uint64) []byte {
			w.Fragment = retimed(t, w.Fragment)
			return o.choice(w, 2, at, o.x.successor)
		},
		"not a frame": func(*openSeal, record.OpenWrite, uint64) []byte { return []byte("x") },
	} {
		o := openSealWith(t, 0, 0)
		if !o.seal(o.tail) {
			t.Fatal("no seal")
		}
		refused("DECLINE: "+what, o, o.activate(decline(o, o.write(), o.ticket.report.Sequence+1)))
	}
	o := openSealWith(t, 1, 0)
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
	refused("a DECLINE after a choice", o, o.activate(o.choice(o.write(), 2, o.ticket.report.Sequence+1, o.x.successor)))

	for what, result := range map[string]func(o *openSeal, w record.OpenWrite, at uint64) []byte{
		"of the old launch": func(o *openSeal, w record.OpenWrite, at uint64) []byte { return o.result(w, w.Choice, at, o.x.old) },
		"with a gap": func(o *openSeal, w record.OpenWrite, at uint64) []byte {
			return o.result(w, w.Choice, at+1, o.x.successor)
		},
		"at the report": func(o *openSeal, w record.OpenWrite, at uint64) []byte {
			return o.result(w, w.Choice, at-1, o.x.successor)
		},
		"of no effect": func(o *openSeal, w record.OpenWrite, at uint64) []byte {
			w.Grant.Result = w.Grant.NoEffectResult
			return o.result(w, w.Choice, at, o.x.successor)
		},
		"a choice": func(o *openSeal, w record.OpenWrite, at uint64) []byte { return o.choice(w, 2, at, o.x.successor) },
	} {
		o := openSealWith(t, 1, 0)
		if !o.seal(o.tail) {
			t.Fatal("no seal")
		}
		if err := o.activate(nil); err != nil {
			t.Fatal(err)
		}
		refused("result: "+what, o, o.ticket.finish(t.Context(), result(o, o.write(), o.ticket.report.Sequence+1)))
	}
}

// Without the key an open write is refused as before.
func TestOpenWriteNeedsTheKey(t *testing.T) {
	o := openSealWith(t, 0, 0)
	if _, err := o.ticket.sessions.SealOpenReplica(t.Context(), o.x.successor, o.x.old.Incarnation, o.s.Attestation, o.s.Reports[0].Raw, o.tail); err == nil {
		t.Fatal("sealed for a client that never comes back")
	}
	next := o.a.serial.Next()
	out, err := o.a.firstPublishedSeal(t.Context(), o.x, o.s.Attestation, o.s.Reports[0].Raw, record.Time{})
	if err != nil || out.Durable || out.Hold == recovery.Running || o.a.serial.Next() != next || !bytes.Equal(out.Seal, nil) {
		t.Fatalf("%+v %v", out, err)
	}
}

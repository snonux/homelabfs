package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// The very first write of an authority is the one that C left open. A's live
// verifier has the check of the whole graph for slot 1 alone, which this change
// touches. Today A seals no such return ("sequencer-transition"), so the test only
// logs that; it bites once A does. Whatever A publishes there a replica must take, and the other way round.
func TestReviewHb5N2FirstSlotLeftOpenOnA(t *testing.T) {
	seen := map[string]int{}
	for k := int64(1); k <= 14; k++ {
		o := reviewN2FirstWriteOpen(t, 9700+uint64(k), k, false)
		if o == nil {
			seen["empty"]++
			continue
		}
		p := o.s.Reports[0].Payload
		o.a.stated = statedDurable{}
		o.x.allowOpen(o.tail)
		out, err := o.a.firstPublishedSeal(t.Context(), o.x, o.s.Attestation, o.s.Reports[0].Raw, record.Time{})
		if err != nil || !out.Durable || out.Hold != recovery.Running {
			seen["no seal"]++
			t.Logf("message %d: no seal: %v %s %v", k, out.Hold, out.Reason, err)
			continue
		}
		o.ticket.raw, o.ticket.unstaged = out.Seal, out.Grant
		if len(p.Results) != 0 || len(p.Fragments) == 0 {
			seen["not open"]++
			continue
		}
		w, kind, next := o.write(), "decided", p.VerifiedThrough+2
		var added [][]byte
		if w.Choice == nil {
			kind, added = "saved", [][]byte{o.choice(w, 2, next, o.x.successor)}
		}
		seen[kind]++
		if err := o.activateWith(added...); err != nil {
			t.Errorf("message %d, %s: A cannot end slot 1: %v", k, kind, err)
			continue
		}
		choice := w.Choice
		if choice == nil {
			choice = added[0]
		}
		raw := o.result(w, choice, next+uint64(len(added)), o.x.successor)
		if err := o.ticket.finish(t.Context(), raw); err != nil {
			t.Errorf("message %d, %s: A cannot publish slot 1: %v", k, kind, err)
			continue
		}
		o.replays(kind, append(append([][]byte{o.s.Reports[0].Raw}, added...), raw))
	}
	t.Log(seen)
}

// reviewN2FirstWriteOpen is openSealOf without the write before; nil: C's disk is empty.
func reviewN2FirstWriteOpen(t *testing.T, seed uint64, k int64, cut bool) *openSeal {
	t.Helper()
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: 5 * time.Second}, simLimits, rolls, withRights)
	at := c.lost(c.ac, k)
	if _, err := c.create(roleC, "first"); err != nil {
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
	if len(scan.Frames) == 0 || cut && len(scan.Frames) == 1 {
		return nil // nothing on C's disk
	}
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

//go:build linux

package daemoncli

// The facts of a C that was killed after its D3 and started again (T9 of task ad5, slice 9c-2): nobody opened its
// journals in that launch, and nobody will.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// factsOf is what daemon to says to the controller at daemon from, on a session between the two.
func (p *proof) factsOf(from, to int) takeover.Facts {
	p.t.Helper()
	node := p.serves[from].node
	route := normalnode.TakeoverRoute{NewID: func() (record.UUID, error) { return uuidN(70), nil },
		Dial: func(ctx context.Context, peer record.UUID) (participant.Ends, participant.Carrier, error) {
			s, err := node.Transport().DialTakeover(ctx, peer, netip.AddrPortFrom(netip.MustParseAddr(serveAddress(to)), uint16(p.configs[to].AllOriginPort)))
			if err != nil {
				return participant.Ends{}, nil, err
			}
			i := s.Info()
			return participant.Ends{Cluster: uuidN(1), Session: i.Session, Self: launchOf(p.serves[from]), Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, s, nil
		}}
	ctx, end := context.WithTimeout(p.t.Context(), time.Minute)
	defer end()
	f, err := node.TakeoverFacts(route)(ctx, nodeOf(p.t, p.configs[to]))
	if err != nil {
		p.t.Fatal(err)
	}
	return f
}

// B, C and A serve, C answers D3 and is killed with kill -9. Its next launch is held by that answer. All the same it
// says to the controller at B what it has: only the setting of the old authority is not known, as before the kill
// and as at B. Its plan has every stream and changes no file.
func TestTheFactsOfAKilledC(t *testing.T) {
	p := newProof(t, startEtcdMembers(t, 1), "", nil).serveBeside(2, nil)
	l := p.leadAt(1, nil)
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	if n, err := l.asks(participant.StepGate, 2); err != nil || n.Action != participant.AskAnswered {
		t.Fatalf("%+v, %v", n, err)
	}
	p.ends()
	good := func(f takeover.Facts) bool {
		return f.By == p.launch(2) && f.Room && f.Registry == 1 && slices.Equal(f.Members, []record.UUID{uuidN(7)}) && slices.Equal(f.Answered, []record.UUID{uuidN(60)}) &&
			len(f.Blocks) == 2 && f.Blocks[0].Name == nameless && f.Blocks[1].Name == takeover.BlockCannotServe // no keys of the fence broker
	}
	var before takeover.Facts
	p.await("the facts of C before the kill", func() bool { before = p.factsOf(1, 2); return good(before) })

	p.victim().kill9(t, p.configs[2])
	p.startsVictim(2, nil)
	p.held(2)
	files := listing(t, p.configs[2].ControlDir)
	after := p.factsOf(1, 2)
	if !good(after) || after.Epoch != before.Epoch || after.Term != before.Term {
		t.Fatalf("after the kill:\n%+v\nbefore:\n%+v", after, before)
	}
	var out bytes.Buffer
	_ = Run(t.Context(), []string{"takeover-plan", "--config", configName(p.configs[2])}, &out, io.Discard) // it has blocks: C is held
	var plan admin.TakeoverPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err, out.String())
	}
	if s := plan.Found.Slots; !s.All || s.AtLeast == 0 || s.Selected == 0 || len(s.Streams) < 3 || slices.ContainsFunc(plan.Blocks, func(b admin.PlanLine) bool { return b.Name == normalnode.BlockDiscovery }) {
		t.Fatalf("the plan:\n%s", out.String())
	}
	if now := listing(t, p.configs[2].ControlDir); !slices.Equal(now, files) {
		t.Fatalf("the looks changed the disk:\n%v\nbefore:\n%v", now, files)
	}
	if again := p.factsOf(1, 2); !good(again) {
		t.Fatalf("a second look: %+v", again)
	}
	p.victim().ends(t)
}

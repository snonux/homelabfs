package normalnode

// I5 and V1 at two real nodes behind I3 (task ad5, T12). internal/recovery/takeover has the steps of the controller.

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// activating are B and C behind I4, each with a server.
type activating struct {
	*installing
	q       record.ReportActive
	servers [2]*fakeServer
}

type fakeServer struct {
	self  record.Launch
	calls []ActivatedSuccessor
	err   error
	says  func(*Served)
	at    func() // while it is asked
}

func (s *fakeServer) ServeSuccessor(_ context.Context, x ActivatedSuccessor) (Served, error) {
	s.calls = append(s.calls, x)
	out := Served{Authority: x.Hash, Launch: s.self, Last: x.Through, View: x.View}
	if s.at != nil {
		s.at()
	}
	if s.says != nil {
		s.says(&out)
	}
	return out, s.err
}

func behindI4(t *testing.T, seed uint64) *activating {
	t.Helper()
	x := aWorld(t, seed)
	if err := x.toM4(); err != nil {
		t.Fatal(err)
	}
	y := x.installing()
	if err := y.toI3(); err != nil {
		t.Fatal(err)
	}
	return y.activating()
}

func (y *installing) activating() *activating {
	y.t.Helper()
	hash, err := record.ManifestHash(y.q.Manifest)
	if err != nil {
		y.t.Fatal(err)
	}
	m := y.q.Manifest
	z := &activating{installing: y, q: record.ReportActive{Install: y.q, View: record.Hash{8}, Through: 11,
		Activation: record.SeenActivation{Attempt: m.Transition, Authority: m.Successor, Manifest: hash, Revision: 9, Sequencer: m.Sequencer, Partner: m.Partner, Lineage: []record.Hash{y.promise.PredecessorAuthority}}}}
	z.q.Install.Writes = false
	for i := range 2 {
		z.servers[i] = &fakeServer{self: y.at(i).self}
		z.at(i).server, z.at(i).handed = z.servers[i], new(*handedOver)
	}
	return z
}

func (z *activating) active(what uint8, i int) (record.ReportServing, error) {
	return z.courier().Active(z.t.Context(), what, z.self(z.nodes[i]), z.q)
}

func (z *activating) kept(i int) *record.SeenActivation {
	z.t.Helper()
	x, ok, err := z.at(i).successors.KeptActivation()
	if err != nil {
		z.t.Fatal(err)
	}
	if !ok {
		return nil
	}
	return &x
}

func (z *activating) activation(i int) string { return z.names[i] + ".activation" }

func (z *activating) name(want string, i int) string {
	return strings.Replace(want, ":0", ":"+z.nodes[i].starts[0].Node.String(), 1)
}

// Both keep the activation and serve what they were asked for. A repeat gives the same; the server is asked again and answers for itself.
// An ask to serve that comes first keeps it before the server hears of anything.
func TestANodeKeepsTheActivationAndServes(t *testing.T) {
	z := behindI4(t, 950)
	hash, err := record.SeenActivationHash(z.q.Activation)
	if err != nil {
		t.Fatal(err)
	}
	if says, err := z.active(record.ReportActivated, 0); err != nil || says != (record.ReportServing{Kept: hash}) || len(z.servers[0].calls) != 0 {
		t.Fatal(says, err)
	}
	frames := len(z.nodes[0].frames()) + len(z.nodes[1].frames())
	for i := range 2 {
		z.servers[i].at = func() {
			if x := z.kept(i); x == nil || !reflect.DeepEqual(*x, z.q.Activation) {
				t.Errorf("node %d serves, and keeps %+v", i, x)
			}
		}
		for range 2 {
			if says, err := z.active(record.ReportServe, i); err != nil || says != (record.ReportServing{Kept: hash, Authority: z.q.Activation.Authority, Last: 11, View: record.Hash{8}}) {
				t.Fatal(says, err)
			}
		}
		x := z.servers[i].calls[0]
		if ptHash(t, x.Authority) != x.Hash || x.Hash != z.q.Activation.Authority || x.Predecessor != z.promise.PredecessorAuthority || x.Attempt != z.promise.Transition ||
			x.Recovery.Kind != record.NormalRecoveryKind || x.Recovery.Creator != z.at(i).self || x.Manifest.Creator != z.at(i).self || x.Survey != z.q.Install.Survey || !reflect.DeepEqual(x, z.servers[i].calls[1]) {
			t.Fatalf("%+v", x)
		}
	}
	if n := len(z.nodes[0].frames()) + len(z.nodes[1].frames()); n != frames {
		t.Fatalf("%d frames were written", n-frames)
	}
}

// What ends I5 or V1 at a node, by name, and what is only a wait. The server hears of nothing before the node has checked all of it.
func TestTheActivationEndsAtANode(t *testing.T) {
	for name, x := range map[string]struct {
		do    func(*activating)
		what  uint8
		want  string // "" is a wait
		calls int
		kept  bool
	}{
		"nothing serves here": {func(z *activating) { z.at(0).server = nil }, record.ReportServe, "NEEDS_OPERATOR(serve-not-built:0)", 0, true},
		"the server says so":  {func(z *activating) { z.servers[0].err = ErrServeNotBuilt }, record.ReportServe, "NEEDS_OPERATOR(serve-not-built:0)", 1, true},
		"it serves another view": {func(z *activating) { z.servers[0].says = func(s *Served) { s.View[0]++ } }, record.ReportServe,
			"NEEDS_OPERATOR(serve-differs:0)", 1, true},
		"it serves less":            {func(z *activating) { z.servers[0].says = func(s *Served) { s.Last-- } }, record.ReportServe, "NEEDS_OPERATOR(serve-differs:0)", 1, true},
		"it serves as another one":  {func(z *activating) { z.servers[0].says = func(s *Served) { s.Launch.Incarnation[3]++ } }, record.ReportServe, "NEEDS_OPERATOR(serve-differs:0)", 1, true},
		"the server is not ready":   {func(z *activating) { z.servers[0].err = errors.New("the roles start") }, record.ReportServe, "", 1, true},
		"another activation before": {func(z *activating) { z.keeps(0, 8) }, record.ReportActivated, "NEEDS_OPERATOR(activation-other:0)", 0, true},
		"a damaged one": {func(z *activating) {
			z.keeps(0, 9)
			writeRaw(z.t, z.activation(0), "x", 0o600)
		}, record.ReportServe, "NEEDS_OPERATOR(activation-file:0)", 0, false},
		"no successor": {func(z *activating) {
			if err := os.Remove(z.at(0).successors.path(z.q.Activation.Authority)); err != nil {
				z.t.Fatal(err)
			}
		}, record.ReportServe, "NEEDS_OPERATOR(no-successor:0)", 0, false},
		"another survey": {func(z *activating) { z.q.Install.Survey[0]++ }, record.ReportActivated, "NEEDS_OPERATOR(survey-changed:0)", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			z := behindI4(t, 970)
			x.do(z)
			says, err := z.active(x.what, 0)
			if err == nil || takeover.EndName(err) != z.name(x.want, 0) || x.want == "" && takeover.WaitReason(err) != z.name("serve:0", 0) || len(z.servers[0].calls) != x.calls {
				t.Fatal(takeover.EndName(err), err, says, len(z.servers[0].calls))
			}
			if _, ok, _ := z.at(0).successors.KeptActivation(); ok != x.kept {
				t.Fatal("kept:", ok)
			}
			if x.want == "" { // the same is asked again
				if z.servers[0].err = nil; !z.serves(0) {
					t.Fatal("it stays closed")
				}
			}
		})
	}
}

// keeps is what node i has from before, under another revision.
func (z *activating) keeps(i int, revision uint64) {
	z.t.Helper()
	x := z.q.Activation
	x.Revision = revision
	if _, err := z.at(i).successors.KeepActivation(x); err != nil {
		z.t.Fatal(err)
	}
}

func (z *activating) serves(i int) bool {
	says, err := z.active(record.ReportServe, i)
	if err != nil {
		z.t.Log(err)
	}
	return err == nil && says.Authority == z.q.Activation.Authority
}

// The power goes at each step of the file. The server has not heard of the successor then, and the repeat keeps the same and serves.
func TestThePowerGoesInTheKeptActivation(t *testing.T) {
	z := behindI4(t, 950)
	for at := 1; ; at++ {
		if err := os.Remove(z.activation(0)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		z.files[0].settle()
		z.servers[0].calls = nil
		done, err := z.files[0].until(at, func() error { _, err := z.active(record.ReportServe, 0); return err })
		if err != nil {
			t.Fatal(at, err)
		}
		if !done && len(z.servers[0].calls) != 0 {
			t.Fatalf("step %d: the server was asked before the activation was kept", at)
		}
		z.files[0].powerCut(at%2 == 0)
		z.process(0)
		if done {
			if at < 6 || z.kept(0) == nil {
				t.Fatal("only", at-1, "steps, or it is gone:", z.kept(0))
			}
			return
		}
		if !z.serves(0) || z.kept(0) == nil {
			t.Fatalf("step %d: the repeat does not serve", at)
		}
	}
}

// The first answer is lost, and the node runs under the successor since: its authority, floor and journal are not those of the attempt any
// more. The repeat is answered from what this launch was asked for, and no other ask is.
func TestARepeatBehindTheHandover(t *testing.T) {
	z := behindI4(t, 950)
	raw, err := record.EncodeTransitionPromise(z.promise)
	if err != nil {
		t.Fatal(err)
	}
	h := newHeldNode(t, nil)
	n := h.start()
	r := z.at(0)
	own := n.lifetime.Identity()
	n.takeover = &takeoverStart{server: z.servers[0]} // the rest of it is not touched by a repeat
	defer func() { n.takeover = nil }()
	self := record.Launch{Node: own.Node, Incarnation: own.Incarnation}
	q := participant.ReportRequest{From: record.Launch{Node: id(5), Incarnation: id(6)}, Authority: z.promise.PredecessorAuthority, Closure: r.authority.Closure,
		Ask: record.ReportAsk{Attempt: z.promise.Transition, Promise: sha(raw), To: self, What: record.ReportServe}}
	if _, ok := n.reportAgain(t.Context(), q); ok {
		t.Fatal("nothing was handed over")
	}
	if !z.serves(0) {
		t.Fatal("it does not serve")
	}
	n.takeover.handed = *r.handed
	z.servers[0].self = self
	way := z.courier()
	way.Ask = func(ctx context.Context, c takeover.ReportCall) (record.ReportPart, error) {
		q.Ask = c.Ask
		part, ok := n.reportAgain(ctx, q)
		if !ok {
			t.Fatal("the repeat goes to a node that is no part of the attempt any more")
		}
		part.Ask, part.By = c.Ask.Ask, self
		return part, nil
	}
	for _, what := range []uint8{record.ReportServe, record.ReportActivated, record.ReportServe} {
		if says, err := way.Active(t.Context(), what, self, z.q); err != nil || (what == record.ReportServe) != (says.Authority == z.q.Activation.Authority) {
			t.Fatal(what, says, err)
		}
	}
	other := z.q
	other.Through++
	if _, err := way.Active(t.Context(), record.ReportServe, self, other); !strings.HasPrefix(takeover.EndName(err), "NEEDS_OPERATOR(activation-other:") {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*participant.ReportRequest){
		"another attempt":   func(q *participant.ReportRequest) { q.Ask.Attempt[3]++ },
		"another promise":   func(q *participant.ReportRequest) { q.Ask.Promise[3]++ },
		"another launch":    func(q *participant.ReportRequest) { q.Ask.To.Incarnation[3]++ },
		"another authority": func(q *participant.ReportRequest) { q.Authority[3]++ },
		"another closure":   func(q *participant.ReportRequest) { q.Closure[3]++ },
		"an earlier step":   func(q *participant.ReportRequest) { q.Ask.What = record.ReportStored },
	} {
		p := q
		edit(&p)
		if _, ok := n.reportAgain(t.Context(), p); ok {
			t.Error(name, "is answered")
		}
	}
}

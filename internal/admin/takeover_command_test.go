package admin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// audited is an audit that a test can read.
type audited struct {
	mu     sync.Mutex
	events []Event
	err    error
}

func (a *audited) record(_ context.Context, e Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
	return a.err
}

func (a *audited) outcomes() (out []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.events {
		out = append(out, e.Outcome)
	}
	return out
}

func startRequest(c Config) TakeoverRequest {
	return TakeoverRequest{Operation: OpTakeoverStart, ExpectedNode: c.NodeID, Volume: "v", LostNode: "n", Authority: "a", Supersede: []string{"x", "y"}, NodeGone: []string{"z"}, OnB: true, Cold: true, OwnerStays: true}
}

func command(t *testing.T, c Config, r TakeoverRequest) (TakeoverReply, error) {
	t.Helper()
	return CallTakeoverCommand(t.Context(), c.SocketPath, r)
}

// Without the hook, the default, both operations are any unknown one: nothing knows their fields.
func TestTakeoverCommandsAreOffByDefault(t *testing.T) {
	c, a := testConfig(t), &audited{}
	c.Audit = a.record
	testServer(t, c)
	if _, err := command(t, c, startRequest(c)); err == nil || err.Error() != "invalid request" {
		t.Fatal(err)
	}
	for _, op := range []string{OpTakeoverStart, OpTakeoverEnd, OpEtcdAccept, OpTakeoverFloors, OpTakeoverBase} {
		if r, err := Call(t.Context(), c.SocketPath, Request{Version: protocolVersion, Operation: op}); err == nil || r.Error != "control denied or unsupported" {
			t.Fatalf("%+v, %v", r, err)
		}
	}
	if got := a.outcomes(); !slices.Equal(got, []string{"denied", "denied", "denied", "denied", "denied"}) {
		t.Fatal(got)
	}
}

// The hook gets each name and time enough for two slow nodes, its audit has what was named, and its answer arrives. So it
// is beside the operations whose frames another path reads.
func TestATakeoverCommandIsServed(t *testing.T) {
	for _, loss := range []bool{false, true} {
		c, a := testConfig(t), &audited{}
		c.Audit = a.record
		var got TakeoverRequest
		c.TakeoverCommand = func(ctx context.Context, r TakeoverRequest, audit func(context.Context, string) error) (TakeoverReply, error) {
			got = r
			if end, ok := ctx.Deadline(); !ok || time.Until(end) < 3*time.Minute {
				return TakeoverReply{}, errors.New("no time")
			}
			return TakeoverReply{Attempt: "i", Node: c.NodeID, Refused: []PlanLine{{Name: strings.Repeat("n", 40<<10)}}}, errors.Join(audit(ctx, "requested"), audit(ctx, "applied"))
		}
		if loss {
			c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, nil }
		}
		testServer(t, c)
		want := startRequest(c)
		reply, err := command(t, c, want)
		want.Version = protocolVersion
		if err != nil || reply.Attempt != "i" || len(reply.Refused) != 1 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v, %v, asked for %+v", reply, err, got)
		}
		if !slices.Equal(a.outcomes(), []string{"requested", "applied"}) {
			t.Fatal(a.outcomes())
		}
		if e := a.events[0]; e.Operation != OpTakeoverStart || !reflect.DeepEqual(e.Takeover, &TakeoverAudit{Volume: "v", LostNode: "n", Authority: "a", Supersede: []string{"x", "y"}, NodeGone: []string{"z"}, OnB: true, Cold: true, OwnerStays: true}) {
			t.Fatalf("%+v", e)
		}
		if _, err := command(t, c, TakeoverRequest{Operation: OpTakeoverEnd, ExpectedNode: c.NodeID, Volume: "v", Attempt: "i"}); err != nil || got.Attempt != "i" {
			t.Fatal(got, err)
		}
		if _, err := command(t, c, TakeoverRequest{Operation: OpEtcdAccept, ExpectedNode: c.NodeID, Volume: "v", Etcd: "e", Revision: 9}); err != nil || got.Etcd != "e" || got.Revision != 9 {
			t.Fatal(got, err)
		}
		if _, err := command(t, c, TakeoverRequest{Operation: OpTakeoverFloors, ExpectedNode: c.NodeID, Volume: "v", NewGuests: true, NodeGone: []string{"g"}}); err != nil || !got.NewGuests ||
			!reflect.DeepEqual(a.events[len(a.events)-1].Takeover, &TakeoverAudit{Volume: "v", NewGuests: true, NodeGone: []string{"g"}}) {
			t.Fatal(got, err)
		}
		if e := a.events[len(a.events)-3]; e.Operation != OpEtcdAccept || !reflect.DeepEqual(e.Takeover, &TakeoverAudit{Volume: "v", Etcd: "e", Revision: 9}) {
			t.Fatalf("%+v", e)
		}
	}
}

// What is not whole, is of the other operation or names another node never comes to the hook.
func TestATakeoverCommandIsRefusedBeforeTheHook(t *testing.T) {
	c, a := testConfig(t), &audited{}
	c.Audit = a.record
	c.TakeoverCommand = func(context.Context, TakeoverRequest, func(context.Context, string) error) (TakeoverReply, error) {
		t.Error("the hook was called")
		return TakeoverReply{}, nil
	}
	c.Authorize = func(_ Peer, l Level) bool { return l == Control }
	testServer(t, c)
	for what, change := range map[string]func(*TakeoverRequest){
		"no volume":         func(r *TakeoverRequest) { r.Volume = "" },
		"no lost node":      func(r *TakeoverRequest) { r.LostNode = "" },
		"no authority":      func(r *TakeoverRequest) { r.Authority = "" },
		"no node":           func(r *TakeoverRequest) { r.ExpectedNode = "" },
		"an empty name":     func(r *TakeoverRequest) { r.Supersede = []string{""} },
		"a control byte":    func(r *TakeoverRequest) { r.NodeGone = []string{"a\tb"} },
		"an attempt":        func(r *TakeoverRequest) { r.Attempt = "i" },
		"too many":          func(r *TakeoverRequest) { r.Supersede = slices.Repeat([]string{"x"}, maxTakeoverNames+1) },
		"an end of a start": func(r *TakeoverRequest) { r.Operation, r.Attempt = OpTakeoverEnd, "i" },
		"a cold end": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpTakeoverEnd, ExpectedNode: c.NodeID, Volume: "v", Attempt: "i", Cold: true}
		},
		"an etcd":    func(r *TakeoverRequest) { r.Etcd = "e" },
		"a revision": func(r *TakeoverRequest) { r.Revision = 1 },
		"new guests": func(r *TakeoverRequest) { r.NewGuests = true },
		"floors of an attempt": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpTakeoverFloors, ExpectedNode: c.NodeID, Volume: "v", Attempt: "i"}
		},
		"floors with two nodes gone": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpTakeoverFloors, ExpectedNode: c.NodeID, Volume: "v", NodeGone: []string{"a", "b"}}
		},
		"an accept without a revision": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpEtcdAccept, ExpectedNode: c.NodeID, Volume: "v", Etcd: "e"}
		},
		"an accept without an etcd": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpEtcdAccept, ExpectedNode: c.NodeID, Volume: "v", Revision: 1}
		},
		"an accept of an attempt": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpEtcdAccept, ExpectedNode: c.NodeID, Volume: "v", Etcd: "e", Revision: 1, Attempt: "i"}
		},
		"an end of no other": func(r *TakeoverRequest) {
			*r = TakeoverRequest{Operation: OpTakeoverEnd, ExpectedNode: c.NodeID, Volume: "v"}
		},
	} {
		r := startRequest(c)
		change(&r)
		if _, err := command(t, c, r); err == nil || err.Error() != "invalid request" {
			t.Errorf("%s: %v", what, err)
		}
	}
	s := &Server{config: c}
	for _, raw := range []string{`{"version":1,"operation":"takeover-end","expected_node":"node-a","volume":"v","Attempt":"i"}`, `{"version":2,"operation":"takeover-end","expected_node":"node-a","volume":"v","attempt":"i"}`} {
		if r := s.takeoverCommand(t.Context(), Peer{UID: uint32(os.Geteuid())}, []byte(raw)); r.Error != "invalid request" {
			t.Errorf("%s: %+v", raw, r)
		}
	}
	if len(a.events) != 0 {
		t.Fatal(a.events)
	}
	other := startRequest(c)
	other.ExpectedNode = "another"
	if _, err := command(t, c, other); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatal(err)
	}
	c.SocketPath, c.Authorize = filepath.Join(filepath.Dir(c.SocketPath), "b.sock"), func(_ Peer, l Level) bool { return l == Read }
	testServer(t, c)
	if _, err := command(t, c, startRequest(c)); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatal(err)
	}
	if got := a.outcomes(); !slices.Equal(got, []string{"denied", "denied"}) {
		t.Fatal(got)
	}
}

// The audit that a command wrote opens again at the next start, and an error of the hook has its words.
func TestTheAuditOfATakeoverCommandOpensAgain(t *testing.T) {
	c := testConfig(t)
	name := filepath.Join(filepath.Dir(c.SocketPath), "audit.jsonl")
	log, err := OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	c.Audit = log.Record
	c.TakeoverCommand = func(ctx context.Context, _ TakeoverRequest, audit func(context.Context, string) error) (TakeoverReply, error) {
		return TakeoverReply{}, errors.Join(errors.New("the disk"), audit(ctx, "uncertain"))
	}
	testServer(t, c)
	if _, err := command(t, c, startRequest(c)); err == nil || err.Error() != "takeover-start: the disk" {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if log, err = OpenAudit(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	_ = log.Close()
}

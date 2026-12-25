package normalnode

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// openFloor closes no authority.
type openFloor struct{}

func (openFloor) Closed(record.NormalAuthority) error { return nil }
func (openFloor) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	return promise.Result{}, errors.New("nobody promises here")
}

// withRights is the option of a client world whose nodes have the rights that a node with
// ReplicationConfig.Takeover makes.
func withRights(c *RoleConfig) {
	self := c.Carrier.(*SessionCarrier).repl.local
	c.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
		for _, key := range participant.Rights(a, hash, self) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: openFloor{}, Flush: new(sequencer.Issued)})
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, nil
	}
}

func (c *clientWorld) choiceOf(i int) *fence.Participant {
	c.t.Helper()
	r := c.nodes[i].r
	p, err := r.roles.rights[r.hash].of(fence.OriginChoice)
	if err != nil {
		c.t.Fatal(err)
	}
	return p
}

// The right of C is stopped at every single message of its CREATE in turn. The call always ends:
// with OK only if A published it, else in doubt. The next write is refused without a REQUEST, the
// status names the stop, and the node becomes READY again for reads.
func TestAStoppedRightAtEveryMessage(t *testing.T) {
	doubt := 0
	for k := int64(1); ; k++ {
		c := newClientWorldLimited(t, 700+uint64(k), ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
		right := c.choiceOf(roleC)
		var seen atomic.Int64
		c.net.lose.set(func(transport.Frame) bool {
			if seen.Add(1) == k {
				right.Stop()
			}
			return false
		})
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatalf("stop %d: %v", k, err)
		}
		code := c.code(r)
		c.net.settle()
		if seen.Load() < k { // the last one, without a stop
			if code != fsapi.OK || doubt < 8 {
				t.Fatalf("%v without a stop, %d in doubt before", code, doubt)
			}
			break
		}
		switch code {
		case fsapi.OK:
			if c.published() != 1 {
				t.Fatalf("stop %d: success, but A published nothing", k)
			}
		case fsapi.IO:
			doubt++
		default:
			t.Fatalf("stop %d: %v for a write in doubt", k, code)
		}
		if gate := c.nodes[roleC].r.OriginGate(); !errors.Is(gate, origin.ErrStopped) {
			t.Fatalf("stop %d: the status says %v", k, gate)
		}
		if err := right.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		sent := c.net.requestsSent()
		if r, err := c.create(roleC, "next"); err != nil && !errors.Is(err, fsapi.Unavailable) || err == nil && c.code(r) != fsapi.Unavailable || c.net.requestsSent() != sent {
			t.Fatalf("stop %d: a write after it: %v", k, err)
		}
		for _, i := range []int{roleA, roleC} {
			c.nodes[i].r.CloseSession(c.ac)
		}
		c.ac = c.net.open(roleA, roleC)
		if err := c.nodes[roleC].r.Ready(); err != nil {
			t.Fatalf("stop %d: no READY for reads: %v", k, err)
		}
		if gate := c.nodes[roleC].r.OriginGate(); !errors.Is(gate, origin.ErrStopped) {
			t.Fatalf("stop %d: a new session lifted it: %v", k, gate)
		}
	}
}

// The right is that of one node's own origin: A's and B's stopped ones leave a write of C alone.
func TestTheRightOfAnotherOrigin(t *testing.T) {
	c := newClientWorldLimited(t, 690, ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
	all := c.nodes[roleA].r.roles.rights[c.nodes[roleA].r.hash]
	for _, p := range all {
		if got, err := all.of(p.Domain().Kind); err != nil || got != p || len(all) < 2 {
			t.Fatalf("%s: %v, %v", p.Domain().Kind, got, err)
		}
	}
	c.choiceOf(roleA).Stop()
	c.choiceOf(roleB).Stop()
	if r, err := c.create(roleC, "file"); err != nil || c.code(r) != fsapi.OK {
		t.Fatal(err)
	}
}

// A real node makes the rights at its install with the key only, those of its launch, and an
// authority keeps them, whatever comes in between. No origin is built where one is missing.
func TestTheRightsOfARealNode(t *testing.T) {
	for _, with := range []bool{false, true} {
		var takeover *TakeoverOptions
		if with {
			takeover = &TakeoverOptions{}
		}
		h := newHeldNode(t, takeover)
		roles := roleConfig(t)
		h.cfg.Replication.Roles = &roles
		n := h.start()
		r := n.Replication()
		if !r.Installed() || roles.rights != nil {
			t.Fatal("not installed, or the caller's roles were changed")
		}
		if !with {
			if r.roles.cfg.rights != nil || r.roles.rights != nil || n.rights != nil || n.issued != nil || r.served != nil {
				t.Fatal("rights without the key")
			}
			continue
		}
		var got, want []fence.Kind
		self := n.lifetime.Identity()
		for _, key := range participant.Rights(h.auth, r.hash, record.Launch{Node: self.Node, Incarnation: self.Incarnation}) {
			want = append(want, key.Kind)
		}
		before := slices.Clone(r.roles.rights[r.hash])
		for _, p := range before {
			if got = append(got, p.Domain().Kind); p.Domain().Predecessor != r.hash || p.Domain().Launch.Node != self.Node {
				t.Fatalf("%+v", p.Domain())
			}
		}
		if !slices.Equal(got, want) || !slices.Contains(got, fence.OriginChoice) {
			t.Fatalf("%v, want %v", got, want)
		}
		choice, err := r.roles.rights[r.hash].of(fence.OriginChoice)
		if err != nil || choice.Domain().Kind != fence.OriginChoice {
			t.Fatal(choice.Domain(), err)
		}
		choice.Stop()
		other := h.auth
		other.Closure = id(77)
		hash, err := record.NormalAuthorityHash(other)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.roles.takeRights(other, hash); err != nil {
			t.Fatal(err)
		}
		if _, err := n.InstallAuthority(); err != nil {
			t.Fatal(err)
		}
		if err := r.roles.takeRights(h.auth, r.hash); err != nil || !slices.Equal(r.roles.rights[r.hash], before) {
			t.Fatal("the authority lost its rights", err)
		}
		if _, err := choice.Admit(); err == nil {
			t.Fatal("the stop is gone")
		}
		if fresh, err := r.roles.rights[hash].of(fence.OriginChoice); err != nil || fresh == choice {
			t.Fatal("another authority without rights of its own", err)
		}
		delete(r.roles.rights, r.hash)
		if err := r.roles.buildOrigin(h.auth, r.hash, id(78)); !errors.Is(err, ErrNotReady) || r.roles.origin != nil {
			t.Fatalf("an origin without its right: %v", err)
		}
	}
}

// A role with transactions is built on its rights or not at all: without the gate or the choice
// there is no service at A, and without its own right no role at B.
func TestNoTransactionsBesideTheRights(t *testing.T) {
	for role, kinds := range map[int][]fence.Kind{roleA: {fence.SequencerGate, fence.OriginChoice}, roleB: {fence.PartnerMemory}} {
		for _, lacks := range kinds {
			var given func(record.NormalAuthority, record.Hash) ([]*fence.Participant, error)
			r := newRunWorldUninstalled(t, 90, func(i int, c *RoleConfig) {
				if i != role {
					return
				}
				withRunRights(c)
				given = c.rights
				c.rights = func(a record.NormalAuthority, hash record.Hash) ([]*fence.Participant, error) {
					all, err := given(a, hash)
					return slices.DeleteFunc(all, func(p *fence.Participant) bool { return p.Domain().Kind == lacks }), err
				}
			})
			n := r.nodes[role].r
			if err := n.Install(r.authority); !errors.Is(err, ErrNotReady) || n.Installed() || n.order.end.Load() != nil {
				t.Fatalf("role %d without %s: %v, installed %v", role, lacks, err, n.Installed())
			}
			if n.roles.partners.kept != nil {
				t.Fatal("B keeps a role that it has no right for")
			}
		}
	}
}

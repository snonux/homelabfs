//go:build linux

package daemoncli

// What a controller at a daemon learns of its own node and of another one (T9 of task ad5, slice 9c), at three
// real daemons with real journals and a real etcd.

import (
	"context"
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// facts is what daemon to says to daemon from, over a session between the two unless they are one.
func (l *planLab) facts(from, to int) (takeover.Facts, error) {
	node := l.serves[from].node
	route := normalnode.TakeoverRoute{NewID: func() (record.UUID, error) { return uuidN(70), nil },
		Dial: func(ctx context.Context, peer record.UUID) (participant.Ends, participant.Carrier, error) {
			s, err := node.Transport().DialTakeover(ctx, peer, netip.AddrPortFrom(netip.MustParseAddr(serveAddress(to)), uint16(l.configs[to].AllOriginPort)))
			if err != nil {
				return participant.Ends{}, nil, err
			}
			i, id := s.Info(), node.Identity()
			return participant.Ends{Cluster: id.Cluster, Session: i.Session, Self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, s, nil
		}}
	ctx, end := context.WithTimeout(l.t.Context(), time.Minute)
	defer end()
	return node.TakeoverFacts(route)(ctx, nodeOf(l.t, l.configs[to]))
}

// B and C each say the same of C, one as itself and one as asked, and so it is with B. Only the setting of the
// old authority blocks, as neither has a checkpoint of A, and that neither has the keys to serve a successor. Not one file changes, and etcd does not either.
func TestTakeoverFactsAtThreeDaemons(t *testing.T) {
	l := newPlanLab(t, nil)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(6)
	l.register(policy)
	l.becomes("registered", 1, nameless)
	l.becomes("registered", 2, nameless)
	revision := l.revision()
	for _, to := range []int{1, 2} {
		var own, asked takeover.Facts
		for try := 0; ; try++ { // the journals still grow for a moment after the last write: compare only what stood still
			var err error
			if own, err = l.facts(to, to); err != nil {
				t.Fatal(err)
			}
			if asked, err = l.facts(3-to, to); err != nil {
				t.Fatal(err)
			}
			after, err := l.facts(to, to)
			if err != nil {
				t.Fatal(err)
			}
			if reflect.DeepEqual(own.Work, after.Work) {
				break
			}
			if try == 50 {
				t.Fatalf("the journals of daemon %d never stand still", to)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if hash, err := record.NormalAuthorityHash(asked.Authority); err != nil || hash != l.hash {
			t.Fatalf("authority %x, %v", hash, err)
		}
		if id := l.serves[to].node.Identity(); asked.By != (record.Launch{Node: id.Node, Incarnation: id.Incarnation}) || !asked.Room || asked.Registry == 0 || asked.Epoch > l.auth.Volumes[0].Epoch ||
			!slices.Equal(asked.Members, []record.UUID{uuidN(7)}) || len(asked.Blocks) != 2 || asked.Blocks[0].Name != nameless || asked.Blocks[1].Name != takeover.BlockCannotServe || len(asked.Answered) != 0 {
			t.Fatalf("daemon %d: %+v", to, asked)
		}
		own.Blocks, asked.Blocks = nil, nil // the reason is cut, and what helps is said by the asker
		own.Answered, asked.Answered = nil, nil
		for _, f := range []takeover.Facts{own, asked} {
			if f.Space == nil || len(f.Space.Places) == 0 || f.Space.Places[0].Free == 0 || len(f.Space.Journals) < len(f.Work) {
				t.Fatalf("daemon %d has no word of its room: %+v", to, f.Space)
			}
			if f.Ends == nil || len(f.Ends.Joined) != 0 {
				t.Fatalf("daemon %d: %+v", to, f.Ends)
			}
			f.Ends.Joined = nil // decoded, none is an empty list
			for i := range f.Space.Places {
				f.Space.Places[i].Free = 0 // others use this disk too
			}
		}
		if !reflect.DeepEqual(own, asked) {
			t.Fatalf("daemon %d says of itself\n%+v\n%+v\n%+v\nand to the other one\n%+v\n%+v\n%+v", to, own, own.Space, own.Ends, asked, asked.Space, asked.Ends)
		}
	}
	if now := l.revision(); now != revision {
		t.Fatalf("etcd is at revision %d, before at %d", now, revision)
	}
}

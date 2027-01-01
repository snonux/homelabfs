package exclusion_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func id(n byte) (u record.UUID) { u[0], u[15] = 1, n; return u }

func launch(node, life byte) record.Launch {
	return record.Launch{Node: id(node), Incarnation: id(life)}
}

const nodeA, nodeB, nodeC = 2, 3, 4

var (
	cluster             = id(1)
	daemonA             = launch(nodeA, 32)
	daemonB, daemonC    = launch(nodeB, 33), launch(nodeC, 34)
	viewOne, viewTwo    = id(50), id(51)
	generationA         = id(60)
	errAway             = errors.New("no answer")
	waitA, waitB, waitC = "close:" + id(nodeA).String(), "close:" + id(nodeB).String(), "close:" + id(nodeC).String()
)

// bench is C3 at B, with a broker, the runs of all nodes, and the floors of all three.
type bench struct {
	t      *testing.T
	rig    *exclusiontest.Rig
	disks  map[record.UUID]*vfstest.Cut // only that of B ever fails
	auth   record.NormalAuthority
	hash   record.Hash
	runs   []exclusion.Run
	runsOf error
	wrote  []record.Launch
	asks   *participant.AskStore
	floors map[record.UUID]*participant.FloorStore
	away   map[record.UUID]bool // nodes that do not say their floor
	exc    *exclusion.Excluder
	attach func(*exclusion.Config)
}

func disk(t *testing.T) *vfstest.Cut {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	return &vfstest.Cut{Simulator: sim, Left: -1}
}

func newBench(t *testing.T) *bench { return benchOn(t, disk(t)) }

func benchOn(t *testing.T, d *vfstest.Cut) *bench {
	t.Helper()
	nodes := []record.UUID{id(nodeA), id(nodeB), id(nodeC)}
	b := &bench{t: t, rig: exclusiontest.New(t, cluster, nodes...), disks: map[record.UUID]*vfstest.Cut{id(nodeA): disk(t), id(nodeB): d, id(nodeC): disk(t)}, away: map[record.UUID]bool{}, floors: map[record.UUID]*participant.FloorStore{}}
	b.rig.Volume = id(5)
	b.auth = record.NormalAuthority{Cluster: cluster, Registry: id(21), RegistryRevision: 1, RecoveryGeneration: id(6), Closure: id(23), ManifestVersion: 1, Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: id(5), Generation: id(6), Configuration: id(7), Epoch: 1, Replicas: nodes}},
		Sequencer: daemonA, OwnerPartner: daemonB, FenceLineage: []record.Hash{{1}}}
	var err error
	if b.hash, err = record.NormalAuthorityHash(b.auth); err != nil {
		t.Fatal(err)
	}
	for i, l := range []record.Launch{daemonA, daemonB, daemonC} {
		b.runs = append(b.runs, exclusion.Run{Daemon: l, Guest: b.rig.Guest(l.Node).Target, Generations: []record.UUID{id(60 + byte(i))}})
	}
	b.wrote = []record.Launch{daemonA, daemonC}
	b.open()
	for _, n := range nodes {
		for _, g := range b.rig.Guests {
			if err := b.floors[n].Settle(t.Context(), g.Target.VM, [2][]byte{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return b
}

// open starts the node: everything that it knows comes from its disk.
func (b *bench) open() {
	b.t.Helper()
	if err := b.tryOpen(); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) tryOpen() (err error) {
	b.shut()
	if b.asks, err = participant.OpenAskStore(b.t.Context(), b.disks[id(nodeB)], cluster, daemonB); err != nil {
		return err
	}
	for _, n := range b.auth.Admitted {
		if b.floors[n], err = participant.OpenFloorStore(b.t.Context(), b.disks[n], cluster, b.rig.Key.Public().(ed25519.PublicKey)); err != nil {
			return err
		}
	}
	cfg := exclusion.Config{Asks: b.asks, Broker: b.rig.Client(), Allowlist: b.rig.Allowlist, Orders: b.rig, Clock: b.rig.Clock,
		Runs: func(context.Context, record.NormalAuthority, [2]record.Launch) ([]exclusion.Run, error) {
			return slices.Clone(b.runs), b.runsOf
		},
		Creators: func(context.Context, record.NormalAuthority) ([]record.Launch, error) { return b.wrote, nil },
		Floors: func(n record.UUID) (exclusion.Floors, error) {
			if b.away[n] {
				return nil, errAway
			}
			return b.floors[n], nil
		}}
	if b.attach != nil {
		b.attach(&cfg)
	}
	b.exc, err = exclusion.New(cfg)
	return err
}

func (b *bench) shut() {
	if b.asks != nil {
		_ = b.asks.Close()
	}
	for _, f := range b.floors {
		if f != nil {
			_ = f.Close()
		}
	}
}

func (b *bench) promise(attempt byte) []byte {
	raw, err := record.EncodeTransitionPromise(record.TransitionPromise{Transition: id(attempt), PredecessorAuthority: b.hash, RegistryRevision: 1, Epoch: 2, Term: 2,
		Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: cluster, Volume: id(5), Generation: id(6), Configuration: id(7), Epoch: 1, Origin: id(nodeA), Journal: id(8)},
			Sequence: 1, Creator: daemonA, Kind: record.NormalSelectionKind, SHA256: record.Hash{4}}}})
	if err != nil {
		b.t.Fatal(err)
	}
	return raw
}

// joins gives a later launch its join record.
func (b *bench) joins(l record.Launch, g codec.Target) {
	b.runs = append(b.runs, exclusion.Run{Daemon: l, Guest: g, Generations: []record.UUID{id(70)}})
}

// attempt begins one up to its promise, and gives what C3 is asked with. Open are A's rights and whatever else is given.
func (b *bench) attempt(n byte, open ...record.Launch) takeover.Case {
	b.t.Helper()
	ctx := b.t.Context()
	err := b.asks.Found(ctx, id(n), participant.AskFound{Controller: daemonB, Revision: 1, Trigger: transition.TriggerSequencer, Members: []record.UUID{id(5)},
		Pair: [2]record.Launch{daemonB, daemonC}, Activations: []uint64{1}, Predecessors: []record.Hash{b.hash}})
	if err == nil {
		err = b.asks.Reserved(ctx, id(n), participant.AskReserved{Epoch: 2, Term: 2, Revision: 7})
	}
	if err == nil {
		err = b.asks.StorePromises(ctx, id(n), []participant.Close{{Predecessor: b.hash, Promise: b.promise(n)}})
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request(n, open...)
}

func (b *bench) request(n byte, open ...record.Launch) takeover.Case {
	old := record.Authority{Volume: id(5), Generation: id(6), Configuration: id(7), Epoch: 1, Owner: id(nodeA), Partner: id(nodeB), Members: b.auth.Admitted, CoordinatorTerm: 1,
		OwnerIncarnation: daemonA.Incarnation, PartnerIncarnation: daemonB.Incarnation}
	next := old
	next.Epoch, next.CoordinatorTerm, next.Owner, next.Partner, next.OwnerIncarnation, next.PartnerIncarnation = 2, 2, id(nodeB), id(nodeC), daemonB.Incarnation, daemonC.Incarnation
	c := takeover.Case{Attempt: id(n), Authority: b.auth, Promise: b.promise(n), Pair: [2]record.Launch{daemonB, daemonC}, Predecessors: []record.Authority{old}, Successors: []record.Authority{next}}
	domains, err := b.exc.Domains(b.t.Context(), b.auth, [2]record.Launch{daemonB, daemonC})
	if err != nil {
		b.t.Fatal(err)
	}
	for _, d := range domains {
		if slices.Contains(append([]record.Launch{daemonA}, open...), d.Launch) {
			c.Open = append(c.Open, d)
		}
	}
	return c
}

// step is one call of C3 for A, as the engine makes one, a long time after the last.
func (b *bench) step(c takeover.Case) (transition.Outcome, error) {
	b.rig.Clock.Advance(2 * time.Hour)
	return b.exc.Exclude(b.t.Context(), c, id(nodeA))
}

// waits runs C3 n times. Each time it has to wait for the reason.
func (b *bench) waits(c takeover.Case, n int, reason, says string) {
	b.t.Helper()
	for range n {
		out, err := b.step(c)
		if got := takeover.WaitReason(err); got != reason || !strings.Contains(errText(err), says) || len(out.Evidence) != 0 {
			b.t.Fatalf("%q: %v, %+v", got, err, out)
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// finish runs C3 until it has its proof, and holds everything to it that later steps do.
func (b *bench) finish(c takeover.Case) []transition.Evidence {
	b.t.Helper()
	var out transition.Outcome
	err := errAway
	for range 8 {
		if out, err = b.step(c); err == nil {
			break
		}
		if takeover.WaitReason(err) == "" {
			b.t.Fatal(err)
		}
	}
	if err != nil || len(out.Evidence) == 0 {
		b.t.Fatalf("no proof: %v, %+v", err, out)
	}
	if ok, err := b.exc.Verify(b.t.Context(), c.Attempt, id(nodeA), out.Evidence); err != nil || !ok {
		b.t.Fatal(ok, err)
	}
	if got := b.closed(c); len(got) != len(c.Open) {
		b.t.Fatalf("closed %v of %v", got, c.Open)
	}
	return out.Evidence
}

// closed are the domains that the fence set of C4 gives for what C3 left in the log.
func (b *bench) closed(c takeover.Case) []fence.Key {
	b.t.Helper()
	x := b.exc.Exclusion()
	replies, proofs, err := x.Proofs(b.t.Context(), c)
	if err != nil || len(replies) != 0 {
		b.t.Fatal(replies, err)
	}
	var out []fence.Key
	for _, d := range c.Open {
		for _, a := range proofs {
			if a.Launch == d.Launch && (d.Kind != fence.View || slices.Contains(a.Views, d.View)) && x.Verifier.Verify(a) == nil {
				out = append(out, d.Key)
				break
			}
		}
	}
	return out
}

// counts are the questions, the requests and the stops so far.
func (b *bench) counts(asked, sent, stops int) {
	b.t.Helper()
	if len(b.rig.Asked) != asked || len(b.rig.Sent) != sent || b.rig.Stops(id(nodeA)) != stops {
		b.t.Fatalf("%d questions, %d requests, %d stops; want %d, %d, %d", len(b.rig.Asked), len(b.rig.Sent), b.rig.Stops(id(nodeA)), asked, sent, stops)
	}
	if b.rig.Stops(id(nodeB)) != 0 || b.rig.Stops(id(nodeC)) != 0 {
		b.t.Fatal("a guest of the pair was stopped")
	}
}

func digest(b []byte) record.Hash { return sha256.Sum256(b) }

func (b *bench) end(n byte) {
	b.t.Helper()
	if err := b.asks.End(b.t.Context(), id(n), participant.AskNeedsOperator, "test"); err != nil {
		b.t.Fatal(err)
	}
}

func target(b *bench, node byte) codec.Target { return b.rig.Guest(id(node)).Target }

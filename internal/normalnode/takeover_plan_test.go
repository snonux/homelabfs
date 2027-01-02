package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

func planID(n byte) record.UUID { var u record.UUID; u[0], u[15] = 0x40, n; return u }

func planLaunchOf(node, launch byte) record.Launch {
	return record.Launch{Node: planID(node), Incarnation: planID(launch)}
}

// planGood are the facts of B where nothing blocks: nodes 1 (A), 2 (B, this one) and 3 (C).
func planGood(t *testing.T) planFacts {
	t.Helper()
	nodes := []record.UUID{planID(1), planID(2), planID(3)}
	a := record.NormalAuthority{Cluster: planID(20), Registry: planID(21), RegistryRevision: 1, RecoveryGeneration: planID(22), Closure: planID(23), ManifestVersion: 1, Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: planID(7), Generation: planID(24), Configuration: planID(25), Epoch: 1, Replicas: nodes}},
		Sequencer: planLaunchOf(1, 11), OwnerPartner: planLaunchOf(2, 12), FenceLineage: []record.Hash{{1}}}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	c := planLaunchOf(3, 13)
	f := planFacts{self: a.OwnerPartner, known: true, installed: true, authority: a, hash: hash, retires: true, registry: 5, sessions: []admin.PlanSession{{PlanLaunch: planLaunch(c), Ready: true}}, peers: map[record.UUID]record.Launch{c.Node: c}}
	f.ask = admin.TakeoverPlanRequest{Volume: planID(7).String(), LostNode: planID(1).String(), Authority: hex.EncodeToString(hash[:])}
	f.disk = planDisk{streams: []planStream{{stream: record.OriginStream{Origin: planID(1)}, first: 1, through: 9, slot: 9}, {stream: record.OriginStream{Origin: planID(2)}, first: 1, through: 3},
		{stream: record.OriginStream{Origin: planID(3)}, first: 1, through: 3}}, slot: 9, selected: 9, checkpoint: &planCheckpoint{slot: 4}}
	f.etcd = planEtcdGood(a, hash)
	return f
}

func planEtcdGood(a record.NormalAuthority, hash record.Hash) planEtcd {
	history := cluster.History{Generation: a.RecoveryGeneration, Configuration: planID(25), Epoch: 1, CoordinatorTerm: 1}
	p := coord.Policy{Mode: coord.Normal, Registry: cluster.Config{Revision: 5, Volumes: []cluster.Volume{{ID: planID(7), History: history}}}}
	for _, n := range a.Admitted {
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted})
		p.Registry.Volumes[0].Members = append(p.Registry.Volumes[0].Members, cluster.Member{Node: n})
	}
	return planEtcd{policy: &coord.Snapshot{Policy: p, Revision: 3}, grant: &coord.Allocation{Grant: coord.Grant{Owner: a.Sequencer.Node, Incarnation: a.Sequencer.Incarnation, History: history}, Revision: 4},
		activation: &coord.ActivationRecord{Revision: 4, Activation: coord.Activation{Authority: hex.EncodeToString(hash[:]), Attempt: planID(60), Sequencer: coord.Launch(a.Sequencer), Partner: coord.Launch(a.OwnerPartner)}}}
}

func planNames(l []admin.PlanLine) (names []string) {
	for _, b := range l {
		names = append(names, b.Name)
	}
	return names
}

func TestPlanWithoutABlock(t *testing.T) {
	p := planGood(t).plan(time.Unix(0, 0))
	if p.Verdict != admin.PlanNoBlock || p.Blocks == nil || len(p.Blocks) != 0 {
		t.Fatalf("%s %+v", p.Verdict, p.Blocks)
	}
	if !strings.Contains(p.Note, "promises nothing about a later moment") {
		t.Fatal(p.Note)
	}
	second := planGood(t) // a takeover came before; etcd and the base are here
	second.authority.ManifestVersion = 2
	if b := second.plan(time.Unix(0, 0)).Blocks; len(b) != 0 {
		t.Errorf("of a successor: %+v", b)
	}
	want := []string{UnknownSlotsOfA, UnknownTransactionsOfA, UnknownDiskOfA, UnknownLifeOfA, UnknownBroker, UnknownOther, UnknownFrontEnds, UnknownController, UnknownClaims}
	if got := planNames(p.NotKnown); !slices.Equal(got, want) {
		t.Fatalf("not known: %v", got)
	}
	f := p.Found
	if f.Role != "B" || f.Pair == nil || f.Pair.A.Node != planID(2).String() || f.Pair.B.Node != planID(3).String() || f.Etcd.NextEpoch != 2 {
		t.Fatalf("%+v", f)
	}
	if s := f.Slots; s.AtLeast != 9 || s.Checkpoint != 4 || s.After != 5 || !s.All || s.Limit != 4096 {
		t.Fatalf("%+v", s)
	}
}

// says gives the old authority a setting of all_origin_nameless_end, and etcd and the request its new hash.
func (f *planFacts) says(namelessEnd bool) {
	f.authority.ManifestSHA256 = record.SettingsManifest(namelessEnd)
	hash, err := record.NormalAuthorityHash(f.authority)
	if err != nil {
		panic(err)
	}
	f.hash = hash
	f.ask.Authority = hex.EncodeToString(hash[:])
	f.etcd.activation.Activation.Authority = f.ask.Authority
}

// planBlock is one refusal: what makes it, and the names that it gives.
type planBlock struct {
	what string
	set  func(*planFacts)
	want []string
}

func checkPlanBlocks(t *testing.T, blocks []planBlock) {
	t.Helper()
	for _, b := range blocks {
		t.Run(b.what, func(t *testing.T) {
			f := planGood(t)
			b.set(&f)
			p := f.plan(time.Unix(0, 0))
			if got := planNames(p.Blocks); !slices.Equal(got, b.want) {
				t.Fatalf("blocks %+v, want %v", p.Blocks, b.want)
			}
			if p.Verdict != admin.PlanBlocked {
				t.Fatal(p.Verdict)
			}
			for _, l := range append(p.Blocks, p.NotKnown...) {
				if l.Reason == "" || l.Needs == "" {
					t.Errorf("%+v does not say all", l)
				}
			}
		})
	}
}

// What takeover-start would refuse for the fence, no plan can tell: it says so, and who looks. Whether this daemon has the keys it knows.
func TestThePlanSaysWhatOnlyTheCommandLooksAt(t *testing.T) {
	line := func(f planFacts, name string) admin.PlanLine {
		l := f.notKnown()
		i := slices.IndexFunc(l, func(b admin.PlanLine) bool { return b.Name == name })
		if i < 0 {
			t.Fatalf("no %s in %v", name, planNames(l))
		}
		return l[i]
	}
	f := planGood(t)
	if b := line(f, UnknownBroker); !strings.Contains(b.Reason, takeover.BlockCannotFence) || strings.HasSuffix(b.Reason, "...") || !strings.Contains(b.Needs, "takeover-start looks") {
		t.Errorf("%+v", b)
	}
	const refused = "takeover-start is refused here (TAKEOVER_NOT_BUILT)"
	if b := line(f, UnknownController); !strings.Contains(b.Needs, refused) {
		t.Errorf("without the keys: %+v", b)
	}
	f.o.Whole = true
	if b := line(f, UnknownController); strings.Contains(b.Needs, "TAKEOVER_NOT_BUILT") {
		t.Errorf("with the keys: %+v", b)
	}
}

// Only a daemon with the keys of a whole takeover is asked whether it can serve a successor. The facts ask at each.
func TestThePlanSaysWhoCannotServe(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	for _, whole := range []bool{false, true} {
		p, err := n.TakeoverPlan(t.Context(), admin.TakeoverPlanRequest{}, PlanOptions{Whole: whole})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(p.Blocks, func(b admin.PlanLine) bool { return b.Name == takeover.BlockCannotServe })
		if i >= 0 != whole || whole && (p.Blocks[i].Reason != ErrServeNotBuilt.Error() || p.Blocks[i].Needs != takeover.NeedsServer) {
			t.Errorf("with the keys %t: %+v", whole, p.Blocks)
		}
	}
}

func TestPlanBlocksOfTheRequestAndTheNode(t *testing.T) {
	checkPlanBlocks(t, []planBlock{
		{"nothing to serve a successor with", func(f *planFacts) { f.noServer = ErrServeNotBuilt }, []string{takeover.BlockCannotServe}},
		{"nothing named", func(f *planFacts) { f.ask = admin.TakeoverPlanRequest{} }, []string{BlockNotNamed}},
		{"no authority named", func(f *planFacts) { f.ask.Authority = "" }, []string{BlockNotNamed}},
		{"another volume", func(f *planFacts) { f.ask.Volume = planID(8).String() }, []string{BlockVolume}},
		{"another authority", func(f *planFacts) { f.ask.Authority = strings.Repeat("0", 64) }, []string{BlockAuthority}},
		{"the lost node is not A", func(f *planFacts) { f.ask.LostNode = planID(3).String() }, []string{BlockLostNode}},
		{"on A", func(f *planFacts) { f.self = f.authority.Sequencer }, []string{BlockOnA}},
		{"outside S", func(f *planFacts) { f.self = planLaunchOf(9, 9) }, []string{BlockNotInS}},
		{"not installed", func(f *planFacts) { f.installed, f.held = false, &admin.NotInstalled{Reason: HeldClosed, Needs: "x"} }, []string{BlockNotInstalled}},
		{"not installed, so no session", func(f *planFacts) {
			f.installed, f.held, f.sessions, f.peers = false, &admin.NotInstalled{Reason: HeldGates, Needs: "x"}, nil, nil
		}, []string{BlockNotInstalled}},
		{"not installed now", func(f *planFacts) { f.installed = false }, []string{BlockNotInstalled}},
		{"stopped", func(f *planFacts) { f.stopped = &admin.HeldAlso{Reason: HeldGates, Needs: "x"} }, []string{BlockStopped}},
		{"emergency", func(f *planFacts) { f.barred = ErrEmergencyActive }, []string{BlockEmergency}},
		{"retired by a loss", func(f *planFacts) { f.stopped = &admin.HeldAlso{Reason: HeldRetired, Needs: "x"} }, []string{BlockStopped, BlockLoss}},
		{"held by a loss", func(f *planFacts) {
			f.installed, f.held = false, &admin.NotInstalled{Reason: HeldClosed, Needs: "x", Also: []admin.HeldAlso{{Reason: HeldRetired}}}
		}, []string{BlockNotInstalled, BlockLoss}},
		{"a takeover came before, and its base is not here", func(f *planFacts) { f.noBase = true }, []string{BlockNoBase}},
		{"front end", func(f *planFacts) { f.o.FrontEnd = true }, []string{BlockFrontEnd}},
		{"B was restarted", func(f *planFacts) {
			f.self.Incarnation, f.stopped = planID(99), &admin.HeldAlso{Reason: HeldEarlierLaunch}
		}, []string{BlockOwnLaunch}},
	})
}

func TestPlanBlocksOfTheClosureAndThePeers(t *testing.T) {
	atC := func(f *planFacts, b record.Launch) {
		f.self = planLaunchOf(3, 13)
		f.sessions, f.peers = []admin.PlanSession{{PlanLaunch: planLaunch(b), Ready: true}}, map[record.UUID]record.Launch{b.Node: b}
	}
	checkPlanBlocks(t, []planBlock{
		{"two volumes", func(f *planFacts) { f.authority.Volumes = append(f.authority.Volumes, f.authority.Volumes[0]) }, []string{BlockVolumes}},
		{"two copies", func(f *planFacts) {
			f.authority.Volumes[0].Replicas = f.authority.Admitted[:2]
			f.etcd.policy.Policy.Registry.Volumes[0].Members = f.etcd.policy.Policy.Registry.Volumes[0].Members[:2]
		}, []string{BlockCopies}},
		{"no session with C", func(f *planFacts) { f.sessions, f.peers = nil, nil }, []string{BlockPartner}},
		{"C is not ready", func(f *planFacts) { f.sessions[0].Ready = false }, []string{BlockPartner}},
		{"at C, B was restarted", func(f *planFacts) { atC(f, planLaunchOf(2, 99)) }, []string{BlockOtherLaunch}},
	})
	f := planGood(t)
	atC(&f, f.authority.OwnerPartner)
	if pair, err := f.pair(); err != nil || pair[0] != f.authority.OwnerPartner || pair[1] != f.self || len(f.blocks()) != 0 || f.found().Role != "C" {
		t.Fatalf("%v %v %v", pair, err, f.blocks())
	}
}

func TestPlanBlocksOfTheDisk(t *testing.T) {
	other := transition.Dependency{Kind: transition.DependTransaction, Volumes: []record.UUID{planID(7), planID(8)}, Known: true}
	checkPlanBlocks(t, []planBlock{
		{"transaction", func(f *planFacts) { f.disk.transaction = "frame 3" }, []string{BlockTransaction}},
		{"tied to another volume", func(f *planFacts) { f.disk.dependencies = []transition.Dependency{other} }, []string{BlockVolumes}},
		{"a stream cannot be read", func(f *planFacts) { f.disk.streams[0].err = errors.New("bad") }, []string{BlockDiscovery}},
		{"bad and late", func(f *planFacts) { f.disk.streams[0].err = errors.Join(errors.New("bad"), errPlanTime) }, []string{BlockDiscovery}},
		{"own streams unknown", func(f *planFacts) { f.disk.unknown = errOwnUnknown }, []string{BlockDiscovery}},
		{"no stream", func(f *planFacts) { f.disk.streams = nil }, []string{BlockDiscovery}},
		{"another look runs", func(f *planFacts) { f.disk = planDisk{hangs: ErrPlanHangs, unknown: ErrPlanHangs, busy: true} }, []string{BlockDiskHangs, BlockNamelessEnd}},
		{"an end that was set aside", func(f *planFacts) { f.disk.aside = "a journal" }, []string{BlockEndAside}},
		{"the trace of a loss", func(f *planFacts) { f.disk.lost = true }, []string{BlockLostFrames}},
		{"no frame of its own", func(f *planFacts) { f.disk.streams[1].through = 0 }, []string{BlockNoFrame}},
		{"no journal of its own", func(f *planFacts) { f.disk.streams = f.disk.streams[:1] }, []string{BlockNoFrame}},
		{"nor known", func(f *planFacts) { f.disk.streams[1].through, f.disk.streams[1].err = 0, errors.New("bad") }, []string{BlockDiscovery}},
		{"no slot, and no checkpoint", func(f *planFacts) { f.disk.slot, f.disk.selected, f.disk.checkpoint = 0, 0, nil }, []string{BlockNoSlot, BlockNamelessEnd}},
		{"no slot since the takeover before", func(f *planFacts) {
			f.disk.slot, f.disk.selected, f.disk.checkpoint, f.disk.began = 0, 0, nil, true
		}, []string{BlockNamelessEnd}},
		{"3585 slots", func(f *planFacts) { f.disk.slot = 4 + 3585 }, []string{BlockSlots}}, // up to C1 there can be more
		{"4097 slots", func(f *planFacts) { f.disk.slot = 4 + 4097 }, []string{BlockSlots}},
		{"4097 slots from the first on", func(f *planFacts) { f.disk.slot, f.disk.checkpoint = 4097, nil }, []string{BlockSlots, BlockNamelessEnd}},
		{"more frames than a report reads", func(f *planFacts) { f.disk.work = record.MaxReportWork + 1 }, []string{BlockReport}},
		{"more journals than a report lists", func(f *planFacts) {
			f.disk.self, f.disk.streams[1].stream.Journal = f.self.Node, planID(50)
			for range maxReportJournals {
				f.disk.streams = append(f.disk.streams, f.disk.streams[1])
			}
		}, []string{BlockReport}},
		{"more journals of A than a recovery names", func(f *planFacts) { f.disk.streams = manyJournals(f, record.MaxFactsJournals-planJournalsLeft+1) }, []string{BlockReport}},
		{"more starts than a report has room for", func(f *planFacts) {
			f.disk.self, f.disk.wrote, f.disk.streams[1].stream.Journal = f.self.Node, map[record.UUID]bool{}, planID(50)
			for i := range 1000 {
				f.disk.wrote[record.UUID{1, byte(i), byte(i >> 8)}] = true
				f.disk.streams = append(f.disk.streams, f.disk.streams[1])
			}
		}, []string{BlockReport}},
		{"a report that this node could not keep beside its seal and another one", func(f *planFacts) {
			f.disk.self, f.disk.wrote, f.disk.streams[1].stream.Journal = f.self.Node, map[record.UUID]bool{}, planID(50)
			for i := range 500 { // 122 MiB: one alone would fit
				f.disk.wrote[record.UUID{1, byte(i), byte(i >> 8)}] = true
				f.disk.streams = append(f.disk.streams, f.disk.streams[1])
			}
		}, []string{BlockReport}},
		{"the same with the starts that wrote nothing", func(f *planFacts) {
			f.disk.self, f.disk.wrote, f.disk.streams[1].stream.Journal = f.self.Node, map[record.UUID]bool{}, planID(50)
			for i := range 200 { // 19.6 MiB of 21.3 without them
				f.disk.wrote[record.UUID{1, byte(i)}] = true
				f.disk.streams = append(f.disk.streams, f.disk.streams[1])
			}
			f.disk.begun = 1000
		}, []string{BlockReport}},
		{"starts that cannot be listed", func(f *planFacts) { f.disk.starts = errors.New("too many") }, []string{BlockReport}},
		{"no permanent ledger", func(f *planFacts) { f.retires = false }, []string{BlockRetirement}},
		{"another setting", func(f *planFacts) { f.nameless = true }, []string{BlockNamelessEnd}},
		{"transactions, and this node has none", func(f *planFacts) { f.authority.ManifestSHA256 = record.RunsManifest() }, []string{BlockTransaction}},
		{"a node with transactions, and an authority without", func(f *planFacts) { f.says(false); f.runs = true }, []string{BlockTransaction}},
		{"another setting, by the authority", func(f *planFacts) { f.says(true); f.disk.checkpoint = nil }, []string{BlockNamelessEnd}},
		{"a checkpoint that contradicts the authority", func(f *planFacts) { f.says(true) }, []string{BlockNamelessEnd}},
		{"a bad checkpoint, and the authority says it", func(f *planFacts) {
			f.says(false)
			f.disk.checkpoint, f.disk.checkpointErr = nil, errors.New("bad")
		}, []string{BlockNamelessEnd}},
		{"a bad checkpoint", func(f *planFacts) { f.disk.checkpoint, f.disk.checkpointErr = nil, errors.New("bad") }, []string{BlockNamelessEnd}},
	})
	f := planGood(t)
	for busy, says := range map[bool]string{false: "see to the disk of this node", true: "make the plan again"} {
		f.disk = planDisk{hangs: ErrPlanHangs, busy: busy}
		if b := f.blocks(); b[0].Name != BlockDiskHangs || !strings.HasPrefix(b[0].Needs, says) {
			t.Fatalf("busy %v: %+v", busy, b)
		}
	}
	f = planGood(t)
	f.says(false)
	f.disk.slot, f.disk.checkpoint = 9, nil
	if b := f.blocks(); len(b) != 0 {
		t.Fatalf("no checkpoint yet, and the authority says the setting: %+v", b)
	}
	f = planGood(t)
	f.disk.slot, f.disk.work = 4+3584, record.MaxReportWork
	if b := f.blocks(); len(b) != 0 {
		t.Fatalf("3584 slots: %+v", b)
	}
	f.disk.stopped, f.disk.slot, f.disk.work = true, 4+4096-64, record.MaxReportWork+record.ReportWorkMargin-8<<20
	if b := f.blocks(); len(b) != 0 {
		t.Fatalf("a stopped node needs room only for what A has under way: %+v", b)
	}
	f.disk.slot++
	f.disk.work++
	if b := planNames(f.blocks()); !slices.Equal(b, []string{BlockSlots, BlockReport}) {
		t.Fatalf("but the limits: %v", b)
	}
}

// A held node has no session with anybody, so it cannot tell whether the other node runs. It says that, and never that a
// daemon has to be started. A node with an authority says the latter.
func TestPlanOfAHeldNodeDoesNotKnowTheOtherOne(t *testing.T) {
	for _, installed := range []bool{false, true} {
		f := planGood(t)
		f.installed, f.sessions, f.peers = installed, nil, nil
		p := f.plan(time.Now())
		if got := slices.Contains(planNames(p.NotKnown), UnknownPartner); got == installed || slices.Contains(planNames(p.Blocks), BlockPartner) != installed || p.Verdict == admin.PlanNoBlock {
			t.Errorf("installed %v: %v, %v", installed, planNames(p.Blocks), planNames(p.NotKnown))
		}
	}
}

// What C2 would find at a node that has both nodes stopped by then, the facts for D1 say before.
func TestFactsWithoutAFrameOfItsOwn(t *testing.T) {
	f := planGood(t)
	var before, after planLines
	f.factsOfDisk(&before)
	f.disk.streams[1].through = 0
	if f.factsOfDisk(&after); len(before) != 0 || !slices.Equal(planNames(after), []string{BlockNoFrame}) {
		t.Fatal(before, after)
	}
	told := takeover.Facts{By: f.self, Registry: 5, Blocks: []takeover.Line{{Name: after[0].Name, Reason: after[0].Reason}}}
	if m := told.Message(planID(1)); len(m.Blocks) != 1 || m.Blocks[0].Name != BlockNoFrame {
		t.Fatalf("the other node hears %+v", m.Blocks)
	}
}

// Too little time is a block, as nobody knows what is in the frames, and it says how many they are.
func TestPlanOutOfTime(t *testing.T) {
	f := planGood(t)
	f.disk.streams[0].err, f.disk.streams[0].unread = errPlanTime, 7
	p := f.plan(time.Unix(0, 0))
	if !slices.Equal(planNames(p.Blocks), []string{BlockDiscovery}) || p.Verdict != admin.PlanBlocked || !strings.Contains(p.Blocks[0].Reason, "at least 7 frames") || !slices.Contains(planNames(p.NotKnown), UnknownFrames) || p.Found.Slots.All || p.Found.Slots.Streams[0].Unknown == "" {
		t.Fatalf("%+v", p)
	}
}

// manyJournals are the journals of f and more of A, with a frame in n of them.
func manyJournals(f *planFacts, n int) []planStream {
	out := slices.Clone(f.disk.streams)
	for i := len(out); i < n; i++ {
		s := out[0]
		s.stream.Journal = record.UUID{2, byte(i >> 8), byte(i)}
		out = append(out, s)
	}
	empty := out[0]
	empty.stream.Journal, empty.through = planID(51), 0
	return append(out, empty)
}

// Up to the limit a node reports, and one that is stopped may have used the margin.
func TestPlanTakesAsManyJournalsAsARecoveryNames(t *testing.T) {
	most := record.MaxFactsJournals - planJournalsLeft
	for n, stopped := range map[int]bool{most: false, most + 1: true, record.MaxFactsJournals: true} {
		f := planGood(t)
		f.disk.streams, f.disk.stopped = manyJournals(&f, n), stopped
		if err := f.disk.reports(); err != nil {
			t.Errorf("%d journals, stopped %v: %v", n, stopped, err)
		}
	}
	f := planGood(t)
	f.disk.streams, f.disk.stopped = manyJournals(&f, record.MaxFactsJournals+1), true
	if f.disk.reports() == nil {
		t.Error("more than the facts of a node tell")
	}
}

func TestPlanBlocksOfEtcd(t *testing.T) {
	bad := func(err error) func(*planFacts) { return func(f *planFacts) { f.etcd = planEtcd{err: err} } }
	volume := func(f *planFacts) *cluster.Volume { return &f.etcd.policy.Policy.Registry.Volumes[0] }
	reserved := func(attempt byte) *coord.ReservationRecord {
		return &coord.ReservationRecord{Reservation: coord.Reservation{Attempt: planID(attempt), History: cluster.History{Epoch: 2}}}
	}
	checkPlanBlocks(t, []planBlock{
		{"no answer", bad(fmt.Errorf("x: %w", coord.ErrUnavailable)), []string{BlockEtcdAnswer}},
		{"too late", bad(context.DeadlineExceeded), []string{BlockEtcdAnswer}},
		{"denied", bad(coord.ErrDenied), []string{BlockEtcdDenied}},
		{"unreadable", bad(errors.New("bad JSON")), []string{BlockEtcdRead}},
		{"the policy changed", func(f *planFacts) { f.etcd.changed = true }, []string{BlockEtcdChanged}},
		{"no policy", func(f *planFacts) { f.etcd.policy = nil }, []string{BlockNoPolicy}},
		{"emergency", func(f *planFacts) { f.etcd.policy.Policy.Mode = coord.Emergency }, []string{BlockEmergency}},
		{"registry", func(f *planFacts) { f.registry = 6 }, []string{BlockRegistry}},
		{"volume missing", func(f *planFacts) { volume(f).ID = planID(8) }, []string{BlockPolicyVolume, BlockEpoch}},
		{"generation", func(f *planFacts) { volume(f).History.Generation = planID(90) }, []string{BlockGeneration}},
		{"a node left", func(f *planFacts) { f.etcd.policy.Policy.Registry.Nodes[2].Admission = cluster.Removed }, []string{BlockSet}},
		{"another member", func(f *planFacts) { volume(f).Members[2].Node = planID(9) }, []string{BlockSet}},
		{"no grant", func(f *planFacts) { f.etcd.grant = nil }, []string{BlockNoGrant}},
		{"no activation", func(f *planFacts) { f.etcd.activation = nil }, []string{BlockNoActivation}},
		{"not the first, no grant", func(f *planFacts) { f.authority.ManifestVersion, f.etcd.grant = 2, nil }, []string{BlockNotFirst, BlockNoGrant}},
		{"not the first, no activation", func(f *planFacts) { f.authority.ManifestVersion, f.etcd.activation = 2, nil }, []string{BlockNotFirst, BlockNoActivation}},
		{"a takeover came before, and etcd is away", func(f *planFacts) {
			f.authority.ManifestVersion = 2
			f.etcd = planEtcd{err: coord.ErrUnavailable}
		}, []string{BlockEtcdAnswer}},
		{"grant of another configuration", func(f *planFacts) { f.etcd.grant.Grant.History.Configuration = planID(91) }, []string{BlockGrant}},
		{"grant of a later epoch", func(f *planFacts) { f.etcd.grant.Grant.History.Epoch = 2 }, []string{BlockGrant}},
		{"grant of another node", func(f *planFacts) { f.etcd.grant.Grant.Owner = planID(3) }, []string{BlockGrant}},
		{"grant of another launch of A", func(f *planFacts) { f.etcd.grant.Grant.Incarnation = planID(93) }, []string{BlockGrant}},
		{"another authority is active", func(f *planFacts) { f.etcd.activation.Activation.Authority = strings.Repeat("0", 64) }, []string{BlockActivation}},
		{"its successor is active", func(f *planFacts) {
			hash := ptHash(t, f.authority)
			x := &f.etcd.activation.Activation
			x.Authority, x.Lineage = strings.Repeat("0", 64), []string{hex.EncodeToString(hash[:])}
			f.etcd.grant.Grant.Owner = planID(3)
		}, []string{BlockSucceeded}},
		{"another A is active", func(f *planFacts) { f.etcd.activation.Activation.Sequencer.Incarnation = planID(92) }, []string{BlockActivation}},
		{"another B is active", func(f *planFacts) { f.etcd.activation.Activation.Partner.Incarnation = planID(92) }, []string{BlockActivation}},
		{"two writes", func(f *planFacts) { f.etcd.activation.Revision = 9 }, []string{BlockTwoWrites}},
		{"another attempt", func(f *planFacts) { f.etcd.reservation = reserved(61) }, []string{BlockAttempt}},
		{"an old etcd", func(f *planFacts) { f.authority.Volumes[0].Epoch = 7 }, []string{BlockGrant, BlockEpoch}},
	})
	f := planGood(t)
	f.etcd.reservation = reserved(60) // the attempt that is active is over
	if b := f.blocks(); len(b) != 0 || f.etcd.nextEpoch(planID(7)) != 3 {
		t.Fatalf("%+v", b)
	}
}

// The next epoch is above each of the three, as in coord.Client.Reserve; one that has no next is refused.
func TestPlanNextEpoch(t *testing.T) {
	f := planGood(t)
	f.etcd.grant.Grant.History.Epoch = 8
	if n := f.etcd.nextEpoch(planID(7)); n != 9 {
		t.Fatal(n)
	}
	f.etcd.policy.Policy.Registry.Volumes[0].History.Epoch = ^uint64(0)
	if n := f.etcd.nextEpoch(planID(7)); n != 0 || !slices.Contains(planNames(f.blocks()), BlockEpoch) {
		t.Fatal(n)
	}
}

// A node that knows no authority says so, and what it did not look at.
func TestPlanWithoutAnAuthority(t *testing.T) {
	f := planFacts{self: planLaunchOf(2, 12), held: &admin.NotInstalled{Reason: HeldNoAuthority, Needs: "x"}}
	p := f.plan(time.Unix(0, 0))
	if !slices.Equal(planNames(p.Blocks), []string{BlockNotInstalled, BlockRetirement}) || !slices.Contains(planNames(p.NotKnown), UnknownRest) || p.Found.Etcd != nil || p.Found.Authority != "" {
		t.Fatalf("%+v", p)
	}
}

func TestDiscoverer(t *testing.T) {
	f := planGood(t)
	c := closureDiscoverer{look: func(context.Context) (planFacts, error) { return f, nil }}
	r := transition.Request{Step: transition.Step{ID: "D1"}, Header: transition.AttemptHeader{Predecessors: []record.Hash{f.hash}}}
	perform := func(hold transition.Hold, reason string) transition.Outcome {
		t.Helper()
		out, err := c.Perform(t.Context(), r)
		if err != nil || out.Hold != hold || out.Reason != reason || (hold != transition.Running) != (out.Evidence == nil && out.Members == nil) {
			t.Fatalf("%+v %v", out, err)
		}
		return out
	}
	out := perform(transition.Running, "")
	if !slices.Equal(out.Members, []record.UUID{planID(7)}) {
		t.Fatalf("%v", out.Members)
	}
	for _, e := range [][]transition.Evidence{out.Evidence, nil, {{Class: transition.ClassAuthority}}} {
		if ok, err := c.Verify(t.Context(), r, e); err != nil || ok != (len(e) == 1 && e[0].Digest == f.hash) {
			t.Fatalf("%v: %v %v", e, ok, err)
		}
	}
	good := f
	f.disk.streams = []planStream{{err: errPlanTime}}
	perform(transition.Waiting, "discovery")
	f = good
	f.disk.selected, f.disk.checkpoint = 0, nil
	perform(transition.NeedsOperator, "no-selected-slot")
	f = good
	f.sessions = nil
	perform(transition.Waiting, "partner-unavailable")
	f = good
	r.Header.Predecessors = []record.Hash{{1}}
	if _, err := c.Perform(t.Context(), r); err == nil {
		t.Fatal("D1 about another authority")
	}
	r.Step.ID = "D2"
	if _, err := c.Perform(t.Context(), r); !errors.Is(err, ErrNotDiscovery) {
		t.Fatal(err)
	}
}

// Streams that were read, that end the time, that cannot be read, and that were trimmed.
func TestPlanReadsStreams(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	f := planGood(t)
	v := f.authority.Volumes[0]
	stream := record.OriginStream{Cluster: f.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: 1, Origin: planID(2), Journal: planID(40)}
	j, err := NewSharedJournals(disk, segment.OriginLimits{Instance: segment.Limits{Segments: 8, Bytes: 1 << 20}}).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	grant := record.NormalRef{Stream: stream, Sequence: 9, Creator: f.authority.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
	grant.Stream.Origin = planID(1)
	origin := grant.Stream
	origin.Origin = planID(3)
	for n, payload := range []any{record.OriginOpen{Segment: planID(41), MaximumBytes: 1024},
		record.MemoryAcceptance{Grant: grant, Slot: record.OrderedSlot{Authority: f.hash, Sequencer: f.authority.Sequencer, Serial: 7}, Origin: origin, Recipient: f.self, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}},
		record.MemoryAcceptance{Grant: grant, Slot: record.OrderedSlot{Authority: record.Hash{9}, Sequencer: f.authority.Sequencer, Serial: 70}, Origin: origin, Recipient: f.self, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}} {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: uint64(n + 1), Operation: planID(42), Creator: f.self, Payload: payload})
		if err == nil {
			_, err = j.Append(t.Context(), raw)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(ctx context.Context) planDisk {
		d := planDisk{streams: []planStream{{stream: stream, src: j.OriginSource}}}
		d.readAll(ctx, f.hash)
		return d
	}
	if d := read(t.Context()); !d.all() || d.slot != 7 || d.selected != 0 || d.streams[0].through != 3 || d.onlyLate() { // the slot of another authority does not count
		t.Fatalf("%+v", d)
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if d := read(over); d.all() || !d.onlyLate() {
		t.Fatalf("%+v", d)
	}
	trimmed := planDisk{streams: []planStream{{stream: stream, first: 7}}}
	trimmed.readAll(t.Context(), f.hash)
	if trimmed.all() || trimmed.onlyLate() || !errors.Is(trimmed.doubt(), errPlanTrimmed) {
		t.Fatalf("%+v", trimmed)
	}
	for through, all := range map[uint64]bool{5: false, 6: true} { // the frames before the first one left have to be in its cut
		cut := []record.SourceCut{{Stream: stream, Through: through}}
		trimmed = planDisk{checkpoint: &planCheckpoint{slot: 3, sources: cut}, streams: []planStream{{stream: stream, first: 7}}}
		if trimmed.readAll(t.Context(), f.hash); trimmed.all() != all {
			t.Fatalf("%d: %+v", through, trimmed)
		}
	}
}

// Whoever has the answer of one look may begin the next one at once: a healthy disk is never
// said to hang because the look before was a moment behind its own answer (finding 11).
func TestPlanLookAfterLook(t *testing.T) {
	var p planLooks
	for i := range 20_000 {
		out, err := p.begin(nil, func() planDisk { return planDisk{} })
		if err != nil {
			t.Fatalf("look %d: %v", i, err)
		}
		<-out
	}
}

// A node that only keeps copies has no role to lose only behind a takeover. An authority that a rollback began is as the first one.
func TestPlanSaysWhetherATakeoverMadeTheAuthority(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*record.NormalVolume)
		want bool
	}{
		"first": {func(*record.NormalVolume) {}, false},
		"taken": {func(v *record.NormalVolume) { v.Epoch = 2 }, true},
		"restored": {func(v *record.NormalVolume) {
			v.Epoch, v.Generation = 5, planID(22)
			v.Configuration = record.RestoredConfiguration(v.Volume, v.Generation)
		}, false},
	} {
		f := planGood(t)
		if c.do(&f.authority.Volumes[0]); f.found().TakenOver != c.want {
			t.Errorf("%s: %t", name, !c.want)
		}
	}
}

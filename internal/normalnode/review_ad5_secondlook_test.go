package normalnode

// The second look of the independent reviews of the long look and of the room (task ad5; docs/reviews/REVIEW-ad5-long-look.md and
// REVIEW-ad5-seal-and-room.md). A test with Shows in its name held a gap, and its cure turned it round.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// aWholeTry is how often a courier asks for one thing (takeover.busyFor).
const aWholeTry = 40

// busyTry is a door at which the first ask of what works behind its time: the asker hears BUSY for a whole try. Meanwhile the work is done.
func busyTry(way takeover.Courier, what uint8) takeover.Courier {
	ask, busy := way.Ask, 0
	way.Looks = takeover.Looks{}
	way.Ask = func(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
		if q.Ask.What != what || busy == aWholeTry {
			return ask(ctx, q)
		}
		if busy++; busy == 1 {
			if _, err := ask(ctx, q); err != nil {
				return record.ReportPart{}, err
			}
		}
		return record.ReportPart{Ask: q.Ask.Ask, By: q.Ask.To, State: record.ReportBusy}, nil
	}
	return way
}

// Finding 8 of the long look, turned round: successorServer.tells looks at each ask whether the node still serves ("what served once can have been stopped since"),
// and V1 asks C once more for just that (partnerServesStill). An answer that is kept behind BUSY does not go past it. An end is kept, or nobody
// would hear one that comes behind its ask each time.
func TestReviewSecondLookShowsServesFromMemory(t *testing.T) {
	z := behindI4(t, 950)
	way := busyTry(z.courier(), record.ReportServe)
	ask := func() error {
		_, err := way.Active(t.Context(), record.ReportServe, z.self(z.nodes[0]), z.q)
		return err
	}
	if err := ask(); takeover.WaitReason(err) == "" {
		t.Fatalf("a whole try: %v", err)
	}
	z.servers[0].err = errors.New("it served the successor, and does not any more") // as tells says it
	if err := ask(); takeover.WaitReason(err) == "" {
		t.Fatalf("the node says how it is: %v", err)
	}
	if n := len(z.servers[0].calls); n != 2 {
		t.Fatalf("its server was asked %d times", n)
	}
	z.servers[0].err = ErrNotActivated
	way = busyTry(z.courier(), record.ReportServe)
	if err := ask(); takeover.WaitReason(err) == "" {
		t.Fatalf("a whole try: %v", err)
	}
	if err := ask(); takeover.EndName(err) == "" || len(z.servers[0].calls) != 3 {
		t.Fatalf("an end of the work behind its ask: %v, %d calls", err, len(z.servers[0].calls))
	}
}

// What the choice keeps is small, whatever came, and no whole of S2 is among it. Another attempt drops all.
func TestReviewSecondLookKeepsLittle(t *testing.T) {
	var m transfers
	ask := func(what uint8, n byte, bytes int) {
		in := m.comes(record.ReportAsk{What: what, Digest: record.Hash{n, what}})
		in.have, in.left = nil, wholeOf(in.key, make([]byte, bytes))
	}
	for n := range byte(200) {
		ask(record.ReportKeep, n, 1<<20)
		ask(record.ReportStore, n, 1<<20)
		ask(record.ReportSurvey+n%(record.ReportServe-record.ReportSurvey+1), n, 100)
	}
	sum := uint64(0)
	for _, in := range m.left {
		sum += in.left.total + uint64(len(in.have))
	}
	if len(m.left) > mostLeft || sum > 100*mostLeft {
		t.Fatalf("%d with %d bytes", len(m.left), sum)
	}
	// One that has not all of its parts leaves nothing, and does not come back half.
	in := m.comes(record.ReportAsk{What: record.ReportSelect, Digest: record.Hash{251}})
	in.have = []byte("half")
	ask(record.ReportView, 252, 1)
	if in = m.comes(record.ReportAsk{What: record.ReportSelect, Digest: record.Hash{251}}); in.have != nil || in.left != nil {
		t.Fatalf("%+v", in)
	}
}

// What the second asking of S5 was for: a frame lands at B behind the look of its answer. S5 ends well with the answer that B left, and each ask
// behind it reads the disk again and stops there. So nothing is chosen from two disks.
func TestReviewSecondLookALateFrameBehindS5(t *testing.T) {
	nodes, _ := servedClosure(t, 43)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(nodes[roleA], b, 3)
	p.copiesOf(nodes[roleA], c, 3)
	all := nodes[roleA].frames()
	slices.Reverse(all)
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	way, pair := busyTry(p.courier(), record.ReportSurvey), [2]record.Launch{p.self(b), p.self(c)}
	var says [2]record.ReportSaid
	for i, at := range pair {
		var err error
		if says[i], err = way.Says(t.Context(), p.sets[1-i], at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := way.Agree(t.Context(), pair, says); takeover.WaitReason(err) == "" {
		t.Fatalf("a whole try: %v", err)
	}
	lateFrameAt(t, p.nodes[pair[0].Node], all[3])
	digest, err := way.Agree(t.Context(), pair, says)
	if err != nil {
		t.Fatalf("by the name that was kept: %v", err)
	}
	if _, err := p.nodes[pair[1].Node].pair(t.Context(), digest); err != nil {
		t.Fatalf("C: %v", err)
	}
	if _, err := p.nodes[pair[0].Node].pair(t.Context(), digest); !errors.Is(err, ErrOtherSurvey) {
		t.Fatalf("B goes on from another disk: %v", err)
	}
}

// Finding 8 of the room, turned round: "make the plan at the other node that lives, too". Since a plan asks the other node, one there at the same moment finds its
// own disk at work for the first. It waits for that look, and does not say DISK_HANGS of a disk that is well.
func TestReviewSecondLookShowsTwoPlansMeet(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	names := func() []string {
		t.Helper()
		p, err := n.TakeoverPlan(t.Context(), admin.TakeoverPlanRequest{}, PlanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return planNames(p.Blocks)
	}
	if slices.Contains(names(), BlockDiskHangs) {
		t.Fatal("alone")
	}
	var once sync.Once
	at, on, was := make(chan struct{}), make(chan struct{}), n.takeover.space
	n.takeover.space = func(ctx context.Context) (vfs.Space, error) { // a long journal takes as long
		once.Do(func() { close(at) }) // it stands for the journals and for the control directory here
		<-on
		return was(ctx)
	}
	told := make(chan record.TakeoverFacts, 1)
	go func() { told <- n.tellFacts(t.Context(), record.Launch{Node: id(3), Incarnation: id(77)}) }() // the plan of the other node
	<-at
	go func() {
		time.Sleep(50 * time.Millisecond) // the plan here finds the other look at work
		close(on)
	}()
	if got := names(); slices.Contains(got, BlockDiskHangs) {
		t.Fatal(got)
	}
	if f := <-told; f.State != record.FactsTold {
		t.Fatalf("%+v", f)
	}
}

// Finding 9 of both reports, turned round: a dial from the node of the controller to the other node ends the session of the controller there, as there is one for
// each direction. So a plan dials nobody while an attempt runs, and says so. For the moment before the attempt, and for each other dial, an ask
// without an answer does not end the name of the question (TestANameStaysOnlyWhileTheNodeIsBusy).
func TestReviewSecondLookShowsAPlanEndsTheSessionOfAController(t *testing.T) {
	h, _ := gatedNode(t)
	h.cfg.Transport.Takeover = true
	h.cfg.Transport.Limits.Message, h.cfg.Transport.Limits.Bytes = 1<<20, 4<<20
	n := h.start()
	ctx, end := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- n.ServeTakeovers(ctx, slog.New(slog.DiscardHandler), TakeoverHooks{}) }()
	defer func() {
		end()
		if err := <-served; err != nil {
			t.Log(err)
		}
	}()
	dial := wire(t, h, n, 3) // one endpoint, as a daemon has it for its controller and its plans
	e, c, err := dial(t.Context(), id(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (takeover.Question{ID: id(70), Node: id(2), Authority: record.Hash{1}, Closure: id(12), Dial: dial}).Facts(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("both sessions go on, so a plan could ask")
	}
	if err := c.Send(t.Context(), record.Hash{1}, id(12), record.TakeoverQuestion{Ask: id(71)}); err == nil {
		t.Fatalf("session %v still goes", e.Session)
	}
	dials, away := 0, errors.New("not in this test")
	n.takeover.fence = &fenceSide{route: TakeoverRoute{NewID: func() (record.UUID, error) { return id(72), nil },
		Dial: func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error) {
			dials++
			return participant.Ends{}, nil, away
		}}}
	defer func() { n.takeover.fence = nil }()
	f := planGood(t)
	f.installed = false // the test has no normal session
	if _, err := n.planOther(t.Context(), f); err == nil || dials > 1 {
		t.Fatalf("without an attempt: %d dials, %v", dials, err)
	}
	was := dials
	f.o.Attempt = true
	if _, f.disk.otherErr = n.planOther(t.Context(), f); f.disk.otherErr == nil || dials != was {
		t.Fatalf("beside an attempt: %d dials, %v", dials, f.disk.otherErr)
	}
	if !slices.ContainsFunc(f.notKnown(), func(l admin.PlanLine) bool {
		return l.Name == UnknownSpace && strings.Contains(l.Reason, "an attempt of this node runs")
	}) {
		t.Fatalf("%+v", f.notKnown())
	}
}

// Finding 10 of the room: why the other node did not say its space, in words of its own for each.
func TestWhyTheOtherNodeSaidNoSpace(t *testing.T) {
	f := planGood(t)
	said := takeover.Facts{By: record.Launch{Node: id(4)}, Authority: f.authority, Asks: record.AsksLast, Space: &record.FactsSpace{Slots: 3}}
	if s, err := spaceSaid(said, f.hash); err != nil || s != said.Space {
		t.Fatal(s, err)
	}
	for want, change := range map[string]func(*takeover.Facts){
		"runs under another authority": func(x *takeover.Facts) {
			x.Authority.Volumes = slices.Clone(x.Authority.Volumes)
			x.Authority.Volumes[0].Epoch++
		},
		"cannot be read":    func(x *takeover.Facts) { x.Authority = record.NormalAuthority{} },
		"an older build":    func(x *takeover.Facts) { x.Space, x.Asks = nil, record.AsksLast-1 },
		"does not know all": func(x *takeover.Facts) { x.Space = nil },
	} {
		x := said
		change(&x)
		if _, err := spaceSaid(x, f.hash); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "%!") || !strings.Contains(err.Error(), x.By.Node.String()) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// A slot, a report and bytes at their limits: no sum of the two nodes comes round to a small number.
func TestReviewSecondLookNoSumComesRound(t *testing.T) {
	const most = 1 << 50
	x := &record.FactsSpace{Slots: most >> 10, Report: most, Places: []record.FactsPlace{{Place: record.PlaceJournals, Free: math.MaxUint64, Wants: most}}}
	for i := range record.MaxFactsJournals {
		x.Journals = append(x.Journals, record.JournalWork{Stream: record.OriginStream{Journal: record.UUID{1, byte(i >> 8), byte(i)}}, Bytes: most})
	}
	if got := takeover.Brought(record.PlaceJournals, &record.FactsSpace{}, x); got != most*(record.MaxFactsJournals+2) {
		t.Fatalf("%d", got)
	}
}

// Whatever D1 let through in one of many states, D5 does too behind one more journal of this launch and all the work that a report has room for,
// in frames of any size, at the node that wrote it and at the one that lacks it.
func TestReviewSecondLookD5BehindD1(t *testing.T) {
	at := spaceAt{place: record.PlaceJournals}
	for _, begun := range []int{1, 9, 200, 1000, 2881} {
		for _, wrote := range []int{1, 5, 40, 200} {
			for _, frame := range []int{270, 4096, 1 << 20} {
				if wrote > begun {
					continue
				}
				state := func(more int, disk uint64, slots uint64, stopped bool) planDisk {
					d := planDisk{self: id(3), begun: begun, stopped: stopped, slot: slots, wrote: map[record.UUID]bool{}}
					for i := range wrote + more {
						l := record.UUID{6: 0x40, 8: 0x80, 14: byte(i >> 8), 15: byte(i)}
						d.wrote[l] = true
						d.streams = append(d.streams, planStream{stream: record.OriginStream{Origin: id(3), Journal: l}, disk: 1 << 20})
					}
					d.streams[0].disk += disk
					return d
				}
				work, disk, frames := int64(record.ReportWorkMargin-record.ReportWorkUnderWay), uint64(0), uint64(0)
				for work > 0 {
					work -= int64(frame) + record.ReportFrameRoom
					disk += record.DiskOf(make([]byte, frame))
					frames++
				}
				d1, d5 := state(0, 0, 10, false), state(1, disk, 10+frames/5+1, true)
				name := fmt.Sprintf("%d starts, %d wrote, frames of %d", begun, wrote, frame)
				if free := d1.needs(at); free-disk < d5.needs(at) {
					t.Errorf("%s: %d are left where it was written, and D5 wants %d", name, (free-disk)>>10, d5.needs(at)>>10)
				}
				lacks := func(x planDisk) planDisk {
					x.self = id(4)
					x.begun, x.wrote, x.streams = 1, nil, []planStream{{disk: 1}}
					return x
				}
				b1, b5 := lacks(state(0, 0, 10, false)), lacks(state(0, 0, 10, true))
				free := b1.needs(at) + takeover.Brought(record.PlaceJournals, b1.told(), d1.told())
				if need := b5.needs(at) + takeover.Brought(record.PlaceJournals, b5.told(), d5.told()); free < need {
					t.Errorf("%s: %d are free where it is lacking, and D5 wants %d", name, free>>10, need>>10)
				}
			}
		}
	}
}

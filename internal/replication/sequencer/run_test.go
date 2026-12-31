package sequencer_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

var (
	setupKinds  = []uint16{record.TxnSessionKind, record.TxnAffinityKind, record.TxnAffinityKind}
	renameKinds = []uint16{record.TxnClaimKind, record.TxnBindKind, record.TxnBeginKind, record.TxnBeginKind, record.TxnPreparedKind, record.TxnPreparedKind,
		record.TxnDecisionKind, record.TxnInstallKind, record.TxnInstallKind, record.TxnViewBarrierKind, record.TxnCompleteKind, record.TxnResultKind}
	write = []uint16{record.NormalGrantKind}
)

func requireKinds(t *testing.T, chain []placed, want ...[]uint16) {
	t.Helper()
	if got := kindsOf(chain); !slices.Equal(got, slices.Concat(want...)) {
		t.Fatalf("order %v, want %v", got, slices.Concat(want...))
	}
}

// Ordinary writes, setup records, a whole rename and an fsync have one order, for a
// remote origin (M is A) and for A itself (M is B). This also answers the review's F2:
// each phase frame lies in A's stream of the volume that it is for.
func TestOrdinaryAndPhaseGrantsHaveOneOrder(t *testing.T) {
	for name, o := range map[string]record.Launch{"remote": launchO1, "owner": launchA} {
		t.Run(name, func(t *testing.T) {
			x := newMixed(t)
			x.write(launchO2, 1)
			x.settle()
			x.setup(o)
			x.settle()
			x.write(o, 2)
			x.settle()
			x.rename(o, 1)
			x.settle()
			x.submitBarrier(launchO2, 3)
			x.settle()
			x.write(launchO2, 4)
			x.settle()

			chain := x.chain()
			requireKinds(t, chain, write, setupKinds, write, renameKinds, write)
			if len(x.replies) != 1 || x.replies[0].State != origintxn.Committed {
				t.Fatalf("replies %+v", x.replies)
			}
			for v, l := range x.ledgers {
				if l.kept != 0 {
					t.Fatalf("%d bytes of room are still kept in the stream of %v", l.kept, v)
				}
			}
			requireGenerations(t, x, chain)
			requireBarrierOverRun(t, x, o, chain)
		})
	}
}

// requireGenerations: base plus serial, on both paths.
func requireGenerations(t *testing.T, x *mixed, chain []placed) {
	t.Helper()
	i := slices.IndexFunc(chain, func(p placed) bool { return p.kind == record.TxnViewBarrierKind })
	want := mixedBase + chain[i].slot.Serial
	if chain[i].generation != want || !slices.Equal(x.plans.published, []uint64{want}) || x.replies[0].Outcome.Generation != want {
		t.Fatalf("generation %d in the barrier, %v published, want %d", chain[i].generation, x.plans.published, want)
	}
	for _, m := range x.net.sent {
		if m.kind == "published" && m.pub.Generation != mixedBase+m.pub.Visible.Slot.Serial {
			t.Fatalf("generation %d of serial %d", m.pub.Generation, m.pub.Visible.Slot.Serial)
		}
	}
}

// requireBarrierOverRun: the fsync names the run's last slot for both volumes, not the
// visible cut below it, and covers what the run's origin holds in both.
func requireBarrierOverRun(t *testing.T, x *mixed, o record.Launch, chain []placed) {
	t.Helper()
	b := x.net.barriers[len(x.net.barriers)-1].body
	head := chain[len(chain)-2].selected
	if len(b.Cuts) != 2 || b.Cuts[0].Selected != *head || b.Cuts[1].Selected != *head {
		t.Fatalf("barrier cuts %+v, want the head %+v", b.Cuts, head)
	}
	covered := map[record.OriginStream]uint64{}
	for _, s := range b.Sources {
		covered[s.Stream] = s.Through
	}
	for _, v := range []record.UUID{volume, second} {
		if covered[x.journal(o.Node, v)] == 0 {
			t.Fatalf("the barrier does not cover %v's stream of %v: %+v", o.Node, v, covered)
		}
	}
}

// While a run has the closure nothing else is granted, and whoever came first goes on.
func TestARunHoldsTheClosure(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.rename(launchO1, 1)
	x.write(launchO1, 1)
	lost := 0
	x.intercept = func(m origintxn.Message) bool { // M's word on the decision never comes
		if m.Kind == origintxn.MsgResultAccept && m.Grant.Kind == record.TxnDecisionKind {
			lost++
			return true
		}
		return false
	}
	for range 5 {
		if e, err := x.advance(); err != nil || e.Kind == sequencer.Granted {
			t.Fatalf("step %+v %v while the run holds the closure", e, err)
		}
	}
	h, ok := x.machine.Holder()
	if lost != 1 || !ok || h.Launch != launchO1 || x.machine.Quiescent() || x.machine.Between() || !x.machine.InUse(x.chain()[3].operation) {
		t.Fatalf("lost %d, holder %+v %v, quiescent %v, between %v", lost, h, ok, x.machine.Quiescent(), x.machine.Between())
	}
	requireKinds(t, x.chain(), setupKinds, renameKinds[:7])
}

// A queued run ends quiescence but not Between, and once a phase grant went out an
// export names the head of the order and not the visible cut.
func TestReadersOfTheMachineKnowRuns(t *testing.T) {
	x := newMixed(t)
	x.write(launchO1, 1)
	x.settle()
	if _, err := x.machine.ExportTransfer(t.Context()); errors.Is(err, fsapi.Busy) {
		t.Fatalf("export of an idle machine: %v", err)
	}
	x.setup(launchO1)
	if x.machine.Quiescent() || !x.machine.Between() {
		t.Fatalf("queued run: quiescent %v, between %v", x.machine.Quiescent(), x.machine.Between())
	}
	if _, err := x.machine.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("export with a queued run: %v", err)
	}
	x.settle()
	if !x.machine.Quiescent() || !x.machine.Between() || !x.machine.Spent() {
		t.Fatal("the machine does not rest after the run")
	}
	transfer, err := x.machine.ExportTransfer(t.Context())
	if last := x.chain()[len(x.chain())-1]; err != nil || transfer.Runs == nil || last.kind == record.NormalGrantKind || transfer.Cut != *last.selected {
		t.Fatalf("export after a run: %+v %v", transfer, err)
	}

	y := newMixed(t)
	y.setup(launchO1)
	if err := y.machine.SeedReplacedA([]record.NormalAuthority{replacedBy(y.authority)}, nil); !errors.Is(err, fsapi.Stale) || y.machine.Spent() {
		t.Fatalf("seed behind a queued run: %v", err)
	}
	y.settle()
	if !y.machine.Spent() {
		t.Fatal("a machine whose only slots were a run's could have a successor under its authority")
	}
}

func replacedBy(a record.NormalAuthority) record.NormalAuthority {
	a.Sequencer, a.OwnerPartner = record.Launch{Node: launchB.Node, Incarnation: uid(41)}, launchA
	return a
}

// The review's F4: works that need their order are one run. However the budget turns
// between volumes and origins, nothing comes between them or changes their places.
func TestARunKeepsTheOrderOfItsWorks(t *testing.T) {
	x := newMixed(t)
	for op := byte(1); op <= 3; op++ {
		x.write(launchO1, op)
		x.write(launchO2, op+3)
	}
	x.setup(launchO1)
	x.settle()
	chain := x.chain()
	i := slices.IndexFunc(chain, func(p placed) bool { return p.kind != record.NormalGrantKind })
	requireKinds(t, chain[i:i+3], setupKinds)
	if len(chain) != 9 {
		t.Fatalf("%d slots, want 9", len(chain))
	}
}

// The first run of a successor is before everything, also while it waits for room.
func TestTheFirstRunGoesFirst(t *testing.T) {
	x := newMixed(t)
	request := origintxn.RunRequest{Origin: launchA, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true}
	x.ledgers[second].room = 0
	if _, err := x.machine.SubmitRun(request); err != nil {
		t.Fatal(err)
	}
	x.write(launchO1, 1)
	for range 3 {
		if e := x.step(sequencer.Waiting); e.Operation != uid(90) {
			t.Fatalf("waiting on %+v", e)
		}
	}
	x.ledgers[second].room = 1 << 30
	x.step(sequencer.RunStarted)

	y := newMixed(t)
	y.write(launchO1, 1)
	if _, err := y.machine.SubmitRun(request); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("first run behind a queued write: %v", err)
	}
}

// Without room, or with a domain that still has dirty data, a run is refused before
// its first grant: nothing is claimed, nothing stays kept, others go on, and the same
// request can come again.
func TestARefusedRunClaimsNothing(t *testing.T) {
	for name, deny := range map[string]func(*mixed) func(){
		"a stream of A": func(x *mixed) func() {
			x.ledgers[second].room = 1 << 20
			return func() { x.ledgers[second].room = 1 << 30 }
		},
		"the gate": func(x *mixed) func() { x.gate.refuse = fsapi.Busy; return func() { x.gate.refuse = nil } },
		"taken back": func(x *mixed) func() {
			if err := x.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil {
				t.Fatal(err)
			}
			return func() {}
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newMixed(t)
			x.setup(launchO1)
			x.settle()
			before := x.chain()
			x.rename(launchO1, 1)
			allow := deny(x)
			x.write(launchO2, 1)
			x.settle()
			requireKinds(t, x.chain(), kindsOf(before), write)
			if len(x.replies) != 1 || x.replies[0].State != origintxn.Unknown || x.gate.entered != 0 || x.ledgers[volume].kept+x.ledgers[second].kept != 0 {
				t.Fatalf("replies %+v, gate %d, kept %d and %d", x.replies, x.gate.entered, x.ledgers[volume].kept, x.ledgers[second].kept)
			}
			allow()
			x.rename(launchO1, 1)
			x.settle()
			requireKinds(t, x.chain(), kindsOf(before), write, renameKinds)
		})
	}
}

// The gate is asked on the turn and before the first grant, with the whole need.
func TestARunWaitsForItsGate(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.gate.wait, x.gate.asked = true, nil
	x.rename(launchO1, 1)
	for range 3 {
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
	}
	requireKinds(t, x.chain(), setupKinds)
	if len(x.gate.asked) != 3 || !x.gate.asked[0].Transaction || x.gate.asked[0].Slots < len(renameKinds) || x.gate.asked[0].Origin != launchO1 {
		t.Fatalf("the gate was asked %+v", x.gate.asked)
	}
	x.gate.wait = false
	x.settle()
	requireKinds(t, x.chain(), setupKinds, renameKinds)
}

// appends counts the frames that A writes for one rename of o, over both streams.
func appends(t *testing.T, o record.Launch) int {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	before := len(x.ledgers[volume].refs) + len(x.ledgers[second].refs)
	x.rename(o, 1)
	x.settle()
	return len(x.ledgers[volume].refs) + len(x.ledgers[second].refs) - before
}

// failAt gives the n-th append of a rename the error, in whichever stream it is.
func failAt(t *testing.T, o record.Launch, n int, failure error) *mixed {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	count := 0
	next := func() error {
		if count++; count == n+1 {
			return failure
		}
		return nil
	}
	x.ledgers[volume].next, x.ledgers[second].next = next, next
	x.rename(o, 1)
	x.write(launchO2, 1)
	return x
}

// An append with an uncertain outcome, at every frame of a rename and in both streams,
// ends the order for both paths: no later frame, the reservation stays held.
func TestAnUncertainAppendOfARunPoisonsBothPaths(t *testing.T) {
	for name, o := range map[string]record.Launch{"remote": launchO1, "owner": launchA} {
		total := appends(t, o)
		if total != 5*len(renameKinds) {
			t.Fatalf("%s: a rename writes %d frames of A, want %d", name, total, 5*len(renameKinds))
		}
		for n := range total {
			t.Run(fmt.Sprintf("%s frame %d", name, n), func(t *testing.T) {
				x := failAt(t, o, n, fsapi.IO)
				var stop error
				for i := 0; i < 10 && stop == nil; i++ {
					_, stop = x.advance()
				}
				written := len(x.ledgers[volume].refs) + len(x.ledgers[second].refs)
				if !errors.Is(stop, sequencer.ErrPoisoned) || x.seq.Err() == nil || x.machine.Quiescent() || x.machine.Between() || !x.machine.Spent() {
					t.Fatalf("machine %v, engine %v", stop, x.seq.Err())
				}
				x.rename(launchO2, 2)
				_, _ = x.advance()
				if now := len(x.ledgers[volume].refs) + len(x.ledgers[second].refs); now != written || x.net.count("grant") != 0 {
					t.Fatalf("%d frames after the failure, %d ordinary grants", now-written, x.net.count("grant"))
				}
			})
		}
	}
}

// The ordinary path poisons the engine's as well.
func TestAnUncertainOrdinaryAppendStopsTheEngine(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.ledger.fail = true
	x.write(launchO2, 1)
	if _, err := x.advance(); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("step: %v", err)
	}
	x.ledger.fail = false
	x.rename(launchO1, 1)
	_, _ = x.advance()
	requireKinds(t, x.chain(), setupKinds)
	if len(x.replies) != 1 || x.replies[0].State != origintxn.Unknown {
		t.Fatalf("replies %+v", x.replies)
	}
}

// No room is no uncertain outcome. The reservation should make it impossible; if a
// stream refuses A's own grant or certificate all the same, the run goes on later.
func TestAFullStreamDoesNotPoisonARun(t *testing.T) {
	for n := range appends(t, launchO1) {
		x := failAt(t, launchO1, n, segment.ErrNoRoom)
		if _, err := x.advance(); err != nil {
			t.Fatalf("frame %d: %v", n, err)
		}
		if len(x.failed) > 0 { // a frame that answers a message: its sender repeats it
			x.queue, x.failed, x.refused = x.refused, nil, nil
		}
		x.settle()
		requireKinds(t, x.chain(), setupKinds, renameKinds, write)
	}
}

// A message that a peer may not send is refused and changes nothing.
func TestARefusedPeerMessageDoesNotPoison(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.rename(launchO1, 1)
	refused := 0
	x.intercept = func(m origintxn.Message) bool {
		if m.Kind == origintxn.MsgChoiceAccept || m.Kind == origintxn.MsgResultAccept {
			bad := m
			bad.Frames = m.Frames[:1]
			if x.seq.Handle(bad) != nil {
				refused++
			}
			bad = m
			bad.From = launchO2
			if x.seq.Handle(bad) != nil {
				refused++
			}
		}
		return false
	}
	x.settle()
	if refused != 4*len(renameKinds) {
		t.Fatalf("%d messages refused, want %d", refused, 4*len(renameKinds))
	}
	requireKinds(t, x.chain(), setupKinds, renameKinds)
}

// A declined phase is issued again with the next serial, at every phase. The view
// barrier then states the generation of the slot that it really has.
func TestADeclinedPhaseTakesTheNextSerial(t *testing.T) {
	for n := range renameKinds {
		x := newMixed(t)
		x.setup(launchO1)
		x.settle()
		count := 0
		x.intercept = func(m origintxn.Message) bool {
			if m.Kind == origintxn.MsgGrant && !m.Memory {
				if count == n {
					x.org[launchO1].Decline = 1
				}
				count++
			}
			return false
		}
		x.rename(launchO1, 1)
		x.settle()
		x.write(launchO2, 1)
		x.settle()
		chain := x.chain()
		requireKinds(t, chain, setupKinds, renameKinds[:n+1], renameKinds[n:], write)
		for _, p := range chain {
			if p.kind == record.TxnViewBarrierKind && p.generation != mixedBase+p.slot.Serial {
				t.Fatalf("declined phase %d: generation %d at serial %d", n, p.generation, p.slot.Serial)
			}
		}
		if last := chain[len(chain)-3].slot.Serial; x.plans.published[0] > mixedBase+last || x.plans.published[0] <= mixedBase {
			t.Fatalf("published generation %v", x.plans.published)
		}
	}
}

// The turn itself refuses what the engine must never do.
func TestATurnRefusesFramesOutOfOrder(t *testing.T) {
	x := newMixed(t)
	m := x.machine
	submit := func(op byte, slots int) origintxn.Turn {
		turn, err := m.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(op)}, Slots: slots})
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	first, waiting := submit(90, 1), submit(91, 1)
	never := func(uint64) ([]byte, record.NormalRef, error) {
		t.Fatal("a refused frame was encoded")
		return nil, record.NormalRef{}, nil
	}
	slot, _ := first.Next()
	if err := first.Grant(slot, volume, never); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("grant before the turn: %v", err)
	}
	x.step(sequencer.RunStarted)
	if waiting.State() != origintxn.TurnQueued || first.State() != origintxn.TurnHeld {
		t.Fatal("two runs hold the closure")
	}
	if err := waiting.Grant(slot, volume, never); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("grant of the other run: %v", err)
	}
	wrong := slot
	wrong.Serial++
	if err := first.Grant(wrong, volume, never); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("grant that skips a serial: %v", err)
	}
	if err := first.Select(slot, volume, never); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("certificate without a grant: %v", err)
	}
	if err := first.End(&record.SelectedRef{Slot: slot}, nil); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("end with a slot that was never given: %v", err)
	}
	if _, err := m.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}}); !errors.Is(err, fsapi.Exists) {
		t.Fatalf("the same operation twice: %v", err)
	}
	if m.Spent() {
		t.Fatal("a run without a grant spent the machine")
	}
	if err := first.End(nil, nil); err != nil {
		t.Fatal(err)
	}
	x.step(sequencer.RunStarted)
	waiting.Fail(errors.New("an error of the engine itself"))
	if _, err := m.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) || m.Quiescent() || waiting.End(nil, nil) == nil {
		t.Fatalf("step after the engine failed: %v", err)
	}
}

// Runs are off: a Machine as every caller builds it refuses them, and they cannot be
// allowed once it gave out a slot.
func TestRunsAreDisabled(t *testing.T) {
	f := newFixture(t)
	request := origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1}
	if _, err := f.machine.SubmitRun(request); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("run: %v", err)
	}
	if err := f.machine.PlaceFrame(volume, nil); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("phase frame: %v", err)
	}
	if err := f.machine.AllowRuns(t, nil, 0); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("runs over a ledger that keeps no room: %v", err)
	}
	f.submit(launchO1, 1, truncate(1))
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	if err := f.machine.AllowRuns(t, nil, 0); !errors.Is(err, fsapi.Stale) || !f.machine.Spent() {
		t.Fatalf("runs after a slot: %v", err)
	}
}

// One program file turns runs on, for all_origin_transactions, and only the service hands an order to the engine, which its
// caller must give it. Alone, the order without a Machine, is the simulator's and the tests'.
func TestNoProductionPathAllowsRuns(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	uses := regexp.MustCompile(`\.allowRuns\(|\bOrder:\s|(cfg|[cC]onfig)\.Order\s*=[^=]|NewPlacedStreams\(|\.SubmitRun\(|\bOneOrder:\s|NewOneOrder\(|\.PartnerSays\(|\bPartners\b|\.phases\.Share\(|\bOrderKnown\{|NewAlone\(|\bNewWithRuns\(|\.HeldBy\(|\brunsConfig\{|\.OneOrder\s*=[^=]|\bNewRunGate\(|\bKeptPartners\b|\bJournalCertificates\b|ertificates\.Stop\(`)
	files := 0
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files++
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(source), "\n") {
			if uses.MatchString(line) && !strings.HasPrefix(line, "func ") && !strings.HasPrefix(strings.TrimSpace(line), "//") {
				found = append(found, filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))+": "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil || files < 100 {
		t.Fatalf("%d files read: %v", files, err)
	}
	want := []string{
		// An order to the operator in a rollback (or3), which is another thing.
		"internal/daemoncli/rollback_run.go: return rollback.Answer{Order: sha256.Sum256(raw), Step: o.Step, Node: o.Node, By: o.Transition, What: h}, nil",
		// The service passes on what its caller must give it.
		"internal/fsservice/transaction_service.go: streams := origintxn.NewPlacedStreams(c.Authority.Sequencer, c.Journals, c.Place)",
		"internal/fsservice/transaction_service.go: seq, err := chain(origintxn.Config{Authority: c.Authority, Streams: streams, Journals: c.Journals, Baseline: c.Baseline, Planner: planner, Domains: domains, Order: c.Order, Gate: c.Room})",
		"internal/journal/record/normal_order_control.go: return OrderKnown{}", // what B's word looks like
		// The daemon's roles (slices 4d-4 and 4d-4b). They reach all this only through
		// RoleConfig.runs, and one line here makes a runsConfig: that of the key.
		"internal/normalnode/closure.go: m.OneOrder = c.runs.order",
		"internal/normalnode/node.go: cfg.Order = n.repl.order.end.Load",
		"internal/normalnode/roles.go: partners KeptPartners",
		"internal/normalnode/run_journal.go: type JournalCertificates struct {",
		"internal/normalnode/run_key.go: roles.runs = &runsConfig{now: time.Now, ownWrites: true, othersWrites: true, partnerPin: o.PartnerPin, takeovers: took,",
		"internal/normalnode/run_partners.go: type KeptPartners struct {",
		"internal/normalnode/run_partners.go: made origintxn.Partners",
		"internal/normalnode/run_roles.go: stop, unpin := s.order.certificates.Stop(func(record.UUID) record.OriginStream { return stream }) // one volume (build)",
		"internal/normalnode/run_roles.go: c.machine, err = sequencer.NewWithRuns(context.Background(), m, sequencer.RunInputs{Stop: stop, Now: s.cfg.runs.now, Base: begins.base,",
		"internal/normalnode/run_roles.go: Certificates: JournalCertificates{Journal: func(of record.OriginStream) *segment.OriginSource {",
		"internal/normalnode/run_roles.go: gate, err := NewRunGate(RunGateConfig{View: c.view, Machine: machine, Domains: s.cfg.runs.gates(), FirstWait: r.firstWait, Limits: s.cfg.Limits})",
		"internal/normalnode/run_roles.go: if r.order, err = memory.NewOneOrder(s.local, a, m.Baseline, machine.Last); err != nil {",
		"internal/normalnode/run_roles.go: held := machine.HeldBy(lock.context)",
		"internal/normalnode/run_roles.go: Order: held, Room: gate, Place: held.PlaceFrame, Lock: lock, Stuck: machine.Stuck, Stopped: lock.stopped}, begins)",
		"internal/normalnode/serving_runs.go: kept *KeptPartners",                                          // the ledger of a takeover asks what they hold
		"internal/origintxn/alone.go: order, err := memory.NewOneOrder(self, o.authority, baseline, head)", // of Alone.Share
		"internal/origintxn/order.go: turn, err := s.cfg.Order.SubmitRun(r.request)",
		"internal/origintxn/partner.go: type Partners struct {", // only KeptPartners has one, so nobody calls its New, where the rest is
		"internal/origintxn/partner.go: p := &Partner{known: OrderKnown{Authority: hash, Launch: cfg.Self}}",
		"internal/origintxn/partner.go: if p.order, err = memory.NewOneOrder(cfg.Self, cfg.Authority, cfg.Baseline, nil); err != nil {",
		"internal/origintxn/partner.go: cfg.OneOrder = p.order",
		"internal/origintxn/partner.go: if err := p.phases.Share(p.order, cfg.Baseline); err != nil {",
		"internal/recovery/rollback/olddir/change.go: return rollback.Answer{Order: sha(raw), Step: o.Step, Node: o.Node, By: by, What: what}, err", // as the first
		"internal/recovery/rollback/run.go: waits = append(waits, Wait{Step: o.Step, Node: o.Node, Order: filepath.Join(r.dir.path, orderPrefix+orderOf(o)), Statement: o.Statement})",
		// The wire of slice 4d-2.
		"internal/replication/orderwire/orderwire.go: return s.Control(ctx, record.OrderKnown{Order: k.Order, Last: k.Last, Lost: k.Lost})",
		"internal/replication/orderwire/orderwire.go: if err := e.c.Machine.PartnerSays(origintxn.OrderKnown{Authority: e.hash, Launch: from, Order: p.Order, Last: p.Last, Lost: p.Lost}); err != nil || !fresh {",
		"internal/replication/sequencer/joined.go: if err := m.allowRuns(ctx, in); err != nil {", // of NewWithRuns
		"internal/replication/simtest/txn.go: order, err := origintxn.NewAlone(w.Closure, 0)",
		"internal/replication/simtest/txn.go: streams[n] = origintxn.NewPlacedStreams(w.launches[n], w.journal, order.Place)",
		"internal/replication/simtest/txn.go: Baseline: baseline, Planner: w.store, Domains: config, Bug: bug, Order: order, Gate: order})"}
	if !slices.Equal(found, want) {
		t.Fatalf("uses %q, want %q", found, want)
	}
}

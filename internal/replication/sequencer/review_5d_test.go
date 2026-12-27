package sequencer_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The attacks of the independent review of r15 slice 5d, the handoff after a run.

// reviewExport compares one export with what A's own streams say: it is taken only over a
// chain in which every grant has its certificate, at the last of them, and never with a
// generation below one that somebody was told.
func reviewExport(x *mixed, resting bool, unheard record.UUID) {
	x.t.Helper()
	got, err := x.machine.ExportTransfer(x.t.Context())
	again, errAgain := x.machine.ExportTransfer(x.t.Context())
	if !reflect.DeepEqual(got, again) || fmt.Sprint(err) != fmt.Sprint(errAgain) {
		x.t.Fatalf("two exports in a row differ: %+v %v, %+v %v", got, err, again, errAgain)
	}
	if !resting {
		if !errors.Is(err, fsapi.Busy) {
			x.t.Fatalf("export of a machine that does not rest: %+v %v", got, err)
		}
		return
	}
	chain := x.chain()
	last := chain[len(chain)-1]
	if err != nil || got.Runs == nil || last.selected == nil || got.Cut != *last.selected || got.IssuedThrough != uint64(len(chain)) || len(got.Claims) != 0 {
		x.t.Fatalf("export %+v %v over a chain that ends at %+v", got, err, last)
	}
	if unheard.Valid() != (len(got.Results) == 1) || unheard.Valid() && (got.Results[0].Operation != unheard || got.Results[0].Selected != got.Cut) {
		x.t.Fatalf("results %+v, nobody heard %v", got.Results, unheard)
	}
	shown := slices.Clone(x.plans.published)
	for _, p := range x.net.sent {
		if p.kind == "published" {
			shown = append(shown, p.pub.Generation)
		}
	}
	for _, g := range shown {
		if g > got.Runs.Generation {
			x.t.Fatalf("generation %d was shown, and the export says %d", g, got.Runs.Generation)
		}
	}
	if got.Runs.Generation != x.machine.Base()+uint64(len(chain)) {
		x.t.Fatalf("generation %d at base %d with %d slots", got.Runs.Generation, x.machine.Base(), len(chain))
	}
}

// Random histories of writes of every origin, A among them, that commit or decline, of
// transactions, barriers and lost PUBLISHED, with an export at each point between two steps.
func TestReview5dExportAtEveryPoint(t *testing.T) {
	for seed := range uint64(5) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 5)) //nolint:gosec // a seeded history
			x := newMixed(t)
			x.setup(launchO1)
			reviewExport(x, false, record.UUID{})
			x.settle()
			reviewExport(x, true, record.UUID{})
			for i := range 14 {
				from := []record.Launch{launchO1, launchO2, launchA}[r.IntN(3)]
				if r.IntN(3) == 0 {
					x.rename(from, uint64(i+1))
					for {
						reviewExport(x, false, record.UUID{})
						if e, err := x.advance(); err != nil {
							t.Fatal(err)
						} else if e.Kind == sequencer.Idle {
							break
						}
						if x.machine.Quiescent() {
							break
						}
					}
					x.settle()
					reviewExport(x, true, record.UUID{})
					continue
				}
				op := byte(i + 1)
				x.write(from, op)
				reviewExport(x, false, record.UUID{})
				x.step(sequencer.Granted)
				reviewExport(x, false, record.UUID{})
				o := x.origin(from)
				o.stage()
				reviewExport(x, false, record.UUID{}) // the choice may be durable from here on
				if err := x.machine.Choose(t.Context(), o.choose(r.IntN(3) != 0)); err != nil {
					t.Fatal(err)
				}
				reviewExport(x, false, record.UUID{})
				p := o.protect()
				x.net.fail = true
				if err := x.machine.Protect(t.Context(), p); err == nil {
					t.Fatal("PUBLISHED went out")
				}
				x.net.fail = false
				reviewExport(x, true, uid(100+op))
				if err := x.machine.Protect(t.Context(), p); err != nil {
					t.Fatal(err)
				}
				reviewExport(x, true, record.UUID{})
			}
		})
	}
}

// B is lost: after a run that ended the export stands, and with a run that needs B open
// it never comes.
func TestReview5dExportWithALostB(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	lose := func() {
		t.Helper()
		got, err := x.machine.ExportTransfer(t.Context())
		if err != nil {
			got.Authority = x.chain()[0].slot.Authority
		}
		if err := x.machine.PartnerSays(origintxn.OrderKnown{Authority: x.chain()[0].slot.Authority, Launch: launchB, Order: uid(99), Lost: true}); err != nil {
			t.Fatal(err)
		}
	}
	lose()
	reviewExport(x, true, record.UUID{})

	x = newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.rename(launchA, 1)
	x.intercept = func(m origintxn.Message) bool { return m.Kind == origintxn.MsgChoiceAccept }
	if _, err := x.advance(); err != nil {
		t.Fatal(err)
	}
	lose()
	if x.machine.Stuck() == nil {
		t.Fatal("the run is not stuck")
	}
	for range 3 {
		reviewExport(x, false, record.UUID{})
		_, _ = x.advance()
	}
}

// Near the end of the numbers there is no generation above the cut.
func TestReview5dExportWithoutARoomForGenerations(t *testing.T) {
	for base, want := range map[uint64]error{math.MaxUint64 - 3: nil, math.MaxUint64 - 2: fsapi.Unsupported} {
		x := newMixedWith(t, func(m *sequencer.Machine, ledgers map[record.UUID]sequencer.Ledger) error {
			return m.AllowRuns(t, ledgers, base)
		})
		x.share()
		x.setup(launchO1) // three slots
		x.settle()
		got, err := x.machine.ExportTransfer(t.Context())
		if !errors.Is(err, want) || want == nil && (err != nil || got.Runs.Generation != math.MaxUint64) {
			t.Errorf("base %d: %+v %v", base, got.Runs, err)
		}
	}
}

// The transfer of a Machine that gave out no run has the bytes it always had.
func TestReview5dAnOrdinaryTransferSaysNothingNew(t *testing.T) {
	for _, phase := range []string{"granted", "selected", "finished"} {
		raw, err := json.Marshal(newHandoff(t, phase).export(t))
		if err != nil || strings.Contains(string(raw), "Runs") {
			t.Fatalf("%s: %s %v", phase, raw, err)
		}
	}
}

// decline lets o decline one write, with its frames in the journals, and leaves the slot
// published at A. PUBLISHED does not go out if unheard is set.
func (w *crashWorld) reviewDecline(o *crashNode) record.UUID {
	w.t.Helper()
	claim := w.write(o)
	if e, err := w.machine.Step(w.t.Context()); err != nil || e.Kind != sequencer.Granted {
		w.t.Fatalf("%+v %v", e, err)
	}
	sent := w.f.net.sent[len(w.f.net.sent)-1]
	a := w.node(w.authority.Sequencer)
	ref, g := decodeGrant(w.t, sent.frame)
	put := func(n *crashNode, payload any) (out record.NormalRef, raw []byte) {
		if err := n.place(volume, func(at uint64) ([]byte, record.NormalRef, error) {
			out, raw = w.f.encode(w.journal(n.launch.Node, volume), n.launch, at, g.Operation, payload)
			return raw, out, nil
		}); err != nil {
			w.t.Fatal(err)
		}
		return out, raw
	}
	accept := func(phase uint8, target record.NormalRef) record.NormalRef {
		out, _ := put(a, record.MemoryAcceptance{Grant: ref, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: phase, Target: target, Dependencies: []record.NormalRef{target}, DurableThrough: target.Sequence})
		return out
	}
	covers := func(last record.NormalRef) []record.SourceCoverage {
		return []record.SourceCoverage{{Stream: last.Stream, Holder: o.launch, Through: last.Sequence, Last: last}}
	}
	fragment, _ := put(o, record.OriginFragment{GrantBytes: sent.frame})
	choice, _ := put(o, record.OriginChoice{Grant: ref, Slot: g.Slot, Choice: 2, Fragment: []record.NormalRef{fragment}})
	if err := w.machine.Choose(w.t.Context(), sequencer.Choice{Grant: ref, Choice: choice, Acceptance: accept(2, choice), Sources: covers(choice)}); err != nil {
		w.t.Fatal(err)
	}
	cut, err := record.NormalReference(w.f.net.last(w.t, "selected").frame)
	if err != nil {
		w.t.Fatal(err)
	}
	result, raw := put(o, record.NormalResult{Grant: ref, Selected: record.SelectedRef{Slot: g.Slot, Certificate: cut}, Value: g.NoEffectResult})
	w.f.net.fail = w.unheard
	err = w.machine.Protect(w.t.Context(), sequencer.Protected{Result: raw, ResultAccept: accept(3, result), Sources: covers(result)})
	if w.f.net.fail = false; (err != nil) != w.unheard {
		w.t.Fatal(err)
	}
	return claim
}

// reviewWorld is a closure whose A ran the setup and one transaction.
func reviewWorld(t *testing.T) *crashWorld {
	t.Helper()
	w := newCrashWorld(t, simulated(t, 11, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	w.rename(w.nodes[inO1], 1)
	w.write(w.nodes[inO2])
	w.settle()
	return w
}

func (w *crashWorld) reviewHandover() *handover {
	w.t.Helper()
	h := &handover{w: w, frames: w.f.frames}
	var err error
	if h.transfer, err = w.machine.ExportTransfer(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	return h
}

// A session with a floor, one that is CLOSED, a rejected transaction and a write that was
// declined and whose answer nobody heard go to A' as they were.
func TestReview5dClosedSessionsFloorsAndDeclinesGoOver(t *testing.T) {
	w := reviewWorld(t)
	o := w.nodes[inO1]
	w.plans.reject = fsapi.TransactionCode(1)
	w.rename(o, 2)
	w.settle()
	w.plans.reject = 0
	rejected := w.told[2]
	w.rename(w.nodes[inO2], 3)
	w.settle()
	if err := w.seq.RetireSession(o.launch, w.op(o), w.session, 1); err != nil {
		t.Fatal(err)
	}
	w.settle()
	other := w.session
	other.Nonce = uid(62)
	if err := w.seq.OpenSession(o.launch, w.op(o), other, record.Credentials{UID: 1000, GID: 1000}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if err := w.seq.CloseSession(o.launch, w.op(o), other); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.unheard = true
	declined := w.reviewDecline(w.nodes[inO2])
	w.unheard = false
	h := w.reviewHandover()
	w.crash(w.nodes[inA])
	h.take(func(m *sequencer.Machine) error {
		h.fetch()
		return m.ImportTransfer(h.in)
	})
	c, ok := w.machine.ImportedCheckpoint()
	if !ok || len(c.Mixed.Sessions) != 2 || len(c.Mixed.Answers) != len(w.told) {
		t.Fatalf("imported %v: %+v, told %+v", ok, c.Mixed, w.told)
	}
	floors, closed := 0, 0
	for _, s := range c.Mixed.Sessions {
		floors += len(s.Floors)
		if s.Closed != nil {
			closed++
		}
	}
	if floors != 1 || closed != 1 {
		t.Fatalf("%d floors and %d closed sessions: %+v", floors, closed, c.Mixed.Sessions)
	}
	if !slices.ContainsFunc(c.Mixed.Identities, func(i record.MixedIdentity) bool { return i.Operation == declined }) {
		t.Fatal("the declined write has no identity")
	}
	if r, ok := w.machine.TransferredResult(declined); !ok || r.Selected != h.transfer.Cut {
		t.Fatalf("the declined write: %+v %v", r, ok)
	}
	// Every frame of the origins behind the cut is covered, so that a barrier at A' names it.
	for _, source := range c.Manifest.Sources {
		if o := source.Stream.Origin; o != w.nodes[inO1].launch.Node && o != w.nodes[inO2].launch.Node {
			continue
		}
		if !slices.ContainsFunc(h.transfer.Holders, func(x record.SourceCoverage) bool {
			return x.Stream == source.Stream && x.Through == source.Through && x.Last == *source.Last
		}) {
			t.Errorf("no holder for %v through %d", source.Stream, source.Through)
		}
	}
	w.settle()
	if w.seq.SessionOpen(other) || !w.seq.SessionOpen(w.session) {
		t.Fatal("the sessions at A' are not those of A")
	}
	w.rename(w.nodes[inO2], 2)
	w.rename(w.nodes[inO2], 3)
	w.settle()
	if !reflect.DeepEqual(w.told[2], rejected) || w.told[3].State != origintxn.Committed {
		t.Fatalf("told %+v", w.told)
	}
}

// Old A exports and still answers one more write, or gives out one more grant. Whoever
// forges the old checkpoint to the history and serials that A' began from is refused by
// the proof alone. Without that the answered write would be gone.
func TestReview5dASlotBehindTheExportIsNotLost(t *testing.T) {
	for _, answered := range []bool{true, false} {
		t.Run(fmt.Sprint(answered), func(t *testing.T) {
			w := reviewWorld(t)
			h := w.reviewHandover()
			old := w.authority
			view := h.view(old)
			lost := w.write(w.nodes[inO2])
			if answered {
				w.settle()
			} else if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
				t.Fatalf("%+v %v", e, err)
			}
			w.crash(w.nodes[inA])
			w.fresh = func(m *sequencer.Machine, evidence origintxn.RecoverInput, r *origintxn.Recovered) error {
				c, err := h.capture(view, r)
				if err != nil {
					t.Fatal(err)
				}
				c.Mixed.Identities = slices.DeleteFunc(slices.Clone(c.Mixed.Identities), func(i record.MixedIdentity) bool { return i.Operation == lost })
				projection, err := record.MixedClosureCheckpointDigest(c)
				if err != nil {
					t.Fatal(err)
				}
				in := sequencer.TransferInput{Transfer: h.transfer, Predecessor: old, Projection: projection, Image: c.Manifest, Mixed: &c.Mixed,
					VerifyImage: func(record.ClosureCheckpoint) error { return nil },
					VerifyMixed: func(c record.MixedClosureCheckpoint) error {
						evidence.Checkpoint = &c
						_, err := origintxn.Recover(evidence)
						return err
					}}
				err = m.ImportTransfer(in)
				if err == nil || !strings.Contains(err.Error(), "mixed checkpoint of the transfer") {
					t.Fatalf("a slot was given out behind the export: %v", err)
				}
				t.Log(err)
				return nil
			}
			if err := w.takeover(inC, inB); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The second handoff in a row, as part 10 says: exported, and refused before A” has it.
func TestReview5dASecondHandoffIsRefused(t *testing.T) {
	h := newHandover(t, false)
	h.take(func(m *sequencer.Machine) error {
		h.fetch()
		return m.ImportTransfer(h.in)
	})
	w := h.w
	w.settle()
	w.rename(w.nodes[inO1], 9)
	w.settle()
	next := w.reviewHandover()
	old := w.authority
	first := h.in
	w.crash(w.nodes[inC])
	w.fresh = func(m *sequencer.Machine, evidence origintxn.RecoverInput, r *origintxn.Recovered) error {
		_, err := next.capture(next.view(old), r)
		t.Logf("capture: %v", err)
		// A manifest of A' by hand: that of A under the other name.
		c := record.MixedClosureCheckpoint{Manifest: first.Image, Mixed: r.CheckpointFacts(next.transfer.Cut)}
		c.Manifest.Authority, c.Manifest.Cut, c.Manifest.IssuedThrough = next.transfer.Authority, next.transfer.Cut, next.transfer.IssuedThrough
		c.Mixed.Highest = []record.AuthoritySerial{{Authority: next.transfer.Authority, Serial: next.transfer.IssuedThrough}}
		projection, err := record.MixedClosureCheckpointDigest(c)
		if err != nil {
			t.Logf("no such manifest: %v", err)
			return nil
		}
		err = m.ImportTransfer(sequencer.TransferInput{Transfer: next.transfer, Predecessor: old, Projection: projection, Image: c.Manifest, Mixed: &c.Mixed,
			VerifyImage: func(record.ClosureCheckpoint) error { return nil },
			VerifyMixed: func(c record.MixedClosureCheckpoint) error {
				evidence.Checkpoint = &c
				_, err := origintxn.Recover(evidence)
				return err
			}})
		if err == nil || !strings.Contains(err.Error(), "mixed checkpoint of the transfer") {
			t.Fatalf("a second handoff: %v", err)
		}
		t.Log(err)
		return nil
	}
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
}

// What Imported and ImportedCheckpoint give is the caller's own copy, and another mark of
// the run is another transfer.
func TestReview5dTheImportedTransferIsItsOwn(t *testing.T) {
	h := newHandover(t, true)
	h.take(func(m *sequencer.Machine) error {
		h.fetch()
		runs := *h.in.Transfer.Runs
		in := h.in
		in.Transfer.Runs = &runs
		if err := m.ImportTransfer(in); err != nil {
			return err
		}
		runs.Generation = 1 // the caller's
		got, _ := m.Imported()
		if got.Runs.Generation != h.transfer.Runs.Generation {
			t.Fatal("the caller's transfer is the Machine's")
		}
		got.Runs.Generation = 2
		if got, _ = m.Imported(); got.Runs.Generation != h.transfer.Runs.Generation {
			t.Fatal("Imported gives the Machine's own mark")
		}
		if err := m.ImportTransfer(in); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("the same transfer with another generation: %v", err)
		}
		in.Transfer.Runs = nil
		if err := m.ImportTransfer(in); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("the same transfer without the run: %v", err)
		}
		c, _ := m.ImportedCheckpoint()
		c.Mixed.Sessions[0].Operation, c.Mixed.Answers = uid(1), nil
		if again, _ := m.ImportedCheckpoint(); len(again.Mixed.Answers) == 0 || again.Mixed.Sessions[0].Operation == uid(1) {
			t.Fatal("ImportedCheckpoint gives the Machine's own facts")
		}
		return nil
	})
}

// A checkpoint that already has a serial of A' itself, or one of a Machine whose first run
// is queued: neither is a beginning.
func TestReview5dTheSuccessorHasNoHistory(t *testing.T) {
	h := newHandover(t, true)
	stop := errors.New("enough")
	h.w.fresh = func(m *sequencer.Machine, evidence origintxn.RecoverInput, r *origintxn.Recovered) error {
		h.fetch()
		h.in = h.input(evidence, r)
		self, err := record.NormalAuthorityHash(evidence.Successor)
		if err != nil {
			t.Fatal(err)
		}
		in, mixed := h.in, *h.in.Mixed
		mixed.Highest = append(slices.Clone(mixed.Highest), record.AuthoritySerial{Authority: self, Serial: 1})
		slices.SortFunc(mixed.Highest, func(a, b record.AuthoritySerial) int { return slices.Compare(a.Authority[:], b.Authority[:]) })
		in.Mixed = &mixed
		if in.Projection, err = record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: in.Image, Mixed: mixed}); err != nil {
			t.Fatal(err)
		}
		if err := m.ImportTransfer(in); err == nil || !strings.Contains(err.Error(), "serial of the successor") {
			t.Fatalf("a serial of A' below its own beginning: %v", err)
		}
		if _, err := m.SubmitRun(origintxn.RunRequest{Origin: evidence.Successor.Sequencer, Volume: volume, Operations: []record.UUID{uid(95)}, Slots: 1, First: true}); err != nil {
			t.Fatal(err)
		}
		if err := m.ImportTransfer(h.in); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("import behind the first run: %v", err)
		}
		return stop
	}
	if err := h.w.takeover(inC, inB); !errors.Is(err, stop) {
		t.Fatal(err)
	}
}

// An ordinary image that lists open decisions is still refused, whatever its verifier says.
func TestReview5dAnOrdinaryImageHasNoDecisions(t *testing.T) {
	h := newHandoff(t, "finished")
	x := h.export(t)
	in := h.input(t, x)
	m, frames := h.successor(t)
	h.fetch(t, frames, x, nil)
	in.VerifyImage = func(record.ClosureCheckpoint) error { return nil }
	decision := x.Results[0].Grant
	decision.Kind = record.TxnDecisionKind
	in.Image.Decisions = []record.NormalRef{decision}
	var err error
	if in.Projection, err = record.ClosureCheckpointDigest(in.Image); err != nil {
		t.Fatal(err)
	}
	if err := m.ImportTransfer(in); err == nil || !strings.Contains(err.Error(), "open transactions") {
		t.Fatalf("import: %v", err)
	}
}

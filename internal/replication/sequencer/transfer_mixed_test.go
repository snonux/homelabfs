package sequencer_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Slice 5d of r15 (part 10 of the transactions, item 5): a handoff after a run is a
// mixed checkpoint that another launch takes.

// After a run the export is cut at the last slot of the one order. An ordinary slot that
// is finished there is a result; one that is still open is refused, and so is a run that
// holds the closure.
func TestExportAfterARunIsCutAtTheHead(t *testing.T) {
	x := newMixed(t)
	x.write(launchO1, 1)
	x.setup(launchO1)
	x.rename(launchO1, 1)
	x.settle()
	export := func() (sequencer.Transfer, error) { return x.machine.ExportTransfer(t.Context()) }
	got, err := export()
	last := x.chain()[len(x.chain())-1]
	if err != nil || got.Runs == nil || last.kind == record.NormalGrantKind || got.Cut != *last.selected ||
		got.IssuedThrough != last.slot.Serial || got.Runs.Generation != mixedBase+last.slot.Serial || len(got.Claims)+len(got.Results) != 0 {
		t.Fatalf("export behind a run: %+v %v, last slot %+v", got, err, last)
	}

	x.write(launchO2, 2)
	x.step(sequencer.Granted)
	o := x.origin(launchO2)
	o.stage()
	if _, err := export(); !errors.Is(err, fsapi.Busy) || !strings.Contains(err.Error(), "open slot") {
		t.Fatalf("export with a granted write behind a run: %v", err)
	}
	if err := x.machine.Choose(t.Context(), o.choose(true)); err != nil {
		t.Fatal(err)
	}
	if _, err := export(); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("export with a selected write behind a run: %v", err)
	}
	p := o.protect()
	x.net.fail = true
	if err := x.machine.Protect(t.Context(), p); err == nil {
		t.Fatal("PUBLISHED went out over a network that fails")
	}
	x.net.fail = false
	if got, err = export(); err != nil || len(got.Results) != 1 || got.Results[0].Selected != got.Cut || got.Cut != o.cut || got.Runs == nil {
		t.Fatalf("export with a result that nobody heard: %+v %v", got, err)
	}
}

func TestExportDuringARunIsBusy(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.rename(launchO1, 1)
	x.intercept = func(m origintxn.Message) bool { return m.Kind == origintxn.MsgResultAccept }
	for range 5 {
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.machine.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("export while a run holds the closure: %v", err)
	}
}

// A successor that gave out no run cannot say what the authorities before it left.
func TestExportWithoutARunBehindAnEarlierAuthority(t *testing.T) {
	x := newMixed(t) // its base is that of a successor
	x.write(launchO1, 1)
	x.settle()
	if _, err := x.machine.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "earlier authority") {
		t.Fatalf("export: %v", err)
	}
}

// handover is a closure whose A exported after a run, and what A' takes it with.
type handover struct {
	w        *crashWorld
	transfer sequencer.Transfer
	frames   sequencer.Frames // old A's
	in       sequencer.TransferInput
}

// newHandover runs ordinary writes and transactions and exports. The last slot is a write
// whose PUBLISHED nobody heard, or that of a transaction. The transactions come from the
// origins, and from A too only if own is set: see TestACaptureLacksTheWordOfB.
func newHandover(t *testing.T, lastIsWrite bool, own ...int) *handover {
	t.Helper()
	w := newCrashWorld(t, simulated(t, 7, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.write(w.nodes[inO2])
	w.settle()
	for i, o := range append([]int{inO1, inO2, inO1}, own...) {
		w.rename(w.nodes[o], uint64(i+1))
		w.write(w.nodes[inO1])
		w.settle()
	}
	if lastIsWrite {
		w.unheard = true
		w.write(w.nodes[inO2])
		w.settle()
		w.unheard = false
	} else {
		w.rename(w.nodes[inO1], 8)
		w.settle()
	}
	h := &handover{w: w, frames: w.f.frames}
	var err error
	if h.transfer, err = w.machine.ExportTransfer(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Old A's launch ends with its authority. The harness's writes do not pass its memory
	// role, so what that seals would lack them; A's journal has them.
	w.crash(w.nodes[inA])
	return h
}

// view is every journal of the exporting authority as its disk has it.
func (h *handover) view(a record.NormalAuthority) closure.View {
	t := h.w.t
	t.Helper()
	v := closure.View{Authority: a, Cut: h.transfer.Cut}
	for _, n := range h.w.nodes {
		all, err := n.frames()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range a.Volumes {
			s := closure.Stream{Stream: streamUnder(a, n.launch.Node, m.Volume), Anchor: 1}
			for _, raw := range all {
				if r, err := record.NormalReference(raw); err != nil {
					t.Fatal(err)
				} else if r.Stream == s.Stream {
					s.Frames = append(s.Frames, bytes.Clone(raw))
				}
			}
			v.Streams = append(v.Streams, s)
		}
	}
	return v
}

func (h *handover) capture(v closure.View, r *origintxn.Recovered) (record.MixedClosureCheckpoint, error) {
	return closure.CaptureMixed(v, closure.Meta{Checkpoint: uid(70),
		Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, r.CheckpointFacts(h.transfer.Cut))
}

// input captures the mixed checkpoint at the exported cut and binds both verifiers: the
// frames of the manifest, and the whole recovery with the checkpoint in its evidence.
func (h *handover) input(evidence origintxn.RecoverInput, r *origintxn.Recovered) sequencer.TransferInput {
	t := h.w.t
	t.Helper()
	old := evidence.Predecessors[len(evidence.Predecessors)-1]
	v := h.view(old)
	c, err := h.capture(v, r)
	if err != nil {
		t.Fatal(err)
	}
	projection, err := record.MixedClosureCheckpointDigest(c)
	if err != nil {
		t.Fatal(err)
	}
	return sequencer.TransferInput{Transfer: h.transfer, Predecessor: old, Projection: projection, Image: c.Manifest, Mixed: &c.Mixed,
		VerifyImage: func(m record.ClosureCheckpoint) error {
			frames, err := v.Frames()
			if err != nil {
				return err
			}
			return closure.VerifyFrames(m, frames, nil)
		},
		VerifyMixed: func(c record.MixedClosureCheckpoint) error {
			proof := evidence
			proof.Checkpoint = &c
			_, err := origintxn.Recover(proof)
			return err
		}}
}

// fetch gives A' the frames that the transfer names.
func (h *handover) fetch() {
	h.w.t.Helper()
	for _, r := range h.transfer.Results {
		for _, ref := range []record.NormalRef{r.Grant, r.Result} {
			raw, ok := h.frames.Frame(ref)
			if !ok {
				h.w.t.Fatalf("old A does not have %v", ref)
			}
			if err := h.w.f.frames.Retain(ref, raw); err != nil {
				h.w.t.Fatal(err)
			}
		}
	}
}

// take lets another launch be A' and gives do its fresh Machine and the input.
func (h *handover) take(do func(*sequencer.Machine) error) {
	h.w.t.Helper()
	h.w.fresh = func(m *sequencer.Machine, evidence origintxn.RecoverInput, r *origintxn.Recovered) error {
		h.in = h.input(evidence, r)
		return do(m)
	}
	if err := h.w.takeover(inC, inB); err != nil {
		h.w.t.Fatal(err)
	}
	h.w.fresh = nil
}

// Another launch takes a mixed chain with its sessions, answers and order, and goes on:
// what was answered is answered the same, and new transactions and writes follow.
func TestHandoffOfAMixedChain(t *testing.T) {
	for name, lastIsWrite := range map[string]bool{"a write is last": true, "a transaction is last": false} {
		t.Run(name, func(t *testing.T) {
			h := newHandover(t, lastIsWrite)
			w := h.w
			h.take(func(m *sequencer.Machine) error {
				h.fetch()
				if err := m.ImportTransfer(h.in); err != nil {
					return err
				}
				if err := m.ImportTransfer(h.in); err != nil {
					t.Fatalf("the same import again: %v", err)
				}
				other := h.in
				other.Projection[0] ^= 1
				if err := m.ImportTransfer(other); !errors.Is(err, fsapi.Stale) {
					t.Fatalf("another image for the same transfer: %v", err)
				}
				return nil
			})
			c, ok := w.machine.ImportedCheckpoint()
			if !ok || c.Mixed.Place != h.transfer.Cut || len(c.Mixed.Sessions) != 1 || len(c.Mixed.Answers) != len(w.told) || len(c.Mixed.Open) != 0 {
				t.Fatalf("imported %v: %d sessions, %d answers of %d, open %v", ok, len(c.Mixed.Sessions), len(c.Mixed.Answers), len(w.told), c.Mixed.Open)
			}
			if len(h.transfer.Results) == 1 != lastIsWrite {
				t.Fatalf("results %+v", h.transfer.Results)
			}
			for _, r := range h.transfer.Results {
				if got, ok := w.machine.TransferredResult(r.Operation); !ok || got != r {
					t.Fatalf("a retry does not find its result: %+v %v", got, ok)
				}
			}
			w.settle()
			w.rename(w.nodes[inO1], 1) // tell checks that the answer is the old one
			w.rename(w.nodes[inO2], 9)
			w.write(w.nodes[inO1])
			w.settle()
			if w.told[9].State != origintxn.Committed {
				t.Fatalf("a new transaction at A': %+v, engine %v, %s", w.told[9], w.seq.Err(), w.errs())
			}
			next, err := w.machine.ExportTransfer(t.Context())
			if err != nil || next.Runs == nil || next.Runs.Generation <= h.transfer.Runs.Generation {
				t.Fatalf("export of A' %+v after %+v: %v", next.Runs, h.transfer.Runs, err)
			}
		})
	}
}

// Every refusal leaves A' without a transfer, and the right input is taken after it.
func TestRefusedHandoffsOfAMixedChain(t *testing.T) {
	seal := func(in *sequencer.TransferInput) {
		in.Projection, _ = record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: in.Image, Mixed: *in.Mixed})
	}
	highest := func(in *sequencer.TransferInput, do func([]record.AuthoritySerial) []record.AuthoritySerial) {
		in.Mixed.Highest = do(slices.Clone(in.Mixed.Highest))
		seal(in)
	}
	cases := map[string]struct {
		want  string
		forge func(in *sequencer.TransferInput)
	}{
		"no mixed checkpoint": {"needs a mixed checkpoint", func(in *sequencer.TransferInput) {
			in.Mixed = nil
			in.Projection, _ = record.ClosureCheckpointDigest(in.Image)
		}},
		"no mark of the run":        {"without a run", func(in *sequencer.TransferInput) { in.Transfer.Runs = nil }},
		"neither":                   {"", func(in *sequencer.TransferInput) { in.Transfer.Runs, in.Mixed = nil, nil }},
		"no proof":                  {"no verifier", func(in *sequencer.TransferInput) { in.VerifyMixed = nil }},
		"no E6 verifier":            {"no E6 verifier", func(in *sequencer.TransferInput) { in.VerifyImage = nil }},
		"digest of the manifest":    {"projection", func(in *sequencer.TransferInput) { in.Projection, _ = record.ClosureCheckpointDigest(in.Image) }},
		"a build before 5c":         {"projection", func(in *sequencer.TransferInput) { in.Mixed.Version = 0 }},
		"facts of another place":    {"projection", func(in *sequencer.TransferInput) { in.Mixed.Place.Slot.Serial--; seal(in) }},
		"another history":           {"begin at the history", func(in *sequencer.TransferInput) { in.Mixed.History[0] ^= 1; seal(in) }},
		"generation above the base": {"below a generation", func(in *sequencer.TransferInput) { in.Transfer.Runs.Generation++ }},
		"generation below a serial": {"below a generation", func(in *sequencer.TransferInput) { in.Transfer.Runs.Generation = 1 }},
		"no highest serial": {"highest serial", func(in *sequencer.TransferInput) {
			highest(in, func([]record.AuthoritySerial) []record.AuthoritySerial { return nil })
		}},
		"lower highest serial": {"highest serial", func(in *sequencer.TransferInput) {
			highest(in, func(s []record.AuthoritySerial) []record.AuthoritySerial { s[0].Serial--; return s })
		}},
		"a session is missing": {"facts differ", func(in *sequencer.TransferInput) { in.Mixed.Sessions = nil; seal(in) }},
		"an answer is missing": {"facts differ", func(in *sequencer.TransferInput) { in.Mixed.Answers = in.Mixed.Answers[1:]; seal(in) }},
		"an open transaction is made up": {"facts differ", func(in *sequencer.TransferInput) {
			in.Mixed.Open = []record.MixedOpen{{ID: in.Mixed.Answers[0].ID, Operation: uid(98)}}
			seal(in)
		}},
		"an identity is missing": {"facts differ", func(in *sequencer.TransferInput) { in.Mixed.Identities = in.Mixed.Identities[1:]; seal(in) }},
		"a slot is missing": {"", func(in *sequencer.TransferInput) {
			in.Image.Slots = in.Image.Slots[1:]
			seal(in)
		}},
		"a claim": {"open slot", func(in *sequencer.TransferInput) {
			in.Transfer.Claims = []sequencer.TransferClaim{{Operation: uid(97), Origin: launchO1}}
			in.Transfer.IssuedThrough++
		}},
	}
	h := newHandover(t, true)
	h.take(func(m *sequencer.Machine) error {
		h.fetch()
		for name, c := range cases {
			in := h.in
			mixed, runs := *h.in.Mixed, *h.in.Transfer.Runs
			in.Mixed, in.Transfer.Runs = &mixed, &runs
			c.forge(&in)
			err := m.ImportTransfer(in)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", name, err)
			}
			if _, ok := m.Imported(); ok {
				t.Fatalf("%s: the refused import installed a view", name)
			}
			if _, ok := m.ImportedCheckpoint(); ok {
				t.Fatalf("%s: the refused import installed a checkpoint", name)
			}
		}
		return m.ImportTransfer(h.in)
	})
}

// A limit of the capture (5c), not of the export: for work of A's own the memory is B,
// whose acceptances are only in its RAM. A's frames name them, so the journals alone are
// no complete graph, and the capture refuses. Then there is no handoff, only a takeover.
func TestACaptureLacksTheWordOfB(t *testing.T) {
	h := newHandover(t, false, inA)
	h.w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		var refusal *closure.Refusal
		if _, err := h.capture(h.view(in.Predecessors[0]), r); !errors.As(err, &refusal) || refusal.Rule != closure.RuleDecisions {
			t.Fatalf("capture of a chain with a transaction of A's own: %v", err)
		}
		return nil
	}
	if err := h.w.takeover(inC, inB); err != nil {
		t.Fatal(err)
	}
}

// A' without runs has nowhere to keep the sessions of a mixed chain.
func TestAMixedChainNeedsAMachineWithRuns(t *testing.T) {
	h := newHandoff(t, "finished")
	x := h.export(t)
	if x.Runs != nil {
		t.Fatalf("an ordinary chain says that it had a run: %+v", x.Runs)
	}
	x.Runs = &sequencer.TransferRuns{Generation: x.IssuedThrough}
	in := h.input(t, x)
	in.Mixed = &record.MixedChain{Version: 1, Place: x.Cut, History: record.Hash{1}}
	in.VerifyMixed = func(record.MixedClosureCheckpoint) error { return nil }
	ap, frames := h.successor(t)
	h.fetch(t, frames, x, nil)
	if err := ap.ImportTransfer(in); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "without runs") {
		t.Fatalf("import: %v", err)
	}
}

// The manifest of a mixed checkpoint is no ordinary image, also not for one who has lost
// the mark of the run and hashed the manifest alone (F1 of the review of 5d).
func TestAStrippedMixedHandoffIsRefused(t *testing.T) {
	h := newHandover(t, true)
	h.take(func(m *sequencer.Machine) error {
		h.fetch()
		in := h.in
		in.Transfer.Runs, in.Mixed, in.VerifyMixed = nil, nil, nil
		in.Projection, _ = record.ClosureCheckpointDigest(in.Image)
		w := h.w
		plain, err := sequencer.New(sequencer.Config{Authority: w.authority, Closure: "closure", Stream: w.journal(w.authority.Sequencer.Node, volume), Baseline: w.baseline,
			Planner: w.f.planner, View: w.f.view, Verifier: allow{}, Ledger: &ledger{}, Frames: w.f.flaky, Network: w.f.net, Budget: w.f.budget})
		if err != nil {
			t.Fatal(err)
		}
		for name, m := range map[string]*sequencer.Machine{"without runs": plain, "with runs": m} {
			if err := m.ImportTransfer(in); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "phase slots") {
				t.Errorf("%s: %v", name, err)
			}
		}
		return m.ImportTransfer(h.in)
	})
}

// A Machine with a frame in any stream of A is not fresh (F4).
func TestAnImportNeedsEveryStreamOfAFresh(t *testing.T) {
	h := newHandover(t, true)
	h.w.fresh = func(m *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		h.in = h.input(in, r)
		h.fetch()
		g := h.transfer.Results[0]
		w, a := h.w, h.w.nodes[inC].launch
		if err := m.PlaceFrame(second, func(at uint64) ([]byte, record.NormalRef, error) {
			ref, raw := w.f.encode(w.journal(a.Node, second), a, at, uid(96), record.MemoryAcceptance{Grant: g.Grant, Slot: g.Selected.Slot, Origin: w.journal(g.Origin.Node, volume), Recipient: a, Phase: 1, Target: g.Grant, Dependencies: []record.NormalRef{g.Grant}})
			return raw, ref, nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := m.ImportTransfer(h.in); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("import over a stream with a frame: %v", err)
		}
		return errStop
	}
	if err := h.w.takeover(inC, inB); !errors.Is(err, errStop) {
		t.Fatal(err)
	}
}

var errStop = errors.New("the test ends here")

// A Machine with runs takes an ordinary transfer only at a base that its generations go on
// from (F2). It exports nothing before a run of its own: the image would not have what it
// imported (F3).
func TestAnOrdinaryTransferAtAMachineWithRuns(t *testing.T) {
	h := newHandoff(t, "finished")
	x := h.export(t)
	in := h.input(t, x)
	for base, want := range map[uint64]bool{x.IssuedThrough - 1: false, x.IssuedThrough: true} {
		ap, frames := h.successorOver(t, &roomLedger{ledger: &ledger{}, room: 1 << 30})
		if err := ap.AllowRuns(t, nil, base); err != nil {
			t.Fatal(err)
		}
		h.fetch(t, frames, x, nil)
		if err := ap.ImportTransfer(in); (err == nil) != want {
			t.Fatalf("base %d for generation %d: %v", base, x.IssuedThrough, err)
		}
		if _, err := ap.ExportTransfer(t.Context()); want && (!errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "earlier authority")) {
			t.Fatalf("export of A' without a run: %v", err)
		}
	}
	zero, _ := h.successorOver(t, &roomLedger{ledger: &ledger{}, room: 1 << 30})
	if err := zero.AllowRuns(t, nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := zero.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Unsupported) || strings.Contains(err.Error(), "earlier authority") {
		t.Fatalf("export of a first authority without a slot: %v", err)
	}
}

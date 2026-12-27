package sequencer_test

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// launchAp is A', the placement target; B stays the partner (B' = B).
var launchAp = record.Launch{Node: uid(22), Incarnation: uid(32)}

// slotRefs are the exact frames of one selected slot.
type slotRefs struct {
	serial                                     uint64
	selection, grant, fragment, choice, result record.NormalRef
}

// handoff is old A's world plus the frames a transfer image is built from.
type handoff struct {
	f     *fixture
	slots []slotRefs
	last  map[record.UUID]record.NormalRef // last frame of each origin stream
	open  *origin                          // origin of the in-flight slot
}

func (h *handoff) note(o *origin, ref record.NormalRef) { h.last[o.launch.Node] = ref }

// publish runs one full COMMIT handshake from l and records its slot.
func (h *handoff) publish(l record.Launch, op byte, data string) {
	h.f.t.Helper()
	f := h.f
	f.submit(l, op, fsapi.Command{Operation: fsapi.Write, Handle: f.appendHandle(), Data: []byte(data)})
	f.step(sequencer.Granted)
	o := f.origin(l)
	o.stage()
	if err := f.machine.Choose(f.t.Context(), o.choose(true)); err != nil {
		f.t.Fatal(err)
	}
	p := o.protect()
	result := ref(f.t, p.Result)
	if err := f.machine.Protect(f.t.Context(), p); err != nil {
		f.t.Fatal(err)
	}
	h.note(o, result)
	h.slots = append(h.slots, slotRefs{o.g.Slot.Serial, o.cut.Certificate, o.grant, o.fragment, o.choice, result})
}

func ref(t *testing.T, raw []byte) record.NormalRef {
	t.Helper()
	r, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// newHandoff publishes slot 1 from O1 and leaves slot 2 from O2 at phase:
// "granted" (fragment staged, no choice), "selected" (choice selected, no
// result) or "finished" (published, PUBLISHED not delivered).
func newHandoff(t *testing.T, phase string) *handoff {
	f := newFixture(t)
	h := &handoff{f: f, last: map[record.UUID]record.NormalRef{}}
	h.publish(launchO1, 1, "ab")
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: f.appendHandle(), Data: []byte("cd")})
	f.step(sequencer.Granted)
	o := f.origin(launchO2)
	h.open = o
	o.stage()
	h.note(o, o.fragment)
	if phase == "granted" {
		return h
	}
	if err := f.machine.Choose(t.Context(), o.choose(true)); err != nil {
		t.Fatal(err)
	}
	h.note(o, o.choice)
	if phase == "selected" {
		return h
	}
	p := o.protect()
	result := ref(t, p.Result)
	f.net.fail = true
	if err := f.machine.Protect(t.Context(), p); err == nil {
		t.Fatal("PUBLISHED delivered despite the failing network")
	}
	f.net.fail = false
	h.note(o, result)
	h.slots = append(h.slots, slotRefs{o.g.Slot.Serial, o.cut.Certificate, o.grant, o.fragment, o.choice, result})
	return h
}

// image builds the E6 transfer image at the exported cut and its inputs.
func (h *handoff) image(t *testing.T, x sequencer.Transfer) (record.ClosureCheckpoint, []record.OriginStream) {
	t.Helper()
	f := h.f
	h.last[launchA.Node] = f.ledger.refs[len(f.ledger.refs)-1]
	var sources []record.SourceCut
	var required []record.OriginStream
	for _, last := range h.last {
		l := last
		sources = append(sources, record.SourceCut{Stream: l.Stream, Anchor: 1, Through: l.Sequence, Last: &l})
	}
	slices.SortFunc(sources, func(a, b record.SourceCut) int { return slices.Compare(a.Stream.Origin[:], b.Stream.Origin[:]) })
	for _, s := range sources {
		required = append(required, s.Stream)
	}
	m := record.ClosureCheckpoint{Checkpoint: uid(70), Cluster: f.authority.Cluster, Closure: f.authority.Closure, Authority: x.Authority, Cut: x.Cut,
		Volumes: []record.VolumeCut{{Volume: volume, Generation: position.Generation, Cut: x.Cut}}, Sources: sources, IssuedThrough: x.IssuedThrough,
		Baseline: record.ArtifactRef{Name: "baseline", Length: 5 << 20, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}
	for _, s := range h.slots {
		r := s.result
		m.Slots = append(m.Slots, record.SlotMapping{Serial: s.serial, Selection: s.selection, Grant: s.grant, Fragment: s.fragment, Choice: s.choice, Result: &r})
	}
	for _, c := range x.Claims {
		m.Unresolved = append(m.Unresolved, c.Grant)
		m.Results = append(m.Results, record.ResultObservation{Grant: c.Grant, State: 1})
		m.Graph = append(m.Graph, record.RecoveryNode{Frame: c.Grant})
	}
	return m, required
}

// successor builds A' under the successor authority: same closure, S and R,
// A' sequencer, B partner, every member epoch raised.
func (h *handoff) successor(t *testing.T) (*sequencer.Machine, *sequencer.FrameStore) {
	t.Helper()
	return h.successorOver(t, &ledger{})
}

func (h *handoff) successorOver(t *testing.T, own sequencer.Ledger) (*sequencer.Machine, *sequencer.FrameStore) {
	t.Helper()
	a := newAuthority()
	a.Sequencer, a.OwnerPartner = launchAp, launchB
	a.Volumes[0].Epoch = 2
	frames := sequencer.NewFrameStore()
	config := admission.DefaultConfig()
	pool := &config.Pools[admission.Recovery]
	pool.Global.Bytes, pool.Global.OwnerRAM, pool.PerPeer.Bytes, pool.PerPeer.OwnerRAM = 128<<20, 128<<20, 128<<20, 128<<20
	pool.PerVolume.Bytes, pool.PerVolume.OwnerRAM = 64<<20, 64<<20
	budget, err := admission.New(config)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := verify.New(verify.Config{Authority: a, Frames: frames, Delegate: allow{}})
	if err != nil {
		t.Fatal(err)
	}
	snap := baseline()
	snap.Image.Position.Epoch = 2
	view, err := logicalview.New(t.Context(), logicalview.Config{Authority: a, Generation: uid(42), Baseline: []storage.Snapshot{snap}, Budget: budget, Verifier: verifier,
		Limits: logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 32, Claims: 32, Handles: 8, Readers: 4, Dependencies: 32, Identities: 64}})
	if err != nil {
		t.Fatal(err)
	}
	permissions, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	planner, err := fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: view, Permissions: permissions, Clock: fixedClock{}})
	if err != nil {
		t.Fatal(err)
	}
	stream := h.f.stream(launchAp.Node)
	stream.Epoch = 2
	m, err := sequencer.New(sequencer.Config{Authority: a, Closure: "closure", Stream: stream, Baseline: sha256.Sum256([]byte("baseline")),
		Planner: planner, View: view, Verifier: verifier, Ledger: own, Frames: frames, Network: &network{}, Budget: budget})
	if err != nil {
		t.Fatal(err)
	}
	return m, frames
}

// fetch copies the exact frames the transfer names from old A's store, as
// the ordinary delivery path would, except those skip refuses.
func (h *handoff) fetch(t *testing.T, to *sequencer.FrameStore, x sequencer.Transfer, skip func(record.NormalRef) bool) {
	t.Helper()
	var refs []record.NormalRef
	for _, c := range x.Claims {
		refs = append(refs, c.Grant)
		if c.Choice != nil {
			refs = append(refs, *c.Choice)
		}
	}
	for _, r := range x.Results {
		refs = append(refs, r.Grant, r.Result)
	}
	for _, r := range refs {
		raw, ok := h.f.frames.Frame(r)
		if !ok {
			t.Fatalf("old A does not retain %v", r)
		}
		if skip != nil && skip(r) {
			continue
		}
		if err := to.Retain(r, raw); err != nil {
			t.Fatal(err)
		}
	}
}

func (h *handoff) input(t *testing.T, x sequencer.Transfer) sequencer.TransferInput {
	t.Helper()
	image, required := h.image(t, x)
	d, err := record.ClosureCheckpointDigest(image)
	if err != nil {
		t.Fatal(err)
	}
	in := closure.Inputs{Authority: h.f.authority, Required: required}
	verifyImage := func(m record.ClosureCheckpoint) error { return closure.Verify(m, in) }
	return sequencer.TransferInput{Transfer: x, Predecessor: h.f.authority, Projection: d, Image: image, VerifyImage: verifyImage}
}

func (h *handoff) export(t *testing.T) sequencer.Transfer {
	t.Helper()
	x, err := h.f.machine.ExportTransfer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// SN16 round trip: old A exports its RAM view and in-flight frontier, A'
// imports it after verifying it against the transfer image, and the
// imported view equals the export; a same-ID retry attaches to the
// transferred claim or result.
func TestTransferRoundTrip(t *testing.T) {
	for _, phase := range []string{"granted", "selected", "finished"} {
		t.Run(phase, func(t *testing.T) {
			h := newHandoff(t, phase)
			x := h.export(t)
			predecessor, _ := record.NormalAuthorityHash(h.f.authority)
			if x.Authority != predecessor || x.Source != launchA || len(x.Holders) == 0 {
				t.Fatalf("export identity %+v", x)
			}
			o := h.open
			switch phase {
			case "granted", "selected":
				if x.Cut.Slot.Serial != 1 || x.IssuedThrough != 2 || len(x.Claims) != 1 || len(x.Results) != 0 {
					t.Fatalf("export frontier %+v", x)
				}
				c := x.Claims[0]
				if c.Operation != o.g.Operation || c.Origin != launchO2 || c.Grant != o.grant || (c.Choice != nil) != (phase == "selected") {
					t.Fatalf("claim %+v", c)
				}
				if c.Choice != nil && *c.Choice != o.choice {
					t.Fatalf("claim choice %v, want %v", *c.Choice, o.choice)
				}
			case "finished":
				if x.Cut.Slot.Serial != 2 || x.IssuedThrough != 2 || len(x.Claims) != 0 || len(x.Results) != 1 {
					t.Fatalf("export frontier %+v", x)
				}
				if r := x.Results[0]; r.Operation != o.g.Operation || r.Grant != o.grant || r.Selected != o.cut || r.Result != h.slots[1].result {
					t.Fatalf("result %+v", r)
				}
			}
			ap, frames := h.successor(t)
			h.fetch(t, frames, x, nil)
			in := h.input(t, x)
			if err := ap.ImportTransfer(in); err != nil {
				t.Fatal(err)
			}
			got, ok := ap.Imported()
			if !ok || !equalTransfer(got, x) {
				t.Fatalf("imported %+v, exported %+v", got, x)
			}
			if err := ap.ImportTransfer(in); err != nil {
				t.Fatalf("identical re-import: %v", err)
			}
			if phase == "finished" {
				if r, ok := ap.TransferredResult(o.g.Operation); !ok || r != x.Results[0] {
					t.Fatalf("retry does not attach to the transferred result: %+v %v", r, ok)
				}
			} else if c, ok := ap.TransferredClaim(o.g.Operation); !ok || c.Grant != o.grant {
				t.Fatalf("retry does not attach to the transferred claim: %+v %v", c, ok)
			}
			if _, ok := ap.TransferredClaim(uid(99)); ok {
				t.Fatal("unknown operation attached")
			}
		})
	}
}

func equalTransfer(a, b sequencer.Transfer) bool {
	return a.Authority == b.Authority && a.Source == b.Source && a.Cut == b.Cut && a.IssuedThrough == b.IssuedThrough &&
		slices.EqualFunc(a.Claims, b.Claims, func(x, y sequencer.TransferClaim) bool {
			return x.Operation == y.Operation && x.Origin == y.Origin && x.Grant == y.Grant && (x.Choice == nil) == (y.Choice == nil) && (x.Choice == nil || *x.Choice == *y.Choice)
		}) && slices.Equal(a.Results, b.Results) && len(a.Holders) == len(b.Holders)
}

// An import with a missing claim or result, a missing frame or a mismatched
// image or authority is refused and leaves A' fresh.
func TestImportRefusals(t *testing.T) {
	cases := map[string]struct {
		phase string
		forge func(h *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool
	}{
		"missing claim": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Transfer.Claims = nil
			return nil
		}},
		"missing result observation": {"selected", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Image.Results = nil
			in.Projection, _ = record.ClosureCheckpointDigest(in.Image)
			return nil
		}},
		"result of another slot": {"finished", func(h *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Transfer.Results[0].Result = h.slots[0].result
			return nil
		}},
		"missing result bytes": {"finished", func(h *handoff, _ *sequencer.TransferInput) func(record.NormalRef) bool {
			return func(r record.NormalRef) bool { return r == h.slots[1].result }
		}},
		"result not in image": {"finished", func(h *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Image.Slots[1].Result = nil
			in.Projection, _ = record.ClosureCheckpointDigest(in.Image)
			return nil
		}},
		"missing grant bytes": {"granted", func(h *handoff, _ *sequencer.TransferInput) func(record.NormalRef) bool {
			return func(r record.NormalRef) bool { return r == h.open.grant }
		}},
		"missing choice bytes": {"selected", func(h *handoff, _ *sequencer.TransferInput) func(record.NormalRef) bool {
			return func(r record.NormalRef) bool { return r == h.open.choice }
		}},
		"claim names another origin": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Transfer.Claims[0].Origin = launchO1
			return nil
		}},
		"choice of another grant": {"selected", func(h *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			other := h.slots[0].choice
			in.Transfer.Claims[0].Choice = &other
			return nil
		}},
		"projection mismatch": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Projection = record.Hash{1}
			return nil
		}},
		"image fails E6": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Image.Graph = nil
			in.Projection, _ = record.ClosureCheckpointDigest(in.Image)
			return nil
		}},
		"no E6 verifier": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.VerifyImage = nil
			return nil
		}},
		"wrong predecessor": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Predecessor.RegistryRevision++
			return nil
		}},
		"wrong source": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Transfer.Source = launchB
			return nil
		}},
		"issued frontier differs": {"granted", func(_ *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Transfer.IssuedThrough = 3
			return nil
		}},
		"holder with dependencies": {"granted", func(h *handoff, in *sequencer.TransferInput) func(record.NormalRef) bool {
			in.Transfer.Holders[0].Dependencies = []record.NormalRef{h.slots[0].grant}
			return nil
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHandoff(t, c.phase)
			x := h.export(t)
			in := h.input(t, x)
			skip := c.forge(h, &in)
			ap, frames := h.successor(t)
			h.fetch(t, frames, x, skip)
			err := ap.ImportTransfer(in)
			if err == nil {
				t.Fatal("import accepted")
			}
			t.Log(err)
			if _, ok := ap.Imported(); ok {
				t.Fatal("refused import installed a view")
			}
		})
	}
}

// A' imports only into a fresh machine and only under a successor authority
// that differs from the predecessor; A itself cannot import its own export.
func TestImportNeedsFreshSuccessor(t *testing.T) {
	h := newHandoff(t, "granted")
	x := h.export(t)
	if err := h.f.machine.ImportTransfer(h.input(t, x)); !errors.Is(err, fsapi.Stale) && !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("import into old A: %v", err)
	}
	ap, frames := h.successor(t)
	h.fetch(t, frames, x, nil)
	in := h.input(t, x)
	if err := ap.ImportTransfer(in); err != nil {
		t.Fatal(err)
	}
	other := in
	other.Transfer.Claims = slices.Clone(in.Transfer.Claims)
	other.Transfer.Claims[0].Origin = launchO1
	if err := ap.ImportTransfer(other); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("second, different import: %v", err)
	}
}

// Export freezes nothing by itself: it refuses while a request is queued or
// not yet issued, or a barrier is pending, and needs a selected cut K.
func TestExportRefusals(t *testing.T) {
	f := newFixture(t)
	if _, err := f.machine.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("export with no selected cut: %v", err)
	}
	h := newHandoff(t, "granted")
	h.f.submit(launchO1, 3, fsapi.Command{Operation: fsapi.Write, Handle: h.f.appendHandle(), Data: []byte("x")})
	if _, err := h.f.machine.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("export with a queued request: %v", err)
	}
	h2 := newHandoff(t, "finished")
	h2.f.submitBarrier(launchO1, 4)
	if _, err := h2.f.machine.ExportTransfer(t.Context()); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("export with a queued barrier: %v", err)
	}
}

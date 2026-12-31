package sequencer_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// engineFrames is the engine's chain, which is built after the verifier. asked counts
// the exchanges that were looked at, and hide loses a kind of grant.
type engineFrames struct {
	x     *mixed
	asked int
	hide  uint16
}

func (c *engineFrames) Frame(ref record.NormalRef) ([]byte, bool) { return c.x.seq.Frame(ref) }

func (c *engineFrames) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	c.asked++
	if grant.Kind == c.hide {
		return record.NormalRef{}, false
	}
	return c.x.seq.ResultAcceptance(grant)
}

// newSeen is the mixed closure with the real view and the real verifier. Its engine
// does not publish into the view: before part 4d a view has either writes or a chain.
func newSeen(t *testing.T, runs bool) (*mixed, *engineFrames) {
	t.Helper()
	x := newMixed(t)
	frames := &engineFrames{x: x}
	verifier, err := verify.New(verify.Config{Authority: x.authority, Frames: x.frames, Delegate: allow{}, Transactions: &verify.Transactions{Frames: frames, Runs: runs}})
	if err != nil {
		t.Fatal(err)
	}
	x.seeBoth(verifier)
	x.counted = &editedPlanner{Planner: x.planner}
	x.machine, err = sequencer.New(sequencer.Config{Authority: x.authority, Closure: "closure", Stream: x.stream(launchA.Node), Baseline: sha256.Sum256([]byte("baseline")),
		Planner: x.counted, View: x.view, Verifier: x.verifier, Ledger: x.ledgers[volume], Frames: x.flaky, Network: x.net, Budget: x.budget})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.machine.AllowRuns(t, map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}, mixedBase); err != nil {
		t.Fatal(err)
	}
	a := origintxn.NewPlacedStreams(launchA, x.journal, x.machine.PlaceFrame)
	x.mem[launchA], x.org[launchA] = origintxn.NewMemory(a, x.authority), origintxn.NewOrigin(a, frameLog{})
	x.sharePhases(launchA)
	x.seq, err = origintxn.NewSequencer(origintxn.Config{Authority: x.authority, Streams: a, Journals: x.journal, Baseline: sha256.Sum256([]byte("baseline")), Planner: x.plans,
		Domains: []origintxn.Domain{{ID: uid(81), Kind: record.TxnDomainReader}, {ID: uid(82), Kind: record.TxnDomainCache}}, Order: x.machine, Gate: x.gate})
	if err != nil {
		t.Fatal(err)
	}
	return x, frames
}

// seeBoth gives x a real view of both volumes, whose second one is empty, and its planner.
func (x *mixed) seeBoth(verifier *verify.Verifier) {
	x.t.Helper()
	x.seeImages(verifier, twoBaselines())
}

// twoBaselines are the images of both volumes: the second has nothing but its root.
func twoBaselines() []storage.Snapshot {
	other := baseline()
	home := fsapi.ObjectID{Home: second, Allocation: root.Allocation}
	other.Image.Volume, other.Image.Root, other.Image.Position.Volume = second, home, second
	other.Image.Objects = []storage.Object{{Descriptor: storage.Descriptor{Object: home, Kind: fsapi.Directory, Creation: uid(6)}, Attr: fsapi.Attr{Object: home, Kind: fsapi.Directory, Mode: 0o777, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: home, Revision: 1}}}
	other.Image.Entries, other.Image.Payloads, other.Data = nil, nil, nil
	return []storage.Snapshot{baseline(), other}
}

func (x *mixed) seeImages(verifier *verify.Verifier, images []storage.Snapshot) {
	t := x.t
	t.Helper()
	var err error
	x.view, err = logicalview.New(t.Context(), logicalview.Config{Authority: x.authority, Generation: uid(40), Baseline: images, Budget: x.budget, Verifier: verifier,
		Limits: logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 32, Claims: 32, Handles: 8, Readers: 4, Dependencies: 32, Identities: 64}})
	if err != nil {
		t.Fatal(err)
	}
	permissions, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	if x.planner, err = fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: x.view, Permissions: permissions, Clock: fixedClock{}}); err != nil {
		t.Fatal(err)
	}
	x.verifier = verifier
}

// finds is whether a reader finds what c looks up.
func (x *mixed) finds(c fsapi.Command) bool {
	x.t.Helper()
	c.Mount = c.Parent.Home
	o, err := x.view.Begin(x.t.Context())
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	r, err := x.planner.Observe(x.t.Context(), o, owner, c)
	if err != nil && !errors.Is(err, fsapi.NotFound) {
		x.t.Fatal(err)
	}
	return err == nil && r.Attr.Object == file
}

// editedPlanner changes a plan after it was made.
type editedPlanner struct {
	sequencer.Planner
	edit func(*fsservice.Planned)
}

func (p *editedPlanner) Plan(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID) (fsservice.Planned, error) {
	out, err := p.Planner.Plan(ctx, o, cred, c, claim, allocation)
	if err == nil && p.edit != nil {
		p.edit(&out)
	}
	return out, err
}

func (x *mixed) requireWritten(size int64) {
	x.t.Helper()
	r, err := x.observe(owner, fsapi.Command{Operation: fsapi.Getattr, Object: file})
	if err != nil || r.Attr.Size != size {
		x.t.Fatalf("size %d, %v, want %d", r.Attr.Size, err, size)
	}
	o, err := x.view.Begin(x.t.Context())
	if err != nil {
		x.t.Fatal(err)
	}
	cut, err := o.Cut()
	if err := errors.Join(err, o.Close()); err != nil {
		x.t.Fatal(err)
	}
	if chain := x.chain(); cut == nil || *cut != *chain[len(chain)-1].selected {
		x.t.Fatalf("the view shows %+v, the last slot is %+v", cut, chain[len(chain)-1])
	}
}

// Writes above setup records, a refused and a cancelled transaction are planned on the
// visible image, name the head, and are published by the real view. Each phase slot is
// proved once.
func TestTheRealViewTakesAWriteAboveARun(t *testing.T) {
	x, frames := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	x.write(launchO2, 1) // the first ordinary slot is serial 4
	x.settle()
	x.requireWritten(1)
	if frames.asked != len(setupKinds) {
		t.Fatalf("%d slots looked at, want %d", frames.asked, len(setupKinds))
	}
	x.write(launchO1, 2) // on the visible cut itself
	x.settle()
	x.requireWritten(2)
	if frames.asked != len(setupKinds) {
		t.Fatalf("%d slots looked at for a write without a run before it", frames.asked)
	}

	x.plans.reject = fsapi.DestinationExists
	x.rename(launchO1, 1)
	x.settle()
	x.plans.reject = 0
	x.write(launchO2, 3)
	x.settle()
	x.requireWritten(3)

	hold := []origintxn.Message{}
	x.intercept = func(m origintxn.Message) bool {
		if m.Kind == origintxn.MsgGrant && m.Grant.Kind == record.TxnPreparedKind {
			hold = append(hold, m)
			return true
		}
		return false
	}
	x.rename(launchO1, 2)
	if _, err := x.advance(); err != nil {
		t.Fatal(err)
	}
	if !x.seq.Cancel(record.RequestID{Session: x.session, Number: 2}) {
		t.Fatal("not cancelled")
	}
	x.intercept, x.queue = nil, hold
	x.deliver()
	x.settle()
	x.write(launchO1, 4)
	x.settle()
	x.requireWritten(4)
	if len(x.replies) != 2 || x.replies[0].State != origintxn.Rejected || x.replies[1].State != origintxn.Aborted {
		t.Fatalf("replies %+v", x.replies)
	}
	if phases := len(x.chain()) - 4; frames.asked != phases {
		t.Fatalf("%d slots looked at, there are %d of phases", frames.asked, phases)
	}
}

// A write that is declined above a run moves the visible cut as well.
func TestADeclinedWriteAboveARun(t *testing.T) {
	x, _ := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	x.write(launchO2, 1)
	x.step(sequencer.Granted)
	x.origin(launchO2).complete(false)
	x.write(launchO1, 2)
	x.settle()
	x.requireWritten(2)
}

// A transaction that committed and is not in the view stops every write: nothing is
// granted, nobody is told anything, and the request keeps its place. The same holds
// while evidence is missing, and with Runs off.
func TestAWriteWaitsForWhatTheViewDoesNotShow(t *testing.T) {
	stopped := func(t *testing.T, x *mixed, want error) {
		t.Helper()
		slots, replies := len(x.chain()), x.net.count("reply")
		x.write(launchO2, 9)
		for range 3 {
			if e, err := x.machine.Step(t.Context()); !errors.Is(err, want) || errors.Is(err, sequencer.ErrPoisoned) {
				t.Fatalf("step: %+v, %v, want %v", e, err, want)
			}
		}
		if len(x.chain()) != slots || x.net.count("reply") != replies || !x.machine.InUse(uid(109)) || !x.machine.Between() {
			t.Fatal("a write went on above an effect that nobody can see")
		}
	}
	t.Run("a commit", func(t *testing.T) {
		x, _ := newSeen(t, true)
		x.setup(launchO1)
		x.settle()
		x.rename(launchO1, 1)
		x.settle()
		stopped(t, x, fsapi.Invalid)
	})
	t.Run("missing evidence", func(t *testing.T) {
		x, frames := newSeen(t, true)
		x.setup(launchO1)
		x.settle()
		frames.hide = record.TxnAffinityKind
		stopped(t, x, fsapi.Unavailable)
		frames.hide = 0
		x.settle()
		x.requireWritten(9)
	})
	t.Run("runs off in the verifier", func(t *testing.T) {
		x, frames := newSeen(t, false)
		x.setup(launchO1)
		x.settle()
		stopped(t, x, fsapi.Stale)
		if frames.asked != 0 {
			t.Fatal("it looked for a proof")
		}
	})
}

// A plan counts only for the cut that it was made on. If the view shows another one when
// the candidate is staged, the request is answered BUSY, and nothing was granted.
func TestAPlanOfAnotherCutIsNotStaged(t *testing.T) {
	x, _ := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	x.write(launchO2, 1)
	x.settle()
	slots := len(x.chain())
	old := x.chain()[0].selected
	x.counted.edit = func(p *fsservice.Planned) { p.Cut = old }
	x.write(launchO2, 2)
	if e := x.step(sequencer.Denied); e.Code != fsapi.Busy || len(x.chain()) != slots {
		t.Fatalf("event %+v, %d slots of %d", e, len(x.chain()), slots)
	}
	x.counted.edit = nil
	x.write(launchO2, 3)
	x.settle()
	x.requireWritten(3)
}

// While a run grows above one visible cut, each slot is proved once.
func TestAGrowingRunIsProvedOnce(t *testing.T) {
	x, frames := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	var d logicalview.Descender = x.verifier
	for i, link := range x.chain() {
		for range 2 {
			if err := d.Descends(t.Context(), nil, link.selected); err != nil || frames.asked != i+1 {
				t.Fatalf("slot %d: %v, %d looked at", i+1, err, frames.asked)
			}
		}
	}
	if err := d.Descends(t.Context(), x.chain()[0].selected, x.chain()[1].selected); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("from a cut that the verifier does not trust: %v", err)
	}
	// Whoever drops frames below a slot asks for it alone, and the proof that goes further stays (6f2, K1).
	all, asked := x.chain(), frames.asked
	last := len(all) - 1
	for _, to := range []int{0, last - 1, last} {
		if err := x.verifier.Reaches(t.Context(), nil, all[to].selected); err != nil || frames.asked != asked {
			t.Fatalf("up to slot %d: %v, %d looked at", to+1, err, frames.asked-asked)
		}
	}
	if err := d.Descends(t.Context(), nil, all[last].selected); err != nil || frames.asked != asked {
		t.Fatalf("the proof went: %v, %d looked at", err, frames.asked-asked)
	}
	if err := x.verifier.Reaches(t.Context(), all[0].selected, all[1].selected); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("from a cut that the verifier does not trust: %v", err)
	}
}

// READ_REPLY names the same generation as PUBLISHED.
func TestAReadNamesTheGenerationWithItsBase(t *testing.T) {
	f := newFixture(t)
	cut := f.published()
	unix, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	s, err := sequencer.NewReadServer(sequencer.ReadConfig{Authority: f.authority, View: f.view, Observer: f.planner, PermissionView: uid(41), Permissions: unix, History: f.net, Base: mixedBase})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range []fsapi.ObjectID{file, {Home: volume, Allocation: uid(99)}} { // answered, and refused
		if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readGetattr, Object: object})); r.Generation != mixedBase+cut.Slot.Serial || (r.Code == 0) != (object == file) {
			t.Fatalf("reply %+v", r)
		}
	}
}

package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/selection/squaretest"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task ad5, T7: the view of the next authority, made from the disks of a world in which A,
// B and C lose their power at one point (internal/recovery/nextview).

// lastWorld is a world with clients at B and C and A's producer, whose disks lose at random
// what nobody synced.
type lastWorld struct {
	whole bool // catch-up had all of A's journal but its last frame (copied)
	*claimWorld
	journals [roles]*vfs.Simulator
	users    [2]*lastUser
	seen     atomic.Int64 // messages and steps of the checkpoint disk
	dead     atomic.Bool
	power    context.Context // it ends with the power of all nodes, nil for the end of the test
}

// lasts is how long a client waits for an answer.
func (w *lastWorld) lasts() context.Context {
	if w.power != nil {
		return w.power
	}
	return w.t.Context()
}

// lastUser is one client. It works on names of its own, one call after the other, and stops
// at the first call that does not succeed: that one is in doubt.
type lastUser struct {
	role    int
	rng     *rand.Rand
	files   map[string]string // what the client was told
	objects map[string]fsapi.ObjectID
	doubt   map[string]string // before the call in doubt, that call done; nil if none
	calls   int
}

func newLastWorld(t *testing.T, seed uint64, edit ...func(*RoleConfig)) *lastWorld {
	t.Helper()
	w := &lastWorld{}
	role := 0
	random := func(rc *RoleConfig) {
		disk, err := vfs.NewSimulator(vfs.Config{Seed: seed + uint64(role), DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
		if err != nil {
			t.Fatal(err)
		}
		cut, _ := rc.Journals.(*cutWrites)
		w.journals[role], rc.Journals = disk, SegmentJournals{Backend: disk}
		if cut != nil { // the power goes in a write (takeover_cuts_world_test.go)
			w.journals[role], rc.Journals = cut.over(t, role)
		}
		role++
	}
	var set RoleConfig
	for _, e := range edit {
		e(&set)
	}
	statedSettings.Store(31000+seed, record.SettingsManifest(set.NamelessEnd))
	w.claimWorld = newClaimWorld(t, 31000+seed, 256, append(edit, random)...)
	for i, role := range []int{roleB, roleC} {
		w.users[i] = &lastUser{role: role, rng: rand.New(rand.NewPCG(seed, uint64(role))), files: map[string]string{}, objects: map[string]fsapi.ObjectID{}}
	}
	return w
}

// diesAt ends A's sessions for good at the k-th step from now on, and its checkpoint disk
// takes nothing more. A step is a message, or a change of that disk. 0 is never.
func (w *lastWorld) diesAt(k int64) {
	step := func() bool {
		n := w.seen.Add(1)
		if n == k && !w.dead.Swap(true) {
			for _, s := range w.net.b.sessions {
				for _, n := range w.nodes {
					go n.r.CloseSession(s)
				}
			}
		}
		return w.dead.Load()
	}
	w.net.lose.set(func(transport.Frame) bool { return step() })
	disk := func(string) error {
		if step() {
			return errInjected
		}
		return nil
	}
	w.disk.step.Store(&disk)
}

// works runs both clients beside A's producer until each has made n calls or stopped.
func (w *lastWorld) works(n int) {
	var users, producer sync.WaitGroup
	end := make(chan struct{})
	producer.Go(func() {
		for {
			select {
			case <-end:
				return
			default:
				_ = w.p.pass(w.lasts()) // refused while a slot is open, or by the dead disk
			}
		}
	})
	for _, u := range w.users {
		users.Go(func() {
			for range n {
				if !w.call(u) {
					return
				}
			}
		})
	}
	users.Wait()
	close(end)
	producer.Wait()
	w.net.settle()
}

// call makes one random call and enters what the client was told.
func (w *lastWorld) call(u *lastUser) bool {
	root := w.rootOf(u.role)
	next := make(map[string]string, len(u.files))
	names := []string{}
	for name, data := range u.files {
		next[name] = data
		names = append(names, name)
	}
	slices.Sort(names)
	u.calls++
	fresh := fmt.Sprintf("%s-%d", roleNames[u.role], u.calls)
	command := fsapi.Command{Operation: fsapi.Create, Parent: root, Name: fresh, Mode: 0o644, Flags: clientFlags}
	if kind := u.rng.IntN(5); len(names) > 0 && kind > 0 {
		name := names[u.rng.IntN(len(names))]
		switch kind {
		case 1:
			command = unlinkOf(root, name)
			delete(next, name)
		case 2:
			command = w.renameOf(root, name, root, fresh)
			next[fresh] = next[name]
			delete(next, name)
			u.objects[fresh] = u.objects[name]
		default:
			data := fmt.Sprintf("%-12s", fresh)
			command = fsapi.Command{Operation: fsapi.Write, Object: u.objects[name], Data: []byte(data)}
			next[name] = data
		}
	} else {
		next[fresh] = ""
	}
	var result fsapi.Result
	for {
		r, err := w.dispatch(u.role, command)
		if err != nil {
			return false // refused before it was sent
		}
		if result, err = r.Completion().Wait(w.lasts()); err != nil {
			if w.lasts().Err() == nil || w.power == nil {
				w.t.Error(err)
			}
			u.doubt = next // nobody answered
			return false
		}
		if result.Code != fsapi.Unavailable {
			break
		}
		if w.dead.Load() { // it is not done, and the client knows it
			return false
		}
		time.Sleep(time.Millisecond) // the other one had the slot for too long
	}
	if result.Code != fsapi.OK {
		u.doubt = next
		return false
	}
	if command.Operation == fsapi.Create {
		u.objects[fresh] = result.Attr.Object
	}
	u.files = next
	return true
}

// surveyed reads the disks of all three nodes after the loss of power, as a successor finds them.
func (w *lastWorld) surveyed() (disks []survey.Disk) {
	w.t.Helper()
	for role, n := range w.nodes {
		w.journals[role].Crash()
		d := survey.Disk{Reporter: n.launch, Lifetimes: []record.Launch{n.launch}}
		j := survey.Journal{Stream: originStream(w.authority, n.launch.Node, n.r.roles.cfg.Journal)}
		if err := segment.ScanOriginSource(w.t.Context(), w.journals[role], j.Stream, segment.OriginLimits{}, func(_ record.NormalRef, raw []byte) error {
			j.Frames = append(j.Frames, bytes.Clone(raw))
			return nil
		}); err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.t.Fatal(err)
		}
		if len(j.Frames) > 0 {
			d.Journals = append(d.Journals, j)
		}
		disks = append(disks, d)
	}
	return disks
}

// input is what one node hands to Build, from slot 1 on or from k.
func (w *clientWorld) input(disks []survey.Disk, k *baseline.Baseline) nextview.Input {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := survey.Attempt{Authority: w.authority, Promise: record.TransitionPromise{PredecessorAuthority: hash}}
	cfg := w.nodes[roleA].r.roles.cfg
	in := nextview.Input{Old: w.authority, NamelessEnd: cfg.NamelessEnd, Limits: cfg.Limits, Checkpoint: k, Verifier: allowChecks{}}
	if k == nil {
		files, _, err := cfg.Committed.(AuthorityCommitted).BaselineFor(w.t.Context(), w.authority)
		if err != nil {
			w.t.Fatal(err)
		}
		in.Empty = &files
	} else {
		a.Base = k.Cut.Slot.Serial
	}
	var reports []survey.Report
	for _, d := range disks {
		for _, l := range d.Lifetimes {
			if l != d.Reporter {
				a.Excluded = append(a.Excluded, l)
			}
		}
		r, err := survey.Seal(w.authority, a.Promise, d)
		if err != nil || r.Disk.Unread != "" {
			w.t.Fatal(err, r.Disk.Unread)
		}
		reports = append(reports, r)
	}
	if in.Survey, err = survey.InputOf(a, reports); err != nil {
		w.t.Fatal(err)
	}
	squaretest.Same(w.t, in.Survey)
	if in.Grants, err = nextview.FromDisks(disks); err != nil {
		w.t.Fatal(err)
	}
	return in
}

func built(t *testing.T, in nextview.Input) *nextview.View {
	t.Helper()
	v, err := nextview.Build(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// contents are the names in s with the bytes of their files.
func contents(s storage.Snapshot) map[string]string {
	data := map[fsapi.ObjectID]string{}
	for i, p := range s.Image.Payloads {
		data[p.Object] = string(s.Data[i])
	}
	files := map[string]string{}
	for _, e := range s.Image.Entries {
		if e.Target != nil {
			files[e.Name] = data[*e.Target]
		}
	}
	return files
}

// tells wants the files of each client to be what it was told, with or without the call that
// it was told nothing of.
func (w *lastWorld) tells(files map[string]string) {
	w.t.Helper()
	for _, u := range w.users {
		mine := map[string]string{}
		for name, data := range files {
			if name[:1] == roleNames[u.role][:1] {
				mine[name] = data
			}
		}
		if !sameFiles(mine, u.files) && (u.doubt == nil || !sameFiles(mine, u.doubt)) {
			w.t.Errorf("the client at %s was told %v (in doubt: %v), and the successor has %v", roleNames[u.role], u.files, u.doubt, mine)
		}
	}
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, data := range a {
		if other, ok := b[name]; !ok || other != data {
			return false
		}
	}
	return true
}

// remembers wants v to know every ID and object that a disk names, each as used for good, and
// to answer each call as A did.
func (w *lastWorld) remembers(v *nextview.View, in nextview.Input) {
	w.t.Helper()
	ledger := v.Inherited()
	used := map[fsapi.UUID]bool{}
	for _, id := range ledger.Identities {
		used[id.ID] = id.State == 3
	}
	for _, g := range in.Survey.Grants {
		raw, _ := in.Grants.Grant(g.Ref)
		f, err := record.DecodeNormal(raw)
		if err != nil {
			w.t.Fatal(err)
		}
		p := f.Payload.(record.NormalGrant)
		a, ok, err := v.Answer(w.t.Context(), p.Operation)
		if err != nil || !ok || a.Grant != g.Ref || a.Slot != g.Serial || !used[p.Operation] {
			w.t.Errorf("slot %d: answer %+v, %v, %v; its ID is used: %v", g.Serial, a, ok, err, used[p.Operation])
		}
		for _, o := range slices.Concat(p.Result.Objects) {
			if !slices.Contains(ledger.Used, o) {
				w.t.Errorf("slot %d: object %v could be given out again", g.Serial, o)
			}
		}
	}
	for _, c := range w.everyClaim() {
		if c.Evidence == nil {
			continue
		}
		f, err := record.DecodeNormal(c.Evidence.Result)
		if err != nil {
			w.t.Fatal(err)
		}
		a, ok, err := v.Answer(w.t.Context(), c.Stage.Claim)
		if want := f.Payload.(record.NormalResult); err != nil || !ok || a.NoEffect != c.Evidence.NoEffect || a.Grant != want.Grant || a.Value.Code != want.Value.Code || !slices.Equal(a.Value.Objects, want.Value.Objects) {
			w.t.Errorf("slot %d was answered %+v, and the successor answers %+v, %v, %v", c.Stage.Slot.Serial, want.Value, a, ok, err)
		}
	}
}

// nextAuthority is the one after that of w, with B as A and C as B.
func (w *clientWorld) nextAuthority(namelessEnd bool) record.NormalAuthority {
	a := w.authority
	a.ManifestVersion++
	a.ManifestSHA256 = record.SettingsManifest(namelessEnd)
	a.Sequencer, a.OwnerPartner = record.Launch{Node: w.nodes[roleB].launch.Node, Incarnation: id(91)}, record.Launch{Node: w.nodes[roleC].launch.Node, Incarnation: id(92)}
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch++
	a.Volumes[0].Configuration = id(93)
	return a
}

// succeeds opens the next view, which must have the files of v and take a write as slot 1.
func (w *lastWorld) succeeds(v *nextview.View, in nextview.Input) {
	w.t.Helper()
	c := logicalview.Config{Authority: w.nextAuthority(in.NamelessEnd), Generation: id(94), Budget: viewBudget(w.t), Verifier: allowChecks{}, Limits: in.Limits, NamelessEnd: in.NamelessEnd}
	view, err := v.Succeed(w.t.Context(), c, []byte("plan"))
	if err != nil {
		w.t.Fatal(err)
	}
	o, err := view.Begin(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	volume := w.authority.Volumes[0].Volume
	image, err := o.Image(w.t.Context(), volume)
	if err != nil || image.Position.Epoch != c.Authority.Volumes[0].Epoch || image.Position.Sequence != v.Inherited().Files.Image.Position.Sequence || len(image.Receipts) != 0 {
		w.t.Fatalf("%+v, %v", image.Position, err)
	}
	if cut, err := o.Cut(); cut != nil || err != nil {
		w.t.Fatalf("the next authority begins after %v, %v", cut, err)
	}
	if u := view.Ledger(); u.IDs != len(v.Inherited().Identities) || u.Objects != len(v.Inherited().Used) {
		w.t.Fatalf("%+v", u)
	}
	if err := errors.Join(o.Close(), view.Close()); err != nil {
		w.t.Fatal(err)
	}
}

// judge builds the view at one node from slot 1 and at the other from the newest checkpoint.
func (w *lastWorld) judge() (through, base uint64) {
	w.t.Helper()
	w.disk.step.Store(nil)
	_ = w.p.closeStore()
	w.disk.Crash()
	disks := w.surveyed()
	in := w.input(disks, nil)
	atB := built(w.t, in)
	w.tells(contents(atB.Inherited().Files))
	w.remembers(atB, in)
	w.succeeds(atB, in)
	through, _ = atB.Through()
	slices.Reverse(disks)
	if other := built(w.t, w.input(disks, nil)); other.Digest() != atB.Digest() {
		w.t.Error("the order of the disks changes the view")
	}
	for _, k := range w.chain(w.disk.Simulator) {
		base = max(base, k.serial())
		in := w.input(disks, &k.whole)
		atC := built(w.t, in)
		if atC.Digest() != atB.Digest() || len(atC.Inherited().Identities) != len(atB.Inherited().Identities) || len(atC.Inherited().Used) != len(atB.Inherited().Used) {
			w.t.Errorf("from the checkpoint at %d: another view than from slot 1", k.serial())
		}
		w.tells(contents(atC.Inherited().Files))
		w.remembers(atC, in)
		w.succeeds(atC, in)
	}
	return through, base
}

// A loses its power at every message and at every step of its checkpoint disk in turn, while
// two clients write. B and C then have every write that a client was told of, no ID or object
// that could be used twice, and the answers that A gave.
func TestSuccessorViewWithADeadAtEveryStep(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		whole := newLastWorld(t, 0, edit...)
		whole.diesAt(0)
		whole.works(6)
		total := whole.seen.Load()
		if through, base := whole.judge(); through != 12 || base == 0 {
			t.Fatalf("without a loss: %d slots, a checkpoint at %d", through, base)
		}
		var based, doubts, behind atomic.Int64
		step := max(1, total/40) // each run goes another way, so other steps come with other seeds
		t.Run("steps", func(t *testing.T) {
			for k := int64(1); k <= total; k += step {
				t.Run(fmt.Sprint(k), func(t *testing.T) {
					t.Parallel() // each waits a second for the call in doubt
					w := newLastWorld(t, uint64(k), edit...)
					w.diesAt(k)
					w.works(6)
					through, base := w.judge()
					if base > 0 {
						based.Add(1)
					}
					if through > base && base > 0 {
						behind.Add(1)
					}
					for _, u := range w.users {
						if u.doubt != nil {
							doubts.Add(1)
						}
					}
				})
			}
		})
		if based.Load() < 5 || behind.Load() < 3 || doubts.Load() < 10 {
			t.Errorf("%d steps: %d with a checkpoint, %d with slots behind it, %d calls in doubt: too few", total, based.Load(), behind.Load(), doubts.Load())
		}
	})
}

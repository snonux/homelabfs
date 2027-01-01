package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of files that end with their last name beside transactions (r15). A's view over the disks of real roles, with
// writes of C and of A's own and transactions drawn at random: what each replay makes of the journals is what the view showed.

type reviewNamelessWorld struct {
	*begunWorld
	rng    *rand.Rand
	n      int    // operations
	number uint64 // of the last transaction
	tally  map[string]int
	ended  map[fsapi.ObjectID]bool
}

func newReviewNamelessWorld(t *testing.T, seed uint64) *reviewNamelessWorld {
	t.Helper()
	w := &reviewNamelessWorld{begunWorld: &begunWorld{powerWorld: newPowerWorldWith(t, seed, vfs.Lose, func(c *RoleConfig) {
		shortInstances(c)
		c.NamelessEnd, c.Limits.Ledger = true, 1024
	}), given: []int{0, 1, 2}}, rng: rand.New(rand.NewPCG(seed, 22)), tally: map[string]int{}, ended: map[fsapi.ObjectID]bool{}} //nolint:gosec // a test
	w.authority.ManifestSHA256 = record.RunsNamelessManifest()
	look5cOn(w.powerWorld)
	w.d = newTakeoverDisks(w.powerWorld)
	if !w.begin() {
		t.Fatal("dark")
	}
	w.p = w.provers(w.d)
	for _, p := range w.p {
		p.frames, p.first.WithoutReceipts = w.ofRunning, true
	}
	w.hide = func(e *runEvidence) {
		e.Takeovers = w.d
		for _, p := range w.p {
			e.Starts = append(e.Starts, p.starts)
		}
	}
	return w
}

func (w *reviewNamelessWorld) image() storage.Image {
	w.t.Helper()
	o, err := w.closure().view.Begin(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	x, err := o.Image(w.t.Context(), w.authority.Volumes[0].Volume)
	if err != nil {
		w.t.Fatal(err)
	}
	return storage.CopyImage(x)
}

// write is one ordinary write of role. A new object has the ID of its operation, as a client does it.
func (w *reviewNamelessWorld) write(role int, c fsapi.Command, object fsapi.ObjectID, replaced *fsapi.ObjectID) bool {
	w.t.Helper()
	q, p := w.net.b.claim(role, fmt.Sprint("n", w.n))
	c.Mount, p.Allocation = p.Command.Mount, fsapi.ObjectID{}
	if creates(c.Operation) {
		p.Allocation = fsapi.ObjectID{Home: c.Mount, Allocation: q.Operation}
		object = p.Allocation
	}
	if c.Operation == fsapi.RenameOp || c.Operation == fsapi.LinkOp {
		c.DestinationMount = c.Mount
	}
	intent, err := intentOf(c, object, replaced)
	if err != nil {
		w.t.Fatal(err)
	}
	p.Command = c
	if c.Operation == fsapi.Write { // as clientWrites
		o, err := w.closure().view.Begin(w.t.Context())
		if err != nil {
			w.t.Fatal(err)
		}
		opened, err := w.closure().planner.Observe(w.t.Context(), o, roleOwner, fsapi.Command{Operation: fsapi.Open, Mount: c.Mount, Object: c.Object, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly}})
		_ = o.Close()
		if err != nil {
			return false
		}
		p.Command.Generation, p.Command.Handle = opened.Generation, opened.Handle
	}
	w.review6bSend(role, q, p, intent)
	_, effect := w.toldAt(role, q.Operation)
	return effect
}

// transact is a rename or a link of a transaction, and whether it took effect. False, false: A went dark.
func (w *reviewNamelessWorld) transact(op fsapi.NamespaceOperation, from, to []string) (effect, alive bool) {
	w.t.Helper()
	q, err := fsapi.NewSessionRequest(w.session, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	if s, ok := ask(w.powerWorld, w.closure().runs.service.RegisterSession(q)); !ok || s.State != fsapi.SessionReady {
		if ok && !w.dark() {
			w.t.Fatalf("the session: %+v", s)
		}
		return false, false
	}
	w.number++
	at := func(c []string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: w.authority.Volumes[0].Volume, View: w.view, Components: c}
	}
	spec := fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: w.session, Number: w.number}, Operation: op, Source: at(from), Destination: at(to), Replacement: fsapi.NoReplace}
	if op == fsapi.Rename {
		spec.Replacement = fsapi.Replace
	}
	r, err := fsapi.NewOriginalRequest(spec)
	if err != nil {
		w.t.Fatal(err)
	}
	x, err := fsapi.NewExecuteRequest(r, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	c := w.closure().runs.service.Execute(x)
	out, ok := ask(w.powerWorld, c)
	if !ok {
		w.closure().runs.service.End()
		_, _ = c.Wait(w.t.Context())
		return false, false
	}
	w.tally[fmt.Sprintf("transaction %v %v code %v", op, out.State, out.Code)]++
	return out.State == fsapi.Committed, !w.dark()
}

// step is one operation over few names in the root and in two directories, so that names and files come and go.
func (w *reviewNamelessWorld) step() {
	w.t.Helper()
	w.n++
	x := w.image()
	root := x.Root
	dirs := []fsapi.ObjectID{root}
	path := map[fsapi.ObjectID][]string{root: nil}
	kind := map[fsapi.ObjectID]fsapi.Kind{}
	for _, o := range x.Objects {
		kind[o.Attr.Object] = o.Attr.Kind
	}
	target := map[string]fsapi.ObjectID{}
	key := func(d fsapi.ObjectID, name string) string { return fmt.Sprint(d, "/", name) }
	var files, all []storage.Entry
	for _, e := range x.Entries {
		target[key(e.Parent, e.Name)] = *e.Target
		all = append(all, e)
		if kind[*e.Target] == fsapi.Directory {
			dirs, path[*e.Target] = append(dirs, *e.Target), []string{e.Name}
		} else {
			files = append(files, e)
		}
	}
	dir := dirs[w.rng.IntN(len(dirs))]
	name := []string{"a", "b", "c"}[w.rng.IntN(3)]
	role := []int{roleA, roleC}[w.rng.IntN(2)]
	var was *fsapi.ObjectID
	if o, ok := target[key(dir, name)]; ok {
		was = &o
	}
	what, effect := "", false
	pick := w.rng.IntN(10)
	if len(files) < 2 {
		pick = 0
	}
	var e storage.Entry
	if len(files) > 0 {
		e = files[w.rng.IntN(len(files))]
	}
	switch pick {
	case 0, 1:
		c := reviewLaterCreate(name)
		if what = "create"; w.rng.IntN(4) == 0 {
			what, c = "symlink", fsapi.Command{Operation: fsapi.SymlinkOp, Name: name, Data: []byte("x")}
		} else if len(dirs) < 3 && w.rng.IntN(2) == 0 {
			what, dir, c = "mkdir", root, fsapi.Command{Operation: fsapi.Mkdir, Name: fmt.Sprint("d", w.rng.IntN(2)), Mode: 0o755}
		}
		c.Parent = dir
		effect = w.write(role, c, fsapi.ObjectID{}, nil)
	case 2:
		what = "write"
		if kind[*e.Target] == fsapi.Regular && kind[*e.Target] != 0 {
			effect = w.write(role, fsapi.Command{Operation: fsapi.Write, Object: *e.Target, Data: []byte(fmt.Sprint(w.n))}, *e.Target, nil)
		}
	case 3, 4:
		what = "unlink"
		effect = w.write(role, fsapi.Command{Operation: fsapi.Unlink, Parent: e.Parent, Name: e.Name}, *e.Target, nil)
	case 5:
		what = "link"
		if kind[*e.Target] == fsapi.Regular {
			effect = w.write(role, fsapi.Command{Operation: fsapi.LinkOp, Object: *e.Target, Destination: dir, NewName: name}, *e.Target, nil)
		}
	case 6:
		what = "rename"
		effect = w.write(role, fsapi.Command{Operation: fsapi.RenameOp, Parent: e.Parent, Name: e.Name, Destination: dir, NewName: name}, *e.Target, was)
	case 7:
		what = "rmdir"
		if len(dirs) > 1 {
			d := dirs[1+w.rng.IntN(len(dirs)-1)]
			effect = w.write(role, fsapi.Command{Operation: fsapi.Rmdir, Parent: root, Name: path[d][0]}, d, nil)
		}
	default:
		op := fsapi.Rename
		if w.rng.IntN(3) == 0 {
			op = fsapi.Link
		}
		what = "transaction"
		effect, _ = w.transact(op, append(slices.Clone(path[e.Parent]), e.Name), append(slices.Clone(path[dir]), name))
	}
	w.tally[fmt.Sprintf("%s %t", what, effect)]++
	if w.dark() {
		return
	}
	after := w.image()
	for _, o := range x.Objects {
		if !slices.ContainsFunc(after.Objects, func(n storage.Object) bool { return n.Attr.Object == o.Attr.Object }) {
			w.ended[o.Attr.Object] = true
			w.tally["ended by "+what]++
		}
	}
	w.sound(after)
}

// sound: no file without a name, no trace of a name, and no object that had ended.
func (w *reviewNamelessWorld) sound(x storage.Image) {
	w.t.Helper()
	for _, o := range x.Objects {
		if o.Attr.Nlink == 0 || w.ended[o.Attr.Object] {
			w.t.Fatalf("object %v: %d names, ended before %t", o.Attr.Object, o.Attr.Nlink, w.ended[o.Attr.Object])
		}
	}
	for _, e := range x.Entries {
		if e.Target == nil {
			w.t.Fatalf("a trace of %q", e.Name)
		}
	}
	if !x.NamelessEnd {
		w.t.Fatal("no mark")
	}
}

func reviewNamelessFiles(x storage.Image) storage.Image {
	x = storage.CopyImage(x)
	x.Receipts, x.ReceiptFloor, x.Position.Epoch, x.Position.Configuration, x.Position.Generation = nil, 0, 0, record.UUID{}, record.UUID{}
	return x
}

func TestReviewNamelessHistoriesReplayAsTheViewShowed(t *testing.T) {
	tally := map[string]int{}
	for seed := range uint64(3) {
		w := newReviewNamelessWorld(t, 2200+seed)
		for life := range 3 {
			if w.rng.IntN(3) > 0 {
				p := w.power[roleA]
				p.mu.Lock()
				p.at = p.syncs + 90 + w.rng.IntN(250)
				p.mu.Unlock()
			}
			var before storage.Image
			for i := 0; i < 22 && !w.dark(); i++ {
				before = w.image()
				w.step()
				if !w.dark() && i%6 == 5 {
					m, _, err := w.p[0].makeNext(t.Context(), w.authority)
					if errors.Is(err, startproof.ErrNoPlace) || err != nil && w.dark() {
						continue
					} else if err != nil {
						t.Fatalf("seed %d, life %d: a start: %v", seed, life, err)
					}
					for _, x := range w.p[1:] {
						if _, err := x.prove(t.Context(), w.authority, m); err != nil {
							t.Fatal(err)
						}
					}
					w.agree(m, w.rng.IntN(3))
					w.tally["starts"]++
				}
			}
			dark := w.dark()
			if !dark {
				before = w.image()
			}
			w.net.lose.set(nil)
			w.cut(w.rng.IntN(2) == 0)
			got, err := w.recovered(tries)
			if err != nil {
				t.Fatalf("seed %d, life %d: from a start: %v", seed, life, err)
			}
			sameHistory(t, fmt.Sprintf("seed %d, life %d", seed, life), got, w.allOf())
			image := got.history.Images()[0].Image
			if at := image.Position.Sequence; !dark || at == before.Position.Sequence {
				if !reflect.DeepEqual(reviewNamelessFiles(image), reviewNamelessFiles(before)) {
					t.Fatalf("seed %d, life %d: the replay has\n%+v\nand the view had\n%+v", seed, life, image, before)
				}
				w.tally["compared with the view"]++
			} else if at != before.Position.Sequence+1 {
				t.Fatalf("seed %d, life %d: the replay ends at %d, and the view was at %d", seed, life, at, before.Position.Sequence)
			}
			if !w.dark() {
				look5cOn(w.powerWorld)
			}
			if !w.begin() {
				t.Fatal("dark")
			}
			if shown := w.image(); dark && shown.Position.Sequence == image.Position.Sequence+1 {
				w.tally["a decided transaction was finished"]++ // the next replay has it
			} else if !reflect.DeepEqual(reviewNamelessFiles(shown), reviewNamelessFiles(image)) {
				t.Fatalf("seed %d, life %d: the successor shows\n%+v\nand not\n%+v", seed, life, shown, image)
			}
			w.sound(w.image())
			w.tally[fmt.Sprintf("life ended dark %t", dark)]++
		}
		for k, n := range w.tally {
			tally[k] += n
		}
	}
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range tally {
			if !yield(k) {
				return
			}
		}
	}) {
		t.Logf("%s: %d", k, tally[k])
	}
	for _, k := range []string{"ended by transaction", "ended by rename", "ended by unlink", "ended by rmdir", "link true", "starts", "compared with the view"} {
		if tally[k] == 0 {
			t.Errorf("never: %s", k)
		}
	}
}

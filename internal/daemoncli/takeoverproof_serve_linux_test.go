//go:build linux

package daemoncli

// V1 at the nodes over three real daemons and a real etcd (task ad5, T12): behind I4 the same processes B and C serve the successor.

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// newServeProof is a proof with a registered authority, an etcd with its access control, and open etcd gates. Clients write.
func newServeProof(t *testing.T) *proof {
	t.Helper()
	l := newCommandLab(t)
	l.settings = record.SettingsManifest(false)
	l.retirement(true)
	l.gated()
	p := &proof{catchUpCluster: l.catchUpCluster, e: l.e, stop: make(chan struct{})}
	p.revision = livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	for m := range l.configs {
		l.set(m, withReplicaInspect)
	}
	l.up(released())
	for m := range p.serves {
		p.lives[m] = append(p.lives[m], launchOf(p.serves[m]))
	}
	g, a := l.first(p.revision)
	p.granted = l.put(map[string]any{grantKey: g, activationKey: a})
	l.opens()
	p.ctl = p.attemptsAt("controller", p.e.endpoints[0])
	return p.write(1, 2)
}

// activated is a takeover behind I4.
type activated struct {
	*surveying
	asks [3]normalnode.ActivatedSuccessor // of each node of the pair
	root *fsapi.Attr                      // of the volume before A was gone
}

// toI4 has A gone, and the takeover done up to the activation.
func (p *proof) toI4() *activated {
	t := p.t
	t.Helper()
	first := p.firstCertificate()
	root := p.must(2, fsapi.Command{Operation: fsapi.Getattr, Object: p.root(2)}).Attr
	p.stopOne(0)
	x := p.leads(2, 60, first)
	x.root = root
	return x
}

// leads is a whole attempt up to I4 with daemon m as its controller, instead of the ones named. first is a certificate that the promise
// names.
func (p *proof) leads(m int, attempt byte, first *record.NormalRef, instead ...record.UUID) *activated {
	t := p.t
	t.Helper()
	l := p.leadAt(m, nil)
	l.selected = first
	if err := l.reserves(attempt, instead...); err != nil {
		t.Fatal(err)
	}
	l.everyStep()
	p.ends()
	x := &activated{surveying: l.surveys(l.result(participant.StepRights, 1).Promise)}
	sets := x.passes()
	next, err := resolved.Successor(x.auth, x.promise, record.UUID(l.attempt.Reserved[0].History.Configuration), [2]record.Launch(x.pair[1:]), []record.Hash{fenceOf(l.attempt.Attempt)})
	if err != nil {
		t.Fatal(err)
	}
	says, err := x.chooses(record.ReportChoice{Survey: x.agreed, Successor: next})
	if err != nil {
		t.Fatal(err)
	}
	manifests := x.installs(sets, next, says)
	seen := x.seen()
	for _, m := range []int{1, 2} {
		x.asks[m] = normalnode.ActivatedSuccessor{Attempt: x.attempt.Attempt, Authority: next, Hash: hashOfAuthority(t, next), Predecessor: x.hash, Activation: seen,
			Recovery: *says[m].At, Manifest: manifests[m], Survey: x.agreed, View: nextview.DigestOf(says[m].History, says[m].Ledger), Through: says[m].Through}
	}
	return x
}

// fenceOf stands for what C3 of an attempt would show.
func fenceOf(attempt record.UUID) record.Hash { return record.Hash{0xc3, attempt[15]} }

// seen is the activation as etcd has it.
func (x *activated) seen() record.SeenActivation {
	x.t.Helper()
	got, err := x.p.ctl.GetActivation(x.t.Context(), uuidN(7))
	if err != nil {
		x.t.Fatal(err)
	}
	hash := func(s string) (h record.Hash) {
		if n, err := hex.Decode(h[:], []byte(s)); err != nil || n != len(h) {
			x.t.Fatalf("%s: %v", s, err)
		}
		return h
	}
	a := got.Activation
	s := record.SeenActivation{Attempt: a.Attempt, Authority: hash(a.Authority), Manifest: hash(a.Manifest), Revision: uint64(got.Revision), Sequencer: record.Launch(a.Sequencer), Partner: record.Launch(a.Partner)}
	for _, l := range a.Lineage {
		s.Lineage = append(s.Lineage, hash(l))
	}
	return s
}

func (x *activated) server(m int) normalnode.SuccessorServer {
	x.t.Helper()
	s, err := x.p.serves[m].node.SuccessorServer(x.p.serves[m].reopening)
	if err != nil {
		x.t.Fatal(err)
	}
	return s
}

// serves asks daemon m until it serves, as V1 does.
func (x *activated) serves(m int) {
	x.t.Helper()
	ctx, cancel := context.WithTimeout(x.t.Context(), proofPatience)
	defer cancel()
	v := x.server(m)
	got, err := v.ServeSuccessor(ctx, x.asks[m])
	for errors.Is(err, normalnode.ErrServeWaits) {
		time.Sleep(20 * time.Millisecond)
		got, err = v.ServeSuccessor(ctx, x.asks[m])
	}
	if want := (normalnode.Served{Authority: x.asks[m].Hash, Launch: x.p.launch(m), Last: x.asks[m].Through, View: x.asks[m].View}); err != nil || got != want {
		x.t.Fatalf("daemon %d: %+v, %v", m, got, err)
	}
	if again, err := v.ServeSuccessor(ctx, x.asks[m]); err != nil || again != got {
		x.t.Fatalf("daemon %d, asked again: %+v, %v", m, again, err)
	}
}

// reads is the whole file at daemon m.
func (p *proof) reads(m int, name string) string {
	p.t.Helper()
	file := p.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(m), Name: name, Unreferenced: true}).Attr.Object
	return string(p.must(m, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4096}).Data)
}

// A volume that three daemons serve loses A while clients of B and C write. Behind I4 B and C serve the successor in the same
// process: C has every write that a client was told of, takes new ones, which B selects without A, and does nothing twice.
func TestProofServe(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	before := x.committed()
	if _, err := p.call(2, clientRoot, createCommand(p.root(2), "early")); err == nil {
		t.Fatal("a write before V1")
	}
	x.refuses()
	x.serves(2)
	x.serves(1)
	for _, m := range []int{1, 2} {
		p.await("the etcd gate of daemon "+itoa(m), func() bool { return p.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
	p.await("the pair READY", func() bool {
		return p.serves[1].node.Replication().Ready() == nil && p.serves[2].node.Replication().Ready() == nil
	})
	p.await("the first write", func() bool { return p.serves[1].node.Replication().FirstWriteWait() == nil })
	x.readsWithoutAWrite()
	x.goesOn()
	x.kept()
	x.remembers(before)
}

// readsWithoutAWrite: a client that only reads gets what was there. The write that C makes for it changes the ctime of the root alone.
func (x *activated) readsWithoutAWrite() {
	x.t.Helper()
	p, look := x.p, func() (*fsapi.Attr, error) {
		r, err := x.p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Getattr, Object: x.p.root(2)})
		if err == nil && r.Code != fsapi.OK {
			err = r.Code
		}
		return r.Attr, err
	}
	var now *fsapi.Attr
	p.await("a read behind V1 without a write", func() (ok bool) { a, err := look(); now = a; return err == nil })
	was := *x.root
	was.Ctime, was.Revision = now.Ctime, now.Revision
	if *now != was {
		x.t.Errorf("the root is %+v, and it was %+v", *now, *x.root)
	}
	for _, name := range []string{"of1", "of2"} {
		if p.reads(2, name) == "" {
			x.t.Errorf("%s is empty", name)
		}
	}
}

// B or C starts again behind V1: the first version says that it waits for another takeover.
func TestProofServeAfterARestart(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	x.serves(2)
	x.serves(1) // nobody writes: a view that published anything holds its process (Busy), and this one is the test's
	for _, m := range []int{1, 2} {
		x.waitsAfterARestart(m)
	}
}

// refuses: no other way than the exact ask makes a node serve, and each wrong one leaves it as it was.
func (x *activated) refuses() {
	x.t.Helper()
	other := record.Hash{0xee}
	for name, edit := range map[string]func(*normalnode.ActivatedSuccessor){
		"attempt": func(s *normalnode.ActivatedSuccessor) { s.Attempt = uuidN(61); s.Activation.Attempt = uuidN(61) },
		"hash":    func(s *normalnode.ActivatedSuccessor) { s.Hash = other },
		"predecessor": func(s *normalnode.ActivatedSuccessor) {
			s.Predecessor = other
			s.Activation.Lineage = []record.Hash{other}
		},
		"activation revision": func(s *normalnode.ActivatedSuccessor) { s.Activation.Revision++ },
		"activated manifest":  func(s *normalnode.ActivatedSuccessor) { s.Activation.Manifest = other },
		"activated partner":   func(s *normalnode.ActivatedSuccessor) { s.Activation.Partner.Incarnation = uuidN(62) },
		"survey":              func(s *normalnode.ActivatedSuccessor) { s.Survey = other },
		"view":                func(s *normalnode.ActivatedSuccessor) { s.View = other },
		"last slot":           func(s *normalnode.ActivatedSuccessor) { s.Through++ },
		"recovery":            func(s *normalnode.ActivatedSuccessor) { s.Recovery.Sequence-- },
		"manifest":            func(s *normalnode.ActivatedSuccessor) { s.Manifest = s.Recovery },
		"authority": func(s *normalnode.ActivatedSuccessor) {
			s.Authority.RegistryRevision++
			s.Hash = hashOfAuthority(x.t, s.Authority)
			s.Activation.Authority = s.Hash
		},
	} {
		s := x.asks[1]
		edit(&s)
		if got, err := x.server(1).ServeSuccessor(x.t.Context(), s); err == nil || errors.Is(err, normalnode.ErrServeWaits) || got != (normalnode.Served{}) {
			x.t.Errorf("another %s: %+v, %v", name, got, err)
		} else {
			x.t.Logf("another %s: %v", name, err)
		}
	}
	if _, hash, ok := x.p.serves[1].node.Replication().InstalledAuthority(); !ok || hash != x.hash {
		x.t.Errorf("a refused ask changed the authority to %x, %v", hash, ok)
	}
}

// byTheFile: a node that runs without an authority does not take the successor from the authority file either.
func (x *activated) byTheFile(m int) {
	x.t.Helper()
	name := x.p.configs[m].AllOriginAuthority
	old, err := os.ReadFile(name)
	if err != nil {
		x.t.Fatal(err)
	}
	raw, err := record.EncodeNormalAuthority(x.asks[m].Authority)
	if err != nil {
		x.t.Fatal(err)
	}
	for i, content := range [][]byte{raw, old} {
		if err := os.WriteFile(name, content, 0o600); err != nil {
			x.t.Fatal(err)
		}
		if ok, err := x.p.serves[m].node.InstallAuthority(); i == 0 && err == nil {
			x.t.Errorf("the successor is installed by its file: %v", ok)
		} else if i == 0 {
			x.t.Logf("by its file: %v", err)
		}
	}
}

// committed are the IDs of the writes in the cut that the successor begins with.
func (x *activated) committed() (ids []record.UUID) {
	x.t.Helper()
	both := x.same(1, 2)
	grants, err := nextview.FromDisks(both.Disks)
	if err != nil {
		x.t.Fatal(err)
	}
	d, err := survey.Decide(both.Attempt(x.auth, x.promise), both.Reports)
	if err != nil || !d.Ready() {
		x.t.Fatalf("no cut: %v", err)
	}
	for _, s := range d.Cut {
		raw, _ := grants.Grant(s.Grant)
		f, err := record.DecodeNormal(raw)
		if err != nil {
			x.t.Fatal(err)
		}
		if s.Outcome == selection.OutcomeCommit {
			ids = append(ids, f.Payload.(record.NormalGrant).Operation)
		}
	}
	return ids
}

// remembers: both nodes give the same answer to each write of the old authority, and none for an ID that nobody had.
func (x *activated) remembers(ids []record.UUID) {
	x.t.Helper()
	for _, id := range ids {
		b, okB, errB := x.p.serves[1].node.EarlierAnswer(x.t.Context(), id)
		c, okC, errC := x.p.serves[2].node.EarlierAnswer(x.t.Context(), id)
		if errB != nil || errC != nil || !okB || !okC || !reflect.DeepEqual(b, c) || b.NoEffect {
			x.t.Fatalf("operation %s: %+v, %v, %v and %+v, %v, %v", id, b, okB, errB, c, okC, errC)
		}
	}
	if a, ok, err := x.p.serves[2].node.EarlierAnswer(x.t.Context(), uuidN(200)); ok || err != nil {
		x.t.Errorf("an ID that nobody had: %+v, %v", a, err)
	}
	x.t.Logf("%d earlier writes have their answer", len(ids))
}

// waitsAfterARestart: the authority names the launch that ended, so the next one serves neither the old authority nor this one.
func (x *activated) waitsAfterARestart(m int) {
	x.t.Helper()
	x.p.stopOne(m)
	x.p.starts(m)
	if _, err := x.server(m).ServeSuccessor(x.t.Context(), x.asks[m]); !errors.Is(err, normalnode.ErrSuccessorLaunch) {
		x.t.Errorf("daemon %d after a restart: %v", m, err)
	}
	node := x.p.serves[m].node
	if err := node.Client().Dispatch(x.t.Context(), fsapi.NewRequest(clientRoot), createCommand(fsapi.ObjectID{Home: uuidN(7), Allocation: uuidN(9)}, "late")); err == nil {
		x.t.Errorf("daemon %d takes a call after a restart", m)
	}
	if st := x.p.serves[m].etcdGate.keeper.Status(); node.Replication().Installed() || st.State == etcdgate.Open {
		x.t.Errorf("daemon %d serves after a restart: %+v", m, st)
	}
	x.byTheFile(m)
}

// kept: the files are there with the last write that their client was told of, or a later one that it was not told of. The clients may go
// on meanwhile, so what a file must have at least is taken before it is read.
func (x *activated) kept() {
	x.t.Helper()
	p := x.p
	newest := func(m int, is func(*proofCall) bool) int {
		p.mu.Lock()
		defer p.mu.Unlock()
		for i, c := range slices.Backward(p.calls) {
			if c.node == m && is(c) {
				return i
			}
		}
		return -1
	}
	for m := 1; m < len(p.serves); m++ {
		least := newest(m, func(c *proofCall) bool { return c.done })
		if m == 3 && least < 0 { // D had no client
			continue
		}
		got := p.reads(2, "of"+itoa(m))
		if last := newest(m, func(c *proofCall) bool { return c.data == got }); last < 0 || last < least {
			x.t.Errorf("the file of daemon %d has %q, and write %d was acknowledged", m, got, least)
		}
	}
}

func (x *activated) goesOn() {
	x.t.Helper()
	x.writes("new")
}

func (x *activated) writes(name string) {
	x.t.Helper()
	p := x.p
	file := p.must(2, createCommand(p.root(2), name)).Attr.Object
	for i := range 20 {
		p.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(i))})
	}
	if got := p.reads(2, name); got != "write 19" {
		x.t.Errorf("the new file has %q", got)
	}
	if _, err := p.call(1, clientRoot, createCommand(p.root(1), "at A")); !errors.Is(err, fsapi.Unsupported) || strings.Contains(err.Error(), "ready") {
		x.t.Errorf("a client of the sequencer: %v", err)
	}
}

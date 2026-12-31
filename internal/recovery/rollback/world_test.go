package rollback

import (
	"bytes"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/nextview/nextviewtest"
)

func id(last byte) record.UUID { return record.UUID{0: 1, 6: 0x40, 8: 0x80, 15: last} }

const cutSlot = 7

// world is a volume whose three daemons are down, three new ones that wait, and an etcd in memory. Its directories do what their commands will do,
// and refuse what they have to.
type world struct {
	t       *testing.T
	memory  *coord.Memory
	etcd    *coord.MemoryClient
	set     record.NormalAuthority
	view    *nextview.View
	checked Checked
	old     []*oldDirectory
	fresh   [3]*newNode
	daemons Daemons
	in      PlanInput
	dir     string // of the run
	begun   byte   // how often it began again
}

type oldDirectory struct {
	statement     Statement
	shut, retired record.UUID // by whom
	gone          bool        // its disk is lost
}

type newNode struct {
	launch record.Launch
	has    map[Step][]byte
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func wants(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func hashOf(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	return must[record.Hash](t)(record.NormalAuthorityHash(a))
}

func bytesOf(t *testing.T, a record.NormalAuthority) []byte {
	t.Helper()
	return must[[]byte](t)(record.EncodeNormalAuthority(a))
}

func newWorld(t *testing.T) *world {
	t.Helper()
	nodes := []record.UUID{id(2), id(3), id(4)}
	w := &world{t: t, dir: filepath.Join(t.TempDir(), "run")}
	w.set = record.NormalAuthority{Cluster: id(1), Registry: id(8), RegistryRevision: 1, RecoveryGeneration: id(6), Closure: id(90), ManifestVersion: 1, ManifestSHA256: record.SettingsManifest(true), Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: id(5), Generation: id(6), Configuration: id(7), Epoch: 1, Replicas: nodes}},
		Sequencer: record.Launch{Node: nodes[0], Incarnation: id(31)}, OwnerPartner: record.Launch{Node: nodes[1], Incarnation: id(32)}, FenceLineage: []record.Hash{{1}}}
	w.view = nextviewtest.View(t, w.set, cutSlot)
	w.memory = must[*coord.Memory](t)(coord.NewMemory(id(1)))
	w.etcd = must[*coord.MemoryClient](t)(w.memory.Connect(coord.Operator))
	controller := must[*coord.MemoryClient](t)(w.memory.Connect(coord.Controller))
	history := cluster.History{Generation: id(6), Configuration: id(7), Epoch: 1, CoordinatorTerm: 1}
	p := coord.Policy{Format: 1, Mode: coord.Normal, Registry: cluster.Config{Cluster: id(1), Revision: 1,
		Volumes: []cluster.Volume{{ID: id(5), History: history, Members: []cluster.Member{{Node: nodes[0], Role: cluster.Primary}, {Node: nodes[1], Role: cluster.Sync}, {Node: nodes[2], Role: cluster.Async}}}}}}
	for i, n := range nodes {
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	must[coord.Observation](t)(coord.RegisterFirst(t.Context(), w.etcd.Client, controller.Client, p, coord.First{Volume: id(5), History: history, Authority: hexOf(hashOf(t, w.set)), Lineage: []string{hexOf(record.Hash{1})},
		Sequencer: coord.Launch(w.set.Sequencer), Partner: coord.Launch(w.set.OwnerPartner)}))
	stream := record.OriginStream{Cluster: id(1), Volume: id(5), Generation: id(6), Configuration: id(7), Epoch: 1, Origin: nodes[0], Journal: id(5)}
	for i, n := range nodes {
		last := record.NormalRef{Stream: stream, Sequence: 40, Creator: w.set.Sequencer, Kind: record.NormalSelectionKind, SHA256: record.Hash{40}}
		w.old = append(w.old, &oldDirectory{statement: Statement{Cluster: id(1), Node: n, Launches: []record.UUID{id(31 + byte(i))}, Authorities: [][]byte{bytesOf(t, w.set)},
			Streams: []StatedStream{{Stream: stream, Copy: i > 0, Last: &last}}, Generations: []record.UUID{id(6)}, Slots: []StatedSlot{{hashOf(t, w.set), 12}}, Epoch: 1, Committed: []record.Hash{hashOf(t, w.set)}, Files: record.Hash{0xf0, byte(i)}}})
	}
	_, cut := w.view.Through()
	w.checked = Checked{Whole: true, Cluster: id(1), Closure: id(90), Set: id(70), SetDigest: record.Hash{0x5e}, Checkpoint: record.Hash{0xc4}, Cut: record.NormalCut{Volume: id(5), Selected: *cut},
		Sources: []record.SourceCut{{Stream: stream, Through: 20}}, View: w.view.Digest()}
	w.daemon(id(50), 41)
	w.in = w.input(id(60))
	return w
}

// daemon starts three new ones, with the recovery generation g. Their launches are of incarnation and the two behind it.
func (w *world) daemon(g record.UUID, incarnation byte) {
	w.daemons = Daemons{Cluster: id(1), Volume: id(5), Generation: g, RegistryRevision: 1, NamelessEnd: true, Restored: true}
	for i := range w.fresh {
		w.daemons.Launches[i] = record.Launch{Node: w.set.Admitted[i], Incarnation: id(incarnation + byte(i))}
		w.fresh[i] = &newNode{launch: w.daemons.Launches[i], has: map[Step][]byte{}}
	}
}

// input is a plan of the statements of now, which the check of the set saw too.
func (w *world) input(transition record.UUID, supersedes ...record.UUID) PlanInput {
	in := PlanInput{View: w.view, Checked: w.checked, New: w.daemons, Supersedes: supersedes, Transition: transition, Now: time.Unix(1_800_000_000, 0).UTC()}
	in.Checked.Statements = nil
	for _, d := range w.old {
		s := d.statement
		if d.shut != (record.UUID{}) && !d.gone {
			s.Shut = append(s.Shut, d.shut)
		}
		in.Statements = append(in.Statements, s)
		in.Checked.Statements = append(in.Checked.Statements, must[record.Hash](w.t)(s.Whole()))
	}
	return in
}

func (w *world) approved(in PlanInput) Approved {
	w.t.Helper()
	p := must[Planned](w.t)(MakePlan(w.t.Context(), w.etcd, in))
	s := must[Summary](w.t)(Summarize(p))
	return Approved{Planned: p, View: w.view, Approval: must[[]byte](w.t)(Approve(p, s.Confirm, admin.Peer{UID: 1, GID: 2}, [32]byte{9}))}
}

// does is the command that an order is for.
func (w *world) does(name string) []byte {
	w.t.Helper()
	raw := must[[]byte](w.t)(os.ReadFile(name))
	o := must[Order](w.t)(DecodeOrder(raw))
	a := Answer{Order: sum(raw), Step: o.Step, Node: o.Node, By: o.Transition}
	if o.Step == StepShut || o.Step == StepRetire {
		i := slices.IndexFunc(w.old, func(d *oldDirectory) bool { return must[record.Hash](w.t)(d.statement.Digest()) == o.Statement })
		if i < 0 || w.old[i].statement.Node != o.Node || w.old[i].gone {
			w.t.Fatalf("%s is for no directory", name)
		}
		d, by := w.old[i], &w.old[i].shut
		if o.Step == StepRetire {
			if d.shut == (record.UUID{}) {
				w.t.Fatal("retired and not shut")
			}
			if s, err := DecodeStart(o.Start); err != nil || len(s.Predecessors) == 0 {
				w.t.Fatal(err)
			}
			by = &d.retired
		}
		if *by == (record.UUID{}) {
			*by = o.Transition
		} else if *by != o.Transition && !slices.Contains(o.Supersedes, *by) {
			w.t.Fatalf("a directory of transition %s got an order of %s", *by, o.Transition)
		}
		a.By = *by
		a.What = sum(append([]byte(o.Step), a.By[:]...))
		return must[[]byte](w.t)(a.Encode())
	}
	i := slices.IndexFunc(w.fresh[:], func(n *newNode) bool { return n.launch == record.Launch{Node: o.Node, Incarnation: o.Incarnation} })
	if i < 0 {
		w.t.Fatalf("%s is for no new daemon", name)
	}
	n := w.fresh[i]
	put := func(raw []byte) {
		if had, ok := n.has[o.Step]; ok && !bytes.Equal(had, raw) {
			w.t.Fatalf("node %d gets another %s", i, o.Step)
		}
		n.has[o.Step], a.What = raw, sum(raw)
	}
	switch o.Step {
	case StepView:
		next := must[record.NormalAuthority](w.t)(record.DecodeNormalAuthority(o.Authority))
		var base bytes.Buffer
		if err := w.view.WriteBase(&base, hashOf(w.t, next)); err != nil || o.View != w.view.Digest() {
			w.t.Fatal(err)
		}
		put(base.Bytes())
	case StepRecord:
		put(o.Start)
	case StepAuthority:
		for _, d := range w.old {
			if d.retired == (record.UUID{}) && !d.gone {
				w.t.Fatal("an authority before all old promises are retired")
			}
		}
		put(o.Authority)
	}
	return must[[]byte](w.t)(a.Encode())
}

// goes calls rollback-run once.
func (w *world) goes(a Approved, at func(string) error, answers ...[]byte) (p Progress, err error) {
	w.t.Helper()
	r, err := open(w.t.Context(), w.dir, a, w.etcd, at)
	if err != nil {
		return p, err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	return r.Go(w.t.Context(), answers...)
}

// ends carries the orders and the answers until etcd names the authority, or until something is wrong.
func (w *world) ends(a Approved, at func(string) error) (Progress, error) {
	w.t.Helper()
	var answers [][]byte
	for range 10 {
		p, err := w.goes(a, at, answers...)
		if err != nil || p.Committed {
			return p, err
		}
		if answers = nil; len(p.Waits) == 0 {
			w.t.Fatalf("it waits for nothing: %+v", p)
		}
		for _, x := range p.Waits {
			answers = append(answers, w.does(x.Order))
		}
	}
	w.t.Fatal("it does not come to an end")
	return Progress{}, nil
}

// over: etcd names the authority of a, each old directory is shut and retired, and each new node has the files.
func (w *world) over(a Approved) {
	w.t.Helper()
	b := must[*bound](w.t)(bind(a.Plan, a.Terms, a.View))
	active := must[coord.ActivationRecord](w.t)(w.etcd.GetActivation(w.t.Context(), id(5))).Activation
	policy := must[coord.Snapshot](w.t)(w.etcd.GetPolicy(w.t.Context())).Policy
	if active.Authority != hexOf(b.hash) || policy.LossHold != nil || policy.Registry.Volumes[0].History.Epoch != b.Terms.Epoch || record.Launch(active.Sequencer) != w.fresh[0].launch {
		w.t.Fatalf("etcd: %+v, %+v", active, policy)
	}
	for i, d := range w.old {
		if !d.gone && (d.shut == (record.UUID{}) || d.retired == (record.UUID{})) {
			w.t.Fatalf("directory %d: %+v", i, d)
		}
	}
	for i, n := range w.fresh {
		if !bytes.Equal(n.has[StepAuthority], bytesOf(w.t, b.next)) || i < 2 && (len(n.has[StepView]) == 0 || len(n.has[StepRecord]) == 0) {
			w.t.Fatalf("new node %d has not all files", i)
		}
	}
	start := must[Start](w.t)(DecodeStart(w.fresh[0].has[StepRecord]))
	if r, err := start.Verify(b.next, w.view); err != nil || r.Plan != b.digest || r.Transition != b.Terms.Transition {
		w.t.Fatalf("the record: %+v, %v", r, err)
	}
}

func lossOf(t *testing.T, a Approved) loss.Plan {
	t.Helper()
	return must[loss.Plan](t)(loss.DecodePlan(a.Plan))
}

func newOtherView(t *testing.T, w *world) *nextview.View {
	t.Helper()
	return nextviewtest.View(t, w.set, cutSlot+1)
}

// stopsAt gives the run up at a point of it, or when it waits for the answers of a step.
func (w *world) stopsAt(a Approved, stop string) {
	w.t.Helper()
	given := errors.New("given up")
	var answers [][]byte
	for {
		p, err := w.goes(a, func(point string) error {
			if point == stop {
				return given
			}
			return nil
		}, answers...)
		if errors.Is(err, given) || err == nil && len(p.Waits) > 0 && string(p.Waits[0].Step) == stop {
			return
		}
		if err != nil || p.Committed {
			w.t.Fatalf("%+v, %v", p, err)
		}
		answers = nil
		for _, x := range p.Waits {
			answers = append(answers, w.does(x.Order))
		}
	}
}

// abandons makes old directories of the new ones, and starts three other daemons.
func (w *world) abandons() {
	for _, n := range w.fresh {
		s := Statement{Cluster: id(1), Node: n.launch.Node, Launches: []record.UUID{n.launch.Incarnation}, Generations: []record.UUID{w.daemons.Generation}, Files: sum(n.launch.Incarnation[:])}
		if raw := n.has[StepAuthority]; raw != nil {
			s.Authorities = [][]byte{raw}
		}
		w.old = append(w.old, &oldDirectory{statement: s})
	}
	w.begun++
	w.daemon(id(50+w.begun), 41+3*w.begun)
}

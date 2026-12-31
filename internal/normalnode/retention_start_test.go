package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// cutWorld is a startsWorld with small instances whose nodes trim below the agreed starts, with the real trim over
// their disks. The frames that go are kept aside, so that each recovery can be held against the full replay.
type cutWorld struct {
	*startsWorld
	senders [roles]*delivery.Sender
	of      [roles]*catchUpRound // the round that the sender is of
	was     [roles]map[string][]byte
	pins    []retention.Pin // of a survey
	silent  int             // a node whose receiver checkpoints nobody hears, or -1
	writes  int
}

func newCutWorld(t *testing.T, seed uint64, loss vfs.LossMode) *cutWorld {
	t.Helper()
	return newCutWorldWith(t, seed, loss, shortInstances)
}

func newCutWorldWith(t *testing.T, seed uint64, loss vfs.LossMode, limits func(*RoleConfig)) *cutWorld {
	t.Helper()
	w := &cutWorld{silent: -1}
	w.startsWorld = newStartsWorldOver(newPowerWorldWith(t, seed, loss, limits), seed, func(int, *startsConfig) {})
	w.options = func(m int, o *CatchUpOptions) {
		o.Retention = &CatchUpRetention{Leases: &startLeaser{starts: w.stores[m], holds: gcNoHolds{}, survey: w.survey}}
	}
	w.hide = func(e *runEvidence) {
		e.Takeovers = w.takeovers
		for _, s := range w.stores {
			e.Starts = append(e.Starts, s)
		}
	}
	for i := range w.was {
		w.was[i] = map[string][]byte{}
	}
	return w
}

func (w *cutWorld) survey(context.Context, record.UUID) ([]retention.Pin, []retention.Category, error) {
	return w.pins, restSurveyed(), nil
}

// restSurveyed are the categories that a start says nothing of.
func restSurveyed() []retention.Category {
	return slices.DeleteFunc(allSurveyed(), func(c retention.Category) bool {
		return slices.Contains([]retention.Category{retention.CategoryCheckpoint, retention.CategoryHome, retention.CategoryTransaction, retention.CategoryResult}, c)
	})
}

// peer is the connection of one node to another, without a network.
type cutPeer struct {
	w        *cutWorld
	from, to int
}

func (p cutPeer) Need(_ context.Context, s record.OriginStream) (delivery.Progress, error) {
	r := p.w.svc[p.to].current()
	if r == nil || p.to == p.w.silent {
		return delivery.Progress{}, ErrNotReady
	}
	for _, c := range p.w.confirmed(p.to) {
		if c.Stream == s {
			return delivery.Progress{Checkpoint: c.Frame, Received: c.Last.Sequence}, nil
		}
	}
	return delivery.Progress{}, nil
}

func (p cutPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	if _, err := p.w.svc[p.to].ingest(ctx, p.w.nodes[p.from].launch.Node, frame); err != nil {
		return delivery.Progress{}, err
	}
	return p.Need(ctx, ref.Stream)
}

func (cutPeer) Close() error { return nil }

// confirmed are the durable receiver checkpoints of a node.
func (w *cutWorld) confirmed(m int) []receiver.Checkpoint {
	c, err := w.svc[m].current().receiver.Checkpoints()
	if err != nil {
		return nil
	}
	return c
}

// trim is one round of trims of node m, after it heard what the others confirmed. It returns the first error of a stream.
func (w *cutWorld) trim(m int) error {
	w.t.Helper()
	ctx, svc := w.t.Context(), w.svc[m]
	r := svc.current()
	if r == nil || r.trims == nil {
		return fmt.Errorf("node %d trims nothing: %v", m, r)
	}
	if w.of[m] != r {
		s, err := delivery.NewSender(delivery.SenderConfig{Self: svc.self, Volume: r.volume.Volume, Replicas: r.replicas, Held: r.held(), Credits: svc.roles.Budget,
			Dial: func(_ context.Context, l record.Launch) (delivery.Peer, error) {
				to := slices.IndexFunc(w.nodes[:], func(n *simNode) bool { return n.launch == l })
				return cutPeer{w, m, to}, nil
			}})
		if err != nil {
			w.t.Fatal(err)
		}
		w.of[m], w.senders[m], r.trims.sender = r, s, s
	}
	w.aside(m)
	if _, err := w.senders[m].Pass(ctx); err != nil {
		return err
	}
	for i, n := range w.nodes {
		if i == m || i == w.silent {
			continue
		}
		for _, c := range w.confirmed(i) {
			if err := svc.transport.table.take(n.launch, sim.UUID(1, "a session"), c.Frame); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	svc.trimAll(ctx)
	for _, o := range svc.RetentionObservation() {
		if o.Err != nil && !errors.Is(o.Err, retention.ErrNotDischarged) {
			return fmt.Errorf("journal %s of node %s: %w", o.Stream.Journal, o.Stream.Origin, o.Err)
		}
	}
	return nil
}

// aside keeps every frame and seal that the disk of m has now.
func (w *cutWorld) aside(m int) {
	w.t.Helper()
	w.files(w.disksOf(m), ".", func(name string) bool {
		return w.was[m][name] == nil && (strings.HasSuffix(name, ".hfsn") || strings.HasSuffix(name, ".seal")) && !strings.HasPrefix(name, segment.OriginSpool)
	}, func(name string, raw []byte) { w.was[m][name] = raw })
}

func (w *cutWorld) disksOf(m int) *vfs.Simulator { return w.powerWorld.disks[m] }

func (w *cutWorld) files(disk *vfs.Simulator, dir string, of func(name string) bool, each func(name string, raw []byte)) {
	w.t.Helper()
	ctx := w.t.Context()
	entries, err := readEntries(ctx, disk, dir)
	if err != nil {
		w.t.Fatal(dir, err)
	}
	for _, e := range entries {
		name := strings.TrimPrefix(dir+"/"+e.Name, "./")
		if e.Info.Mode.IsDir() {
			w.files(disk, name, of, each)
			continue
		}
		if !of(name) {
			continue
		}
		f, err := disk.Open(ctx, name, os.O_RDONLY, 0)
		if err != nil {
			w.t.Fatal(err)
		}
		raw := make([]byte, e.Info.Size)
		if _, err := f.ReadAt(ctx, raw, 0); err != nil && len(raw) > 0 {
			w.t.Fatal(err)
		}
		_ = f.Close()
		each(name, raw)
	}
}

// untrimmed is the disk of m as if nobody had trimmed it.
func (w *cutWorld) untrimmed(m int) *vfs.Simulator {
	w.t.Helper()
	d, err := vfs.NewSimulator(vfs.Config{Seed: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	all := maps.Clone(w.was[m])
	w.files(w.disksOf(m), ".", func(name string) bool {
		return !strings.HasSuffix(name, ".anchor") && !strings.HasPrefix(name, segment.OriginSpool) && !strings.HasPrefix(name, reclaimDirectory)
	}, func(name string, raw []byte) { all[name] = raw })
	for name, raw := range all {
		for i := range name {
			if name[i] == '/' {
				_ = d.Mkdir(w.t.Context(), name[:i], 0o700)
			}
		}
		f, err := d.Open(w.t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			w.t.Fatal(err)
		}
		if _, err := f.WriteAt(w.t.Context(), raw, 0); err != nil {
			w.t.Fatal(err)
		}
		_ = f.Close()
	}
	return d
}

// recovered is what A finds over the disks as they are, and whole over the untrimmed ones without a start.
func (w *cutWorld) recovered() (got, whole *runStart) {
	w.t.Helper()
	look5cOn(w.powerWorld)
	full := func(e *runEvidence) {
		e.Starts = nil
		for i := range e.Disks {
			e.Disks[i].Root = w.untrimmed(i)
		}
	}
	whole, err := w.find(full)
	if errors.Is(err, origintxn.ErrWaiting) { // B forgot what lies below a start, so its seal has no use without one: as if B had died
		whole, err = w.find(func(e *runEvidence) {
			full(e)
			e.Copies, e.Ended = nil, append(e.Ended, w.nodes[roleB].launch)
		})
	}
	if err == nil {
		got, err = w.find(func(*runEvidence) {})
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return got, whole
}

// recoveredFrom is what A finds after an outage.
func (w *cutWorld) recoveredFrom(o outage) (*runStart, error) {
	w.t.Helper()
	return w.find(func(e *runEvidence) {
		e.Starts = nil
		for i, d := range o.starts {
			s, err := keepstore.OpenStarts(w.t.Context(), d, "starts", keepstore.StartLimits{Images: w.images()})
			if err != nil {
				w.t.Fatal(o.what, err)
			}
			w.t.Cleanup(func() { _ = s.Close() })
			e.Starts, e.Disks[i].Root = append(e.Starts, s), o.disks[i]
		}
	})
}

// find recovers under the present authority from the evidence that edit changed.
func (w *cutWorld) find(edit func(*runEvidence)) (*runStart, error) {
	w.t.Helper()
	a := w.nodes[roleA].r.roles
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	tries(&e)
	edit(&e)
	return a.recoverRuns(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e)
}

// more is an answered write of C and one of A's own. The view of this world has room for about 20 of them.
func (w *cutWorld) more() {
	w.t.Helper()
	w.writes++
	w.write(fmt.Sprint("theirs ", w.writes), fmt.Sprint("own ", w.writes))
}

// gone is how many frames of the authority that runs node m has trimmed of each origin's journal.
func (w *cutWorld) gone(m int) map[int]uint64 {
	w.t.Helper()
	r, out := w.svc[m].current(), map[int]uint64{}
	at := func(s record.OriginStream, src *segment.OriginSource) {
		if as := src.Anchors(); len(as) > 0 {
			out[slices.IndexFunc(w.nodes[:], func(n *simNode) bool { return n.launch.Node == s.Origin })] = as[len(as)-1].First - 1
		}
	}
	at(r.own.Stream(), r.own.OriginSource)
	for _, s := range r.receiver.Copies() {
		src, err := r.receiver.Copy(s)
		if err != nil {
			w.t.Fatal(err)
		}
		at(s, src)
	}
	return out
}

// everyone knows that all agree on start at, or on a later one.
func (w *cutWorld) everyone(at keepstore.KeptStart) {
	w.t.Helper()
	w.until("word at each node that all agree", func() bool {
		return !slices.ContainsFunc(w.stores[:], func(s *keepstore.Starts) bool {
			k, ok := s.Agreed()
			return !ok || k.Authority != at.Authority || k.Serial < at.Serial
		})
	})
}

// known has n writes, and then a start with them of which each node knows that all agree on it.
func (w *cutWorld) known(n int) keepstore.KeptStart {
	w.t.Helper()
	for range n {
		w.more()
	}
	// The start is so far behind the last one that each journal has an instance to trim.
	w.rounds()
	ofC, last := w.svc[roleC].current().own.Stream(), uint64(0)
	one, ok := w.stores[roleA].Agreed()
	if !ok || one.Authority != review6bHash(w.t, w.authority) {
		one = keepstore.KeptStart{}
	} else if c := one.At(ofC); c != nil {
		last = c.Sequence
	}
	for c := one.At(ofC); c == nil || c.Sequence < last+6; c = one.At(ofC) {
		one = w.agreed(one.Serial)
	}
	w.more()
	w.agreed(one.Serial) // the others learn of one start with the question for the next
	w.everyone(one)
	return one
}

// While A runs, each node trims its own journal and its copies below the starts on which all agree. The authority goes
// on, makes starts behind that, and trims again. A recovery from what is left has the history of the full replay, and
// so has the next one.
func TestTheNodesTrimBelowTheAgreedStarts(t *testing.T) {
	w := newCutWorld(t, 690, vfs.Lose)
	w.serve()
	for life := range 2 {
		if !w.work(life + 1) {
			t.Fatal("dark")
		}
		w.known(4)
		w.trimmedAll(nil)
		before := w.gone(roleB)
		w.known(3)
		w.trimmedAll(before)
		w.stop2()
		w.cut(true)
		got, whole := w.recovered()
		sameHistory(t, fmt.Sprintf("life %d", life), got, whole)
		w.stop()
		w.serve()
	}
}

// trimmedAll lets every node trim until its own journal and its copies of A's and C's have lost
// more frames than before.
func (w *cutWorld) trimmedAll(before map[int]uint64) {
	w.t.Helper()
	tries := 0
	w.until("trim of each journal and copy", func() bool {
		if tries++; tries > 100 {
			for m := range w.nodes {
				at, _ := w.stores[m].Agreed()
				w.t.Logf("node %d: gone %v of more than %v, start %d", m, w.gone(m), before, at.Serial)
				for _, c := range at.Sources() {
					w.t.Logf("  %s through %d", c.Stream.Origin, c.Through)
				}
				for _, o := range w.svc[m].RetentionObservation() {
					w.t.Logf("  %s epoch %d: %d gone, %v", o.Stream.Origin, o.Stream.Epoch, o.Reclaimed, o.Err)
					for _, b := range o.Blocked {
						w.t.Logf("    %+v", b)
					}
				}
			}
			w.t.Fatal("too many trims")
		}
		done := true
		for m := range w.nodes {
			if err := w.trim(m); err != nil {
				w.t.Fatal(m, err)
			}
			g := w.gone(m)
			done = done && g[roleA] > before[roleA] && g[roleC] > before[roleC]
			done = done && (before == nil || g[roleB] > before[roleB]) // it takes B longer to fill an instance
		}
		return done
	})
}

// stop2 ends the services. The stores of starts stay open for the recovery.
func (w *cutWorld) stop2() {
	for _, svc := range w.svc {
		_ = svc.Close()
	}
}

// outage is what is left of the three nodes, and of their stores of starts, after the power went at one moment.
type outage struct {
	what   string
	whole  bool // no file is torn
	disks  [roles]*vfs.Simulator
	starts [roles]*vfs.Simulator
}

// left are the disks after the power of the nodes went now.
func (w *cutWorld) left(what string, seed uint64, loss vfs.LossMode, nodes ...int) outage {
	o := outage{what: what, whole: loss == vfs.Lose}
	for i := range o.disks {
		c := vfs.Config{Seed: seed + uint64(i), DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep}
		if slices.Contains(nodes, i) {
			if c.DataLoss, c.NamespaceLoss = loss, loss; loss == vfs.Tear {
				c.NamespaceLoss = vfs.Keep
			}
		}
		var err, serr error
		o.disks[i], err = w.disksOf(i).Crashed(c)
		o.starts[i], serr = w.disks[i].Crashed(c)
		if err := errors.Join(err, serr); err != nil {
			panic(err) // not on the test's goroutine
		}
	}
	return o
}

// The power goes before each sync of the trims of one node: before the release, between the release and the anchor,
// and between the unlinks. It is that node's power, or that of all three, and the disks lose, tear or keep at random
// what was not synced. The recovery has the history of the full replay each time, or waits by name for an operator if a
// frame was torn.
func TestPowerCutInATrimBelowAStart(t *testing.T) {
	for victim := range roles {
		t.Run(fmt.Sprintf("node %d", victim), func(t *testing.T) {
			t.Parallel()
			w := newCutWorld(t, 691, vfs.Lose)
			w.serve()
			if !w.work(1) {
				t.Fatal("dark")
			}
			w.known(4)
			var cuts []outage
			p := w.power[victim]
			p.mu.Lock()
			from := p.syncs
			p.each = func(sync int) {
				if n := sync - from; !testing.Short() || n%3 == 0 {
					loss := []vfs.LossMode{vfs.Tear, vfs.Random}[n%2]
					cuts = append(cuts, w.left(fmt.Sprintf("sync %d, lost", n), uint64(10*n), vfs.Lose, victim),
						w.left(fmt.Sprintf("sync %d, mode %d", n, loss), uint64(10*n), loss, [][]int{{victim}, {roleA, roleB, roleC}}[n/2%2]...))
				}
			}
			p.mu.Unlock()
			w.trimmedAll(nil)
			p.mu.Lock()
			p.each = nil
			p.mu.Unlock()
			w.stop2()
			w.cut(victim != roleA)
			w.afterEach(cuts, victim)
		})
	}
}

// afterEach recovers from each outage.
func (w *cutWorld) afterEach(cuts []outage, victim int) {
	w.t.Helper()
	_, whole := w.recovered()
	trimmed, refused := 0, 0
	for _, o := range cuts {
		got, err := w.recoveredFrom(o)
		if !o.whole && errors.Is(err, origintxn.ErrWaiting) && (strings.Contains(err.Error(), "was cut off") || strings.Contains(err.Error(), "not read whole")) {
			refused++ // the last write of a journal is garbled, or that of an own journal is cut off: an operator has to look
			continue
		}
		if err != nil {
			w.t.Errorf("%s: %v", o.what, err)
			continue
		}
		sameHistory(w.t, o.what, got, whole)
		if len(w.anchors(o.disks[victim])) > 0 {
			trimmed++
		}
	}
	w.t.Logf("%d outages, %d of them read behind an anchor, %d refused", len(cuts), trimmed, refused)
	if trimmed < len(cuts)/3 || trimmed+refused == len(cuts) || refused > len(cuts)/8 {
		w.t.Error("the outages are not all around a trim")
	}
}

// anchors are the anchors on a disk, which name what was trimmed there.
func (w *cutWorld) anchors(disk *vfs.Simulator) (names []string) {
	w.t.Helper()
	w.files(disk, ".", func(name string) bool {
		if strings.HasSuffix(name, ".anchor") {
			names = append(names, name)
		}
		return false
	}, nil)
	return names
}

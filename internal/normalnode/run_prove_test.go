package normalnode

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// provers are one startProver for each node, over the disks of the world. Each has all frames.
func (w *powerWorld) provers(d *takeoverDisks) (out [3]*startProver) {
	w.t.Helper()
	a := w.nodes[roleA].r.roles
	image, limits, base, err := a.captured(w.t.Context(), w.lineage[0])
	if err != nil {
		w.t.Fatal(err)
	}
	for i := range out {
		disk, err := vfs.NewSimulator(vfs.Config{Seed: uint64(i)}) //nolint:gosec // small
		if err != nil {
			w.t.Fatal(err)
		}
		s, err := keepstore.OpenStarts(w.t.Context(), disk, "starts", keepstore.StartLimits{Images: limits})
		if err != nil {
			w.t.Fatal(err)
		}
		out[i] = &startProver{takeovers: d, starts: s, first: fsservice.TransactionRecovery{
			Evidence: origintxn.RecoverInput{Baseline: base, OwnWrites: true, OthersWrites: true},
			Images:   []storage.Snapshot{image}, Limits: limits, MaxBytes: a.cfg.Limits.WithDefaults().MaxSnapshotBytes,
		}, frames: func(_ context.Context, a record.NormalAuthority, _ *origintxn.Start, _ uint64) (streamFrames, error) {
			own := slices.Clone(w.whileARuns().Journals)
			for i, j := range own {
				own[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
					ref, err := record.NormalReference(raw)
					return err != nil || ref.Stream.Epoch != a.Volumes[0].Epoch
				})
			}
			return streamFrames{journals: own}, nil
		}}
	}
	return out
}

// makeNext makes the next start behind the last one that p keeps, whoever else has that.
func (p *startProver) makeNext(ctx context.Context, a record.NormalAuthority) (madeStart, error, error) {
	last, _ := p.starts.Last()
	return p.make(ctx, a, last.Digest)
}

// A makes starts while it runs, and each other node proves them for itself, in order and later. After
// a takeover it goes on from the last start of the authority before, or, if the new A had one less than
// a node, from the one that all have. A recovery from the last start has what was answered.
func TestNodesProveTheStartsOfARunningAuthority(t *testing.T) {
	w := newPowerWorld(t, 651, vfs.Lose)
	look5cOn(w)
	d := newTakeoverDisks(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	p := w.provers(d)
	ctx := t.Context()
	if _, _, err := p[0].makeNext(ctx, w.authority); !errors.Is(err, startproof.ErrNoPlace) {
		t.Fatalf("a start of nothing: %v", err)
	}
	transactions := 0
	work := func(theirs, own string, transaction bool) {
		t.Helper()
		if _, effect := w.toldC(w.asksOfC(theirs)); !effect {
			t.Fatal("C's client was not answered")
		}
		if transaction {
			if transactions++; !w.work(transactions) {
				t.Fatal("no transaction")
			}
		}
		if err := w.published(w.asks(own), own); err != nil {
			t.Fatal(err)
		}
	}
	make := func(i int) madeStart {
		t.Helper()
		m, _, err := p[i].makeNext(ctx, w.authority)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	prove := func(i int, a record.NormalAuthority, m madeStart) {
		t.Helper()
		for range 2 { // again it is only looked up
			if got, err := p[i].prove(ctx, a, m); err != nil || got != m.Digest {
				t.Fatalf("node %d, slot %d: %x %v", i, m.Serial, got[:4], err)
			}
		}
	}
	first := w.authority
	work("five", "own", true)
	one := make(0)
	if _, _, err := p[0].makeNext(ctx, first); !errors.Is(err, startproof.ErrNoPlace) {
		t.Fatalf("a second start at one slot: %v", err)
	}
	prove(1, first, one)
	work("four", "last", true)
	two := make(0)
	if two.Base != one.Digest || two.Serial <= one.Serial {
		t.Fatalf("%+v behind %+v", two, one)
	}
	if _, err := p[2].prove(ctx, first, two); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "WAITING(start)") {
		t.Fatalf("a node that missed the first one: %v", err)
	}
	bad := one
	bad.Digest[0] ^= 1
	if got, err := p[2].prove(ctx, first, bad); !errors.Is(err, fsapi.Stale) || got != one.Digest {
		t.Fatalf("A says another digest: %x %v", got[:4], err)
	}
	if _, ok := p[2].starts.Digest(one.Authority, one.Serial); ok {
		t.Fatal("a start on which the nodes differ is kept")
	}
	prove(2, first, one)
	if _, err := p[2].prove(ctx, first, bad); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("A says another digest than the kept one: %v", err)
	}
	prove(2, first, two)
	prove(1, first, two)
	work("six", "more", false)
	three := make(0) // nobody else has it when A dies

	w.cut(true)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	second := w.authority
	if _, err := p[1].prove(ctx, second, two); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("a start of the authority before as one of this: %v", err)
	}
	prove(2, first, three) // C learns of it late
	work("seven", "after", true)
	four := make(1) // B is asked, as if it were A now
	if four.Base != two.Digest {
		t.Fatalf("%+v goes on from %x, not from %x", four, four.Base[:4], two.Digest[:4])
	}
	prove(0, second, four)
	prove(2, second, four)
	work("eight", "end", false)
	five := make(0)
	if five.Base != four.Digest {
		t.Fatal("the chain does not go on")
	}
	prove(1, second, five)
	prove(2, second, five)
	lost := *p[2]
	lost.takeovers = noTakeovers{}
	if _, _, err := lost.evidence(ctx, second, five.Authority, record.Hash{}, 0); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "WAITING(takeover)") {
		t.Fatalf("without what the second authority began from: %v", err)
	}

	// The recovery of the second authority may have begun at a start itself: then it is proven from there.
	x := lost
	x.takeovers = begunAt{d, two.Digest}
	in, _, err := x.evidence(ctx, second, four.Authority, two.Digest, 0)
	if err != nil {
		t.Fatal(err)
	}
	if s, _, err := startproof.Make(ctx, in, four.Serial); err != nil || s.Digest != four.Digest {
		t.Fatalf("behind a takeover that began at a start: %v", err)
	}
	if _, _, err := x.evidence(ctx, second, four.Authority, record.Hash{}, 0); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "WAITING(start)") {
		t.Fatalf("from the first baseline behind such a takeover: %v", err)
	}

	w.cut(true)
	w.recoversFrom(p[2].first, p[:], five.Digest)
}

// recoversFrom checks, with A and B dead, that the recovery from the last start of each prover has the
// images of the full replay.
func (w *powerWorld) recoversFrom(in fsservice.TransactionRecovery, all []*startProver, last record.Hash) {
	t := w.t
	t.Helper()
	in.Evidence = w.mixedInput()
	in.Retain = func(context.Context, []origintxn.Equivalent) error { return nil }
	want, err := fsservice.RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	for i, x := range all {
		start, images, ok, err := x.starts.Load(t.Context())
		if err != nil || !ok || start.Digest != last {
			t.Fatalf("node %d: %v %v", i, ok, err)
		}
		from := in
		from.Evidence.Start, from.Images = start, images
		got, err := fsservice.RecoverTransactions(t.Context(), from)
		if err != nil {
			t.Fatalf("node %d: %v", i, err)
		}
		a, b := storage.CopyImage(got.Images()[0].Image), storage.CopyImage(want.Images()[0].Image)
		a.Receipts, b.Receipts = nil, nil
		if !reflect.DeepEqual(a, b) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
			t.Fatalf("node %d: the successor begins from another history", i)
		}
	}
}

// The authority has only ordinary writes so far, of C and of A's own. There is a start among them, and
// the next one behind it, and the first session comes later. Whether A dies behind the first start,
// the second or the session, the recovery has the history of the full replay.
func TestStartsBeforeTheFirstSession(t *testing.T) {
	for life := range 3 {
		w := newPowerWorld(t, 656, vfs.Lose)
		look5cOn(w)
		if !w.begin() {
			t.Fatal("dark")
		}
		p := w.provers(newTakeoverDisks(w))
		var last madeStart
		step := func(theirs, own string) {
			t.Helper()
			w.asksOfC(theirs)
			if err := w.published(w.asks(own), own); err != nil {
				t.Fatal(err)
			}
			m, short, err := p[0].makeNext(t.Context(), w.authority)
			if err != nil || short != nil || m.Base != last.Digest {
				t.Fatalf("%+v: %v, %v", m, short, err)
			}
			if got, err := p[1].prove(t.Context(), w.authority, m); err != nil || got != m.Digest {
				t.Fatal(err)
			}
			last = m
		}
		step("five", "own")
		if life > 0 {
			step("four", "last")
		}
		if life > 1 && !w.work(1) {
			t.Fatal("dark")
		}
		if _, effect := w.toldC(w.asksOfC("more")); !effect {
			t.Fatal("C's client was not answered")
		}
		w.cut(true)
		w.recoversFrom(p[0].first, p[:2], last.Digest)
	}
}

// A start that is damaged on this disk is not what this node has proven any more.
func TestANodeDoesNotVouchForADamagedStart(t *testing.T) {
	w := newPowerWorld(t, 657, vfs.Lose)
	look5cOn(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	p := w.provers(newTakeoverDisks(w))
	m, _, err := p[0].makeNext(t.Context(), w.authority)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := vfs.NewSimulator(vfs.Config{Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	if p[1].starts, err = keepstore.OpenStarts(t.Context(), disk, "starts", keepstore.StartLimits{Images: p[1].first.Limits}); err != nil {
		t.Fatal(err)
	}
	if _, err := p[1].prove(t.Context(), w.authority, m); err != nil {
		t.Fatal(err)
	}
	entries, err := readEntries(t.Context(), disk, "starts/parts")
	if err != nil {
		t.Fatal(err)
	}
	gone := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name, ".payload") {
			gone++
			if err := disk.Unlink(t.Context(), "starts/parts/"+e.Name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, err := p[1].prove(t.Context(), w.authority, m); gone == 0 || !errors.Is(err, keepstore.ErrCorrupt) || got != (record.Hash{}) {
		t.Fatalf("%d payloads are gone: %x %v", gone, got[:4], err)
	}
}

// The bound of the frames holds beside that of the slots.
func TestAStartHasNotTooManyFrames(t *testing.T) {
	w := newPowerWorld(t, 658, vfs.Lose)
	look5cOn(w)
	if !w.begin() || !w.work(1) || !w.work(2) {
		t.Fatal("dark")
	}
	p := w.provers(newTakeoverDisks(w))
	p[0].frameLimit = 40
	for last := uint64(0); ; {
		m, short, err := p[0].makeNext(t.Context(), w.authority)
		if errors.Is(err, startproof.ErrNoPlace) && last > 0 {
			return
		}
		if err != nil || short != nil || m.Serial <= last {
			t.Fatalf("%+v: %v, %v", m, short, err)
		}
		s, _, _, err := p[0].starts.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		n := uint64(0)
		for _, c := range s.Checkpoint.Manifest.Sources {
			n += c.Through - c.Anchor + 1
		}
		if n > 40 {
			t.Fatalf("a start of %d frames", n)
		}
		last = m.Serial
	}
}

// An A that is far behind makes several starts, each at most so many slots behind the last one, and
// goes back from a slot inside a transaction to one that gives a start.
func TestAMakesSeveralStartsWhenItIsBehind(t *testing.T) {
	w := newPowerWorld(t, 652, vfs.Lose)
	look5cOn(w)
	if !w.begin() || !w.work(1) || !w.work(2) || !w.work(3) {
		t.Fatal("dark")
	}
	p := w.provers(newTakeoverDisks(w))
	p[0].slots = 11
	var starts []madeStart
	back := false
	for {
		m, _, err := p[0].makeNext(t.Context(), w.authority)
		if errors.Is(err, startproof.ErrNoPlace) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		below := uint64(0)
		if n := len(starts); n > 0 {
			below = starts[n-1].Serial
		}
		if m.Serial <= below || m.Serial > below+11 {
			t.Fatalf("slot %d behind %d", m.Serial, below)
		}
		back = back || m.Serial < below+11
		starts = append(starts, m)
		if got, err := p[1].prove(t.Context(), w.authority, m); err != nil || got != m.Digest {
			t.Fatalf("slot %d: %v", m.Serial, err)
		}
	}
	in := w.whileARuns()
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if top := newestSlot(in.Journals, hash); len(starts) < 3 || !back || starts[len(starts)-1].Serial != top {
		t.Fatalf("%d starts up to slot %d: %+v", len(starts), top, starts)
	}
}

type begunAt struct {
	*takeoverDisks
	start record.Hash
}

func (b begunAt) Load(ctx context.Context, a record.Hash) (origintxn.Takeover, bool, error) {
	t, ok, err := b.takeoverDisks.Load(ctx, a)
	t.Start, t.Baseline = b.start, record.Hash{}
	return t, ok, err
}

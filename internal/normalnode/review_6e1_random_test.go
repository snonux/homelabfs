package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 6e1. A begun world whose trims are drawn at random, and which keeps beside the disks what
// they took away, so that the full replay can be asked at every takeover, also after several.
type review6e1World struct {
	*begunWorld
	rng   *rand.Rand
	gone  [roles]map[string][]byte
	n     int                    // turns
	keeps []origintxn.Equivalent // what the last full replay would keep
	kept  []origintxn.Equivalent // what the full replays kept
}

func newReview6e1World(t *testing.T, seed uint64) *review6e1World {
	t.Helper()
	w := &review6e1World{begunWorld: review6e1Begun(t, seed, []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random}[seed%4]), rng: rand.New(rand.NewPCG(seed, 61))} //nolint:gosec // a test
	for i := range w.gone {
		w.gone[i] = map[string][]byte{}
	}
	return w
}

// review6e1Begun is newBegunWorld on disks that lose otherwise what was not synced.
func review6e1Begun(t *testing.T, seed uint64, loss vfs.LossMode) *begunWorld {
	t.Helper()
	w := &begunWorld{powerWorld: newPowerWorldWith(t, seed, loss, func(c *RoleConfig) {
		shortInstances(c)
		c.holds = func(context.Context, []record.NormalRef) error { return nil } // B's disk gets its copy at the end of a life
	}), given: []int{0, 1, 2}}
	look5cOn(w.powerWorld)
	w.d = newTakeoverDisks(w.powerWorld)
	if !w.begin() {
		t.Fatal("dark")
	}
	w.p = w.provers(w.d)
	for _, p := range w.p {
		p.frames = w.ofRunning
	}
	w.hide = func(e *runEvidence) {
		e.Takeovers = w.d
		for _, i := range w.given {
			e.Starts = append(e.Starts, w.p[i].starts)
		}
	}
	return w
}

func (w *review6e1World) some(n int) bool { return w.rng.IntN(n) == 0 }

// files are all files of a disk below dir.
func (w *review6e1World) files(disk *vfs.Simulator, dir string, each func(name string, raw []byte)) {
	w.t.Helper()
	ctx := w.t.Context()
	entries, err := readEntries(ctx, disk, dir)
	if err != nil {
		w.t.Fatal(dir, err)
	}
	for _, e := range entries {
		name := strings.TrimPrefix(dir+"/"+e.Name, "./")
		if e.Info.Mode.IsDir() {
			w.files(disk, name, each)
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

// untrimmed is the disk of role as if nobody had trimmed it.
func (w *review6e1World) untrimmed(role int) *vfs.Simulator {
	w.t.Helper()
	d, err := vfs.NewSimulator(vfs.Config{Seed: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	put := func(name string, raw []byte) {
		if strings.HasSuffix(name, ".anchor") {
			return
		}
		for i := range name {
			if name[i] == '/' {
				_ = d.Mkdir(w.t.Context(), name[:i], 0o700)
			}
		}
		w.put(d, name, raw)
	}
	w.files(w.disks[role], ".", put)
	for name, raw := range w.gone[role] {
		if _, err := d.Stat(w.t.Context(), name); err != nil { // else a power cut brought it back
			put(name, raw)
		}
	}
	return d
}

// full is the replay from the first baseline over the disks as if nobody had trimmed them.
func (w *review6e1World) full(edit ...func(*runEvidence)) (*runStart, error) {
	var kept []origintxn.Equivalent
	s, err := w.recovered(func(e *runEvidence) {
		e.Starts, e.Takeovers, e.Copies = nil, nil, append(slices.Clone(w.kept), w.sealed...)
		e.Keep = func(_ context.Context, c []origintxn.Equivalent) error {
			kept = append(kept, c...)
			return nil
		}
		for i := range e.Disks {
			e.Disks[i].Root = w.untrimmed(i)
		}
		for _, f := range edit {
			f(e)
		}
	})
	w.keeps = kept
	return s, err
}

func (w *review6e1World) unlink(role int, name string, raw []byte) {
	w.t.Helper()
	w.gone[role][name] = raw
	if err := w.disks[role].Unlink(w.t.Context(), name); err != nil {
		w.t.Fatal(err)
	}
}

func fileNumber(name string) uint64 {
	base := name[strings.LastIndex(name, "/")+1:]
	n, _ := strconv.ParseUint(base[1:21], 10, 64)
	return n
}

// trimSome trims whole instances of dir on the disk of role that end below through, as many as the draw says, in
// the order of retention.Trim, and lets the power go somewhere in it.
func (w *review6e1World) trimSome(role int, dir string, stream record.OriginStream, through uint64) {
	w.t.Helper()
	frames, seals := map[uint64][]byte{}, map[uint64][]byte{}
	anchored := uint64(0)
	w.files(w.disks[role], dir, func(name string, raw []byte) {
		if strings.HasSuffix(name, ".anchor") {
			anchored = max(anchored, fileNumber(name)-1)
		} else if strings.HasSuffix(name, ".seal") {
			seals[fileNumber(name)] = raw
		} else if strings.HasSuffix(name, ".hfsn") {
			frames[fileNumber(name)] = raw
		}
	})
	const each = 4 // shortInstances: instance i ends with frame each*(i+1)
	if len(seals) == 0 {
		return
	}
	low := slices.Min(slices.Collect(maps.Keys(seals)))
	n := uint64(0) // instances that may go
	for seals[low+n] != nil && (low+n+1)*each < through {
		n++
	}
	if n == 0 {
		return
	}
	k := max(low+w.rng.Uint64N(n), anchored) // the last one that goes, and no trim goes behind an earlier one
	name := dir + "/" + segment.OriginAnchorName(k+1)
	if w.missing(role, name) { // else an earlier trim was cut in this one
		ref, err := record.NormalReference(frames[(k+1)*each])
		if err != nil {
			w.t.Fatal(role, dir, k, err)
		}
		release := ref
		release.Stream.Journal, release.Kind = sim.UUID(1, "a later journal"), record.NormalSourceReleaseKind
		anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: k + 1, First: (k+1)*each + 1, LastHash: ref.SHA256,
			PreviousSeal: sha256.Sum256(seals[k]), Basis: segment.AnchorRelease, Ref: release, Checkpoint: record.Hash{1}})
		if err != nil {
			w.t.Fatal(err)
		}
		w.put(w.disks[role], name, anchor)
	}
	cut := k + 1 // the instance in which the power goes
	if w.some(2) {
		cut = low + w.rng.Uint64N(k-low+1)
	}
	for i := low; i <= min(cut, k); i++ {
		for n := i*each + 1; n <= (i+1)*each; n++ {
			if frames[n] != nil && (i < cut || w.some(2)) {
				w.unlink(role, fmt.Sprintf("%s/s%020d.hfsn", dir, n), frames[n])
			}
		}
		if i < cut {
			w.unlink(role, fmt.Sprintf("%s/x%020d.seal", dir, i), seals[i])
			if err := w.disks[role].SyncDir(w.t.Context(), dir); err != nil {
				w.t.Fatal(err)
			}
		}
	}
}

func (w *review6e1World) missing(role int, name string) bool {
	_, err := w.disks[role].Stat(w.t.Context(), name)
	return err != nil
}

// copyOf gives the disk of role a copy of the first frames of stream.
func (w *review6e1World) copyOf(role int, stream record.OriginStream, from int) {
	w.t.Helper()
	if !w.missing(role, copyDirectory(stream)) {
		return
	}
	w.copied(role, stream, from)
	var names []string
	w.files(w.disks[role], copyDirectory(stream), func(name string, _ []byte) {
		if strings.HasSuffix(name, ".hfsn") {
			names = append(names, name)
		}
	})
	short := uint64(len(names))     //nolint:gosec // small
	if w.some(2) && role != roleB { // what B released is in its copy
		short = w.rng.Uint64N(short + 1)
	}
	w.files(w.disks[role], copyDirectory(stream), func(name string, _ []byte) {
		n := fileNumber(name)
		if strings.HasSuffix(name, ".seal") {
			n = (n + 1) * 4
		}
		if n > short {
			if err := w.disks[role].Unlink(w.t.Context(), name); err != nil {
				w.t.Fatal(err)
			}
		}
	})
	for dir := copyDirectory(stream); ; dir = path.Dir(dir) {
		if err := w.disks[role].SyncDir(w.t.Context(), dir); err != nil {
			w.t.Fatal(err)
		}
		if dir == "." {
			return
		}
	}
}

// trims lets each node trim what it has below the start that it knows as agreed, or not.
func (w *review6e1World) trims() {
	w.t.Helper()
	for role := range w.nodes {
		k, ok := w.p[role].starts.Agreed()
		if !ok || w.some(5) {
			continue
		}
		s, _, ok, err := w.p[role].starts.LoadDigest(w.t.Context(), k.Digest)
		if err != nil || !ok {
			w.t.Fatal(ok, err)
		}
		for _, c := range s.Checkpoint.Manifest.Sources {
			dir := segment.OriginDirectory(c.Stream)
			if c.Stream.Origin != w.nodes[role].launch.Node {
				dir = copyDirectory(c.Stream)
			}
			if !w.missing(role, dir) && !w.some(5) {
				w.trimSome(role, dir, c.Stream, c.Through)
			}
		}
		at := slices.IndexFunc(w.lineage, func(a record.NormalAuthority) bool {
			h, err := record.NormalAuthorityHash(a)
			return err == nil && h == s.Checkpoint.Manifest.Authority
		})
		for _, old := range w.lineage[:at] {
			w.files(w.disks[role], ".", func(name string, raw []byte) {
				if strings.Contains(name, fmt.Sprintf("/e%020d/", old.Volumes[0].Epoch)) && w.some(2) && !strings.HasPrefix(name, segment.OriginSpool) {
					w.unlink(role, name, raw)
				}
			})
		}
	}
}

// lacking asks both with the disk of one node not handed in. Whoever goes on has the history of all disks.
func (w *review6e1World) lacking(want *runStart) {
	w.t.Helper()
	keeps := w.keeps
	defer func() { w.keeps = keeps }()
	for role, n := range w.nodes {
		without := func(e *runEvidence) {
			e.Disks = slices.DeleteFunc(e.Disks, func(d sealedDisk) bool { return d.Reporter.Node == n.launch.Node })
		}
		_, refused := w.full(without)
		got, err := w.recovered(tries, without)
		if err == nil { // also where the full replay waits: for a disk that only the authorities before the start need
			sameHistory(w.t, fmt.Sprintf("without the disk of node %d", role), got, want)
		} else if refused == nil {
			w.t.Errorf("without the disk of node %d: the full replay goes on, the recovery from a start says %v", role, err)
		}
	}
}

// older lets one journal or copy of a disk come back without its last frames.
func (w *review6e1World) older(role int) (what string) {
	w.t.Helper()
	dirs := map[string]uint64{}
	w.files(w.disks[role], ".", func(name string, _ []byte) {
		if at := path.Dir(name); strings.HasSuffix(name, ".hfsn") && !strings.HasPrefix(at, segment.OriginSpool) {
			dirs[at] = max(dirs[at], fileNumber(name))
		}
	})
	if len(dirs) == 0 {
		return ""
	}
	dir := slices.Sorted(maps.Keys(dirs))[w.rng.IntN(len(dirs))]
	low := dirs[dir]
	w.files(w.disks[role], dir, func(name string, _ []byte) {
		if strings.HasSuffix(name, ".hfsn") {
			low = min(low, fileNumber(name))
		}
	})
	end := dirs[dir] - w.rng.Uint64N(min(12, dirs[dir]-low+1))
	lost := func(name string) bool {
		n := fileNumber(name)
		return path.Dir(name) == dir && (strings.HasSuffix(name, ".hfsn") && n > end || strings.HasSuffix(name, ".seal") && (n+1)*4 > end)
	}
	w.files(w.disks[role], dir, func(name string, _ []byte) {
		if lost(name) {
			if err := w.disks[role].Unlink(w.t.Context(), name); err != nil {
				w.t.Fatal(err)
			}
		}
	})
	maps.DeleteFunc(w.gone[role], func(name string, _ []byte) bool { return lost(name) })
	return fmt.Sprintf("%s of node %d ends at %d and not at %d", dir[:9], role, end, dirs[dir])
}

// withAnOlderDisk lets one disk come back in an older state. The recovery from a start may then wait for that by name,
// where the full replay goes on (item 8). Where it goes on itself it has the history of the full replay, or, if that one waits
// for what lies in an authority before the start, that of the whole disks.
func (w *review6e1World) withAnOlderDisk(whole *runStart) {
	w.t.Helper()
	what := w.older(w.rng.IntN(roles))
	want, refused := w.full()
	got, err := w.recovered(tries)
	w.t.Logf("%s: the full replay says %v, the recovery from a start %v", what, refused, err)
	switch {
	case err == nil && refused == nil:
		sameHistory(w.t, what, got, want)
	case err == nil:
		sameHistory(w.t, what, got, whole)
	case refused == nil && !strings.Contains(err.Error(), "in an older state"):
		w.t.Fatal("it waits, and the full replay does not")
	}
}

// life is one authority: turns, starts, notes that all have one, and a cut that can be in the middle of a write.
func (w *review6e1World) life() {
	w.t.Helper()
	var made []madeStart
	for range 3 + w.rng.IntN(4) {
		w.n++
		w.turn(fmt.Sprintf("write %d", w.n))
		if w.some(2) {
			made = append(made, w.start())
		}
	}
	for role := range w.nodes {
		if len(made) > 0 && !w.some(3) {
			w.agree(made[w.rng.IntN(len(made))], role)
		}
	}
	if w.some(2) {
		if _, err := w.nodes[roleB].r.releaseOwn(); err != nil {
			w.t.Fatal(err)
		}
	}
	if w.some(2) {
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + 1 + w.rng.IntN(20)
		p.mu.Unlock()
		switch w.rng.IntN(3) {
		case 0:
			w.asksOfC(fmt.Sprintf("cut %d", w.n))
		case 1:
			w.asks(fmt.Sprintf("cut %d of A", w.n))
		default:
			if w.done < 3 {
				w.done++
				w.work(w.done)
			}
		}
		w.net.lose.set(nil)
	}
	w.cut(w.some(2))
	streams := func(role int) (out []record.OriginStream) {
		l := &diskLook{root: w.disks[role], node: w.nodes[role].launch.Node, authorities: w.lineage[len(w.lineage)-1:]}
		if err := l.walk(w.t.Context()); err != nil {
			w.t.Fatal(err)
		}
		for _, s := range l.streams {
			out = append(out, s...)
		}
		return out
	}
	for from := range w.nodes {
		for _, s := range streams(from) {
			for role := range w.nodes {
				if role != from && (w.some(2) || from == roleA && role == roleB) && w.missing(role, copyDirectory(s)) {
					w.copyOf(role, s, from)
				}
			}
		}
	}
}

// Over disks that are trimmed at random below what each node knows as agreed, with power cuts in the trims and in a
// write, B alive or not, and with short copies, each of three takeovers in a row has the history and the base of
// the full replay of the untrimmed disks, or is refused where that is refused too.
func TestReview6e1TrimmedDisksGiveTheHistoryOfTheFullReplay(t *testing.T) {
	first, worlds := uint64(0), uint64(4)
	if testing.Short() {
		worlds = 2
	}
	_, _ = fmt.Sscanf(os.Getenv("HOMELABFS_REVIEW_6E1"), "%d+%d", &first, &worlds) // more of them
	for seed := first; seed < first+worlds; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := newReview6e1World(t, 6100+seed)
			trimmed := 0
			for life := range 3 {
				if life > 0 {
					if !w.begin() {
						t.Fatal("dark")
					}
					look5cOn(w.powerWorld)
				}
				w.life()
				w.trims()
				for i := range w.gone {
					trimmed += len(w.gone[i])
				}
				want, refused := w.full()
				if refused == nil && w.some(2) { // a try that dies before it handed its evidence on, and a note that comes late
					if _, err := w.recovered(func(e *runEvidence) { e.Takeovers = nil }); err != nil {
						t.Fatal(err)
					}
					w.kept = append(w.kept, w.keeps...)
					if last, ok := w.p[0].starts.Last(); ok {
						if err := w.p[0].starts.Agree(t.Context(), last.Digest); err != nil {
							t.Fatal(err)
						}
					}
				}
				if life == 2 && w.some(2) {
					w.withAnOlderDisk(want)
					return
				}
				got, err := w.recovered(tries)
				if (refused == nil) != (err == nil) {
					t.Fatalf("life %d: the full replay says %v, the recovery from a start %v", life, refused, err)
				}
				if err != nil {
					t.Logf("life %d: both are refused: %v\nthe full replay: %v", life, err, refused)
					if errors.Is(err, errNoStart) {
						t.Fatal("for a trim")
					}
					return
				}
				sameHistory(t, fmt.Sprintf("life %d", life), got, want)
				if life == 2 {
					w.lacking(want)
				}
				w.kept = append(w.kept, w.keeps...)
			}
			t.Logf("%d files were trimmed away", trimmed)
		})
	}
}

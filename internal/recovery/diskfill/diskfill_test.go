package diskfill

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The fill with real daemons is in internal/daemoncli (diskfill_linux_test.go). Here is what needs damage and stops, on small disks.

var errStop = errors.New("the test ends it here")

func id(n byte) record.UUID { return record.UUID{n, 6: 0x40, 8: 0x80, 15: n} }

const nodeA, nodeB, nodeC = 11, 12, 13

// world has the disks of A, B and C, and an older one of C, which is the disk that is filled.
type world struct {
	t         *testing.T
	authority record.NormalAuthority
	hash      record.Hash
	dirs      map[string]string // a, b, c and older
	limits    segment.OriginLimits
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, dirs: map[string]string{}, limits: segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 1 << 20}}}
	three := []record.UUID{id(nodeA), id(nodeB), id(nodeC)}
	w.authority = record.NormalAuthority{Cluster: id(1), Registry: id(2), RegistryRevision: 1, RecoveryGeneration: id(3), Closure: id(4), ManifestVersion: 1, ManifestSHA256: record.Hash{1},
		Admitted: three, Volumes: []record.NormalVolume{{Volume: id(5), Generation: id(3), Configuration: id(6), Epoch: 7, Replicas: three}},
		Sequencer: record.Launch{Node: id(nodeA), Incarnation: id(21)}, OwnerPartner: record.Launch{Node: id(nodeB), Incarnation: id(22)}, FenceLineage: []record.Hash{{1}}}
	w.hash = w.must(record.NormalAuthorityHash(w.authority)).(record.Hash)
	for name, node := range map[string]byte{"a": nodeA, "b": nodeB, "c": nodeC, "older": nodeC} {
		w.disk(name, node, w.authority)
	}
	return w
}

func (w *world) must(v any, err error) any {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) ok(err ...error) {
	w.t.Helper()
	w.must(nil, errors.Join(err...))
}

func (w *world) disk(name string, node byte, a record.NormalAuthority) {
	w.t.Helper()
	dir := filepath.Join(w.t.TempDir(), "control")
	w.dirs[name] = dir
	w.ok(os.MkdirAll(filepath.Join(dir, journalName, "birth-v1"), 0o700), os.WriteFile(filepath.Join(dir, "node.json"), []byte(`{"format_version":1,"node_id":"`+id(node).String()+`"}`), 0o600),
		normalnode.InstallAuthorityFile(filepath.Join(dir, "authority"), a))
	w.launch(name, node, node+10)
}

// launch records a start.
func (w *world) launch(name string, node, launch byte) {
	w.t.Helper()
	file, raw, err := cluster.LaunchFile(cluster.Identity{Cluster: id(1), Node: id(node), Incarnation: id(launch)})
	w.ok(err)
	w.put(name, file, raw)
}

func (w *world) put(name, file string, raw []byte) {
	w.t.Helper()
	at := filepath.Join(w.dirs[name], file)
	w.ok(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, raw, 0o600))
}

func stream(origin byte) record.OriginStream {
	return record.OriginStream{Cluster: id(1), Volume: id(5), Generation: id(3), Configuration: id(6), Epoch: 7, Origin: id(origin), Journal: id(origin + 20)}
}

func (w *world) encode(s record.OriginStream, launch byte, n uint64, payload any) []byte {
	w.t.Helper()
	return w.must(record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n, Operation: id(90), Creator: record.Launch{Node: s.Origin, Incarnation: id(launch)}, Payload: payload})).([]byte)
}

// frame is frame n of a journal that says nothing.
func (w *world) frame(s record.OriginStream, launch byte, n uint64) []byte {
	if n == 1 {
		return w.encode(s, launch, 1, record.OriginOpen{Segment: id(70), MaximumBytes: 1024})
	}
	if n == 7 && s.Origin == id(nodeC) { // the one that A certifies
		return w.encode(s, launch, n, record.OriginChoice{Grant: w.grant(), Slot: w.slot(), Choice: 1, Prepared: w.kind(record.NormalAcceptanceKind), Fragment: []record.NormalRef{*w.kind(record.NormalFragmentKind)}})
	}
	return w.encode(s, launch, n, record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}})
}

func (w *world) slot() record.OrderedSlot {
	return record.OrderedSlot{Authority: w.hash, Sequencer: w.authority.Sequencer, Serial: 1}
}

// kind is a reference that a record of this kind may have. The fill does not follow it.
func (w *world) kind(kind uint16) *record.NormalRef {
	r := &record.NormalRef{Stream: stream(nodeC), Sequence: 6, Creator: record.Launch{Node: id(nodeC), Incarnation: id(23)}, Kind: kind, SHA256: record.Hash{1}}
	if kind == record.NormalAcceptanceKind {
		r.Stream, r.Creator = stream(nodeA), w.authority.Sequencer
	}
	return r
}

func (w *world) grant() record.NormalRef {
	return record.NormalRef{Stream: stream(nodeA), Sequence: 2, Creator: w.authority.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
}

// has puts these frames at the end of the journal, or of the copy, that a disk has of s.
func (w *world) has(name string, s record.OriginStream, frames ...[]byte) {
	w.t.Helper()
	b, err := vfs.NewOS(w.t.Context(), filepath.Join(w.dirs[name], journalName))
	w.ok(err)
	defer func() { w.ok(b.Close()) }()
	var to *segment.OriginSource
	if own := map[string]byte{"a": nodeA, "b": nodeB}[name]; s.Origin == id(own) || own == 0 && s.Origin == id(nodeC) {
		w.ok(makeDirectory(w.t.Context(), b, segment.OriginDirectory(s)))
		to, err = segment.OpenRollingOriginSource(w.t.Context(), b, s, w.limits)
	} else {
		to, err = receiver.OpenCopyToFill(w.t.Context(), b, s, w.limits)
	}
	w.ok(err)
	for _, f := range frames {
		_, err := to.Append(w.t.Context(), f)
		w.ok(err)
	}
}

func (w *world) frames(s record.OriginStream, from, to uint64) (out [][]byte) {
	for n := from; n <= to; n++ {
		out = append(out, w.frame(s, map[record.UUID]byte{id(nodeA): 21, id(nodeB): 22, id(nodeC): 23}[s.Origin], n))
	}
	return out
}

func (w *world) ref(raw []byte) record.NormalRef {
	return w.must(record.NormalReference(raw)).(record.NormalRef)
}

// certifies is a certificate of A that chose that frame.
func (w *world) certifies(n uint64, choice record.NormalRef) []byte {
	return w.encode(stream(nodeA), 21, n, record.SlotSelection{Grant: w.grant(), Slot: w.slot(), Outcome: 1, Choice: choice, Acceptance: *w.kind(record.NormalAcceptanceKind), Volumes: []record.UUID{id(5)}})
}

// usual: C wrote 8 frames, of which the older disk has 2. A certified the last one that it has, 7, and has 5 frames itself, B has 4.
func (w *world) usual() {
	c := w.frames(stream(nodeC), 1, 8)
	w.has("c", stream(nodeC), c...)
	w.has("a", stream(nodeC), c[:7]...)
	w.has("b", stream(nodeC), c[:5]...)
	w.has("older", stream(nodeC), c[:2]...)
	a := append(w.frames(stream(nodeA), 1, 4), w.certifies(5, w.ref(c[6])))
	w.has("a", stream(nodeA), a...)
	w.has("b", stream(nodeA), a[:4]...)
	w.has("older", stream(nodeA), a[:1]...)
	b := w.frames(stream(nodeB), 1, 4)
	w.has("b", stream(nodeB), b...)
	w.has("a", stream(nodeB), b[:3]...)
}

func (w *world) input(own ...string) Input {
	in := Input{Control: w.dirs["older"], Authority: filepath.Join(w.dirs["older"], "authority"), Node: id(nodeC), Cluster: id(1), A: w.dirs["a"], B: w.dirs["b"], Limits: w.limits}
	for _, name := range own {
		in.Own = append(in.Own, w.dirs[name])
	}
	return in
}

// fill does what the command does with --confirm.
func (w *world) fill(in Input, step func(string) error) (p Plan, err error) {
	h, err := Hold(w.t.Context(), in)
	if err != nil {
		return p, err
	}
	defer func() { w.ok(h.Close()) }()
	if step != nil {
		h.step = step
	}
	if p, err = h.Plan(w.t.Context()); err != nil {
		return p, err
	}
	return p, h.Run(w.t.Context(), p)
}

// files are the bytes of every file of a disk but the marks of a fill.
func (w *world) files(name string) map[string]string {
	w.t.Helper()
	out := map[string]string{}
	w.ok(filepath.WalkDir(w.dirs[name], func(at string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), "disk-fill") {
			return err
		}
		raw, err := os.ReadFile(at)
		out[strings.TrimPrefix(at, w.dirs[name]+"/")] = string(raw)
		return err
	}))
	return out
}

// whole wants the older disk to have what the others have, byte for byte and with its seals, and nothing of before to be changed.
func (w *world) whole(before map[string]string, ends map[byte]uint64) {
	w.t.Helper()
	now := w.files("older")
	for name, raw := range before {
		if now[name] != raw {
			w.t.Errorf("%s changed", name)
		}
	}
	b, err := vfs.NewOS(w.t.Context(), filepath.Join(w.dirs["older"], journalName))
	w.ok(err)
	defer func() { w.ok(b.Close()) }()
	for origin, end := range ends {
		look := receiver.LookAtCopy
		if origin == nodeC {
			look = segment.LookAtOriginSource
		}
		src, cut, err := look(w.t.Context(), b, stream(origin), w.limits)
		if err != nil || cut != nil || src.Next() != end+1 {
			w.t.Fatalf("journal of node %d: %v, %v, want %d frames", origin, err, cut, end)
		}
	}
	if err := cluster.CheckNotShut(w.dirs["older"]); err != nil {
		w.t.Error(err)
	}
}

func TestAStopBehindEachWriteGoesOn(t *testing.T) {
	seen := map[string]bool{}
	for stop := 0; ; stop++ {
		w := newWorld(t)
		w.usual()
		w.launch("c", nodeC, 24)
		w.join("a", nodeC, 23, 1)
		before, n := w.files("older"), 0
		_, err := w.fill(w.input("c"), func(what string) error {
			if n++; n > stop {
				return fmt.Errorf("%s: %w", what, errStop)
			}
			seen[what] = true
			return nil
		})
		if err == nil {
			if stop < 15 {
				t.Fatalf("only %d writes", stop)
			}
			break
		}
		if !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		if err := cluster.CheckNotShut(w.dirs["older"]); !errors.Is(err, cluster.ErrFilling) {
			t.Fatalf("a daemon would start behind stop %d: %v", stop, err)
		}
		if p, err := w.fill(w.input("c"), nil); err != nil || !p.Begun {
			t.Fatalf("again behind stop %d: %+v, %v", stop, p, err)
		}
		w.whole(before, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 8})
		if p, err := w.fill(w.input("c"), nil); err != nil || !p.Empty() {
			t.Fatalf("a third time: %+v, %v", p, err)
		}
	}
	for _, what := range []string{"begun", "launch", "join", "frame", "done"} {
		if !seen[what] {
			t.Errorf("no stop behind %q", what)
		}
	}
}

// join puts a join record of C's launch on a disk.
func (w *world) join(name string, node, launch, guest byte) {
	w.t.Helper()
	b, err := vfs.NewOS(w.t.Context(), w.dirs[name])
	w.ok(err)
	s, err := participant.OpenJoinStore(w.t.Context(), b, id(1))
	w.ok(err)
	w.ok(s.Keep(w.t.Context(), participant.Join{Authority: w.hash, Daemon: record.Launch{Node: id(node), Incarnation: id(launch)}, Generation: id(60),
		Guest: codec.Target{VM: id(61), Launch: codec.NodeLaunch{Node: id(node), Incarnation: id(62), Launch: id(guest)}}}, nil), s.Close(), b.Close())
}

// answered puts the answer of a node to a takeover against authority on a disk.
func (w *world) answered(name string, node byte, authority record.Hash) {
	w.t.Helper()
	w.answeredTo(name, node, 50, authority)
}

func (w *world) answeredTo(name string, node, attempt byte, authority record.Hash) {
	w.t.Helper()
	a := participant.Answer{Cluster: id(1), Key: transition.Key{Attempt: id(attempt), Code: participant.StepPreserve, Instance: id(node)}, Launch: record.Launch{Node: id(node), Incarnation: id(node + 10)},
		Request: record.Hash{1}, Results: []participant.Result{{Predecessor: authority, Outcome: participant.Done, RAM: participant.RAMEmpty}}}
	raw, err := participant.EncodeAnswer(a)
	w.ok(err)
	w.put(name, participant.Directory+"/"+id(1).String()+"/"+id(attempt).String()+"/s004.hfsntpa", raw)
}

// A was in the takeover that made this authority, and C was not. That is no reason.
func TestAnEarlierTakeoverIsNoReason(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.answered("a", nodeA, record.Hash{7})
	if _, err := w.fill(w.input(), nil); err != nil {
		t.Fatal(err)
	}
}

// B writes on. A certified its write in between the two pictures, and has no copy of it yet. That is B's, and no matter of C's disk.
func TestAWriteOfBBetweenThePictures(t *testing.T) {
	w := newWorld(t)
	w.usual()
	choice := w.kind(record.NormalChoiceKind)
	choice.Stream, choice.Sequence, choice.Creator = stream(nodeB), 9, w.authority.OwnerPartner
	w.has("a", stream(nodeA), w.certifies(6, *choice))
	// An old picture of B looks the same, so the operator is told.
	if p, err := w.fill(w.input(), nil); err != nil || !slices.Equal(p.Unseen, []record.NormalRef{*choice}) {
		t.Fatalf("%+v, %v", p.Unseen, err)
	}
}

// Without the last disk the frames come from A, and frame 8, which nobody was told of, is gone.
func TestTheFillFromTheOthersAlone(t *testing.T) {
	w := newWorld(t)
	w.usual()
	before := w.files("older")
	p, err := w.fill(w.input(), nil)
	if err != nil || len(p.Journals) != 3 || p.Bytes == 0 {
		t.Fatalf("%+v, %v", p, err)
	}
	w.whole(before, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
}

// A journal of more frames than one instance takes is sealed where a daemon seals it.
func TestALongJournal(t *testing.T) {
	w := newWorld(t)
	w.limits = segment.OriginLimits{}
	c, a := w.frames(stream(nodeC), 1, 4100), w.frames(stream(nodeA), 1, 4200)
	w.has("a", stream(nodeC), c...)
	w.has("a", stream(nodeA), a...)
	w.has("b", stream(nodeB), w.frames(stream(nodeB), 1, 1)...)
	w.has("older", stream(nodeC), c[:4090]...)
	w.has("older", stream(nodeA), a[:4096]...)
	before := w.files("older")
	if _, err := w.fill(w.input(), nil); err != nil {
		t.Fatal(err)
	}
	w.whole(before, map[byte]uint64{nodeA: 4200, nodeB: 1, nodeC: 4100})
	mine, theirs := w.files("older"), w.files("a")
	for name, raw := range theirs {
		if as := strings.Replace(name, "origin-v3", "replica-v3", 1); strings.Contains(name, id(nodeA+20).String()) && mine[as] != raw {
			t.Errorf("%s differs", as)
		}
	}
}

// A picture of a disk that writes can end in half a frame. The whole one takes its place; another one does not.
func TestAHalfFrame(t *testing.T) {
	dir := journalName + "/" + segment.OriginDirectory(stream(nodeC))
	for name, c := range map[string]struct {
		file string
		cut  func(w *world) []byte
		want string // nothing: it is filled
	}{
		"a half frame":          {segment.FrameName(3), func(w *world) []byte { f := w.frame(stream(nodeC), 23, 3); return f[:len(f)/2] }, ""},
		"an empty one":          {segment.FrameName(3), func(*world) []byte { return nil }, ""},
		"half of another frame": {segment.FrameName(3), func(w *world) []byte { f := w.frame(stream(nodeC), 24, 3); return f[:len(f)-9] }, "is another one than the half one"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.usual()
			before := w.files("older")
			w.put("older", dir+"/"+c.file, c.cut(w))
			p, err := w.fill(w.input(), nil)
			if c.want != "" {
				if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("%+v, %v", p, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			w.whole(before, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
		})
	}
}

func TestWhatIsNotFilled(t *testing.T) {
	own := func(w *world) Input { return w.input("c") }
	lastOf := func(s record.OriginStream, n uint64) string {
		return segment.OriginDirectory(s) + "/" + segment.FrameName(n)
	}
	remove := func(w *world, name, file string) { w.ok(os.Remove(filepath.Join(w.dirs[name], journalName, file))) }
	copyOf := func(s record.OriginStream, n uint64) string {
		return strings.Replace(lastOf(s, n), "origin-v3", "replica-v3", 1)
	}
	for name, c := range map[string]struct {
		edit func(w *world)
		in   func(w *world) Input
		want string
		is   error
	}{
		"another authority at A": {func(w *world) {
			a := w.authority
			a.ManifestVersion = 2
			w.disk("a", nodeA, a)
		}, nil, "neither came of the other", nil},
		"the disks of A and B the wrong way round": {nil, func(w *world) Input { in := w.input(); in.A, in.B = in.B, in.A; return in }, "identity mismatch", nil},
		"the disk itself as --own":                 {nil, func(w *world) Input { return w.input("older") }, "", nil},
		"an empty picture": {func(w *world) {
			w.ok(os.RemoveAll(filepath.Join(w.dirs["a"], journalName)), os.Mkdir(filepath.Join(w.dirs["a"], journalName), 0o700))
		}, nil, "is empty", nil},
		"the certified frame is nowhere": {func(w *world) {
			remove(w, "a", copyOf(stream(nodeC), 7))
		}, nil, "frame 7 of journal", ErrMissing},
		"another frame than the certified one": {func(w *world) { w.has("a", stream(nodeA), w.certifies(6, w.ref(w.frame(stream(nodeC), 24, 7)))) }, nil, "is not the one that was certified", nil},
		"C confirmed what nobody has": {func(w *world) {
			f := w.ref(w.frame(stream(nodeB), 22, 5))
			c := record.Launch{Node: id(nodeC), Incarnation: id(23)}
			w.has("c", stream(nodeC), w.encode(stream(nodeC), 23, 9, record.NormalFrontier{Stream: f.Stream, Received: 5, Durable: 5, Sources: []record.SourceCoverage{{Stream: f.Stream, Holder: c, Through: 5, Last: f}}}))
		}, own, "frame 5 of journal", ErrMissing},
		"two histories":             {func(w *world) { w.has("older", stream(nodeC), w.frame(stream(nodeC), 24, 3)) }, nil, "is another one than on", nil},
		"a hole at A":               {func(w *world) { remove(w, "a", lastOf(stream(nodeA), 2)) }, nil, "the disk of A", nil},
		"the trace of a loss at B":  {func(w *world) { w.put("b", journalName+"/"+receiver.LostRoot+"/x", nil) }, nil, "trace of a loss", nil},
		"an end that was set aside": {func(w *world) { w.put("older", journalName+"/"+segment.TornEvidenceDirectory(stream(nodeC))+"/x", nil) }, nil, "was set aside", nil},
		"half a frame of a copy that nobody has whole": {func(w *world) {
			w.has("older", stream(nodeB), w.frames(stream(nodeB), 1, 4)...)
			w.put("older", journalName+"/"+copyOf(stream(nodeB), 5), w.frame(stream(nodeB), 22, 5)[:40])
		}, nil, "ends in half a frame", nil},
		"A has the beginning of a frame of C": {func(w *world) {
			w.put("a", journalName+"/"+copyOf(stream(nodeC), 8), w.frame(stream(nodeC), 23, 8)[:40])
		}, nil, "has the beginning of frame 8", nil},
		"a picture of A that is older than B's": {func(w *world) {
			w.has("b", stream(nodeA), w.certifies(5, w.ref(w.frame(stream(nodeC), 23, 7))), w.frame(stream(nodeA), 21, 6))
		}, nil, "the picture of A is too old", nil},
		"a result of a certificate that nobody has": {func(w *world) {
			cert := w.ref(w.certifies(6, w.ref(w.frame(stream(nodeC), 23, 7))))
			w.has("c", stream(nodeC), w.encode(stream(nodeC), 23, 9, record.NormalResult{Grant: w.grant(), Selected: record.SelectedRef{Slot: w.slot(), Certificate: cert}, Value: record.GrantResult{}}))
		}, own, "frame 6 of journal", ErrMissing},
		"a picture of B from before a takeover":      {func(w *world) { w.follows("a") }, nil, "the disk of B is from before a takeover", nil},
		"a takeover of which this disk has no files": {func(w *world) { w.follows("a"); w.follows("b") }, nil, "takeover-base", normalnode.ErrSuccessorAbsent},
		"the same without the base": {func(w *world) {
			w.follows("a")
			w.follows("b")
			w.follows("older")
		}, nil, "takeover-base", normalnode.ErrNoBase},
		"an activation without its authority": {func(w *world) {
			w.follows("a")
			w.follows("b")
			w.ok(os.Remove(normalnode.SuccessorName(filepath.Join(w.dirs["b"], "authority"), w.follows("b"))))
		}, nil, "the disk of B", normalnode.ErrSuccessorAbsent},
		"a takeover that this disk does not know": {func(w *world) {
			w.answered("b", nodeB, w.hash)
		}, nil, "knows a takeover " + id(50).String(), nil},
		"a promise on the other disk of C": {func(w *world) { w.put("c", promise.Directory+"/x/p1", []byte("x")) }, own, "fill that one", nil},
		"a start that the chain lacks": {func(w *world) {
			w.launch("c", nodeC, 24)
			w.put("older", "launch-order-v1/00000001-"+id(23).String(), []byte("x"))
		}, own, "as a chain", nil},
		"two join records of one launch":     {func(w *world) { w.join("a", nodeC, 23, 1); w.join("b", nodeC, 23, 2) }, nil, "another join record", nil},
		"an own disk whose fill did not end": {func(w *world) { w.put("c", cluster.FillBegunName, nil) }, own, "did not end", nil},
		"the disk of B": {nil, func(w *world) Input {
			in := w.input()
			in.Node, in.Control, in.Authority = id(nodeB), w.dirs["b"], filepath.Join(w.dirs["b"], "authority")
			return in
		}, "this node is A or B", nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.usual()
			if c.edit != nil {
				c.edit(w)
			}
			in := w.input()
			if c.in != nil {
				in = c.in(w)
			}
			before := w.files("older")
			p, err := w.fill(in, nil)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.want) || c.is != nil && !errors.Is(err, c.is) {
				t.Fatalf("%+v, %v", p, err)
			}
			now := w.files("older")
			for name := range now {
				if _, ok := before[name]; !ok {
					t.Errorf("%s was written", name)
				}
			}
			if err := cluster.CheckNotShut(w.dirs["older"]); err != nil {
				t.Error(err)
			}
		})
	}
}

// follows puts a successor on a disk with its activation, as a node keeps it that serves it. Given again, it is one more takeover.
func (w *world) follows(name string) record.Hash {
	w.t.Helper()
	next, lineage := w.authority, []record.Hash{w.hash}
	if x, err := normalnode.LookAtAuthority(filepath.Join(w.dirs[name], "authority"), id(nodeC)); err == nil && x.Hash != w.hash {
		next, lineage = x.Authority, append([]record.Hash{x.Hash}, x.Before...)
	}
	n := byte(len(lineage))
	next.Sequencer, next.OwnerPartner = record.Launch{Node: id(nodeB), Incarnation: id(29 + 2*n)}, record.Launch{Node: id(nodeA), Incarnation: id(30 + 2*n)}
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Epoch++
	next.FenceLineage = append(slices.Clone(next.FenceLineage), record.Hash{1 + n})
	hash := w.must(record.NormalAuthorityHash(next)).(record.Hash)
	w.put(name, filepath.Base(normalnode.SuccessorName("/authority", hash)), w.must(record.EncodeNormalAuthority(next)).([]byte))
	raw := w.must(record.EncodeSeenActivation(record.SeenActivation{Attempt: id(49 + n), Authority: hash, Manifest: record.Hash{1}, Lineage: lineage, Revision: 8 + uint64(n),
		Sequencer: next.Sequencer, Partner: next.OwnerPartner})).([]byte)
	sum := sha256.Sum256(raw)
	w.put(name, "authority.activation", append(raw, sum[:]...))
	return hash
}

// A power cut within the last start of C leaves half a frame that nobody else can have. It stays, and is no reason.
func TestHalfAFrameOfTheLastStart(t *testing.T) {
	for _, half := range []int{0, 40} {
		w := newWorld(t)
		w.usual()
		w.launch("older", nodeC, 24)
		s := stream(nodeC)
		s.Journal = id(99)
		file := journalName + "/" + segment.OriginDirectory(s) + "/" + segment.FrameName(1)
		w.put("older", file, w.frame(s, 24, 1)[:half])
		before := w.files("older")
		p, err := w.fill(w.input(), nil)
		if err != nil || !slices.ContainsFunc(p.Journals, Journal.Half) {
			t.Fatalf("%+v, %v", p, err)
		}
		w.whole(before, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
		if p, err := w.fill(w.input(), nil); err != nil || !p.Empty() {
			t.Fatalf("%+v, %v", p, err)
		}
	}
}

// The command is given again with pictures from before the ones of the first time. What that one knew is not forgotten.
func TestAgainWithOlderPictures(t *testing.T) {
	for stop := 1; stop < 12; stop++ {
		w := newWorld(t)
		w.usual()
		n := 0
		if _, err := w.fill(w.input(), func(string) error {
			if n++; n >= stop {
				return errStop
			}
			return nil
		}); !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		newer := w.input()
		w.disk("a", nodeA, w.authority)
		w.disk("b", nodeB, w.authority)
		w.has("a", stream(nodeC), w.frames(stream(nodeC), 1, 3)...)
		w.has("a", stream(nodeA), w.frames(stream(nodeA), 1, 3)...)
		w.has("b", stream(nodeB), w.frames(stream(nodeB), 1, 2)...)
		if _, err := w.fill(w.input(), nil); !errors.Is(err, ErrRefused) {
			t.Fatalf("stop %d: %v", stop, err)
		}
		if _, err := w.fill(newer, nil); err != nil {
			t.Fatalf("stop %d: %v", stop, err)
		}
		w.whole(nil, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
	}
}

// The last disk of C dies while the older one is filled from it. Its frame 8 was never certified, so A and B are enough to go on.
func TestTheLastDiskDiesInTheFill(t *testing.T) {
	for stop := 1; stop < 12; stop++ {
		w := newWorld(t)
		w.usual()
		n := 0
		if _, err := w.fill(w.input("c"), func(string) error {
			if n++; n >= stop {
				return errStop
			}
			return nil
		}); !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		p, err := w.fill(w.input(), nil)
		if err != nil {
			t.Fatalf("stop %d: %v", stop, err)
		}
		i := slices.IndexFunc(p.Journals, func(j Journal) bool { return j.Stream == stream(nodeC) })
		if i < 0 || p.Journals[i].Ends < 7 {
			t.Fatalf("stop %d: %+v", stop, p.Journals)
		}
		w.whole(nil, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: p.Journals[i].Ends})
	}
}

// Two takeovers came. A node only follows the authority right behind its own, so a disk from before both is refused, also with the files of the last one.
func TestADiskFromBeforeTwoTakeovers(t *testing.T) {
	for _, between := range []bool{false, true} {
		w := newWorld(t)
		w.usual()
		for _, name := range []string{"a", "b"} {
			w.follows(name)
			w.follows(name)
		}
		want := normalnode.ErrTwoBehind
		if between {
			w.follows("older") // it needs the files of the last one, and then it can go on
			want = normalnode.ErrSuccessorAbsent
		}
		if _, err := w.fill(w.input(), nil); !errors.Is(err, want) || !errors.Is(err, ErrRefused) {
			t.Fatalf("%v: %v", between, err)
		}
	}
}

// A start of C with a grant and without a journal wrote on a disk that nobody has given.
func TestALaunchWithoutAJournal(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.join("a", nodeC, 24, 1)
	h, err := Hold(t.Context(), Input{Control: w.dirs["older"], Authority: filepath.Join(w.dirs["older"], "authority"), Node: id(nodeC), Cluster: id(1), A: w.dirs["a"], B: w.dirs["b"], Limits: w.limits})
	w.ok(err)
	defer func() { w.ok(h.Close()) }()
	p, err := h.Plan(t.Context())
	if err != nil || !slices.Equal(p.Silent, []record.UUID{id(24)}) || !slices.Equal(p.Launches, p.Silent) || len(p.Joins) != 1 {
		t.Fatalf("%+v, %v", p, err)
	}
	granted := &walk{h: h, wrote: map[record.UUID]bool{id(23): true}, grants: map[record.UUID]record.NormalRef{id(24): w.ref(w.frame(stream(nodeA), 21, 3))}}
	if err := h.launches(context.Background(), granted, &Plan{}); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
}

// chain gives a disk of C these starts as a chain, as a node with --ordered keeps them.
func (w *world) chain(name string, launches ...byte) {
	w.t.Helper()
	before := record.UUID{}.String()
	for i, l := range launches {
		w.launch(name, nodeC, l)
		raw := fmt.Sprintf(`{"format_version":1,"cluster_id":"%s","node_id":"%s","incarnation_id":"%s","number":%d,"previous":"%s"}`+"\n", id(1), id(nodeC), id(l), i+1, before)
		w.put(name, fmt.Sprintf("launch-order-v1/%08d-%s", i+1, id(l)), []byte(raw))
		before = id(l).String()
	}
}

// C keeps its starts as a chain, and was started twice on a disk with damaged journals. The older disk gets the two from there, in their order, also if
// the fill is stopped behind any write.
func TestTheStartsOfADamagedDisk(t *testing.T) {
	make := func() (*world, Input) {
		w := newWorld(t)
		w.usual()
		w.chain("older", 23)
		w.chain("c", 23, 24, 25)
		w.join("a", nodeC, 24, 1)
		w.put("c", journalName+"/replica-lost-v3/note", []byte("lost"))
		in := w.input()
		in.Starts = w.dirs["c"]
		return w, in
	}
	w, _ := make()
	if _, err := w.fill(w.input("c"), nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "trace of a loss") {
		t.Fatalf("as --own: %v", err)
	}
	if _, err := w.fill(w.input(), nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "by --starts") {
		t.Fatalf("without that disk: %v", err)
	}
	for stop, ended := 0, false; !ended; stop++ {
		w, in := make()
		before, n := w.files("older"), 0
		_, err := w.fill(in, func(what string) error {
			if n++; n > stop {
				return fmt.Errorf("%s: %w", what, errStop)
			}
			return nil
		})
		if ended = err == nil; !ended {
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			if p, err := w.fill(in, nil); err != nil || !p.Begun {
				t.Fatalf("again behind stop %d: %+v, %v", stop, p, err)
			}
		}
		w.whole(before, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
		older, c := w.files("older"), w.files("c")
		for name, raw := range c {
			if (strings.HasPrefix(name, "launch-order-v1/") || strings.HasPrefix(name, "incarnations/")) && older[name] != raw {
				t.Errorf("stop %d: %s is %q and not %q", stop, name, older[name], raw)
			}
		}
		if p, err := w.fill(in, nil); err != nil || !p.Empty() {
			t.Fatalf("a third time: %+v, %v", p, err)
		}
		// The next start goes on with the chain.
		w.put("older", "cluster.json", []byte(fmt.Sprintf(`{"format_version":1,"cluster_id":"%s","node_id":"%s"}`+"\n", id(1), id(nodeC))))
		l, err := cluster.StartOrdered(t.Context(), w.dirs["older"], id(1), id(nodeC))
		if err != nil {
			t.Fatal(err)
		}
		if got := l.Earlier(); len(got) != 3 || got[0].Incarnation != id(23) || got[1].Incarnation != id(24) || got[2].Incarnation != id(25) {
			t.Errorf("stop %d: %v", stop, got)
		}
		w.ok(l.Close())
	}
}

// What of --starts is refused: a chain that went another way or has a gap, a start that it does not know, and a word that C gave there.
func TestStartsThatDoNotFit(t *testing.T) {
	for name, one := range map[string]struct {
		do   func(w *world)
		want string
	}{
		"another way": {func(w *world) { w.chain("older", 23, 26); w.chain("c", 23, 24) }, "went different ways"},
		"shorter":     {func(w *world) { w.chain("older", 23, 26); w.chain("c", 23) }, "no disk of it that is named knows the starts"},
		"a gap": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23, 24, 25)
			w.ok(os.Remove(filepath.Join(w.dirs["c"], "launch-order-v1", "00000002-"+id(24).String())))
		}, "invalid launch order"},
		"two starts without a place, and one that it does not know": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23)
			w.launch("c", nodeC, 25)
			w.launch("c", nodeC, 26)
		}, "no disk of it that is named knows the starts"},
		"a start that it does not know": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23)
		}, "no disk of it that is named knows the starts"},
		"an answer": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23, 24)
			w.answered("c", nodeC, w.hash)
		}, "does not come back from an older disk"},
		"a later answer to the same takeover": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23, 24)
			w.answered("older", nodeC, w.hash)
			w.answered("c", nodeC, w.hash)
			at := participant.Directory + "/" + id(1).String() + "/" + id(50).String()
			raw, err := os.ReadFile(filepath.Join(w.dirs["c"], at, "s004.hfsntpa"))
			w.ok(err)
			w.put("c", at+"/s005.hfsntpa", raw)
		}, "s005.hfsntpa, and this disk does not"},
		"a sealed report": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23, 24)
			w.answered("older", nodeC, w.hash)
			w.answered("c", nodeC, w.hash)
			w.put("c", normalnode.ReportSealDirectory+"/"+id(50).String()+"/"+id(23).String()+".seal", []byte("x"))
		}, ".seal, and this disk does not"},
		"another promise under the same name": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23, 24)
			w.put("older", promise.Directory+"/one", []byte("x"))
			w.put("c", promise.Directory+"/one", []byte("y"))
		}, "does not come back from an older disk"},
		"an older disk whose chain has a gap": {func(w *world) {
			w.chain("older", 23, 24)
			w.chain("c", 23, 24)
			w.ok(os.Remove(filepath.Join(w.dirs["older"], "launch-order-v1", "00000001-"+id(23).String())))
		}, "that of this disk is not whole"},
		"a chain that only it has": {func(w *world) { w.chain("c", 23, 24) }, "from within the first start"},
		"a promise": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23, 24)
			w.put("c", promise.Directory+"/one", []byte("x"))
		}, "does not come back from an older disk"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.usual()
			w.join("a", nodeC, 24, 1)
			one.do(w)
			in, before := w.input(), w.files("older")
			in.Starts = w.dirs["c"]
			if _, err := w.fill(in, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), one.want) {
				t.Fatal(err)
			}
			if now := w.files("older"); len(now) != len(before) {
				t.Errorf("%d files, %d before", len(now), len(before))
			}
		})
	}
}

// With all_origin_takeover only the first start of a node is an ordered one. The later ones have no place in the chain and need none, here or on the
// disks that are named, also if the fill is stopped behind any write.
func TestOrdinaryStartsNeedNoPlace(t *testing.T) {
	type made struct {
		do     func(w *world)
		own    []string // --own; else c is named by --starts
		none   bool     // no other disk of C is named
		places int
		starts []byte
	}
	plain := func(w *world, name string, launches ...byte) {
		for _, l := range launches {
			w.launch(name, nodeC, l)
		}
	}
	for name, one := range map[string]made{
		"started on the older disk":      {func(w *world) { w.chain("older", 23); plain(w, "older", 24) }, nil, true, 1, []byte{23, 24}},
		"twice":                          {func(w *world) { w.chain("older", 23); plain(w, "older", 24, 25) }, nil, true, 1, []byte{23, 24, 25}},
		"two starts on the damaged disk": {func(w *world) { w.chain("older", 23); w.chain("c", 23); plain(w, "c", 24, 25) }, nil, false, 1, []byte{23, 24, 25}},
		"one on each": {func(w *world) {
			w.chain("older", 23)
			plain(w, "older", 26)
			w.chain("c", 23)
			plain(w, "c", 24)
		}, nil, false, 1, []byte{23, 24, 26}},
		"one before both": {func(w *world) {
			w.chain("older", 23)
			plain(w, "older", 24)
			w.chain("c", 23)
			plain(w, "c", 24, 25)
		}, nil, false, 1, []byte{23, 24, 25}},
		"behind a longer chain": {func(w *world) { w.chain("older", 23); w.chain("c", 23, 24); plain(w, "c", 25, 26) }, nil, false, 2, []byte{23, 24, 25, 26}},
		"behind an earlier fill": {func(w *world) {
			w.chain("older", 23, 24)
			plain(w, "older", 25)
			w.chain("c", 23)
			plain(w, "c", 24, 26)
		}, nil, false, 2, []byte{23, 24, 25, 26}},
		"before a longer chain": {func(w *world) {
			w.chain("older", 23)
			plain(w, "older", 26)
			w.chain("c", 23, 24, 25)
		}, nil, false, 1, []byte{23, 24, 25, 26}},
		"on a disk without a chain": {func(w *world) { w.chain("older", 23); plain(w, "c", 23, 24) }, nil, false, 1, []byte{23, 24}},
		"on two disks": {func(w *world) {
			w.chain("older", 23)
			w.chain("c", 23)
			plain(w, "c", 24)
			w.disk("c2", nodeC, w.authority)
			w.ok(os.RemoveAll(filepath.Join(w.dirs["c2"], "incarnations")))
			w.chain("c2", 23)
			plain(w, "c2", 25)
		}, []string{"c", "c2"}, false, 1, []byte{23, 24, 25}},
	} {
		t.Run(name, func(t *testing.T) {
			for stop, ended := 0, false; !ended; stop++ {
				w := newWorld(t)
				w.usual()
				one.do(w)
				w.join("a", nodeC, 24, 1)
				in := w.input(one.own...)
				if !one.none && one.own == nil {
					in.Starts = w.dirs["c"]
				}
				before, n := w.files("older"), 0
				_, err := w.fill(in, func(what string) error {
					if n++; n > stop {
						return fmt.Errorf("%s: %w", what, errStop)
					}
					return nil
				})
				if ended = err == nil; !ended {
					if !errors.Is(err, errStop) {
						t.Fatal(err)
					}
					if p, err := w.fill(in, nil); err != nil || !p.Begun {
						t.Fatalf("again behind stop %d: %+v, %v", stop, p, err)
					}
				}
				ends := uint64(7)
				if one.own != nil { // its last frame was never certified, but is there
					ends = 8
				}
				w.whole(before, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: ends})
				if p, err := w.fill(in, nil); err != nil || !p.Empty() {
					t.Fatalf("a third time: %+v, %v", p, err)
				}
				places, recorded := 0, 0
				for name := range w.files("older") {
					if strings.HasPrefix(name, "launch-order-v1/") {
						places++
					} else if strings.HasPrefix(name, "incarnations/") {
						recorded++
					}
				}
				for _, l := range one.starts {
					if !here(filepath.Join(w.dirs["older"], "incarnations", id(l).String()+".json")) {
						t.Errorf("stop %d: start %d is missing", stop, l)
					}
				}
				if places != one.places || recorded != len(one.starts) {
					t.Errorf("stop %d: %d starts and %d places", stop, recorded, places)
				}
				// An ordinary start goes on, and an ordered one is refused.
				w.put("older", "cluster.json", []byte(fmt.Sprintf(`{"format_version":1,"cluster_id":"%s","node_id":"%s"}`+"\n", id(1), id(nodeC))))
				l, err := cluster.Start(t.Context(), w.dirs["older"], id(1), id(nodeC))
				if err != nil {
					t.Fatal(err)
				}
				w.ok(l.Close())
				if _, err := cluster.StartOrdered(t.Context(), w.dirs["older"], id(1), id(nodeC)); err == nil {
					t.Error("an ordered start goes on behind an ordinary one")
				}
			}
		})
	}
}

// The fill is stopped, and given again without the disk that knew the starts, or with one that knows less. Their mark names them, so they are not
// forgotten. A node that keeps no chain gets them from the mark.
func TestAStoppedFillForgetsNoStart(t *testing.T) {
	for stop := 1; stop <= 5; stop++ {
		for _, chained := range []bool{true, false} {
			w := newWorld(t)
			w.usual()
			if chained {
				w.chain("older", 23)
				w.chain("c", 23, 24, 25)
			} else {
				w.launch("c", nodeC, 24)
				w.launch("c", nodeC, 25)
			}
			in, n, last := w.input(), 0, ""
			in.Starts = w.dirs["c"]
			if _, err := w.fill(in, func(what string) error {
				if n++; n == stop {
					last = what
					return errStop
				}
				return nil
			}); !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			if !here(filepath.Join(w.dirs["older"], "incarnations", id(25).String()+".json")) { // the next one was cut within its publication
				_, raw, err := cluster.LaunchFile(cluster.Identity{Cluster: id(1), Node: id(nodeC), Incarnation: id(25)})
				w.ok(err)
				w.put("older", "incarnations/"+id(25).String()+".json.tmp", raw)
			}
			_, err := w.fill(w.input(), nil)
			if whole := !chained || stop == 5; whole != (err == nil) {
				t.Fatalf("stop %d behind %s, chained %v: %v", stop, last, chained, err)
			} else if !whole {
				if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "--starts") || !errors.Is(cluster.CheckNotShut(w.dirs["older"]), cluster.ErrFilling) {
					t.Fatal(err)
				}
				if _, err := w.fill(in, nil); err != nil {
					t.Fatal(err)
				}
			}
			for name := range w.files("older") {
				if strings.HasSuffix(name, ".tmp") {
					t.Errorf("stop %d, chained %v: %s is left", stop, chained, name)
				}
			}
			for _, l := range []byte{24, 25} {
				if !here(filepath.Join(w.dirs["older"], "incarnations", id(l).String()+".json")) {
					t.Errorf("stop %d, chained %v: start %d is forgotten", stop, chained, l)
				}
			}
		}
	}
}

// The last start on the damaged disk has no place in the chain, and the one before had told nobody of itself. The last one gets none here either: nobody
// says that it was the last, and an ordinary start goes on without it.
func TestTheLastStartsOfADamagedDiskWereAlone(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.chain("older", 23)
	w.chain("c", 23, 24)
	w.launch("c", nodeC, 25)
	w.join("c", nodeC, 24, 1)
	w.put("c", promise.Directory+"/c1-2"+promise.CounterSuffix, []byte("what C read in etcd")) // no word of C
	in := w.input()
	in.Starts = w.dirs["c"]
	p, err := w.fill(in, nil)
	if err != nil || len(p.Joins) != 1 || p.NoStarts || !slices.Equal(p.Launches, []record.UUID{id(24), id(25)}) {
		t.Fatalf("%+v, %v", p, err)
	}
	if now := w.files("older"); now["launch-order-v1/00000002-"+id(24).String()] == "" || now["launch-order-v1/00000003-"+id(25).String()] != "" || now["incarnations/"+id(25).String()+".json"] == "" {
		t.Errorf("the last starts: %v", slices.Sorted(maps.Keys(now)))
	}
	if p, err := w.fill(in, nil); err != nil || !p.Empty() || !p.NoStarts {
		t.Fatalf("again: %+v, %v", p, err)
	}
}

// A node without a copy is admitted too: no fill knows what it wrote, so nothing is opened for writing.
func TestNoFillOfAVolumeWithAFourthNode(t *testing.T) {
	w := newWorld(t)
	w.authority.Admitted = append(slices.Clone(w.authority.Admitted), id(14))
	for _, name := range []string{"a", "b", "older"} {
		file := filepath.Join(w.dirs[name], "authority")
		w.ok(os.Remove(file), normalnode.InstallAuthorityFile(file, w.authority))
	}
	h, err := Hold(t.Context(), Input{Control: w.dirs["older"], Authority: filepath.Join(w.dirs["older"], "authority"), Node: id(nodeC), Cluster: id(1), A: w.dirs["a"], B: w.dirs["b"], Limits: w.limits})
	if err == nil {
		w.ok(h.Close())
	}
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "admits 4 nodes") {
		t.Fatal(err)
	}
}

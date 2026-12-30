package smokeadapter

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// What the owner kept of a step. A guest can read back its own pages, so what the probe
// says of a content proves little. The daemon has no files by name on its disk, only the
// journal from which it makes the volume, and no command that reads a file. So the adapter
// copies the end of that journal and replays the step's frames itself; neither the guest nor
// the running daemon says anything about the content.

const (
	// journalBody prints the last three segments of the owner's journal, each after a line
	// with its name and size. The last words need a line of their own, also after a part of
	// a segment. $1 host directory, $2 how many bytes they may have.
	journalBody = `LC_ALL=C; export LC_ALL; cd "$1/volume/source/segments" || no journal; ` +
		`l=$(find . -type f -name "*.hfj" -path "*/owner/*" | sort | tail -n 3); [ "$l" ] || no segments; a=0; lost() { echo; no whole segment; }; ` +
		`for f in $l; do s=$(wc -c <"$f") || lost; s=$((s)); a=$((a+s)); [ "$a" -le "$2" ] || no journal that is small enough; ` +
		`echo "$f $s"; [ "$s" -eq 0 ] || head -c "$s" "$f" || lost; done; echo`
	maxJournal = 8 << 20 // a segment is 1 MiB, or one frame more
	frameHead  = 144     // docs/spec/Journal-format.md
	// maxKept is the size that the probe's own limit allows a file.
	maxKept = 1 << 20
)

// errInFlight is in the error for a journal that can still become the expected one: a file
// that was removed while it was open keeps an NFS client's name for a moment.
var errInFlight = errors.New("not ended yet")

type keptFile struct {
	Size   uint64 `json:"size"`
	SHA256 string `json:"sha256"`
	Owner  owner  `json:"owner"`
	Mode   string `json:"mode"`
	data   []byte
	plain  bool
}

// keptByOwner reads the journal between two answers of the daemon and compares what it says
// of the step's directory with the record. ask asks the daemon again, for another try.
func (a adapter) keptByOwner(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, from, to *admin.Position, o operation, ask func() (*admin.Position, error)) (map[string]keptFile, error) {
	for try := 1; ; try++ {
		kept, err := t.replayed(ctx, v, m, from, to, o)
		if isUncertain(err) {
			return nil, err
		}
		if err == nil {
			err = o.matches(kept)
		}
		if !errors.Is(err, errInFlight) || try == 3 {
			return kept, err
		}
		select {
		case <-ctx.Done():
			return kept, err
		case <-time.After(cmp.Or(a.pause, time.Second)):
		}
		if to, err = ask(); err != nil {
			return kept, err
		}
	}
}

// replayed copies the owner's journal and replays the step's part of it.
func (t *Transport) replayed(ctx context.Context, v labrunner.SmokeVolume, m made, from, to *admin.Position, o operation) (map[string]keptFile, error) {
	s := script{name: "journal", body: journalBody, args: []string{v.HostDir, strconv.Itoa(maxJournal)}, output: maxJournal + maxOutput}
	judge := func(out []byte) (map[string]keptFile, error) { return replay(out, from, to, o) }
	if v.Formation != nil {
		want, err := formedRange(t.req.PlanHash, v, m, from, to)
		if err != nil {
			return nil, err
		}
		s.body, s.args[0] = formedJournal, v.ControlDir(t.req.Plan.RunID)+"/normal-journal/"+path.Dir(segment.OriginDirectory(want.Stream))
		judge = func(out []byte) (map[string]keptFile, error) { return replayFormed(out, want, o) }
	}
	out, err := t.script(ctx, Host, s)
	if err != nil {
		return nil, err
	}
	return judge([]byte(out))
}

// matches says what the owner kept otherwise than the record of the step.
func (o operation) matches(kept map[string]keptFile) error {
	want := slices.Clone(o.Unpredicted)
	for _, f := range o.Files {
		want = append(want, f.Name)
	}
	slices.Sort(want)
	got := slices.Sorted(maps.Keys(kept))
	if !slices.Equal(got, want) {
		err := refused("the owner kept %q, the record names %q", got, want)
		if slices.ContainsFunc(got, func(name string) bool { return strings.HasPrefix(name, ".nfs") }) {
			err = refused("%w: %w", errInFlight, err)
		}
		return err
	}
	for _, name := range got {
		if !kept[name].plain {
			return refused("%s is no plain file of this step on the owner", name)
		}
	}
	for _, f := range o.Files {
		k := kept[f.Name]
		if k.Size != uint64(f.Size) || k.SHA256 != f.SHA256 || f.Owner != nil && k.Owner != *f.Owner || f.Mode != "" && k.Mode != f.Mode {
			return refused("the owner kept %+v as %s, the record says %d bytes, %s, %+v, mode %q", k.said(), f.Name, f.Size, f.SHA256, f.Owner, f.Mode)
		}
	}
	if len(o.seen) != len(o.Unpredicted) {
		return refused("nobody read back %q", o.Unpredicted)
	}
	for i, name := range o.Unpredicted { // SQLite's
		if !strings.HasPrefix(string(kept[name].data), "SQLite format 3\x00") {
			return refused("%s on the owner is no database", name)
		}
		if s := o.seen[i]; kept[name].Size != uint64(s.Size) || kept[name].SHA256 != s.SHA256 { //nolint:gosec // readBack bounds it
			return refused("the owner kept %+v as %s, the client read %d bytes, %s", kept[name].said(), name, s.Size, s.SHA256)
		}
	}
	return nil
}

// said is without the content.
func (k keptFile) said() keptFile { k.data = nil; return k }

// replayed is a volume as far as the frames of one step make it.
type replayed struct {
	step    operation
	root    record.ObjectID          // of the export, as far as a frame named it
	inside  map[record.ObjectID]bool // the step's directory and all that was made in it
	names   map[record.ObjectID]map[string]record.ObjectID
	objects map[record.ObjectID]*object
	pending map[uint64]waiting
}

func newReplayed(o operation) *replayed {
	return &replayed{step: o, inside: map[record.ObjectID]bool{}, names: map[record.ObjectID]map[string]record.ObjectID{}, objects: map[record.ObjectID]*object{}, pending: map[uint64]waiting{}}
}

type object struct {
	meta record.Metadata
	data []byte
	made bool // in these frames
}

// waiting is a mutation without its commit.
type waiting struct {
	record.Mutation
	hash record.Hash
}

// replay applies the frames after from and up to to, all of them, and returns what the step's
// directory, made in them in the export's root, then holds. They change nothing else.
func replay(segments []byte, from, to *admin.Position, o operation) (map[string]keptFile, error) {
	if from == nil || to == nil || to.Sequence <= from.Sequence || from.Volume != to.Volume || from.Generation != to.Generation || from.Configuration != to.Configuration || from.Epoch != to.Epoch {
		return nil, refused("the daemon's position went from %+v to %+v", from, to)
	}
	r := newReplayed(o)
	next := from.Sequence + 1
	for len(segments) > 1 && next <= to.Sequence { // the last byte ends the script's line
		data, rest, err := oneSegment(segments)
		if err != nil {
			return nil, err
		}
		segments = rest
		for len(data) != 0 && next <= to.Sequence {
			if len(data) < frameHead || uint64(binary.BigEndian.Uint32(data[20:])) > uint64(len(data)) {
				return nil, refused("the journal ends within frame %d, before %d", next, to.Sequence)
			}
			frame := data[:binary.BigEndian.Uint32(data[20:])]
			f, err := record.Decode(frame)
			if err != nil {
				return nil, refused("frame of the journal: %w", err)
			}
			data = data[len(frame):]
			h := f.Header
			if h.Volume.String() != to.Volume || h.Generation.String() != to.Generation || h.Configuration.String() != to.Configuration || h.Epoch != to.Epoch {
				return nil, refused("frame %d is of volume %s, generation %s, not of %+v", h.Sequence, h.Volume, h.Generation, *to)
			}
			if h.Sequence < next {
				continue
			}
			if h.Sequence != next {
				return nil, refused("the journal has frame %d where %d is due", h.Sequence, next)
			}
			if err := r.frame(f, sha256.Sum256(frame)); err != nil {
				return nil, err
			}
			next++
		}
	}
	if next <= to.Sequence {
		return nil, refused("the journal ends before frame %d, the daemon is at %d", next, to.Sequence)
	}
	if len(r.pending) != 0 {
		return nil, refused("the journal has %d mutations without a commit up to frame %d", len(r.pending), to.Sequence)
	}
	return r.directory()
}

// oneSegment splits off the first segment that journalBody printed.
func oneSegment(out []byte) (data, rest []byte, err error) {
	line, _, _ := strings.Cut(string(out[:min(len(out), 1000)]), "\n")
	_, number, _ := strings.Cut(line, " ")
	size, err := strconv.ParseUint(number, 10, 32)
	if err != nil || uint64(len(out)-len(line)-1) < size {
		return nil, nil, refused("the journal did not arrive whole: %.200q", line)
	}
	out = out[len(line)+1:]
	return out[:size], out[size:], nil
}

// frame applies one frame. A mutation counts when its commit comes. Of the other kinds only
// those pass that change no name, attribute or content.
func (r *replayed) frame(f record.Record, hash record.Hash) error {
	n := f.Header.Sequence
	switch p := f.Payload.(type) {
	case record.Mutation:
		r.pending[n] = waiting{p, hash}
		return nil
	case record.Commit:
		at := p.Mutation.Position.Sequence
		m, ok := r.pending[at]
		if !ok || m.hash != p.Mutation.SHA256 {
			return refused("frame %d commits %d, which is not in this step or another one", n, at)
		}
		delete(r.pending, at)
		return r.apply(m.Mutation)
	case record.SegmentOpen, record.SegmentSeal, record.HandlePin, record.HandleRelease, record.Reclaim:
		return nil
	default:
		return refused("frame %d is %T, which this adapter cannot judge", n, p)
	}
}

func (r *replayed) apply(m record.Mutation) error {
	if err := r.ofTheStep(m.Redo); err != nil {
		return err
	}
	for _, e := range m.Redo.Entries {
		if r.names[e.Parent] == nil {
			r.names[e.Parent] = map[string]record.ObjectID{}
		}
		delete(r.names[e.Parent], e.Name)
		if e.After.Target != nil {
			r.names[e.Parent][e.Name] = *e.After.Target
		}
	}
	for _, e := range m.Redo.Objects {
		if r.objects[e.Object] == nil {
			r.objects[e.Object] = &object{made: e.ExpectedRevision == 0}
		}
		r.objects[e.Object].meta = e.After
	}
	if w, ok := m.Intent.Arguments.(record.Write); ok {
		o := r.objects[w.Object]
		if o == nil || w.Offset > maxKept || len(w.Data) > maxKept-int(w.Offset) {
			return refused("a write of %d bytes at %d is not the probe's", len(w.Data), w.Offset)
		}
		o.data = grown(o.data, int(w.Offset)+len(w.Data))
		copy(o.data[w.Offset:], w.Data)
	}
	for _, e := range m.Redo.Objects { // also a truncate, however it was asked for
		if o := r.objects[e.Object]; o.meta.Type == 1 && o.made {
			if o.meta.Size > maxKept {
				return refused("a file of %d bytes is not the probe's", o.meta.Size)
			}
			o.data = grown(o.data, int(o.meta.Size))[:o.meta.Size]
		}
	}
	return nil
}

// ofTheStep refuses a change outside the step's directory. That one name in the export's root
// is the step's, and so are the root's own attributes.
func (r *replayed) ofTheStep(redo record.Redo) error {
	for _, e := range redo.Entries {
		switch {
		case r.inside[e.Parent]:
		case e.Name == r.step.Directory && fileID(e.Parent) == r.step.RootFileID:
			r.root = e.Parent
		default:
			return refused("the step changed the name %q outside its directory", e.Name)
		}
		if e.After.Target != nil {
			r.inside[*e.After.Target] = true
		}
	}
	for _, e := range redo.Objects {
		if o := r.objects[e.Object]; e.ExpectedRevision != 0 && (o == nil || !o.made) && fileID(e.Object) != r.step.RootFileID {
			return refused("the step changed an object outside its directory")
		}
	}
	return nil
}

// fileID is what NFS clients see of an object, as internal/nfsfront makes it.
func fileID(id record.ObjectID) uint64 {
	return max(binary.BigEndian.Uint64(id.Allocation[:8])^binary.BigEndian.Uint64(id.Allocation[8:]), 1)
}

// grown is data with at least size bytes, the new ones zero.
func grown(data []byte, size int) []byte {
	if len(data) >= size {
		return data
	}
	return append(slices.Clone(data), make([]byte, size-len(data))...)
}

// directory lists the step's directory.
func (r *replayed) directory() (map[string]keptFile, error) {
	at, ok := r.names[r.root][r.step.Directory]
	if o := r.objects[at]; !ok || o == nil || !o.made || o.meta.Type != 2 {
		return nil, refused("the owner's journal has no directory %s made in this step", r.step.Directory)
	}
	kept := map[string]keptFile{}
	for name, id := range r.names[at] {
		o := r.objects[id]
		if o == nil {
			kept[name] = keptFile{}
			continue
		}
		kept[name] = keptFile{Size: o.meta.Size, SHA256: sum(o.data), Owner: owner{int(o.meta.UID), int(o.meta.GID)}, Mode: "0" + strconv.FormatUint(uint64(o.meta.Mode), 8), data: o.data, plain: o.made && o.meta.Type == 1}
	}
	return kept, nil
}

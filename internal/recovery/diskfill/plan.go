package diskfill

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/snapshot/book"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Journal is one journal under the authority, or the copy of one, and what the disk of the node lacks of it.
type Journal struct {
	Stream record.OriginStream
	Has    uint64 // the last frame on the disk
	Ends   uint64 // the last frame on any
	From   string // the disk that has that

	held []heldJournal // in the order of the disks
	best int           // in held
	cut  *segment.OwnCutEnd
	// kept are frames of reports behind the last frame of held, or from the first one on without one (reports.go).
	kept []keptFrame
}

// Half is whether the journal ends in half a frame that stays: it was never written whole, so nobody was told of it.
func (j Journal) Half() bool { return j.cut != nil && j.Ends == j.Has }

type heldJournal struct {
	disk  int
	src   *segment.OriginSource
	began bool // a frame behind the end, or the seal that goes before it
}

func (h heldJournal) end() uint64 { return h.src.Next() - 1 }

// Plan is what a fill brings.
type Plan struct {
	Journals []Journal
	Joins    []participant.Join
	Launches []record.UUID // starts of the node that its disk does not know
	later    cluster.Later // the same, if the node keeps them as a chain
	// NoStarts: a disk is named for its starts, and this one has them all.
	NoStarts bool
	// Silent are starts of the node that no disk has a frame of under the authority of now. No grant names one.
	Silent []record.UUID
	// Sets are snapshot sets that A or B knows and this disk does not: its own snapshots of them are gone or were never made.
	Sets  []record.UUID
	Bytes uint64
	// Unseen are the last certified frames of the partner that none of these disks has. If the partner runs, it has them.
	Unseen []record.NormalRef
	// Files are those of the authority that a new disk gets.
	Files []string
	// Attempts are the takeovers that A or B answered, and that this node may have answered on the disk that is gone. Its mark names them, so that the
	// daemon counts them as answered (cluster.FilledAttempts).
	Attempts []record.UUID
	untold   bool // the mark does not name all of them yet
	// Promise is the one that the disk takes over from A or B, by its name in the control directory, and empty if there is none or it is there.
	Promise string
	promise []byte
	// Begun: an earlier fill of this disk did not end.
	Begun bool
	// A and B are the nodes of the volume as it is now.
	A, B record.UUID
	// Successor: a takeover made that. The node comes back by its start alone then.
	Successor bool
	// Unserved: the node is the partner of an authority that never served (never.go), and B is the third node.
	Unserved bool
}

// Empty is whether the disk has everything.
func (p Plan) Empty() bool {
	return !p.Begun && !p.untold && len(p.Files) == 0 && p.Promise == "" && len(p.Joins) == 0 && len(p.Launches) == 0 && len(p.later.Starts) == 0 && !slices.ContainsFunc(p.Journals, func(j Journal) bool { return j.Ends > j.Has })
}

// Plan reads all the disks whole and changes nothing. Its error says why the disk cannot be filled from them.
func (h *Held) Plan(ctx context.Context) (p Plan, err error) {
	p.Successor = h.successor
	for _, name := range h.brings {
		if !here(filepath.Join(h.in.Control, filepath.Base(name))) {
			p.Files = append(p.Files, filepath.Base(name))
		}
	}
	p.A, p.B, p.Unserved = h.disks[1].node, h.disks[2].node, h.unserved
	if _, err := os.Lstat(filepath.Join(h.in.Control, cluster.FillBegunName)); err == nil {
		p.Begun = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return p, err
	}
	if p.Attempts, p.untold, err = h.later(); err != nil {
		return p, err
	}
	if err := h.promised(&p); err != nil {
		return p, err
	}
	if h.floors, err = h.earlier(ctx); err != nil {
		return p, err
	}
	w := &walk{h: h, streams: map[record.OriginStream]*Journal{}, grants: map[record.UUID]record.NormalRef{}, wrote: map[record.UUID]bool{}}
	for i := range h.disks {
		if err := w.list(ctx, i); err != nil {
			return p, err
		}
	}
	known := map[floor]bool{}
	for s := range w.streams {
		known[floorOf(s)] = true
	}
	for f, had := range h.floors {
		if !known[f] && had > 0 {
			return p, tooOld(f, had, 0)
		}
	}
	for _, j := range w.inOrder() {
		if err := w.read(ctx, j); err != nil {
			return p, err
		}
		p.Bytes += w.missing
	}
	if err := w.reports(ctx); err != nil {
		return p, err
	}
	for _, j := range w.streams {
		for _, f := range j.kept {
			p.Bytes += record.DiskOf(f.raw)
		}
	}
	for _, m := range w.manifests {
		if j := w.streams[m.ref.Stream]; j != nil && m.ref.Sequence <= j.Ends && j.has(ctx, m.ref) == nil {
			continue // a later attempt brought the recovery to the other node, or it is on a disk of --own
		}
		return p, refused("node %s has the manifest of a takeover that this node took part in (frame %d of its journal %s): that one came to its I2, and its recovery, frame %d of journal %s, is on none of these disks. Etcd may have its authority already. "+
			"See docs/spec/Takeover/24-a-new-disk.md, A disk that is lost within a takeover", m.by.Stream.Origin, m.by.Sequence, m.by.Stream.Journal, m.ref.Sequence, m.ref.Stream.Journal)
	}
	if h.unserved {
		if err := w.prepared(); err != nil {
			return p, err
		}
	}
	if p.Unseen, err = w.named(ctx); err != nil {
		return p, err
	}
	for _, j := range w.inOrder() {
		if err := w.began(j); err != nil {
			return p, err
		}
		p.Journals = append(p.Journals, *j)
	}
	if p.Joins, err = h.joins(); err != nil {
		return p, err
	}
	if err := h.launches(ctx, w, &p); err != nil {
		return p, err
	}
	if p.Sets, err = h.sets(ctx); err != nil {
		return p, err
	}
	return p, h.room(ctx, p)
}

// later looks for the takeovers against the authority that another disk knows of and this one does not. The node may have answered them on the disk that
// is gone. A new disk goes on all the same (docs/spec/Takeover/24-a-new-disk.md, "A disk that is lost within a takeover"), and the caller is told of them.
// For an older one there can be a newer disk of this node, which would be the one to fill, so that is refused.
func (h *Held) later() (open []record.UUID, untold bool, err error) {
	mine, _, err := h.disks[0].attempts(h.hash)
	if err != nil {
		return nil, false, err
	}
	told, err := cluster.FilledAttempts(h.in.Control)
	if err != nil {
		return nil, false, refused("the mark of an earlier fill: %w", err)
	}
	open = told[hex.EncodeToString(h.hash[:])]
	for _, id := range open {
		mine = append(mine, id.String())
	}
	for _, d := range h.disks[1:3] {
		theirs, _, err := d.attempts(h.hash)
		if err != nil {
			return nil, false, err
		}
		for _, a := range theirs {
			switch {
			case slices.Contains(mine, a):
			case h.in.NewDisk:
				id, err := fsapi.ParseUUID(a)
				if err != nil {
					return nil, false, refused("%s has an answer to the takeover %s: %w", d.name, a, err)
				}
				open, untold = append(open, id), true
			default:
				return nil, false, refused("%s knows a takeover %s that this disk does not know. This node may have answered it on a newer disk. If there is one, fill that. "+
					"If it is gone for good, give the node a new, empty one (--new-disk)", d.name, a)
			}
		}
	}
	for _, d := range h.ofThisNode() {
		said, err := d.said(h.hash)
		if err != nil {
			return nil, false, err
		}
		for _, f := range said {
			if same, err := sameFile(filepath.Join(d.dir, f), filepath.Join(h.in.Control, f)); err != nil {
				return nil, false, refused("%s: %w", d.name, err)
			} else if same {
				continue
			}
			if d.name == nameStarts {
				return nil, false, refused("%s has %s, and this disk does not. What this node promised or answered to a takeover there can rest on its damaged journals, so it does not come back from an older disk. "+
					"Do not leave --starts out because of this: without it nothing here would know of that word", d.name, f)
			}
			return nil, false, refused("%s has %s, a promise or an answer to a takeover, and this disk does not. So it is the one that this node ran on last: fill that one, and name this one by --own", d.name, f)
		}
	}
	slices.SortFunc(open, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	return slices.Compact(open), untold, nil
}

// ofThisNode are the other disks of the node itself.
func (h *Held) ofThisNode() []disk {
	out := slices.Clone(h.disks[3:])
	if h.last != nil {
		out = append(out, *h.last)
	}
	return out
}

// said lists the files with what the node gave away to takeovers of the authority: its promises, its answers, and the reports that it sealed. Each is
// written once. A takeover has several answers, so its name alone does not say how far the node went with it.
func (d disk) said(authority record.Hash) ([]string, error) {
	out, err := files(d.dir, promise.Directory)
	if err != nil {
		return nil, refused("%s: %w", d.name, err)
	}
	counts, others, err := d.attempts(authority)
	if err != nil {
		return nil, err
	}
	for _, top := range []string{participant.Directory, normalnode.ReportSealDirectory} {
		all, err := files(d.dir, top)
		if err != nil {
			return nil, refused("%s: %w", d.name, err)
		}
		for _, f := range all {
			if a := filepath.Base(filepath.Dir(f)); slices.Contains(counts, a) || !slices.Contains(others, a) {
				out = append(out, f)
			}
		}
	}
	return slices.DeleteFunc(out, func(f string) bool {
		// A counter is what the node read in etcd by itself, and it reads it again. Nobody was given anything.
		return strings.HasSuffix(f, ".tmp") || strings.HasSuffix(f, promise.CounterSuffix)
	}), nil
}

func sameFile(x, y string) (bool, error) {
	a, err := os.ReadFile(x)
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(y)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return bytes.Equal(a, b), err
}

func here(name string) bool { _, err := os.Lstat(name); return err == nil }

// attempts lists the takeovers against the authority that a node answered, and the others.
func (d disk) attempts(authority record.Hash) (out, others []string, err error) {
	all, err := files(d.dir, participant.Directory)
	if err != nil {
		return nil, nil, refused("%s: %w", d.name, err)
	}
	for _, f := range all {
		if strings.HasSuffix(f, ".tmp") {
			continue // never renamed, so nobody got it
		}
		raw, err := os.ReadFile(filepath.Join(d.dir, f))
		if err != nil {
			return nil, nil, refused("%s: %w", d.name, err)
		}
		a, err := participant.DecodeAnswer(raw)
		if err != nil {
			return nil, nil, refused("%s has an answer to a takeover that cannot be read, %s: %w", d.name, f, err)
		}
		if slices.ContainsFunc(a.Results, func(r participant.Result) bool { return r.Predecessor == authority }) {
			out = append(out, filepath.Base(filepath.Dir(f)))
		} else {
			others = append(others, filepath.Base(filepath.Dir(f)))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), others, nil
}

// files lists the files below dir/top, each from dir on. Without top there are none.
func files(dir, top string) (out []string, err error) {
	err = filepath.WalkDir(filepath.Join(dir, top), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, name)
		out = append(out, rel)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) && !here(filepath.Join(dir, top)) {
		return nil, nil
	}
	return out, err
}

// named is a frame that by names.
type named struct{ ref, by record.NormalRef }

// walk reads the journals of all disks and what they name.
type walk struct {
	h       *Held
	streams map[record.OriginStream]*Journal
	names   []named // the frames that a certificate chose, or that a node confirmed
	grants  map[record.UUID]record.NormalRef
	wrote   map[record.UUID]bool // the starts of the node with a frame
	kept    []keptFrame          // of reports of the node
	// manifests are the recoveries of the node that an attempt at its I2 names.
	manifests []named
	missing   uint64 // the bytes that the last read found missing
	opened    bool   // the launch that the authority names for the sequencer has a frame (never.go)
}

func (w *walk) inOrder() (out []*Journal) {
	for _, j := range w.streams {
		out = append(out, j)
	}
	slices.SortFunc(out, func(x, y *Journal) int {
		return strings.Compare(segment.OriginDirectory(x.Stream), segment.OriginDirectory(y.Stream))
	})
	return out
}

func (w *walk) list(ctx context.Context, at int) error {
	d, b := w.h.disks[at], segment.ReadOnly(w.h.disks[at].journal)
	if _, err := b.Stat(ctx, receiver.LostRoot); err == nil {
		return refused("%s has the trace of a loss (%s): it lacks frames that it once confirmed", d.name, receiver.LostRoot)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return refused("%s: %w", d.name, err)
	}
	for _, v := range w.h.authority.Volumes {
		own, err := segment.OriginStreams(ctx, b, w.h.authority.Cluster, v.Volume, d.node)
		if err != nil {
			return refused("%s: %w", d.name, err)
		}
		for _, s := range own {
			if !rollback.Wrote(w.h.authority, s) {
				continue
			}
			for _, dir := range []string{segment.TornEvidenceDirectory(s), segment.SuffixEvidenceDirectory(s)} {
				if _, err := b.Stat(ctx, dir); err == nil {
					return refused("%s: an end of the journal %s was set aside", d.name, s.Journal)
				} else if !errors.Is(err, fs.ErrNotExist) {
					return refused("%s: %w", d.name, err)
				}
			}
			src, cut, err := segment.LookAtOriginSource(ctx, b, s, w.h.in.Limits)
			if err == nil {
				err = w.take(at, s, src, cut)
			}
			if err != nil {
				return refused("%s, journal %s: %w", d.name, s.Journal, err)
			}
		}
	}
	copies, err := receiver.LookAtCopies(ctx, b, w.h.authority, d.node, w.h.in.Limits, &segment.OriginLooks{})
	if err != nil {
		return refused("%s: %w", d.name, err)
	}
	for _, c := range copies {
		if c.Err == nil {
			c.Err = w.take(at, c.Stream, c.Source, c.Cut)
		}
		if c.Err != nil {
			return refused("%s, copy of the journal %s of node %s: %w", d.name, c.Stream.Journal, c.Stream.Origin, c.Err)
		}
	}
	return nil
}

func (w *walk) take(at int, s record.OriginStream, src *segment.OriginSource, cut *segment.OwnCutEnd) error {
	if len(src.Anchors()) > 0 {
		return errors.New("its first frames were released, so nobody can compare them")
	}
	j := w.streams[s]
	if j == nil {
		j = &Journal{Stream: s}
		w.streams[s] = j
	}
	j.held = append(j.held, heldJournal{at, src, cut != nil || sealed(src)})
	if at == 0 {
		j.Has, j.cut = src.Next()-1, cut
	}
	if last := len(j.held) - 1; j.held[last].end() > j.held[j.best].end() {
		j.best = last
	}
	j.Ends, j.From = j.held[j.best].end(), w.h.disks[j.held[j.best].disk].name
	return nil
}

// sealed: a copy gets the seal of its last segment only with the next frame at hand (docs/spec/Takeover/13-building-the-messages.md, "An end that was
// never written").
func sealed(src *segment.OriginSource) bool {
	all := src.Instances()
	return len(all) > 0 && all[len(all)-1].Sealed
}

// read goes through the longest one, and holds every other one against it.
func (w *walk) read(ctx context.Context, j *Journal) error {
	w.missing = 0
	if err := w.ends(j); err != nil {
		return err
	}
	best := j.held[j.best]
	_, err := best.src.EachDecodedBackIn(ctx, 1, j.Ends, func(raw []byte, f record.NamedFrame) (bool, error) {
		n := f.Ref.Sequence
		for i, o := range j.held {
			if i == j.best || n > o.end() {
				continue
			}
			if _, err := o.src.Read(ctx, f.Ref); err != nil {
				return false, fmt.Errorf("frame %d is another one than on %s: %w", n, w.h.disks[o.disk].name, err)
			}
		}
		if n > j.Has {
			w.missing += record.DiskOf(raw)
		}
		if n == j.Has+1 && j.cut != nil && !j.cut.Seal && !bytes.HasPrefix(raw, j.cut.Bytes) {
			return false, fmt.Errorf("frame %d is another one than the half one on this disk", n)
		}
		return true, w.frame(f)
	})
	if err != nil {
		return refused("journal %s of node %s, from %s: %w", j.Stream.Journal, j.Stream.Origin, j.From, err)
	}
	return nil
}

// ends looks at the ends alone. A writes each frame before anybody else gets it, so a picture of A that ends below a copy is older than that copy,
// and what A certified in between is in neither.
func (w *walk) ends(j *Journal) error {
	at := func(name string) (end uint64) {
		for _, h := range j.held {
			if w.h.disks[h.disk].name == name {
				end = h.end()
			}
		}
		return end
	}
	if j.Stream.Origin == w.h.authority.Sequencer.Node && at(nameA) < j.Ends {
		return refused("the picture of A is too old: its own journal %s ends there at frame %d, and %s has frame %d. Make new ones, of B first and then of A. If A is lost and "+
			"there is no picture of it from after that, this disk cannot be filled", j.Stream.Journal, at(nameA), j.From, j.Ends)
	}
	if j.Stream.Origin != w.h.in.Node && j.Half() {
		return refused("the copy of the journal %s of node %s ends in half a frame on this disk, and no other disk has the whole one. Make new pictures", j.Stream.Journal, j.Stream.Origin)
	}
	if had := w.h.floors[floorOf(j.Stream)]; j.Ends < had {
		return tooOld(floorOf(j.Stream), had, j.Ends)
	}
	return nil
}

// began refuses the beginning of a frame of this node that nobody has whole. This node had it on the disk that is gone, and a takeover would stop at it
// with the volume closed.
func (w *walk) began(j *Journal) error {
	for _, h := range j.held {
		if d := w.h.disks[h.disk]; h.began && h.end() == j.Ends && j.Stream.Origin == w.h.in.Node && d.node != w.h.in.Node {
			return refused("%s has the beginning of frame %d of this node's journal %s, and no disk has all of it. If that stays in a newer picture, this disk cannot be filled", d.name, j.Ends+1, j.Stream.Journal)
		}
	}
	return nil
}

func tooOld(f floor, had, ends uint64) error {
	return refused("an earlier fill of this disk knew frame %d of journal %s of node %s, and these disks end at %d. Give it the disks of then, or newer pictures", had, f.journal, f.origin, ends)
}

// frame notes what f names.
func (w *walk) frame(f record.NamedFrame) error {
	if k := f.Ref.Kind; k >= record.TxnSessionKind && k <= record.TxnCompleteKind {
		return fmt.Errorf("frame %d is of a transaction, for which this is not built", f.Ref.Sequence)
	}
	if err := w.idle(f.Ref); err != nil {
		return err
	}
	if f.Ref.Stream.Origin == w.h.in.Node && f.Ref.Creator.Node == w.h.in.Node {
		w.wrote[f.Ref.Creator.Incarnation] = true
	}
	switch p := f.Payload.(type) {
	case record.NormalGrant:
		if p.OriginLaunch.Node == w.h.in.Node {
			w.grants[p.OriginLaunch.Incarnation] = f.Ref
		}
	case record.SlotSelection:
		w.names = append(w.names, named{p.Choice, f.Ref})
	case record.NormalResult:
		w.names = append(w.names, named{p.Selected.Certificate, f.Ref})
	case record.NormalFrontier:
		c, err := receiver.ValidateCheckpoint(f.NormalRecord)
		if err != nil {
			return err
		}
		if c.Durable > 0 {
			w.names = append(w.names, named{c.Sources[0].Last, f.Ref})
		}
	case record.ForwardedReport:
		if p.Original.Stream.Origin == w.h.in.Node {
			w.kept = append(w.kept, keptFrame{p.Original, f.Ref, bytes.Clone(p.Frame)})
		}
	case record.TransitionManifest:
		for _, ref := range p.Recoveries {
			if ref.Stream.Origin == w.h.in.Node {
				w.manifests = append(w.manifests, named{ref, f.Ref})
			}
		}
	}
	return nil
}

// named wants every frame of this node that something names, and every frame that this node itself names: its own work, and what it said that it has. A
// certificate of A names the last frame of a write, and the others lie before it. What A and B say of each other is no matter of this disk: they write on,
// and A certifies a write of B before its own copy has it.
// What the partner's picture lacks of its own frames is only told: the picture can be an old one, and the operator knows whether that node runs.
func (w *walk) named(ctx context.Context) (unseen []record.NormalRef, err error) {
	last := map[record.OriginStream]record.NormalRef{}
	for _, n := range w.names {
		ref := n.ref
		if !rollback.Wrote(w.h.authority, ref.Stream) {
			continue
		}
		j := w.streams[ref.Stream]
		missing := j == nil || ref.Sequence > j.Ends
		if self := w.h.in.Node; ref.Stream.Origin != self && n.by.Stream.Origin != self {
			if missing && ref.Stream.Origin == w.h.authority.OwnerPartner.Node && ref.Sequence > last[ref.Stream].Sequence {
				last[ref.Stream] = ref
			}
			continue
		}
		if missing {
			return nil, fmt.Errorf("%w: frame %d of journal %s of node %s. Frame %d of journal %s of node %s says that it was certified or confirmed. If the picture of A or B is from "+
				"before the stop of this node, or is a copy that was made while its daemon ran, make a new one", ErrMissing, ref.Sequence, ref.Stream.Journal, ref.Stream.Origin,
				n.by.Sequence, n.by.Stream.Journal, n.by.Stream.Origin)
		}
		if err := j.has(ctx, ref); err != nil {
			return nil, refused("frame %d of journal %s of node %s is not the one that was certified or confirmed: %w", ref.Sequence, ref.Stream.Journal, ref.Stream.Origin, err)
		}
	}
	for _, j := range slices.SortedFunc(maps.Keys(last), func(x, y record.OriginStream) int { return strings.Compare(x.Journal.String(), y.Journal.String()) }) {
		unseen = append(unseen, last[j])
	}
	return unseen, nil
}

// all are the disks with that of --starts, whose journals nobody reads.
func (h *Held) all() []disk { return append(slices.Clone(h.disks[:3]), h.ofThisNode()...) }

// joins are the join records under the authority that this disk lacks.
func (h *Held) joins() (out []participant.Join, err error) {
	seen := map[record.Launch]participant.Join{}
	for i, d := range h.all() {
		all, err := h.joinsOf(d)
		if err != nil {
			return nil, refused("%s: %w", d.name, err)
		}
		for _, j := range all {
			if had, ok := seen[j.Daemon]; ok && had != j {
				return nil, refused("%s has another join record of launch %s of node %s", d.name, j.Daemon.Incarnation, j.Daemon.Node)
			} else if !ok && i > 0 {
				out = append(out, j)
			}
			seen[j.Daemon] = j
		}
	}
	return out, nil
}

func (h *Held) joinsOf(d disk) (out []participant.Join, err error) {
	names, err := files(d.dir, filepath.Join(participant.JoinDirectory, h.in.Cluster.String(), hex.EncodeToString(h.hash[:])))
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if strings.HasSuffix(name, ".tmp") {
			continue // never renamed, so nobody was told that it is there
		}
		raw, err := os.ReadFile(filepath.Join(d.dir, name))
		if err != nil {
			return nil, err
		}
		j, err := participant.DecodeJoin(h.in.Cluster, raw)
		if err == nil && j.Authority != h.hash {
			err = errors.New("it is of another authority")
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, j)
	}
	return out, nil
}

// launches finds the starts of the node that its disk does not know, and those of which nobody has a frame.
func (h *Held) launches(ctx context.Context, w *walk, p *Plan) error {
	mine, err := launchesOf(h.disks[0])
	if err != nil {
		return err
	}
	known := map[record.UUID]bool{}
	for id := range w.wrote {
		known[id] = true
	}
	for id, ref := range w.grants {
		if known[id] = true; !w.wrote[id] {
			return fmt.Errorf("%w: A granted a write to launch %s of this node (frame %d of its journal %s), and none of the disks has a journal of that launch", ErrMissing, id, ref.Sequence, ref.Stream.Journal)
		}
	}
	for _, id := range h.marked {
		known[id] = true
	}
	for _, d := range h.all() {
		joins, err := h.joinsOf(d)
		if err != nil {
			return refused("%s: %w", d.name, err)
		}
		for _, j := range joins {
			if j.Daemon.Node == h.in.Node {
				known[j.Daemon.Incarnation] = true
			}
		}
		if d.node == h.in.Node {
			all, err := launchesOf(d)
			if err != nil {
				return err
			}
			for _, id := range all {
				known[id] = true
			}
		}
	}
	for id := range known {
		if !slices.Contains(mine, id) {
			p.Launches = append(p.Launches, id)
		}
		if !w.wrote[id] {
			p.Silent = append(p.Silent, id)
		}
	}
	byBytes := func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) }
	slices.SortFunc(p.Launches, byBytes)
	slices.SortFunc(p.Silent, byBytes)
	p.NoStarts = h.last != nil && len(p.Launches) == 0
	ordered, err := cluster.OrdersLaunches(ctx, h.disks[0].control)
	if err != nil {
		return err
	}
	if ordered {
		return h.chain(ctx, p)
	}
	for _, d := range h.ofThisNode() {
		if other, err := cluster.OrdersLaunches(ctx, d.control); err != nil {
			return err
		} else if other {
			return refused("%s keeps the starts of this node as a chain (--ordered), and this disk does not: it is from within the first start, and no start would go on here", d.name)
		}
	}
	return nil
}

// chain finds the missing starts of a node whose first start was an ordered one. Only another disk of the node knows their order. If one has them all, each
// gets its place behind the others. But a restart with all_origin_takeover is an ordinary one, which has no place in the chain and needs none. So
// otherwise they are only recorded. Every start that anybody knows has to be on a disk of this node.
func (h *Held) chain(ctx context.Context, p *Plan) error {
	self := cluster.Identity{Cluster: h.in.Cluster, Node: h.in.Node}
	var reasons error
	for _, d := range h.ofThisNode() {
		later, err := cluster.LaterLaunches(ctx, h.disks[0].control, d.control, self)
		if err != nil {
			reasons = errors.Join(reasons, fmt.Errorf("%s: %w", d.name, err))
			continue
		}
		lacks := slices.DeleteFunc(slices.Clone(p.Launches), func(id record.UUID) bool { return starts(later, id) })
		if len(lacks) > 0 {
			reasons = errors.Join(reasons, fmt.Errorf("%s does not know the starts %s", d.name, lacks))
			continue
		}
		p.later = later
		return nil
	}
	var later cluster.Later
	named := map[record.UUID]bool{} // starts without a place on the other disks
	for _, d := range h.ofThisNode() {
		l, others, err := cluster.ChainAndOthers(ctx, h.disks[0].control, d.control, self)
		if err != nil {
			continue // it is among the reasons
		}
		maps.Copy(named, others)
		if len(l.Starts) > len(later.Starts) {
			later = l
		}
	}
	if slices.ContainsFunc(p.Launches, func(id record.UUID) bool { return !named[id] && !starts(later, id) }) {
		return refused("this node keeps its starts as a chain (--ordered), and this disk lacks some that other disks know (%s). Name the disk that it ran on last by --own, or by --starts if its journals are damaged%s", p.Launches, because(reasons))
	}
	_, others, err := cluster.ChainAndOthers(ctx, h.disks[0].control, h.disks[0].control, self)
	if err != nil {
		return refused("the starts of this disk are no whole chain (--ordered). Take another older disk%s", because(errors.Join(reasons, err)))
	}
	if p.Begun && slices.ContainsFunc(h.marked, func(id record.UUID) bool { return others[id] && !named[id] && !starts(later, id) }) {
		return refused("the fill that was stopped began to bring the starts of another disk, and none that is named now has them all. Name it again, by --own or --starts. "+
			"If it is gone, begin anew with the same older disk as it was before the fill%s", because(reasons))
	}
	p.later = later
	return nil
}

func starts(l cluster.Later, id record.UUID) bool {
	return slices.ContainsFunc(l.Starts, func(one cluster.Identity) bool { return one.Incarnation == id })
}

func because(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}

func launchesOf(d disk) (out []record.UUID, err error) {
	all, err := files(d.dir, "incarnations")
	if err != nil {
		return nil, refused("%s: %w", d.name, err)
	}
	for _, f := range all {
		text, ok := strings.CutSuffix(filepath.Base(f), ".json")
		if !ok && strings.HasSuffix(f, ".json.tmp") {
			continue // of a fill that did not end
		}
		id, err := fsapi.ParseUUID(text)
		if err != nil || !ok {
			return nil, refused("%s: %s is no start of a node", d.name, f)
		}
		out = append(out, id)
	}
	return out, nil
}

// sets lists the snapshot sets of which A or B has a record and this disk has none.
func (h *Held) sets(ctx context.Context) (out []record.UUID, err error) {
	var mine []record.UUID
	for i, d := range h.disks[:3] {
		all, err := h.setsOf(ctx, d)
		if err != nil {
			return nil, refused("%s: its book of the snapshot sets: %w", d.name, err)
		}
		if i == 0 {
			mine = all
			continue
		}
		for _, id := range all {
			if !slices.Contains(mine, id) && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func (h *Held) setsOf(ctx context.Context, d disk) (out []record.UUID, err error) {
	k, err := book.Read(ctx, picture{segment.ReadOnly(d.control)}, "snapshot-records.log", record.Launch{Node: d.node, Incarnation: record.UUID{6: 0x40, 8: 0x80, 15: 1}}, h.in.Cluster, h.authority.Volumes[0].Volume)
	for _, raw := range k.Frames {
		r, bad := record.DecodeNormal(raw)
		if err = errors.Join(err, bad); err != nil {
			break
		}
		if b, ok := r.Payload.(record.SnapshotBarrier); ok {
			out = append(out, b.Set)
		}
	}
	return out, err
}

// picture is a disk that takes no write and may be a snapshot. The book is opened as a daemon does it, which syncs it: here that says nothing.
type picture struct{ segment.Backend }

func (p picture) Open(ctx context.Context, name string, _ int, perm fs.FileMode) (vfs.File, error) {
	f, err := p.Backend.Open(ctx, name, os.O_RDONLY, perm)
	if err != nil {
		return nil, err
	}
	return pictureFile{f}, nil
}

func (picture) SyncDir(context.Context, string) error { return nil }

type pictureFile struct{ vfs.File }

func (pictureFile) Sync(context.Context) error { return nil }

func (h *Held) room(ctx context.Context, p Plan) error {
	s, err := h.disks[0].journal.Space(ctx)
	if err != nil {
		return err
	}
	if want := p.Bytes + 64<<20; s.Free < want {
		return refused("%d bytes are missing, and the disk has only %d free", p.Bytes, s.Free)
	}
	return nil
}

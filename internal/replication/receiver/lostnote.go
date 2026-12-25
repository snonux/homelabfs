package receiver

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The note of a loss (task 9d5, way 1 and condition P3 of docs/design/Core-client-release.md,
// "How a loss ends"). A disk that lost confirmed frames of a journal can have lost later ones
// too, and once the confirmed ones are back nothing else would show that. So the note is
// durable before the copy takes the first frame again. It is written for every journal on the
// disk, since the same fault can have taken the end of each. It stays for good, one for each
// journal: journal-witness reads it, and that node's witness for the journal is never clean any more.

// lossNote is the file in lostRoot/<stream>. Its name is all that counts; the text is for people.
const lossNote = "lost"

// lostBehind returns the highest confirmed frame behind the end of c, 0 if there is none. A
// missing frame within the copy is no such loss: a read failed, or another frame is there.
func (c *copyState) lostBehind() (last uint64) {
	for _, ref := range c.missing {
		if ref.Sequence > c.through {
			last = max(last, ref.Sequence)
		}
	}
	return last
}

// noteLoss makes the notes durable, for every journal on the disk: what was lost with these
// frames can be the last frame of any of them, which no checkpoint names yet. Without all of
// them the copy may take no frame, so an error closes it until the next Open. It keeps
// lacking the frames until then, so a start that dies between two notes is followed by one
// that finds the loss again.
func (r *Receiver) noteLoss(ctx context.Context, c *copyState, confirmed uint64) error {
	text := fmt.Sprintf("This disk lost confirmed frames. Its copy of journal %s ended at frame %d, and this node had confirmed frame %d.\n", c.stream.Journal, c.through, confirmed)
	if err := r.noteAll(ctx, text, c.stream); err != nil {
		return c.unnoted(err)
	}
	return nil
}

func (c *copyState) unnoted(err error) error {
	c.state, c.err = StateFailed, fmt.Errorf("receiver: the loss of confirmed frames cannot be noted, so the copy takes none: %w", err)
	return c.err
}

// noteAll notes the journals that lie on this disk, and more. The present own journal is among
// them if it has a frame. One that begins later has no note. The order is the spec's ("The
// noting is whole"; REVIEW-cl5.md, M1): the own journals first, then the others, and last the
// list of the own journals that have a note. Whoever finds that list whole, with each of its
// names noted and no noted own journal beside it, knows that no own journal which was here
// at a noting is without a note.
func (r *Receiver) noteAll(ctx context.Context, text string, more ...record.OriginStream) error {
	streams, err := r.journalsHere(ctx)
	if err != nil {
		return err
	}
	if err := r.ownTree(ctx); err != nil {
		return err
	}
	listed, err := r.readNotedOwn(ctx)
	if err != nil {
		return err
	}
	streams = slices.AppendSeq(append(append(streams, more...), listed...), maps.Keys(r.streams)) // also one whose directory is gone
	streams = slices.AppendSeq(streams, maps.Keys(r.departed))
	// First the own journals that the list does not name, then those that it names, then the rest.
	// A listed journal whose note is gone is the only sign of a later loss; it must stay until
	// each journal that could prove falsely has its note (REVIEW-cl5.md, N1).
	rank := func(s record.OriginStream) int {
		switch {
		case !r.own(s):
			return 2
		case slices.Contains(listed, s):
			return 1
		}
		return 0
	}
	slices.SortStableFunc(streams, func(x, y record.OriginStream) int { return cmp.Compare(rank(x), rank(y)) })
	for _, s := range streams {
		if err := r.writeLossNote(ctx, s, text); err != nil {
			return err
		}
	}
	return r.writeNotedOwn(ctx, listed)
}

// own: s is a journal of this node, or of a node that has a journal in the own tree: the scan
// of the repair takes every journal there as own, and all have one rule (REVIEW-cl5.md, N3).
func (r *Receiver) own(s record.OriginStream) bool {
	return s.Origin == r.cfg.Self.Node || r.ownToo[s.Origin]
}

// ownTree reads whose journals the own tree has.
func (r *Receiver) ownTree(ctx context.Context) error {
	here, err := r.streamsBelow(ctx, originRoot, nil)
	if r.ownToo == nil {
		r.ownToo = map[record.UUID]bool{}
	}
	for _, s := range here {
		r.ownToo[s.Origin] = true
	}
	return err
}

// ErrNotingUnfinished: the notes of a loss on this disk are not whole and could not be made
// whole, so the receiver opens no copy.
var ErrNotingUnfinished = errors.New("receiver: the notes of a loss on this disk are not whole, and this start could not finish them")

const notedOwnFile = lostRoot + "/" + segment.NotedOwnName

// readNotedOwn returns the names in the list; nil if there is no list.
func (r *Receiver) readNotedOwn(ctx context.Context) ([]record.OriginStream, error) {
	raw, err := readBounded(ctx, r.cfg.Backend, notedOwnFile, segment.MaxNotedOwn)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		var listed []record.OriginStream
		if listed, err = decodeNotedOwn(raw); err == nil {
			return listed, nil
		}
	}
	return nil, fmt.Errorf("%w: %s cannot be read: %w. What to do: stop this node, move that file out of the journal root, keep it, and start again; the start then notes every journal on the disk and writes the list anew", ErrNotingUnfinished, notedOwnFile, err)
}

// decodeNotedOwn reads a whole list whose names are journals; not nil without an error.
func decodeNotedOwn(raw []byte) ([]record.OriginStream, error) {
	names, err := segment.DecodeNotedOwn(raw)
	if err != nil {
		return nil, err
	}
	out := make([]record.OriginStream, 0, len(names))
	for _, name := range names {
		s, ok := record.OriginStream{}, false
		if parts := strings.Split(name, "/"); len(parts) == 7 {
			s, ok = streamAt(parts)
		}
		if !ok {
			return nil, fmt.Errorf("%q names no journal", name)
		}
		out = append(out, s)
	}
	return out, nil
}

// ownNoted lists this node's own journals that have a note on the disk, or the directory of one.
func (r *Receiver) ownNoted(ctx context.Context) ([]record.OriginStream, error) {
	noted, err := r.streamsBelow(ctx, lostRoot, nil)
	return slices.DeleteFunc(noted, func(s record.OriginStream) bool { return !r.own(s) }), err
}

// writeNotedOwn makes the list durable: what it had, and every own journal with a note.
func (r *Receiver) writeNotedOwn(ctx context.Context, listed []record.OriginStream) error {
	own, err := r.ownNoted(ctx)
	if err != nil {
		return err
	}
	if noted, err := r.streamsBelow(ctx, lostRoot, nil); err != nil || len(noted) == 0 && listed == nil {
		return err // nothing was noted: a disk without a note needs no list
	}
	names := make([]string, 0, len(own)+len(listed))
	for _, s := range append(own, listed...) {
		names = append(names, streamSuffix(s))
	}
	raw, err := segment.EncodeNotedOwn(names)
	if err != nil {
		return err
	}
	if old, err := readBounded(ctx, r.cfg.Backend, notedOwnFile, segment.MaxNotedOwn); err == nil && bytes.Equal(old, raw) {
		return r.cfg.Backend.SyncDir(ctx, lostRoot)
	}
	if err := mkdirAll(ctx, r.cfg.Backend, lostRoot); err != nil {
		return err
	}
	return publish(ctx, r.cfg.Backend, lostRoot, segment.NotedOwnName, raw, nil)
}

// finishNoting is the first thing that Open does to the disk: if it has notes of a loss and
// they are not whole (a build before the list wrote them, a noting was cut off, or a note
// that the list names is gone), every journal on the disk is noted and the list is written.
func (r *Receiver) finishNoting(ctx context.Context) error {
	noted, err := r.streamsBelow(ctx, lostRoot, nil)
	if err = errors.Join(err, r.ownTree(ctx)); err != nil {
		return fmt.Errorf("%w: %w", ErrNotingUnfinished, err)
	}
	listed, err := r.readNotedOwn(ctx)
	if err != nil {
		return err
	}
	whole := listed != nil || len(noted) == 0
	for _, s := range listed {
		whole = whole && slices.Contains(noted, s)
	}
	for _, s := range noted {
		whole = whole && (!r.own(s) || slices.Contains(listed, s))
	}
	if whole {
		return nil
	}
	if err := r.noteAll(ctx, unfinishedText); err != nil {
		return fmt.Errorf("%w: %w", ErrNotingUnfinished, err)
	}
	return nil
}

const unfinishedText = "The notes of an earlier loss on this disk were not whole: a build before the list of noted own journals wrote them, the noting was cut off, or a note was gone. So every journal that was on the disk at this start has the note.\n"

func (r *Receiver) writeLossNote(ctx context.Context, s record.OriginStream, text string) error {
	if r.noted[s] {
		return nil
	}
	dir := lostRoot + "/" + streamSuffix(s)
	if err := mkdirAll(ctx, r.cfg.Backend, dir); err != nil {
		return err
	}
	names, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return err
	}
	if slices.Contains(names, lossNote) { // of an earlier loss, or of a start that died before the sync
		err = r.cfg.Backend.SyncDir(ctx, dir)
	} else {
		err = publish(ctx, r.cfg.Backend, dir, lossNote, []byte(text), nil)
	}
	if err == nil {
		r.noted[s] = true
	}
	return err
}

// journalsHere lists every copy on this disk and every own journal that has a file, whatever
// the volume, the epoch and the origin.
func (r *Receiver) journalsHere(ctx context.Context) ([]record.OriginStream, error) {
	copies, err := r.streamsBelow(ctx, replicaRoot, nil)
	if err != nil {
		return nil, err
	}
	own, err := r.streamsBelow(ctx, originRoot, nil)
	if err != nil {
		return nil, err
	}
	for _, s := range own {
		names, err := listNames(ctx, r.cfg.Backend, segment.OriginDirectory(s))
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			copies = append(copies, s)
		}
	}
	return copies, nil
}

// streamsBelow lists the streams with a directory in the tree root; path are the names on the
// way there. A name that is on no way to a stream is passed over, the evidence of cut writes
// for example.
func (r *Receiver) streamsBelow(ctx context.Context, root string, path []string) (out []record.OriginStream, err error) {
	const names = 7 // cluster, volume, generation, configuration, epoch, origin, journal
	if len(path) == names {
		s, ok := streamAt(path)
		if ok {
			out = append(out, s)
		}
		return out, nil
	}
	entries, err := listNames(ctx, r.cfg.Backend, strings.Join(append([]string{root}, path...), "/"))
	for _, name := range entries {
		if _, bad := parseUUID(name); bad != nil && len(path) != 4 {
			continue
		}
		below, err := r.streamsBelow(ctx, root, append(slices.Clone(path), name))
		if err != nil {
			return nil, err
		}
		out = append(out, below...)
	}
	return out, err
}

// streamAt reads the path that streamSuffix gives.
func streamAt(path []string) (s record.OriginStream, ok bool) {
	if _, err := fmt.Sscanf(path[4], "e%d", &s.Epoch); err != nil {
		return s, false
	}
	for i, id := range []*record.UUID{&s.Cluster, &s.Volume, &s.Generation, &s.Configuration, nil, &s.Origin, &s.Journal} {
		if id == nil {
			continue
		}
		var err error
		if *id, err = parseUUID(path[i]); err != nil {
			return s, false
		}
	}
	return s, streamSuffix(s) == strings.Join(path, "/")
}

// NoteLost is for a loss that only the caller can see: a closure checkpoint covers s up to the
// frame confirmed, and no receiver checkpoint names one so far. If the copy ends before it, the
// loss is noted. The caller lets no frame in before that.
func (r *Receiver) NoteLost(ctx context.Context, s record.OriginStream, confirmed uint64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.state(s)
	if c.err != nil || c.gated || c.through >= confirmed {
		return c.err
	}
	return r.noteLoss(ctx, c, confirmed)
}

// NoteDoubt is for a caller that cannot read what else this node confirmed: any copy may have
// lost frames, and nothing would show it later. So all journals are noted as after a loss, and
// each copy that r makes from now on before it takes a frame, since the directory of a copy can
// be what was lost. If that fails, no open copy takes a frame until the next Open. The caller lets
// no frame in before this returns.
func (r *Receiver) NoteDoubt(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.doubt = true
	err := r.noteAll(ctx, doubtText)
	if err == nil {
		return nil
	}
	for _, c := range r.streams {
		if c.err == nil {
			_ = c.unnoted(err)
		}
	}
	return err
}

const doubtText = "What this node confirmed could not be read when its copies were opened, so whether it lost frames is not known.\n"

// noteOpened writes the notes that c needs before it takes a frame.
func (r *Receiver) noteOpened(ctx context.Context, c *copyState) error {
	if last := c.lostBehind(); last > 0 {
		return r.noteLoss(ctx, c, last)
	}
	if r.doubt { // the whole noting again: the first one can have failed, and one note alone would look whole (REVIEW-cl5.md, N2)
		if err := r.noteAll(ctx, doubtText, c.stream); err != nil {
			return c.unnoted(err)
		}
	}
	return nil
}

// shortMark is the file beside lossNote that says where an own journal of this node ended when
// an operator marked its loss (docs/spec/Checkpoints-W3-daemon-retention.md, "An own journal
// that is short"). journal-repair-tail writes it, with no daemon running, and tornwitness reads it.
const shortMark = "short"

// MarkLost is for a stopped node whose own journal s lost a frame, which nobody gives back: it
// writes the note of a loss for every journal on the disk, as noteLoss does for a copy, and
// then, last, mark beside the note of s. So whoever finds the mark knows that all the notes
// are durable. It returns the journals that have a note now.
func MarkLost(ctx context.Context, backend segment.Backend, s record.OriginStream, text string, mark []byte) ([]record.OriginStream, error) {
	// Whose disk this is: the node of the journals in the own tree (noteAll reads it), and of s, which the caller checked.
	r := &Receiver{cfg: Config{Backend: backend}, noted: map[record.OriginStream]bool{}, ownToo: map[record.UUID]bool{s.Origin: true}}
	if err := r.noteAll(ctx, text, s); err != nil {
		return nil, err
	}
	if err := publish(ctx, backend, lostRoot+"/"+streamSuffix(s), shortMark, mark, nil); err != nil {
		return nil, err
	}
	return slices.SortedFunc(maps.Keys(r.noted), func(x, y record.OriginStream) int { return strings.Compare(streamSuffix(x), streamSuffix(y)) }), nil
}

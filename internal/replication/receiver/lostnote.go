package receiver

import (
	"context"
	"errors"
	"fmt"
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
		r.unnotedAll(err)
		return c.unnoted(err)
	}
	return nil
}

// unnotedAll is for a loss or a doubt that could not be noted: no copy takes a frame until the
// next Open, also not the others, and a copy that is opened later repeats the noting before
// it takes one (REVIEW-cl5-6.md, Q2). Otherwise another copy would go on without a trace, on
// a disk that is known to have lost.
func (r *Receiver) unnotedAll(err error) {
	r.doubt = true
	for _, c := range r.streams {
		if c.err == nil {
			_ = c.unnoted(err)
		}
	}
}

// noteDamaged is for a copy that does not open: it is damaged within, which a cut write does
// not do, so the disk lost something and nobody can say what else (REVIEW-cl5-6.md, Q6). The
// trace is made before any copy takes a frame; the damaged copy stays closed either way.
// rolling says that the open repairs no cut end (openCut with EarlierUnknown, loadDeparted).
//
// What is no damage (REVIEW-cl5-7.md, S2 and S5): an ended ctx; a limit; a look that failed once
// and not again, so a second look decides here; and, for an open that repairs no cut end, an end
// that one cut write left, which is what a power cut does to a copy and to an own journal in
// the same moment. A changed byte, a missing frame and a read that fails twice are damage, and
// so is a cut end at or before a frame that a checkpoint which this start can read confirms:
// the node had synced that frame, and no power cut leaves half of it.
func (r *Receiver) noteDamaged(ctx context.Context, c *copyState, damage error, rolling bool) {
	if ctx.Err() != nil || errors.Is(damage, segment.ErrLimit) {
		return
	}
	end, again := segment.FindOwnCutEnd(ctx, r.copies, c.stream, r.cfg.CopyLimits)
	cut := again == nil && end != nil && rolling && !r.confirmedFrom(ctx, c, end.Sequence)
	if ctx.Err() != nil || cut || again == nil && end == nil && !errors.Is(damage, segment.ErrCorrupt) {
		return
	}
	r.doubt = true
	text := fmt.Sprintf("The copy of journal %s on this disk does not open, so the disk lost or changed bytes that were synced: %v\n", c.stream.Journal, damage)
	if err := r.noteAll(ctx, text, c.stream); err != nil {
		r.unnotedAll(err)
	}
}

// confirmedFrom reports whether a word of this node that this start can read names frame n of
// c or a later one: a checkpoint of r, or the node's closure checkpoint. A closure store that
// cannot be asked counts as such a word, which is the safe side.
func (r *Receiver) confirmedFrom(ctx context.Context, c *copyState, n uint64) bool {
	words := c.words()
	if r.cfg.Covered != nil {
		covered, err := r.cfg.Covered(ctx, c.stream)
		if err != nil {
			return true
		}
		if covered != nil {
			words = append(words, *covered)
		}
	}
	return slices.ContainsFunc(words, func(ref record.NormalRef) bool { return ref.Sequence >= n })
}

// noteReadAgain is for a frame that an open copy had and that does not read any more (Holds):
// it is gone or changed, so the disk lost bytes that were synced (REVIEW-cl5-7.md, S7). The
// frame is read once more, since one read that fails is no damage; if that fails too, the
// trace is made before the next frame of any copy, as for a copy that does not open.
func (r *Receiver) noteReadAgain(ctx context.Context, src *segment.OriginSource, ref record.NormalRef, damage error) {
	if _, again := src.Read(ctx, ref); again == nil || ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.doubt = true
	text := fmt.Sprintf("Frame %d of the copy of journal %s on this disk was read when it came and does not read any more, so the disk lost or changed bytes that were synced: %v\n", ref.Sequence, ref.Stream.Journal, damage)
	if err := r.noteAll(ctx, text, ref.Stream); err != nil {
		r.unnotedAll(err)
	}
}

// copiesUnlisted is for a directory of copies that discover could not list, so its copies are not
// opened and nobody sees whether they lost. A file in that place is a stray name and no more.
// A directory is listed once more; if that fails too, it is a doubt about the disk, with the
// trace before any copy takes a frame (REVIEW-cl5-7.md, the questions, 7).
func (r *Receiver) copiesUnlisted(ctx context.Context, dir string) {
	info, err := r.cfg.Backend.Stat(ctx, dir)
	if err == nil && !info.Mode.IsDir() || ctx.Err() != nil {
		return
	}
	if _, err = listNames(ctx, r.cfg.Backend, dir); err == nil || ctx.Err() != nil {
		return
	}
	r.doubt = true
	if err := r.noteAll(ctx, fmt.Sprintf("The directory %s of copies on this disk cannot be listed, so whether its copies lost frames is not known: %v\n", dir, err)); err != nil {
		r.unnotedAll(err)
	}
}

func (c *copyState) unnoted(err error) error {
	c.state, c.err = StateFailed, fmt.Errorf("receiver: the loss of confirmed frames cannot be noted, so the copy takes none: %w", err)
	return c.err
}

// whatToDo is for a noting that cannot be written (REVIEW-cl5.md, P2).
const whatToDo = "What to do: if the disk is full, make room; the next new copy or the next doubt repeats the noting. If a file, or a directory that cannot be written, lies in the way below " + lostRoot + ", stop this node, move it out of the journal root, keep it, and start again. If " + lostRoot + " itself is no directory, never only move it away, since the disk would then look as if it never lost anything: move it away, keep it, and make an empty directory of that name in its place (REVIEW-cl5-6.md, Q4). Until then this node takes no frame for a copy that needs the note"

// noteAll makes the trace of a loss durable, the directory lostRoot itself, also on a disk
// without a journal, and then notes the journals that lie on this disk, and more. The trace
// is what the repair asks for (docs/spec/Checkpoints-W3-noted-disks.md): a disk that has it is
// in no repair, whatever is left of the notes. An error says what a person does.
func (r *Receiver) noteAll(ctx context.Context, text string, more ...record.OriginStream) error {
	err := r.noteAllNow(ctx, text, more...)
	if err == nil {
		return nil
	}
	return fmt.Errorf("the noting of a loss could not be written: %w. %s", err, whatToDo)
}

func (r *Receiver) noteAllNow(ctx context.Context, text string, more ...record.OriginStream) error {
	if err := mkdirAll(ctx, r.cfg.Backend, lostRoot); err != nil {
		return err
	}
	if err := r.cfg.Backend.SyncDir(ctx, lostRoot); err != nil {
		return err
	}
	streams, err := r.journalsHere(ctx)
	if err != nil {
		return err
	}
	streams = slices.AppendSeq(append(streams, more...), maps.Keys(r.streams)) // also one whose directory is gone
	for _, s := range slices.AppendSeq(streams, maps.Keys(r.departed)) {
		if err := r.writeLossNote(ctx, s, text); err != nil {
			return err
		}
	}
	return nil
}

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
	if err != nil {
		r.unnotedAll(err)
	}
	return err
}

const doubtText = "What this node confirmed could not be read when its copies were opened, so whether it lost frames is not known.\n"

// noteOpened writes the notes that c needs before it takes a frame.
func (r *Receiver) noteOpened(ctx context.Context, c *copyState) error {
	if last := c.lostBehind(); last > 0 {
		return r.noteLoss(ctx, c, last)
	}
	if r.doubt { // the whole noting again: an earlier one can have failed at its first write (REVIEW-cl5.md, N2)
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
	r := &Receiver{cfg: Config{Backend: backend}, noted: map[record.OriginStream]bool{}}
	if err := r.noteAll(ctx, text, s); err != nil {
		return nil, err
	}
	if err := publish(ctx, backend, lostRoot+"/"+streamSuffix(s), shortMark, mark, nil); err != nil {
		return nil, err
	}
	return slices.SortedFunc(maps.Keys(r.noted), func(x, y record.OriginStream) int { return strings.Compare(streamSuffix(x), streamSuffix(y)) }), nil
}

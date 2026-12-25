package daemoncli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// journal-repair-tail --mark-lost (docs/spec/Checkpoints-W3-daemon-retention.md, "An own journal
// that is short"). A node that lost a frame of an old journal of its own never gets it back, and
// the repair refuses that node for good, as an origin and as a witness. The mark says where the
// journal ended, after every journal on the disk got the note of a loss. From then on the rule
// leaves the marked journal out while it has not lost more, so that this node's own journals
// that begin later can be repaired. The journals with a note stay as they are, and the marked
// disk is no witness for a journal of another node (REVIEW-cl5.md, K1). The mark sets no frame
// aside and makes no journal shorter. Nothing takes it back.

// markLost marks this node's own journal with the UUID v.markLost, whose last whole frame must
// be v.endsAt. v.gone is the name of one that is gone whole, with v.endsAt 0. Without
// v.noWitness it checks, writes nothing and says what the mark would end (REVIEW-cl5.md, L2): no
// disk can see whether the journal is short, and nothing takes a mark back.
func (j *stoppedJournal) markLost(ctx context.Context, v repairJournalFlags, output io.Writer) error {
	journal, endsAt := v.markLost, v.endsAt
	stream, err := j.shortJournal(ctx, journal, v.gone)
	if err != nil {
		return err
	}
	starts, err := j.starts()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrJournalRefused, err)
	}
	// The whole disk is read, as for a witness: a mark on a disk that cannot be read says nothing.
	disk, err := j.scan(ctx, tornwitness.Question{Stream: stream, Sequence: endsAt + 1, Starts: starts}, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrJournalRefused, err)
	}
	text := tornwitness.StreamText(stream)
	if has := disk.Journals[text]; has != endsAt {
		return fmt.Errorf("%w: journal %s ends at frame %d on this disk, not at frame %d", ErrJournalRefused, journal, has, endsAt)
	}
	if !v.noWitness {
		return askFirst(disk, journal, v.gone, endsAt)
	}
	made := time.Now().UTC().Format(time.RFC3339)
	why := fmt.Sprintf("Marked %s by journal-repair-tail --mark-lost: this node's own journal %s ends at frame %d, and an operator says that another disk has more of it. So this disk lost frames that it had synced.", made, journal, endsAt)
	mark, err := tornwitness.ShortMark{Journal: text, EndsAt: endsAt, Made: made, Starts: starts, Why: why}.Encode()
	if err != nil {
		return err
	}
	noted, err := receiver.MarkLost(ctx, j.root, stream, why+"\n", mark)
	if err != nil {
		return fmt.Errorf("NOT done: %w. Run the command again: without its last file nothing counts as marked", err)
	}
	_, err = fmt.Fprintf(output, `marked: journal %s of this node ends at frame %d, and that is durable.
%d journals have the note of a loss now: each that is on this disk, and the marked one. The
cut end of each, if it has or gets one, stays as it is for good. Journals that this node
begins from now on can be repaired, while the marked journal has not lost more. This node
is no witness for a journal of another node any more, so the cut ends of the other nodes'
journals stay as they are too. No frame was moved.
`, journal, endsAt, len(noted))
	return err
}

// askFirst is the refusal of a mark that was not told to end this node's word.
func askFirst(disk tornwitness.Result, journal, gone string, endsAt uint64) error {
	if gone != "" {
		gone = " --stream " + gone
	}
	return fmt.Errorf(`%w: nothing was written. Journal %s of this node ends at frame %d, and the mark can be made.
It is for a journal of which another disk has more frames; this command cannot see whether that is so.
The mark, for good, since nothing takes it back:
  - puts the note of a loss to every journal on this disk;
  - takes this node out of every repair: no cut end of its own journals, old or new, and none of
    another node's journal that asks this node as a witness, is repaired again.
What it opens: nothing. It is a record that this journal is short, which the status shows.
If that is meant:
  homelabfs journal-repair-tail --config FILE --disposable-validation --mark-lost %s --ends-at %d%s --no-longer-a-witness`,
		ErrJournalRefused, journal, endsAt, journal, endsAt, gone)
}

// shortJournal finds the journal to mark. One that ends in half a frame or seal is taken: the
// half stays where it is, and the journal gets a note like every other (REVIEW-cl5.md, K2).
// Another damage is not. gone names a journal of which the disk has no whole frame, or nothing (K3).
func (j *stoppedJournal) shortJournal(ctx context.Context, journal, gone string) (record.OriginStream, error) {
	streams, err := segment.OriginStreams(ctx, j.root, j.cluster, j.volume, j.node)
	if err != nil {
		return record.OriginStream{}, err
	}
	at := slices.IndexFunc(streams, func(s record.OriginStream) bool { return s.Journal.String() == journal })
	if gone != "" {
		stream, err := tornwitness.ParseStream(gone)
		switch {
		case err != nil:
			return stream, fmt.Errorf("%w: --stream: %w", ErrJournalRefused, err)
		case stream.Cluster != j.cluster || stream.Volume != j.volume || stream.Origin != j.node || stream.Journal.String() != journal:
			return stream, fmt.Errorf("%w: --stream names no journal %s of this node and volume. A mark is made on the node whose own journal is short", ErrJournalRefused, journal)
		case at >= 0 && streams[at] != stream:
			return stream, fmt.Errorf("%w: --stream is not the name that journal %s has on this disk", ErrJournalRefused, journal)
		case at < 0:
			return stream, nil // gone whole; else it has no whole frame, and is looked at like any other
		}
	}
	if at < 0 {
		return record.OriginStream{}, fmt.Errorf("%w: this node has no journal %s. A mark is made on the node whose own journal is short; one that is gone whole takes --ends-at 0 --stream NAME", ErrJournalRefused, journal)
	}
	if _, err := segment.FindOwnCutEnd(ctx, j.root, streams[at], segment.OriginLimits{}); err != nil {
		return streams[at], fmt.Errorf("%w: journal %s is damaged in another way than by a cut end, and no mark is made of it: %w", ErrJournalRefused, journal, err)
	}
	return streams[at], nil
}

package smokeadapter

import (
	"bytes"
	"errors"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/smokeadapter/ownerlog"
)

// What the owner of a volume on three nodes kept of a step. All changes of the lab mount are
// the owner's, so its own journal has each of them, with node A's grant and the choice for it.
// The adapter copies that journal from the owner's disk and replays the step's slots.

// formedJournal prints how many bytes the frames of the owner's one journal have, and the
// frames in the order of their numbers. A frame is a file that nobody changes once it is
// whole. $1 the owner's streams of the volume at its epoch, $2 how many bytes they may have.
const formedJournal = `LC_ALL=C; export LC_ALL; cd "$1" || no journal; [ "$(find . -mindepth 1 -maxdepth 1 | wc -l)" -eq 1 ] || no single journal; ` +
	`l=$(find . -mindepth 2 -maxdepth 2 -type f -name "s*.hfsn" | sort); [ "$l" ] || no frames; n=$(cat $l | wc -c) || no count; n=$((n)); ` +
	`[ "$n" -le "$2" ] || no journal that is small enough: "$n" bytes; echo "$n"; cat $l | head -c "$n"; echo`

// formedRange is the part of the owner's stream between two answers of its daemon. Its
// position is the newest slot that node A named to it.
func formedRange(planHash string, v labrunner.SmokeVolume, m made, from, to *admin.Position) (ownerlog.Range, error) {
	var r ownerlog.Range
	if from == nil || to == nil || to.Sequence <= from.Sequence || from.Volume != to.Volume || from.Generation != to.Generation || from.Configuration != to.Configuration || from.Epoch != to.Epoch || to.Volume != m.VolumeID {
		return r, refused("the daemon's position went from %+v to %+v", from, to)
	}
	r = ownerlog.Range{Stream: record.OriginStream{Epoch: to.Epoch}, From: from.Sequence, To: to.Sequence}
	var errs []error
	parse := func(text string) fsapi.UUID {
		id, err := fsapi.ParseUUID(text)
		errs = append(errs, err)
		return id
	}
	r.Stream.Cluster, r.Stream.Volume = parse(planID("cluster", planHash, v.ID)), parse(to.Volume)
	r.Stream.Generation, r.Stream.Configuration, r.Stream.Origin = parse(to.Generation), parse(to.Configuration), parse(m.NodeID)
	if err := errors.Join(errs...); err != nil {
		return r, refused("the names of the owner's journal: %w", err)
	}
	return r, nil
}

// replayFormed applies the changes of the step, all of them, and returns what the step's
// directory then holds.
func replayFormed(out []byte, want ownerlog.Range, o operation) (map[string]keptFile, error) {
	line, frames, _ := bytes.Cut(out, []byte("\n"))
	frames, whole := bytes.CutSuffix(frames, []byte("\n"))
	if size, err := strconv.Atoi(string(line)); err != nil || !whole || size != len(frames) {
		return nil, refused("the journal did not arrive whole: %.50q, %d bytes", line, len(frames))
	}
	changes, err := ownerlog.Changes(frames, want)
	if errors.Is(err, ownerlog.ErrNotYet) {
		err = refused("%w: %w", errInFlight, err)
	}
	if err != nil {
		return nil, refused("the owner's journal: %w", err)
	}
	r := newReplayed(o)
	for _, m := range changes {
		if err := r.apply(m); err != nil {
			return nil, err
		}
	}
	return r.directory()
}

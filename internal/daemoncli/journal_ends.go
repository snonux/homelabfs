package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The note of the ends (docs/spec/Checkpoints-W3-noted-disks.md, "The note of the ends";
// REVIEW-cl5-7.md, S1; the owner's decision of 2026-12-26). A journal dataset that is set back
// alone, to a snapshot from after the node's last start, keeps a fitting birth record. So a
// clean stop writes into the control directory, which is not in that dataset, where every
// journal and every copy ends; the next start, journal-witness and journal-repair-tail
// compare, and a journal that is shorter than its note gives the disk the trace. A start
// removes the note before the first frame: it says nothing about a node that runs, so a
// journal set back after a kill is not told, and stays in the list of losses.

const (
	endsFile   = "journal-ends-v1"
	endsFormat = "homelabfs.journal-ends/1"
)

// errShorter marks a disk that got the trace because of its note of the ends.
var errShorter = errors.New("the journals on this disk do not fit what the node noted at its last clean stop")

// readEndsFile reads the note and the last frame of a journal, and removeEndsFile takes the
// note away; a test puts an error in their place.
var (
	readEndsFile   = os.ReadFile
	removeEndsFile = os.Remove
)

type endsNote struct {
	Format string            `json:"format"`
	Ends   map[string]uint64 `json:"ends"`            // directory of frames below normal-journal -> its last whole frame
	Trace  bool              `json:"trace,omitempty"` // the disk had the trace of a loss already (REVIEW-cl5-9.md, X4)
	Check  string            `json:"check,omitempty"`
}

func (n endsNote) sum() (string, error) {
	n.Check = ""
	raw, err := json.Marshal(n)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), err
}

// hasTrace reports whether anything lies in the place of the trace of a loss.
func hasTrace(root string) bool {
	_, err := os.Lstat(filepath.Join(root, receiver.LostRoot))
	return err == nil
}

// journalEnds gives, for every directory below root that holds frame files, the number of its
// last whole frame: the highest file if that is a whole frame of its number, else the one
// before. With synced, that file and its directory are synced first: a stop can come between
// the write of a frame and its sync, and a note must name nothing that a power cut still takes
// (REVIEW-cl5-9.md, X2).
func journalEnds(root string, synced bool) (map[string]uint64, error) {
	ends := map[string]uint64{}
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		last, err := lastFrameFile(name)
		if err != nil || last == 0 {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		file := filepath.Join(name, segment.FrameName(last))
		if synced {
			if err := errors.Join(syncDirectory(file), syncDirectory(name)); err != nil {
				return err
			}
		}
		whole, err := wholeFrame(file, last)
		if !whole {
			last--
		}
		ends[rel] = last
		return err
	})
	return ends, err
}

// lastFrameFile gives the highest number of a frame file in dir, 0 without one.
func lastFrameFile(dir string) (last uint64, err error) {
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		if n, ok := segment.FrameNumber(e.Name()); ok && n > last && e.Type().IsRegular() {
			last = n
		}
	}
	return last, err
}

// wholeFrame reports whether the file is one whole frame with number n.
func wholeFrame(name string, n uint64) (bool, error) {
	info, err := os.Lstat(name)
	if err != nil || info.Size() > record.MaxFrame {
		return false, err
	}
	raw, err := readEndsFile(name)
	if err != nil {
		return false, err
	}
	ref, err := record.NormalReference(raw)
	return err == nil && ref.Sequence == n, nil
}

// noteEnds writes the note of a clean stop: the last file of every journal and its directory
// are synced, then one file is written, synced and renamed, and the control directory synced.
// A control directory without a journal root gets none.
func noteEnds(controlDir string) error {
	root := filepath.Join(controlDir, "normal-journal")
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	ends, err := journalEnds(root, true)
	if err != nil {
		return err
	}
	note := endsNote{Format: endsFormat, Ends: ends, Trace: hasTrace(root)}
	if note.Check, err = note.sum(); err != nil {
		return err
	}
	raw, err := json.Marshal(note)
	if err != nil {
		return err
	}
	return writeEnds(controlDir, raw)
}

func writeEnds(controlDir string, raw []byte) error {
	tmp := filepath.Join(controlDir, endsFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	if err := os.Rename(tmp, filepath.Join(controlDir, endsFile)); err != nil {
		return err
	}
	return syncDirectory(controlDir)
}

// shorterThanNoted compares the journals with the note. It returns "" if there is no note or
// the disk has all that the note names, and else what is missing.
func shorterThanNoted(controlDir string) (string, error) {
	raw, err := readEndsFile(filepath.Join(controlDir, endsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var note endsNote
	if err := json.Unmarshal(raw, &note); err != nil || note.Format != endsFormat {
		return "the note of the ends cannot be understood", nil
	}
	if sum, err := note.sum(); err != nil || sum != note.Check {
		return "the note of the ends does not fit its checksum", nil
	}
	root := filepath.Join(controlDir, "normal-journal")
	now, err := journalEnds(root, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, dir := range slices.Sorted(maps.Keys(note.Ends)) {
		if now[dir] < note.Ends[dir] {
			return fmt.Sprintf("%s ended with frame %d at the node's last clean stop and ends with frame %d now", dir, note.Ends[dir], now[dir]), nil
		}
	}
	if note.Trace && !hasTrace(root) {
		return "the disk had the trace of a loss (" + receiver.LostRoot + ") at the node's last clean stop and has none now", nil
	}
	return "", nil
}

// compareEnds is checkEnds for a start, before anything is written to a journal. A disk that
// got the trace runs: the trace keeps it out of every repair, and its copies take frames as
// after any noted loss. The note stays until the start counts (birth.go, launched).
func (s *replicationServe) compareEnds(ctx context.Context, controlDir string) error {
	err := checkEnds(ctx, controlDir, s.journal)
	if errors.Is(err, errShorter) {
		s.log.Warn("this disk is in no journal repair any more", "error", err)
		return nil
	}
	return err
}

// checkEnds is the look of a start and of the tool at the note. A disk that does not have what
// its note names gets the trace, and the error is errShorter. So does a disk that does not give
// the note or a journal's last file, twice: nobody can say then that it was not set back, and
// the node starts all the same, as it did before there was a note (REVIEW-cl5-9.md, X3). If the
// trace cannot be written, the error says so. An error that is not the disk's records nothing.
// The note is left in place.
func checkEnds(ctx context.Context, controlDir string, root *vfs.OS) error {
	shorter, err := shorterThanNoted(controlDir)
	if err != nil && !segment.NotTheDisk(err) {
		shorter, err = shorterThanNoted(controlDir) // a read that fails once is nothing
	}
	switch {
	case segment.NotTheDisk(err):
		return fmt.Errorf("the note of where the journals ended at the last clean stop (%s) cannot be compared now, and nothing was recorded: %w", endsFile, err)
	case err != nil:
		shorter = fmt.Sprintf("the note of the last clean stop or the end of a journal cannot be read, twice (%v)", err)
	case shorter == "":
		return nil
	}
	text := fmt.Sprintf("This disk does not have what the node noted at its last clean stop, so it was set back or lost data: %s\n", shorter)
	if err := receiver.MarkDoubt(ctx, root, text); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s. The disk was set back in time (a snapshot, a clone, a copy) or lost data, so it is in no journal repair any more", errShorter, shorter)
}

// dropEnds takes the note away, durably. A start does it once it counts and before it writes a frame.
func dropEnds(controlDir string) error {
	if err := removeEndsFile(filepath.Join(controlDir, endsFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDirectory(controlDir)
}

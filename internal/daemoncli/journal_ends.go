package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
var errShorter = errors.New("a journal on this disk ends before the place that the node noted at its last clean stop")

// readEndsFile reads the note; a test puts an error in its place.
var readEndsFile = os.ReadFile

type endsNote struct {
	Format string            `json:"format"`
	Ends   map[string]uint64 `json:"ends"` // directory of frames below normal-journal -> its last whole frame
	Check  string            `json:"check,omitempty"`
}

func (n endsNote) sum() (string, error) {
	n.Check = ""
	raw, err := json.Marshal(n)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), err
}

// journalEnds gives, for every directory below root that holds frame files, the number of its
// last whole frame: the highest file if that is a whole frame of its number, else the one before.
func journalEnds(root string) (map[string]uint64, error) {
	ends := map[string]uint64{}
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		entries, err := os.ReadDir(name)
		if err != nil {
			return err
		}
		var last uint64
		for _, e := range entries {
			if n, ok := segment.FrameNumber(e.Name()); ok && n > last && e.Type().IsRegular() {
				last = n
			}
		}
		if last == 0 {
			return nil
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		whole, err := wholeFrame(filepath.Join(name, segment.FrameName(last)), last)
		if !whole {
			last--
		}
		ends[rel] = last
		return err
	})
	return ends, err
}

// wholeFrame reports whether the file is one whole frame with number n.
func wholeFrame(name string, n uint64) (bool, error) {
	info, err := os.Lstat(name)
	if err != nil || info.Size() > record.MaxFrame {
		return false, err
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return false, err
	}
	ref, err := record.NormalReference(raw)
	return err == nil && ref.Sequence == n, nil
}

// noteEnds writes the note of a clean stop: one file, synced, renamed, and the directory synced.
// A control directory without a journal root gets none.
func noteEnds(controlDir string) (retErr error) {
	root := filepath.Join(controlDir, "normal-journal")
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	ends, err := journalEnds(root)
	if err != nil {
		return err
	}
	note := endsNote{Format: endsFormat, Ends: ends}
	if note.Check, err = note.sum(); err != nil {
		return err
	}
	raw, err := json.Marshal(note)
	if err != nil {
		return err
	}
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
// every journal reaches its noted end, and else what is shorter.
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
	now, err := journalEnds(filepath.Join(controlDir, "normal-journal"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, dir := range slices.Sorted(func(yield func(string) bool) {
		for dir := range note.Ends {
			if !yield(dir) {
				return
			}
		}
	}) {
		if now[dir] < note.Ends[dir] {
			return fmt.Sprintf("%s ended with frame %d at the node's last clean stop and ends with frame %d now", dir, note.Ends[dir], now[dir]), nil
		}
	}
	return "", nil
}

// compareEnds is checkEnds for a start. A disk that got the trace runs: the trace keeps it out of
// every repair, and its copies take frames as after any noted loss. Everything else that
// fails refuses the start, also a note that cannot be taken away.
func (s *replicationServe) compareEnds(ctx context.Context, controlDir string) error {
	err := checkEnds(ctx, controlDir, s.journal, true)
	if _, gone := os.Lstat(filepath.Join(controlDir, endsFile)); errors.Is(err, errShorter) && errors.Is(gone, fs.ErrNotExist) {
		s.log.Warn("this disk is in no journal repair any more", "error", err)
		return nil
	}
	return err
}

// checkEnds is the look of a start (start is set) and of the tool at the note. A journal that
// is shorter than its note gives the disk the trace, and the error is errShorter; if the trace
// cannot be written, the error says so, and the caller does not go on either way for the tool.
// A start then takes the note away, before the first frame. An error that is not the disk's
// records nothing and leaves the note.
func checkEnds(ctx context.Context, controlDir string, root *vfs.OS, start bool) error {
	shorter, err := shorterThanNoted(controlDir)
	if err != nil {
		return fmt.Errorf("the note of where the journals ended at the last clean stop (%s) cannot be compared: %w", endsFile, err)
	}
	if shorter != "" {
		text := fmt.Sprintf("A journal on this disk is shorter than at the node's last clean stop, so the disk was set back or lost frames: %s\n", shorter)
		if err := receiver.MarkDoubt(ctx, root, text); err != nil {
			return err
		}
		err = fmt.Errorf("%w: %s. The disk was set back in time (a snapshot, a clone, a copy) or lost frames, so it is in no journal repair any more", errShorter, shorter)
	}
	if !start {
		return err
	}
	if gone := os.Remove(filepath.Join(controlDir, endsFile)); gone != nil && !errors.Is(gone, fs.ErrNotExist) {
		return errors.Join(err, gone)
	}
	return errors.Join(err, syncDirectory(controlDir))
}

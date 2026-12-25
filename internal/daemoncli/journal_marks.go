package daemoncli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// The status of a daemon says which journals on its disk are marked, when and why
// (docs/spec/Checkpoints-W3-daemon-retention.md, "What is whole is sent"). A mark is a file, and
// the daemon that wrote it may be gone, so they are read from the disk at each request.

const (
	maxMarksShown = 6       // of a reply of 16 KiB
	maxMarksRead  = 4096    // files; more than that is said, not read
	maxNoteBytes  = 4 << 10 // of a note that is read
	maxWhyBytes   = 240
)

// markedLag adds the marked journals below controlDir to what hook answers. Without a note
// the answer is hook's, byte for byte.
func markedLag(controlDir string, hook lagHook) lagHook {
	return func(ctx context.Context) (admin.ReplicationLag, error) {
		lag, err := hook(ctx)
		if err != nil {
			return lag, err
		}
		marks, err := journalMarks(filepath.Join(controlDir, "normal-journal"))
		if err != nil {
			lag.MarkedUnread = cutWhy(err.Error())
		}
		shown := min(len(marks), maxMarksShown)
		lag.Marked, lag.MarkedOmitted = marks[:shown:shown], len(marks)-shown
		for !lag.Fits() && len(lag.Marked) > 0 { // the rest of the reply was made to fit before
			lag.Marked, lag.MarkedOmitted = lag.Marked[:len(lag.Marked)-1], lag.MarkedOmitted+1
		}
		if len(lag.Marked) == 0 {
			lag.Marked = nil
		}
		return lag, nil
	}
}

// journalMarks reads the notes and marks below the journal root: the marks first, then the
// newest. What it could read is returned with the error.
func journalMarks(root string) (out []admin.MarkedJournal, err error) {
	tree, files := filepath.Join(root, tornwitness.LossTree), 0
	unread := 0
	walkErr := filepath.WalkDir(tree, func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if files++; files > maxMarksRead {
			return fmt.Errorf("more than %d notes; the rest was not read", maxMarksRead)
		}
		mark, markErr := journalMark(root, name)
		if markErr != nil {
			if unread++; unread <= 4 { // of a reply that is cut anyway
				err = errors.Join(err, markErr)
			}
			return nil
		}
		out = append(out, mark)
		return nil
	})
	if errors.Is(walkErr, fs.ErrNotExist) && len(out) == 0 {
		walkErr = nil // no journal was ever marked
	}
	slices.SortStableFunc(out, func(x, y admin.MarkedJournal) int {
		return cmp.Or(-cmp.Compare(x.Mark, y.Mark), -cmp.Compare(x.When, y.When), cmp.Compare(x.StreamJournal, y.StreamJournal))
	})
	if unread > 0 {
		err = fmt.Errorf("%d files are no note or mark of a journal: %w", unread, err)
	}
	return out, errors.Join(err, walkErr)
}

// journalMark reads one file of the tree.
func journalMark(root, name string) (admin.MarkedJournal, error) {
	rel, err := filepath.Rel(root, name)
	if err != nil {
		return admin.MarkedJournal{}, err
	}
	stream, ok := tornwitness.StreamOfDirectory(filepath.ToSlash(filepath.Dir(rel)))
	if !ok {
		return admin.MarkedJournal{}, fmt.Errorf("%s is in no journal's directory", rel)
	}
	info, err := os.Lstat(name)
	if err != nil {
		return admin.MarkedJournal{}, err
	}
	m := admin.MarkedJournal{StreamOrigin: stream.Origin.String(), StreamJournal: stream.Journal.String(),
		Mark: "loss", When: info.ModTime().UTC().Format(time.RFC3339)}
	raw, err := readRegular(name, maxNoteBytes)
	if filepath.Base(name) != tornwitness.ShortMarkName {
		if m.Why = cutWhy(string(raw)); err != nil { // that the note is there is all that counts
			m.Why = cutWhy("the note's text was not read: " + err.Error())
		}
		return m, nil
	}
	if err != nil {
		return admin.MarkedJournal{}, err
	}
	mark, err := tornwitness.DecodeShortMark(raw)
	if err != nil {
		return admin.MarkedJournal{}, fmt.Errorf("the mark of journal %s: %w", stream.Journal, err)
	}
	m.Mark, m.When, m.Why, m.EndsAt = "short", mark.Made, cutWhy(mark.Why), mark.EndsAt
	return m, nil
}

// cutWhy is text on one line and of at most maxWhyBytes bytes of whole characters.
func cutWhy(text string) string {
	text = strings.Join(strings.Fields(strings.ToValidUTF8(text, "?")), " ")
	if len(text) <= maxWhyBytes {
		return text
	}
	cut := maxWhyBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "..."
}

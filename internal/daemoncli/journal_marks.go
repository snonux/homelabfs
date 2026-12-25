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
	"git.buetow.org/homelabfs/internal/normalnode"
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
		with := lag
		with.Marked, with.MarkedOmitted = marks[:shown:shown], len(marks)-shown
		return fitMarked(lag, with), nil
	}
}

// fitMarked makes with, which is plain and the marks, fit one admin frame (REVIEW-cl5.md, K4).
// The lists of the reply give way first, as FitLag asks of whoever adds to it, then the marks,
// then the text of what was not read. A reply whose texts fill the frame alone stays as plain:
// it says nothing of the marks, which is better than no reply at all.
func fitMarked(plain, with admin.ReplicationLag) admin.ReplicationLag {
	normalnode.FitLag(&with)
	for !with.Fits() && len(with.Marked) > 0 {
		with.Marked, with.MarkedOmitted = with.Marked[:len(with.Marked)-1], with.MarkedOmitted+1
	}
	if len(with.Marked) == 0 {
		with.Marked = nil
	}
	if !with.Fits() {
		with.MarkedUnread = ""
	}
	if !with.Fits() {
		return plain
	}
	return with
}

// journalMarks reads the notes and marks below the journal root: the marks first, then the
// newest, and each journal once for its notes, however many files it has there (a note that
// was cut off while it was written counts as one, as for the repair). What it could read is
// returned with the error; a directory that cannot be read does not end the list (K7).
func journalMarks(root string) (out []admin.MarkedJournal, err error) {
	tree, files, unread := filepath.Join(root, tornwitness.LossTree), 0, 0
	fail := func(e error) {
		if unread++; unread <= 4 { // of a reply that is cut anyway
			err = errors.Join(err, e)
		}
	}
	seen := map[[3]string]int{} // origin, journal and kind: where it is in out
	walkErr := filepath.WalkDir(tree, func(name string, d fs.DirEntry, walkErr error) error {
		switch {
		case walkErr != nil && name == tree && errors.Is(walkErr, fs.ErrNotExist):
			return walkErr // no journal was ever marked
		case walkErr != nil:
			fail(walkErr)
			return nil // WalkDir goes on beside a directory that it could not read
		case d.IsDir() || filepath.Dir(name) == tree && (d.Name() == tornwitness.NotedOwnName || strings.HasPrefix(d.Name(), "tmp-")):
			return nil // also the list of the noted own journals, which is no note of a journal
		}
		if files++; files > maxMarksRead {
			return fmt.Errorf("more than %d notes; the rest was not read", maxMarksRead)
		}
		mark, markErr := journalMark(root, name)
		if errors.Is(markErr, fs.ErrNotExist) {
			return nil // a temporary file that got its name meanwhile
		}
		if markErr != nil {
			fail(markErr)
			return nil
		}
		key := [3]string{mark.StreamOrigin, mark.StreamJournal, mark.Mark}
		if at, ok := seen[key]; !ok {
			seen[key] = len(out)
			out = append(out, mark)
		} else if filepath.Base(name) == lossNoteName {
			out[at] = mark // the whole note says when and why
		}
		return nil
	})
	if errors.Is(walkErr, fs.ErrNotExist) && len(out) == 0 && unread == 0 {
		walkErr = nil
	}
	slices.SortStableFunc(out, func(x, y admin.MarkedJournal) int {
		return cmp.Or(-cmp.Compare(x.Mark, y.Mark), -cmp.Compare(x.When, y.When), cmp.Compare(x.StreamJournal, y.StreamJournal))
	})
	if unread > 0 {
		err = fmt.Errorf("%d files or directories are no note or mark of a journal, or were not read: %w", unread, err)
	}
	return out, errors.Join(err, walkErr)
}

// lossNoteName is the name of a whole note (receiver's lossNote); every other file in a journal's
// directory but the mark counts as a note too.
const lossNoteName = "lost"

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
	if err == nil && mark.Journal != tornwitness.StreamText(stream) {
		err = errors.New("it names another journal") // the commands call such a disk unreadable
	}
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

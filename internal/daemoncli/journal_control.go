package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// What a control directory holds beside the journal root, for journal-repair-tail and
// journal-witness. Every name in it is on one of the lists here. What can have records is
// read; the rest cannot. A name on neither list may be a store that this version does not
// know, so there is no answer then.

// withoutRecords are the names that hold no reference to a frame: identities, launches, a
// formation's members and hashes, the journal root itself, which has its own scan, and the
// sockets and logs of the operator's commands.
var withoutRecords = []string{"normal-journal", "node.json", "node.json.tmp", "cluster.json", "cluster.json.tmp", incarnationsName, "formation-v1", serveAdminSocket, serveAdminAudit}

const incarnationsName = "incarnations"

// controlRecords reads everything beside the journal root that can hold a record.
func (j *stoppedJournal) controlRecords(ctx context.Context) (out []tornwitness.Extra, err error) {
	entries, err := os.ReadDir(j.c.ControlDir)
	if err != nil {
		return nil, err
	}
	read := func(name, as string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := readRegular(name, maxRecordBook)
		if err == nil {
			out = append(out, tornwitness.Extra{Name: as, Data: raw})
		}
		return err
	}
	for _, e := range entries {
		name := filepath.Join(j.c.ControlDir, e.Name())
		switch {
		case e.Name() == promise.Directory:
			err = j.promises(read)
		case isRecordFile(e.Name()) || name == j.c.AllOriginAuthority:
			err = read(name, e.Name())
		case !j.isOther(name):
			err = fmt.Errorf("%w: %s: this version does not know the name. If it is no part of HomelabFS, move it out of control_dir", tornwitness.ErrUnread, name)
		}
		if err != nil {
			return nil, err
		}
	}
	if a := j.c.AllOriginAuthority; a != "" && filepath.Dir(a) != j.c.ControlDir {
		if err := read(a, filepath.Base(a)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return out, nil
}

// isRecordFile knows the snapshot record book, its older form, the note of what a book let
// go, and an authority whose installation did not end.
func isRecordFile(base string) bool {
	return base == snapshotBookName || base == snapshotOldLogName || strings.HasPrefix(base, "snapshot-let-go-") && strings.HasSuffix(base, ".log") ||
		strings.HasPrefix(base, ".authority-install-")
}

// isOther reports whether name is known to hold no record: one of withoutRecords, the
// socket or the log of a volume's administration, or a file that the configuration names.
// Those can be keys, so none of them is opened.
func (j *stoppedJournal) isOther(name string) bool {
	base := filepath.Base(name)
	if slices.Contains(withoutRecords, base) || strings.HasPrefix(base, "admin-") && (strings.HasSuffix(base, ".sock") || strings.HasSuffix(base, ".audit.jsonl")) {
		return true
	}
	return slices.Contains([]string{j.configFile, j.c.AllOriginCluster, j.c.AllOriginEtcdCA, j.c.AllOriginEtcdCert, j.c.AllOriginEtcdKey, j.c.AllOriginAdminPolicy, j.c.AllOriginEmergencyControl}, name)
}

// promises reads every file of the promise store. A promise can have the references of the
// frames that a transition was decided on.
func (j *stoppedJournal) promises(read func(name, as string) error) error {
	return filepath.WalkDir(filepath.Join(j.c.ControlDir, promise.Directory), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		as, err := filepath.Rel(j.c.ControlDir, name)
		if err != nil {
			return err
		}
		raw, err := readRegular(name, maxRecordBook)
		if err == nil {
			err = promise.CheckFile(as, raw)
		}
		if err != nil {
			return fmt.Errorf("%w: %s: %w", tornwitness.ErrUnread, name, err)
		}
		return read(name, as)
	})
}

// starts names how often this node's daemon has started, by the files that each start
// leaves (tornwitness.StartsText). A name of another form gives no answer.
func (j *stoppedJournal) starts() (string, error) {
	dir := filepath.Join(j.c.ControlDir, incarnationsName)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		text, ok := strings.CutSuffix(e.Name(), ".json")
		if _, err := fsapi.ParseUUID(text); err != nil || !ok {
			return "", fmt.Errorf("%w: %s: no incarnation", tornwitness.ErrUnread, filepath.Join(dir, e.Name()))
		}
		names = append(names, text)
	}
	return tornwitness.StartsText(names), nil
}

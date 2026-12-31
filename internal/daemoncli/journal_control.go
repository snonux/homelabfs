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

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// What a control directory holds beside the journal root, for journal-repair-tail and
// journal-witness. Every name in it is on one of the lists here. What can have records is
// read; the rest cannot. A name on neither list may be a store that this version does not
// know, so there is no answer then.

// withoutRecords are the names that hold no reference to a frame: identities, launches, a
// formation's members and hashes, the journal root itself, which has its own scan, and the
// sockets and logs of the operator's commands. The note of the ends names numbers of frames and
// no frame; it has its own look before the scan (journal_ends.go). The records of the etcd gate
// name an authority and a launch.
var withoutRecords = []string{"normal-journal", "node.json", "node.json.tmp", cluster.ShutMarkName + ".tmp", "cluster.json", "cluster.json.tmp", incarnationsName, "formation-v1", serveAdminSocket, serveAdminAudit,
	endsFile, endsFile + ".tmp", participant.GateDirectory}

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
		case e.Name() == participant.Directory || e.Name() == participant.AskDirectory:
			err = j.attempts(e.Name(), participant.CheckDir, read)
		case e.Name() == transition.Directory:
			err = j.attempts(e.Name(), transition.CheckDir, read)
		case e.Name() == normalnode.ReportSealDirectory:
			var seals []tornwitness.Extra
			seals, err = j.reportSeals(ctx)
			out = append(out, seals...)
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
	return slices.Contains(namedFiles(j.c, j.configFile), name)
}

// namedFiles are the files beside the authority that a configuration names, itself first.
func namedFiles(c Config, file string) []string {
	return []string{file, c.AllOriginCluster, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey, c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey, c.AllOriginAdminPolicy, c.AllOriginEmergencyControl}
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

// attempts reads every file below dir, which holds what this node answered to a takeover, asked as its controller, or decided.
// Each can name frames, and one that is missing may have. So check sees each directory with files as a whole.
func (j *stoppedJournal) attempts(dir string, check func(dir string, files map[string][]byte) error, read func(name, as string) error) error {
	found := map[string]map[string][]byte{}
	err := filepath.WalkDir(filepath.Join(j.c.ControlDir, dir), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		as, err := filepath.Rel(j.c.ControlDir, name)
		if err != nil {
			return err
		}
		raw, err := readRegular(name, maxRecordBook)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", tornwitness.ErrUnread, name, err)
		}
		in := filepath.Dir(as)
		if found[in] == nil {
			found[in] = map[string][]byte{}
		}
		found[in][filepath.Base(as)] = raw
		return read(name, as)
	})
	for in, files := range found {
		if e := check(in, files); err == nil && e != nil {
			err = fmt.Errorf("%w: %s: %w", tornwitness.ErrUnread, filepath.Join(j.c.ControlDir, in), e)
		}
	}
	return err
}

// reportSeals reads the seals of the reports that this node made for a takeover. Each is the frames that it was about to
// write, and those name the ends of its journals.
func (j *stoppedJournal) reportSeals(ctx context.Context) (out []tornwitness.Extra, err error) {
	root := filepath.Join(j.c.ControlDir, normalnode.ReportSealDirectory)
	err = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err = errors.Join(err, ctx.Err()); err != nil || d.IsDir() {
			return err
		}
		as, err := filepath.Rel(root, name)
		if err != nil || normalnode.IsTakeoverEvidence(filepath.Base(as)) {
			return err
		}
		raw, err := readRegular(name, maxRecordBook)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", tornwitness.ErrUnread, name, err)
		}
		attempt, file := filepath.Split(as)
		frames, _, err := normalnode.ReadReportSeal(filepath.Clean(attempt), file, raw)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", tornwitness.ErrUnread, name, err)
		}
		for _, f := range frames {
			out = append(out, tornwitness.Extra{Name: filepath.Join(normalnode.ReportSealDirectory, as), Data: f, Intended: true})
		}
		return nil
	})
	return out, err
}

// starts names how often this node's daemon has started, by the files that each start
// leaves (tornwitness.StartsText). A name of another form gives no answer.
func (j *stoppedJournal) starts() (string, error) {
	names, err := incarnations(j.c.ControlDir)
	if err != nil {
		return "", err
	}
	return tornwitness.StartsText(names), nil
}

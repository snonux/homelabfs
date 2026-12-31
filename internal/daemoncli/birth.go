package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// The birth record of a journal root (docs/spec/Checkpoints-W3-noted-disks.md, "The birth
// record"; REVIEW-cl5-6.md, Q3). replication-serve makes it on a root that had no entry, for
// a node that never started before, and every start notes itself beside it. The repair counts
// a disk only with a whole record that names every start of its node, so a disk of an older
// version, an emptied or replaced one and a dataset that is not mounted refuse by themselves.

// launched is the hook of normalnode.Start: the incarnation of this start is durable, and no
// frame was taken or written yet. An error of the birth record is reported and does not stop
// the start: without the record this disk is in no repair, which is the safe side. A note of
// the ends that cannot be taken away ends the start (journal_ends.go).
func (s *replicationServe) launched(c Config, newRoot bool) func(context.Context, cluster.Identity) error {
	root := filepath.Join(c.ControlDir, "normal-journal")
	return func(_ context.Context, self cluster.Identity) error {
		if c.AllOriginRestored {
			s.roles.Journal = rollback.JournalOf(record.Launch{Node: self.Node, Incarnation: self.Incarnation}) // before anything opens it
		}
		ids, err := incarnations(c.ControlDir)
		if err == nil && newRoot && len(ids) == 1 && ids[0] == self.Incarnation.String() {
			err = giveBirth(root, self.Cluster, self.Node)
		}
		if err == nil {
			err = noteLaunch(root, self)
		}
		if err != nil {
			s.log.Warn("the birth record of the journal was not written, so this disk is in no journal repair", "error", err)
		}
		// Only now the note of the last clean stop goes: this start counts, so the birth record tells a
		// journal that is set back behind it, and nothing was written to a journal yet (REVIEW-cl5-9.md, X1).
		if err := dropEnds(c.ControlDir); err != nil {
			return fmt.Errorf("the note of where the journals ended at the last clean stop (%s in control_dir) cannot be taken away, and it would be an old note beside a node that runs, so this start ends before it writes a frame. Find out why the file cannot be removed; do not remove it by hand before the next start has compared it: %w", endsFile, err)
		}
		return nil
	}
}

// incarnations lists the starts of the node by the files in its control directory. A name of
// another form gives no answer.
func incarnations(controlDir string) ([]string, error) {
	dir := filepath.Join(controlDir, incarnationsName)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		text, ok := strings.CutSuffix(e.Name(), ".json")
		if _, err := fsapi.ParseUUID(text); err != nil || !ok {
			return nil, fmt.Errorf("%w: %s: no incarnation", tornwitness.ErrUnread, filepath.Join(dir, e.Name()))
		}
		names = append(names, text)
	}
	return names, nil
}

// giveBirth makes the record in root, which had no entry. The file is written under another
// name, since it names its own number, and counts once it has its name and all is synced.
func giveBirth(root string, clusterID, node fsapi.UUID) (retErr error) {
	dir := filepath.Join(root, tornwitness.BirthTree)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, tornwitness.BirthFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("the file system gives no file number")
	}
	raw, err := tornwitness.EncodeBirth(clusterID, node, st.Ino)
	if err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	err, f = errors.Join(err, f.Close()), nil
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, tornwitness.BirthFile)); err != nil {
		return err
	}
	if err := noteSince(dir); err != nil {
		return err
	}
	return errors.Join(syncDirectory(dir), syncDirectory(root))
}

// bornChanged is the change time of the file born in dir, as the file system gives it, in
// nanoseconds. A rename, a write and a change of owner or mode move it, a read does not, and
// no tool that copies files can set it (REVIEW-cl5-7.md, S3).
func bornChanged(dir string) (int64, error) {
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(dir, tornwitness.BirthFile), &st); err != nil {
		return 0, err
	}
	return st.Ctim.Nano(), nil
}

// noteSince writes the empty file whose name says when born last changed. born has its name
// by now, and nothing changes it after this.
func noteSince(dir string) error {
	changed, err := bornChanged(dir)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, tornwitness.BirthSince+strconv.FormatInt(changed, 10)), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// noteLaunch adds this start to a whole record of this node. Without one it writes nothing:
// a root that was not new gets no record from a later start.
func noteLaunch(root string, self cluster.Identity) error {
	dir := filepath.Join(root, tornwitness.BirthTree)
	name := filepath.Join(dir, tornwitness.BirthFile)
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		return nil
	}
	raw, err := readRegular(name, 1<<16)
	if err != nil {
		return err
	}
	b, err := tornwitness.DecodeBirth(raw, st.Ino)
	if err != nil || b.Cluster != self.Cluster.String() || b.Node != self.Node.String() {
		return nil // not this node's record: it does not count, and nothing is added to it
	}
	f, err := os.OpenFile(filepath.Join(dir, tornwitness.BirthLaunch+self.Incarnation.String()), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close(), syncDirectory(dir))
}

func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// checkBirth compares the birth record that the scan read with this node (FitBirth).
func (j *stoppedJournal) checkBirth(r *tornwitness.Result) error {
	ids, err := incarnations(j.c.ControlDir)
	if err != nil {
		return err
	}
	changed := int64(0)
	if r.Birth != nil { // the scan read born, so it is there
		if changed, err = bornChanged(filepath.Join(j.c.ControlDir, "normal-journal", tornwitness.BirthTree)); err != nil {
			return fmt.Errorf("%w: %w", tornwitness.ErrUnread, err)
		}
	}
	r.FitBirth(j.cluster, j.node, ids, changed)
	return nil
}

package hostreg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"golang.org/x/sys/unix"
)

// The approval replay state (EW1b C5) lives in <witness>/approvals:
//
//   - one file per consumed approval, named by its nonce, written once by
//     exclusive create, file sync and directory sync;
//   - ORDINAL, the highest consumed audit ordinal as canonical decimal and
//     a newline, replaced by temporary file, sync, rename, directory sync
//     after the approval file is durable.
//
// The directory and ORDINAL ("0") are made by the enrollment step. The
// daemon never creates either: without them the state is unknown and
// approve, apply and resume refuse (the start does not). An approval file
// above ORDINAL is the crash between the two writes and counts as
// consumed; ORDINAL above every file means a record was removed and
// refuses. Any file that is not exactly canonical refuses. Nothing here
// deletes a record.
const (
	ReplayDir     = "approvals"
	ReplayOrdinal = "ORDINAL"
	replayTemp    = "ORDINAL.tmp"
	ReplaySchema  = "homelabfs.emergency-approval-replay/1"
	maxReplay     = 1 << 10
	// MaxReplayRecords bounds the directory scan and the guard.
	MaxReplayRecords = 1024
)

type replayDoc struct {
	Schema         string `json:"schema"`
	Nonce          string `json:"nonce"`
	Transition     string `json:"transition"`
	PlanSHA256     string `json:"plan_sha256"`
	ApprovalSHA256 string `json:"approval_sha256"`
	Ordinal        string `json:"ordinal"`
}

// EncodeReplay returns the canonical bytes of one consumed approval.
func EncodeReplay(c emergencyadmin.ConsumedApproval) ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(replayDoc{Schema: ReplaySchema, Nonce: c.Nonce, Transition: c.Transition,
		PlanSHA256: c.PlanSHA256, ApprovalSHA256: c.ApprovalSHA256, Ordinal: strconv.FormatUint(c.Ordinal, 10)})
	if err != nil {
		return nil, err
	}
	return admin.CanonicalJSON(raw)
}

// DecodeReplay accepts only exact canonical bytes.
func DecodeReplay(data []byte) (emergencyadmin.ConsumedApproval, error) {
	var d replayDoc
	var c emergencyadmin.ConsumedApproval
	if _, err := admin.StrictJSONKeys(data, maxReplay, &d); err != nil {
		return c, err
	}
	if d.Schema != ReplaySchema {
		return c, fmt.Errorf("hostreg: replay schema %q", d.Schema)
	}
	if err := admin.CheckU64(d.Ordinal); err != nil {
		return c, err
	}
	n, err := strconv.ParseUint(d.Ordinal, 10, 64)
	if err != nil {
		return c, err
	}
	c = emergencyadmin.ConsumedApproval{Nonce: d.Nonce, Transition: d.Transition, PlanSHA256: d.PlanSHA256, ApprovalSHA256: d.ApprovalSHA256, Ordinal: n}
	again, err := EncodeReplay(c)
	if err != nil {
		return c, err
	}
	if !bytes.Equal(again, data) {
		return c, errors.New("hostreg: noncanonical replay record")
	}
	return c, nil
}

// ReplayStore is the file-backed emergencyadmin.ApprovalReplayStore.
type ReplayStore struct {
	dir string
	uid uint32
}

// NewReplayStore names the replay directory of a witness directory. It
// touches nothing; Load reports a missing or defective directory.
func NewReplayStore(witness string, uid uint32) *ReplayStore {
	return &ReplayStore{dir: filepath.Join(witness, ReplayDir), uid: uid}
}

// replayHook is called before each step of Consume; tests stop a write
// part way with it. Nil outside tests.
var replayHook func(step string) error

func replayStep(step string) error {
	if replayHook == nil {
		return nil
	}
	return replayHook(step)
}

// readPrivate reads one regular file of the daemon UID without following
// a symlink.
func (s *ReplayStore) readPrivate(name string) ([]byte, error) {
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != s.uid || st.Mode&0o022 != 0 {
		return nil, fmt.Errorf("hostreg: replay file %s must be a regular file owned by the daemon uid with no group or other write", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxReplay+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxReplay {
		return nil, fmt.Errorf("hostreg: replay file %s exceeds %d bytes", name, maxReplay)
	}
	return raw, nil
}

func (s *ReplayStore) checkDir() error {
	var st unix.Stat_t
	if err := unix.Lstat(s.dir, &st); err != nil {
		return fmt.Errorf("hostreg: approval replay directory: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != s.uid || st.Mode&0o777 != 0o700 {
		return errors.New("hostreg: approval replay directory must be a directory owned by the daemon uid with mode 0700")
	}
	return nil
}

func decodeOrdinal(raw []byte) (uint64, error) {
	if len(raw) < 2 || raw[len(raw)-1] != '\n' {
		return 0, errors.New("hostreg: noncanonical replay ordinal")
	}
	text := string(raw[:len(raw)-1])
	if err := admin.CheckU64(text); err != nil {
		return 0, err
	}
	return strconv.ParseUint(text, 10, 64)
}

// Load returns every consumed approval, or an error when the state is not
// exactly known.
func (s *ReplayStore) Load() ([]emergencyadmin.ConsumedApproval, error) {
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	d, err := os.Open(s.dir)
	if err != nil {
		return nil, err
	}
	names, err := d.Readdirnames(MaxReplayRecords + 3)
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(names) > MaxReplayRecords+2 {
		return nil, fmt.Errorf("hostreg: more than %d replay records", MaxReplayRecords)
	}
	var out []emergencyadmin.ConsumedApproval
	var highest uint64
	for _, name := range names {
		if name == ReplayOrdinal || name == replayTemp {
			continue // the pointer is read below; a leftover temporary is ignored
		}
		raw, err := s.readPrivate(name)
		if err != nil {
			return nil, err
		}
		c, err := DecodeReplay(raw)
		if err != nil {
			return nil, fmt.Errorf("hostreg: replay record %s: %w", name, err)
		}
		if c.Nonce != name {
			return nil, fmt.Errorf("hostreg: replay record %s holds nonce %s", name, c.Nonce)
		}
		out, highest = append(out, c), max(highest, c.Ordinal)
	}
	raw, err := s.readPrivate(ReplayOrdinal)
	if err != nil {
		return nil, fmt.Errorf("hostreg: replay ordinal: %w", err)
	}
	pointer, err := decodeOrdinal(raw)
	if err != nil {
		return nil, err
	}
	if pointer > highest {
		return nil, fmt.Errorf("hostreg: replay ordinal %d is above every record (highest %d): a record is missing", pointer, highest)
	}
	return out, nil
}

// writeSynced writes raw to a new or truncated private file and syncs it.
func writeSynced(name string, flag int, raw []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|flag|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := replayStep("sync " + filepath.Base(name)); err != nil {
		return errors.Join(err, f.Close())
	}
	return errors.Join(f.Sync(), f.Close())
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Consume makes c durable: the approval file first, then the ordinal
// pointer. An error means the state is unknown to this process; the guard
// then refuses until a restart reads what is durable.
func (s *ReplayStore) Consume(c emergencyadmin.ConsumedApproval) error {
	raw, err := EncodeReplay(c)
	if err != nil {
		return err
	}
	if err := s.checkDir(); err != nil {
		return err
	}
	if err := replayStep("create"); err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(s.dir, c.Nonce), os.O_EXCL, raw); err != nil {
		return err
	}
	if err := syncDir(s.dir); err != nil {
		return err
	}
	if err := replayStep("ordinal"); err != nil {
		return err
	}
	temp := filepath.Join(s.dir, replayTemp)
	if err := writeSynced(temp, os.O_TRUNC, []byte(strconv.FormatUint(c.Ordinal, 10)+"\n")); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(s.dir, ReplayOrdinal)); err != nil {
		return err
	}
	return syncDir(s.dir)
}

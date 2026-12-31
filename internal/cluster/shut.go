package cluster

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// A control directory that a rollback has shut for good, in place (docs/design/Rollback-in-the-daemon.md, L3). The mark is written
// first, and node.json is written over behind it: no build of before knows the mark, and none takes that text for an identity.

// ShutMarkName is the name of the mark in the control directory.
const ShutMarkName = "rolled-back.json"

// ErrShut: no daemon ever runs on this control directory again.
var ErrShut = errors.New("this control directory was shut for good by a rollback")

// maxShutMark bounds the mark, which has a node.json of at most 4096 bytes in it.
const maxShutMark = 32 << 10

// ShutMark says who has shut the directory, and what its node.json was.
type ShutMark struct {
	Transition fsapi.UUID
	Plan       [32]byte
	NodeJSON   []byte
}

type shutManifest struct {
	FormatVersion uint64 `json:"format_version"`
	Transition    string `json:"transition_id"`
	Plan          string `json:"plan_sha256"`
	NodeJSON      string `json:"node_json"`
}

func (m ShutMark) encode() ([]byte, error) {
	raw, err := json.Marshal(shutManifest{FormatVersion: 1, Transition: m.Transition.String(), Plan: hex.EncodeToString(m.Plan[:]), NodeJSON: string(m.NodeJSON)})
	return append(raw, '\n'), err
}

func decodeShutMark(raw []byte) (m ShutMark, err error) {
	var d shutManifest
	if err := decodeStrict(raw, &d); err != nil {
		return m, err
	}
	if m.Transition, err = fsapi.ParseUUID(d.Transition); err != nil {
		return m, err
	}
	n, err := hex.Decode(m.Plan[:], []byte(d.Plan[:min(len(d.Plan), 64)]))
	if err != nil {
		return m, err
	}
	m.NodeJSON = []byte(d.NodeJSON)
	again, err := m.encode()
	if err != nil || d.FormatVersion != 1 || !m.Transition.Valid() || n != len(m.Plan) || !bytes.Equal(again, raw) {
		return m, errors.Join(errors.New("it was not written by this program"), err)
	}
	return m, nil
}

// ReadShutMark returns the mark in dir and its bytes, or nil without one. One that is there and cannot be read is ErrShut too.
func ReadShutMark(dir string) (_ *ShutMark, raw []byte, retErr error) {
	name := filepath.Join(dir, ShutMarkName)
	if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	f, err := openPrivate(name)
	if err == nil {
		raw, err = io.ReadAll(io.LimitReader(f, maxShutMark+1))
		err = errors.Join(err, f.Close())
	}
	var m ShutMark
	if err == nil {
		m, err = decodeShutMark(raw)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s is there and cannot be read: %w", ErrShut, name, err)
	}
	return &m, raw, nil
}

// CheckNotShut refuses a directory with a mark and names it. Everything that opens a control directory asks, before it changes anything there.
// So the mark of a disk-fill that did not end is asked for here too.
func CheckNotShut(dir string) error {
	if err := checkNotFilling(dir); err != nil {
		return err
	}
	m, _, err := ReadShutMark(dir)
	if err != nil || m == nil {
		return err
	}
	return fmt.Errorf("%w: %s names transition %s. The volume went on from a snapshot set in new directories, and what is here is only kept. "+
		"Never remove the mark; a node of this volume runs on its new control directory", ErrShut, filepath.Join(dir, ShutMarkName), m.Transition)
}

// shutText is what node.json has from then on. A build that does not know the mark names the first key of an identity file that it
// refuses, so the key says where to look.
func (m ShutMark) shutText() []byte {
	return []byte(`{"shut_by_a_rollback_see_` + ShutMarkName + `":"` + m.Transition.String() + `"}` + "\n")
}

// Stopped holds the lifetime lock of a directory in which no daemon runs, whether it is shut or not. No launch comes from it.
type Stopped struct {
	dir  string
	lock *os.File
	now  []byte // node.json as it is
	mark *ShutMark
	raw  []byte // of the mark
}

// HoldStopped is HoldNode for the commands of a rollback, which work on a directory that is shut already too. It changes nothing.
func HoldStopped(dir string, node fsapi.UUID) (_ *Stopped, retErr error) {
	if err := checkControl(dir); err != nil {
		return nil, err
	}
	name := filepath.Join(dir, "node.json")
	lock, err := openPrivate(name)
	if err != nil {
		return nil, nodeError(name, err)
	}
	s := &Stopped{dir: dir, lock: lock}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, s.Close())
		}
	}()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("exclusive node lifecycle: a daemon of this node runs, or another command: %w", err)
	}
	if err := sameFile(lock, name); err != nil {
		return nil, err
	}
	return s, s.read(node)
}

// sameFile makes sure that the locked file is the one that a start would open.
func sameFile(f *os.File, name string) error {
	held, err := f.Stat()
	if err != nil {
		return err
	}
	now, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(held, now) {
		return fmt.Errorf("%s was replaced meanwhile", name)
	}
	return nil
}

func (s *Stopped) read(node fsapi.UUID) (err error) {
	if s.mark, s.raw, err = ReadShutMark(s.dir); err != nil {
		return err
	}
	if s.now, err = io.ReadAll(io.NewSectionReader(s.lock, 0, 4097)); err != nil {
		return err
	}
	if err := identifies(s.NodeJSON(), s.lock.Name(), node); err != nil {
		return err
	}
	// Behind a mark there is the old text, the new one, or what a crash between the two left. Another identity was put there by hand.
	var other nodeManifest
	if s.mark != nil && !bytes.Equal(s.now, s.mark.NodeJSON) && decodeStrict(s.now, &other) == nil {
		return fmt.Errorf("%w, and %s was made again since and names node %s: find out who did that", ErrShut, s.lock.Name(), other.Node)
	}
	return nil
}

// Mark returns the mark and its bytes, or nil.
func (s *Stopped) Mark() (*ShutMark, []byte) { return s.mark, s.raw }

// NodeJSON is the identity file as it was before any shut.
func (s *Stopped) NodeJSON() []byte {
	if s.mark != nil {
		return s.mark.NodeJSON
	}
	return s.now
}

// Done reports whether the mark is there and node.json is written over.
func (s *Stopped) Done() bool { return s.mark != nil && bytes.Equal(s.now, s.mark.shutText()) }

// Close releases the lock.
func (s *Stopped) Close() error { return s.lock.Close() }

// The steps of Shut beside those of vfs.PublishFile, which writes the mark. A test ends it behind each.
const (
	ShutMarkSynced = "the mark is durable"
	ShutEmptied    = "node.json is empty"
	ShutWritten    = "node.json is written"
)

// Shut writes the mark, unless there is one, and then writes over node.json in place: a start that has the file open already reads the new
// text behind its lock. A mark that is there stays as it is, whoever made it; whether that one will do is for the caller to say before.
// It can be called again behind a crash at any point. In the end it reads both back.
func (s *Stopped) Shut(ctx context.Context, transition fsapi.UUID, plan [32]byte, step func(string) error) error {
	if step == nil {
		step = func(string) error { return nil }
	}
	if !transition.Valid() || plan == [32]byte{} {
		return errors.New("a shut needs its transition and its plan")
	}
	if err := s.writeMark(ctx, ShutMark{Transition: transition, Plan: plan, NodeJSON: s.NodeJSON()}, step); err != nil {
		return fmt.Errorf("the mark %s: %w", filepath.Join(s.dir, ShutMarkName), err)
	}
	if err := s.overwrite(step); err != nil {
		return fmt.Errorf("write over %s: %w", s.lock.Name(), err)
	}
	return s.readBack()
}

func (s *Stopped) writeMark(ctx context.Context, m ShutMark, step func(string) error) (retErr error) {
	disk, err := vfs.NewOS(ctx, s.dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, disk.Close()) }()
	if s.mark == nil {
		raw, err := m.encode()
		if err != nil {
			return err
		}
		if err := vfs.PublishFile(ctx, disk, ShutMarkName+".tmp", ShutMarkName, raw, step); err != nil {
			return err
		}
		s.mark, s.raw = &m, raw
	} else if err := syncPath(filepath.Join(s.dir, ShutMarkName)); err != nil { // of a run that ended before it was durable
		return err
	} else if err := disk.SyncDir(ctx, "."); err != nil {
		return err
	}
	return step(ShutMarkSynced)
}

func syncPath(name string) error {
	f, err := openPrivate(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (s *Stopped) overwrite(step func(string) error) (retErr error) {
	fd, err := unix.Open(s.lock.Name(), unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), s.lock.Name())
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	held, err := s.lock.Stat()
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err != nil || !os.SameFile(held, st) {
		return errors.Join(errors.New("it was replaced meanwhile"), err)
	}
	if !s.Done() {
		if err := f.Truncate(0); err != nil {
			return err
		}
		if err := step(ShutEmptied); err != nil {
			return err
		}
		if _, err := f.WriteAt(s.mark.shutText(), 0); err != nil {
			return err
		}
		if err := step(ShutWritten); err != nil {
			return err
		}
	}
	return f.Sync()
}

func (s *Stopped) readBack() error {
	want := s.raw
	m, raw, err := ReadShutMark(s.dir)
	if err != nil {
		return err
	}
	now, err := os.ReadFile(s.lock.Name())
	if err != nil {
		return err
	}
	if m == nil || !bytes.Equal(raw, want) || !bytes.Equal(now, m.shutText()) {
		return errors.New("the mark or node.json read back is not what was written")
	}
	s.now = now
	return nil
}

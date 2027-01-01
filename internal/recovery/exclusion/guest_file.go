package exclusion

// The launch of the guest, as the host hands it in (task ad5, T12; docs/spec/Takeover/11-broker-process.md, "The join record at the
// nodes"). Only the host knows it: nothing in a guest tells one start of its bhyve process from the next.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"syscall"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrGuestFile: the file does not say in which launch of which guest this node runs.
var ErrGuestFile = errors.New("exclusion: the file with the launch of the guest is refused")

const (
	guestVersion = 1
	maxGuestFile = 1024
)

type guestFile struct {
	Version     int    `json:"version"`
	VM          string `json:"vm"`
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	Launch      string `json:"launch"`
}

// EncodeGuest is what the host writes for one start of a guest, before that start.
func EncodeGuest(t codec.Target) ([]byte, error) {
	if !t.VM.Valid() || !t.Launch.Node.Valid() || !t.Launch.Incarnation.Valid() || !t.Launch.Launch.Valid() {
		return nil, fmt.Errorf("%w: an ID is no UUID", ErrGuestFile)
	}
	raw, err := json.Marshal(guestFile{guestVersion, t.VM.String(), t.Launch.Node.String(), t.Launch.Incarnation.String(), t.Launch.Launch.String()})
	return append(raw, '\n'), err
}

// DecodeGuest takes what EncodeGuest makes, for this node and no other.
func DecodeGuest(raw []byte, node record.UUID) (codec.Target, error) {
	var g guestFile
	keys, err := admin.StrictJSONKeys(raw, maxGuestFile, &g)
	if err == nil && !slices.Equal(keys, []string{"incarnation", "launch", "node", "version", "vm"}) {
		err = errors.New("it needs version, vm, node, incarnation and launch")
	}
	if err == nil && g.Version != guestVersion {
		err = fmt.Errorf("version %d", g.Version)
	}
	var t codec.Target
	for _, f := range []struct {
		to   *record.UUID
		text string
	}{{&t.VM, g.VM}, {&t.Launch.Node, g.Node}, {&t.Launch.Incarnation, g.Incarnation}, {&t.Launch.Launch, g.Launch}} {
		if err == nil {
			if err = admin.CheckUUID(f.text); err == nil {
				*f.to, err = fsapi.ParseUUID(f.text)
			}
		}
	}
	switch {
	case err != nil:
		return codec.Target{}, fmt.Errorf("%w: %w", ErrGuestFile, err)
	case t.Launch.Node != node:
		return codec.Target{}, fmt.Errorf("%w: it is for node %v", ErrGuestFile, t.Launch.Node)
	}
	return t, nil
}

// ReadGuest reads the file at the start of the daemon. It cannot see whether the host wrote it for this very boot: the path has to
// be one that the host makes anew at each start of the guest, never a file on a disk that stays with it. With the launch of
// an earlier boot, the end of that one would close a daemon that lives.
func ReadGuest(path string, node record.UUID) (codec.Target, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return codec.Target{}, fmt.Errorf("%w: %s: %w", ErrGuestFile, path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }() // it was only read
	st, err := f.Stat()
	if err != nil {
		return codec.Target{}, fmt.Errorf("%w: %w", ErrGuestFile, err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o022 != 0 {
		return codec.Target{}, fmt.Errorf("%w: %s has to be a file that nobody but its owner can write", ErrGuestFile, path)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || sys.Uid != 0 && int(sys.Uid) != os.Geteuid() { // an owner can write to it again at any time
		return codec.Target{}, fmt.Errorf("%w: %s has to be root's, or of the user that this daemon runs as", ErrGuestFile, path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxGuestFile+1))
	if err != nil {
		return codec.Target{}, fmt.Errorf("%w: %w", ErrGuestFile, err)
	}
	return DecodeGuest(raw, node)
}

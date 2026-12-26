package csihost

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The file that keeps which guest boot was seen in which run of the VM process, and
// its temporary file. It is apart from csirecord's file, whose format is fixed.
const (
	bootsName     = "boots"
	bootsTemp     = "boots.tmp"
	bootsMagic    = "homelabfs.csi-boots/1 "
	maxBootsBytes = 64 << 10
	maxLaunch     = 256 // bytes of a launch's name
)

// Boots remembers guest boots over a restart of the daemon (task xb5). What it holds
// was true when it was written and stays true, because a launch has its name, with its
// VM's, for good. A tie is written only after the proof that this process was the NFS
// client then (Launches.Client). A tie to another VM than the one that guest_vm names now
// is not used (Launches.Mine). So a file that is lost or older only knows less, and an
// unknown boot blocks.
// View backends have independent steps. Serialize access to the shared
// map and the whole read-modify-write of the single boots file.
type Boots struct {
	mu    sync.Mutex
	fs    vfs.FS
	known map[csirecord.ID]string
}

type bootEntry struct {
	Boot   csirecord.ID
	Launch string
}

// OpenBoots reads the file in fs, which this daemon alone uses. There is always a
// usable result: an error means that a file is there and cannot be used, so that
// nothing is known. The next boot replaces it.
func OpenBoots(ctx context.Context, fs vfs.FS) (*Boots, error) {
	b := &Boots{fs: fs, known: map[csirecord.ID]string{}}
	data, err := readBoots(ctx, fs)
	if errors.Is(err, iofs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, fmt.Errorf("csihost: guest boots: %w", err)
	}
	known, err := decodeBoots(data)
	if err != nil {
		return b, err
	}
	b.known = known
	return b, nil
}

// put makes boot durable as one of launch, before it counts. It forgets others than
// keep if there are too many. After an error nothing changed here; the file may have.
func (b *Boots) put(ctx context.Context, boot csirecord.ID, launch string, keep csirecord.ID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := maps.Clone(b.known)
	for old := range b.known {
		if len(next) < maxBoots {
			break
		}
		if old != keep {
			delete(next, old)
		}
	}
	next[boot] = launch
	data, err := encodeBoots(next)
	if err != nil {
		return err
	}
	if err := writeBoots(ctx, b.fs, data); err != nil {
		return fmt.Errorf("csihost: guest boots: %w", err)
	}
	b.known = next
	return nil
}

func encodeBoots(known map[csirecord.ID]string) ([]byte, error) {
	list := make([]bootEntry, 0, len(known))
	for boot, launch := range known {
		// JSON would write another byte as something else.
		if launch == "" || len(launch) > maxLaunch || strings.ContainsFunc(launch, func(r rune) bool { return r < ' ' || r > '~' }) {
			return nil, fmt.Errorf("csihost: launch %.80q of %d bytes", launch, len(launch))
		}
		list = append(list, bootEntry{boot, launch})
	}
	slices.SortFunc(list, func(x, y bootEntry) int { return bytes.Compare(x.Boot[:], y.Boot[:]) })
	body, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	return append([]byte(bootsMagic+hex.EncodeToString(sum[:])+"\n"), body...), nil
}

// decodeBoots accepts only what encodeBoots makes.
func decodeBoots(data []byte) (map[csirecord.ID]string, error) {
	corrupt := func(err error) error {
		return fmt.Errorf("csihost: the file of guest boots is corrupt: %w", cmp.Or(err, errors.New("not canonical")))
	}
	_, body, _ := bytes.Cut(data, []byte("\n"))
	var list []bootEntry
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, corrupt(err)
	}
	known := make(map[csirecord.ID]string, len(list))
	for _, e := range list {
		known[e.Boot] = e.Launch
	}
	again, err := encodeBoots(known)
	if err != nil || len(list) > maxBoots || !bytes.Equal(again, data) {
		return nil, corrupt(err)
	}
	return known, nil
}

func readBoots(ctx context.Context, fs vfs.FS) (data []byte, retErr error) {
	f, err := fs.Open(ctx, bootsName, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	for buf := make([]byte, 16<<10); ; {
		n, err := f.ReadAt(ctx, buf, int64(len(data)))
		data = append(data, buf[:n]...)
		switch {
		case errors.Is(err, io.EOF):
			return data, nil
		case err != nil:
			return nil, err
		case len(data) > maxBootsBytes:
			return nil, fmt.Errorf("more than %d bytes", maxBootsBytes)
		}
	}
}

// writeBoots replaces the file: temporary file, file sync, rename, directory sync.
func writeBoots(ctx context.Context, fs vfs.FS, data []byte) (retErr error) {
	ctx = context.WithoutCancel(ctx)
	f, err := fs.Open(ctx, bootsTemp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, err := f.WriteAt(ctx, data, 0)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync(ctx)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := fs.Rename(ctx, bootsTemp, bootsName); err != nil {
		return err
	}
	return fs.SyncDir(ctx, ".")
}

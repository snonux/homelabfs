package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

type reservation struct {
	Magic     string `json:"magic"`
	Major     uint16 `json:"major"`
	Operation string `json:"operation_uuid"`
	Object    idWire `json:"object_id"`
}

// allocationTemp is where Allocate spools; a power cut can leave one beside no
// allocation.json. The next Allocate of the operation replaces it.
const allocationTemp = "allocation.json.tmp"

// Allocate durably reserves a fresh random UUIDv4 for an operation. Reservations
// survive crashes and are checked alongside retained object identities and
// tombstones. Calling it again for the same operation returns the same ID.
func (s *Store) Allocate(ctx context.Context, operation fsapi.UUID) (fsapi.ObjectID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return fsapi.ObjectID{}, err
	}
	if !operation.Valid() {
		return fsapi.ObjectID{}, fsapi.Invalid
	}
	pending, err := s.reservations(ctx)
	if err != nil {
		return fsapi.ObjectID{}, err
	}
	if id, ok := pending[operation]; ok {
		dir := "staging/" + operation.String()
		if err = s.syncFiles(ctx, dir, []string{"allocation.json"}); err != nil {
			return fsapi.ObjectID{}, err
		}
		if err = s.data.SyncDir(ctx, "staging"); err != nil {
			return fsapi.ObjectID{}, err
		}
		return id, nil
	}
	// Live objects only (limits table, S4b): retired allocations are
	// counted, not limited; their identities stay reserved below.
	if t := s.cat.catalogTotals(); len(pending)+t.Objects >= s.config.Limits.Objects {
		return fsapi.ObjectID{}, fsapi.NoSpace
	}
	for attempt := 0; attempt < 32; attempt++ {
		var allocation fsapi.UUID
		if _, err = io.ReadFull(s.config.Random, allocation[:]); err != nil {
			return fsapi.ObjectID{}, err
		}
		allocation[6] = allocation[6]&0x0f | 0x40
		allocation[8] = allocation[8]&0x3f | 0x80
		id := fsapi.ObjectID{Home: s.config.Volume, Allocation: allocation}
		used := false
		for _, v := range pending {
			if v == id {
				used = true
			}
		}
		if _, ok := s.object(id); ok {
			used = true
		}
		if _, ok := s.retiredAs(id); ok {
			used = true
		}
		if err = s.catalogErr(); err != nil {
			return fsapi.ObjectID{}, err
		}
		_, err = s.data.Stat(ctx, objectPath(id))
		if err == nil {
			used = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fsapi.ObjectID{}, err
		}
		if used {
			continue
		}
		dir := "staging/" + operation.String()
		if err = s.mkdirPrivate(ctx, dir); err != nil {
			return fsapi.ObjectID{}, err
		}
		raw, e := jsonBytes(reservation{"HOMELABFS-ALLOCATION", 1, operation.String(), toID(id)})
		if e != nil {
			return fsapi.ObjectID{}, e
		}
		if e = vfs.PublishFile(ctx, s.data, dir+"/"+allocationTemp, dir+"/allocation.json", raw, nil); e != nil {
			return fsapi.ObjectID{}, e
		}
		return id, nil
	}
	return fsapi.ObjectID{}, fmt.Errorf("%w: allocation collision budget", fsapi.NoSpace)
}

func (s *Store) reservations(ctx context.Context) (map[fsapi.UUID]fsapi.ObjectID, error) {
	dirs, err := scanDir(ctx, s.data, "staging", s.config.Limits.Operations)
	if err != nil {
		return nil, err
	}
	out := map[fsapi.UUID]fsapi.ObjectID{}
	seen := map[fsapi.ObjectID]bool{}
	for _, d := range dirs {
		if !d.Info.Mode.IsDir() || !uuidName(d.Name) {
			return nil, fsapi.Invalid
		}
		p := "staging/" + d.Name + "/allocation.json"
		raw, e := readPrivate(ctx, s.data, p, s.config.OwnerUID, s.config.Limits.FileBytes)
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		var r reservation
		if e == nil {
			e = strictJSON(raw, &r)
		}
		if errors.Is(e, fsapi.Invalid) {
			return nil, fmt.Errorf("reservation %s is unfinished or damaged; the object ID it held is unknown, so it is not made again: "+
				"if the operation %s was never confirmed, move the directory staging/%s away and keep it; else restore the file from a snapshot: %w", p, d.Name, d.Name, e)
		}
		if e != nil {
			return nil, e
		}
		op, e := fsapi.ParseUUID(r.Operation)
		if e != nil {
			return nil, e
		}
		id, e := fromID(r.Object)
		if e != nil {
			return nil, e
		}
		if r.Magic != "HOMELABFS-ALLOCATION" || r.Major != 1 || r.Operation != d.Name || id.Home != s.config.Volume || seen[id] {
			return nil, fsapi.Invalid
		}
		seen[id] = true
		out[op] = id
	}
	return out, nil
}
func (s *Store) mkdirPrivate(ctx context.Context, p string) error {
	if err := s.data.Mkdir(ctx, p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := s.checkPrivate(ctx, p, true); err != nil {
		return err
	}
	return s.data.SyncDir(ctx, path.Dir(p))
}
func (s *Store) immutable(ctx context.Context, p string, raw []byte) error {
	err := writeNew(ctx, s.data, p, raw, !s.unsynced)
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	old, e := readPrivate(ctx, s.data, p, s.config.OwnerUID, s.config.Limits.FileBytes)
	if e != nil {
		return e
	}
	if !bytes.Equal(old, raw) {
		return fmt.Errorf("%w: immutable artifact conflict", fsapi.Stale)
	}
	f, e := s.data.Open(ctx, p, os.O_RDONLY, 0)
	if e != nil {
		return e
	}
	defer func() { _ = f.Close() }()
	if e = f.Sync(ctx); e != nil {
		return e
	}
	return s.data.SyncDir(ctx, path.Dir(p))
}

func (s *Store) checkReservation(ctx context.Context, d Descriptor) error {
	pending, err := s.reservations(ctx)
	if err != nil {
		return err
	}
	for op, id := range pending {
		if id == d.Object && op != d.Creation {
			return fmt.Errorf("%w: reserved allocation belongs to another operation", fsapi.Stale)
		}
	}
	return nil
}

func (s *Store) syncFiles(ctx context.Context, dir string, names []string) error {
	for _, name := range names {
		p := dir + "/" + name
		if err := s.checkPrivate(ctx, p, false); err != nil {
			return err
		}
		f, err := s.data.Open(ctx, p, os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		err = f.Sync(ctx)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return s.data.SyncDir(ctx, dir)
}

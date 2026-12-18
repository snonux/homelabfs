package fsservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (s *Service) checkRoots(ctx context.Context) error {
	roots := []interface {
		Stat(context.Context, string) (vfs.Info, error)
	}{s.config.Source, s.config.Reservations, s.config.Workspace.Data, s.config.Workspace.Journal, s.config.Workspace.Progress}
	identities := make(map[vfs.Identity]bool)
	for _, root := range roots {
		if root == nil {
			return fsapi.Invalid
		}
		info, err := root.Stat(ctx, ".")
		if err != nil {
			return err
		}
		if info.Mode != fs.ModeDir|0o700 || info.UID != s.config.Storage.OwnerUID || identities[info.Identity] {
			return fsapi.Permission
		}
		identities[info.Identity] = true
	}
	return nil
}

// scanReservations admits every reservation file before replay. It returns
// the allocations of abandoned reservations (task i65): an empty file under
// a valid reservation name is the shape a kill between reserve's exclusive
// create and its write leaves. reserve never returned that allocation, so
// no frame can name it; holdAbandoned checks that against the journal.
func (s *Service) scanReservations(ctx context.Context) ([]fsapi.ObjectID, error) {
	var abandoned []fsapi.ObjectID
	f := s.config.Reservations
	dir, err := f.OpenDir(ctx, ".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	root, err := dir.Stat(ctx)
	if err != nil {
		return nil, err
	}
	count := 0
	for {
		page, err := dir.ReadDir(ctx, 64)
		if err != nil && err != io.EOF {
			return nil, err
		}
		for _, e := range page {
			count++
			if count > s.config.Limits.Reservations {
				return nil, fsapi.NoSpace
			}
			if !strings.HasPrefix(e.Name, "allocation-") || !strings.HasSuffix(e.Name, ".hfr") || e.Info.Mode != 0o600 || e.Info.UID != s.config.Storage.OwnerUID || e.Info.Links != 1 || e.Info.Identity.Device != root.Identity.Device {
				return nil, fsapi.Invalid
			}
			if e.Info.Size == 0 {
				allocation, perr := fsapi.ParseUUID(strings.TrimSuffix(strings.TrimPrefix(e.Name, "allocation-"), ".hfr"))
				if perr != nil {
					return nil, fsapi.Invalid
				}
				abandoned = append(abandoned, fsapi.ObjectID{Home: s.config.Storage.Volume, Allocation: allocation})
				continue
			}
			if e.Info.Size != 104 {
				return nil, fsapi.Invalid
			}
			file, eerr := f.Open(ctx, e.Name, os.O_RDONLY, 0)
			if eerr != nil {
				return nil, eerr
			}
			raw := make([]byte, 104)
			n, eerr := file.ReadAt(ctx, raw, 0)
			closeErr := file.Close()
			if eerr != nil {
				return nil, eerr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if n != len(raw) {
				return nil, io.ErrUnexpectedEOF
			}
			hash := sha256.Sum256(raw[:72])
			if !bytes.Equal(raw[:8], []byte("HFSRSV01")) || !bytes.Equal(raw[72:], hash[:]) {
				return nil, fsapi.Invalid
			}
			var id fsapi.ObjectID
			var op fsapi.UUID
			copy(id.Home[:], raw[8:24])
			copy(id.Allocation[:], raw[24:40])
			copy(op[:], raw[40:56])
			if !bytes.Equal(raw[56:72], make([]byte, 16)) || id.Home != s.config.Storage.Volume || !id.Valid() || !op.Valid() || e.Name != "allocation-"+id.Allocation.String()+".hfr" || s.allocations[id] || s.ids[op] {
				return nil, fsapi.Stale
			}
			s.allocations[id] = true
			s.ids[op] = true
		}
		if err == io.EOF {
			break
		}
	}
	return abandoned, nil
}

// holdAbandoned runs after discover, which marks every allocation the
// journal names. An abandoned reservation of such an allocation was durable
// once and is now empty: damage, refused. Otherwise its allocation stays
// held, so reserve never hands it out again; the file is preserved.
func (s *Service) holdAbandoned(abandoned []fsapi.ObjectID) error {
	for _, id := range abandoned {
		if s.allocations[id] {
			return fmt.Errorf("%w: empty reservation of journaled allocation %s", fsapi.Invalid, id.Allocation)
		}
		s.allocations[id] = true
	}
	return nil
}
func (s *Service) newUUID() (fsapi.UUID, error) {
	if len(s.ids) >= s.config.Apply.MaxFrames+s.config.Limits.Reservations*2+s.config.Limits.Handles*2 {
		return fsapi.UUID{}, fsapi.NoSpace
	}
	for range 128 {
		var id fsapi.UUID
		if _, err := io.ReadFull(s.config.Random, id[:]); err != nil {
			return id, err
		}
		id[6] = (id[6] & 15) | 64
		id[8] = (id[8] & 63) | 128
		if !s.ids[id] {
			s.ids[id] = true
			return id, nil
		}
	}
	return fsapi.UUID{}, fmt.Errorf("%w: UUID collision budget", fsapi.NoSpace)
}
func (s *Service) reserve(ctx context.Context, op fsapi.UUID) (fsapi.ObjectID, error) {
	if len(s.allocations) >= s.config.Limits.Reservations {
		return fsapi.ObjectID{}, fsapi.NoSpace
	}
	for range 128 {
		var allocation fsapi.UUID
		if _, err := io.ReadFull(s.config.Random, allocation[:]); err != nil {
			return fsapi.ObjectID{}, err
		}
		allocation[6] = (allocation[6] & 15) | 64
		allocation[8] = (allocation[8] & 63) | 128
		id := fsapi.ObjectID{Home: s.config.Storage.Volume, Allocation: allocation}
		if s.allocations[id] {
			continue
		}
		// Reserve in memory before the first fallible write; any uncertain failure
		// blocks the service and preserves the root for subsequent admission checks.
		s.allocations[id] = true
		raw := append([]byte("HFSRSV01"), id.Home[:]...)
		raw = append(raw, id.Allocation[:]...)
		raw = append(raw, op[:]...)
		raw = append(raw, make([]byte, 16)...)
		sum := sha256.Sum256(raw)
		raw = append(raw, sum[:]...)
		name := "allocation-" + id.Allocation.String() + ".hfr"
		f, err := s.config.Reservations.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fsapi.ObjectID{}, s.block(err)
		}
		n, err := f.WriteAt(ctx, raw, 0)
		if err == nil && n != len(raw) {
			err = io.ErrShortWrite
		}
		if err == nil {
			err = f.Sync(ctx)
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = s.config.Reservations.SyncDir(ctx, ".")
		}
		if err != nil {
			return fsapi.ObjectID{}, s.block(err)
		}
		return id, nil
	}
	return fsapi.ObjectID{}, fsapi.NoSpace
}

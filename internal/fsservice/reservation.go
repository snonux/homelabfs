package fsservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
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
func (s *Service) scanReservations(ctx context.Context) error {
	f := s.config.Reservations
	dir, err := f.OpenDir(ctx, ".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	root, err := dir.Stat(ctx)
	if err != nil {
		return err
	}
	// A power cut in reserve can keep the new file and lose the unsynced
	// unlink before it: one more than reserve admits (task vb5).
	count, most := 0, s.config.Limits.Reservations
	if s.releasesReservations() {
		most++
	}
	for {
		page, err := dir.ReadDir(ctx, 64)
		if err != nil && err != io.EOF {
			return err
		}
		for _, e := range page {
			count++
			if count > most {
				return fsapi.NoSpace
			}
			if !strings.HasPrefix(e.Name, "allocation-") || !strings.HasSuffix(e.Name, ".hfr") || e.Info.Mode != 0o600 || e.Info.UID != s.config.Storage.OwnerUID || e.Info.Links != 1 || e.Info.Identity.Device != root.Identity.Device || e.Info.Size < 0 || e.Info.Size > reservationSize {
				return fsapi.Invalid
			}
			raw, eerr := readReservation(ctx, f, e.Name, e.Info.Size)
			if eerr != nil {
				return eerr
			}
			if !completeReservation(raw) {
				// Task f65 (d65 F3): a kill inside reserve leaves its file
				// unfinished. Only that exact shape is set aside; New
				// removes it after discover unless the journal cites it.
				id, torn := s.tornReservation(e.Name, raw)
				if !torn {
					return fsapi.Invalid
				}
				s.torn = append(s.torn, id)
				continue
			}
			var id fsapi.ObjectID
			var op fsapi.UUID
			copy(id.Home[:], raw[8:24])
			copy(id.Allocation[:], raw[24:40])
			copy(op[:], raw[40:56])
			if !bytes.Equal(raw[56:72], make([]byte, 16)) || id.Home != s.config.Storage.Volume || !id.Valid() || !op.Valid() || e.Name != reservationName(id) || s.allocations[id] || s.ids[op] {
				return fsapi.Stale
			}
			s.allocations[id] = true
			s.reservedID(op, id)
		}
		if err == io.EOF {
			break
		}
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
			s.issuedID(id)
			return id, nil
		}
	}
	return fsapi.UUID{}, fmt.Errorf("%w: UUID collision budget", fsapi.NoSpace)
}
func (s *Service) reserve(ctx context.Context, op fsapi.UUID) (fsapi.ObjectID, error) {
	// The files on disk count, not the creates of the volume's life (task
	// vb5): a start reads at most one more than this.
	if len(s.reserved) >= s.config.Limits.Reservations {
		return fsapi.ObjectID{}, fsapi.NoSpace
	}
	// Before the reservation's file: on a full disk that fails and blocks.
	if errors.Is(s.writer.Ready(ctx), segment.ErrNotReady) {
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
		// An applied identity may have neither a file nor a retained frame.
		used, err := s.applied.Store.Allocated(ctx, id)
		if err != nil {
			return fsapi.ObjectID{}, s.block(err)
		}
		if used {
			continue
		}
		// Reserve in memory before the first fallible write; any uncertain failure
		// blocks the service and preserves the root for subsequent admission checks.
		s.allocations[id] = true
		s.reservedID(op, id)
		raw := append([]byte(reservationMagic), id.Home[:]...)
		raw = append(raw, id.Allocation[:]...)
		raw = append(raw, op[:]...)
		raw = append(raw, make([]byte, 16)...)
		sum := sha256.Sum256(raw)
		raw = append(raw, sum[:]...)
		name := reservationName(id)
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
			err = s.syncReservations(ctx)
		}
		if err != nil {
			return fsapi.ObjectID{}, s.block(err)
		}
		return id, nil
	}
	return fsapi.ObjectID{}, fsapi.NoSpace
}

// A reservation file is reservationSize bytes: the magic, the home volume,
// the allocation, the operation, 16 zero bytes and the SHA-256 of the
// first 72 bytes.
const (
	reservationSize  = 104
	reservationMagic = "HFSRSV01"
)

// completeReservation reports whether raw has the size, magic and checksum
// of a finished reservation file.
func completeReservation(raw []byte) bool {
	if len(raw) != reservationSize {
		return false
	}
	hash := sha256.Sum256(raw[:72])
	return bytes.Equal(raw[:8], []byte(reservationMagic)) && bytes.Equal(raw[72:], hash[:])
}

func reservationName(id fsapi.ObjectID) string {
	return "allocation-" + id.Allocation.String() + ".hfr"
}

// readReservation reads the whole reservation file of the given size.
func readReservation(ctx context.Context, f storage.Filesystem, name string, size int64) ([]byte, error) {
	file, err := f.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, size)
	n, err := file.ReadAt(ctx, raw, 0)
	if err == io.EOF && n == len(raw) {
		err = nil
	}
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if n != len(raw) {
		return nil, io.ErrUnexpectedEOF
	}
	return raw, nil
}

// tornReservation reports whether raw, the bytes of reservation file name,
// is a write reserve never finished (task f65): the file is short, or its
// tail is zero, and every byte before that tail is what reserve writes for
// the allocation the name carries on this volume. The operation is not
// known here, so its bytes only need to be non-zero once the checksum
// after them is present. A file with any other byte (a wrong magic, volume
// or allocation, a wrong checksum byte) is not torn.
func (s *Service) tornReservation(name string, raw []byte) (fsapi.ObjectID, bool) {
	text, prefixed := strings.CutPrefix(name, "allocation-")
	text, suffixed := strings.CutSuffix(text, ".hfr")
	if !prefixed || !suffixed {
		return fsapi.ObjectID{}, false
	}
	allocation, err := fsapi.ParseUUID(text)
	id := fsapi.ObjectID{Home: s.config.Storage.Volume, Allocation: allocation}
	if err != nil || !id.Valid() || reservationName(id) != name || len(raw) > reservationSize {
		return fsapi.ObjectID{}, false
	}
	written := len(bytes.TrimRight(raw, "\x00"))
	want := make([]byte, reservationSize)
	copy(want, reservationMagic)
	copy(want[8:], id.Home[:])
	copy(want[24:], id.Allocation[:])
	if len(raw) > 40 {
		copy(want[40:56], raw[40:])
	}
	var op fsapi.UUID
	copy(op[:], want[40:56])
	if written > 72 && !op.Valid() {
		return fsapi.ObjectID{}, false
	}
	sum := sha256.Sum256(want[:72])
	copy(want[72:], sum[:])
	if written == reservationSize || !bytes.Equal(raw[:written], want[:written]) {
		return fsapi.ObjectID{}, false
	}
	return id, true
}

// removeTorn removes the unfinished reservation files scanReservations set
// aside (task f65). A create cites its allocation in the journal only
// after reserve returned, so a torn file the journal cites is not an
// abandoned write and refuses the start. Otherwise the file holds no
// allocation anything uses: it is unlinked and the directory synced before
// replay, with a failpoint before and after the unlink (crash harness).
func (s *Service) removeTorn(ctx context.Context) error {
	for _, id := range s.torn {
		if s.allocations[id] {
			return fmt.Errorf("%w: unfinished reservation %s is cited by the journal", fsapi.Invalid, reservationName(id))
		}
	}
	for _, id := range s.torn {
		if err := s.point(ctx, failpoint.ReservationBeforeRemove); err != nil {
			return err
		}
		if err := s.config.Reservations.Unlink(ctx, reservationName(id)); err != nil {
			return err
		}
		if err := s.point(ctx, failpoint.ReservationAfterRemove); err != nil {
			return err
		}
	}
	if len(s.torn) == 0 {
		return nil
	}
	s.torn = nil
	return s.config.Reservations.SyncDir(ctx, ".")
}

// point hits a crash harness point (nil-safe; production has none).
func (s *Service) point(ctx context.Context, name failpoint.Name) error {
	if fp := s.config.Storage.Failpoints; fp != nil {
		return fp.Hit(ctx, name)
	}
	return nil
}

package local

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Disk is the journal's private storage: file I/O and bounded discovery.
type Disk interface {
	vfs.FS
	vfs.Discovery
}

// Directory and file names. Every stored file is named by the lowercase
// hex SHA-256 of its exact bytes.
const (
	framesDir     = "frames"
	objectsDir    = "objects"
	evidenceDir   = "evidence"
	quarantineDir = "quarantine"
	witnessName   = "PROTECTED"
	witnessTemp   = "PROTECTED.tmp"
)

func hexName(sum [32]byte) string { return hex.EncodeToString(sum[:]) }

// writeFile creates or truncates name and writes b. It syncs nothing.
func writeFile(ctx context.Context, fsys vfs.FS, name string, b []byte) (err error) {
	f, err := fsys.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	n, err := f.WriteAt(ctx, b, 0)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	return err
}

// syncFile syncs the contents of name; its directory needs SyncDir.
func syncFile(ctx context.Context, fsys vfs.FS, name string) (err error) {
	f, err := fsys.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return f.Sync(ctx)
}

// readFile reads exactly size bytes of name.
func readFile(ctx context.Context, fsys vfs.FS, name string, size int64) (b []byte, err error) {
	f, err := fsys.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	b = make([]byte, size)
	n, err := f.ReadAt(ctx, b, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b[:n], nil
}

// listDir returns the regular files of dir sorted by name. A missing
// directory is empty; a partial scan is an error.
func listDir(ctx context.Context, d Disk, dir string) ([]string, error) {
	entries, err := scanDir(ctx, d, dir)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names, err
}

func scanDir(ctx context.Context, d Disk, dir string) (out []vfs.Entry, err error) {
	h, err := d.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, h.Close()) }()
	for {
		page, err := h.ReadDir(ctx, vfs.MaxReadDir)
		for _, e := range page {
			if e.Info.Mode.IsRegular() {
				out = append(out, e)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// stored is one file of a content-named directory. intact is false when the
// bytes do not hash to the name (a torn or lost write).
type stored struct {
	name   string
	bytes  []byte
	intact bool
}

// maxWitness bounds the witness file.
const maxWitness = 4096

// maxStored bounds one stored file: frames and objects are at most 4 MiB.
const maxStored = 8 << 20

func loadDir(ctx context.Context, d Disk, dir string) ([]stored, error) {
	entries, err := scanDir(ctx, d, dir)
	if err != nil {
		return nil, err
	}
	out := make([]stored, 0, len(entries))
	for _, e := range entries {
		s := stored{name: e.Name}
		if e.Info.Size > 0 && e.Info.Size <= maxStored {
			if s.bytes, err = readFile(ctx, d, dir+"/"+e.Name, e.Info.Size); err != nil {
				return nil, err
			}
			s.intact = hexName(sha256.Sum256(s.bytes)) == e.Name
		}
		out = append(out, s)
	}
	return out, nil
}

func mkdir(ctx context.Context, fsys vfs.FS, name string) error {
	if err := fsys.Mkdir(ctx, name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// witness is the protected frontier on independent control storage: the
// number of proofs on the E_PROTECT chain and its head. It carries no right
// of the launch that wrote it; Restart only uses it to refuse a shorter or
// different journal. It is a local simulation record, not a replicated or
// wire format.
//
//	magic "HFSELPW\0" || version:u16 (=1) || minor:u16 || generation:uuid ||
//	designated:uuid || count:u64 || ref_length:u32 || head:RecordRef ||
//	sha256 of everything before
type witness struct {
	Minor                  uint16
	Generation, Designated em.UUID
	Count                  uint64
	Head                   em.RecordRef // meaningful when Count > 0
}

const (
	witnessMagic   = "HFSELPW\x00"
	witnessVersion = 1
	witnessFixed   = 8 + 2 + 2 + 16 + 16 + 8 + 4
)

func (w witness) encode() ([]byte, error) {
	var head []byte
	if w.Count > 0 {
		var err error
		if head, err = w.Head.Encode(w.Minor); err != nil {
			return nil, err
		}
	}
	b := make([]byte, 0, witnessFixed+len(head)+sha256.Size)
	b = append(b, witnessMagic...)
	b = binary.BigEndian.AppendUint16(b, witnessVersion)
	b = binary.BigEndian.AppendUint16(b, w.Minor)
	b = append(b, w.Generation[:]...)
	b = append(b, w.Designated[:]...)
	b = binary.BigEndian.AppendUint64(b, w.Count)
	b = binary.BigEndian.AppendUint32(b, uint32(len(head)))
	b = append(b, head...)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...), nil
}

func decodeWitness(b []byte) (witness, error) {
	if len(b) < witnessFixed+sha256.Size || string(b[:8]) != witnessMagic ||
		binary.BigEndian.Uint16(b[8:]) != witnessVersion {
		return witness{}, fmt.Errorf("%w: malformed", ErrWitness)
	}
	body, sum := b[:len(b)-sha256.Size], b[len(b)-sha256.Size:]
	if got := sha256.Sum256(body); string(got[:]) != string(sum) {
		return witness{}, fmt.Errorf("%w: checksum", ErrWitness)
	}
	w := witness{Minor: binary.BigEndian.Uint16(b[10:]), Count: binary.BigEndian.Uint64(b[44:])}
	copy(w.Generation[:], b[12:28])
	copy(w.Designated[:], b[28:44])
	head := body[witnessFixed:]
	if uint64(binary.BigEndian.Uint32(b[52:])) != uint64(len(head)) || (w.Count == 0) != (len(head) == 0) {
		return witness{}, fmt.Errorf("%w: head length", ErrWitness)
	}
	if w.Count > 0 {
		var err error
		if w.Head, err = em.DecodeRecordRef(head, w.Minor); err != nil {
			return witness{}, fmt.Errorf("%w: %w", ErrWitness, err)
		}
	}
	return w, nil
}

// loadWitness reads the witness. missing reports an absent file.
func loadWitness(ctx context.Context, fsys vfs.FS) (w witness, missing bool, err error) {
	b, err := readFile(ctx, fsys, witnessName, maxWitness)
	if errors.Is(err, fs.ErrNotExist) {
		return witness{}, true, fmt.Errorf("%w: missing", ErrWitness)
	}
	if err != nil {
		return witness{}, false, fmt.Errorf("%w: %w", ErrWitness, err)
	}
	w, err = decodeWitness(b)
	return w, false, err
}

// publishWitness replaces the witness: temporary file, file sync, rename,
// directory sync. It is durable when it returns nil.
func publishWitness(ctx context.Context, fsys vfs.FS, w witness) error {
	b, err := w.encode()
	if err != nil {
		return err
	}
	if err := writeFile(ctx, fsys, witnessTemp, b); err != nil {
		return err
	}
	if err := syncFile(ctx, fsys, witnessTemp); err != nil {
		return err
	}
	if err := fsys.Rename(ctx, witnessTemp, witnessName); err != nil {
		return err
	}
	return fsys.SyncDir(ctx, ".")
}

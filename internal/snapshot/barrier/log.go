package barrier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Entry framing: u32 frame length, u32 CRC-32C of the frame, then the frame
// (u16 kind, the creator launch, the payload body).
const (
	entryHeader = 8
	frameHeader = 2 + 32
	maxFrame    = record.MaxFrame
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Entry is one durable record: its kind, payload body and the NormalRef that
// names it (the log's stream, its 1-based position, its creator and the
// SHA-256 of its frame).
type Entry struct {
	Ref  record.NormalRef
	Kind uint16
	Body []byte
}

// Log is an append-only file of framed entries. The daemon's record book
// (internal/snapshot/book) is one. As a Records it stands in for A's stream in
// tests and the simulator: refs name log positions in Stream.
// Append returns only after the entry and its file are synced. Open drops a
// torn tail (an incomplete or checksum-failing last entry) and refuses any
// damage that it can tell from one (damaged). After a failed write or sync, the next Append first removes
// the failed bytes durably, because a shorter entry over a longer one would
// leave a rest that Open takes for damage; while that fails, nothing is
// appended. A Log is not safe for concurrent use.
type Log struct {
	fs      vfs.FS
	name    string
	stream  record.OriginStream
	f       vfs.File
	size    int64
	dirty   bool // a failed append may have left bytes after size
	dropped int64
	entries []Entry
}

// OpenLog opens (creating it if absent) and replays the log. It syncs the
// file and its directory once after every replay: an entry whose sync failed,
// or whose writer died before it, may be read back complete from the page
// cache, and nothing may act on it before it is durable.
func OpenLog(ctx context.Context, fsys vfs.FS, name string, stream record.OriginStream) (*Log, error) {
	return openLog(ctx, fsys, name, stream, false)
}

// OpenLogKeepingTail leaves an incomplete final entry on disk so the book
// can record loss before repair. The valid prefix is synced as in OpenLog.
// Call FinishReplay before the first append.
func OpenLogKeepingTail(ctx context.Context, fsys vfs.FS, name string, stream record.OriginStream) (*Log, error) {
	return openLog(ctx, fsys, name, stream, true)
}

func openLog(ctx context.Context, fsys vfs.FS, name string, stream record.OriginStream, keepTail bool) (*Log, error) {
	f, err := fsys.Open(ctx, name, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		f, err = fsys.Open(ctx, name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	}
	if err != nil {
		return nil, fmt.Errorf("barrier log: open: %w", err)
	}
	l := &Log{fs: fsys, name: name, stream: stream, f: f}
	if err := l.replay(ctx, keepTail); err != nil {
		_ = f.Close()
		return nil, err
	}
	return l, nil
}

func readAll(ctx context.Context, f vfs.File) ([]byte, error) {
	var out []byte
	buf := make([]byte, 64<<10)
	for off := int64(0); ; {
		n, err := f.ReadAt(ctx, buf, off)
		out = append(out, buf[:n]...)
		off += int64(n)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (l *Log) replay(ctx context.Context, keepTail bool) error {
	data, err := readAll(ctx, l.f)
	if err != nil {
		return fmt.Errorf("barrier log: read: %w", err)
	}
	off := 0
	for off < len(data) {
		frame, n, ok := decodeEntry(data[off:])
		if !ok {
			if l.damaged(data[off:]) {
				return fmt.Errorf("barrier log: damaged entry %d", len(l.entries)+1)
			}
			break // torn tail
		}
		if err := l.add(frame); err != nil {
			return err
		}
		off += n
	}
	if off < len(data) && !keepTail {
		if err := l.f.Truncate(ctx, int64(off)); err != nil {
			return fmt.Errorf("barrier log: drop torn tail: %w", err)
		}
	}
	if err := errors.Join(l.f.Sync(ctx), l.fs.SyncDir(ctx, path.Dir(l.name))); err != nil {
		return fmt.Errorf("barrier log: sync the replayed log: %w", err)
	}
	l.size, l.dropped = int64(off), int64(len(data)-off)
	l.dirty = keepTail && l.dropped != 0
	return nil
}

// damaged tells whether b, from the first entry that does not decode to the
// end of the file, is damage and not the torn last append. A torn append is
// one entry, incomplete or with a bad checksum, and nothing follows it. So it
// is damage when
//   - b is longer than any entry, or than the entry its length names;
//   - all that follows the header is one frame with the right checksum: only
//     the length is wrong;
//   - a whole entry follows somewhere.
//
// A last entry whose frame or checksum is damaged looks like a torn one.
func (l *Log) damaged(b []byte) bool {
	if len(b) < entryHeader+frameHeader {
		return false
	}
	n := int(binary.BigEndian.Uint32(b))
	if len(b) > entryHeader+maxFrame || n >= frameHeader && n <= maxFrame && entryHeader+n < len(b) {
		return true
	}
	if crc32.Checksum(b[entryHeader:], castagnoli) == binary.BigEndian.Uint32(b[4:]) {
		return true
	}
	const creatorAt = entryHeader + 2 // every frame names the origin there
	for at := creatorAt + 1; ; at++ {
		next := bytes.Index(b[at:], l.stream.Origin[:])
		if next < 0 {
			return false
		}
		at += next
		if _, _, ok := decodeEntry(b[at-creatorAt:]); ok {
			return true
		}
	}
}

func decodeEntry(b []byte) ([]byte, int, bool) {
	if len(b) < entryHeader {
		return nil, 0, false
	}
	n := int(binary.BigEndian.Uint32(b))
	if n < frameHeader || n > maxFrame || len(b)-entryHeader < n {
		return nil, 0, false
	}
	frame := b[entryHeader : entryHeader+n]
	if crc32.Checksum(frame, castagnoli) != binary.BigEndian.Uint32(b[4:]) {
		return nil, 0, false
	}
	return frame, entryHeader + n, true
}

func (l *Log) add(frame []byte) error {
	var creator record.Launch
	copy(creator.Node[:], frame[2:18])
	copy(creator.Incarnation[:], frame[18:34])
	ref := record.NormalRef{Stream: l.stream, Sequence: uint64(len(l.entries) + 1), Creator: creator,
		Kind: binary.BigEndian.Uint16(frame), SHA256: sha256.Sum256(frame)}
	if creator.Node != l.stream.Origin {
		return fmt.Errorf("barrier log: entry %d creator is not the stream origin", ref.Sequence)
	}
	l.entries = append(l.entries, Entry{Ref: ref, Kind: ref.Kind, Body: append([]byte(nil), frame[frameHeader:]...)})
	return nil
}

func frameBytes(kind uint16, creator record.Launch, body []byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, kind)
	b = append(b, creator.Node[:]...)
	b = append(b, creator.Incarnation[:]...)
	return append(b, body...)
}

func encodeEntry(frame []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(frame)))
	b = binary.BigEndian.AppendUint32(b, crc32.Checksum(frame, castagnoli))
	return append(b, frame...)
}

// FinishReplay removes any tail past the valid prefix, including a failed
// append. A failed sync leaves the same work outstanding on retry.
func (l *Log) FinishReplay(ctx context.Context) error {
	if l.dirty {
		if err := l.f.Truncate(ctx, l.size); err != nil {
			return fmt.Errorf("barrier log: remove a failed append: %w", err)
		}
		if err := l.f.Sync(ctx); err != nil {
			return fmt.Errorf("barrier log: remove a failed append: sync: %w", err)
		}
		l.dirty = false
	}
	return nil
}

// Append writes and syncs one record and returns its ref.
func (l *Log) Append(ctx context.Context, creator record.Launch, kind uint16, body []byte) (record.NormalRef, error) {
	frame := frameBytes(kind, creator, body)
	if creator.Node != l.stream.Origin || len(frame) > maxFrame {
		return record.NormalRef{}, errors.New("barrier log: creator is not the stream origin, or frame too large")
	}
	if err := l.FinishReplay(ctx); err != nil {
		return record.NormalRef{}, err
	}
	entry := encodeEntry(frame)
	l.dirty = true // until the entry is synced
	if _, err := l.f.WriteAt(ctx, entry, l.size); err != nil {
		return record.NormalRef{}, fmt.Errorf("barrier log: write: %w", err)
	}
	if err := l.f.Sync(ctx); err != nil {
		return record.NormalRef{}, fmt.Errorf("barrier log: sync: %w", err)
	}
	l.dirty = false
	if err := l.add(frame); err != nil {
		return record.NormalRef{}, err
	}
	l.size += int64(len(entry))
	return l.entries[len(l.entries)-1].Ref, nil
}

// Entries returns the replayed and appended entries in order.
func (l *Log) Entries() []Entry { return l.entries }

// Dropped is the length of the tail excluded from replay, or 0.
func (l *Log) Dropped() int64 { return l.dropped }

// Stream is what the refs of the entries name.
func (l *Log) Stream() record.OriginStream { return l.stream }

// Close releases the file handle.
func (l *Log) Close() error { return l.f.Close() }

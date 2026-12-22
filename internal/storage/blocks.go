package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Block checksums (task g55, docs/design/Storage-core.md step S3, D2).
//
// A payload is a sequence of 4096-byte blocks. Each block has a SHA-256 in
// the index bucket sum, 64 per record (one record per 256 KiB "group"). The
// last block of a file is hashed padded with zeros to 4096 bytes. A block of
// zeros, a hole and a block at or beyond the size all have the checksum zero,
// so a checksum is a function of the content alone, whatever wrote it. An
// all-zero group has no record.
//
// The payload digest of a file (Payload.SHA256 in a store-3.0 image) is
// SHA-256 over a domain tag, the size and one digest per group (SHA-256 of
// the group record; zero for a group without a record). A write therefore
// hashes the blocks it writes and one 2 KiB record per group it touches, and
// never the rest of the file.
//
// At S3 the index is a derived cache: every start rebuilds it from the
// payload (openIndex, loadImage). Nothing trusts an index.db from before the
// start.
const (
	BlockSize   = 4096
	GroupBlocks = 64
	groupBytes  = BlockSize * GroupBlocks
	recordBytes = GroupBlocks * sha256.Size
	indexFile   = "index.db"
)

// payloadTag separates the payload digest from every other SHA-256.
const payloadTag = "HOMELABFS-PAYLOAD-3\x00"

// ErrIntegrity reports payload bytes that do not match their checksum. It
// wraps fsapi.IO.
var ErrIntegrity = fmt.Errorf("%w: payload block checksum mismatch", fsapi.IO)

type blockSum = [sha256.Size]byte
type groupRecord [GroupBlocks]blockSum

func groups(size int64) uint64 { return uint64((size + groupBytes - 1) / groupBytes) }

// blockHash is the checksum of one block's bytes as stored up to the file
// size (at most 4096). Zero content has the checksum zero.
func blockHash(b []byte) blockSum {
	if isZero(b) {
		return blockSum{}
	}
	var padded [BlockSize]byte
	copy(padded[:], b)
	workstats.HashedPayload(BlockSize)
	return sha256.Sum256(padded[:])
}

func isZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

func (r *groupRecord) zero() bool { return *r == groupRecord{} }

func (r *groupRecord) encode() []byte {
	out := make([]byte, 0, recordBytes)
	for _, s := range r {
		out = append(out, s[:]...)
	}
	return out
}

func decodeGroup(v []byte) (groupRecord, error) {
	var r groupRecord
	if len(v) != recordBytes {
		return r, fmt.Errorf("%w: sum record of %d bytes", index.ErrCorrupt, len(v))
	}
	for i := range r {
		copy(r[i][:], v[i*sha256.Size:])
	}
	if r.zero() {
		return r, fmt.Errorf("%w: stored all-zero sum record", index.ErrCorrupt)
	}
	return r, nil
}

// digest is the group's contribution to the payload digest.
func (r *groupRecord) digest() [32]byte {
	if r.zero() {
		return [32]byte{}
	}
	workstats.Hashed(recordBytes)
	return sha256.Sum256(r.encode())
}

func sumKey(id fsapi.ObjectID, group uint64) []byte {
	return binary.BigEndian.AppendUint64(append([]byte(nil), id.Allocation[:]...), group)
}

// payloadDigest combines the group digests of a file of size bytes.
func payloadDigest(size int64, digests [][32]byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(payloadTag))
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(size))
	_, _ = h.Write(n[:])
	for _, d := range digests {
		_, _ = h.Write(d[:])
	}
	workstats.Hashed(len(payloadTag) + 8 + 32*len(digests))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// PayloadDigest is the store-3.0 payload digest of complete file content:
// the value of Payload.SHA256 in an image. It equals the digest a store
// derives from its block checksums.
func PayloadDigest(data []byte) [32]byte {
	digests := make([][32]byte, groups(int64(len(data))))
	for g := range digests {
		var r groupRecord
		for b := range GroupBlocks {
			start := int64(g)*groupBytes + int64(b)*BlockSize
			if start >= int64(len(data)) {
				break
			}
			r[b] = blockHash(data[start:min(start+BlockSize, int64(len(data)))])
		}
		digests[g] = r.digest()
	}
	return payloadDigest(int64(len(data)), digests)
}

// guard is the sequence lock and the table of open groups (design 5.2). Only
// the worker changes them; its mutex is held for map operations only, never
// across I/O. A sequence is odd while the worker changes an object's payload
// and its checksums; a group is open from that odd step until the index holds
// its new checksums (at S3 the index is updated by each command).
type guard struct {
	mu       sync.Mutex
	seq      map[fsapi.ObjectID]uint64
	open     map[fsapi.ObjectID]map[uint64]bool
	openFrom map[fsapi.ObjectID]uint64 // a truncate or reclaim opens every group from here on
}

func newGuard() *guard {
	return &guard{seq: map[fsapi.ObjectID]uint64{}, open: map[fsapi.ObjectID]map[uint64]bool{}, openFrom: map[fsapi.ObjectID]uint64{}}
}

// begin opens the groups [first, last] (and every group from `from` on, when
// from >= 0) and makes the sequence odd.
func (g *guard) begin(id fsapi.ObjectID, first, last uint64, from int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open[id] == nil {
		g.open[id] = map[uint64]bool{}
	}
	for n := first; n <= last && last != ^uint64(0); n++ {
		g.open[id][n] = true
	}
	if from >= 0 {
		g.openFrom[id] = uint64(from)
	}
	g.seq[id]++
}

// end makes the sequence even and closes the object's groups.
func (g *guard) end(id fsapi.ObjectID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.open, id)
	delete(g.openFrom, id)
	g.seq[id]++
}

// look returns the object's sequence and whether the group is open.
func (g *guard) look(id fsapi.ObjectID, group uint64) (uint64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	from, cut := g.openFrom[id]
	s := g.seq[id]
	return s, s%2 == 1 || g.open[id][group] || cut && group >= from
}

// openIndex gives a starting store a fresh, empty index. At S3 the index is a
// derived cache, so an index.db left from before (missing, empty, damaged or
// stale) is never read: it is removed and the caller rebuilds the checksums
// from the payload. A data root on the host gets a bbolt index in
// data/index.db; any other root (vfs.Simulator) gets the in-memory model.
func (s *Store) openIndex(ctx context.Context) error {
	// The crash harness plants a stale index.db at this point; the
	// stale-index mutant (an error at StorageIndexKeep) keeps it. Both are
	// test-only failpoints, disabled in production.
	_ = s.point(ctx, failpoint.StorageIndexReset)
	keep := s.point(ctx, failpoint.StorageIndexKeep) != nil
	if _, err := s.data.Stat(ctx, indexFile); err == nil {
		// The mutant (keep) opens the stale index instead.
		if !keep {
			if err = s.data.Unlink(ctx, indexFile); err != nil {
				return fmt.Errorf("remove derived index: %w", err)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.digests = map[fsapi.ObjectID][][32]byte{}
	s.guard = newGuard()
	host, ok := s.data.(interface{ HostPath() string })
	if !ok || host.HostPath() == "" {
		s.useIndex(index.NewModelLayout(false, index.V2))
		return nil
	}
	ix, err := index.OpenBolt(filepath.Join(host.HostPath(), indexFile), index.BoltOptions{NoSync: !s.config.Reuse, Layout: index.V2})
	if err != nil {
		return err
	}
	_ = s.point(ctx, failpoint.StorageIndexCreated)
	s.useIndex(ix)
	if err = s.checkPrivate(ctx, indexFile, false); err != nil {
		_ = ix.Close()
		s.idx = nil
		return err
	}
	return nil
}

// useIndex makes ix the store's index, with an empty catalog over it.
func (s *Store) useIndex(ix index.Index) {
	s.idx = ix
	s.committed.Store(nil)
	s.cat = newLayered(ix, s.config.Volume, s.config.Root)
	s.cat.trigger = triggerFor(s.config.IntervalBytes)
}

// Close commits what the layer holds, with the checkpoint record's clean
// flag set (S4b: written, not trusted before S5), and releases the index.
// A store that is not serving only waits for a commit in flight. The store
// refuses every later call.
func (s *Store) Close() error {
	s.mu.Lock()
	serving := s.ready && s.idx != nil && s.cat.err == nil
	closeEnd := s.closeEnd
	s.mu.Unlock()
	var err error
	if serving {
		err = s.flushLayer(context.Background(), true)
		if closeEnd != 0 && err == nil {
			_ = s.point(context.Background(), failpoint.StorageCloseCommitted)
		}
	}
	s.waitCommitted()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready = false
	if s.idx == nil {
		return err
	}
	err = firstErr(err, s.idx.Close())
	s.idx = nil
	return err
}

// readGroups returns the sum records of groups [first, last] in one short
// read transaction. Absent groups are zero.
func (s *Store) readGroups(id fsapi.ObjectID, first, last uint64) (map[uint64]*groupRecord, error) {
	out := map[uint64]*groupRecord{}
	if s.idx == nil {
		return nil, fsapi.Unavailable
	}
	err := s.idx.View(func(r index.Reader) error {
		for g := first; g <= last; g++ {
			v, ok, err := r.Get(index.Sum, sumKey(id, g))
			if err != nil {
				return err
			}
			rec := &groupRecord{}
			if ok {
				if *rec, err = decodeGroup(v); err != nil {
					return err
				}
			}
			out[g] = rec
		}
		return nil
	})
	if err != nil {
		return nil, indexErr(err)
	}
	return out, nil
}

// hasSums reports whether the object has any sum record in the index.
func (s *Store) hasSums(id fsapi.ObjectID) (bool, error) {
	if s.idx == nil {
		return false, fsapi.Unavailable
	}
	found := false
	err := s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Sum, id.Allocation[:], nil, 1, func(_, _ []byte) error {
			found = true
			return nil
		})
	})
	if err != nil {
		return false, indexErr(err)
	}
	return found, nil
}

// indexErr maps an index refusal to the service's error space: a damaged
// record is an I/O error, never data.
func indexErr(err error) error {
	if errors.Is(err, index.ErrCorrupt) || errors.Is(err, index.ErrVersion) {
		return fmt.Errorf("%w: %v", fsapi.IO, err)
	}
	return err
}

// writeGroups stores changed records (deleting all-zero ones) and updates the
// digest cache of the object for a file of size bytes.
func (s *Store) writeGroups(id fsapi.ObjectID, size int64, changed map[uint64]*groupRecord, drop []uint64) error {
	var fresh []string
	var count uint64
	err := s.idx.Update(func(w index.Writer) error {
		for g, rec := range changed {
			var e error
			if rec.zero() {
				e = w.Delete(index.Sum, sumKey(id, g))
			} else {
				e = w.Put(index.Sum, sumKey(id, g), rec.encode())
			}
			if e != nil {
				return e
			}
		}
		for _, g := range drop {
			if e := w.Delete(index.Sum, sumKey(id, g)); e != nil {
				return e
			}
		}
		// S6b: the acceptance records go with the new sums (rule 4).
		var e error
		fresh, count, e = s.putAccepts(w, id)
		return e
	})
	if err != nil {
		s.rd.pending = nil
		return indexErr(err)
	}
	if len(s.rd.pending) > 0 {
		s.commitAccepts(id, fresh, count)
	}
	d := s.digests[id]
	n := groups(size)
	if uint64(len(d)) > n {
		d = d[:n]
	}
	for uint64(len(d)) < n {
		d = append(d, [32]byte{})
	}
	for g, rec := range changed {
		if g < n {
			d[g] = rec.digest()
		}
	}
	for _, g := range drop {
		if g < n {
			d[g] = [32]byte{} // a floored redo's Truncate up drops below its size
		}
	}
	s.digests[id] = d
	return nil
}

// readRange reads [off, off+n) of a payload of size bytes. Bytes beyond size
// read as zero. A file shorter than size is an I/O error.
func readRange(ctx context.Context, f interface {
	ReadAt(context.Context, []byte, int64) (int, error)
}, off, n, size int64) ([]byte, error) {
	buf := make([]byte, n)
	want := min(n, max(0, size-off))
	if want == 0 {
		return buf, nil
	}
	got, err := f.ReadAt(ctx, buf[:want], off)
	if int64(got) != want {
		if err == nil || errors.Is(err, io.EOF) {
			err = fmt.Errorf("%w: payload shorter than its size", ErrIntegrity)
		}
		return nil, err
	}
	return buf, nil
}

// recreateReclaimed creates an empty private payload file for an object
// whose payload is missing during the redo and makes it durable
// (applyPayload). It refuses with ErrIntegrity while the object has any
// sum record: a Reclaim drops every sum before it unlinks the payload, so
// sums without a payload are a lost file, never the trace of a Reclaim.
func (s *Store) recreateReclaimed(ctx context.Context, id fsapi.ObjectID) error {
	has, err := s.hasSums(id)
	if err != nil {
		return err
	}
	if has {
		return fmt.Errorf("%w: payload missing while its object has sums", ErrIntegrity)
	}
	if err = s.mayRecreate(id); err != nil {
		return err
	}
	dir := objectPath(id)
	f, err := s.data.Open(ctx, dir+"/payload", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = f.Sync(ctx)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err = s.data.SyncDir(ctx, dir); err != nil || !s.rd.need {
		return err
	}
	return s.redoPoint(ctx, failpoint.RecoverPayloadRecreated)
}

// verifyBlocks checks the blocks of buf, which starts at block first, against
// the records. size bounds the content of each block.
func verifyBlocks(buf []byte, first uint64, size int64, recs map[uint64]*groupRecord) error {
	for i := 0; i*BlockSize < len(buf); i++ {
		b := first + uint64(i)
		start := int64(b) * BlockSize
		end := min(start+BlockSize, size)
		var content []byte
		if end > start {
			content = buf[i*BlockSize : int64(i*BlockSize)+end-start]
		}
		rec := recs[b/GroupBlocks]
		if rec == nil || blockHash(content) != rec[b%GroupBlocks] {
			return fmt.Errorf("%w: block %d", ErrIntegrity, b)
		}
	}
	return nil
}

// applyPayload is the block-wise apply of design 5.2 W6 for S3: read and
// verify a partly covered block, merge, hash only the blocks written, pwrite,
// and store their records. A hole is taken as zeros without reading.
func (s *Store) applyPayload(ctx context.Context, op Operation) error {
	p := objectPath(op.Object) + "/payload"
	if err := s.checkPrivate(ctx, p, false); s.redo && errors.Is(err, fs.ErrNotExist) {
		// The redo of a reused store's suffix (S5 R7) writes to an object
		// whose payload a later Reclaim of the killed run already removed
		// (that Reclaim is in the suffix and is redone). Its sums went with
		// it, so the file comes back empty: every block reads as a hole, no
		// unverified byte is merged (S6, found by
		// TestTrimLostCommitAndStaleIndex as a non-root user). A missing
		// payload whose object still has sums is a loss, not that trace,
		// and is refused (review k55s6 round 1, BLOCKING 1).
		if err = s.recreateReclaimed(ctx, op.Object); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	f, err := s.data.Open(ctx, p, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	old, _ := s.object(op.Object)
	oldSize := old.Attr.Size
	// bound is the length the payload's blocks and sums are read with:
	// the catalog's size, or during the redo of a reused store's suffix
	// (S5 R7) the file's own length. The killed run may have applied the
	// same operations and later ones, so file and sums (written straight
	// to the index, K18) can be ahead of the catalog, but each block still
	// hashes, zero padded, to its sum. The redo keeps them in step and
	// ends in the journal's state (S6: a trimmed journal cannot fall back
	// to a rebuild when the redo refuses).
	bound := oldSize
	if s.redo {
		info, err := s.data.Stat(ctx, p)
		if err != nil {
			return err
		}
		bound = info.Size
	}
	if op.Kind == Truncate {
		if err = s.truncatePayload(ctx, f, op.Object, bound, oldSize, op.Size); err != nil {
			return err
		}
		s.noteCut(op.Object, min(op.Size, oldSize))
		return nil
	}
	if s.redo && s.rd.need && op.Offset > oldSize {
		// A write past the end grows the file as a Truncate up to its
		// offset does: a floored redo resets the grown range the same way,
		// so no stale sum of a later op stays in the gap (task db5).
		if err = s.truncatePayload(ctx, f, op.Object, bound, oldSize, op.Offset); err != nil {
			return err
		}
		s.noteCut(op.Object, oldSize)
		bound = op.Offset
	}
	end := op.Offset + int64(len(op.Data))
	size := max(oldSize, end, bound)
	first, last := uint64(op.Offset/BlockSize), uint64((end-1)/BlockSize)
	g0, g1 := first/GroupBlocks, last/GroupBlocks
	s.guard.begin(op.Object, g0, g1, -1)
	defer s.guard.end(op.Object)
	recs, err := s.readGroups(op.Object, g0, g1)
	if err != nil {
		return err
	}
	// Merge: the written range plus the old bytes of partly covered blocks.
	base := int64(first) * BlockSize
	buf := make([]byte, int64(last-first+1)*BlockSize)
	ends := []uint64{first, last}
	if first == last {
		ends = ends[:1]
	}
	for _, b := range ends {
		start := int64(b) * BlockSize
		covered := op.Offset <= start && end >= min(start+BlockSize, size)
		if covered || recs[b/GroupBlocks][b%GroupBlocks] == (blockSum{}) {
			continue // fully written, or a hole: zeros, nothing to read
		}
		old, e := readRange(ctx, f, start, BlockSize, bound)
		if e != nil {
			return e
		}
		if e = verifyBlocks(old, b, bound, recs); e != nil {
			// S6b merge rule: a floored redo may accept the block.
			stop := start + BlockSize
			clause, re := s.mergeAccept(op.Object, b, keptBytes(start, stop, op.Offset, end, oldSize), e)
			if re != nil {
				return re
			}
			for o := max(start, oldSize); o < stop; o++ {
				old[o-start] = 0 // the gap merges as zeros (rule 3)
			}
			if s.rd.pending == nil {
				s.rd.pending = map[uint64]byte{}
			}
			s.rd.pending[b] = clause
		}
		copy(buf[start-base:], old)
	}
	copy(buf[op.Offset-base:], op.Data)
	changed := map[uint64]*groupRecord{}
	for b := first; b <= last; b++ {
		start := int64(b) * BlockSize
		rec := recs[b/GroupBlocks]
		rec[b%GroupBlocks] = blockHash(buf[start-base : start-base+min(BlockSize, size-start)])
		changed[b/GroupBlocks] = rec
	}
	if len(s.rd.pending) > 0 {
		if err = s.redoPoint(ctx, failpoint.RecoverTornMerged); err != nil {
			s.rd.pending = nil
			return err
		}
		// An accepted block is written whole: its kept bytes as read,
		// its gap as zeros, so the file matches its new sum.
		for b := range s.rd.pending {
			start := int64(b) * BlockSize
			if _, err = f.WriteAt(ctx, buf[start-base:start-base+min(BlockSize, size-start)], start); err != nil {
				s.rd.pending = nil
				return err
			}
		}
	}
	n, err := f.WriteAt(ctx, op.Data, op.Offset)
	if err != nil {
		s.rd.pending = nil
		return err
	}
	if n != len(op.Data) {
		s.rd.pending = nil
		return io.ErrShortWrite
	}
	if s.hooks.afterWrite != nil {
		s.hooks.afterWrite(op.Object)
	}
	_ = s.point(ctx, failpoint.StoragePayloadWritten)
	if err = s.writeGroups(op.Object, size, changed, nil); err != nil {
		return err
	}
	_ = s.point(ctx, failpoint.StorageSumUpdated)
	return nil
}

// truncatePayload cuts or extends a payload of oldSize bytes (the file's
// length during the redo; si is the catalog's size). Extending
// changes no checksum (the new bytes are zeros). Cutting rehashes the cut
// block after verifying it and drops every record beyond: d / 64 deletes.
// The branch goes by the larger of the two: a run killed between the cut's
// f.Truncate and its sums (E3) leaves the file at size and the old sums,
// which only the cut branch verifies and merges (found by
// truncate-cut#1/live/reuse/trim; the extend branch kept the stale sum).
//
// A floored redo (S6b) always cuts, to min(size, si), and then extends
// (task db5): the bytes a Truncate up adds are zeros by the journal, but the
// killed run or an earlier pass may have left file bytes or sums of later
// ops there. Every sum above the cut goes, found in the index and not by a
// length, so cut_i = min(size, si) holds for the sums as well (noteCut) and
// no later op of this pass meets one of them. A redone Write past the end
// comes here first, with its offset as size.
func (s *Store) truncatePayload(ctx context.Context, f interface {
	ReadAt(context.Context, []byte, int64) (int, error)
	Truncate(context.Context, int64) error
	WriteAt(context.Context, []byte, int64) (int, error)
}, id fsapi.ObjectID, oldSize, si, size int64) error {
	fileLen := oldSize // the cut block is read up to here, zero padded
	oldSize = max(oldSize, si)
	floored, to := s.redo && s.rd.need, size
	if floored {
		size = min(size, si) // the cut; to is the size after it
	} else if size >= oldSize {
		if err := f.Truncate(ctx, size); err != nil {
			return err
		}
		_ = s.point(ctx, failpoint.StorageTruncateCut)
		return s.writeGroups(id, size, nil, nil)
	}
	cut := uint64(size / groupBytes)
	s.guard.begin(id, 0, ^uint64(0), int64(cut))
	defer s.guard.end(id)
	recs, err := s.readGroups(id, cut, cut)
	if err != nil {
		return err
	}
	rec := recs[cut]
	block := uint64(size / BlockSize)
	var merged []byte // the accepted cut block (S6b)
	if size%BlockSize != 0 && rec[block%GroupBlocks] != (blockSum{}) {
		old, e := readRange(ctx, f, int64(block)*BlockSize, BlockSize, fileLen)
		if e != nil {
			return e
		}
		if e = verifyBlocks(old, block, oldSize, recs); e != nil {
			// S6b merge rule: the kept bytes are [start, size).
			start := int64(block) * BlockSize
			clause, re := s.mergeAccept(id, block, keptBytes(start, start+BlockSize, size, start+BlockSize, si), e)
			if re != nil {
				return re
			}
			for o := max(start, si); o < start+BlockSize; o++ {
				old[o-start] = 0
			}
			if s.rd.pending == nil {
				s.rd.pending = map[uint64]byte{}
			}
			s.rd.pending[block] = clause
			merged = old[:size%BlockSize]
		}
		rec[block%GroupBlocks] = blockHash(old[:size%BlockSize])
		block++
	} else if size%BlockSize != 0 {
		block++
	}
	for b := block; b < (cut+1)*GroupBlocks; b++ {
		rec[b%GroupBlocks] = blockSum{}
	}
	var drop []uint64
	if floored {
		if drop, err = s.groupsFrom(id, cut+1); err != nil {
			s.rd.pending = nil
			return err
		}
	} else {
		for g := cut + 1; g < groups(oldSize); g++ {
			drop = append(drop, g)
		}
	}
	if len(s.rd.pending) > 0 {
		if err = s.redoPoint(ctx, failpoint.RecoverTornMerged); err != nil {
			s.rd.pending = nil
			return err
		}
	}
	if err = f.Truncate(ctx, size); err != nil {
		s.rd.pending = nil
		return err
	}
	for b := range s.rd.pending {
		// The accepted cut block, written whole (its gap as zeros).
		if _, err = f.WriteAt(ctx, merged, int64(b)*BlockSize); err != nil {
			s.rd.pending = nil
			return err
		}
	}
	if to > size {
		if err = f.Truncate(ctx, to); err != nil {
			s.rd.pending = nil
			return err
		}
	}
	_ = s.point(ctx, failpoint.StorageTruncateCut)
	return s.writeGroups(id, to, map[uint64]*groupRecord{cut: rec}, drop)
}

// groupsFrom lists the groups of the object from first on that have a sum
// record in the index. The scan starts there, so it costs what it returns.
func (s *Store) groupsFrom(id fsapi.ObjectID, first uint64) ([]uint64, error) {
	if s.idx == nil {
		return nil, fsapi.Unavailable
	}
	var out []uint64
	err := s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Sum, id.Allocation[:], sumKey(id, first), maxInt, func(k, _ []byte) error {
			if len(k) != len(id.Allocation)+8 {
				return fmt.Errorf("%w: sum key of %d bytes", index.ErrCorrupt, len(k))
			}
			out = append(out, binary.BigEndian.Uint64(k[len(id.Allocation):]))
			return nil
		})
	})
	if err != nil {
		return nil, indexErr(err)
	}
	return out, nil
}

// dropSums removes every record of a reclaimed payload.
func (s *Store) dropSums(id fsapi.ObjectID, size int64) error {
	s.guard.begin(id, 0, ^uint64(0), 0)
	defer s.guard.end(id)
	var drop []uint64
	for g := range groups(size) {
		drop = append(drop, g)
	}
	if err := s.writeGroups(id, 0, nil, drop); err != nil {
		return err
	}
	delete(s.digests, id)
	return nil
}

// readVerified reads p at offset (already bounded by the size) and verifies
// every block it touches. A mismatch returns ErrIntegrity and no bytes.
func (s *Store) readVerified(ctx context.Context, f interface {
	ReadAt(context.Context, []byte, int64) (int, error)
}, id fsapi.ObjectID, p []byte, offset, size int64) error {
	first, last := uint64(offset/BlockSize), uint64((offset+int64(len(p))-1)/BlockSize)
	recs, err := s.readGroups(id, first/GroupBlocks, last/GroupBlocks)
	if err != nil {
		return err
	}
	base := int64(first) * BlockSize
	buf, err := readRange(ctx, f, base, int64(last-first+1)*BlockSize, size)
	if err != nil {
		return err
	}
	if err = verifyBlocks(buf, first, size, recs); err != nil {
		return err
	}
	copy(p, buf[offset-base:])
	return nil
}

// objectDigest is the payload digest from the cache: no payload is read.
func (s *Store) objectDigest(o Object) Payload {
	d := s.digests[o.Attr.Object]
	n := groups(o.Attr.Size)
	for uint64(len(d)) < n {
		d = append(d, [32]byte{})
	}
	return Payload{o.Attr.Object, o.Attr.Size, payloadDigest(o.Attr.Size, d[:n])}
}

// scanPayload reads a whole payload, hashes every block and returns its
// payload digest. With store, it also writes the records into the index and
// the cache: the rebuild at start. Without, it only compares.
func (s *Store) scanPayload(ctx context.Context, o Object, store bool) (Payload, error) {
	p := objectPath(o.Attr.Object) + "/payload"
	if err := s.checkPrivate(ctx, p, false); err != nil {
		return Payload{}, err
	}
	info, err := s.data.Stat(ctx, p)
	if err != nil {
		return Payload{}, err
	}
	if info.Size != o.Attr.Size {
		return Payload{}, fmt.Errorf("%w: baseline payload size", fsapi.Unavailable)
	}
	f, err := s.data.Open(ctx, p, os.O_RDONLY, 0)
	if err != nil {
		return Payload{}, err
	}
	defer func() { _ = f.Close() }()
	n := groups(info.Size)
	digests := make([][32]byte, n)
	batch := map[uint64]*groupRecord{}
	flush := func() error {
		if !store || len(batch) == 0 {
			return nil
		}
		e := s.idx.Update(func(w index.Writer) error {
			for g, rec := range batch {
				if e := w.Put(index.Sum, sumKey(o.Attr.Object, g), rec.encode()); e != nil {
					return e
				}
			}
			return nil
		})
		batch = map[uint64]*groupRecord{}
		return indexErr(e)
	}
	for g := range n {
		buf, e := readRange(ctx, f, int64(g)*groupBytes, groupBytes, info.Size)
		if e != nil {
			return Payload{}, e
		}
		rec := &groupRecord{}
		for b := range GroupBlocks {
			start := int64(g)*groupBytes + int64(b)*BlockSize
			if start >= info.Size {
				break
			}
			rec[b] = blockHash(buf[b*BlockSize : int64(b*BlockSize)+min(BlockSize, info.Size-start)])
		}
		digests[g] = rec.digest()
		if !rec.zero() {
			batch[g] = rec
		}
		if len(batch) >= 64 {
			if e = flush(); e != nil {
				return Payload{}, e
			}
		}
	}
	if err = flush(); err != nil {
		return Payload{}, err
	}
	if store {
		s.digests[o.Attr.Object] = digests
	}
	return Payload{o.Attr.Object, info.Size, payloadDigest(info.Size, digests)}, nil
}

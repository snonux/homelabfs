package handoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Backend is the old sequencer's private control root.
type Backend interface {
	vfs.FS
	Stat(context.Context, string) (vfs.Info, error)
	OpenDir(context.Context, string) (vfs.Dir, error)
}

// ErrLogFull reports a log at its record cap: NEEDS_OPERATOR(step-log-full).
var ErrLogFull = errors.New("handoff: attempt log full")

// recordCap is MaxRecords; tests may lower it.
var recordCap = MaxRecords

const (
	evidenceDir      = "evidence"
	maxEvidenceBytes = 64 << 20
)

// Store keeps the placement attempt logs of one cluster:
//
//	placement-v1/<cluster>/attempts/<attempt>/r<ordinal20>.hfsnpla
//	placement-v1/<cluster>/attempts/<attempt>/evidence/<hex>.bin
//
// Calls are serialized.
type Store struct {
	mu      sync.Mutex
	backend Backend
	cluster UUID
}

// NewStore binds a store to a control root and cluster. It creates nothing.
func NewStore(b Backend, cluster UUID) (*Store, error) {
	if b == nil || !cluster.Valid() {
		return nil, errors.New("handoff: store needs a backend and cluster")
	}
	return &Store{backend: b, cluster: cluster}, nil
}

func (s *Store) attemptDir(a UUID) string {
	return "placement-v1/" + s.cluster.String() + "/attempts/" + a.String()
}

// Log is one attempt's record, owned by one controller launch.
type Log struct {
	store   *Store
	attempt UUID
	closure UUID
	launch  Launch
	dir     string
	records []Record
	last    Hash
	seq     sequence
	err     error
}

// Attempt returns the attempt identity.
func (l *Log) Attempt() UUID { return l.attempt }

// Header returns the ATTEMPT record's header.
func (l *Log) Header() Header { return *l.records[0].Header }

// Records returns a copy of the records in ordinal order.
func (l *Log) Records() []Record { return slices.Clone(l.records) }

// Create writes ordinal 1 (ATTEMPT) of a new attempt of one closure. An
// existing attempt directory is refused: one attempt identity is created
// once. Every record of the log carries the attempt and its closure.
func (s *Store) Create(ctx context.Context, attempt, closure UUID, ctrl Launch, h Header) (*Log, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !attempt.Valid() || !closure.Valid() {
		return nil, errors.New("handoff: invalid attempt or closure")
	}
	dir := s.attemptDir(attempt)
	if _, err := s.backend.Stat(ctx, dir); err == nil {
		return nil, fmt.Errorf("handoff: attempt %s exists", attempt)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := s.ensureDir(ctx, dir); err != nil {
		return nil, err
	}
	l := &Log{store: s, attempt: attempt, closure: closure, launch: ctrl, dir: dir, seq: newSequence()}
	hc := h
	if err := l.append(ctx, Record{Type: TypeAttempt, Header: &hc}, true); err != nil {
		return nil, err
	}
	return l, nil
}

// Load verifies an attempt's log in full and binds it to a new controller
// launch. A damaged log, or a record naming another cluster, closure or
// attempt, fails closed with ErrCorrupt; nothing is repaired.
func (s *Store) Load(ctx context.Context, attempt, closure UUID, ctrl Launch) (*Log, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.attemptDir(attempt)
	recs, last, err := s.readLog(ctx, dir, closure, attempt)
	if err != nil {
		return nil, err
	}
	l := &Log{store: s, attempt: attempt, closure: closure, launch: ctrl, dir: dir, records: recs, last: last, seq: newSequence()}
	for _, r := range recs {
		if err := l.seq.apply(r); err != nil {
			return nil, err
		}
	}
	// A failed append can leave a verified record under its final name.
	// Finish the name sync before a controller can rely on the record.
	if err := s.backend.SyncDir(ctx, dir); err != nil {
		return nil, err
	}
	return l, nil
}

// commit appends under the store lock with the sequence rules.
func (l *Log) commit(ctx context.Context, r Record) error {
	l.store.mu.Lock()
	defer l.store.mu.Unlock()
	return l.append(ctx, r, true)
}

// append completes, validates, writes and syncs the next record. A failure is
// sticky: the log refuses further appends and the files are preserved.
func (l *Log) append(ctx context.Context, r Record, check bool) error {
	if l.err != nil {
		return l.err
	}
	if len(l.records) >= recordCap {
		return ErrLogFull
	}
	r.Cluster, r.Closure, r.Attempt, r.Controller = l.store.cluster, l.closure, l.attempt, l.launch
	r.Ordinal, r.Previous = uint64(len(l.records))+1, nil
	if r.Ordinal > 1 {
		prev := l.last
		r.Previous = &prev
	}
	if check {
		next := l.seq.clone()
		if err := next.apply(r); err != nil {
			return err
		}
	}
	raw, err := Encode(r)
	if err != nil {
		return err
	}
	if err := l.store.write(ctx, l.dir, recordName(r.Ordinal), raw); err != nil {
		l.err = fmt.Errorf("handoff: append failed, log preserved: %w", err)
		return l.err
	}
	_ = l.seq.apply(r) // unchecked appends exist only in tests
	l.records = append(l.records, r)
	l.last = sha256.Sum256(raw)
	return nil
}

// putEvidence writes one evidence body as evidence/<hex>.bin and syncs it
// and its directory before any record names it. An existing file that is
// unreadable, oversized or holds other bytes is unlinked and rewritten: no
// record names it yet (a COMPLETE is appended only after this returns), so
// it can only be a crash's unsynced or torn leftover. Load never reads it;
// Evidence re-hashes what it returns.
func (l *Log) putEvidence(ctx context.Context, body []byte) (Hash, error) {
	l.store.mu.Lock()
	defer l.store.mu.Unlock()
	h := Hash(sha256.Sum256(body))
	if len(body) > maxEvidenceBytes {
		return h, fmt.Errorf("handoff: evidence body of %d bytes", len(body))
	}
	dir := l.dir + "/" + evidenceDir
	if err := l.store.ensureDir(ctx, dir); err != nil {
		return h, err
	}
	name := hex.EncodeToString(h[:]) + ".bin"
	if old, err := l.store.readFile(ctx, dir+"/"+name, maxEvidenceBytes); err == nil && bytes.Equal(old, body) {
		// The bytes precede the rename. Its directory sync may still be due.
		return h, l.store.backend.SyncDir(ctx, dir)
	} else if err == nil || !errors.Is(err, fs.ErrNotExist) {
		if err := l.store.backend.Unlink(ctx, dir+"/"+name); err != nil {
			return h, err
		}
	}
	return h, l.store.write(ctx, dir, name, body)
}

// Evidence returns the exact body of an evidence hash of an attempt, or an
// error when it is missing or does not hash to h.
func (s *Store) Evidence(ctx context.Context, attempt UUID, h Hash) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.readFile(ctx, s.attemptDir(attempt)+"/"+evidenceDir+"/"+hex.EncodeToString(h[:])+".bin", maxEvidenceBytes)
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(b) != h {
		return nil, fmt.Errorf("%w: evidence %x", ErrCorrupt, h[:4])
	}
	return b, nil
}

func recordName(ordinal uint64) string { return fmt.Sprintf("r%020d.hfsnpla", ordinal) }

func parseName(name string) (uint64, bool) {
	digits, ok := strings.CutPrefix(name, "r")
	digits, ok2 := strings.CutSuffix(digits, ".hfsnpla")
	if !ok || !ok2 || len(digits) != 20 {
		return 0, false
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	return n, err == nil && n > 0
}

// ensureDir creates each missing component of a private 0700 path below the
// control root and syncs its parent; an existing component must be a 0700
// directory.
func (s *Store) ensureDir(ctx context.Context, dir string) error {
	parts := strings.Split(dir, "/")
	for i := range parts {
		p, parent := strings.Join(parts[:i+1], "/"), "."
		if i > 0 {
			parent = strings.Join(parts[:i], "/")
		}
		info, err := s.backend.Stat(ctx, p)
		if errors.Is(err, fs.ErrNotExist) {
			if err := s.backend.Mkdir(ctx, p, 0o700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.Mode.IsDir() || info.Mode.Perm() != 0o700 {
			return fmt.Errorf("%w: %s is not a private directory", ErrCorrupt, p)
		}
		// Directory existence alone does not establish a successful sync.
		if err := s.backend.SyncDir(ctx, parent); err != nil {
			return err
		}
	}
	return nil
}

// recordTemp is where write spools; a power cut can leave one in an attempt or in
// its evidence directory. The next write replaces it.
const recordTemp = "record.tmp"

// write makes data durable as the new file dir/name, which never shows unfinished.
// An existing one is refused. That is a check before the rename, so one process at
// a time may write an attempt; within the process the store's lock covers both.
func (s *Store) write(ctx context.Context, dir, name string, data []byte) error {
	target := dir + "/" + name
	if _, err := s.backend.Stat(ctx, target); err == nil {
		return fmt.Errorf("handoff: %s: %w", target, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return vfs.PublishFile(ctx, s.backend, dir+"/"+recordTemp, target, data, nil)
}

// readLog verifies one attempt directory: names exactly r1..rN (plus the
// evidence directory), private single-link files, every record decodes,
// names this cluster, closure and attempt, and the hash chain holds. The
// sequence rules are checked by Load.
func (s *Store) readLog(ctx context.Context, dir string, closure, attempt UUID) ([]Record, Hash, error) {
	n, err := s.scan(ctx, dir)
	if err != nil {
		return nil, Hash{}, err
	}
	if n == 0 {
		return nil, Hash{}, fmt.Errorf("%w: %s/%s is missing: the attempt never started, nothing was done for it; start a new attempt and keep this directory", ErrCorrupt, dir, recordName(1))
	}
	out := make([]Record, 0, n)
	var prev []byte
	for i := uint64(1); i <= n; i++ {
		raw, err := s.readFile(ctx, dir+"/"+recordName(i), MaxRecordBytes)
		if err != nil {
			return nil, Hash{}, err
		}
		r, err := Decode(raw)
		if err != nil {
			return nil, Hash{}, recordError(dir+"/"+recordName(i), raw, i, n, err)
		}
		if r.Cluster != s.cluster || r.Closure != closure || r.Attempt != attempt || r.Ordinal != i ||
			prev != nil && *r.Previous != sha256.Sum256(prev) {
			return nil, Hash{}, fmt.Errorf("%w: identity, ordinal or chain at %d", ErrCorrupt, i)
		}
		out, prev = append(out, r), raw
	}
	return out, sha256.Sum256(prev), nil
}

// recordError names a record that does not decode (cause) and says what to do.
// Versions before task 7d5 wrote a record under its own name, so a power cut left
// the last one empty or a beginning. append had not confirmed it, so nothing was
// done because of it, and the log without it is what a cut just before it leaves.
// Nothing here removes it: a record that is not the last, or damaged in another
// way, may have been confirmed.
func recordError(name string, raw []byte, ordinal, last uint64, cause error) error {
	switch {
	case ordinal != last || !unfinished(raw):
		return fmt.Errorf("%s is damaged, restore the attempt from a snapshot: %w", name, cause)
	case ordinal == 1:
		return fmt.Errorf("%s is unfinished: the attempt never started, nothing was done for it; start a new attempt and keep this directory: %w", name, cause)
	}
	return fmt.Errorf("%s is unfinished: a power cut stopped it before it was confirmed; move that file out of the directory and keep it, then the attempt continues before that step: %w", name, cause)
}

// unfinished tells whether raw is empty or only the beginning of a record. The
// header names the length twice, in total and of the body: only if both agree on
// more bytes than raw has is it a beginning. A whole record with one damaged
// length may have been confirmed (review N2).
func unfinished(raw []byte) bool {
	if k := min(len(raw), len(magic)); !bytes.Equal(raw[:k], magic[:k]) {
		return false
	}
	if len(raw) < headerBytes {
		return true
	}
	total, body := int64(binary.BigEndian.Uint32(raw[16:])), int64(binary.BigEndian.Uint32(raw[20:]))
	return total > int64(len(raw)) && total <= MaxRecordBytes && body == total-headerBytes-4
}

// scan counts record files and checks names, metadata and contiguity.
func (s *Store) scan(ctx context.Context, dir string) (n uint64, retErr error) {
	d, err := s.backend.OpenDir(ctx, dir)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	var high uint64
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if e.Name == evidenceDir && e.Info.Mode.IsDir() || e.Name == recordTemp && e.Info.Mode.IsRegular() {
				continue
			}
			ord, ok := parseName(e.Name)
			if !ok || e.Info.Mode != 0o600 || e.Info.Links != 1 || e.Info.Size > MaxRecordBytes {
				return 0, fmt.Errorf("%w: file %q", ErrCorrupt, e.Name)
			}
			n++
			high = max(high, ord)
			if n > uint64(recordCap) {
				return 0, fmt.Errorf("%w: more than %d records", ErrCorrupt, recordCap)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if high != n {
		return 0, fmt.Errorf("%w: hole in %s", ErrCorrupt, dir)
	}
	return n, nil
}

func (s *Store) readFile(ctx context.Context, name string, limit int64) (_ []byte, retErr error) {
	f, err := s.backend.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, errors.New("handoff: backend lacks descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Mode != 0o600 || info.Links != 1 || info.Size > limit {
		return nil, fmt.Errorf("%w: %s metadata", ErrCorrupt, name)
	}
	b := make([]byte, info.Size)
	if k, err := f.ReadAt(ctx, b, 0); k != len(b) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return b, nil
}

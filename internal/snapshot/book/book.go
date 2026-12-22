// Package book keeps the snapshot barrier's records (kinds 24 to 26) of one
// volume's closures on a node (docs/spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md,
// "Records in A's stream"). The sequencer A writes each record into its own
// origin stream. A Book is the node's durable copy of every such record it
// wrote, was sent as the owner partner B, or fetched from B, plus the
// permits B gave: a RELEASED or kind 26 payload it recorded before A wrote the
// record.
//
// A Book grants nothing and never leaves out what it lost: it knows how many
// items it was told to hold, and a node whose books together hold fewer does
// not open a barrier service.
package book

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// itemCount is an entry without an item: it only raises the expected count.
const itemCount = 0

// ErrMissing reports that the pair holds fewer records than one of them was
// told exist. No service opens: a missing set could lose its pins.
var ErrMissing = errors.New("snapshot book: records of earlier sets are missing on A and B")

// item is one record frame or permit (record.SnapshotItem*).
type item struct {
	kind uint8
	body []byte
}

func (i item) key() [32]byte { return sha256.Sum256(append([]byte{i.kind}, i.body...)) }

type position struct {
	stream   record.OriginStream
	sequence uint64
}

// Book is safe for concurrent use. Its lock orders B's permits against the
// reads of a service that opens on the same node after an install.
type Book struct {
	self    record.Launch
	cluster record.UUID
	volume  record.UUID

	mu      sync.Mutex
	log     *barrier.Log
	items   []item
	at      map[position]record.NormalRef
	ended   map[record.UUID]bool
	permits map[record.UUID][]byte
	// terminals are the known terminal records and their phase; releases every
	// known kind 26 payload of a set, written or only permitted; releasePermits
	// the permitted ones among them.
	terminals      map[record.NormalRef]record.SnapshotPhase
	releases       map[record.UUID][]record.BackupRelease
	releasePermits map[record.UUID][][]byte
	want           uint64
	unsaved        []item // in this node's stream, not in the file yet
}

// Open opens (creating it if absent) the book of volume in the file name.
func Open(ctx context.Context, fsys vfs.FS, name string, self record.Launch, cluster, volume record.UUID) (*Book, error) {
	// The entries' own positions mean nothing; the stream only names the file.
	stream := record.OriginStream{Cluster: cluster, Volume: volume, Generation: volume, Configuration: volume, Epoch: 1, Origin: self.Node, Journal: volume}
	log, err := barrier.OpenLog(ctx, fsys, name, stream)
	if err != nil {
		return nil, err
	}
	b := &Book{self: self, cluster: cluster, volume: volume, log: log, at: map[position]record.NormalRef{}, ended: map[record.UUID]bool{}, permits: map[record.UUID][]byte{},
		terminals: map[record.NormalRef]record.SnapshotPhase{}, releases: map[record.UUID][]record.BackupRelease{}, releasePermits: map[record.UUID][][]byte{}}
	for _, e := range log.Entries() {
		if err := b.replay(e); err != nil {
			return nil, errors.Join(fmt.Errorf("snapshot book: entry %d: %w", e.Ref.Sequence, err), log.Close())
		}
	}
	return b, nil
}

func (b *Book) replay(e barrier.Entry) error {
	if len(e.Body) < 8 || e.Kind > uint16(record.SnapshotItemReleasePermit) {
		return errors.New("unknown entry")
	}
	i := item{uint8(e.Kind), e.Body[8:]}
	apply, err := b.check(i)
	if err != nil {
		return err
	}
	b.want = max(b.want, binary.BigEndian.Uint64(e.Body))
	if apply != nil {
		apply()
	}
	return nil
}

// Close closes the file.
func (b *Book) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.log.Close()
}

// Scan adds every record this node wrote as a sequencer in an earlier
// lifetime. The book normally has them; the stream decides, because a crash
// can fall between the stream and the book. It skips the journal this
// lifetime writes.
func (b *Book) Scan(ctx context.Context, backend segment.Backend, skip record.UUID) error {
	streams, err := segment.OriginStreams(ctx, backend, b.cluster, b.volume, b.self.Node)
	if err != nil {
		return err
	}
	for _, s := range streams {
		if s.Journal == skip {
			continue
		}
		err := segment.ScanOriginSource(ctx, backend, s, segment.OriginLimits{}, func(ref record.NormalRef, frame []byte) error {
			if ref.Kind < record.NormalSnapshotBarrierKind || ref.Kind > record.NormalBackupReleaseKind {
				return nil
			}
			return b.put(ctx, item{record.SnapshotItemRecord, bytes.Clone(frame)}, 0)
		})
		if err != nil {
			return fmt.Errorf("snapshot book: scan journal %s: %w", s.Journal, err)
		}
	}
	return nil
}

// put makes i durable and remembers that want items exist. It does nothing
// for a known item and refuses one that contradicts a known item.
func (b *Book) put(ctx context.Context, i item, want uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.putLocked(ctx, i, want)
}

func (b *Book) putLocked(ctx context.Context, i item, want uint64) error {
	apply, err := b.check(i)
	if err != nil {
		return err
	}
	if apply == nil {
		if want <= b.want {
			return nil
		}
		i = item{kind: itemCount}
	}
	body := append(binary.BigEndian.AppendUint64(nil, want), i.body...)
	if _, err := b.log.Append(ctx, b.self, uint16(i.kind), body); err != nil {
		return err
	}
	b.want = max(b.want, want)
	if apply != nil {
		apply()
	}
	return nil
}

// check decodes i and returns what adds it, or nil for a known item.
func (b *Book) check(i item) (apply func(), err error) {
	switch i.kind {
	case itemCount:
		if len(i.body) != 0 {
			return nil, errors.New("count entry with a body")
		}
		return nil, nil
	case record.SnapshotItemPermit:
		r, err := decodePermit(i.body)
		if err != nil {
			return nil, err
		}
		if old, ok := b.permits[r.Set]; ok {
			if !bytes.Equal(old, i.body) {
				return nil, fmt.Errorf("another permit for set %s", r.Set)
			}
			return nil, nil
		}
		return func() { b.items, b.permits[r.Set] = append(b.items, i), i.body }, nil
	case record.SnapshotItemReleasePermit:
		// Two permits of one set that differ are kept: only a record tells
		// which of them took effect (barrier.Machine).
		r, err := decodeRelease(i.body)
		if err != nil {
			return nil, err
		}
		if b.releasePermitted(r.Set, i.body) {
			return nil, nil
		}
		return func() {
			b.items, b.releasePermits[r.Set] = append(b.items, i), append(b.releasePermits[r.Set], i.body)
			b.releases[r.Set] = append(b.releases[r.Set], r)
		}, nil
	}
	r, err := record.DecodeNormal(i.body)
	if err != nil {
		return nil, err
	}
	ref, err := record.NormalReference(i.body)
	if err != nil {
		return nil, err
	}
	if ref.Kind < record.NormalSnapshotBarrierKind || ref.Kind > record.NormalBackupReleaseKind || r.Stream.Cluster != b.cluster || r.Stream.Volume != b.volume {
		return nil, errors.New("not a snapshot record of this volume")
	}
	at := position{ref.Stream, ref.Sequence}
	if old, ok := b.at[at]; ok {
		if old != ref {
			return nil, fmt.Errorf("another record at position %d", ref.Sequence)
		}
		return nil, nil
	}
	return func() {
		b.items, b.at[at] = append(b.items, i), ref
		switch p := r.Payload.(type) {
		case record.SnapshotBarrier:
			if p.Phase.Terminal() {
				b.ended[p.Set], b.terminals[ref] = true, p.Phase
			}
		case record.BackupRelease:
			b.releases[p.Set] = append(b.releases[p.Set], p)
		}
	}, nil
}

func decodePermit(body []byte) (record.SnapshotBarrier, error) {
	v, err := record.DecodeSnapshotPayload(record.NormalSnapshotBarrierKind, body)
	if err != nil {
		return record.SnapshotBarrier{}, err
	}
	b, _ := v.(record.SnapshotBarrier) // the kind fixes the type
	if b.Phase != record.SnapshotReleased {
		return b, errors.New("a permit names no RELEASED record")
	}
	return b, nil
}

func decodeRelease(body []byte) (record.BackupRelease, error) {
	v, err := record.DecodeSnapshotPayload(record.NormalBackupReleaseKind, body)
	if err != nil {
		return record.BackupRelease{}, err
	}
	r, _ := v.(record.BackupRelease) // the kind fixes the type
	return r, nil
}

func (b *Book) releasePermitted(set record.UUID, body []byte) bool {
	return slices.ContainsFunc(b.releasePermits[set], func(old []byte) bool { return bytes.Equal(old, body) })
}

// count is how many items this node holds or was told exist.
func (b *Book) countLocked() uint64 { return max(b.want, uint64(len(b.items))) }

// place runs write, which puts one record into this node's stream, and keeps
// the frame. Both happen under the lock: this node may at the same time be
// asked as the next sequencer's partner, and must not answer between them. If
// the file does not take the frame now, nothing is answered or listed until
// it does.
func (b *Book) place(ctx context.Context, write func() ([]byte, error)) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	frame, err := write()
	if err != nil {
		return nil, err
	}
	b.unsaved = append(b.unsaved, item{record.SnapshotItemRecord, bytes.Clone(frame)})
	_ = b.saveLocked(ctx) // retried by every reader
	return frame, nil
}

func (b *Book) saveLocked(ctx context.Context) error {
	for len(b.unsaved) > 0 {
		if err := b.putLocked(context.WithoutCancel(ctx), b.unsaved[0], 0); err != nil {
			return fmt.Errorf("snapshot book: save a record of this node's stream: %w", err)
		}
		b.unsaved = b.unsaved[1:]
	}
	return nil
}

func (b *Book) list(ctx context.Context) (items []item, count uint64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.saveLocked(ctx); err != nil {
		return nil, 0, err
	}
	return b.items[:len(b.items):len(b.items)], b.countLocked(), nil
}

// Entries returns the known records, or ErrMissing when this node was told of
// more than it holds.
func (b *Book) Entries(ctx context.Context) ([]barrier.Entry, error) {
	items, count, err := b.list(ctx)
	if err != nil {
		return nil, err
	}
	if count > uint64(len(items)) {
		return nil, ErrMissing
	}
	return entries(items)
}

func entries(items []item) ([]barrier.Entry, error) {
	var out []barrier.Entry
	for _, i := range items {
		if i.kind != record.SnapshotItemRecord {
			continue
		}
		r, err := record.DecodeNormal(i.body)
		if err != nil {
			return nil, err
		}
		ref, err := record.NormalReference(i.body)
		if err != nil {
			return nil, err
		}
		body, err := record.EncodeSnapshotPayload(r.Payload)
		if err != nil {
			return nil, err
		}
		out = append(out, barrier.Entry{Ref: ref, Kind: ref.Kind, Body: body})
	}
	return out, nil
}

// Answer is B's side: it answers one ask of the installed sequencer. while
// runs a function only while B's installed authority is the asker's and no
// promise closed it, ordered against every promise. An answer other than OK
// or END says nothing about what B holds; err is why.
func (b *Book) Answer(ctx context.Context, ask record.SnapshotAsk, while func(func() error) error) (record.SnapshotAnswer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK}
	err := b.saveLocked(ctx)
	switch {
	case err != nil:
	case ask.Op == record.SnapshotFetch:
		if ask.Index < uint64(len(b.items)) {
			i := b.items[ask.Index]
			a.Item, a.Body = i.kind, i.body
		} else {
			a.State = record.SnapshotEnd
		}
	case ask.Op == record.SnapshotStore:
		err = b.putLocked(ctx, item{ask.Item, ask.Body}, ask.Index)
	case ask.Op == record.SnapshotPermit:
		err = b.permit(ctx, ask.Body, while)
	case ask.Op == record.SnapshotPermitRelease:
		err = b.permitRelease(ctx, ask.Body, while)
	default:
		err = errors.New("unknown operation")
	}
	if err != nil {
		a.State = record.SnapshotBusy
	}
	a.Count = b.countLocked()
	return a, err
}

// permit records a RELEASED payload whose set B knows: its CUT and every
// hold-ack, and no terminal record. A repeat of a recorded one is answered
// whatever happened since: the first answer may have been lost.
func (b *Book) permit(ctx context.Context, body []byte, while func(func() error) error) error {
	r, err := decodePermit(body)
	if err != nil {
		return err
	}
	if old, ok := b.permits[r.Set]; ok && bytes.Equal(old, body) {
		return nil
	}
	if b.ended[r.Set] {
		return fmt.Errorf("set %s has ended", r.Set)
	}
	for _, ref := range append([]record.NormalRef{*r.Previous}, r.Acks...) {
		if b.at[position{ref.Stream, ref.Sequence}] != ref {
			return fmt.Errorf("set %s: record %d is not held here", r.Set, ref.Sequence)
		}
	}
	return while(func() error { return b.putLocked(ctx, item{record.SnapshotItemPermit, bytes.Clone(body)}, 0) })
}

// permitRelease records a kind 26 payload that no known record or permit of
// its set contradicts: the terminal record it names is held here, REPLACE and
// DISCARD come first, and RETIRE follows a REPLACE this node holds. The checks
// of the backup itself are A's. A repeat is answered whatever happened since.
func (b *Book) permitRelease(ctx context.Context, body []byte, while func(func() error) error) error {
	r, err := decodeRelease(body)
	if err != nil {
		return err
	}
	if b.releasePermitted(r.Set, body) {
		return nil
	}
	phase, ok := b.terminals[r.Barrier]
	if !ok || r.Mode == record.ReleaseReplace && phase != record.SnapshotReleased {
		return fmt.Errorf("set %s: its terminal record is not held here, or does not admit the mode", r.Set)
	}
	for _, old := range b.releases[r.Set] {
		if r.Mode != record.ReleaseRetire || old.Mode != record.ReleaseReplace {
			return fmt.Errorf("set %s has another release", r.Set)
		}
	}
	if p := r.Previous; p != nil && b.at[position{p.Stream, p.Sequence}] != *p {
		return fmt.Errorf("set %s: its REPLACE is not held here", r.Set)
	}
	return while(func() error {
		return b.putLocked(ctx, item{record.SnapshotItemReleasePermit, bytes.Clone(body)}, 0)
	})
}

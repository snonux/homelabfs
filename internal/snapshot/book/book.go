// Package book keeps the snapshot barrier's records (kinds 24 to 26) of one
// volume's closures on a node (docs/spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md,
// "Records in A's stream"). The sequencer A writes each record into its own
// origin stream. A Book is the node's durable copy of every such record it
// wrote, was sent as the owner partner B, or fetched from B, plus the
// decisions: how a sequencer ends or releases a set, on B and then on A before
// A writes the record (04-how-a-set-ends.md in the same folder).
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
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Entries of this file that are no items: B is never sent one.
const (
	itemCount = 0                                      // empty: it only raises the expected count
	itemPair  = record.SnapshotItemReleaseDecision + 1 // a pair
)

// pair is who used an epoch: A and B of one authority. It is durable on both
// before either can decide anything in that epoch. Two pairs of three nodes
// share a node, so that one refuses a second pair of the same epoch. Together
// they could decide a set differently, and no later pair could tell which counts.
type pair struct {
	epoch uint64
	a, b  record.Launch
}

func (p pair) item() item {
	body := binary.BigEndian.AppendUint64(nil, p.epoch)
	for _, u := range []record.UUID{p.a.Node, p.a.Incarnation, p.b.Node, p.b.Incarnation} {
		body = append(body, u[:]...)
	}
	return item{itemPair, body}
}

func decodePair(body []byte) (p pair, err error) {
	if len(body) != 8+4*len(record.UUID{}) {
		return p, errors.New("damaged pair entry")
	}
	p.epoch, body = binary.BigEndian.Uint64(body), body[8:]
	for _, u := range []*record.UUID{&p.a.Node, &p.a.Incarnation, &p.b.Node, &p.b.Incarnation} {
		body = body[copy(u[:], body):]
	}
	return p, nil
}

// ErrMissing reports that the pair holds fewer records than one of them was
// told exist. No service opens: a missing set could lose its pins.
var ErrMissing = errors.New("snapshot book: records of earlier sets are missing on A and B")

// item is one record frame or decision (record.SnapshotItem...).
type item struct {
	kind uint8
	body []byte
}

func (i item) key() [32]byte { return sha256.Sum256(append([]byte{i.kind}, i.body...)) }

type position struct {
	stream   record.OriginStream
	sequence uint64
}

// place is one of the three payloads of a set that a decision comes before.
type place struct {
	set  record.UUID
	what uint8
}

const (
	placeEnd     uint8 = iota // the terminal kind 24
	placeRelease              // kind 26 REPLACE or DISCARD
	placeRetire               // kind 26 RETIRE
)

func placeOf(r record.BackupRelease) place {
	if r.Mode == record.ReleaseRetire {
		return place{r.Set, placeRetire}
	}
	return place{r.Set, placeRelease}
}

// decision is a decoded decision item.
type decision struct {
	at        place
	epoch     uint64
	authority record.Hash
	payload   []byte             // the exact kind 24 or 26 payload
	refs      []record.NormalRef // the records it needs; the first names the volume
	release   *record.BackupRelease
}

func decodeDecision(i item) (decision, error) {
	if i.kind == record.SnapshotItemReleaseDecision {
		v, err := record.DecodeSnapshotReleaseDecision(i.body)
		if err != nil {
			return decision{}, err
		}
		payload, err := record.EncodeSnapshotPayload(v.Release)
		refs := []record.NormalRef{v.Release.Barrier}
		if v.Release.Previous != nil {
			refs = append(refs, *v.Release.Previous)
		}
		return decision{placeOf(v.Release), v.Epoch, v.Authority, payload, refs, &v.Release}, err
	}
	v, err := record.DecodeSnapshotDecision(i.body)
	if err != nil {
		return decision{}, err
	}
	payload, err := record.EncodeSnapshotPayload(v.End)
	refs := append([]record.NormalRef{*v.End.Previous}, v.End.Acks...)
	return decision{place{v.End.Set, placeEnd}, v.Epoch, v.Authority, payload, refs, nil}, err
}

type placeEpoch struct {
	place
	epoch uint64
}

// latest is the decision of the highest epoch for one place.
type latest struct {
	epoch   uint64
	payload []byte
}

// Book is safe for concurrent use. Its lock orders the decisions this node
// records against the reads of every later sequencer (decideLocked).
type Book struct {
	self    record.Launch
	cluster record.UUID
	volume  record.UUID

	mu      sync.Mutex
	log     *barrier.Log
	items   []item
	at      map[position]record.NormalRef
	final   map[record.NormalRef]any // the payload of every terminal kind 24 and every kind 26
	filled  map[place]bool           // the places that have a record
	known   map[[32]byte]bool        // the decisions in items
	decided map[placeEpoch][]byte    // every decision
	last    map[place]latest
	epoch   uint64 // the highest epoch whose sequencer read this book in this lifetime
	pair    pair   // the last pair this node was part of, in any lifetime
	want    uint64
	unsaved []item          // in this node's stream, not in the file yet
	doubt   [][]byte        // frames whose write failed: in this node's stream or not
	streams segment.Backend // of this node's streams, from Scan

	letGoLog *barrier.Log         // nil until a record was let go; letgo.go
	letGo    map[record.Hash]bool // the frames that only the book has to hold
	lacks    map[record.Hash]bool // those of letGo that it does not hold
	renote   []record.NormalRef   // to be noted as let go before anything else is
	noteErr  error                // what Scan found wrong with the note
	pins     pinHistory           // opt-in local loss detection, independent of admission
}

// Open opens (creating it if absent) the book of volume in the file name.
// Scan before use. Replay ignores a torn tail but leaves it for the scan,
// which may need to record pin doubt before repairing it.
func Open(ctx context.Context, fsys vfs.FS, name string, self record.Launch, cluster, volume record.UUID) (*Book, error) {
	// The entries' own positions mean nothing; the stream only names the file.
	stream := record.OriginStream{Cluster: cluster, Volume: volume, Generation: volume, Configuration: volume, Epoch: 1, Origin: self.Node, Journal: volume}
	log, err := barrier.OpenLogKeepingTail(ctx, fsys, name, stream)
	if err != nil {
		return nil, err
	}
	b := &Book{self: self, cluster: cluster, volume: volume, log: log, at: map[position]record.NormalRef{}, final: map[record.NormalRef]any{},
		filled: map[place]bool{}, known: map[[32]byte]bool{}, decided: map[placeEpoch][]byte{}, last: map[place]latest{}, letGo: map[record.Hash]bool{}, lacks: map[record.Hash]bool{}}
	b.pins.fs, b.pins.file = fsys, name+".pin-doubt"
	for _, e := range log.Entries() {
		if err := b.replay(e); err != nil {
			return nil, errors.Join(fmt.Errorf("snapshot book: entry %d: %w", e.Ref.Sequence, err), log.Close())
		}
	}
	return b, nil
}

func (b *Book) replay(e barrier.Entry) error {
	if e.Kind == uint16(itemPinDoubt) {
		if len(e.Body) != 8 || binary.BigEndian.Uint64(e.Body) != 0 {
			return errors.New("damaged pin history marker")
		}
		b.pins.marked = true
		return nil
	}
	if len(e.Body) < 8 || e.Kind > uint16(itemPair) {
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
	if b.letGoLog != nil {
		return errors.Join(b.letGoLog.Close(), b.log.Close())
	}
	return b.log.Close()
}

// Scan adds every record this node wrote as a sequencer in an earlier
// lifetime. The book normally has them; the stream decides, because a crash
// can fall between the stream and the book. It skips the journal this
// lifetime writes: place keeps those records, and what a failed write left
// there is settled before anyone reads the book (settleLocked). It also reads which
// records were let go. One that the book lacks then is no error yet: B may have it
// (Entries). A note that lacks records is mended (mendNote), and NoteFault tells.
func (b *Book) Scan(ctx context.Context, backend segment.Backend, skip record.UUID) error {
	if err := b.finishBookReplay(ctx); err != nil {
		return err
	}
	if err := b.scanLetGo(ctx, backend); err != nil {
		return err
	}
	streams, err := segment.OriginStreams(ctx, backend, b.cluster, b.volume, b.self.Node)
	if err != nil {
		return err
	}
	if err := b.checkBeforeRecovery(ctx, streams, skip); err != nil {
		return err
	}
	streamed := map[record.Hash]bool{}
	for _, s := range streams {
		if s.Journal == skip {
			continue
		}
		err := segment.ScanOriginSource(ctx, backend, s, segment.OriginLimits{}, func(ref record.NormalRef, frame []byte) error {
			if ref.Kind < record.NormalSnapshotBarrierKind || ref.Kind > record.NormalBackupReleaseKind {
				return nil
			}
			streamed[ref.SHA256] = true
			return b.recoverRecord(ctx, ref, frame)
		})
		if err != nil {
			return fmt.Errorf("snapshot book: scan journal %s: %w", s.Journal, err)
		}
	}
	return b.mendNote(ctx, streamed, skip)
}

// put makes i durable and remembers that want items exist. It does nothing
// for a known item and refuses one that contradicts a known item.
func (b *Book) put(ctx context.Context, i item, want uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.putLocked(ctx, i, want)
}

func (b *Book) putLocked(ctx context.Context, i item, want uint64) error {
	if b.pins.pending {
		if err := b.markPinDoubtLocked(ctx); err != nil {
			return err
		}
	}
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
	case itemPinDoubt:
		return nil, errors.New("pin history marker is local to the book")
	case itemCount:
		if len(i.body) != 0 {
			return nil, errors.New("count entry with a body")
		}
		return nil, nil
	case itemPair:
		p, err := decodePair(i.body)
		switch {
		case err != nil:
			return nil, err
		case p == b.pair:
			return nil, nil
		case p.epoch <= b.pair.epoch:
			return nil, fmt.Errorf("epoch %d is not new: this node served epoch %d with sequencer %s and partner %s; every new pair, a restarted daemon included, needs an authority with a higher epoch",
				p.epoch, b.pair.epoch, b.pair.a.Node, b.pair.b.Node)
		}
		return func() { b.pair = p }, nil
	case record.SnapshotItemDecision, record.SnapshotItemReleaseDecision:
		return b.checkDecision(i)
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
		delete(b.lacks, ref.SHA256)
		switch p := r.Payload.(type) {
		case record.SnapshotBarrier:
			if p.Phase.Terminal() {
				b.final[ref], b.filled[place{p.Set, placeEnd}] = p, true
			}
		case record.BackupRelease:
			b.final[ref], b.filled[placeOf(p)] = p, true
		}
	}, nil
}

// checkDecision is check for a decision. Two sequencers may decide differently
// in different epochs. In one epoch there is one sequencer, and B records only
// one payload of a place for it.
func (b *Book) checkDecision(i item) (func(), error) {
	d, err := decodeDecision(i)
	if err != nil {
		return nil, err
	}
	if s := d.refs[0].Stream; s.Cluster != b.cluster || s.Volume != b.volume {
		return nil, errors.New("not a decision of this volume")
	}
	k := i.key()
	if b.known[k] {
		return nil, nil
	}
	at := placeEpoch{d.at, d.epoch}
	if old, ok := b.decided[at]; ok && !bytes.Equal(old, d.payload) {
		return nil, fmt.Errorf("another decision for set %s in epoch %d", at.set, at.epoch)
	}
	return func() {
		b.items, b.known[k], b.decided[at] = append(b.items, i), true, d.payload
		if d.epoch >= b.last[d.at].epoch {
			b.last[d.at] = latest{d.epoch, d.payload}
		}
	}, nil
}

// count is how many items this node holds or was told exist.
func (b *Book) countLocked() uint64 { return max(b.want, uint64(len(b.items))) }

// place runs write, which puts one record into this node's stream, and keeps
// the frame. Both happen under the lock: this node may at the same time be
// asked as the next sequencer's partner, and must not answer between them. If
// the file does not take the frame now, nothing is answered or listed until
// it does. write returns the frame with its error too, unless it wrote nothing.
func (b *Book) place(ctx context.Context, write func() ([]byte, error)) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	frame, err := write()
	if err != nil {
		if len(frame) > 0 {
			b.doubt = append(b.doubt, bytes.Clone(frame))
		}
		return nil, err
	}
	b.unsaved = append(b.unsaved, item{record.SnapshotItemRecord, bytes.Clone(frame)})
	_ = b.saveLocked(ctx) // retried by every reader
	return frame, nil
}

// settleLocked finds out whether the frames of failed writes are in this
// node's stream. A failed write ends the stream's writer, so the answer is
// final. What is there was never confirmed, but a later start would find it:
// from here on it is a record like any other. A lookup that fails, a missing
// file included, leaves the frame in doubt.
func (b *Book) settleLocked(ctx context.Context) error {
	for len(b.doubt) > 0 {
		frame := b.doubt[0]
		ref, err := record.NormalReference(frame)
		if err != nil {
			return err
		}
		if b.streams == nil {
			return errors.New("snapshot book: a write failed before the streams were scanned")
		}
		found, err := segment.HasOriginFrame(ctx, b.streams, ref)
		if err != nil {
			return fmt.Errorf("snapshot book: look for a record after its write failed: %w", err)
		}
		if found {
			b.unsaved = append(b.unsaved, item{record.SnapshotItemRecord, frame})
		}
		b.doubt = b.doubt[1:]
	}
	return nil
}

// saveLocked brings everything that this node's stream holds into the book.
// Every reader calls it first: every install reads the book, as A or as B.
func (b *Book) saveLocked(ctx context.Context) error {
	if err := b.settleLocked(ctx); err != nil {
		return err
	}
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

// lost returns ErrMissing when a record that this node's stream let go is not in
// the book.
func (b *Book) lost() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lostLocked()
}

func (b *Book) lostLocked() error {
	if n := len(b.lacks); n > 0 {
		return fmt.Errorf("%w: %d of node %s that were trimmed from its journals; its book file was lost, damaged or replaced by an older one, and may lack records of other nodes and decisions too", ErrMissing, n, b.self.Node)
	}
	return nil
}

// Entries returns the known records, or ErrMissing when this node was told of
// more than it holds, or let one go that it does not hold.
func (b *Book) Entries(ctx context.Context) ([]barrier.Entry, error) {
	items, count, err := b.list(ctx)
	if err != nil {
		return nil, err
	}
	if count > uint64(len(items)) {
		return nil, ErrMissing
	}
	if err := b.lost(); err != nil {
		return nil, err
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

// Frames returns the known records as they are in A's stream. Unlike Entries it does not ask whether some are missing: the caller looks for those that
// it needs.
func (b *Book) Frames(ctx context.Context) (out [][]byte, _ error) {
	items, _, err := b.list(ctx)
	for _, i := range items {
		if i.kind == record.SnapshotItemRecord {
			out = append(out, bytes.Clone(i.body))
		}
	}
	return out, err
}

// epochOf is the epoch of the book's volume in authority.
func (b *Book) epochOf(authority record.NormalAuthority) (uint64, error) {
	for _, v := range authority.Volumes {
		if v.Volume == b.volume {
			return v.Epoch, nil
		}
	}
	return 0, errors.New("snapshot book: the authority does not cover the volume")
}

// readLocked notes that the sequencer of epoch reads the book: from now on no
// earlier sequencer decides here.
func (b *Book) readLocked(epoch uint64) error {
	if epoch < b.epoch {
		return fmt.Errorf("snapshot book: the sequencer of epoch %d already read it, not %d", b.epoch, epoch)
	}
	b.epoch = epoch
	return nil
}

// Answer is B's side: it answers one ask of the installed sequencer. authority
// returns the asker's authority while it is installed on B and no promise
// closed it, and an error otherwise. It is read under the book's lock and must
// not wait for a disk or the network. An answer other than OK or END says
// nothing about what B holds; err is why. While this book lacks a record that this
// node let go, it answers LOST and never OK or END: it takes what A stores, and
// nothing else, until that made it whole.
func (b *Book) Answer(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK}
	err := b.saveLocked(ctx)
	switch {
	case err != nil:
	case ask.Op == record.SnapshotFetch:
		if err = b.fetched(ctx, authority); err != nil {
			break
		}
		if ask.Index < uint64(len(b.items)) {
			i := b.items[ask.Index]
			a.Item, a.Body = i.kind, i.body
		} else {
			a.State = record.SnapshotEnd
		}
	case ask.Op == record.SnapshotStore:
		if err = b.putLocked(ctx, item{ask.Item, ask.Body}, ask.Index); err == nil && len(b.lacks) > 0 {
			err = errStillLost
		}
	case ask.Op == record.SnapshotDecide:
		err = b.decideLocked(ctx, item{record.SnapshotItemDecision, ask.Body}, authority)
	case ask.Op == record.SnapshotDecideRelease:
		err = b.decideLocked(ctx, item{record.SnapshotItemReleaseDecision, ask.Body}, authority)
	default:
		err = errors.New("unknown operation")
	}
	switch {
	case errors.Is(err, ErrMissing):
		a.State = record.SnapshotLost
	case err != nil:
		a.State = record.SnapshotBusy
	}
	a.Count = b.countLocked()
	return a, err
}

// errStillLost is one text for every item, so that it is logged once.
var errStillLost = fmt.Errorf("%w: an item of the sequencer was taken, but this node's book still lacks records that it let go", ErrMissing)

// fetched admits a FETCH of the installed sequencer and marks the epoch as its. A
// book that lost a record answers none: the sequencer sees only how many items
// this node has, and one from another pair could make up the number.
func (b *Book) fetched(ctx context.Context, authority func() (record.NormalAuthority, error)) error {
	if err := b.lostLocked(); err != nil {
		return err
	}
	asker, err := authority()
	if err != nil {
		return err
	}
	epoch, err := b.epochOf(asker)
	if err != nil {
		return err
	}
	if err := b.readLocked(epoch); err != nil {
		return err
	}
	return b.putLocked(ctx, pair{epoch, asker.Sequencer, asker.OwnerPartner}.item(), 0)
}

// decideLocked records the decision i, on B when A asks and then on A. A
// repeat of a recorded one succeeds whatever happened since: the first answer
// may have been lost.
//
// Authority and write are one step under the lock, and so is every read of a
// later sequencer, which comes after its install here. So that read either
// finds this decision or comes first, and then authority or the epoch refuses
// it. A promise need not wait: it closes nothing that such a read has seen. A book
// that lost a record may have lost another decision too, so it records none.
func (b *Book) decideLocked(ctx context.Context, i item, authority func() (record.NormalAuthority, error)) error {
	if err := b.lostLocked(); err != nil {
		return err
	}
	i.body = bytes.Clone(i.body)
	if b.known[i.key()] {
		return nil
	}
	d, err := decodeDecision(i)
	if err != nil {
		return err
	}
	asker, err := authority()
	if err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(asker)
	if err != nil {
		return err
	}
	set := d.at.set
	switch epoch, err := b.epochOf(asker); {
	case err != nil:
		return err
	case d.authority != hash || d.epoch != epoch:
		return errors.New("a decision of another authority")
	case epoch < b.epoch:
		return fmt.Errorf("the sequencer of epoch %d already read this book", b.epoch)
	case b.filled[d.at]:
		return fmt.Errorf("set %s has the decided record already", set)
	}
	for _, ref := range d.refs {
		if b.at[position{ref.Stream, ref.Sequence}] != ref {
			return fmt.Errorf("set %s: record %d is not held here", set, ref.Sequence)
		}
	}
	if d.release != nil && !b.releasable(*d.release) {
		return fmt.Errorf("set %s: its records do not admit the release", set)
	}
	if last, ok := b.last[d.at]; ok && !bytes.Equal(last.payload, d.payload) { // A read it and has to keep it
		return fmt.Errorf("set %s was decided otherwise in epoch %d", set, last.epoch)
	}
	return b.putLocked(ctx, i, 0)
}

// releasable reports whether the records that r names admit it: the set's end,
// a RELEASED one for REPLACE, and for RETIRE the set's REPLACE.
func (b *Book) releasable(r record.BackupRelease) bool {
	end, ok := b.final[r.Barrier].(record.SnapshotBarrier)
	if !ok || end.Set != r.Set || end.Closure != r.Closure {
		return false
	}
	switch r.Mode {
	case record.ReleaseReplace:
		return end.Phase == record.SnapshotReleased
	case record.ReleaseRetire:
		p, ok := b.final[*r.Previous].(record.BackupRelease)
		return ok && p.Set == r.Set && p.Mode == record.ReleaseReplace
	}
	return true
}

// Durable returns how many of refs, records of this node's own streams, the
// file holds, from the first on up to one that it does not. A trim may let those
// go (normalnode.SnapshotRecords), and it is durable before the answer that the
// book must hold them from now on (letgo.go); one for which that failed does not
// count. Every entry in b.at is synced: Append returns after its sync, and OpenLog
// syncs what it read. What a failed save left out is tried again first; if that
// fails too, those records do not count. A record whose write is in doubt does not
// either, until the stream says that it is there. While the book lacks a record that
// was let go, or the note one that it should have, nothing more is let go.
func (b *Book) Durable(ctx context.Context, refs []record.NormalRef) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	_ = b.saveLocked(ctx)
	if len(b.lacks) > 0 || b.renoteLocked(ctx) > 0 {
		return 0
	}
	held := 0
	for _, ref := range refs {
		if b.at[position{ref.Stream, ref.Sequence}] != ref {
			break
		}
		held++
	}
	return b.letGoLocked(ctx, refs[:held])
}

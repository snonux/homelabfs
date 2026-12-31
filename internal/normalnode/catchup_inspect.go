package normalnode

// The inspection of this node's own replica (tasks cw3 and hb5; docs/Live-smoke-tests.md,
// "The inspected side"). Nothing calls it without the key all_origin_replica_inspect.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// replicaViewer is the type of CatchUp.replicaView, for tests. The caller owns the store.
type replicaViewer func(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, error)

// ReplicaInspection is what this node says of its own replica at Slot. Certificate is the
// frame of A's journal that selected the slot.
//
// Received, Durable and Applied are slots, as the checkpoint of L07 is, and never frame
// numbers: those are far higher, so comparing them with a slot would prove nothing. Each
// means "at least": this node looked at Slot and says nothing of a later one, whose data may
// be missing although A's word about it is here.
//
//   - Received: this node's disk has A's journal without a gap up to the certificate, and the
//     certificate itself. All of it was read now, and so was every other journal of the volume
//     on this disk. (At A it is A's own journal.) What an installed checkpoint took the place
//     of is not here as frames: there the checkpoint counts, all of whose files were read now.
//     The certificate of its own cut is known only by the name that the manifest gives it.
//   - Durable: this lifetime of the node also confirmed that prefix with a receiver checkpoint
//     in its own journal, synced, and that frame was read now. A copy syncs each frame before it
//     counts, so this is the later and stronger word: the next start of this node demands these
//     frames.
//   - Applied: the view was rebuilt up to exactly this slot. Only this covers what the slot
//     needs from the journals of other nodes.
//
// JournalReceived and JournalDurable are the ends of those two prefixes as frame numbers of
// A's journal, for a person. Checkpoint is the one that the view began from, zero for the empty
// volume, and CheckpointSlot the last slot that it covers: of the slots up to that one, no write
// was repeated here.
//
// Base is the digest of what the authority began with, zero for a first one. Two nodes with the
// same Digest and another Base are not alike: the next takeover holds their bases against each other.
type ReplicaInspection struct {
	Node                            record.UUID
	Volume                          record.UUID
	Slot                            uint64
	Certificate                     record.NormalRef
	Received, Durable, Applied      uint64
	JournalReceived, JournalDurable uint64
	Checkpoint                      record.Hash
	CheckpointSlot                  uint64
	Digest                          string
	Objects                         int
	Bytes                           uint64
	Base                            record.Hash
}

// viewAt is replicaViewFrom, or what a test put in its place.
func (c *CatchUp) viewAt(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, *viewStart, error) {
	if c.viewer == nil {
		return c.replicaViewFrom(ctx, slot)
	}
	s, cut, err := c.viewer(ctx, slot)
	return s, cut, nil, err
}

// inspectable returns the round whose disk an inspection may read.
func (c *CatchUp) inspectable(volume record.UUID, slot uint64) (*catchUpRound, error) {
	r := c.current()
	_, _, generation, installed := c.repl.installedAt()
	switch {
	case slot == 0:
		return nil, fmt.Errorf("%w: slots begin at 1", fsapi.Invalid)
	case r == nil || !installed || r.generation != generation:
		return nil, fmt.Errorf("%w: no catch-up round runs under an installed authority", ErrNotReady)
	case r.volume.Volume != volume:
		return nil, fmt.Errorf("%w: this node has volume %s, not %s", fsapi.CrossDevice, r.volume.Volume, volume)
	case r.receiver == nil || r.own == nil:
		return nil, errors.New("normalnode: this node keeps no replica of the volume")
	case c.o.Retention != nil:
		return nil, errors.New("normalnode: this node trims its journals, so no view can be rebuilt from them")
	}
	return r, nil
}

// InspectReplica rebuilds volume at exactly slot from this node's own disk and returns its
// digest. While a node catches up it fails: the slot is not here yet, or this node has not
// confirmed it (ErrNotReady). So whoever waits for a replica asks again until its own deadline.
// An error comes without a digest. It changes nothing on the disk.
func (c *CatchUp) InspectReplica(ctx context.Context, volume record.UUID, slot uint64) (out ReplicaInspection, err error) {
	r, err := c.inspectable(volume, slot)
	if err != nil {
		return out, err
	}
	a, hash, _, _ := c.repl.installedAt()
	if err := c.takenOver(a, hash); err != nil {
		return out, err
	}
	ctx, end := c.untilStopped(ctx, a, hash)
	defer end()
	defer func() {
		if why := c.takenOver(a, hash); why != nil { // whatever came of it: no digest beside a takeover
			out, err = ReplicaInspection{}, errors.Join(why, err)
		}
	}()
	view, cut, from, err := c.viewAt(ctx, slot)
	if view != nil {
		defer func() {
			if err = errors.Join(err, view.Close()); err != nil {
				out = ReplicaInspection{}
			}
		}()
	}
	switch {
	case err != nil:
		return out, err
	case view == nil || cut.Slot.Serial != slot:
		return out, fmt.Errorf("normalnode: asked for the view at slot %d, got one at slot %d", slot, cut.Slot.Serial)
	}
	received, durable, err := c.certified(ctx, r, cut, from)
	if err != nil {
		return out, err
	}
	seen, err := viewdigest.Inspect(ctx, view, volume, cut)
	if err != nil {
		return out, err
	}
	base, err := c.baseDigest(ctx, a, hash)
	if err != nil {
		return out, err
	}
	if c.current() != r {
		return out, fmt.Errorf("%w: the authority or the round changed meanwhile", ErrNotReady)
	}
	out = ReplicaInspection{Node: c.self.Node, Volume: volume, Slot: slot, Certificate: cut.Certificate, Received: slot, Durable: slot, Applied: slot,
		JournalReceived: received, JournalDurable: durable, Digest: seen.Digest, Objects: seen.Objects, Bytes: seen.Bytes, Base: base}
	if from != nil {
		out.Checkpoint, out.CheckpointSlot = from.digest, from.slot()
	}
	return out, nil
}

// certified returns how far this node has A's journal and how far it confirmed that, in frames.
// Both must reach the certificate of cut. It reads every journal of the volume on this disk
// whole, now: what is in memory of them was true when it was written. So a frame that the disk
// lost since, or a copy that this node may not rest on, is an error, also where the view did
// not need it. from is where the view began. It read the files of that checkpoint itself.
func (c *CatchUp) certified(ctx context.Context, r *catchUpRound, cut record.SelectedRef, from *viewStart) (received, durable uint64, err error) {
	at, own := cut.Certificate, r.own.Stream()
	c.mu.RLock()
	refused := c.refusedCopies(r)
	c.mu.RUnlock()
	if len(refused) != 0 {
		return 0, 0, fmt.Errorf("normalnode: this node may not rest on its copy of journal %s: %w", refused[0].Stream.Journal, refused[0].Err)
	}
	// Before the journals, so that they are read at least as far as this.
	confirmed, err := r.receiver.Checkpoints()
	if err != nil {
		return 0, 0, err
	}
	ends, err := c.readJournals(ctx, r, cut, from)
	if err != nil {
		return 0, 0, c.unlessReplaced(ctx, r, from, err)
	}
	if _, ok := ends[at.Stream]; !ok {
		return 0, 0, fmt.Errorf("%w: no copy of journal %s", ErrCopyUnknown, at.Stream.Journal)
	}
	if received = ends[at.Stream]; received < at.Sequence {
		return 0, 0, fmt.Errorf("%w: slot %d is selected in frame %d of A's journal, and this node has %d", ErrNotReady, cut.Slot.Serial, at.Sequence, received)
	}
	if at.Stream == own { // this node is A: an append syncs before it counts
		return received, received, nil
	}
	i := slices.IndexFunc(confirmed, func(k receiver.Checkpoint) bool { return k.Stream == at.Stream })
	if i < 0 || confirmed[i].Last.Sequence < at.Sequence {
		return 0, 0, fmt.Errorf("%w: slot %d is selected in frame %d of A's journal, and this node did not confirm that as durable yet", ErrNotReady, cut.Slot.Serial, at.Sequence)
	}
	if _, err := r.receiver.ReadCheckpoint(ctx, confirmed[i]); err != nil {
		return 0, 0, fmt.Errorf("normalnode: the checkpoint by which this node confirmed A's journal: %w", err)
	}
	if durable = confirmed[i].Last.Sequence; received < durable {
		return 0, 0, fmt.Errorf("normalnode: this node confirmed frame %d of A's journal and has %d: %w", durable, received, fsapi.Unavailable)
	}
	return received, durable, nil
}

// readJournals reads this node's own journals, also those of its earlier starts, and each copy
// from its first frame (viewStart.begins) to its end, and returns the ends. The one of the
// certificate of cut must have exactly that frame, unless it ends what from covers.
func (c *CatchUp) readJournals(ctx context.Context, r *catchUpRound, cut record.SelectedRef, from *viewStart) (map[record.OriginStream]uint64, error) {
	if err := r.doubt(); err != nil {
		return nil, fmt.Errorf("normalnode: not every earlier journal of this node is known: %w", err)
	}
	sources := map[record.OriginStream]*segment.OriginSource{r.own.Stream(): r.own.OriginSource}
	for _, j := range r.earlier {
		sources[j.Stream()] = j.OriginSource
	}
	for _, j := range r.torn { // the whole frames: what was cut off was never written (doubt)
		sources[j.Stream] = j.Source
	}
	for _, s := range r.receiver.Copies() {
		src, err := r.receiver.Copy(s)
		if err != nil {
			return nil, err
		}
		sources[s] = src
	}
	ends := map[record.OriginStream]uint64{}
	for s, src := range sources {
		if err := from.begins(s, src); err != nil {
			return nil, fmt.Errorf("normalnode: journal %s of node %s: %w", s.Journal, s.Origin, err)
		}
		if s == cut.Certificate.Stream && cut.Certificate.Sequence < suffixBase(src) && (from == nil || cut != from.m.Cut) {
			return nil, fmt.Errorf("%w: the certificate of slot %d lies below the copy of A's journal", fsapi.Unavailable, cut.Slot.Serial)
		}
		end, err := readJournal(ctx, src, cut.Certificate)
		if err != nil {
			return nil, fmt.Errorf("normalnode: journal %s of node %s behind frame %d: %w", s.Journal, s.Origin, end, err)
		}
		ends[s] = end
	}
	return ends, nil
}

func readJournal(ctx context.Context, src *segment.OriginSource, at record.NormalRef) (end uint64, err error) {
	end = suffixBase(src) - 1
	cur, err := src.Cursor(ctx, nil)
	if err != nil {
		return end, err
	}
	for {
		_, ref, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return end, nil
		}
		if err != nil {
			return end, err
		}
		if end = ref.Sequence; ref.Stream == at.Stream && end == at.Sequence && ref != at {
			return end, fmt.Errorf("%w: another frame than the certificate", fsapi.Stale)
		}
	}
}

// AdminInspectReplica is the admin.Config.InspectReplica hook.
func (c *CatchUp) AdminInspectReplica(ctx context.Context, volume string, slot uint64) (admin.ReplicaInspection, error) {
	id, err := fsapi.ParseUUID(volume)
	if err != nil {
		return admin.ReplicaInspection{}, err
	}
	i, err := c.InspectReplica(ctx, id, slot)
	if err != nil {
		return admin.ReplicaInspection{}, err
	}
	out := admin.ReplicaInspection{Node: i.Node.String(), Volume: i.Volume.String(), Slot: i.Slot,
		Certificate: admin.CertificateOfSlot{StreamOrigin: i.Certificate.Stream.Origin.String(), StreamJournal: i.Certificate.Stream.Journal.String(),
			Sequence: i.Certificate.Sequence, SHA256: hex.EncodeToString(i.Certificate.SHA256[:])},
		Received: i.Received, Durable: i.Durable, Applied: i.Applied, JournalReceived: i.JournalReceived, JournalDurable: i.JournalDurable,
		Digest: i.Digest, Objects: i.Objects, Bytes: i.Bytes}
	if i.Checkpoint != (record.Hash{}) {
		out.Checkpoint = admin.CheckpointOfView{SHA256: hex.EncodeToString(i.Checkpoint[:]), Slot: i.CheckpointSlot}
	}
	if i.Base != (record.Hash{}) {
		out.Base = hex.EncodeToString(i.Base[:])
	}
	return out, nil
}

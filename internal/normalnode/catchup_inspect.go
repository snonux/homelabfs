package normalnode

// The inspection of this node's own replica (tasks cw3 and hb5; docs/Live-smoke-tests.md,
// "The inspected side"). Nothing calls it without the key all_origin_replica_inspect.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// replicaViewer is the type of CatchUp.replicaView. The caller owns the store.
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
//     certificate itself, read now. (At A it is A's own journal.)
//   - Durable: this lifetime of the node also confirmed that prefix with a receiver checkpoint
//     in its own journal, synced. A copy syncs each frame before it counts, so this is the
//     later and stronger word: the next start of this node demands these frames.
//   - Applied: the view was rebuilt up to exactly this slot. Only this covers what the slot
//     needs from the journals of other nodes.
//
// JournalReceived and JournalDurable are the ends of those two prefixes as frame numbers of
// A's journal, for a person.
type ReplicaInspection struct {
	Node                            record.UUID
	Volume                          record.UUID
	Slot                            uint64
	Certificate                     record.NormalRef
	Received, Durable, Applied      uint64
	JournalReceived, JournalDurable uint64
	Digest                          string
	Objects                         int
	Bytes                           uint64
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
	case r.receiver == nil:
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
	rebuild := c.viewer
	if rebuild == nil {
		rebuild = c.replicaView
	}
	view, cut, err := rebuild(ctx, slot)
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
	received, durable, err := c.certified(ctx, r, cut)
	if err != nil {
		return out, err
	}
	seen, err := viewdigest.Inspect(ctx, view, volume, cut)
	if err != nil {
		return out, err
	}
	if c.current() != r {
		return out, fmt.Errorf("%w: the authority or the round changed meanwhile", ErrNotReady)
	}
	return ReplicaInspection{Node: c.self.Node, Volume: volume, Slot: slot, Certificate: cut.Certificate, Received: slot, Durable: slot, Applied: slot,
		JournalReceived: received, JournalDurable: durable, Digest: seen.Digest, Objects: seen.Objects, Bytes: seen.Bytes}, nil
}

// certified returns how far this node has A's journal and how far it confirmed that, in frames.
// Both must reach the certificate of cut, whose bytes are read now.
func (c *CatchUp) certified(ctx context.Context, r *catchUpRound, cut record.SelectedRef) (received, durable uint64, err error) {
	at := cut.Certificate
	if r.own != nil && at.Stream == r.own.Stream() { // this node is A: an append syncs before it counts
		if _, err := r.own.Read(ctx, at); err != nil {
			return 0, 0, fmt.Errorf("normalnode: the certificate of slot %d in this node's own journal: %w", cut.Slot.Serial, err)
		}
		next, err := r.own.NextWithin(ctx)
		if err != nil {
			return 0, 0, err
		}
		return next - 1, next - 1, nil
	}
	if received, err = c.CopyExtent(ctx, at.Stream); err != nil {
		return 0, 0, err
	}
	if received < at.Sequence {
		return 0, 0, fmt.Errorf("%w: slot %d is selected in frame %d of A's journal, and this node has %d", ErrNotReady, cut.Slot.Serial, at.Sequence, received)
	}
	src, err := r.receiver.Copy(at.Stream)
	if err != nil {
		return 0, 0, err
	}
	if _, err := src.Read(ctx, at); err != nil {
		return 0, 0, fmt.Errorf("normalnode: the certificate of slot %d in the copy of A's journal: %w", cut.Slot.Serial, err)
	}
	confirmed, err := r.receiver.Checkpoints()
	if err != nil {
		return 0, 0, err
	}
	if i := slices.IndexFunc(confirmed, func(k receiver.Checkpoint) bool { return k.Stream == at.Stream }); i >= 0 {
		durable = confirmed[i].Last.Sequence
	}
	if durable < at.Sequence {
		return 0, 0, fmt.Errorf("%w: slot %d is selected in frame %d of A's journal, and this node confirmed %d as durable", ErrNotReady, cut.Slot.Serial, at.Sequence, durable)
	}
	return max(received, durable), durable, nil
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
	return admin.ReplicaInspection{Node: i.Node.String(), Volume: i.Volume.String(), Slot: i.Slot,
		Certificate: admin.CertificateOfSlot{StreamOrigin: i.Certificate.Stream.Origin.String(), StreamJournal: i.Certificate.Stream.Journal.String(),
			Sequence: i.Certificate.Sequence, SHA256: hex.EncodeToString(i.Certificate.SHA256[:])},
		Received: i.Received, Durable: i.Durable, Applied: i.Applied, JournalReceived: i.JournalReceived, JournalDurable: i.JournalDurable,
		Digest: i.Digest, Objects: i.Objects, Bytes: i.Bytes}, nil
}

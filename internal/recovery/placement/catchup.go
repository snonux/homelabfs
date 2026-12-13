package placement

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// StagingView is the authority D's catch-up receiver is opened under: the
// predecessor with D added to R(volume). The R15 receiver only opens at a
// replica of its volume, and D is not one before I4, so D alone holds this
// view, privately. It is never installed in an authorizer, never sent, never
// activated, and its hash differs from the predecessor's: D's staged copy
// grants nothing and is no recovery source (RecoverySources reads the
// activated authority).
func StagingView(pred record.NormalAuthority, volume, target record.UUID) (record.NormalAuthority, error) {
	v := pred
	v.Volumes = slices.Clone(pred.Volumes)
	i := slices.IndexFunc(v.Volumes, func(x record.NormalVolume) bool { return x.Volume == volume })
	if i < 0 || !slices.Contains(pred.Admitted, target) || slices.Contains(v.Volumes[i].Replicas, target) {
		return v, fmt.Errorf("placement: no staging view for %s in volume %s", target, volume)
	}
	v.Volumes[i].Replicas = sortedSet(append(slices.Clone(v.Volumes[i].Replicas), target))
	return v, nil
}

// NewSender is the R16 sender of one holder's streams addressed at D's
// current launch instead of R(V): catch-up delivery to the staging receiver.
func NewSender(self record.Launch, volume record.UUID, target record.Launch, held []delivery.Held, dial delivery.Dialer, credits *admission.Budget) (*delivery.Sender, error) {
	return delivery.NewSender(delivery.SenderConfig{Self: self, Volume: volume, Replicas: []record.Launch{target}, Held: held, Dial: dial, Credits: credits})
}

// Copy is D's staging receiver as readiness reads it; *receiver.Receiver
// implements it.
type Copy interface {
	Flush(ctx context.Context) error
	Status(s record.OriginStream) receiver.Status
	InstalledCheckpoint(ctx context.Context) (record.Hash, bool, error)
	// Head is the last frame of the durable copy of s; ok is false when
	// the copy is empty or its head is not durably known.
	Head(ctx context.Context, s record.OriginStream) (record.NormalRef, bool, error)
}

// Collect is D's P1 receipt: its root pointer names the pinned checkpoint
// and every copy is flushed. ok is false while the checkpoint is not
// installed or a copy is not OK; an empty D has no receipt.
func Collect(ctx context.Context, c Copy, holder record.Launch, cu Catchup, checkpoint record.Hash, streams []record.OriginStream) (Receipt, bool, error) {
	d, ok, err := c.InstalledCheckpoint(ctx)
	if err != nil || !ok || d != checkpoint {
		return Receipt{}, false, err
	}
	if err := c.Flush(ctx); err != nil {
		return Receipt{}, false, err
	}
	rc := Receipt{Holder: holder, Volume: cu.Volume, Predecessor: cu.Predecessor, Checkpoint: checkpoint}
	for _, s := range streams {
		st := c.Status(s)
		if st.State != receiver.StateOK {
			return Receipt{}, false, nil
		}
		rc.Sources = append(rc.Sources, record.SourceCut{Stream: s, Anchor: 1, Through: st.Through})
	}
	return rc, true, nil
}

// ReceiverCopy is the R15 receiver as a Copy. Head reads the receiver's own
// latest durable checkpoint frame (the PROGRESS it owes a sender), which
// names the last frame of the durable copy; a checkpoint behind the copy is
// no head yet.
type ReceiverCopy struct{ *receiver.Receiver }

// Head implements Copy.
func (c ReceiverCopy) Head(ctx context.Context, s record.OriginStream) (record.NormalRef, bool, error) {
	st := c.Status(s)
	if st.State != receiver.StateOK || st.Through == 0 || st.CheckpointThrough != st.Through {
		return record.NormalRef{}, false, nil
	}
	rep, err := c.Need(ctx, s)
	if err != nil || len(rep.Checkpoint) == 0 {
		return record.NormalRef{}, false, err
	}
	r, err := record.DecodeNormal(rep.Checkpoint)
	if err != nil {
		return record.NormalRef{}, false, err
	}
	f, err := receiver.ValidateCheckpoint(r)
	if err != nil || len(f.Sources) != 1 || f.Durable != st.Through {
		return record.NormalRef{}, false, err
	}
	return f.Sources[0].Last, true, nil
}

// Ready is D's readiness decision for P2: the installed checkpoint is the
// pinned one at base (c0), free bytes cover the reserve, and for every cut
// of want the OK copy's durable head is exactly the cut: the frame at
// Through whose reference equals Last. A copy that ends elsewhere, an
// unknown head or a cut without Last is not ready. Replay binds the compared
// cuts, hashes included.
func Ready(ctx context.Context, c Copy, req ReadinessRequest, checkpoint record.Hash, base record.NormalCut, want []record.SourceCut, free uint64) (record.PlacementReadiness, bool, error) {
	d, ok, err := c.InstalledCheckpoint(ctx)
	if err != nil || !ok || d != checkpoint || free < req.Reserve || req.Reserve == 0 {
		return record.PlacementReadiness{}, false, err
	}
	if err := c.Flush(ctx); err != nil {
		return record.PlacementReadiness{}, false, err
	}
	for _, w := range want {
		if ok, err := holds(ctx, c, w); err != nil || !ok {
			return record.PlacementReadiness{}, false, err
		}
	}
	body, err := json.Marshal(want)
	if err != nil {
		return record.PlacementReadiness{}, false, err
	}
	return record.PlacementReadiness{Transition: req.Attempt, Volume: req.Volume, Predecessor: req.Predecessor, Checkpoint: checkpoint,
		Base: base, Through: req.Through, Replay: sha256.Sum256(append([]byte("hfs-em21-replay\x00"), body...)), Reserve: req.Reserve}, true, nil
}

// holds reports whether the durable copy of w.Stream ends exactly at w.
func holds(ctx context.Context, c Copy, w record.SourceCut) (bool, error) {
	st := c.Status(w.Stream)
	if st.State != receiver.StateOK || st.Through != w.Through {
		return false, nil
	}
	if w.Through == 0 {
		return w.Last == nil, nil
	}
	head, ok, err := c.Head(ctx, w.Stream)
	if err != nil || !ok || w.Last == nil {
		return false, err
	}
	return head == *w.Last, nil
}

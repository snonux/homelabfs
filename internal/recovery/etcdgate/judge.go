package etcdgate

import (
	"encoding/hex"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// history is what etcd had at the last look that went on from the one before.
type history struct {
	store    uint64
	revision int64
	keys     [4]int64 // of the grant, the activation, the reservation and the withdrawal
	back     string   // etcd went back once: what it forgot is not known, so this stays
}

// judge says why the gate may not be open after this look, or nothing. attempt: something after the installed authority
// has begun.
func (k *Keeper) judge(a record.NormalAuthority, hash record.Hash, look coord.GateLook, err error) (cause string, attempt bool) {
	if err != nil {
		return "etcd was not read: " + err.Error(), false
	}
	k.mu.Lock()
	k.status.Checked, k.status.Etcd = time.Now(), Etcd{look.Store, look.Revision}
	k.mu.Unlock()
	if cause := k.seen.follows(look); cause != "" {
		return cause, false
	}
	v := a.Volumes[0]
	switch c := k.counters(v, look, 0, 0); {
	case made(look, v):
		return "the attempt " + look.Reservation.Reservation.Attempt.String() + ", which made the installed authority, is not active yet in etcd", false
	case pending(look):
		return "the attempt " + look.Reservation.Reservation.Attempt.String() + " has reserved this volume", true
	case c.GrantEpoch > v.Epoch:
		return fmt.Sprintf("etcd has a grant of epoch %d, after that of the installed authority, %d", c.GrantEpoch, v.Epoch), true
	case look.Activation == nil || look.Grant == nil:
		return "etcd names no authority for this volume; authority-register writes the first one", false
	case look.Activation.Activation.Authority != hex.EncodeToString(hash[:]):
		return "etcd names another authority for this volume: " + look.Activation.Activation.Authority, false
	}
	return "", false
}

// pending: an attempt has the volume that is not the one of the active authority.
func pending(look coord.GateLook) bool {
	return look.Reservation != nil && (look.Activation == nil || look.Reservation.Reservation.Attempt != look.Activation.Activation.Attempt)
}

// made: that attempt is the one of the authority that is installed here. I3 installs a successor and I4 activates it, and
// a look can come between the two. Each attempt has an epoch of its own, so a later one is never taken for it.
func made(look coord.GateLook, v record.NormalVolume) bool {
	if !pending(look) {
		return false
	}
	h := look.Reservation.Reservation.History
	return h.Epoch == v.Epoch && h.Generation == v.Generation && h.Configuration == v.Configuration
}

// follows takes a look that etcd can have come to from the last one, and says why another one cannot be that. A revision never
// goes back and no key of these is ever deleted, so either means an etcd from an old copy, or another one.
func (h *history) follows(look coord.GateLook) string {
	keys := revisions(look)
	if h.back != "" {
		return h.back
	}
	if h.revision != 0 && look.Store != h.store {
		return fmt.Sprintf("another etcd answers (%x) than before (%x); if that is the right one now, a person has to say so (etcd-accept)", look.Store, h.store)
	}
	back := look.Revision < h.revision
	for i := range keys {
		back = back || keys[i] < h.keys[i]
	}
	if back {
		h.back = fmt.Sprintf("etcd went back from revision %d to %d (grant, activation, reservation, withdrawal: from %v to %v): it was restored from an old copy, and what it forgot is not known; a person has to look (etcd-accept)", h.revision, look.Revision, h.keys, keys)
		return h.back
	}
	h.store, h.revision, h.keys = look.Store, look.Revision, keys
	return ""
}

func revisions(look coord.GateLook) (keys [4]int64) {
	if look.Grant != nil {
		keys[0] = look.Grant.Revision
	}
	if look.Activation != nil {
		keys[1] = look.Activation.Revision
	}
	if look.Reservation != nil {
		keys[2] = look.Reservation.Revision
	}
	if look.Withdrawal != nil {
		keys[3] = look.Withdrawal.Revision
	}
	return keys
}

// counters are the evidence of P7's second condition. A reservation counts as a grant: it writes none, and it is the
// attempt that a grant would tell of.
func (k *Keeper) counters(v record.NormalVolume, look coord.GateLook, epoch, term uint64) fence.VolumeCounters {
	c := fence.VolumeCounters{Volume: v.Volume, InstalledEpoch: v.Epoch, FloorEpoch: epoch, FloorTerm: term}
	if g := look.Grant; g != nil {
		c.Granted, c.GrantEpoch, c.GrantTerm = true, g.Grant.History.Epoch, g.Grant.History.CoordinatorTerm
	}
	if r := look.Reservation; pending(look) && !made(look, v) {
		c.Granted, c.GrantEpoch, c.GrantTerm = true, max(c.GrantEpoch, r.Reservation.History.Epoch), max(c.GrantTerm, r.Reservation.History.CoordinatorTerm)
	}
	return c
}

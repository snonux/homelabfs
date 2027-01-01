package normalnode

import (
	"encoding/json"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// The status of runs at the admin socket (W1; docs/spec/Transactions/06-one-order-joining.md, item 8).

const (
	// Whether the wait ends by itself A cannot tell: it does not know whether B has room, or whether
	// its launch is gone, nor does an origin that is away know whether it comes back.
	partnerWaitNeeds = "every other write waits behind this one; ask the partner's node for this same status: if its partner_pin is PIN_FULL, the wait ends once it has room; if that node was started again, or why names operations in doubt that stay, only a new authority ends it, and no takeover makes one once the partner's daemon was started again: only that launch had what this node did in its memory"
	partnerPinNeeds  = "every node of the volume, so that they agree on a later start: a node that is away holds that up, and so this. A node that was started again stays away until a new authority, which takes a takeover, and that needs the launch of the partner that has this pin: do not start it again. Starting this node again with a higher bound needs a new authority too; nothing is lost meanwhile, but in the end every write waits"
	runsOffNeeds     = ", and only a new authority ends this: a takeover, or with every node stopped a new install"
	// adminRestartBytes bounds the text of RestartWait: its beginning says what waits and its end
	// what to do, so the middle goes.
	adminRestartBytes = 900
)

// adminTransactions is the part of the status that a node with runs adds, or nil. It waits
// for no step of A; an install, which can wait for a disk, holds it up as it does the rest.
func (r *Replication) adminTransactions() *admin.Transactions {
	r.mu.Lock()
	runs := r.roles != nil && r.roles.cfg.runs != nil
	r.mu.Unlock()
	if !runs {
		return nil
	}
	out := &admin.Transactions{}
	if w := r.partnerWait(); w != nil {
		out.PartnerWait = &admin.PartnerWait{State: "WAITING(owner-partner)", Authority: shortHash(w.authority), Slot: w.slot.Serial,
			Since: w.since.UTC().Format(time.RFC3339), Partner: w.partner.Node.String(), Needs: partnerWaitNeeds}
		if w.why != nil {
			out.PartnerWait.Why = cutText(w.why.Error())
		}
	}
	if p := r.PartnerPin(); p != nil {
		out.PartnerPin = &admin.PartnerPin{State: "PIN", StreamJournal: p.Stream.Journal.String(), From: p.From, Bytes: p.Bytes, Limit: p.Limit, Why: p.Why}
		if p.Full {
			out.PartnerPin.State, out.PartnerPin.Needs = "PIN_FULL", partnerPinNeeds
		}
	}
	if err := r.RestartWait(); err != nil {
		out.Restart, out.PartnerWait = restartText(err), nil // a stop came between the two
	} else if off := r.runsOff(); off != nil {
		writes := "the writes of others go on"
		if off.all {
			writes = "every write is refused too"
		}
		out.Off = cutText(off.why.Error()) + "; " + writes + runsOffNeeds
	}
	return out
}

// runsOff is why no transaction begins any more under the installed authority, as the last look at the holder saw it, or nil.
func (r *Replication) runsOff() *runsOff {
	r.mu.Lock()
	s, hash := r.roles, r.hash
	r.mu.Unlock()
	s.mu.Lock()
	c := s.closure
	s.mu.Unlock()
	if c == nil || c.hash != hash || c.runs == nil {
		return nil
	}
	return c.runs.off.Load()
}

// restartText is the text of RestartWait for the status. One of these texts ends with a foreign
// error, a byte of which can take six in the reply, and the reply can hold the text twice
// (admin.Takeover.Restart); so it is cut until it takes a third more than its bound at most.
func restartText(err error) string {
	limit := adminRestartBytes
	s := cutMiddle(err.Error(), limit)
	for limit > 100 {
		if raw, err := json.Marshal(s); err == nil && len(raw) <= adminRestartBytes*4/3 {
			break
		}
		limit /= 2
		s = cutMiddle(err.Error(), limit)
	}
	return s
}

// cutMiddle keeps the first and the last half of limit bytes of a longer s.
func cutMiddle(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit/2] + " ... " + s[len(s)-limit/2:]
}

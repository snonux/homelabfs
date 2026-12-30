package normalnode

import (
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// The status of runs at the admin socket (W1; docs/spec/Transactions/06-one-order-joining.md, item 8).

const (
	partnerWaitNeeds = "every other write waits behind this one; look at partner_pin and at the log of the partner's node: once it has room again the wait ends by itself"
	partnerPinNeeds  = "raise the bound of the pin of this node and start it again, or make a takeover; nothing is lost meanwhile, but in the end every write waits"
	// adminRestartBytes bounds the text of RestartWait: its beginning says what waits and its end
	// what to do, so the middle goes.
	adminRestartBytes = 900
)

// adminTransactions is the part of the status that a node with runs adds, or nil. It waits for
// no step of A and for no disk.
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
		out.Restart = cutMiddle(err.Error(), adminRestartBytes)
	}
	return out
}

// cutMiddle keeps the first and the last half of limit bytes of a longer s.
func cutMiddle(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit/2] + " ... " + s[len(s)-limit/2:]
}

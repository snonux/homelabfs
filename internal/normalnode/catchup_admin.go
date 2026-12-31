package normalnode

// What the admin socket shows of the catch-up service (task gb5;
// docs/spec/Checkpoints-W3-daemon-wiring.md, "Observation"). One reply must
// fit an admin frame of 16 KiB, so the lists and texts are cut, and what is
// cut is counted.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Bounds of one reply. An entry takes at most about 450 bytes and a stream
// about 700. With plain text the largest reply without runs and without a takeover fits; FitLag
// sees to any other.
const (
	adminLagEntries       = 18
	adminRetentionStreams = 6
	adminBlockedReasons   = 2
	adminRefusedCopies    = 3 // earlier launches of a node have copies too
	adminTextBytes        = 120
)

// noLeaseHolder is why a daemon without transactions never trims. The survey that a lease holder
// owes is listed in the spec, "What is missing".
const noLeaseHolder = "no lease holder: nobody surveys what the frames are still needed for"

// AdminReplicationLag is the admin.Config.ReplicationLag hook. It fails while
// no authority is installed, unless a key of this node does not fit the checkpoints on this
// disk (refusedKey): then the reply says only that.
func (c *CatchUp) AdminReplicationLag(context.Context) (admin.ReplicationLag, error) {
	r := c.current()
	if r == nil {
		if l := c.repl.adminLedger(); l != nil {
			return admin.ReplicationLag{Stopped: "no authority is installed", Disconnected: []string{}, Entries: []admin.LagEntry{}, Ledger: l}, nil
		}
		return admin.ReplicationLag{}, fmt.Errorf("%w: no catch-up without an installed authority", ErrNotReady)
	}
	seen := r.delivery.observe()
	lag := boundedLag(seen)
	c.unmet(&lag, r, seen.Lag)
	lag.Retention, lag.Ledger = c.adminRetention(r), c.repl.adminLedger()
	lag.AdmissionFull, lag.Transactions = c.repl.AdmissionDenied(), c.repl.adminTransactions()
	if r.unknown != nil {
		lag.EarlierUnknown = cutText(r.unknown.Error())
	}
	if r.receiver != nil {
		c.mu.RLock()
		refused := c.refusedCopies(r)
		lag.Copies, lag.CopiesOmitted = c.adminCopies(r, refused)
		c.mu.RUnlock()
		lag.Retirement = c.repl.adminRetirement(refused)
	}
	FitLag(&lag)
	return lag, nil
}

// unmet lists the replicas of the volume that never had a session with this lifetime as
// disconnected. The delivery does not know which launch of them to send to, so it owes them
// nothing in its own list and calls itself converged, although they may have no frame at all.
// One that has just come, or came again, is no better off until a pass has looked at it: the
// last pass, seen, must have an entry of just that launch.
func (c *CatchUp) unmet(lag *admin.ReplicationLag, r *catchUpRound, seen []delivery.Lag) {
	for _, node := range r.volume.Replicas {
		if node == c.self.Node {
			continue
		}
		launch, known := c.repl.auth.Expected(node)
		if known && slices.ContainsFunc(seen, func(l delivery.Lag) bool { return l.Replica == launch }) {
			continue
		}
		lag.Converged = false
		if known {
			continue
		}
		if name := node.String(); !slices.Contains(lag.Disconnected, name) {
			lag.Disconnected = append(lag.Disconnected, name)
		}
	}
}

// FitLag makes l fit one admin frame, whatever its texts are: a byte of an error can take six
// in JSON. A reply that does not fit is refused as a whole, and then a node in trouble would say
// nothing. The longest list loses its last element, which needs attention least, until l fits,
// and each list says how many it lost. Without any element l always fits, since each text left
// is cut (cutText). Whoever adds something to a reply afterwards calls it again.
func FitLag(l *admin.ReplicationLag) {
	for !l.Fits() {
		longest, shorten := len(l.Entries), func() { l.Entries, l.Omitted = l.Entries[:len(l.Entries)-1], l.Omitted+1 }
		longer := func(n int, f func()) {
			if n > longest {
				longest, shorten = n, f
			}
		}
		longer(len(l.Copies), func() { l.Copies, l.CopiesOmitted = l.Copies[:len(l.Copies)-1], l.CopiesOmitted+1 })
		longer(len(l.Disconnected), func() {
			l.Disconnected, l.DisconnectedOmitted = l.Disconnected[:len(l.Disconnected)-1], l.DisconnectedOmitted+1
		})
		if r := l.Retention; r != nil {
			longer(len(r.Streams), func() { r.Streams, r.Omitted = r.Streams[:len(r.Streams)-1], r.Omitted+1 })
			longer(len(r.Refused), func() { r.Refused, r.RefusedOmitted = r.Refused[:len(r.Refused)-1], r.RefusedOmitted+1 })
		}
		if r := l.Retirement; r != nil {
			longer(len(r.Refused), func() { r.Refused, r.Omitted = r.Refused[:len(r.Refused)-1], r.Omitted+1 })
		}
		if h := l.NotInstalled; h != nil {
			longer(len(h.Also), func() { h.Also, h.AlsoOmitted = h.Also[:len(h.Also)-1], h.AlsoOmitted+1 })
		}
		if t := l.Takeover; t != nil {
			longer(len(t.Attempts), func() { t.Attempts, t.AttemptsOmitted = t.Attempts[:len(t.Attempts)-1], t.AttemptsOmitted+1 })
		}
		if longest == 0 {
			return
		}
		shorten()
	}
}

// adminCopies says of each refused copy which journal it is, how far it goes and what it
// needs. The caller holds c.mu.
func (c *CatchUp) adminCopies(r *catchUpRound, refused []receiver.RefusedCopy) (out []admin.RefusedCopy, omitted int) {
	lost := r.receiver.Lost()
	shown := min(len(refused), adminRefusedCopies)
	for _, f := range refused[:shown] {
		s := admin.RefusedCopy{StreamOrigin: f.Stream.Origin.String(), StreamJournal: f.Stream.Journal.String(), Reason: cutText(f.Err.Error()), Through: r.receiver.Status(f.Stream).Through}
		if at := slices.IndexFunc(lost, func(l receiver.LostCopy) bool { return l.Stream == f.Stream }); at >= 0 {
			l := lost[at]
			s.Through, s.Confirmed, s.CutFrame, s.Needs = l.Through, l.Confirmed, l.Cut, lossNeeds(l.Through, l.Confirmed)
		} else if l, ok := c.lost[f.Stream]; ok {
			s.Confirmed, s.Needs = l.Confirmed, lossNeeds(s.Through, l.Confirmed)
			if s.Through >= l.Confirmed {
				s.Needs = "the frames are back; the next start of the daemon compares them and ends this"
			}
		} else if errors.Is(f.Err, segment.ErrCutConfirmed) {
			s.Needs = "nothing ends this yet, neither its creator nor a restart; keep the files"
		}
		out = append(out, s)
	}
	return out, len(refused) - shown
}

// lossNeeds is what ends the loss of a copy that goes to through, for a person at the status.
func lossNeeds(through, confirmed uint64) string {
	if through >= confirmed {
		return fmt.Sprintf("frame %d there cannot be read or is not the confirmed one; if it stays so, nothing ends this yet", confirmed)
	}
	return fmt.Sprintf("its creator must send frame %d again; if it no longer can, nothing ends this yet", through+1)
}

func boundedLag(o DeliveryObservation) admin.ReplicationLag {
	lag := adminLagOf(o)
	slices.SortStableFunc(lag.Entries, func(a, b admin.LagEntry) int { return rank(a) - rank(b) })
	if n := len(lag.Entries); n > adminLagEntries {
		lag.Entries, lag.Omitted = lag.Entries[:adminLagEntries], n-adminLagEntries
	}
	lag.Stopped = cutText(lag.Stopped)
	return lag
}

// rank puts what needs attention before what is CURRENT.
func rank(e admin.LagEntry) int {
	if e.State == "CURRENT" {
		return 1
	}
	return 0
}

func (c *CatchUp) adminRetention(r *catchUpRound) *admin.Retention {
	out := &admin.Retention{Refused: c.refusals(r), Streams: []admin.RetentionStream{}, Archive: c.repl.adminArchive(c.room.Load())}
	if r.receiver != nil {
		for _, s := range r.receiver.Copies() {
			if r.receiver.Status(s).Blocked {
				out.CheckpointsBlocked++
			}
		}
	}
	out.Streams, out.Omitted = boundedStreams(c.RetentionObservation())
	return out
}

// boundedStreams puts the streams whose last pass failed or was blocked first.
func boundedStreams(all []StreamRetention) (out []admin.RetentionStream, omitted int) {
	kept := func(o StreamRetention) int {
		if o.Err != nil || len(o.Blocked) > 0 {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(all, func(a, b StreamRetention) int { return kept(a) - kept(b) })
	n := min(len(all), adminRetentionStreams)
	out = []admin.RetentionStream{}
	for _, o := range all[:n] {
		out = append(out, adminRetentionStream(o))
	}
	return out, len(all) - n
}

// refusals are the reasons why no stream at all is trimmed.
func (c *CatchUp) refusals(r *catchUpRound) []string {
	out := []string{}
	if c.o.Retention == nil {
		out = append(out, noLeaseHolder)
	}
	if r.refused != nil {
		out = append(out, cutText(r.refused.Error()))
	}
	if r.unknown != nil {
		out = append(out, cutText("not every earlier journal is known: "+r.unknown.Error()))
	}
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	if c.stopped != nil {
		out = append(out, cutText("an own stream failed: "+c.stopped.Error()))
	}
	return out
}

func adminRetentionStream(o StreamRetention) admin.RetentionStream {
	s := admin.RetentionStream{StreamOrigin: o.Stream.Origin.String(), StreamJournal: o.Stream.Journal.String(), Passes: o.Passes, Trims: o.Trims,
		Through: o.Through, Blocked: []string{}, Undischarged: []string{}}
	for _, r := range o.Blocked[:min(len(o.Blocked), adminBlockedReasons)] {
		s.Blocked = append(s.Blocked, cutText(r.Category.String()+": "+r.Detail))
	}
	for _, l := range o.Undischarged {
		s.Undischarged = append(s.Undischarged, l.Node.String())
	}
	if o.Err != nil {
		s.Error = cutText(o.Err.Error())
	}
	return s
}

func cutText(s string) string {
	if len(s) <= adminTextBytes {
		return s
	}
	return s[:adminTextBytes] + "..."
}

package daemoncli

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	securityLogEvery = 10 * time.Second
	maxSecurityLines = 64 // of reason and node; an event beyond them is counted under its reason alone
	maxStrangers     = 16 // of them, of an address or a user that belongs to no node
)

// securityLog is the sink of the daemon for the refusals of its transport, its authorizer, its takeover sessions
// (6j-2, task ad5) and its recovery entrance (o15). It counts by reason and node and writes at most one line for
// each in each round, so that a node with many refusals hides neither those of another nor another kind of its
// own. Who belongs to no node is counted by address or user, in few lines, so that many of them take no
// node's place.
type securityLog struct {
	log *slog.Logger

	mu               sync.Mutex
	counts           map[securityLine]*securityCount
	nodes, strangers int // lines of counts; those beyond the limits are in neither
}

type securityLine struct {
	reason secevent.Reason
	peer   fsapi.UUID // zero: of too many, or of a stranger
	source [16]byte   // a stranger's address
	uid    int64      // a stranger's user, or -1
}

type securityCount struct {
	total, told uint64
	last        secevent.Event
}

func newSecurityLog(log *slog.Logger) *securityLog {
	return &securityLog{log: log, counts: map[securityLine]*securityCount{}}
}

// hook is nil without a log, as for a daemon without the key.
func (l *securityLog) hook() secevent.Hook {
	if l == nil {
		return nil
	}
	return l.record
}

// record is a secevent.Hook: it writes nothing and waits for nobody who writes.
func (l *securityLog) record(e secevent.Event) {
	if !e.Reason.Valid() {
		return
	}
	// That this node kept itself from sending something is no word about another.
	if (e.Reason == secevent.TransportStreamDenied || e.Reason == secevent.AuthzFrameDenied) && transport.Direction(e.Direction) == transport.Outgoing {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	key := securityLine{reason: e.Reason, peer: e.Peer, uid: -1}
	lines, most := &l.strangers, maxStrangers
	switch {
	case e.Reason == secevent.AdminPeerRefused:
		key.uid = int64(e.UID)
	case e.Peer == fsapi.UUID{} && e.Source != [16]byte{}:
		key.source = e.Source
	default:
		lines, most = &l.nodes, maxSecurityLines-maxStrangers
	}
	c := l.counts[key]
	if c == nil && *lines >= most {
		key, lines = securityLine{reason: e.Reason, uid: -1}, new(int)
		c = l.counts[key]
	}
	if c == nil {
		c = &securityCount{}
		l.counts[key] = c
		*lines++
	}
	c.total, c.last = c.total+1, e
}

// tell writes what came since the last time.
func (l *securityLog) tell() {
	if l == nil {
		return
	}
	type line struct {
		count, total uint64
		last         secevent.Event
	}
	var lines []line
	l.mu.Lock()
	full := l.strangers >= maxStrangers
	for key, c := range l.counts {
		switch {
		case c.total > c.told:
			lines = append(lines, line{c.total - c.told, c.total, c.last})
			c.told = c.total
		case full && (key.uid >= 0 || key.source != [16]byte{}): // quiet since the last time: its place is for another
			delete(l.counts, key)
			l.strangers--
			rest := securityLine{reason: key.reason, uid: -1}
			if l.counts[rest] == nil {
				l.counts[rest] = &securityCount{last: c.last}
			}
			l.counts[rest].total += c.total
			l.counts[rest].told += c.told
		}
	}
	l.mu.Unlock()
	slices.SortFunc(lines, func(a, b line) int {
		if a.last.Reason != b.last.Reason {
			return int(a.last.Reason) - int(b.last.Reason)
		}
		if c := slices.Compare(a.last.Peer[:], b.last.Peer[:]); c != 0 {
			return c
		}
		if c := slices.Compare(a.last.Source[:], b.last.Source[:]); c != 0 {
			return c
		}
		return cmp.Compare(a.last.UID, b.last.UID)
	})
	for _, x := range lines {
		l.log.Warn("security: the daemon refused what came from another", "reason", x.last.Reason.String(), "peer", x.last.Peer.String(), "new", x.count, "total", x.total, "last", x.last.String())
	}
}

// run tells every so often until ctx ends. What comes later is told by a last tell of the caller.
func (l *securityLog) run(ctx context.Context, every time.Duration) {
	if l == nil {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.tell()
		}
	}
}

package delivery

// Retained bases and the holder survey (RC20; the D8 and D9 rules of the R12
// addendum in docs/spec/Replication-protocol.md).
//
// After a holder releases a prefix of a stream (a durable SourceRelease plus
// a RELEASE anchor) or a copy is resynced (a RESYNC anchor), the frames below
// the anchor are gone from that holder by design. Derive takes each holder's
// anchor as a Base so the released prefix is neither a HOLE nor a CONFLICT.
// Decided 2026-12-12 under the owner's delegation; the owner may override:
//
//   - A stream's retained base is the highest First among its Bases. A gap
//     below it is released, not missing: a creator unlinks only after every
//     INCREMENTAL replica discharged its release frame (D8), and a copy
//     release obeys the same union of floors, so no replica that still needs
//     the gap counts on it being delivered from an incremental holder.
//   - A checkpoint at First-1 is verified against the base's LastHash (the
//     anchor's hash of the frame at First-1; it binds creator and kind too). A
//     zero LastHash (RESYNC) or a checkpoint further below the base cannot be
//     byte-checked: it is kept unverified, so its lag reads BEHIND (or
//     UNAVAILABLE through the survey), never CONFLICT. Keeping it only lowers
//     the replica's floor, which retains more.
//   - The owed tail is at least First-1. The released prefix was owed (only
//     receiver checkpoints are not, and a release frame normally sits in the
//     creator's own suffix), so even when every retained frame above the base
//     is a checkpoint no replica reads CURRENT without a checkpoint at
//     First-1 or later; at First-1 that checkpoint is hash-checked. Counting
//     First-1 as owed when it was in fact a checkpoint only overstates lag.
//   - The owed set is unchanged (D1): a replica behind the base is still owed
//     every frame after its checkpoint; who can serve it is the survey's
//     question, and staging (RC21) is the only way past a RELEASED need.

import (
	"crypto/sha256"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Base is one holder's retained base of one stream: frames below First were
// released (or replaced by a resync install) at Holder. LastHash is the
// anchor's SHA-256 of the frame at First-1, zero when the anchor has none.
type Base struct {
	Holder   record.Launch
	Stream   record.OriginStream
	First    uint64
	LastHash [sha256.Size]byte
}

// Holder is one D9 survey entry: a node other than the replica with a
// verifiable durable prefix of Stream, retained from Anchor (0 reads as 1)
// through Through. Reachable means the holder is the deriving node or has a
// READY session with it observed in the current interval.
type Holder struct {
	Launch          record.Launch
	Stream          record.OriginStream
	Anchor, Through uint64
	Reachable       bool
}

// Survey is the D9 holder survey. Holders not listed count as absent, so a
// survey can only make lag look worse; a nil *Survey derives no UNAVAILABLE.
type Survey struct {
	Holders []Holder
}

// Lag causes of an UNAVAILABLE entry (D9).
const (
	CauseOffline  Cause = 2
	CauseReleased Cause = 3
)

// applyBases records each stream's retained base: the highest valid First,
// with its LastHash (zeroed when two bases at that First disagree), and
// raises the owed tail to at least First-1.
func applyBases(in Input, byStream map[record.OriginStream]*inventory, d *Derivation) {
	for _, b := range in.Bases {
		if reason := baseProblem(in.Volume, b); reason != "" {
			d.Rejected = append(d.Rejected, Rejection{Replica: b.Holder, Reason: reason})
			continue
		}
		s := byStream[b.Stream]
		if s == nil {
			continue
		}
		switch {
		case b.First > s.base:
			s.base, s.baseHash = b.First, b.LastHash
		case b.First == s.base && b.LastHash != s.baseHash:
			s.baseHash = [sha256.Size]byte{}
		}
	}
	for _, s := range byStream {
		s.owedTail = max(s.owedTail, s.base-1)
	}
}

func baseProblem(volume record.UUID, b Base) string {
	switch {
	case b.Stream.Volume != volume:
		return "base belongs to another volume"
	case b.First < 2:
		return "base first sequence below 2"
	}
	return ""
}

// released reports whether seq lies in the stream's released prefix.
func (s *inventory) released(seq uint64) bool { return seq < s.base }

// verifyBelowBase checks a checkpoint whose frame at Durable is not in the
// inventory but lies in the released prefix. Only First-1 with a known
// LastHash can be byte-checked; anything else is kept unverified.
func (s *inventory) verifyBelowBase(durable uint64, last record.NormalRef) (uint64, *record.NormalRef, bool) {
	if durable == s.base-1 && s.baseHash != ([sha256.Size]byte{}) && last.SHA256 != s.baseHash {
		return 0, nil, true
	}
	return durable, &last, false
}

// applySurvey turns a BEHIND or HOLE entry into UNAVAILABLE when no
// reachable surveyed holder can serve its need n = Through+1 (D9).
func applySurvey(l *Lag, sv *Survey) {
	if sv == nil || (l.State != StateBehind && l.State != StateHole) {
		return
	}
	n := l.Through + 1
	offline, creator, allAbove := false, false, true
	for _, h := range sv.Holders {
		if h.Stream != l.Stream || h.Launch.Node == l.Replica.Node {
			continue
		}
		anchor := max(h.Anchor, 1)
		covers := anchor <= n && n <= h.Through
		if covers && h.Reachable {
			return
		}
		offline = offline || covers
		creator = creator || h.Launch.Node == l.Stream.Origin
		allAbove = allAbove && anchor > n
	}
	cause := CauseOffline
	if !offline && creator && allAbove {
		cause = CauseReleased
	}
	l.State = StateUnavailable
	l.Causes = append(l.Causes, cause)
	slices.Sort(l.Causes)
}

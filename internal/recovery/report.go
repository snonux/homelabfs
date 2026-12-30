package recovery

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Report is one LifetimeReport the successor built for one continued stream,
// with the exact bytes of every frame it lists, so A can check them against
// its ledger without having received them before. Frames also carries, as
// context the payload does not list, every choice and result in the stream
// for a grant Old staged: a later launch's DECLINE or result for it.
type Report struct {
	Stream  record.OriginStream
	Payload record.LifetimeReport
	Raw     []byte
	Ref     record.NormalRef
	Frames  map[record.NormalRef][]byte
	// Prior holds earlier proposed reports of this attempt on this
	// stream, in append order. They do not prove a longer disk prefix.
	Prior [][]byte
}

// ReportInput is what every report of one attempt shares. Previous is the
// immediate predecessor lifetime (from the lifetime store); a torn tail is
// always its interrupted append.
type ReportInput struct {
	Authority record.Hash
	Successor record.Launch
	Previous  record.Launch
	Attempt   record.UUID
	Exclusion record.Hash
	Observed  record.Time
}

// BuildReports builds the exact report frames of one stream, newest earlier
// launch first, at consecutive sequences from the stream's next position
// (the torn sequence when a tail will be released). Only the first report
// carries the torn evidence. A stream with no open launch still gets one
// report, for the previous lifetime: it is A's positive proof of what that
// stream holds (possibly nothing). Nothing is appended.
func BuildReports(s Scan, in ReportInput) ([]Report, error) {
	olds := openLaunches(s.Frames, in.Successor)
	if len(olds) == 0 || s.Inspection.Torn != nil && olds[0] != in.Previous {
		olds = append([]record.Launch{in.Previous}, slices.DeleteFunc(olds, func(l record.Launch) bool { return l == in.Previous })...)
	}
	var out []Report
	prior := make([][]byte, 0, len(olds))
	last := s.Inspection.Last
	for i, old := range olds {
		p := record.LifetimeReport{Authority: in.Authority, Old: old, Successor: in.Successor, Attempt: in.Attempt,
			VerifiedThrough: s.next() - 1 + uint64(i), Last: last, Exclusion: in.Exclusion, Floor: s.Floor}
		if i == 0 {
			p.Torn = s.Inspection.Torn
		}
		frames := map[record.NormalRef][]byte{}
		for _, f := range s.Frames {
			if f.Ref.Creator != old {
				continue
			}
			switch f.Ref.Kind {
			case record.NormalFragmentKind:
				p.Fragments = append(p.Fragments, f.Ref)
			case record.NormalChoiceKind:
				p.Choices = append(p.Choices, f.Ref)
			case record.NormalResultKind:
				p.Results = append(p.Results, f.Ref)
			default:
				continue
			}
			frames[f.Ref] = f.Raw
		}
		addContext(s.Frames, p.Fragments, frames)
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s.Stream, Sequence: p.VerifiedThrough + 1, Operation: in.Attempt, Creator: in.Successor, Observed: in.Observed, Payload: p})
		if err != nil {
			return nil, fmt.Errorf("recovery: report for %v: %w", old, err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, Report{Stream: s.Stream, Payload: p, Raw: raw, Ref: ref, Frames: frames, Prior: prior[:i:i]})
		prior = append(prior, raw)
		last = &ref
	}
	return out, nil
}

// openLaunches returns the earlier launches of a stream that still need a
// report, newest (latest last frame) first. A launch is closed once a later
// launch's report names it as Old and every grant that report lists as a
// fragment has a durable choice and a result in the stream.
// Worked example (Takeover.md, "re-seal after a successor crash"): launch1
// wrote only its report R1, so it is open; launch0's g1 has no choice after
// R1, so it is open too; both get reports, launch1 first.
func openLaunches(frames []Frame, successor record.Launch) []record.Launch {
	lastAt := map[record.Launch]int{}
	for i, f := range frames {
		if f.Ref.Creator != successor {
			lastAt[f.Ref.Creator] = i
		}
	}
	var out []record.Launch
	for l := range lastAt {
		if !closedLaunch(frames, l) {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b record.Launch) int { return lastAt[b] - lastAt[a] })
	return out
}

func closedLaunch(frames []Frame, l record.Launch) bool {
	for _, f := range frames {
		r, ok := f.Record.Payload.(record.LifetimeReport)
		if ok && r.Old == l && settled(frames, r.Fragments) {
			return true
		}
	}
	return false
}

// settled reports whether every listed fragment's grant has a durable choice
// in the stream and a result (COMMIT or NO_EFFECT). A DECLINE without its
// result keeps the launch open: A still has to complete NO_EFFECT for it. Of a scan above a
// floor a fragment below its first frame is settled: its slot is published (Takeover part 20).
func settled(frames []Frame, fragments []record.NormalRef) bool {
	choices, results := map[record.NormalRef]uint8{}, map[record.NormalRef]bool{}
	for _, f := range frames {
		switch p := f.Record.Payload.(type) {
		case record.OriginChoice:
			choices[p.Grant] = p.Choice
		case record.NormalResult:
			results[p.Grant] = true
		}
	}
	for _, ref := range fragments {
		if ref.Sequence < frames[0].Ref.Sequence {
			continue
		}
		grant, ok := grantOf(frames, ref)
		if !ok {
			return false
		}
		if choices[grant] == 0 || !results[grant] {
			return false
		}
	}
	return true
}

// addContext adds the stream's choices and results for the grants staged by
// fragments to frames.
func addContext(all []Frame, fragments []record.NormalRef, frames map[record.NormalRef][]byte) {
	grants := map[record.NormalRef]bool{}
	for _, ref := range fragments {
		if g, ok := grantOf(all, ref); ok {
			grants[g] = true
		}
	}
	for _, f := range all {
		switch p := f.Record.Payload.(type) {
		case record.OriginChoice:
			if grants[p.Grant] {
				frames[f.Ref] = f.Raw
			}
		case record.NormalResult:
			if grants[p.Grant] {
				frames[f.Ref] = f.Raw
			}
		}
	}
}

func grantOf(frames []Frame, fragment record.NormalRef) (record.NormalRef, bool) {
	for _, f := range frames {
		if f.Ref != fragment {
			continue
		}
		if p, ok := f.Record.Payload.(record.OriginFragment); ok {
			ref, err := record.NormalReference(p.GrantBytes)
			return ref, err == nil
		}
	}
	return record.NormalRef{}, false
}

// OriginChoice values.
const (
	choiceCommit  uint8 = 1
	choiceDecline uint8 = 2
)

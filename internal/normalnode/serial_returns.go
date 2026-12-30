package normalnode

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// returns are the completed returns of the one origin that comes back
// (docs/design/Lab-mount.md, "Node C comes back"), in order: A's seal of each and the
// origin's report. A keeps them to check the origin's whole stream at its next return.
// A return that A did not complete is in here never, and there is none after it: A's latch
// on that launch stays.
type returns []completedReturn

type completedReturn struct {
	seal, report record.NormalRef
	sealRaw, raw []byte
}

// completed takes the return that t ended. The caller is inside Sequence.
func (c *closure) completed(t *RestartSeal) error {
	seal, err := record.NormalReference(t.raw)
	if err != nil {
		return err
	}
	if !c.machine.Quiescent() {
		return ErrNotReady
	}
	c.returns = append(c.returns, completedReturn{seal: seal, report: t.report, sealRaw: bytes.Clone(t.raw), raw: bytes.Clone(t.proposal)})
	c.floor.completed(t.report)
	return nil
}

func (r returns) count() int { return len(r) }

func (r returns) seal(ref record.NormalRef) ([]byte, bool) {
	i := slices.IndexFunc(r, func(x completedReturn) bool { return x.seal == ref })
	if i < 0 {
		return nil, false
	}
	return r[i].sealRaw, true
}

func (r returns) reports() (out [][]byte) {
	for _, x := range r {
		out = append(out, x.raw)
	}
	return out
}

// equal reports whether raws are the reports, byte for byte. They fix every frame of the
// origin's stream that the last report of it does not list.
func (r returns) equal(raws [][]byte) bool { return slices.EqualFunc(r.reports(), raws, bytes.Equal) }

// before returns the frames of stream above floor by launches before origin, and the reports
// of returns. nil without a return.
func (c *closure) before(origin record.Launch, stream record.OriginStream, returns returns, floor uint64) map[record.NormalRef][]byte {
	if len(returns) == 0 {
		return nil
	}
	out := make(map[record.NormalRef][]byte)
	for _, x := range returns {
		out[x.report] = x.raw
	}
	for _, ref := range c.frames.Refs() {
		if raw, ok := c.frames.Frame(ref); ok && ref.Stream == stream && ref.Creator != origin && ref.Sequence > floor {
			out[ref] = raw
		}
	}
	return out
}

func kindsOf(frames map[record.NormalRef][]byte) map[uint16]int {
	n := make(map[uint16]int)
	for ref := range frames {
		n[ref.Kind]++
	}
	return n
}

// takeReturned splits the reports of the earlier returns from the last frames of a journal.
func takeReturned(tail [][]byte) (returned, rest [][]byte) {
	for _, raw := range tail {
		if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalLifetimeReportKind {
			returned = append(returned, raw)
			continue
		}
		rest = append(rest, raw)
	}
	return returned, rest
}

// mayReturn reports whether a node with that many earlier launches may come back: with
// again at any time, else once.
func mayReturn(launches int, again bool) bool { return launches == 1 || again && launches > 1 }

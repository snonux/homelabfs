package normalnode

// A takeover behind an agreed start (r15 slice 7b, second half; docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 6). Each node
// may have trimmed its journals below the last start of which it noted that all agree, and B forgot what lies below its own. The controller
// takes the later one of the two that the pair names, which both keep, and from S5 on the attempt begins there at both nodes.

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// agreedOf is the last start of the authority hash of which this node noted that all agree on it.
func (s *roleState) agreedOf(hash record.Hash) (at keepstore.KeptStart, ok bool, err error) {
	if s == nil || s.cfg.runs == nil || s.cfg.runs.starts == nil {
		return at, false, nil
	}
	if at, ok, err = s.cfg.runs.starts.store.AgreedOf(hash); err != nil {
		err = fmt.Errorf("WAITING(start): the store of the starts at this node cannot be used: %w: %w", fsapi.Unavailable, err)
	}
	return at, ok, err
}

// ownStarts are what a recovery at this node may begin at.
func (r *runsConfig) ownStarts() []keptStarts {
	if r == nil || r.starts == nil {
		return nil
	}
	return []keptStarts{r.starts.store}
}

// agreedStart is what this node says of it at S5.
func (r *nodeReport) agreedStart() (*record.AgreedStart, error) {
	at, ok, err := r.roles.agreedOf(r.promise.PredecessorAuthority)
	if !ok || err != nil {
		return nil, err
	}
	return &record.AgreedStart{Serial: at.Serial, Digest: at.Digest}, nil
}

// startOf finds the start at, on which the attempt rests, in this node's own store.
func (r *nodeReport) startOf(at *record.AgreedStart) (*survey.Start, error) {
	if at == nil {
		return nil, nil
	}
	if r.roles == nil || r.roles.cfg.runs == nil || r.roles.cfg.runs.starts == nil {
		return nil, fmt.Errorf("%w: it begins at an agreed start, and this node keeps none", survey.ErrPair)
	}
	k, ok, err := r.roles.cfg.runs.starts.store.Kept(at.Digest)
	switch {
	case err != nil:
		return nil, fmt.Errorf("WAITING(start): the store of the starts at this node: %w: %w", fsapi.Unavailable, err)
	case !ok:
		return nil, fmt.Errorf("%w: all nodes agreed on start %x at slot %d, and this node does not keep it any more", survey.ErrPair, at.Digest[:4], at.Serial)
	case k.Authority != r.promise.PredecessorAuthority || k.Serial != at.Serial:
		return nil, fmt.Errorf("%w: start %x is of slot %d of authority %x here", survey.ErrPair, at.Digest[:4], k.Serial, k.Authority[:4])
	}
	return &survey.Start{Serial: k.Serial, Digest: k.Digest, Sources: k.Sources()}, nil
}

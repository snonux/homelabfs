package normalnode

// What this node says of its frames in the answers to D4 and C2 (T6 step 5, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "What a node says of its frames").

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

var (
	errNoLedger = errors.New("normalnode: this node keeps no journals that a takeover can ask for")
	// errUncertainWrite: only a new start can tell whether the frame is on the disk.
	errUncertainWrite = fmt.Errorf("normalnode: a frame of this launch: %w", participant.ErrUncertain)
	// errTrimmed: this node had frames, and none that it could name is left.
	errTrimmed = errors.New("normalnode: every frame of this node under the authority was trimmed")
)

// streamLedger is participant.Ledger over the node's own streams under one authority. It
// adds no frame. Every frame is synced in the call that creates it, so none ever waits in
// RAM for a sync: whoever changes that has to change MaxPending and Preserve with it.
// It waits for no lock longer than its ctx, as whoever has one may be at a disk that hangs (C54).
type streamLedger struct {
	journals  *SharedJournals
	authority record.NormalAuthority
	node      record.UUID
	current   record.UUID // the journal of this launch
}

// ledgerFor is the ledger of this launch under authority. Without shared journals, which
// all_origin_takeover always has, it refuses every question.
func (n *Node) ledgerFor(authority record.NormalAuthority, self record.Launch) participant.Ledger {
	if n.repl.roles != nil {
		if journals, ok := n.repl.roles.cfg.Journals.(*SharedJournals); ok {
			return partnerLedger{streamLedger{journals, authority, self.Node, n.repl.roles.cfg.Journal}, &n.repl.roles.partners}
		}
	}
	return noLedger{}
}

type noLedger struct{}

func (noLedger) MaxPending() int { return 0 }
func (noLedger) Preserve(context.Context) ([]record.NormalRef, participant.RAM, error) {
	return nil, 0, errNoLedger
}
func (noLedger) Last(context.Context) (*record.NormalRef, participant.LastState, error) {
	return nil, 0, errNoLedger
}

// MaxPending implements participant.Ledger.
func (streamLedger) MaxPending() int { return 0 }

// Preserve implements participant.Ledger: nothing is pending, unless a write of this launch
// has an uncertain end.
func (l streamLedger) Preserve(ctx context.Context) ([]record.NormalRef, participant.RAM, error) {
	if _, err := l.own(ctx); err != nil {
		return nil, 0, err
	}
	return nil, participant.RAMEmpty, nil
}

// Last implements participant.Ledger: the last frame of this launch's journal, or else of
// the last of the earlier ones that has one. All of them must open, which syncs them. A cut end that cutEnds takes is no frame.
func (l streamLedger) Last(ctx context.Context) (*record.NormalRef, participant.LastState, error) {
	own, err := l.own(ctx)
	if err != nil {
		return nil, 0, err
	}
	journals, err := l.journals.earlierSources(ctx, l.authority, l.node, l.current)
	if err != nil {
		return nil, 0, err
	}
	trimmed := false
	for _, j := range own {
		journals = append(journals, earlierSource{j.OriginSource, j.stream})
	}
	for i := len(journals) - 1; i >= 0; i-- {
		last, err := journals[i].LastFrame(ctx)
		if err != nil {
			return nil, 0, fmt.Errorf("last frame of journal %s: %w", journals[i].stream.Journal, err)
		}
		if last != nil {
			return last, participant.HasLast, nil
		}
		next, err := journals[i].NextWithin(ctx)
		if err != nil {
			return nil, 0, fmt.Errorf("journal %s: %w", journals[i].stream.Journal, err)
		}
		trimmed = trimmed || next > 1
	}
	if trimmed {
		return nil, 0, errTrimmed
	}
	return nil, participant.NoLast, nil
}

// own returns the journals of this launch that are open, once no append to them runs. One
// that is not open was never written.
func (l streamLedger) own(ctx context.Context) ([]*SharedJournal, error) {
	var out []*SharedJournal
	for _, v := range l.authority.Volumes {
		j, err := l.journals.openedWithin(ctx, record.OriginStream{Cluster: l.authority.Cluster, Volume: v.Volume, Generation: v.Generation,
			Configuration: v.Configuration, Epoch: v.Epoch, Origin: l.node, Journal: l.current})
		if err != nil {
			return nil, err
		}
		if j == nil {
			continue
		}
		if err := j.settled(ctx); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

// settled waits until no append to j runs, or for the end of ctx: it can be one of a writer
// that no right stops. Then it tells whether one ended uncertainly.
func (j *SharedJournal) settled(ctx context.Context) error {
	if err := ctxlock.Lock(ctx, &j.lock); err != nil {
		return err
	}
	defer j.lock.Unlock()
	broken, err := j.ErrWithin(ctx)
	if broken != nil {
		return fmt.Errorf("%w: journal %s: %w", errUncertainWrite, j.stream.Journal, broken)
	}
	return err
}

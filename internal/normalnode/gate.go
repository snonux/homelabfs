package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Reads serves one READ_REQUEST. *sequencer.ReadServer implements it.
type Reads interface {
	Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error)
}

// GatedReads is A's read service behind the READY gate: nothing is served
// before the authority is installed and this node is READY, and a request is
// served only on a READY session from that session's bound peer.
type GatedReads struct {
	replication *Replication
	reads       Reads
}

// NewGatedReads gates reads behind r.
func NewGatedReads(r *Replication, reads Reads) (*GatedReads, error) {
	if r == nil || reads == nil {
		return nil, fmt.Errorf("normalnode: incomplete gated reads")
	}
	return &GatedReads{replication: r, reads: reads}, nil
}

// Serve answers one READ_REQUEST only when serving is admitted.
func (g *GatedReads) Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error) {
	if err := g.replication.Admit(request.Header); err != nil {
		return record.NormalControl{}, err
	}
	if err := g.replication.readsGated(); err != nil {
		return record.NormalControl{}, err
	}
	reply, err := g.reads.Serve(ctx, request)
	if err != nil {
		return reply, err
	}
	if err := g.replication.readsGated(); err != nil { // it closed meanwhile
		return record.NormalControl{}, err
	}
	return reply, nil
}

// Admit returns nil only when this node is READY and header names a READY
// session bound to its sender, addressed to this launch.
func (r *Replication) Admit(header record.ControlHeader) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.admitLocked(header)
}

func (r *Replication) admitLocked(header record.ControlHeader) error {
	if err := r.readyLocked(); err != nil {
		return err
	}
	s, ok := r.sessions[header.Session]
	if r.authority == nil || !ok || !s.ready || s.peer != header.Sender || header.Receiver != r.local || header.Authority != r.hash || header.Closure != r.authority.Closure {
		return fmt.Errorf("%w: session not READY", ErrNotReady)
	}
	// Exact planning admits the header twice, before decode and before
	// enqueue. A changed pin can drop the binding before its transport
	// close reaches this session table. Restoring the pin cannot revive it.
	if r.roles != nil && r.roles.cfg.ExactRequests && (r.auth.Permitted(header.Sender) == 0 || !r.auth.Ready(header.Session)) {
		return fmt.Errorf("%w: session no longer bound", ErrNotReady)
	}
	return nil
}

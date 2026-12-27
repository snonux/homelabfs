package normalnode

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// toldPublished is the newest cut of which A itself told this node that it is
// published: in the manifest of the READY session between them, or as the
// answer to a write of this node. It is nil if A said that there is none.
//
// It does not come from any copied journal, which shows what A selected and
// not what A published. It may be older than A's newest cut by now, never
// newer. A view that serves must go on to that one first.
func (r *Replication) toldPublished(hash record.Hash) (*record.SelectedRef, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil || r.hash != hash || r.roles == nil {
		return nil, fmt.Errorf("%w: another authority is installed", ErrNotReady)
	}
	told, err := r.manifestCutLocked()
	if err != nil {
		return nil, err
	}
	o, err := r.roles.originFor(hash)
	if err != nil {
		return told, nil // no write of this node yet
	}
	return laterCut(told, o.Newest())
}

func (r *Replication) manifestCutLocked() (*record.SelectedRef, error) {
	for _, s := range r.sessions {
		if s.peer != r.authority.Sequencer || !s.ready {
			continue
		}
		c, err := record.DecodeControl(s.remote)
		if err != nil {
			return nil, err
		}
		m, ok := c.Payload.(record.SessionManifest)
		if !ok {
			return nil, fmt.Errorf("normalnode: not a session manifest: %w", fsapi.Invalid)
		}
		if v := m.Visible; v != nil && (v.Slot.Authority != r.hash || v.Slot.Sequencer != r.authority.Sequencer) {
			return nil, fmt.Errorf("%w: A's manifest names a cut of another authority", fsapi.Stale)
		}
		return m.Visible, nil
	}
	return nil, fmt.Errorf("%w: no READY session with A, which alone knows what it published", ErrNotReady)
}

// laterCut returns the later of two cuts of one authority. Two certificates
// for one slot are a contradiction.
func laterCut(x, y *record.SelectedRef) (*record.SelectedRef, error) {
	switch {
	case x == nil || y != nil && y.Slot.Serial > x.Slot.Serial:
		return y, nil
	case y != nil && y.Slot.Serial == x.Slot.Serial && *x != *y:
		return nil, fmt.Errorf("%w: two certificates for slot %d", fsapi.Stale, x.Slot.Serial)
	}
	return x, nil
}

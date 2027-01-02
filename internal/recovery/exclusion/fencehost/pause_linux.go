package fencehost

import "context"

// Pause stops the processors of a VM, as a host does that hangs. The process lives, so nothing here says that the VM is gone, and
// the power button of a paused guest is only seen when it goes on.
func (h *Host) Pause(ctx context.Context, name string) error {
	return h.tellGuest(ctx, name, `{"execute":"stop"}`)
}

// Resume lets a paused VM go on.
func (h *Host) Resume(ctx context.Context, name string) error {
	return h.tellGuest(ctx, name, `{"execute":"cont"}`)
}

func (h *Host) tellGuest(ctx context.Context, name, command string) error {
	g, err := h.guest(func(g *guest) bool { return g.name == name })
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if h.cfg.Standing {
		return errStanding
	}
	return tell(ctx, g.socket(), h.cfg.Call, command)
}

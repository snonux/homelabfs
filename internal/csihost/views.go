package csihost

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Peer is another whole-volume view of the same daemon. Only one stage of the
// volume exists at a time (D7); a peer's listener answers IO while another view
// holds the stage.
type Peer struct {
	Name     string
	ReadOnly bool
}

func (c Config) checkStages() error {
	known := map[string]bool{c.View: c.ReadOnly}
	for _, p := range c.Peers {
		if p.Name == "" || p.Name == c.View {
			return fmt.Errorf("csihost: peer view %q is empty or the same as %q", p.Name, c.View)
		}
		if _, twice := known[p.Name]; twice {
			return fmt.Errorf("csihost: peer view %q is listed twice", p.Name)
		}
		known[p.Name] = p.ReadOnly
	}
	for _, s := range c.Records.Stages() {
		ro, ok := known[s.View]
		if s.Volume != c.Volume || !ok {
			return fmt.Errorf("csihost: the records hold a stage of %s/%s, which this daemon does not serve", s.Volume, s.View)
		}
		if s.ReadOnly != ro {
			return fmt.Errorf("csihost: the view is configured with read-only %t, but its recorded stage %d has read-only %t; unstage it before that changes", ro, s.Generation, s.ReadOnly)
		}
	}
	return nil
}

// Host is the publication backend of one daemon: one Backend per configured
// view, sharing the records and the claim. Status, Stage and the rest go to
// the named view. Claim is the volume's.
type Host struct {
	by    map[string]*Backend
	order []*Backend
}

var _ csihostapi.Backend = (*Host)(nil)

// NewHost binds one Backend per view. Each Backend already checked the records.
func NewHost(backends ...*Backend) (*Host, error) {
	if len(backends) == 0 {
		return nil, fmt.Errorf("csihost: no view")
	}
	h := &Host{by: map[string]*Backend{}}
	for _, b := range backends {
		if b == nil {
			return nil, fmt.Errorf("csihost: no view")
		}
		if _, twice := h.by[b.c.View]; twice {
			return nil, fmt.Errorf("csihost: view %q is listed twice", b.c.View)
		}
		h.by[b.c.View] = b
		h.order = append(h.order, b)
	}
	return h, nil
}

func (h *Host) of(view string) (*Backend, error) {
	b, ok := h.by[view]
	if !ok {
		return nil, fmt.Errorf("%w: not the view of this daemon", csirecord.ErrInvalid)
	}
	return b, nil
}

func (h *Host) staged() *Backend {
	if s, ok := h.order[0].volumeStage(); ok {
		if b, err := h.of(s.View); err == nil {
			return b
		}
	}
	return h.order[0]
}

// Status implements csihostapi.Backend. An empty view is the staged one, or the
// first: the supervisor asks without a name.
func (h *Host) Status(ctx context.Context, volume csirecord.ID, view string) (csihostapi.StatusResult, error) {
	if view == "" {
		return h.staged().Status(ctx, volume, view)
	}
	b, err := h.of(view)
	if err != nil {
		return csihostapi.StatusResult{}, err
	}
	return b.Status(ctx, volume, view)
}

// Stage implements csihostapi.Backend.
func (h *Host) Stage(ctx context.Context, r csirecord.StageRequest) (csihostapi.StageResult, error) {
	b, err := h.of(r.View)
	if err != nil {
		return csihostapi.StageResult{}, err
	}
	return b.Stage(ctx, r)
}

// Unstage implements csihostapi.Backend.
func (h *Host) Unstage(ctx context.Context, r csirecord.StageRef, a csirecord.Authority) error {
	b, err := h.of(r.View)
	if err != nil {
		return err
	}
	return b.Unstage(ctx, r, a)
}

// Publish implements csihostapi.Backend.
func (h *Host) Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error) {
	b, err := h.of(r.View)
	if err != nil {
		return 0, err
	}
	return b.Publish(ctx, r)
}

// Unpublish implements csihostapi.Backend.
func (h *Host) Unpublish(ctx context.Context, r csirecord.PublishRequest, publication uint64) error {
	b, err := h.of(r.View)
	if err != nil {
		return err
	}
	return b.Unpublish(ctx, r, publication)
}

// Claim implements csihostapi.Backend.
func (h *Host) Claim(ctx context.Context, volume csirecord.ID) (csirecord.Claim, error) {
	return h.staged().Claim(ctx, volume)
}

// Run settles every view until ctx ends.
func (h *Host) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, b := range h.order[1:] {
		wg.Add(1)
		go func(b *Backend) {
			defer wg.Done()
			b.Run(ctx)
		}(b)
	}
	h.order[0].Run(ctx)
	wg.Wait()
}

// ClaimIO is the staged view's, if that stage got IO because of its claim.
func (h *Host) ClaimIO() (uint64, bool) { return h.staged().ClaimIO() }

// GuestRefused reports that any view refused the last Stage for its guest.
func (h *Host) GuestRefused() bool {
	for _, b := range h.order {
		if b.GuestRefused() {
			return true
		}
	}
	return false
}

// Provision makes the volume's first claim.
func (h *Host) Provision(ctx context.Context) (csirecord.Claim, bool, error) {
	return h.order[0].Provision(ctx)
}

// EndRefused ends the refused stage on the view that holds it.
func (h *Host) EndRefused(ctx context.Context, stage uint64, alone bool) error {
	return h.staged().EndRefused(ctx, stage, alone)
}

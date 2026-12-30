package fencehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

// inventory implements fencebroker.Collateral by the word of the test: what it said of the members, in the launches that this
// host started.
type inventory struct{ *Host }

func (i inventory) evidence() string {
	sum := sha256.Sum256(fmt.Append(nil, i.cfg.Members))
	return fmt.Sprintf("members-of-the-test:%x", sum[:8])
}

// look locks nothing that a start holds: Start asks the broker while it has the VM, and the broker asks here.
func (i inventory) look(g *guest) (codec.Target, error) {
	if !g.mu.TryLock() {
		return codec.Target{}, fmt.Errorf("fencehost: %s is being started", g.member.VM)
	}
	defer g.mu.Unlock()
	return g.target(), nil
}

func (i inventory) Roles(_ context.Context, _ codec.Allowlist, t codec.EnrolledTarget, r codec.Request) (fencebroker.Found, error) {
	g, err := i.guest(func(g *guest) bool { return g.id == t.VM })
	if err != nil {
		return fencebroker.Found{}, err
	}
	now, err := i.look(g)
	if err != nil {
		return fencebroker.Found{}, err
	}
	if now != r.Target {
		return fencebroker.Found{}, fmt.Errorf("fencehost: %s was looked at in launch %v", g.member.VM, now.Launch.Launch)
	}
	return fencebroker.Found{Roles: slices.Clone(g.member.Roles), Evidence: i.evidence()}, nil
}

func (i inventory) Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) (out []codec.GuestViews, _ string, _ error) {
	for _, g := range i.guests {
		now, err := i.look(g)
		if err != nil {
			return nil, "", err
		}
		v := codec.GuestViews{Target: now}
		for _, r := range g.member.Roles {
			if r.Kind == fencebroker.RoleMount {
				v.Views = append(v.Views, r.Subject)
			}
		}
		slices.SortFunc(v.Views, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
		out = append(out, v)
	}
	return out, i.evidence(), nil
}

// authorizer implements fencebroker.Authorizer: one approval is for one request, whatever the broker process.
type authorizer struct{ *Host }

func (a authorizer) Authorize(_ context.Context, r codec.Request) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := r.Authorization.SHA256
	p, ok := a.approved[d]
	if !ok || p.Run != r.Run || p.Attempt != r.Recovery || p.Target != r.Target {
		return "", fmt.Errorf("fencehost: nobody approved this stop by the paper %x", d[:8])
	}
	if p.nonce != (record.Hash{}) && p.nonce != r.Nonce {
		return "", fmt.Errorf("fencehost: the paper %x was used by another request", d[:8])
	}
	p.nonce = r.Nonce
	return fmt.Sprintf("approval-of-the-test:%x", d[:8]), nil
}

// Client is a client of the broker in this very process.
func (h *Host) Client() exclusion.Broker { return client{h} }

type client struct{ h *Host }

func (c client) Submit(ctx context.Context, request []byte) (exclusion.Result, error) {
	b, err := c.h.Broker()
	if err != nil {
		return exclusion.Result{}, err
	}
	r, err := b.Submit(ctx, request)
	if err != nil {
		return exclusion.Result{}, err
	}
	return exclusion.Result{Attestation: r.Attestation, Unknown: r.Outcome == fencebroker.Unknown, Reason: r.Reason}, nil
}

func (c client) RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error) {
	b, err := c.h.Broker()
	if err != nil {
		return nil, err
	}
	raw, err := b.RecordedStop(ctx, q)
	if errors.Is(err, fencebroker.ErrNotFound) {
		err = fmt.Errorf("%w: %w", exclusion.ErrNotStopped, err)
	}
	return raw, err
}

func (c client) Current(_ context.Context, vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	b, err := c.h.Broker()
	if err != nil {
		return err
	}
	return b.Current(vm, l, g)
}

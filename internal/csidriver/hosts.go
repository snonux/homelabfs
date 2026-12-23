//go:build linux

package csidriver

import (
	"context"
	"errors"
	"maps"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Hosts is a Host that has one API for each volume. The volume alone chooses it:
// no API is asked for a volume that is not there, as none would serve it.
type Hosts struct{ by map[csirecord.ID]Host }

// NewHosts makes one of the API of each volume.
func NewHosts(by map[csirecord.ID]Host) (*Hosts, error) {
	if len(by) == 0 {
		return nil, errors.New("csidriver: no volume has a host API")
	}
	for v, h := range by {
		if !v.Valid() || h == nil {
			return nil, errors.New("csidriver: a volume or its host API is missing")
		}
	}
	return &Hosts{maps.Clone(by)}, nil
}

func (h *Hosts) of(volume csirecord.ID) (Host, error) {
	if one := h.by[volume]; one != nil {
		return one, nil
	}
	return nil, &csihostapi.Error{Code: csihostapi.CodeDenied, Reason: csihostapi.ReasonViewNotAllowed}
}

// Status implements Host.
func (h *Hosts) Status(ctx context.Context, volume csirecord.ID, view string) (csihostapi.StatusResult, error) {
	one, err := h.of(volume)
	if err != nil {
		return csihostapi.StatusResult{}, err
	}
	return one.Status(ctx, volume, view)
}

// Stage implements Host.
func (h *Hosts) Stage(ctx context.Context, r csirecord.StageRequest) (csihostapi.StageResult, error) {
	one, err := h.of(r.Volume)
	if err != nil {
		return csihostapi.StageResult{}, err
	}
	return one.Stage(ctx, r)
}

// Unstage implements Host.
func (h *Hosts) Unstage(ctx context.Context, r csihostapi.UnstageRequest) error {
	one, err := h.of(r.Volume)
	if err != nil {
		return err
	}
	return one.Unstage(ctx, r)
}

// Publish implements Host.
func (h *Hosts) Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error) {
	one, err := h.of(r.Volume)
	if err != nil {
		return 0, err
	}
	return one.Publish(ctx, r)
}

// Unpublish implements Host.
func (h *Hosts) Unpublish(ctx context.Context, r csihostapi.UnpublishRequest) error {
	one, err := h.of(r.Volume)
	if err != nil {
		return err
	}
	return one.Unpublish(ctx, r)
}

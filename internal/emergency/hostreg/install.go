package hostreg

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Installed is the enrolled registry of one daemon lifetime, opened
// read-only, with the binding it was opened from.
type Installed struct {
	Binding     Binding
	Registry    *registry.Registry
	host, audit *vfs.OS
}

// Open opens the registry the binding names and verifies it without
// writing: the host and audit stores on the OS backend, no signer and no
// approval verifier. The caller has checked the directories (CheckDirs).
// A registry that was never enrolled is registry.ErrNotEnrolled and lost
// continuity is registry.ErrContinuity; both refuse the start. A pending
// publish opens, and stays pending: Open never reconciles. policy may be
// nil; previews then refuse (coordination unreadable).
func Open(ctx context.Context, b Binding, policy registry.PolicyReader) (_ *Installed, retErr error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	cfg, err := b.config()
	if err != nil {
		return nil, err
	}
	in := &Installed{Binding: b}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, in.Close())
		}
	}()
	if in.host, err = vfs.NewOS(ctx, b.HostStore); err != nil {
		return nil, err
	}
	if in.audit, err = vfs.NewOS(ctx, b.AuditStore); err != nil {
		return nil, err
	}
	cfg.Host, cfg.Audit, cfg.Policy = registry.NewVFSStore(in.host), registry.NewVFSStore(in.audit), policy
	if in.Registry, err = registry.Open(ctx, cfg); err != nil {
		return nil, err
	}
	return in, nil
}

// Close releases the two store roots.
func (in *Installed) Close() error {
	if in == nil {
		return nil
	}
	var err error
	if in.host != nil {
		err = errors.Join(err, in.host.Close())
		in.host = nil
	}
	if in.audit != nil {
		err = errors.Join(err, in.audit.Close())
		in.audit = nil
	}
	return err
}

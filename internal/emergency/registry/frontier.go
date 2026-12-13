package registry

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// signFrontier builds the frontier that publishes c: ordinal equal to the
// control revision (both start at 1 and advance by one per publish), the
// previous frontier, the namespace frontier and the guard state, signed
// with the enrolled broker key over HFS-FRONTIER-2 (l.666-669).
func (r *Registry) signFrontier(prev *view, c em.Control, ref em.ObjectRef, g Guard) (em.RegistryFrontier, []byte, em.ObjectRef, error) {
	f := em.RegistryFrontier{Registry: r.cfg.Registry, Cluster: r.cfg.Cluster, Run: r.cfg.Run,
		Ordinal: c.Revision, Control: ref, Revision: c.Revision, NamespaceSerial: c.NamespaceSerial,
		NamespaceBars: c.NamespaceBars, DenyV1: c.DenyV1, GuardRevision: g.Revision, GuardSHA256: g.SHA256,
		HostBoot: r.cfg.HostBoot, KeyID: r.cfg.KeyID}
	if prev != nil {
		pref := prev.frontierRef
		f.Previous = &pref
	}
	input, err := em.FrontierSigningInput(f, r.cfg.Minor)
	if err != nil {
		return f, nil, em.ObjectRef{}, err
	}
	copy(f.Signature[:], ed25519.Sign(r.cfg.Signer, input))
	b, err := em.EncodeRegistryFrontierObject(f, r.cfg.Minor)
	if err != nil {
		return f, nil, em.ObjectRef{}, err
	}
	fref, err := ObjectRefOf(b)
	return f, b, fref, err
}

func continuity(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrContinuity}, args...)...)
}

// load reads both pointers and verifies them against each other. It returns
// the state the frontier names and whether CURRENT still names its exact
// predecessor (a pending publish). Every other disagreement is lost
// continuity: a restored or missing witness never lowers the frontier.
func (r *Registry) load(ctx context.Context) (view, bool, error) {
	fptr, ferr := r.cfg.Audit.ReadPointer(ctx, FrontierName)
	cptr, cerr := r.cfg.Host.ReadPointer(ctx, CurrentName)
	fMissing, cMissing := errors.Is(ferr, ErrNotFound), errors.Is(cerr, ErrNotFound)
	switch {
	case ferr != nil && !fMissing:
		return view{}, false, ferr
	case cerr != nil && !cMissing:
		return view{}, false, cerr
	case fMissing && cMissing:
		return view{}, false, ErrNotEnrolled
	case fMissing:
		return view{}, false, continuity("audit frontier missing")
	}
	v, err := r.loadFrontier(ctx, fptr)
	if err != nil {
		return view{}, false, err
	}
	if cMissing {
		if v.frontier.Ordinal == 1 {
			return v, true, nil // enrollment stopped before CURRENT
		}
		return view{}, false, continuity("host CURRENT missing at frontier %d", v.frontier.Ordinal)
	}
	cref, err := em.DecodePointer(cptr, em.KindControl)
	if err != nil {
		return view{}, false, continuity("host CURRENT unreadable: %v", err)
	}
	if cref == v.ref {
		return v, false, nil
	}
	if v.control.Previous != nil && *v.control.Previous == cref {
		return v, true, nil
	}
	return view{}, false, continuity("host CURRENT is not frontier %d or its predecessor", v.frontier.Ordinal)
}

// loadFrontier resolves the frontier pointer, verifies the signed frontier,
// the control it publishes and one step of the frontier chain.
func (r *Registry) loadFrontier(ctx context.Context, ptr []byte) (view, error) {
	fref, err := em.DecodePointer(ptr, em.KindRegistryFrontier)
	if err != nil {
		return view{}, continuity("audit FRONTIER unreadable: %v", err)
	}
	f, err := r.readFrontier(ctx, fref)
	if err != nil {
		return view{}, err
	}
	b, err := r.cfg.Host.ReadObject(ctx, f.Control)
	if err != nil {
		return view{}, continuity("control of frontier %d: %v", f.Ordinal, err)
	}
	c, err := em.DecodeControlObject(b, r.cfg.Minor)
	if err != nil {
		return view{}, continuity("control of frontier %d: %v", f.Ordinal, err)
	}
	if err := em.CheckFrontierControl(f, c, f.Control, r.cfg.Minor); err != nil || f.Ordinal != c.Revision {
		return view{}, continuity("frontier %d does not publish its control: %v", f.Ordinal, err)
	}
	if err := r.checkChain(ctx, f, c); err != nil {
		return view{}, err
	}
	return view{control: c, ref: f.Control, frontier: f, frontierRef: fref}, nil
}

// readFrontier reads one frontier object and verifies its enrollment
// identity and signature.
func (r *Registry) readFrontier(ctx context.Context, ref em.ObjectRef) (em.RegistryFrontier, error) {
	b, err := r.cfg.Audit.ReadObject(ctx, ref)
	if err != nil {
		return em.RegistryFrontier{}, continuity("frontier object: %v", err)
	}
	f, err := em.DecodeRegistryFrontierObject(b, r.cfg.Minor)
	if err != nil {
		return em.RegistryFrontier{}, continuity("frontier object: %v", err)
	}
	if f.Registry != r.cfg.Registry || f.Cluster != r.cfg.Cluster || f.Run != r.cfg.Run || f.KeyID != r.cfg.KeyID {
		return em.RegistryFrontier{}, continuity("frontier of another enrollment")
	}
	input, err := em.FrontierSigningInput(f, r.cfg.Minor)
	if err != nil || !ed25519.Verify(r.cfg.PublicKey, input, f.Signature[:]) {
		return em.RegistryFrontier{}, continuity("frontier %d signature", f.Ordinal)
	}
	return f, nil
}

// checkChain verifies that the previous frontier exists, is signed, is
// exactly one ordinal lower, published the control's predecessor and had a
// guard revision no higher.
func (r *Registry) checkChain(ctx context.Context, f em.RegistryFrontier, c em.Control) error {
	if f.Previous == nil {
		return nil
	}
	p, err := r.readFrontier(ctx, *f.Previous)
	if err != nil {
		return err
	}
	if p.Ordinal+1 != f.Ordinal || c.Previous == nil || *c.Previous != p.Control || p.GuardRevision > f.GuardRevision {
		return continuity("frontier %d does not extend frontier %d", f.Ordinal, p.Ordinal)
	}
	return nil
}

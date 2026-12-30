package recovery

import (
	"context"
	"crypto/sha256"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// InstallPlan binds the prior submission to the seals in submission order,
// resends in reply order and DECLINEs in the order install will append them.
// Each digest covers the concatenated fixed-size frame SHA-256s. A saved
// plan conveys neither permission to install nor proof of completion.
type InstallPlan struct {
	Reports                                 ReportIntent
	Seals, Resend, Declines                 int
	SealDigest, ResendDigest, DeclineDigest record.Hash
}

func (m *Machine) planInstall(ctx context.Context) error {
	olds := m.olds()
	reports, err := m.reportPlan(olds)
	if err != nil {
		return err
	}
	if len(olds) != len(m.seals) {
		return errors.New("recovery: incomplete seals")
	}
	p := InstallPlan{Reports: reports, Seals: len(m.seals), Resend: len(m.resend)}
	seals, resend, declines := sha256.New(), sha256.New(), sha256.New()
	for i, s := range m.seals {
		if s.payload.Old != olds[i] || sha256.Sum256(s.raw) != s.ref.SHA256 {
			return errors.New("recovery: seal order or bytes changed")
		}
		seals.Write(s.ref.SHA256[:])
	}
	for _, f := range m.resend {
		if sha256.Sum256(f.Raw) != f.Ref.SHA256 {
			return errors.New("recovery: resend bytes changed")
		}
		resend.Write(f.Ref.SHA256[:])
	}
	appendices, err := m.declines()
	if err != nil {
		return err
	}
	for _, scan := range m.scans {
		for _, raw := range appendices[scan.Stream] {
			h := sha256.Sum256(raw)
			declines.Write(h[:])
			// A fragment in front of its DECLINE is part of that one, and of the digest.
			if ref, err := record.NormalReference(raw); err != nil {
				return err
			} else if ref.Kind == record.NormalChoiceKind {
				p.Declines++
			}
		}
	}
	copy(p.SealDigest[:], seals.Sum(nil))
	copy(p.ResendDigest[:], resend.Sum(nil))
	copy(p.DeclineDigest[:], declines.Sum(nil))
	return m.cfg.SaveInstallPlan(ctx, p)
}

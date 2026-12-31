package rollback

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

// Summary is what the operator reads before the approval.
type Summary struct {
	Confirm                    string // what has to be typed
	Closure, Volume, Set       record.UUID
	SetDigest                  string
	Cut                        uint64 // the last slot that stays
	Slots                      uint64 // that are lost, at most: the sum over Tops
	Tops                       []Top
	Streams                    []record.LossSuffix
	Ends                       []record.Hash // the authorities
	Directories                []Directory
	Fenced                     []record.Launch // ended by an earlier takeover, and their directory is lost
	Supersedes                 []record.UUID
	Transition, Generation     record.UUID
	Epoch                      uint64
	Launches                   [3]record.Launch
	View                       record.Hash
	PlanSHA256, EvidenceSHA256 string
}

// Summarize holds the three papers of a plan to each other and says what they say.
func Summarize(p Planned) (Summary, error) {
	var s Summary
	plan, err := loss.DecodePlan(p.Plan)
	if err != nil {
		return s, err
	}
	if plan.Terms != sum(p.Terms) || plan.Evidence != admin.RecoveryEvidenceDigest(p.Evidence) {
		return s, fmt.Errorf("rollback: %w: the plan is for other terms or another evidence report", fsapi.Stale)
	}
	g, err := DecodeAgreed(p.Terms)
	if err != nil {
		return s, err
	}
	report, err := admin.DecodeRecoveryEvidence(p.Evidence)
	if err != nil {
		return s, err
	}
	artifact, slots, err := loss.RestoreOffer(report, plan)
	if err != nil {
		return s, err
	}
	if plan.Transition != g.Terms.Transition || plan.A != g.Terms.Launches[0] || plan.B != g.Terms.Launches[1] || plan.RegistryRevision != g.Terms.RegistryRevision || len(plan.Cuts) != 1 {
		return s, fmt.Errorf("rollback: %w: the plan and its terms name different things", fsapi.Stale)
	}
	total := uint64(0)
	for _, t := range g.Tops {
		total += t.Lost
	}
	if total != slots {
		return s, fmt.Errorf("rollback: %w: the terms give up %d slots, and the evidence report %d", fsapi.Stale, total, slots)
	}
	digest, cut := hexOf(sum(p.Plan)), plan.Cuts[0]
	return Summary{Confirm: admin.LossActionConfirmText(admin.ActionRestoreBaseline, plan.Closure.String(), digest) + word(g.Directories), Fenced: g.Fenced, Closure: plan.Closure, Volume: cut.Volume, Set: g.Set, SetDigest: artifact,
		Cut: cut.Selected.Slot.Serial, Slots: slots, Tops: g.Tops, Streams: plan.Suffixes, Ends: plan.Predecessors, Directories: g.Directories, Supersedes: g.Supersedes, Transition: plan.Transition,
		Generation: g.Terms.Generation, Epoch: g.Terms.Epoch, Launches: g.Terms.Launches, View: g.Terms.View, PlanSHA256: digest, EvidenceSHA256: hexOf(plan.Evidence)}, nil
}

// Approve gives the token for exactly this plan, if confirm is what Summarize wants typed.
func Approve(p Planned, confirm string, approver admin.Peer, nonce [32]byte) ([]byte, error) {
	s, err := Summarize(p)
	if err != nil {
		return nil, err
	}
	text, ok := strings.CutSuffix(confirm, word(s.Directories))
	if !ok {
		return nil, fmt.Errorf("rollback: %w: the plan gives up a directory without a proof. It wants exactly %q", fsapi.Invalid, s.Confirm)
	}
	return loss.ApproveAction(admin.ActionRestoreBaseline, p.Plan, text, approver, nonce, s.Slots)
}

// word is what the operator types beside the usual text if a directory is gone. No program can show that, so nobody shall approve it by habit.
func word(all []Directory) string {
	for _, d := range all {
		if d.gone() { // MakePlan takes one node
			return " and the disk of " + d.Node.String() + " is gone"
		}
	}
	return ""
}

// Save writes the papers into dir, which must not be there. The plan is the last one, so a directory that has it is whole.
func (p Planned) Save(ctx context.Context, dir string) (retErr error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("rollback: %q is no clean absolute path", dir)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	f, err := openFolder(ctx, dir, false)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.close()) }()
	for _, x := range []struct {
		name string
		raw  []byte
	}{{TermsFile, p.Terms}, {EvidenceFile, p.Evidence}, {PlanFile, p.Plan}} {
		if err := f.put(ctx, x.name, x.raw); err != nil {
			return err
		}
	}
	return syncNames(filepath.Dir(dir))
}

// LoadPlanned reads what Save wrote.
func LoadPlanned(dir string) (p Planned, err error) {
	for _, x := range []struct {
		name string
		to   *[]byte
	}{{PlanFile, &p.Plan}, {TermsFile, &p.Terms}, {EvidenceFile, &p.Evidence}} {
		if *x.to, err = ReadFile(filepath.Join(dir, x.name), maxPaper); err != nil {
			return p, err
		}
	}
	return p, nil
}

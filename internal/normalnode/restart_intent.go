package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// restartIntent records one attempted exclusion per closure and lifetime.
// A matching retry syncs again. Neither this intent nor its absence proves
// a peer revoked anything. There is no completion record or automatic resume.
type restartIntent struct {
	node             *Node
	prior, successor record.Launch
	authority        record.Hash
	closure, attempt record.UUID
}

func (r restartIntent) Intent(ctx context.Context, closure record.UUID, phase recovery.Phase) error {
	if phase != recovery.Excluding || closure != r.closure || !r.attempt.Valid() {
		return fmt.Errorf("normalnode: unsupported restart intent %v for %v", phase, closure)
	}
	return r.record(ctx, nil, "", nil)
}

func (r restartIntent) saveExclusion(ctx context.Context, hash record.Hash, raw []byte) error {
	return r.withProof(ctx, hash, raw, nil)
}

func (r restartIntent) saveReports(ctx context.Context, plan recovery.ReportIntent) error {
	if plan.Attempt != r.attempt || plan.Closure != r.closure || plan.Authority != r.authority || plan.Count < 1 {
		return errors.New("normalnode: inconsistent restart report intent")
	}
	return r.withProof(ctx, plan.Exclusion, plan.Attestation, &restartPlan{reports: plan})
}

type restartPlan struct {
	reports    recovery.ReportIntent
	install    *recovery.InstallPlan
	verifyOnly bool // a previously saved plan cannot be recreated from memory
}

func (r restartIntent) saveInstallPlan(ctx context.Context, plan recovery.InstallPlan) error {
	return r.installPlan(ctx, plan, false)
}

func (r restartIntent) installPlan(ctx context.Context, plan recovery.InstallPlan, verifyOnly bool) error {
	p := plan.Reports
	if p.Attempt != r.attempt || p.Closure != r.closure || p.Authority != r.authority ||
		plan.Seals < 1 || plan.Seals > p.Count || plan.Resend < 0 || plan.Resend%2 != 0 || plan.Declines < 0 {
		return errors.New("normalnode: inconsistent restart installation plan")
	}
	return r.withProof(ctx, p.Exclusion, p.Attestation, &restartPlan{reports: p, install: &plan, verifyOnly: verifyOnly})
}

func (r restartIntent) withProof(ctx context.Context, hash record.Hash, raw []byte, plan *restartPlan) error {
	proof, err := segment.DecodeExclusionAttestation(raw)
	if err != nil {
		return err
	}
	self := r.node.Identity()
	if proof.Cluster != self.Cluster || proof.Old != r.prior || proof.Successor != r.successor ||
		proof.Successor.Node != self.Node || proof.Successor.Incarnation != self.Incarnation || sha256.Sum256(raw) != hash {
		return errors.New("normalnode: inconsistent restart exclusion proof")
	}
	name := "restart-proof-v1-" + r.closure.String() + "-" + r.attempt.String() + "-" + hex.EncodeToString(hash[:])
	return r.record(ctx, raw, name, plan)
}

// Keep the lifetime lock through both file and parent sync. Saving proof
// requires the original intent still present and unchanged.
func (r restartIntent) record(ctx context.Context, proof []byte, proofName string, plan *restartPlan) error {
	r.node.mu.Lock()
	defer r.node.mu.Unlock()
	if r.node.closed {
		return ErrNotReady
	}
	self := r.node.Identity()
	fields := map[string]string{
		"format": "1", "phase": recovery.Excluding.String(), "attempt": r.attempt.String(), "closure": r.closure.String(),
		"cluster": self.Cluster.String(), "node": self.Node.String(), "authority": hex.EncodeToString(r.authority[:]),
		"previous": r.prior.Incarnation.String(), "successor": r.successor.Incarnation.String(),
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	disk, err := vfs.NewOS(ctx, r.node.formation.control)
	if err != nil {
		return err
	}
	name := "restart-excluding-v1-" + self.Incarnation.String() + "-" + r.closure.String() + ".json"
	data = append(data, '\n')
	if proofName == "" {
		err = saveIntent(ctx, disk, name, data)
	} else if err = verifyIntent(ctx, disk, name, data); err == nil {
		if plan == nil {
			err = saveIntent(ctx, disk, proofName, proof)
		} else if err = verifyIntent(ctx, disk, proofName, proof); err == nil {
			err = plan.save(ctx, disk, fields)
		}
	}
	return errors.Join(err, disk.Close(), ctx.Err())
}

func (p restartPlan) save(ctx context.Context, disk vfs.FS, fields map[string]string) error {
	plan := p.reports
	fields["phase"] = recovery.Reconciling.String()
	fields["proof"] = hex.EncodeToString(plan.Exclusion[:])
	fields["reports"] = strconv.Itoa(plan.Count)
	fields["digest"] = hex.EncodeToString(plan.Digest[:])
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	suffix := plan.Attempt.String() + "-" + plan.Closure.String() + ".json"
	name := "restart-reconciling-v1-" + suffix
	data = append(data, '\n')
	if p.install == nil {
		return saveIntent(ctx, disk, name, data)
	}
	if err := verifyIntent(ctx, disk, name, data); err != nil {
		return err
	}
	i := p.install
	fields["phase"] = recovery.Installing.String()
	fields["seals"] = strconv.Itoa(i.Seals)
	fields["resend"] = strconv.Itoa(i.Resend)
	fields["declines"] = strconv.Itoa(i.Declines)
	fields["seal_digest"] = hex.EncodeToString(i.SealDigest[:])
	fields["resend_digest"] = hex.EncodeToString(i.ResendDigest[:])
	fields["decline_digest"] = hex.EncodeToString(i.DeclineDigest[:])
	data, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	name = "restart-install-plan-v1-" + suffix
	data = append(data, '\n')
	if p.verifyOnly {
		return syncIntent(ctx, disk, name, data)
	}
	return saveIntent(ctx, disk, name, data)
}

// Use an exclusive file directly in the private control directory. A short
// record blocks this attempt. Preserve the bytes for inspection.
func saveIntent(ctx context.Context, d vfs.FS, name string, data []byte) error {
	f, err := d.Open(ctx, name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	switch {
	case err == nil:
		n, writeErr := f.WriteAt(ctx, data, 0)
		if writeErr == nil && n != len(data) {
			writeErr = io.ErrShortWrite
		}
		if err = errors.Join(writeErr, f.Sync(ctx), f.Close()); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrExist):
		return err
	}
	return syncIntent(ctx, d, name, data)
}

// syncIntent never creates a missing record. Verify and sync the private
// file and its parent again before consuming a previously saved plan.
func syncIntent(ctx context.Context, d vfs.FS, name string, data []byte) error {
	if err := verifyIntent(ctx, d, name, data); err != nil {
		return err
	}
	return d.SyncDir(ctx, ".")
}

func verifyIntent(ctx context.Context, d vfs.FS, name string, want []byte) (retErr error) {
	f, err := d.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	statter, ok := f.(vfs.Statter)
	if !ok {
		return errors.New("normalnode: missing intent metadata")
	}
	st, err := statter.Stat(ctx)
	if err != nil {
		return err
	}
	if st.Mode != 0600 || st.UID != uint32(os.Geteuid()) || st.Links != 1 || st.Size != int64(len(want)) {
		return fmt.Errorf("normalnode: invalid private restart intent %s", name)
	}
	buf := make([]byte, len(want))
	n, err := f.ReadAt(ctx, buf, 0)
	if err != nil {
		return err
	}
	if n != len(want) || !bytes.Equal(buf, want) {
		return fmt.Errorf("normalnode: conflicting restart intent %s", name)
	}
	return f.Sync(ctx)
}

// replicaPlan consumes a single successful plan write. Verify every
// predecessor record and resync the identical plan at the intent boundary.
type replicaPlan struct {
	restartIntent
	pending  *recovery.InstallPlan
	consumed *recovery.InstallPlan
	activate func(context.Context, record.Launch, func() error) error
	saved    bool // stays true after consumption, including on a failed step
}

// declines is how many writes the first restart may end without effect: the one that a lab
// mount's C left open.
func (p *replicaPlan) declines() int {
	if c := p.node.Client(); c != nil && c.restarts {
		return 1
	}
	return 0
}

func (p *replicaPlan) save(ctx context.Context, plan recovery.InstallPlan) error {
	p.pending, p.consumed = nil, nil
	if plan.Reports.Count != 1 || plan.Seals != 1 || plan.Resend != 0 || plan.Declines > p.declines() {
		return ErrNotReady
	}
	if err := p.installPlan(ctx, plan, p.saved); err != nil {
		return err
	}
	p.saved = true
	p.pending = &plan
	return nil
}

func (p *replicaPlan) Intent(ctx context.Context, closure record.UUID, phase recovery.Phase) error {
	if phase != recovery.Installing {
		return p.restartIntent.Intent(ctx, closure, phase)
	}
	plan := p.pending
	p.pending, p.consumed = nil, nil
	if plan == nil || closure != p.closure {
		return ErrNotReady
	}
	if err := p.installPlan(ctx, *plan, true); err != nil {
		return err
	}
	p.consumed = plan
	return nil
}

// Register runs after the report append. Only the consumed intent can
// support activation. Never repeat an activation with an uncertain outcome.
func (p *replicaPlan) Register(ctx context.Context, next record.Launch) error {
	plan := p.consumed
	p.consumed = nil
	if plan == nil || p.activate == nil || next != p.successor {
		return ErrNotReady
	}
	return p.activate(ctx, next, func() error {
		return p.installPlan(ctx, *plan, true)
	})
}

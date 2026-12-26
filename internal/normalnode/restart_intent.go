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
	return r.withProof(ctx, plan.Exclusion, plan.Attestation, &plan)
}

func (r restartIntent) withProof(ctx context.Context, hash record.Hash, raw []byte, plan *recovery.ReportIntent) error {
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
func (r restartIntent) record(ctx context.Context, proof []byte, proofName string, plan *recovery.ReportIntent) error {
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
			err = savePlan(ctx, disk, fields, *plan)
		}
	}
	return errors.Join(err, disk.Close(), ctx.Err())
}

func savePlan(ctx context.Context, disk vfs.FS, fields map[string]string, plan recovery.ReportIntent) error {
	fields["phase"] = recovery.Reconciling.String()
	fields["proof"] = hex.EncodeToString(plan.Exclusion[:])
	fields["reports"] = strconv.Itoa(plan.Count)
	fields["digest"] = hex.EncodeToString(plan.Digest[:])
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	name := "restart-reconciling-v1-" + plan.Attempt.String() + "-" + plan.Closure.String() + ".json"
	return saveIntent(ctx, disk, name, append(data, '\n'))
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

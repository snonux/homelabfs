package normalnode

import (
	"context"
	"errors"
	"fmt"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

func TestReplicaReceivesClaimArtifacts(t *testing.T) {
	ctx := t.Context()
	w, b, disk, stream, through := review4m5PinWorld(t, 5740)
	a := w.authority
	m, data, err := closurestore.ReadCurrent(ctx, w.disk, a.Cluster, a.Closure)
	if err != nil {
		t.Fatal(err)
	}
	base, err := baseline.Decode(m, data)
	if err != nil || !base.Ranged() {
		t.Fatalf("want a checkpoint with separate claim artifacts: %v", err)
	}
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, disk)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, through)
	h, _, err := storeHolder(ctx, w.disk, a)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	c.holders = []receiver.StageSource{h}
	if err := driveReplicaResync(ctx, c); err != nil {
		t.Fatal(err)
	}
	v := a.Volumes[0]
	root := fmt.Sprintf("%s/root-%x/", receiver.GatedDirectory(a.Cluster, v.Volume, v.Generation), h.Checkpoint())
	for _, rr := range base.Ranges {
		if !exists(disk, root+rr.Artifact.Name) {
			t.Fatalf("installed a checkpoint without %s", rr)
		}
		checkInstalledDamage(t, disk, root+rr.Artifact.Name, func() {
			if _, err := closureCuts(ctx, disk, a); err == nil {
				t.Error("credited a cut despite damaged claims")
			}
		})
	}
}

// A second policy with the same cuts but another checkpoint identity
// supersedes the first stage, including its indirect claim directories.
func TestReplicaRetiresClaimArtifacts(t *testing.T) {
	ctx := t.Context()
	f := reviewRoomSetup(t, 5741)
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	a := *f.b.authority
	old, m, ok, err := receiver.InstalledManifest(ctx, f.own, a)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	files := diskFiles(t, f.own)
	data := []byte(files[f.root])
	arts, err := readHolderFiles(ctx, f.own, m, data, func(ref record.ArtifactRef) string {
		return path.Join(path.Dir(f.root), ref.Name)
	})
	if err != nil || len(arts) < 2 {
		t.Fatal("need the baseline and its separate claims", err)
	}
	m.Checkpoint[0] ^= 1
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	h, err := receiver.NewStageHolder(raw, arts)
	if err != nil || h.Checkpoint() == old {
		t.Fatal(err)
	}
	f.rs.Policy = successorPolicyForClaimTest(t, f.rs.Policy, h.Checkpoint())
	f.rs.Holders = []receiver.StageSource{h}
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	stats, err := f.r.RetireResync(ctx)
	if err != nil || stats.Stages != 1 || len(stats.Kept) != 0 || exists(f.own, f.root) {
		t.Fatalf("retirement %+v: %v", stats, err)
	}
	checkReplicaClaimSource(t, f, h.Checkpoint())
}

func successorPolicyForClaimTest(t *testing.T, policy []byte, d record.Hash) []byte {
	t.Helper()
	prev, err := record.NormalReference(policy)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := record.DecodeNormal(policy)
	if err != nil {
		t.Fatal(err)
	}
	pol := rec.Payload.(record.ReplicaPolicy)
	pol.Previous = &prev
	pol.Serial++
	pol.Checkpoint = &d
	rec.Payload = pol
	rec.Sequence++
	rec.Operation[0] ^= 1
	raw, err := record.EncodeNormal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func checkReplicaClaimSource(t *testing.T, f roomCheckFixture, d record.Hash) {
	t.Helper()
	ctx := t.Context()
	h, m, err := gatedHolder(ctx, f.own, *f.b.authority)
	if err != nil || h == nil || h.Checkpoint() != d {
		t.Fatal("replica cannot serve the surviving checkpoint", err)
	}
	read := func(ctx context.Context, ref record.ArtifactRef) ([]byte, error) {
		req := receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: ref.Name, Count: 1}
		parts, err := h.Fetch(ctx, req)
		if err != nil || len(parts) != 1 || parts[0].Code != receiver.StageOK || uint64(len(parts[0].Data)) != ref.Length {
			return nil, fmt.Errorf("cannot fetch %q in one piece: %v", ref.Name, err)
		}
		return parts[0].Data, nil
	}
	image, err := read(ctx, m.Baseline)
	if err != nil {
		t.Fatal(err)
	}
	base, err := baseline.Decode(m, image)
	if err != nil || !base.Ranged() {
		t.Fatal("want separate claims", err)
	}
	if err := base.ClaimsFrom(read).CheckClaims(ctx, &baseline.Decoded{}); err != nil {
		t.Fatal(err)
	}
}

type directImageOnly struct {
	receiver.StageSource
	image    string
	withheld string
}

func (h *directImageOnly) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if req.Part == receiver.PartChunk && req.Artifact != h.image {
		h.withheld = req.Artifact
		return nil, receiver.ErrNoHolder
	}
	return h.StageSource.Fetch(ctx, req)
}

func TestReplicaWaitsForIndirectClaimBytes(t *testing.T) {
	f := reviewRoomSetup(t, 5742)
	ctx := t.Context()
	filter := &directImageOnly{StageSource: f.rs.Holders[0], image: path.Base(f.root)}
	rs := f.rs
	rs.Holders = []receiver.StageSource{filter}
	if _, err := f.r.AdvanceResync(ctx, rs); !errors.Is(err, receiver.ErrNoHolder) || filter.withheld == "" {
		t.Fatalf("withheld %q: %v", filter.withheld, err)
	}
	if _, held := pinWhy(t, f.b, f.stream, f.through); !held || exists(f.own, f.pointer) || exists(f.own, f.root) {
		t.Fatal("gave credit before receiving all claims")
	}
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	if !exists(f.own, path.Join(path.Dir(f.root), filter.withheld)) || !exists(f.own, f.pointer) {
		t.Fatal("failed to resume with a complete holder")
	}
}

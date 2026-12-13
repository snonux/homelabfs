package exit

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// normalRequired is the PAIR_DURABLE step (exit steps 4-6 up to the
// node-side NORMAL_REQUIRED): rebuild coordination, derive and bind the
// successor authorities in ExitPrepare, install them at A then B with the
// MODE_INSTALL vector, and CAS to NORMAL_REQUIRED.
func (c *Controller) normalRequired(ctx context.Context, at attempt, cur em.Control, ref em.ObjectRef) error {
	exit := at.plan.Transition
	fcb, fcRef, err := c.one(ctx, cur, em.KindFinalCut)
	if err != nil {
		return err
	}
	fc, err := em.DecodeFinalCutObject(fcb, minor)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrReceipt, err)
	}
	cks, ckRefs, err := c.checkpoints(ctx, cur, at.plan)
	if err != nil {
		return err
	}
	rebuilt, auths, err := c.successorAuthorities(ctx, at, fc, cks)
	if err != nil {
		return err
	}
	prep, err := prepare(at, cur, fcRef, rebuilt, auths, cks)
	if err != nil {
		return err
	}
	promises, err := promises(at, rebuilt, auths)
	if err != nil {
		return err
	}
	vector, err := c.install(ctx, at, InstallRequest{Exit: exit, Prepare: prep, Authorities: auths, Promises: promises}, ckRefs)
	if err != nil {
		return err
	}
	prepRef, err := registry.ObjectRefOf(prep)
	if err != nil {
		return err
	}
	return c.cas(ctx, cur, ref, func(n *em.Control) {
		n.Evidence = addRefs(n.Evidence, prepRef)
		n.NormalRequired = vector
	}, [][]byte{prep})
}

// successorAuthorities rebuilds coordination (step 4) and derives the
// successor authority objects (step 5); both outputs are stored once.
func (c *Controller) successorAuthorities(ctx context.Context, at attempt, fc em.FinalCut, cks []em.Checkpoint) (Rebuilt, [][]byte, error) {
	exit := at.plan.Transition
	rebuilt, err := once(ctx, c.cfg.Steps, exit, "lineage", func() (Rebuilt, error) {
		r, err := c.cfg.Lineage.Rebuild(ctx, RebuildRequest{Exit: exit, Plan: at.plan, Controller: at.a, Floors: floors(at.plan, fc)})
		if err != nil {
			return Rebuilt{}, err
		}
		return r, checkRebuilt(at.plan, fc, r)
	})
	if err != nil {
		return Rebuilt{}, nil, err
	}
	auths, err := once(ctx, c.cfg.Steps, exit, "authorities", func() ([][]byte, error) {
		return successors(at, fc, rebuilt, cks)
	})
	return rebuilt, auths, err
}

// checkpoints returns the B checkpoint of every scope closure and its ref,
// in scope order, from the PAIR_DURABLE record.
func (c *Controller) checkpoints(ctx context.Context, cur em.Control, p em.Plan) ([]em.Checkpoint, []em.ObjectRef, error) {
	obs, refs, err := c.evidence(ctx, cur, em.KindCheckpoint)
	if err != nil {
		return nil, nil, err
	}
	out := make([]em.Checkpoint, len(p.Scope.Closures))
	outRefs := make([]em.ObjectRef, len(p.Scope.Closures))
	found := 0
	for j, b := range obs {
		ck, err := em.DecodeCheckpointObject(b, minor)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrReceipt, err)
		}
		for i, k := range p.Scope.Closures {
			if ck.Generation == p.Generation && reflect.DeepEqual(ck.Closure, k) {
				out[i], outRefs[i] = ck, refs[j]
				found++
			}
		}
	}
	if found != len(out) {
		return nil, nil, fmt.Errorf("%w: %d checkpoints for %d closures", ErrReceipt, found, len(out))
	}
	return out, outRefs, nil
}

// floors is, per scope volume, the highest epoch of F's emergency stream
// and of every predecessor normal3 source stream.
func floors(p em.Plan, fc em.FinalCut) []Floor {
	var out []Floor
	for _, pos := range fc.Cut {
		f := Floor{Volume: pos.Volume, Epoch: pos.Epoch}
		for _, h := range p.Predecessors3 {
			if h.Volume != pos.Volume {
				continue
			}
			for _, s := range h.Sources {
				f.Epoch = max(f.Epoch, s.Stream.Epoch)
			}
		}
		out = append(out, f)
	}
	return out
}

// checkRebuilt: a new lineage succeeding exactly the plan's, one reserved
// history per scope volume with a fresh configuration and an epoch above
// every floor (D7).
func checkRebuilt(p em.Plan, fc em.FinalCut, r Rebuilt) error {
	old := p.Coordination.Lineage
	if r.Coordination.Lineage.IsZero() || r.Coordination.Lineage == old || !slices.Equal(r.Coordination.Predecessors, []em.UUID{old}) || r.Revision == 0 {
		return fmt.Errorf("%w: coordination is not a new lineage after %x", ErrSuccessor, old[:4])
	}
	fl := floors(p, fc)
	if len(r.Histories) != len(fl) {
		return fmt.Errorf("%w: %d reserved histories for %d volumes", ErrSuccessor, len(r.Histories), len(fl))
	}
	for i, h := range r.Histories {
		pos := fc.Cut[i]
		if h.Volume != fl[i].Volume || h.Epoch <= fl[i].Epoch || h.Configuration.IsZero() || h.Configuration == pos.Configuration {
			return fmt.Errorf("%w: reserved history of volume %x is not fresh", ErrSuccessor, h.Volume[:4])
		}
	}
	return nil
}

// successors derives one normal3 authority object per scope closure (D7):
// the rebuilt lineage and revision, the emergency generation and closure,
// the closure manifest of the B checkpoint, S = Plan.origins (barred nodes
// included), R = Plan.members, the reserved histories, A and B as the
// receipt launches without the launch UUID, and the fence lineage.
func successors(at attempt, fc em.FinalCut, r Rebuilt, cks []em.Checkpoint) ([][]byte, error) {
	var out [][]byte
	for i, k := range at.plan.Scope.Closures {
		a := record.NormalAuthority{
			Cluster: record.UUID(at.plan.Cluster), Registry: record.UUID(r.Coordination.Lineage), RegistryRevision: r.Revision,
			RecoveryGeneration: record.UUID(at.plan.Generation), Closure: record.UUID(k.Closure),
			ManifestVersion: cks[i].Visibility.Affinity.ManifestVersion, ManifestSHA256: record.Hash(cks[i].Visibility.Affinity.ManifestSHA256),
			Admitted: uuids(at.plan.Origins), Sequencer: rlaunch(at.a), OwnerPartner: rlaunch(at.b),
			FenceLineage: fenceLineage(at.plan, k, fc),
		}
		for _, v := range k.Volumes {
			j := slices.IndexFunc(r.Histories, func(h History) bool { return h.Volume == v })
			if j < 0 {
				return nil, fmt.Errorf("%w: no reserved history of volume %x", ErrSuccessor, v[:4])
			}
			h := r.Histories[j]
			a.Volumes = append(a.Volumes, record.NormalVolume{Volume: record.UUID(v), Generation: record.UUID(at.plan.Generation),
				Configuration: record.UUID(h.Configuration), Epoch: h.Epoch, Replicas: uuids(at.plan.Members)})
		}
		if !slices.Contains(at.plan.Members, at.a.Node) || !slices.Contains(at.plan.Members, at.b.Node) {
			return nil, fmt.Errorf("%w: pair outside the placement members", ErrSuccessor)
		}
		b, err := record.EncodeNormalAuthority(a)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		out = append(out, b)
	}
	return out, nil
}

// fenceLineage is the predecessor lineage (the tag-3 fence predecessors of
// the closure's volumes) plus the E2 identity of every FinalCut fence,
// sorted uniquely.
func fenceLineage(p em.Plan, k em.ClosureKey, fc em.FinalCut) []record.Hash {
	var out []record.Hash
	add := func(h [32]byte) {
		if !slices.Contains(out, record.Hash(h)) {
			out = append(out, record.Hash(h))
		}
	}
	for _, f := range p.FencePredecessors {
		if f.Authority.Tag == em.AuthorityNormal3 && slices.Contains(k.Volumes, f.Volume) {
			add(f.Authority.Normal3.SHA256)
		}
	}
	for _, r := range fc.Fences {
		add(r.SHA256)
	}
	slices.SortFunc(out, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) })
	return out
}

func uuids(set []em.UUID) []record.UUID {
	out := make([]record.UUID, len(set))
	for i, u := range set {
		out[i] = record.UUID(u)
	}
	return out
}

func rlaunch(l em.NodeLaunch) record.Launch {
	return record.Launch{Node: record.UUID(l.Node), Incarnation: record.UUID(l.Incarnation)}
}

// successorRefs are the tag-3 refs of the authority objects, one per
// volume, sorted by volume.
func successorRefs(auths [][]byte) ([]em.AuthorityRef, error) {
	var out []em.AuthorityRef
	for _, b := range auths {
		a, err := record.DecodeNormalAuthority(b)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		for _, v := range a.Volumes {
			out = append(out, em.AuthorityRef{Tag: em.AuthorityNormal3, VolumeID: em.UUID(v.Volume),
				Normal3: em.NormalObjectRef{Kind: em.NormalObjectAuthority, Length: uint32(len(b)), SHA256: h}})
		}
	}
	slices.SortFunc(out, func(a, b em.AuthorityRef) int { return compareUUID(a.VolumeID, b.VolumeID) })
	return out, nil
}

// prepare builds the ExitPrepare object (kind 16): the successors, the
// rebuilt coordination, the B visibility of every closure, the exclusion
// set S minus the pair, and the record's grants and revocations.
func prepare(at attempt, cur em.Control, fcRef em.ObjectRef, r Rebuilt, auths [][]byte, cks []em.Checkpoint) ([]byte, error) {
	succ, err := successorRefs(auths)
	if err != nil {
		return nil, err
	}
	e := em.ExitPrepare{Exit: at.plan.Transition, Plan: at.planRef, Final: fcRef, Successors: succ,
		Coordination: r.Coordination, Barred: barredSet(at), Grants: cur.Grants, Revocations: cur.Revocations}
	for _, ck := range cks {
		e.Visibility = append(e.Visibility, ck.Visibility)
	}
	slices.SortFunc(e.Visibility, func(a, b em.Visibility) int { return compareUUID(a.Affinity.Closure, b.Affinity.Closure) })
	b, err := em.EncodeExitPrepareObject(e, minor)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
	}
	return b, nil
}

// promises builds the transition promise InstallLocal binds for each
// closure's successor (decided 2026-12-13 under the owner's delegation, see
// Emergency.md EM16): the exit transition, the closure's tag-3 fence
// predecessor authority, the rebuilt revision, the successor epoch and
// term, and as exclusions the predecessor normal3 selection certificates
// the successor continues. The E2 fences are bound by FenceLineage, since
// normal3 refs never name E2 objects.
func promises(at attempt, r Rebuilt, auths [][]byte) ([]record.TransitionPromise, error) {
	var out []record.TransitionPromise
	for i, k := range at.plan.Scope.Closures {
		a, err := record.DecodeNormalAuthority(auths[i])
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		p := record.TransitionPromise{Transition: record.UUID(at.plan.Transition), RegistryRevision: r.Revision}
		for _, f := range at.plan.FencePredecessors {
			if f.Authority.Tag == em.AuthorityNormal3 && slices.Contains(k.Volumes, f.Volume) {
				p.PredecessorAuthority = record.Hash(f.Authority.Normal3.SHA256)
			}
		}
		for _, v := range a.Volumes {
			p.Epoch = max(p.Epoch, v.Epoch)
		}
		for _, h := range r.Histories {
			if slices.Contains(k.Volumes, h.Volume) {
				p.Term = max(p.Term, h.Term)
			}
		}
		p.Exclusions = certificates(at.plan, k)
		if len(p.Exclusions) == 0 {
			return nil, fmt.Errorf("%w: closure %x has no normal3 predecessor selection", ErrSuccessor, k.Closure[:4])
		}
		out = append(out, p)
	}
	return out, nil
}

// certificates are the closure's predecessor normal3 selection
// certificates, sorted uniquely by canonical encoding.
func certificates(p em.Plan, k em.ClosureKey) []record.NormalRef {
	var out []record.NormalRef
	for _, h := range p.Predecessors3 {
		if h.Selected.Tag == em.CutNormal3 && slices.Contains(k.Volumes, h.Volume) && !slices.Contains(out, h.Selected.Selected.Certificate) {
			out = append(out, h.Selected.Selected.Certificate)
		}
	}
	slices.SortFunc(out, func(a, b record.NormalRef) int {
		x, _ := record.EncodeNormalRef(a)
		y, _ := record.EncodeNormalRef(b)
		return bytes.Compare(x, y)
	})
	return out
}

// barredSet is exactly S minus A's and B's nodes (D7), sorted.
func barredSet(at attempt) []em.UUID {
	out := []em.UUID{}
	for _, o := range at.plan.Origins {
		if o != at.a.Node && o != at.b.Node {
			out = append(out, o)
		}
	}
	return out
}

// install installs the successors at A, which writes the MODE_INSTALL
// vector, then at B with A's vector, and verifies both answers. Each
// verified answer is stored once.
func (c *Controller) install(ctx context.Context, at attempt, req InstallRequest, ckRefs []em.ObjectRef) ([]em.RecordRef, error) {
	exit := at.plan.Transition
	ask := func(to em.NodeLaunch, vector []em.RecordRef) (InstallAnswer, error) {
		r := req
		r.To, r.ModeInstall = to, vector
		ans, err := c.cfg.Pair.Install(ctx, r)
		if err != nil {
			return InstallAnswer{}, err
		}
		return ans, checkAnswer(at.plan, ans, to, ckRefs, vector)
	}
	a, err := once(ctx, c.cfg.Steps, exit, "install/a", func() (InstallAnswer, error) { return ask(at.a, nil) })
	if err != nil {
		return nil, err
	}
	if _, err := once(ctx, c.cfg.Steps, exit, "install/b", func() (InstallAnswer, error) { return ask(at.b, a.ModeInstall) }); err != nil {
		return nil, err
	}
	return a.ModeInstall, nil
}

// checkAnswer: a MODE_INSTALL vector of one emergency owner-stream record
// per scope volume (equal to A's at B), and one receipt per B checkpoint
// at exactly this launch naming every vector record.
func checkAnswer(p em.Plan, ans InstallAnswer, to em.NodeLaunch, cks []em.ObjectRef, want []em.RecordRef) error {
	vols := p.Scope.Volumes()
	if len(ans.ModeInstall) != len(vols) {
		return fmt.Errorf("%w: MODE_INSTALL vector of %d records for %d volumes", ErrInstall, len(ans.ModeInstall), len(vols))
	}
	for _, r := range ans.ModeInstall {
		if r.Encoding != em.EncodingV2 || r.Protection != em.ProtectionEmergency || r.Frame.StreamKind != em.StreamOwner ||
			!vols[r.Frame.Position.Volume] || r.Frame.Position.Generation != p.Generation {
			return fmt.Errorf("%w: MODE_INSTALL record is not an emergency owner frame of a scope volume", ErrInstall)
		}
	}
	if want != nil && !reflect.DeepEqual(ans.ModeInstall, want) {
		return fmt.Errorf("%w: B's MODE_INSTALL vector differs from A's", ErrInstall)
	}
	if len(ans.Receipts) != len(cks) {
		return fmt.Errorf("%w: %d install receipts for %d checkpoints", ErrReceipt, len(ans.Receipts), len(cks))
	}
	// Receipts are matched by checkpoint, not by position: the participant
	// answers in ref-set order, the controller holds scope order.
	for _, ck := range cks {
		i := slices.IndexFunc(ans.Receipts, func(rc em.PairReceipt) bool { return rc.Checkpoint == ck })
		if i < 0 {
			return fmt.Errorf("%w: no install receipt of checkpoint %x", ErrReceipt, ck.SHA256[:4])
		}
		if err := checkReceipt(ans.Receipts[i], to, ck, nil, ans.ModeInstall); err != nil {
			return err
		}
	}
	return nil
}

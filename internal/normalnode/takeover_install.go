package normalnode

// The manifest and the authority of a successor at this node (I2 and I3, task ad5, T12; docs/spec/Takeover/19-the-successor.md,
// "The authority, its manifest and the activation"). Both are only written: no right, no role and no installed authority
// changes here, and nothing is served.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// installs answers ReportManifest and ReportStored. An end is an answer too.
func (r *nodeReport) installs(ctx context.Context, what uint8, raw []byte) ([]byte, error) {
	q, err := record.DecodeReportInstall(raw)
	if err != nil {
		return nil, fmt.Errorf("what came of the manifest cannot be read: %w", err)
	}
	out, err := r.installed(ctx, what, q)
	if end := r.endOf(err); end != nil {
		return record.EncodeReportInstalled(record.ReportInstalled{Ends: end.name, Damaged: end.damaged, Why: plainText(end.Error(), 512)})
	}
	if err != nil {
		return nil, err
	}
	return record.EncodeReportInstalled(out)
}

// installed reads the whole disk first, as a choice does: a journal that changed since S5 stops this node.
func (r *nodeReport) installed(ctx context.Context, what uint8, q record.ReportInstall) (out record.ReportInstalled, err error) {
	b, err := r.pair(ctx, q.Survey)
	if err != nil {
		return out, err
	}
	return r.installedOn(ctx, b, what, q)
}

// installedOn is installed over b, which this same ask read a moment ago.
func (r *nodeReport) installedOn(ctx context.Context, b bothDisks, what uint8, q record.ReportInstall) (out record.ReportInstalled, err error) {
	if b.sets[0].Reporter() != r.self {
		return out, errOtherLaunch
	}
	next, err := r.successorOf(b, q)
	if err != nil {
		return out, err
	}
	ref, err := r.manifestIn(b, q.Manifest)
	if err != nil {
		return out, err
	}
	switch {
	case ref == nil && (what == record.ReportStored || !q.Writes):
		return out, endsHere("no-manifest", errors.New("the manifest that this node wrote for this attempt is not on its disk"))
	case ref == nil:
		if ref, err = r.appendsOwn(ctx, b, q.Manifest); err != nil {
			return out, err
		}
	}
	if what == record.ReportStored {
		if err := r.stores(next, q.Manifest.Successor, q.Writes); err != nil {
			return out, err
		}
		if err := r.prepares(ctx, b, next, q); err != nil {
			return out, err
		}
		out.Stored = q.Manifest.Successor
	}
	out.At = ref
	return out, nil
}

// successorOf is the authority in the recovery that this launch wrote for the attempt. That is on the disk of both nodes since M3, so
// nobody can bring another one now. The manifest has to be about it.
func (r *nodeReport) successorOf(b bothDisks, q record.ReportInstall) (next record.NormalAuthority, err error) {
	ref, had, err := findOwn(b, r.self, func(p record.NormalRecovery) bool { return p.Authority.Volumes[0].Epoch == r.promise.Epoch })
	if err != nil {
		return next, err
	}
	if ref == nil {
		return next, endsHere("no-recovery", errors.New("the recovery that this node wrote for this attempt is not on its disk"))
	}
	payload, err := record.EncodeNormalRecovery(&had)
	if err != nil {
		return next, err
	}
	if sha256.Sum256(payload) != q.Recovery {
		return next, endsHere("recovery-differs", fmt.Errorf("frame %d of journal %s is another recovery than that of both nodes", ref.Sequence, ref.Stream.Journal))
	}
	next = had.Authority
	if why := r.against(b, next, *ref, q.Manifest); why != "" {
		return next, endsHere("manifest-invalid", errors.New(why))
	}
	return next, nil
}

// triggerOf is what the manifest of a takeover says: a cold start is one in which B's launch of old is over too, and with a new partner alone
// the sequencer is still the launch that it was.
func triggerOf(old, next record.NormalAuthority) uint8 {
	switch next.Sequencer {
	case old.OwnerPartner:
		return record.ManifestSequencer
	case old.Sequencer:
		return record.ManifestPartner
	}
	return record.ManifestCold
}

// against is why m is not the manifest of next, empty if it is. The reservation is the only thing in it that this node cannot check.
func (r *nodeReport) against(b bothDisks, next record.NormalAuthority, recovery record.NormalRef, m record.TransitionManifest) string {
	hash, err := record.NormalAuthorityHash(next)
	if err != nil || hash != m.Successor {
		return "it is of another authority than the recovery on this disk"
	}
	ends := make([]record.NormalRef, 0, len(b.sets))
	for _, s := range b.sets {
		ends = append(ends, s.Refs[len(s.Refs)-1])
	}
	both := len(m.Reports) == len(ends) && !slices.ContainsFunc(ends, func(e record.NormalRef) bool { return !slices.Contains(m.Reports, e) })
	switch {
	case !reflect.DeepEqual(m.Promise, r.promise) || !slices.Equal(m.Predecessors, []record.Hash{r.promise.PredecessorAuthority}):
		return "it is under another promise, or of another predecessor"
	case m.Sequencer != next.Sequencer || m.Partner != next.OwnerPartner || m.Trigger != triggerOf(r.authority, next):
		return "it names other roles"
	case !slices.Contains(m.Recoveries, recovery):
		return "it does not name the recovery on this disk"
	case !both:
		return "it does not name the two reports"
	case len(m.Fences) == 0 || slices.ContainsFunc(m.Fences, func(f record.Hash) bool { return !slices.Contains(next.FenceLineage, f) }):
		return "it names other fences than the authority"
	case m.Frontend != transition.FrontendFor(r.promise.Transition):
		return "it names another front-end generation"
	}
	return ""
}

// manifestIn finds the manifest that this launch wrote for the attempt, nil if there is none.
func (r *nodeReport) manifestIn(b bothDisks, want record.TransitionManifest) (*record.NormalRef, error) {
	ref, had, err := findOwn(b, r.self, func(p record.TransitionManifest) bool { return p.Transition == r.promise.Transition })
	if err != nil || ref == nil {
		return nil, err
	}
	x, err := record.ManifestHash(had)
	y, also := record.ManifestHash(want)
	if err = errors.Join(err, also); err == nil && x != y {
		err = endsHere("manifest-differs", fmt.Errorf("frame %d of journal %s is another manifest of this attempt", ref.Sequence, ref.Stream.Journal))
	}
	return ref, err
}

// stores is what I3 does. An error of the disk is tried again, but for what only a person or a new start ends.
func (r *nodeReport) stores(next record.NormalAuthority, hash record.Hash, writes bool) (err error) {
	if r.successors == nil {
		return endsHere("no-authority-file", fmt.Errorf("this node has no place for a successor: %w", r.noSuccessor))
	}
	if writes {
		err = r.successors.Store(next, []record.Hash{r.promise.PredecessorAuthority})
	} else {
		var ok bool
		if ok, err = r.successors.Stored(hash, r.promise.PredecessorAuthority); err == nil && !ok {
			return endsHere("no-successor", errors.New("the successor authority that this node stored is not on its disk any more"))
		}
	}
	return storeEnd(err)
}

// storeEnd gives the names of what only a person or a new start ends.
func storeEnd(err error) error {
	if errors.Is(err, ErrNoMoreTakeovers) {
		return endsHere("successor-room", err)
	}
	for name, is := range map[string]error{"authority-file": ErrInstalledFile, "activation-file": ErrActivationFile, "activation-other": ErrOtherActivation, "successor-room": ErrSuccessorRoom, "successor-file": ErrSuccessorFile, "successor-refused": ErrNotSuccessor, "successor-unsynced": ErrSuccessorUnsynced} {
		if errors.Is(err, is) {
			return endsHere(name, err)
		}
	}
	return err
}

// findOwn is the frame of this launch with a payload of type P that is wanted, nil if there is none.
func findOwn[P any](b bothDisks, self record.Launch, want func(P) bool) (*record.NormalRef, P, error) {
	var none P
	for _, j := range b.disk.disk.Journals {
		if j.Stream.Origin != self.Node {
			continue
		}
		for _, raw := range j.Frames {
			at, err := record.PlaceOf(raw) // read decoded it
			if err != nil {
				return nil, none, err
			}
			if at.Creator != self || at.Kind != record.NormalRecoveryKind && at.Kind != record.NormalTransitionManifestKind {
				continue
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, none, err
			}
			if p, ok := f.Payload.(P); ok && want(p) {
				ref := at.Ref(raw)
				return &ref, p, nil
			}
		}
	}
	return nil, none, nil
}

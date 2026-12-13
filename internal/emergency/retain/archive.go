package retain

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Archiver reads back an admitted archive destination. Open returns the
// exact bytes of one retrieved file; HoldActive and KeyAvailable report the
// destination's holds and independent keys now. Any error fails
// verification.
type Archiver interface {
	Open(ctx context.Context, f em.File) (io.ReadCloser, error)
	HoldActive(ctx context.Context, hold em.UUID) (bool, error)
	KeyAvailable(ctx context.Context, key em.UUID) (bool, error)
}

// Profile is the explicitly configured, bounded archive recovery profile of
// the emergency plan. Without Configured there is no archive and local
// history is kept. Independent marks a destination off the survivor's
// disk; a same-disk destination verifies only when SameDiskBudgeted and
// never protects against disk loss. Budget.ArchiveBytes bounds the
// retrieval and the retained archive bytes.
type Profile struct {
	Configured       bool
	Plan             em.ObjectRef // kind 2
	Destination      em.UUID
	Binding          [32]byte
	Independent      bool
	SameDiskBudgeted bool
	Budget           em.Budget
}

// ArchiveSet is the complete kind-11 Archive and kind-13 Retrieval objects
// of one emergency minor.
type ArchiveSet struct {
	Archive, Retrieval []byte
	Minor              uint16
}

// Need is what the recovery set must cover: every closure volume, every
// offline or barred obligation (pinned by replica, starting no later than
// the replica's recorded position) and the required dependencies (for a
// checkpoint-based archive, the checkpoint's required suffix).
type Need struct {
	Closure     em.ClosureKey
	Obligations []em.Obligation
	Required    []em.RecordRef
}

// Verified is a completely verified recovery set. Through is the archived
// cut per normal3 source stream (empty for a 2.0 archive, which therefore
// backs no v3 trim).
type Verified struct {
	Archive     em.ObjectRef
	Closure     em.UUID
	Destination em.UUID
	Independent bool
	Volumes     map[em.UUID]bool
	Obligations []em.UUID
	Through     map[record.OriginStream]uint64
	anchors     map[record.OriginStream]uint64
}

// refuse wraps a verification failure in ErrArchive.
func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrArchive}, args...)...)
}

// VerifyArchive verifies set completely against the profile and need. It
// rereads every retrieved file; a failed, partial or corrupt retrieval, a
// released hold, an unavailable key or any missing coverage is ErrArchive.
func VerifyArchive(ctx context.Context, p Profile, set ArchiveSet, n Need, a Archiver) (Verified, error) {
	if err := checkProfile(p, n); err != nil {
		return Verified{}, err
	}
	arch, ret, err := decodeSet(p, set)
	if err != nil {
		return Verified{}, err
	}
	if err := checkContents(p, arch, ret); err != nil {
		return Verified{}, err
	}
	if err := checkLive(ctx, ret, a); err != nil {
		return Verified{}, err
	}
	v := Verified{
		Archive:     em.ObjectRef{Kind: em.KindArchive, Length: uint32(len(set.Archive)), SHA256: sha256.Sum256(set.Archive)},
		Closure:     n.Closure.Closure,
		Destination: arch.Destination,
		Independent: p.Independent,
		Obligations: append([]em.UUID(nil), arch.Obligations...),
	}
	v.Volumes, v.Through, v.anchors = archiveCut(arch)
	if err := checkCoverage(v, arch, n); err != nil {
		return Verified{}, err
	}
	return v, nil
}

func checkProfile(p Profile, n Need) error {
	if !p.Configured {
		return refuse("no archive recovery profile is configured")
	}
	if !p.Independent && !p.SameDiskBudgeted {
		return refuse("same-disk destination without a separate budget")
	}
	if err := p.Plan.Expect(em.KindPlan); err != nil {
		return refuse("profile plan: %w", err)
	}
	if err := p.Budget.Validate(); err != nil {
		return refuse("profile budget: %w", err)
	}
	if err := n.Closure.Validate(); err != nil {
		return refuse("closure: %w", err)
	}
	return nil
}

// decodeSet decodes both objects and binds them to each other and to the
// profile's plan, destination and binding.
func decodeSet(p Profile, set ArchiveSet) (em.Archive, em.Retrieval, error) {
	arch, err := em.DecodeArchiveObject(set.Archive, set.Minor)
	if err != nil {
		return em.Archive{}, em.Retrieval{}, refuse("archive object: %w", err)
	}
	ret, err := em.DecodeRetrievalObject(set.Retrieval, set.Minor)
	if err != nil {
		return em.Archive{}, em.Retrieval{}, refuse("retrieval object: %w", err)
	}
	if err := arch.Verified.MatchesMinor(set.Retrieval, set.Minor); err != nil {
		return em.Archive{}, em.Retrieval{}, refuse("archive names another retrieval: %w", err)
	}
	switch {
	case arch.Plan != p.Plan || ret.Plan != p.Plan:
		return em.Archive{}, em.Retrieval{}, refuse("archive or retrieval of another plan")
	case arch.Destination != p.Destination || ret.Destination != p.Destination:
		return em.Archive{}, em.Retrieval{}, refuse("destination is not the admitted one")
	case arch.DestinationBinding != p.Binding || ret.DestinationBinding != p.Binding:
		return em.Archive{}, em.Retrieval{}, refuse("destination binding differs")
	}
	return arch, ret, nil
}

// checkContents requires every archive file, hold and key in the retrieval
// evidence and both byte counts within the archive budget.
func checkContents(p Profile, arch em.Archive, ret em.Retrieval) error {
	if ret.RetrievedBytes > p.Budget.ArchiveBytes || arch.RetainedBytes > p.Budget.ArchiveBytes {
		return refuse("retrieved %d or retained %d bytes past archive budget %d",
			ret.RetrievedBytes, arch.RetainedBytes, p.Budget.ArchiveBytes)
	}
	files := make(map[em.File]bool, len(ret.Files))
	for _, f := range ret.Files {
		files[f] = true
	}
	for _, set := range [][]em.File{arch.ExactFrames, arch.Payloads} {
		for _, f := range set {
			if !files[f] {
				return refuse("archive file %x not retrieved", f.ID)
			}
		}
	}
	if !subset(arch.Holds, ret.Holds) || !subset(arch.KeyIDs, ret.KeyIDs) {
		return refuse("archive holds or keys not retrieved")
	}
	return nil
}

// checkLive checks every hold and key now and rereads every retrieved file
// against its length and SHA-256.
func checkLive(ctx context.Context, ret em.Retrieval, a Archiver) error {
	for _, h := range ret.Holds {
		if ok, err := a.HoldActive(ctx, h); err != nil || !ok {
			return refuse("hold %x not active: %v", h, err)
		}
	}
	for _, k := range ret.KeyIDs {
		if ok, err := a.KeyAvailable(ctx, k); err != nil || !ok {
			return refuse("key %x not available: %v", k, err)
		}
	}
	for _, f := range ret.Files {
		if err := reread(ctx, a, f); err != nil {
			return err
		}
	}
	return nil
}

func reread(ctx context.Context, a Archiver, f em.File) (err error) {
	rc, err := a.Open(ctx, f)
	if err != nil {
		return refuse("retrieve file %x: %w", f.ID, err)
	}
	defer func() {
		if cerr := rc.Close(); cerr != nil {
			err = errors.Join(err, refuse("close file %x: %w", f.ID, cerr))
		}
	}()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(rc, int64(f.Length)+1))
	if err != nil {
		return refuse("retrieve file %x: %w", f.ID, err)
	}
	if uint64(n) != f.Length || [32]byte(h.Sum(nil)) != f.SHA256 {
		return refuse("file %x: %d bytes retrieved of %d or hash differs", f.ID, n, f.Length)
	}
	return nil
}

// archiveCut returns the archived volumes and, for 2.1, the per-stream
// through and anchor of every source cut.
func archiveCut(a em.Archive) (map[em.UUID]bool, map[record.OriginStream]uint64, map[record.OriginStream]uint64) {
	vols := map[em.UUID]bool{}
	through, anchors := map[record.OriginStream]uint64{}, map[record.OriginStream]uint64{}
	for _, h := range a.SourceHistories {
		vols[h.Volume] = true
	}
	for _, h := range a.SourceHistories3 {
		vols[h.Volume] = true
		for _, s := range h.Sources {
			through[s.Stream], anchors[s.Stream] = s.Through, s.Anchor
		}
	}
	return vols, through, anchors
}

// checkCoverage requires every closure volume, every need obligation
// pinned and covered from its recorded position, literal obligations by
// exact frames only, and every required dependency.
func checkCoverage(v Verified, arch em.Archive, n Need) error {
	for _, vol := range n.Closure.Volumes {
		if !v.Volumes[vol] {
			return refuse("closure volume %x not archived", vol)
		}
	}
	for _, o := range n.Obligations {
		if !contains(arch.Obligations, o.Replica) {
			return refuse("obligation of replica %x not pinned", o.Replica)
		}
		if o.Literal == 1 && (arch.Checkpoint != nil || len(arch.Replacements) != 0) {
			return refuse("literal obligation of replica %x covered by a semantic archive", o.Replica)
		}
		if err := checkObligationCut(v, o); err != nil {
			return err
		}
	}
	deps := make(map[em.RecordRef]bool, len(arch.Dependencies))
	for _, d := range arch.Dependencies {
		deps[d] = true
	}
	for _, r := range n.Required {
		if !deps[r] {
			return refuse("required dependency not archived")
		}
	}
	return nil
}

func checkObligationCut(v Verified, o em.Obligation) error {
	for vol := range historyVolumes(o) {
		if !v.Volumes[vol] {
			return refuse("volume %x of replica %x not archived", vol, o.Replica)
		}
	}
	for _, h := range o.Histories3 {
		for _, s := range h.Sources {
			anchor, ok := v.anchors[s.Stream]
			if !ok {
				return refuse("stream of replica %x volume %x not archived", o.Replica, h.Volume)
			}
			if anchor > s.Through+1 {
				return refuse("archive starts at %d after replica %x position %d", anchor, o.Replica, s.Through)
			}
		}
	}
	return nil
}

func subset(sub, set []em.UUID) bool {
	for _, x := range sub {
		if !contains(set, x) {
			return false
		}
	}
	return true
}

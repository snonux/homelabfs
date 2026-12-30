package receiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Phase is r's step in the checkpoint-resynchronization transition of one
// BASELINE_REQUIRED policy (docs/spec/Checkpoints.md E5). It is never kept in
// RAM only: ResyncPhase derives it from the policy, the stage files, the root
// pointer and the copies.
type Phase uint8

const (
	// PhaseBehind: no BASELINE_REQUIRED policy names r; incremental lag rules apply.
	PhaseBehind Phase = iota + 1
	// PhaseResyncRequired: a durable policy names r and D; no INTENT yet.
	PhaseResyncRequired
	// PhaseStaging: INTENT is durable; parts or chunks are still missing.
	PhaseStaging
	// PhaseStagingBlocked: a present final stage file fails verification.
	PhaseStagingBlocked
	// PhaseStaged: STAGED is durable; install has not started.
	PhaseStaged
	// PhaseInstalling: the install root exists; the root pointer does not name D.
	PhaseInstalling
	// PhaseReplaying: the root pointer names D; some copy is below its owed tail.
	PhaseReplaying
	// PhaseCurrent: every copy of the manifest reached its owed tail.
	PhaseCurrent
)

var phaseNames = [...]string{"", "BEHIND", "RESYNC_REQUIRED", "STAGING", "STAGING_BLOCKED", "STAGED", "INSTALLING", "REPLAYING", "CURRENT"}

func (p Phase) String() string {
	if int(p) < len(phaseNames) && p != 0 {
		return phaseNames[p]
	}
	return fmt.Sprintf("Phase(%d)", p)
}

// Resync is one call's input to the transition. Policy is the exact durable
// BASELINE_REQUIRED ReplicaPolicy frame naming r; Inputs are the explicit
// facts for the RC22 verifier (its Authority is always r's installed one);
// Holders are tried in order for every missing part. Failpoint, when set, is
// called after each durable step and may abort there (crash tests only).
type Resync struct {
	Policy  []byte
	Inputs  closure.Inputs
	Holders []StageSource
	// Room checks the replica's free-space reserve. The normal node supplies
	// it for a resync. Standalone stages may use their own admission policy.
	Room      func(context.Context, uint64) error
	Failpoint func(string) error
}

// installedRoot is the manifest the root pointer names.
type installedRoot struct {
	d      record.Hash
	policy record.NormalRef
	cuts   map[record.OriginStream]record.SourceCut
}

// stagePlan is one stage's verified state.
type stagePlan struct {
	d        record.Hash
	dir      string
	policy   record.ReplicaPolicy
	basis    record.NormalRef
	m        record.ClosureCheckpoint
	refs     []record.ArtifactRef
	tables   map[string][]byte
	fetch    bool
	fail     failFunc
	room     func(context.Context, uint64) error
	manifest []byte // verified during admission of a new stage
	// noPointer: chosen without a root pointer that reads (FinishResync).
	noPointer bool
}

// errMissing is a part not yet staged on a call that does not fetch.
var errMissing = errors.New("receiver: stage part missing")

func (r *Receiver) gatedDir() string {
	return GatedDirectory(r.cfg.Authority.Cluster, r.vol.Volume, r.vol.Generation)
}

// checkPolicy decodes a policy frame and requires a BASELINE_REQUIRED policy
// for r in v, written by the installed sequencer under the installed
// authority. It returns the payload and the frame's ref.
func (r *Receiver) checkPolicy(raw []byte) (record.ReplicaPolicy, record.NormalRef, error) {
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		return record.ReplicaPolicy{}, record.NormalRef{}, err
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return record.ReplicaPolicy{}, record.NormalRef{}, err
	}
	p, ok := rec.Payload.(record.ReplicaPolicy)
	authority, herr := record.NormalAuthorityHash(r.cfg.Authority)
	seq := r.cfg.Authority.Sequencer
	valid := ok && herr == nil && p.Policy == record.PolicyBaselineRequired && p.Checkpoint != nil && p.Replica == r.cfg.Self.Node && p.Volume == r.vol.Volume
	valid = valid && p.Authority == authority && rec.Creator == seq && rec.Stream.Origin == seq.Node && inVolume(r.cfg.Authority, r.vol, rec.Stream)
	if !valid {
		return record.ReplicaPolicy{}, record.NormalRef{}, fmt.Errorf("receiver: not a BASELINE_REQUIRED policy for this replica under the installed sequencer")
	}
	return p, ref, nil
}

// copyStream reports whether s is a foreign stream of v that r holds a copy of.
func (r *Receiver) copyStream(s record.OriginStream) bool {
	return inVolume(r.cfg.Authority, r.vol, s) && s.Origin != r.cfg.Self.Node
}

// checkSuffix requires the policy's frozen suffix to be exactly
// Sources[s].Through+1 for every foreign stream of v in the manifest.
func (r *Receiver) checkSuffix(p record.ReplicaPolicy, m record.ClosureCheckpoint) error {
	want := map[record.OriginStream]uint64{}
	for _, sc := range m.Sources {
		if r.copyStream(sc.Stream) {
			want[sc.Stream] = sc.Through + 1
		}
	}
	ok := len(p.Suffix) == len(want)
	for _, ss := range p.Suffix {
		ok = ok && want[ss.Stream] == ss.Start
	}
	if !ok {
		return fmt.Errorf("receiver: policy suffix does not match the manifest source cuts")
	}
	return nil
}

// AdvanceResync drives the transition as far as it can: it starts or resumes
// staging (fetching only missing parts), writes STAGED, installs and
// publishes the root pointer. It returns PhaseReplaying once the pointer
// names D; the suffix is then ingested through Ingest. A blocked stage
// returns PhaseStagingBlocked with ErrStagingBlocked.
func (r *Receiver) AdvanceResync(ctx context.Context, rs Resync) (Phase, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return r.failedPhase(err)
	}
	defer r.resyncMu.Unlock()
	p, err := r.plan(ctx, rs, true)
	if err != nil {
		return r.failedPhase(err)
	}
	if done, err := r.isInstalled(ctx, p.d); err != nil {
		return r.failedPhase(err)
	} else if done {
		return PhaseReplaying, nil
	}
	if err := r.stage(ctx, p, rs); err != nil {
		return r.failedPhase(err)
	}
	if err := r.install(ctx, p); err != nil {
		return r.failedPhase(err)
	}
	return PhaseReplaying, nil
}

func (r *Receiver) failedPhase(err error) (Phase, error) {
	if errors.Is(err, ErrStagingBlocked) {
		return PhaseStagingBlocked, err
	}
	return PhaseStaging, err
}

// plan checks the policy and binds the stage directory. With fetch it
// writes INTENT when missing; without, a missing INTENT is errMissing.
func (r *Receiver) plan(ctx context.Context, rs Resync, fetch bool) (*stagePlan, error) {
	pol, _, err := r.checkPolicy(rs.Policy)
	if err != nil {
		return nil, err
	}
	p := &stagePlan{d: *pol.Checkpoint, policy: pol, tables: map[string][]byte{}, fetch: fetch, fail: rs.Failpoint}
	p.dir = StageDirectory(r.cfg.Authority.Cluster, r.vol.Volume, r.vol.Generation, p.d)
	if fetch && rs.Room != nil {
		p.room = rs.Room
		if err := r.admitStage(ctx, p, rs); err != nil {
			return nil, err
		}
	}
	return p, r.ensureIntent(ctx, p, rs.Policy)
}

// ensureIntent writes INTENT first (exclusively, synced) or re-reads it. The
// INTENT's policy is the RESYNC anchors' basis for the whole stage; a later
// policy naming the same D and suffix (a REASSERT after promotion) continues
// it.
func (r *Receiver) ensureIntent(ctx context.Context, p *stagePlan, policy []byte) error {
	name := p.dir + "/" + intentName
	present, err := exists(ctx, r.cfg.Backend, name)
	if err != nil {
		return err
	}
	if !present {
		if !p.fetch {
			return errMissing
		}
		if err := mkdirAll(ctx, r.cfg.Backend, p.dir); err != nil {
			return err
		}
		if err := r.publishStage(ctx, p, p.dir, intentName, encodeIntent(p.d, r.cfg.Self, policy)); err != nil {
			return err
		}
	}
	raw, err := readBounded(ctx, r.cfg.Backend, name, record.MaxFrame+256)
	if err != nil {
		return err
	}
	d, launch, bound, err := decodeIntent(raw)
	if err != nil {
		return err
	}
	first, ref, err := r.checkPolicy(bound)
	if err != nil || d != p.d || launch.Node != r.cfg.Self.Node || *first.Checkpoint != p.d {
		return errors.Join(fmt.Errorf("receiver: stage intent does not bind this replica and D: %w", ErrStagingBlocked), err)
	}
	// Defence in depth: checkSuffix also binds the current policy's suffix
	// to the manifest, so this equality is redundant with it.
	if !equalSuffix(first.Suffix, p.policy.Suffix) {
		return fmt.Errorf("receiver: policy suffix differs from the stage intent")
	}
	p.basis = ref
	return nil
}

func equalSuffix(a, b []record.StreamStart) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// stage brings the stage to STAGED: manifest, then per artifact its table and
// every chunk, then STAGED. Only missing parts are fetched; every present
// final file is re-verified.
func (r *Receiver) stage(ctx context.Context, p *stagePlan, rs Resync) error {
	if err := r.ensureManifest(ctx, p, rs); err != nil {
		return err
	}
	if err := r.stageParts(ctx, p, rs.Holders); err != nil {
		return err
	}
	return r.ensureStaged(ctx, p, rs)
}

// stageParts brings the table and the chunks of every artifact.
func (r *Receiver) stageParts(ctx context.Context, p *stagePlan, holders []StageSource) error {
	for i := 0; i < len(p.refs); i++ {
		a := p.refs[i]
		if err := r.ensureTable(ctx, p, holders, a); err != nil {
			return err
		}
		if err := r.ensureChunks(ctx, p, holders, a); err != nil {
			return err
		}
		if i == 0 {
			refs, err := r.stagedRefs(ctx, p)
			if err != nil {
				return err
			}
			p.refs = refs
		}
	}
	return nil
}

// verifyManifest runs the RC22 verifier against r's installed authority and
// the policy's suffix. A digest mismatch of a present file is corruption.
func (r *Receiver) verifyManifest(p *stagePlan, rs Resync, raw []byte, present bool) error {
	in := rs.Inputs
	in.Authority = r.cfg.Authority
	m, err := closure.VerifyObject(raw, p.d, in)
	var refusal *closure.Refusal
	if present && errors.As(err, &refusal) && (refusal.Rule == closure.RuleDigest || refusal.Rule == closure.RuleDecode) {
		return errors.Join(ErrStagingBlocked, err)
	}
	if err != nil {
		return err
	}
	if err := r.checkSuffix(p.policy, m); err != nil {
		return err
	}
	if p.refs, err = stageArtifacts(m); err != nil {
		return err
	}
	p.m = m
	return nil
}

func (r *Receiver) ensureManifest(ctx context.Context, p *stagePlan, rs Resync) error {
	name := p.dir + "/" + manifestName
	present, err := exists(ctx, r.cfg.Backend, name)
	if err != nil {
		return err
	}
	if present {
		raw, err := readBounded(ctx, r.cfg.Backend, name, maxStagePart)
		if err != nil {
			return err
		}
		return r.verifyManifest(p, rs, raw, true)
	}
	if !p.fetch {
		return errMissing
	}
	raw := p.manifest
	if raw == nil {
		raw, err = r.fetchManifest(ctx, p, rs)
		if err != nil {
			return err
		}
	}
	if err := r.publishStage(ctx, p, p.dir, manifestName, raw); err != nil {
		return err
	}
	return p.fail.at("manifest")
}

func validTable(a record.ArtifactRef, table []byte) bool {
	return uint64(len(table)) == chunkCount(a)*sha256.Size && sha256.Sum256(table) == a.ChunkRoot
}

func (r *Receiver) ensureTable(ctx context.Context, p *stagePlan, holders []StageSource, a record.ArtifactRef) error {
	name := a.Name + ".chunks"
	present, err := exists(ctx, r.cfg.Backend, p.dir+"/"+name)
	if err != nil {
		return err
	}
	if present {
		table, err := readBounded(ctx, r.cfg.Backend, p.dir+"/"+name, maxStagePart)
		if err != nil || !validTable(a, table) {
			return errors.Join(fmt.Errorf("receiver: stage table %s corrupt: %w", name, ErrStagingBlocked), err)
		}
		p.tables[a.Name] = table
		return nil
	}
	if !p.fetch {
		return errMissing
	}
	want := int64(chunkCount(a) * sha256.Size)
	table, err := fetchPart(ctx, holders, StageRequest{Checkpoint: p.d, Part: PartTable, Artifact: a.Name}, want, func(b []byte) bool { return validTable(a, b) })
	if err != nil {
		return err
	}
	if err := r.publishStage(ctx, p, p.dir, name, table); err != nil {
		return err
	}
	p.tables[a.Name] = table
	return p.fail.at("table:" + a.Name)
}

func tableHash(table []byte, i uint64) record.Hash {
	var h record.Hash
	copy(h[:], table[i*sha256.Size:])
	return h
}

// readChunk reads a present final chunk and checks it against its table
// hash; a mismatch is corruption.
func (r *Receiver) readChunk(ctx context.Context, p *stagePlan, a record.ArtifactRef, i uint64) ([]byte, error) {
	name := p.dir + "/" + a.Name + "/" + chunkName(i)
	data, err := readBounded(ctx, r.cfg.Backend, name, int64(chunkLength(a, i)))
	if err != nil || uint64(len(data)) != chunkLength(a, i) || sha256.Sum256(data) != tableHash(p.tables[a.Name], i) {
		return nil, errors.Join(fmt.Errorf("receiver: final chunk %s corrupt: %w", name, ErrStagingBlocked), err)
	}
	return data, nil
}

// ensureChunks re-verifies every present final chunk and fetches only the
// missing indexes.
func (r *Receiver) ensureChunks(ctx context.Context, p *stagePlan, holders []StageSource, a record.ArtifactRef) error {
	dir := p.dir + "/" + a.Name
	if p.fetch {
		if err := mkdirAll(ctx, r.cfg.Backend, dir); err != nil {
			return err
		}
	}
	var missing []uint64
	for i := range chunkCount(a) {
		present, err := exists(ctx, r.cfg.Backend, dir+"/"+chunkName(i))
		if err != nil {
			return err
		}
		if !present {
			missing = append(missing, i)
			continue
		}
		if _, err := r.readChunk(ctx, p, a, i); err != nil {
			return err
		}
	}
	if len(missing) > 0 && !p.fetch {
		return errMissing
	}
	// A retry can see the last chunk after its rename but before a
	// successful directory sync. Publishing any missing chunk syncs the
	// directory too. Surveys and phase queries do not publish anything.
	if p.fetch && len(missing) == 0 && a.Length != 0 {
		return r.cfg.Backend.SyncDir(ctx, dir)
	}
	for _, i := range missing {
		data, err := fetchChunk(ctx, holders, p.d, a, i, tableHash(p.tables[a.Name], i))
		if err != nil {
			return err
		}
		if err := r.publishStage(ctx, p, dir, chunkName(i), data); err != nil {
			return err
		}
	}
	return nil
}

// ensureStaged writes STAGED after every artifact reassembles to its whole
// SHA-256 and the RC22 verifier accepts the manifest again.
func (r *Receiver) ensureStaged(ctx context.Context, p *stagePlan, rs Resync) error {
	staged := encodeStaged(p.d, p.refs)
	present, err := exists(ctx, r.cfg.Backend, p.dir+"/"+stagedName)
	if err != nil || present {
		if err == nil {
			err = publishVerified(ctx, r.cfg.Backend, p.dir, stagedName, staged, p.fail)
		}
		return err
	}
	if !p.fetch {
		return errMissing
	}
	// Defence in depth: each chunk matched its table entry and the table its
	// ChunkRoot, so the whole-artifact SHA-256 is redundant with them.
	for _, a := range p.refs {
		h := sha256.New()
		for i := range chunkCount(a) {
			data, err := r.readChunk(ctx, p, a, i)
			if err != nil {
				return err
			}
			h.Write(data)
		}
		if !bytes.Equal(h.Sum(nil), a.SHA256[:]) {
			return fmt.Errorf("receiver: artifact %s does not reassemble to its SHA-256", a.Name)
		}
	}
	in := rs.Inputs
	in.Authority = r.cfg.Authority
	if err := closure.Verify(p.m, in); err != nil {
		return err
	}
	if err := r.publishStage(ctx, p, p.dir, stagedName, staged); err != nil {
		return err
	}
	return p.fail.at("staged")
}

// FetchManifest returns a bounded manifest for predecessor selection.
// AdvanceResync still verifies the complete graph before installation.
func FetchManifest(ctx context.Context, h StageSource, d record.Hash) ([]byte, error) {
	return fetchPart(ctx, []StageSource{h}, StageRequest{Checkpoint: d, Part: PartManifest}, -1, func(raw []byte) bool {
		m, err := record.DecodeClosureCheckpoint(raw)
		if err != nil {
			return false
		}
		got, err := record.ClosureCheckpointDigest(m)
		return err == nil && got == d
	})
}

// fetchPart assembles a MANIFEST or TABLE part from the first holder whose
// complete reply passes verify. want < 0 means the length is learned from
// the first piece.
func fetchPart(ctx context.Context, holders []StageSource, req StageRequest, want int64, verify func([]byte) bool) ([]byte, error) {
	for _, h := range holders {
		data, err := fetchFrom(ctx, h, req, want)
		if err == nil && verify(data) {
			return data, nil
		}
	}
	return nil, ErrNoHolder
}

func fetchFrom(ctx context.Context, h StageSource, req StageRequest, want int64) ([]byte, error) {
	var out []byte
	length := want
	for i := uint64(0); i == 0 || uint64(len(out)) < uint64(length); i++ {
		req.Index, req.Count = i, 1
		c, err := fetchOne(ctx, h, req)
		if err != nil {
			return nil, err
		}
		if length < 0 {
			length = int64(c.Length)
		}
		if c.Length > maxStagePart || c.Length != uint64(length) || uint64(len(c.Data)) != min(stagePiece, uint64(length)-i*stagePiece) {
			return nil, fmt.Errorf("receiver: stage piece length mismatch")
		}
		out = append(out, c.Data...)
	}
	return out, nil
}

// fetchOne asks h for one piece and checks the reply echoes the request.
func fetchOne(ctx context.Context, h StageSource, req StageRequest) (StageChunk, error) {
	replies, err := h.Fetch(ctx, req)
	if err != nil {
		return StageChunk{}, err
	}
	if len(replies) != 1 {
		return StageChunk{}, fmt.Errorf("receiver: stage reply count %d", len(replies))
	}
	c := replies[0]
	if c.Checkpoint != req.Checkpoint || c.Part != req.Part || c.Artifact != req.Artifact || c.Index != req.Index || c.Code != StageOK {
		return StageChunk{}, fmt.Errorf("receiver: stage reply %d for piece %d not served", c.Code, req.Index)
	}
	return c, nil
}

// fetchChunk returns chunk i of a from the first holder whose reply has the
// artifact's length and hashes to the table entry.
func fetchChunk(ctx context.Context, holders []StageSource, d record.Hash, a record.ArtifactRef, i uint64, want record.Hash) ([]byte, error) {
	for _, h := range holders {
		c, err := fetchOne(ctx, h, StageRequest{Checkpoint: d, Part: PartChunk, Artifact: a.Name, Index: i, Count: 1})
		if err == nil && c.Length == a.Length && uint64(len(c.Data)) == chunkLength(a, i) && sha256.Sum256(c.Data) == want {
			return c.Data, nil
		}
	}
	return nil, ErrNoHolder
}

// pointsTo reports whether the root pointer names d.
func (r *Receiver) pointsTo(ctx context.Context, d record.Hash) (bool, error) {
	root, err := r.readPointer(ctx)
	return root != nil && root.d == d, err
}

// readPointer loads the root pointer and reads all the files it names. It
// returns nil when no pointer was ever published. It makes the pointer durable first: an install
// that ended before the sync of the directory left one that a power cut takes
// back to the older root, after this one was reported as installed.
func (r *Receiver) readPointer(ctx context.Context) (*installedRoot, error) {
	return r.readPointerWithin(ctx, 0)
}

// readPointerWithin is readPointer, but reads only the pointer and the manifest if a complete
// readback of the same checkpoint began less than limit ago.
func (r *Receiver) readPointerWithin(ctx context.Context, limit time.Duration) (_ *installedRoot, retErr error) {
	defer func() {
		if retErr != nil {
			r.cfg.Readback.forget()
		}
	}()
	d, policy, present, err := r.readPointerFile(ctx)
	if err != nil || !present {
		return nil, err
	}
	m, err := r.readManifest(ctx, d)
	if err != nil {
		return nil, err
	}
	if dir := r.installDir(d); !r.cfg.Readback.within(dir, limit) {
		whole := r.cfg.Readback.begin(dir)
		if err := verifyInstalledFiles(ctx, r.cfg.Backend, dir, m); err != nil {
			return nil, err
		}
		whole()
	}
	root := &installedRoot{d: d, policy: policy, cuts: map[record.OriginStream]record.SourceCut{}}
	for _, sc := range m.Sources {
		root.cuts[sc.Stream] = sc
	}
	return root, nil
}

// readPointerFile reads the root pointer alone and makes it durable (readPointer).
func (r *Receiver) readPointerFile(ctx context.Context) (d record.Hash, policy record.NormalRef, present bool, err error) {
	name := r.gatedDir() + "/" + pointerName
	if present, err = exists(ctx, r.cfg.Backend, name); err != nil || !present {
		return d, policy, false, err
	}
	if err := r.cfg.Backend.SyncDir(ctx, r.gatedDir()); err != nil {
		return d, policy, false, err
	}
	raw, err := readBounded(ctx, r.cfg.Backend, name, 4096)
	if err != nil {
		return d, policy, false, err
	}
	d, policy, err = decodePointer(raw)
	return d, policy, err == nil, err
}

func (r *Receiver) readManifest(ctx context.Context, d record.Hash) (record.ClosureCheckpoint, error) {
	dir := StageDirectory(r.cfg.Authority.Cluster, r.vol.Volume, r.vol.Generation, d)
	raw, err := readBounded(ctx, r.cfg.Backend, dir+"/"+manifestName, maxStagePart)
	if err != nil {
		return record.ClosureCheckpoint{}, err
	}
	m, err := record.DecodeClosureCheckpoint(raw)
	if err != nil {
		return m, err
	}
	if got, err := record.ClosureCheckpointDigest(m); err != nil || got != d {
		return m, errors.Join(fmt.Errorf("receiver: installed manifest digest: %w", segment.ErrCorrupt), err)
	}
	return m, nil
}

// InstalledCheckpoint returns D only after reading back its files and
// finishing any outstanding adoption by this receiver. Nothing
// of a stage is visible here before its pointer is published.
func (r *Receiver) InstalledCheckpoint(ctx context.Context) (record.Hash, bool, error) {
	return r.InstalledWithin(ctx, 0)
}

// InstalledWithin is InstalledCheckpoint for a caller that asks again and again: the files are
// not read back if that was done less than limit ago (InstalledReadback) and no adoption is
// outstanding.
func (r *Receiver) InstalledWithin(ctx context.Context, limit time.Duration) (record.Hash, bool, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return record.Hash{}, false, err
	}
	defer r.resyncMu.Unlock()
	root, err := r.adoptPublished(ctx, limit)
	if err != nil || root == nil {
		return record.Hash{}, false, err
	}
	return root.d, true, nil
}

// install runs E5 INSTALLING: (1) the verified artifacts into a fresh private
// install root, (2) per foreign stream the install-time seal and RESYNC
// anchor, (3) the root pointer, then reopens the copies from their anchors.
// From the first copy that step 2 changes to the end of step 3 ctx does not cut it, which is
// short: a changed copy takes no frame until the pointer is there. Before that, and in the
// readback behind it, ctx ends the install. The readback takes as long as the disk needs for
// the whole checkpoint. The pointer is durable then, and the next call or Open goes on from it.
func (r *Receiver) install(ctx context.Context, p *stagePlan) (retErr error) {
	if err := r.installRoot(ctx, p); err != nil {
		return err
	}
	if err := p.checkPointerRoom(ctx); err != nil {
		return err
	}
	if err := r.keepPointer(ctx, p); err != nil {
		return err
	}
	defer r.lockInstall()()
	if err := r.mayInstall(ctx); err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			r.reopenClosed(ctx, p.m.Sources)
		}
	}()
	if err := r.installCopies(ctx, p); err != nil {
		return err
	}
	// Even a failed publication can have renamed ROOT before a sync failed.
	r.pendingRoot = &pendingInstall{p.d, p.basis, p.m.Sources}
	if err := r.publishPointer(context.WithoutCancel(ctx), p); err != nil {
		return err
	}
	root, err := r.readPointer(ctx)
	if err != nil {
		return err
	}
	if root == nil || root.d != p.d {
		return fmt.Errorf("receiver: ROOT changed during install: %w", ErrStagingBlocked)
	}
	return r.finishInstall(ctx, root)
}

// lockInstall takes r.mu for as long as the disk needs for a whole checkpoint or for whole copies.
// A turn of FlushIn holds r's own stream while it waits for r.mu, and with it every write of
// this node. So none waits for an install: a pass ends when it finds one (turns).
//
// The trims still wait for r.mu with the own stream held (normalnode: releaseRoom and runCopy in
// retention_streams.go, compact in retention_cleanup.go). Cure that before trims are turned on.
func (r *Receiver) lockInstall() (unlock func()) {
	r.turns.Lock()
	r.mu.Lock()
	return func() { r.mu.Unlock(); r.turns.Unlock() }
}

// reopenClosed opens the copies that an install closed and did not open again, since it failed.
// Whoever came next would open them whole under r.mu alone (lockInstall). One that does not open now
// stays closed, as before: the fault may be the one that ended the install, and may pass.
func (r *Receiver) reopenClosed(ctx context.Context, cuts []record.SourceCut) {
	for _, sc := range cuts {
		c := r.streams[sc.Stream]
		if c == nil || c.src != nil || c.err != nil {
			continue
		}
		if _, err := r.loadUntil(ctx, sc.Stream); err != nil {
			c.reset()
		}
	}
}

// mayInstall is asked before the first copy changes: the round of the caller may have ended, a
// promise may have closed the authority, or the node may have installed another one, while the
// install waited for r.mu or read a copy.
func (r *Receiver) mayInstall(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !r.permitted() || r.cfg.MayInstall != nil && !r.cfg.MayInstall() {
		return ErrNotPermitted
	}
	return nil
}

func (r *Receiver) installDir(d record.Hash) string {
	return fmt.Sprintf("%s/root-%x", r.gatedDir(), d)
}

func (r *Receiver) installRoot(ctx context.Context, p *stagePlan) error {
	dir := r.installDir(p.d)
	if err := mkdirAll(ctx, r.cfg.Backend, dir); err != nil {
		return err
	}
	// Assemble the baseline last, after every file it can refer to.
	for i := range p.refs {
		if err := r.place(ctx, p, dir, p.refs[(i+1)%len(p.refs)]); err != nil {
			return err
		}
	}
	return nil
}

// place brings a, whole, into the install root dir. A file there that is not a is kept aside
// and replaced if r mends (mend.go).
func (r *Receiver) place(ctx context.Context, p *stagePlan, dir string, a record.ArtifactRef) error {
	target := dir + "/" + a.Name
	present, err := exists(ctx, r.cfg.Backend, target)
	if err != nil {
		return err
	}
	if present {
		if err = verifyWhole(ctx, r.cfg.Backend, target, a); err == nil {
			// An install that ended after the rename may not have synced the name.
			return r.cfg.Backend.SyncDir(ctx, dir)
		}
		if !r.cfg.Mends || ctx.Err() != nil || segment.NotTheDisk(err) {
			return err
		}
	}
	if p.room != nil {
		if err := p.room(ctx, a.Length); err != nil {
			return err
		}
	}
	tmp, err := r.assemble(ctx, p, dir, a)
	if err != nil {
		return err
	}
	if err := p.fail.at("tmp:root/" + a.Name); err != nil {
		return err
	}
	if present {
		if err := r.setFileAside(ctx, target, a); err != nil {
			return err
		}
	}
	if err := r.cfg.Backend.Rename(ctx, tmp, target); err != nil {
		return err
	}
	if err := r.cfg.Backend.SyncDir(ctx, dir); err != nil {
		return err
	}
	return p.fail.at("root/" + a.Name)
}

// assemble writes artifact a from its verified chunks into a synced tmp file
// in dir and returns its name.
func (r *Receiver) assemble(ctx context.Context, p *stagePlan, dir string, a record.ArtifactRef) (_ string, retErr error) {
	name := dir + "/tmp-" + newTempName()
	f, err := r.cfg.Backend.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if retErr = errors.Join(retErr, f.Close()); retErr != nil { // a later try writes another one
			_ = r.cfg.Backend.Unlink(context.WithoutCancel(ctx), name)
		}
	}()
	if p.tables[a.Name] == nil {
		if err := r.ensureTable(ctx, p, nil, a); err != nil {
			return "", err
		}
	}
	for i := range chunkCount(a) {
		data, err := r.readChunk(ctx, p, a, i)
		if err != nil {
			return "", err
		}
		if n, err := f.WriteAt(ctx, data, int64(i*uint64(a.ChunkSize))); err != nil || n != len(data) {
			return "", errors.Join(io.ErrShortWrite, err)
		}
	}
	return name, f.Sync(ctx)
}

// verifyWhole re-reads a present install-root artifact and checks its
// length and SHA-256; a mismatch is corruption.
func verifyWhole(ctx context.Context, b segment.Backend, name string, a record.ArtifactRef) error {
	return readVerified(ctx, b, name, a, nil)
}

// readVerified takes the prefix and digest from the very same reads.
func readVerified(ctx context.Context, b segment.Backend, name string, a record.ArtifactRef, prefix []byte) (retErr error) {
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	h := sha256.New()
	buf := make([]byte, max(1, min(a.Length, stagePiece)))
	var off int64
	for {
		n, err := f.ReadAt(ctx, buf, off)
		if uint64(n) > a.Length-uint64(off) {
			return fmt.Errorf("receiver: install root %s exceeds declared size: %w", name, ErrStagingBlocked)
		}
		h.Write(buf[:n])
		prefix = prefix[copy(prefix, buf[:n]):]
		off += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	if uint64(off) != a.Length || !bytes.Equal(h.Sum(nil), a.SHA256[:]) {
		return fmt.Errorf("receiver: install root %s corrupt: %w", name, ErrStagingBlocked)
	}
	return nil
}

// installCopies is E5 install step 2 for every foreign stream of v in the
// manifest whose copy ends below Sources[s].Through. It looks at every copy before it changes
// the first one: a changed copy takes no frame until the root pointer is published, so a
// refusal in between would close whole copies beside the one that stops it. A copy that is not
// open is read whole for that, which ctx ends; the changes themselves are short and ctx does
// not cut them. A damaged copy is set aside and begun anew at its cut (badcopy.go). The caller
// holds r.mu.
func (r *Receiver) installCopies(ctx context.Context, p *stagePlan) error {
	var copies []*copyState
	var cuts []record.SourceCut
	bad := map[*copyState]bool{}
	for _, sc := range p.m.Sources {
		if !r.copyStream(sc.Stream) || sc.Through == 0 || sc.Last == nil {
			continue
		}
		c, err := r.loadUntil(ctx, sc.Stream)
		if err != nil {
			if err := r.replaceable(ctx, c, sc, err); err != nil {
				return err
			}
			bad[c] = true
		}
		if c.held != nil {
			// Also if the resync covers that frame: see "How a loss ends" in
			// docs/design/Core-client-release.md.
			return fmt.Errorf("receiver: frame %d of the copy of origin %s is cut off and may not be set aside", c.held.Sequence, sc.Stream.Origin)
		}
		copies, cuts = append(copies, c), append(cuts, sc)
	}
	if err := r.mayInstall(ctx); err != nil {
		return err
	}
	whole := context.WithoutCancel(ctx)
	for i, c := range copies {
		sc, stream := cuts[i], c.stream
		if bad[c] {
			if err := r.setCopyAside(whole, c); err != nil {
				return err
			}
		}
		_, err := c.src.InstallResync(whole, segment.ResyncInstall{Through: sc.Through, LastHash: sc.Last.SHA256, Policy: p.basis, Checkpoint: p.d,
			TempName: newTempName, Failpoint: func(point string) error {
				return p.fail.at(fmt.Sprintf("copy:%s/%s:%s", stream.Origin, stream.Journal, point))
			}})
		c.reset()
		if err != nil {
			return err
		}
	}
	return nil
}

// publishPointer atomically replaces the root pointer with one naming D:
// synced tmp file, rename over the old pointer, directory sync.
func (r *Receiver) publishPointer(ctx context.Context, p *stagePlan) error {
	data, err := encodePointer(p.d, p.basis)
	if err != nil {
		return err
	}
	return publish(ctx, r.cfg.Backend, r.gatedDir(), pointerName, data, p.fail)
}

// reloadCopy reopens a foreign copy of the manifest from its anchor.
// The caller holds r.mu.
func (r *Receiver) reloadCopy(ctx context.Context, stream record.OriginStream) error {
	if !r.copyStream(stream) {
		return nil
	}
	r.state(stream).reset()
	_, err := r.load(ctx, stream)
	return err
}

// reset drops a copy's opened state so the next load reopens and
// re-derives it; the latest checkpoint evidence is kept.
func (c *copyState) reset() {
	c.src, c.err, c.state, c.through, c.last, c.holeAt = nil, nil, StateOK, 0, record.NormalRef{}, 0
	c.pending, c.lostLaunch, c.gated = false, false, false
	c.closure, c.missing, c.held = nil, nil, nil
}

// ResyncPhase derives r's phase for policy from durable files alone. owed is
// the owed tail per foreign stream of the manifest; a stream missing from it
// is not yet known to be caught up. A nil or INCREMENTAL policy is
// PhaseBehind.
func (r *Receiver) ResyncPhase(ctx context.Context, rs Resync, owed map[record.OriginStream]uint64) (Phase, error) {
	if len(rs.Policy) == 0 {
		return PhaseBehind, nil
	}
	if rec, err := record.DecodeNormal(rs.Policy); err == nil {
		if p, ok := rec.Payload.(record.ReplicaPolicy); ok && p.Policy == record.PolicyIncremental {
			return PhaseBehind, nil
		}
	}
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return r.failedPhase(err)
	}
	defer r.resyncMu.Unlock()
	p, err := r.plan(ctx, rs, false)
	if errors.Is(err, errMissing) {
		return PhaseResyncRequired, nil
	}
	if err != nil {
		return r.failedPhase(err)
	}
	if done, err := r.pointsTo(ctx, p.d); err != nil || done {
		if err != nil {
			return 0, err
		}
		return r.replayPhase(ctx, p.d, owed)
	}
	return r.stagePhase(ctx, p, rs)
}

func (r *Receiver) stagePhase(ctx context.Context, p *stagePlan, rs Resync) (Phase, error) {
	err := r.stage(ctx, p, rs)
	switch {
	case errors.Is(err, errMissing):
		return PhaseStaging, nil
	case err != nil:
		return r.failedPhase(err)
	}
	if present, err := exists(ctx, r.cfg.Backend, r.installDir(p.d)); err != nil || present {
		return PhaseInstalling, err
	}
	return PhaseStaged, nil
}

func (r *Receiver) replayPhase(ctx context.Context, d record.Hash, owed map[record.OriginStream]uint64) (Phase, error) {
	m, err := r.readManifest(ctx, d)
	if err != nil {
		return 0, err
	}
	for _, sc := range m.Sources {
		if !r.copyStream(sc.Stream) {
			continue
		}
		tail, known := owed[sc.Stream]
		st := r.Status(sc.Stream)
		if !known || st.State != StateOK || st.Through < max(tail, sc.Through) {
			return PhaseReplaying, nil
		}
	}
	return PhaseCurrent, nil
}

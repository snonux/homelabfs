package receiver

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Retiring superseded resync stages (task ib5;
// docs/spec/Checkpoints-W3-cleanup.md). A stage is removed whole or kept
// whole: its files go in the reverse of the order in which staging trusts
// them, with a directory sync between the steps, and INTENT last. So what a
// crash leaves is again a stage that lacks parts, never one that looks
// damaged, and a later call finishes it.

// RetiredResync is one RetireResync call: Stages counts the superseded stages
// removed together with their install roots, Temps the tmp-* files of
// interrupted publications in the gated tree and Spooled the ones that
// interrupted installs left in segment.OriginSpool.
type RetiredResync struct {
	Stages, Temps, Spooled int
	Kept                   []KeptStage
}

// KeptStage is a stage that was left as it is because it is damaged or holds
// something no stage writes. It needs the operator.
type KeptStage struct {
	Checkpoint record.Hash
	Reason     error
}

var (
	stageTemp  = regexp.MustCompile("^tmp-[0-9a-f]{32}$") // newTempName
	digestName = regexp.MustCompile("^[0-9a-f]{64}$")
)

const installPrefix = "root-"

// RetireResync removes the stages, with their install roots, whose policy has
// a lower serial than the policy of the stage that the root pointer names,
// once that pointer is durable. The installed stage stays, since its manifest
// is read at every open, and so does every stage under an equal or higher
// serial. Without a pointer only spool files go.
//
// Serials count within the chain of one authority. So a stage under the installed authority also
// stays while the pointer names one of an earlier authority, whatever their serials are.
//
// RoleConfig.Resync of the normal node calls it. The caller must be the only one on the backend
// to install resyncs: a second receiver with an install running could lose a
// spool file and would have to repeat it. An error leaves what a later call
// finishes; a stage in Kept is no error.
func (r *Receiver) RetireResync(ctx context.Context) (RetiredResync, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return RetiredResync{}, err
	}
	defer r.resyncMu.Unlock()
	var out RetiredResync
	n, spoolErr := r.retireTemps(ctx, segment.OriginSpool)
	out.Spooled = n
	installed, top, err := r.installedPolicy(ctx)
	if err != nil || installed == nil {
		return out, errors.Join(spoolErr, err)
	}
	out.Temps, err = r.retireTemps(ctx, r.gatedDir())
	if err != nil {
		return out, errors.Join(spoolErr, err)
	}
	names, err := listNames(ctx, r.cfg.Backend, r.gatedDir())
	if err != nil {
		return out, errors.Join(spoolErr, err)
	}
	errs := []error{spoolErr}
	for _, d := range stageDigests(names) {
		if d == *installed {
			continue
		}
		done, temps, err := r.retireStage(ctx, d, top)
		out.Temps += temps
		switch {
		case errors.Is(err, ErrStagingBlocked):
			out.Kept = append(out.Kept, KeptStage{Checkpoint: d, Reason: err})
		case err != nil:
			errs = append(errs, fmt.Errorf("receiver: retire stage %x: %w", d, err))
		case done:
			out.Stages++
		}
	}
	return out, errors.Join(errs...)
}

// installedPolicy returns the checkpoint the root pointer names and its
// policy, nil without a pointer. It makes the pointer durable first:
// an install whose last directory sync failed left it visible only, and a
// crash would bring back the older pointer, whose stage must then exist.
func (r *Receiver) installedPolicy(ctx context.Context) (*record.Hash, record.ReplicaPolicy, error) {
	var none record.ReplicaPolicy
	if err := r.cfg.Backend.SyncDir(ctx, r.gatedDir()); errors.Is(err, fs.ErrNotExist) {
		return nil, none, nil
	} else if err != nil {
		return nil, none, err
	}
	root, err := r.readPointer(ctx)
	if err != nil || root == nil {
		return nil, none, err
	}
	p, ref, err := r.stagePolicy(ctx, root.d)
	if err != nil {
		return nil, none, err
	}
	if ref != root.policy {
		return nil, none, fmt.Errorf("receiver: the root pointer and its stage intent name different policies: %w", ErrStagingBlocked)
	}
	return &root.d, p, nil
}

// stageDigests are the checkpoints that have a stage or an install root.
func stageDigests(names []string) []record.Hash {
	var out []record.Hash
	for _, name := range names {
		name = strings.TrimPrefix(name, installPrefix)
		if !digestName.MatchString(name) {
			continue
		}
		var d record.Hash
		_, _ = hex.Decode(d[:], []byte(name))
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// stagePolicy reads the policy bound in d's INTENT. The authority and the
// sequencer are not checked against the installed ones: the stage may be
// older than a promotion, and the serial counts across promotions.
func (r *Receiver) stagePolicy(ctx context.Context, d record.Hash) (record.ReplicaPolicy, record.NormalRef, error) {
	fail := func(err error) (record.ReplicaPolicy, record.NormalRef, error) {
		return record.ReplicaPolicy{}, record.NormalRef{}, err
	}
	raw, err := readBounded(ctx, r.cfg.Backend, r.stageDir(d)+"/"+intentName, record.MaxFrame+256)
	if err != nil {
		return fail(err)
	}
	got, launch, bound, err := decodeIntent(raw)
	if err != nil {
		return fail(err)
	}
	rec, err := record.DecodeNormal(bound)
	if err != nil {
		return fail(errors.Join(ErrStagingBlocked, err))
	}
	ref, err := record.NormalReference(bound)
	if err != nil {
		return fail(errors.Join(ErrStagingBlocked, err))
	}
	p, ok := rec.Payload.(record.ReplicaPolicy)
	if !ok || got != d || launch.Node != r.cfg.Self.Node || p.Replica != r.cfg.Self.Node || p.Volume != r.vol.Volume || p.Checkpoint == nil || *p.Checkpoint != d {
		return fail(fmt.Errorf("receiver: stage intent does not bind this replica and %x: %w", d, ErrStagingBlocked))
	}
	return p, ref, nil
}

func (r *Receiver) stageDir(d record.Hash) string {
	return StageDirectory(r.cfg.Authority.Cluster, r.vol.Volume, r.vol.Generation, d)
}

// retireStep unlinks names in dir, syncs dir, and with rmdir removes it.
type retireStep struct {
	dir   string
	names []string
	rmdir bool
}

// superseded reports whether a stage under p may go beside the installed policy top. current is
// the installed authority.
func superseded(p, top record.ReplicaPolicy, current record.Hash) bool {
	return p.Serial < top.Serial && (p.Authority != current || top.Authority == current)
}

// retireStage removes the stage and install root of d if its policy is superseded by
// the installed one. It returns whether it did, and how many tmp-* files went.
func (r *Receiver) retireStage(ctx context.Context, d record.Hash, top record.ReplicaPolicy) (bool, int, error) {
	present, err := exists(ctx, r.cfg.Backend, r.stageDir(d)+"/"+intentName)
	if err != nil {
		return false, 0, err
	}
	if present {
		p, _, err := r.stagePolicy(ctx, d)
		if err != nil {
			return false, 0, err
		}
		current, err := record.NormalAuthorityHash(r.cfg.Authority)
		if err != nil || !superseded(p, top, current) {
			return false, 0, err
		}
	}
	steps, err := r.surveyStage(ctx, d, present)
	if err != nil {
		return false, 0, err
	}
	temps := 0
	for _, s := range steps {
		n, err := r.retireFiles(ctx, s)
		temps += n
		if err != nil {
			return false, temps, err
		}
	}
	return present, temps, r.cfg.Backend.SyncDir(ctx, r.gatedDir())
}

func (r *Receiver) retireFiles(ctx context.Context, s retireStep) (temps int, err error) {
	for _, name := range s.names {
		if err := r.cfg.Backend.Unlink(ctx, s.dir+"/"+name); err != nil {
			return temps, err
		}
		if stageTemp.MatchString(name) {
			temps++
		}
	}
	if err := r.cfg.Backend.SyncDir(ctx, s.dir); err != nil {
		return temps, err
	}
	b, ok := r.cfg.Backend.(interface {
		Rmdir(context.Context, string) error
	})
	if !s.rmdir || !ok {
		return temps, nil // an empty directory may stay
	}
	return temps, b.Rmdir(ctx, s.dir)
}

// retireTemps removes the tmp-* files directly in dir. The caller holds
// resyncMu, so no publication of this receiver is under way.
func (r *Receiver) retireTemps(ctx context.Context, dir string) (int, error) {
	names, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return 0, err
	}
	names = slices.DeleteFunc(names, func(name string) bool { return !stageTemp.MatchString(name) })
	// Synced also without a name: an earlier call's sync may have failed.
	n, err := r.retireFiles(ctx, retireStep{dir: dir, names: names})
	if n == 0 && errors.Is(err, fs.ErrNotExist) {
		return 0, nil // nothing was ever published
	}
	return n, err
}

// surveyStage checks every file of d's stage and install root and returns the
// order in which they go: the install root, the indirect claims, the direct
// files, the manifest, INTENT. A file that fails its check, that no stage
// writes, or that can no longer be checked because what vouches for it is
// missing makes it ErrStagingBlocked.
func (r *Receiver) surveyStage(ctx context.Context, d record.Hash, intent bool) ([]retireStep, error) {
	p := &stagePlan{d: d, dir: r.stageDir(d), tables: map[string][]byte{}}
	manifest, err := r.surveyManifest(ctx, p)
	if err != nil {
		return nil, err
	}
	if manifest && !intent {
		return nil, unknownFile(p.dir + "/" + manifestName)
	}
	direct := len(p.refs)
	if manifest {
		if err := r.surveyClaims(ctx, p); err != nil {
			return nil, err
		}
	}
	steps, err := r.surveyRoot(ctx, p)
	if err != nil {
		return nil, err
	}
	names, err := listNames(ctx, r.cfg.Backend, p.dir)
	if err != nil {
		return nil, err
	}
	return r.surveyChunks(ctx, p, direct, steps, names, intent)
}

// The stage may still be missing some baseline chunks. Then no indirect
// file can be vouched for, and surveyChunks refuses any that it finds.
func (r *Receiver) surveyClaims(ctx context.Context, p *stagePlan) error {
	a := p.m.Baseline
	err := r.ensureTable(ctx, p, nil, a)
	if err == nil {
		err = r.ensureChunks(ctx, p, nil, a)
	}
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	p.refs, err = r.stagedRefs(ctx, p)
	return err
}

// Keep the baseline chunks until all claim directories, their tables and
// the STAGED record naming them have gone. An interrupted retirement then
// always has the names it needs to check whatever is left.
func (r *Receiver) surveyChunks(ctx context.Context, p *stagePlan, direct int, steps []retireStep, names []string, intent bool) ([]retireStep, error) {
	manifest := direct != 0
	if manifest && slices.Contains(names, stagedName) {
		want := encodeStaged(p.d, p.refs)
		if got, err := readBounded(ctx, r.cfg.Backend, p.dir+"/"+stagedName, int64(len(want))); err != nil || !bytes.Equal(got, want) {
			return nil, errors.Join(fmt.Errorf("receiver: %s/%s corrupt: %w", p.dir, stagedName, ErrStagingBlocked), err)
		}
		steps = append(steps, retireStep{dir: p.dir, names: []string{stagedName}})
		names = slices.DeleteFunc(names, func(name string) bool { return name == stagedName })
	}
	for _, group := range [][]record.ArtifactRef{p.refs[direct:], p.refs[:direct]} {
		var tables []string
		for _, a := range group {
			step, table, err := r.surveyArtifact(ctx, p, a)
			if err != nil {
				return nil, err
			}
			if slices.Contains(names, a.Name) {
				steps = append(steps, step)
			}
			if table {
				tables = append(tables, a.Name+".chunks")
			}
			names = slices.DeleteFunc(names, func(name string) bool { return name == a.Name || table && name == a.Name+".chunks" })
		}
		if len(group) > 0 {
			steps = append(steps, retireStep{dir: p.dir, names: tables})
		}
	}
	var last []string
	for _, name := range names {
		if stageTemp.MatchString(name) {
			last = append(last, name)
		} else if name != manifestName && name != intentName {
			// An artifact directory that an earlier call emptied but could not remove.
			if !r.emptyDir(ctx, p.dir+"/"+name) {
				return nil, unknownFile(p.dir + "/" + name)
			}
			steps = append(steps, retireStep{dir: p.dir + "/" + name, rmdir: true})
		}
	}
	return append(steps, finalSteps(p.dir, last, manifest, intent)...), nil
}

// finalSteps end in the stage directory itself; it has a name only if INTENT
// or something else is still in it, or an earlier call could not remove it.
func finalSteps(dir string, last []string, manifest, intent bool) []retireStep {
	steps := []retireStep{{dir: dir, names: last}}
	if manifest {
		steps = append(steps, retireStep{dir: dir, names: []string{manifestName}})
	}
	if intent {
		steps = append(steps, retireStep{dir: dir, names: []string{intentName}})
	}
	steps[len(steps)-1].rmdir = true
	return steps
}

// emptyDir is false for a file and for whatever cannot be listed.
func (r *Receiver) emptyDir(ctx context.Context, dir string) bool {
	names, err := listNames(ctx, r.cfg.Backend, dir)
	return err == nil && len(names) == 0
}

func unknownFile(name string) error {
	return fmt.Errorf("receiver: %s cannot be judged: %w", name, ErrStagingBlocked)
}

// surveyManifest reads a present manifest into p.
func (r *Receiver) surveyManifest(ctx context.Context, p *stagePlan) (bool, error) {
	present, err := exists(ctx, r.cfg.Backend, p.dir+"/"+manifestName)
	if err != nil || !present {
		return false, err
	}
	if p.m, err = r.readManifest(ctx, p.d); err == nil {
		p.refs, err = stageArtifacts(p.m)
	}
	if err != nil {
		return false, errors.Join(fmt.Errorf("receiver: stage manifest: %w", ErrStagingBlocked), err)
	}
	return true, nil
}

// surveyRoot checks the install root of p, if any.
func (r *Receiver) surveyRoot(ctx context.Context, p *stagePlan) ([]retireStep, error) {
	dir := r.installDir(p.d)
	if present, err := exists(ctx, r.cfg.Backend, dir); err != nil || !present {
		return nil, err
	}
	names, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if stageTemp.MatchString(name) {
			continue
		}
		i := slices.IndexFunc(p.refs, func(a record.ArtifactRef) bool { return a.Name == name })
		if i < 0 {
			return nil, unknownFile(dir + "/" + name)
		}
		if err := verifyWhole(ctx, r.cfg.Backend, dir+"/"+name, p.refs[i]); err != nil {
			return nil, err
		}
	}
	return []retireStep{{dir: dir, names: names, rmdir: true}}, nil
}

// surveyArtifact checks the table and every present chunk of a.
func (r *Receiver) surveyArtifact(ctx context.Context, p *stagePlan, a record.ArtifactRef) (retireStep, bool, error) {
	step := retireStep{dir: p.dir + "/" + a.Name, rmdir: true}
	names, err := listNames(ctx, r.cfg.Backend, step.dir)
	if err != nil {
		return step, false, err
	}
	step.names = names
	table := true
	if err := r.ensureTable(ctx, p, nil, a); errors.Is(err, errMissing) {
		table = false
	} else if err != nil {
		return step, false, err
	} else if err := r.ensureChunks(ctx, p, nil, a); err != nil && !errors.Is(err, errMissing) {
		return step, false, err
	}
	for _, name := range names {
		if !stageTemp.MatchString(name) && (!table || !isChunk(a, name)) {
			return step, false, unknownFile(step.dir + "/" + name)
		}
	}
	return step, table, nil
}

func isChunk(a record.ArtifactRef, name string) bool {
	var i uint64
	if _, err := fmt.Sscanf(name, "%d.chunk", &i); err != nil {
		return false
	}
	return i < chunkCount(a) && name == chunkName(i)
}

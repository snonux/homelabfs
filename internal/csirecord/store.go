package csirecord

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"math"
	"os"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// claimAttempts bounds the reads and swaps of one call. A call that keeps
// losing the race returns coord.ErrConflict and is repeated by the caller.
const claimAttempts = 3

// Store is one worker's durable records at its colocated host. Its directory
// must belong to it alone, and the caller must hold the daemon's exclusive
// lifetime lock: the file has no lock of its own. Safe for concurrent use.
// A call never waits for another call on the same volume; it gets ErrBusy.
type Store struct {
	fs          vfs.FS
	claims      ClaimStore
	incarnation ID
	owner       owner

	mu     sync.Mutex
	doc    document
	failed error
	busy   map[ID]bool
}

// Create writes the first, empty record file. It is a separate setup step:
// Open never replaces a missing file, because lost records may still have
// mounts and a claim. store must be a fresh random ID, never reused for the
// same worker. An existing file is fs.ErrExist.
func Create(ctx context.Context, fs vfs.FS, cluster, store ID, worker string) error {
	f, err := fs.Open(ctx, recordName, os.O_RDONLY, 0)
	if err == nil {
		return errors.Join(iofs.ErrExist, f.Close())
	}
	if !errors.Is(err, iofs.ErrNotExist) {
		return err
	}
	if !cluster.Valid() || !store.Valid() || !validName(worker) {
		return fmt.Errorf("%w: record store identity", ErrInvalid)
	}
	data, err := encodeDocument(document{Format: recordFormat, Cluster: cluster, Store: store, Worker: worker, Stages: []Stage{}})
	if err != nil {
		return err
	}
	return writeRecords(ctx, fs, data)
}

// Open loads the records for one daemon lifetime with a fresh incarnation. It
// writes them back before trusting them: what a killed process left visible
// may not be durable yet. Every loaded stage needs Readopt before any other
// call accepts it.
func Open(ctx context.Context, fs vfs.FS, claims ClaimStore, incarnation ID) (*Store, error) {
	d, err := readRecords(ctx, fs)
	if err != nil {
		return nil, err
	}
	if !incarnation.Valid() || claims == nil || claims.clusterID() != d.Cluster {
		return nil, fmt.Errorf("%w: incarnation or claim store", ErrInvalid)
	}
	for _, s := range d.Stages {
		if s.SharedReaders != (formatOf(claims) == readerFormat) {
			return nil, fmt.Errorf("%w: shared_readers differs from stage %d", ErrInvalid, s.Generation)
		}
		if s.Authority.Incarnation == incarnation {
			return nil, fmt.Errorf("%w: incarnation was used before", ErrStaleAuthority)
		}
	}
	data, err := encodeDocument(d)
	if err != nil {
		return nil, err
	}
	if err := writeRecords(ctx, fs, data); err != nil {
		return nil, err
	}
	return &Store{fs: fs, claims: claims, incarnation: incarnation, owner: owner{Worker: d.Worker, Store: d.Store}, doc: d, busy: map[ID]bool{}}, nil
}

// Worker is the worker whose records these are.
func (s *Store) Worker() string { return s.owner.Worker }

// LastStage is the largest stage generation this record file ever allocated. If it
// is not zero, the claim of a volume staged here has existed.
func (s *Store) LastStage() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc.LastStage
}

// Incarnation is the daemon incarnation the store was opened with.
func (s *Store) Incarnation() ID { return s.incarnation }

// Stages returns a copy of every current stage, ascending by volume.
func (s *Store) Stages() []Stage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc.clone().Stages
}

// Current returns a copy of the volume's current stage.
func (s *Store) Current(volume ID) (Stage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.doc.find(volume)
	if !ok {
		return Stage{}, false
	}
	return s.doc.Stages[i].clone(), true
}

// begin claims the volume for one call and returns its current stage, nil if
// there is none. The stage cannot change until done runs.
func (s *Store) begin(volume ID) (cur *Stage, done func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return nil, nil, s.failed
	}
	if s.busy[volume] {
		return nil, nil, ErrBusy
	}
	s.busy[volume] = true
	if i, ok := s.doc.find(volume); ok {
		c := s.doc.Stages[i].clone()
		cur = &c
	}
	return cur, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.busy, volume)
	}, nil
}

// update makes one durable step. If the write fails, its outcome is unknown,
// so the store refuses every later call.
func (s *Store) update(ctx context.Context, change func(*document) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return s.failed
	}
	next := s.doc.clone()
	if err := change(&next); err != nil {
		return err
	}
	data, err := encodeDocument(next)
	if err != nil {
		return err
	}
	if err := writeRecords(ctx, s.fs, data); err != nil {
		s.failed = fmt.Errorf("%w: %w", ErrFailed, err)
		return s.failed
	}
	s.doc = next
	return nil
}

// put stores the volume's stage; remove deletes it.
func (s *Store) put(ctx context.Context, stage Stage) error {
	return s.update(ctx, func(d *document) error {
		if i, ok := d.find(stage.Volume); ok {
			d.Stages[i] = stage
		} else {
			d.Stages = slices.Insert(d.Stages, i, stage)
		}
		d.LastStage = max(d.LastStage, stage.Generation)
		return nil
	})
}

func (s *Store) remove(ctx context.Context, volume ID) error {
	return s.update(ctx, func(d *document) error {
		if i, ok := d.find(volume); ok {
			d.Stages = slices.Delete(d.Stages, i, i+1)
		}
		return nil
	})
}

// adopted refuses an authority other than the one the stage was adopted under.
func (s *Store) adopted(cur Stage, a Authority) error {
	if a.Incarnation != s.incarnation || cur.Authority != a {
		return ErrStaleAuthority
	}
	return nil
}

// Readopt puts the volume's stage under a newer export authority: after every
// daemon restart and every authority transition. For a stage that holds a
// claim it first checks the claim store, so nil means that a Staged stage may
// be served. coord.ErrUnavailable means keep waiting (JUKEBOX); ErrClaimHeld
// and ErrClaimMismatch mean this host must not serve the view. A Releasing stage
// is refused only for a claim that this host's release cannot have left.
func (s *Store) Readopt(ctx context.Context, volume ID, a Authority) error {
	if err := a.Check(); err != nil {
		return err
	}
	cur, done, err := s.begin(volume)
	if err != nil {
		return err
	}
	defer done()
	if cur == nil {
		return ErrNotStaged
	}
	old := cur.Authority
	if a.Incarnation != s.incarnation || old.Incarnation == a.Incarnation && (a.Epoch < old.Epoch || a.Epoch == old.Epoch && a != old) {
		return ErrStaleAuthority
	}
	if err := cur.servable(); err != nil {
		return err
	}
	if cur.WasComplete() {
		// The release reads the claim again, so of a Releasing stage only another holder matters.
		if _, err := s.verify(ctx, *cur); err != nil && (cur.State != Releasing || passedOn(err)) {
			return err
		}
	}
	if a == old {
		return nil
	}
	cur.Authority = a
	return s.put(ctx, *cur)
}

// Look reads the claim and judges it as Readopt does, but needs no authority and changes
// nothing. The claim is the one that was judged. Without a stage that was complete there is
// nothing to judge.
func (s *Store) Look(ctx context.Context, volume ID) (Claim, error) {
	cur, done, err := s.begin(volume)
	if err != nil {
		return Claim{}, err
	}
	defer done()
	if cur == nil || !cur.WasComplete() {
		r, err := ReadClaim(ctx, s.claims, volume)
		return r.Claim, err
	}
	return s.verify(ctx, *cur)
}

// verify requires the claim to name the stage now or, for a Releasing one, to show its release.
func (s *Store) verify(ctx context.Context, cur Stage) (Claim, error) {
	r, err := ReadClaim(ctx, s.claims, cur.Volume)
	if err != nil {
		return r.Claim, err
	}
	ok, err := r.Claim.names(s.owner, cur)
	if ok || err != nil || cur.State == Releasing && r.Claim.released(cur) {
		return r.Claim, err
	}
	return r.Claim, r.Claim.denies(s.owner, cur)
}

// released reports that the claim, which does not name the stage, can be what its release left,
// also if another worker has staged since.
func (c Claim) released(cur Stage) bool {
	return c.Highest >= cur.Generation && c.unproven(cur.Generation) == (cur.End == Rebooted)
}

// passedOn reports that err, from a look at the claim, says that the right may have passed on.
func passedOn(err error) bool {
	return (errors.Is(err, ErrClaimHeld) || errors.Is(err, ErrClaimMismatch)) && !errors.Is(err, ErrClaimFree) && !errors.Is(err, ErrClaimOlder)
}

// denies says what a claim shows that does not name the stage: another holder, only an older
// copy (ErrClaimFree, ErrClaimOlder), or that the right may have passed on.
func (c Claim) denies(o owner, cur Stage) error {
	if c.Worker != "" && c.Worker != o.Worker {
		return fmt.Errorf("%w: %s", ErrClaimHeld, c.Worker)
	}
	switch older := c.Highest < cur.Generation; {
	case older && c.Worker == "":
		return fmt.Errorf("%w: %w: stage %d", ErrClaimMismatch, ErrClaimFree, cur.Generation)
	case older && c.Store == o.Store:
		return fmt.Errorf("%w: %w: stage %d", ErrClaimMismatch, ErrClaimOlder, cur.Generation)
	}
	return fmt.Errorf("%w: claim does not name stage %d", ErrClaimMismatch, cur.Generation)
}

// Stage records the stage and takes the volume's claim, and returns the stage
// generation. The caller has already proved that the guest has no older mount
// of the view. An identical request returns the same generation. After an
// unknown outcome the same request resumes.
//
// installed is the view's export authority as the daemon has it now, never a
// value from the request: r.Authority is what the guest was told, and anything
// but an exact match is ErrStaleAuthority before the claim is read. A recorded
// authority that was never installed could be neither readopted nor ended.
//
// Order: the generation is durable here before the claim can name it, so a
// claim never names a stage its holder does not know.
func (s *Store) Stage(ctx context.Context, r StageRequest, installed Authority) (uint64, error) {
	if err := r.Check(); err != nil {
		return 0, err
	}
	if r.Authority.Incarnation != s.incarnation || r.Authority != installed {
		return 0, ErrStaleAuthority
	}
	cur, done, err := s.begin(r.Volume)
	if err != nil {
		return 0, err
	}
	defer done()
	if cur != nil {
		switch {
		case cur.State == Closing || cur.State == Releasing:
			return 0, ErrEnding
		case cur.View != r.View || cur.Boot != r.Boot || cur.ReadOnly != r.Mode.ReadOnly():
			return 0, fmt.Errorf("%w: generation %d", ErrStaged, cur.Generation)
		}
		if err := s.adopted(*cur, r.Authority); err != nil {
			return 0, err
		}
		if err := cur.servable(); err != nil {
			return 0, err
		}
		if cur.State == Staged {
			_, err := s.verify(ctx, *cur)
			return cur.Generation, err
		}
	}
	return s.takeClaim(ctx, cur, r)
}

// takeClaim drives a Claiming stage, or none yet, to Staged.
func (s *Store) takeClaim(ctx context.Context, cur *Stage, r StageRequest) (uint64, error) {
	for range claimAttempts {
		c, err := ReadClaim(ctx, s.claims, r.Volume)
		if err != nil {
			return 0, err
		}
		if cur != nil {
			held, err := c.Claim.names(s.owner, *cur)
			if err != nil {
				return 0, err
			}
			if held {
				cur.State = Staged
				return cur.Generation, s.put(ctx, *cur)
			}
		}
		if err := c.Claim.takeable(s.owner, r.Mode.ReadOnly()); err != nil {
			// Another holder moved the revision, so no earlier swap of ours can
			// still commit and the intent has nothing left to protect.
			if cur != nil && errors.Is(err, ErrClaimHeld) {
				err = errors.Join(err, s.remove(ctx, r.Volume))
			}
			return 0, err
		}
		if cur == nil || cur.Generation <= c.Claim.Highest {
			generation, err := s.nextStage(c.Claim.Highest)
			if err != nil {
				return 0, err
			}
			cur = &Stage{Volume: r.Volume, View: r.View, Boot: r.Boot, Generation: generation, State: Claiming, ReadOnly: r.Mode.ReadOnly(), SharedReaders: c.Claim.Format == readerFormat, Authority: r.Authority, Publications: []Publication{}}
			if err := s.put(ctx, *cur); err != nil {
				return 0, err
			}
		}
		switch err := swapClaim(ctx, s.claims, c, c.Claim.take(s.owner, *cur)); {
		case err == nil:
			cur.State = Staged
			return cur.Generation, s.put(ctx, *cur)
		case !errors.Is(err, coord.ErrConflict):
			return 0, err
		}
	}
	return 0, coord.ErrConflict
}

// nextStage is above every generation of this host and above the claim's
// Highest as it was read. Another host can allocate the same one meanwhile.
func (s *Store) nextStage(highest uint64) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := max(s.doc.LastStage, highest)
	if last == math.MaxUint64 {
		return 0, fmt.Errorf("%w: stage generation", ErrExhausted)
	}
	return last + 1, nil
}

// Unstage ends a stage whose normal umount the node service proved, and
// releases the claim. revoke must revoke the view's front end and return nil
// only once no more successful reply can leave (Quiesced); it may run again
// after an interruption. The generation is retired before the claim is
// released. A retired or older generation is a successful no-op, from any guest
// boot. The current stage of another boot than r.Boot is ErrOtherBoot, and
// nothing changes: a reboot is no umount, so only EndBoot ends that stage.
//
// A stage with the mark Refused ends only if its claim is another's or was released since:
// a claim that names it again is not freed (ErrClaimNamed). Then the stage stays Releasing
// until an operator ends it (EndRefused).
//
// If the guest reboots after its Unstage was recorded but not finished, EndBoot
// gives ErrEnding. The daemon then finishes the Unstage itself, with the boot
// from the record.
func (s *Store) Unstage(ctx context.Context, r StageRef, a Authority, revoke func(context.Context) error) error {
	return s.end(ctx, r, a, Unmounted, revoke)
}

// EndBoot ends a stage because the host itself saw the guest's old VM process
// end. A new boot ID or the guest's word is not enough. The stage's
// publications end with it. The claim keeps the stage as unproven: this worker
// may stage again, every other worker stays blocked.
func (s *Store) EndBoot(ctx context.Context, r StageRef, a Authority, revoke func(context.Context) error) error {
	return s.end(ctx, r, a, Rebooted, revoke)
}

func (s *Store) end(ctx context.Context, r StageRef, a Authority, end End, revoke func(context.Context) error) error {
	if err := errors.Join(r.Check(), a.Check()); err != nil {
		return err
	}
	if revoke == nil {
		return fmt.Errorf("%w: no revocation", ErrInvalid)
	}
	cur, done, err := s.begin(r.Volume)
	if err != nil {
		return err
	}
	defer done()
	if err := s.compare(cur, r); err != nil {
		if errors.Is(err, ErrNotStaged) {
			return nil
		}
		return err
	}
	if err := s.adopted(*cur, a); err != nil {
		return err
	}
	switch cur.State {
	case Claiming, Staged:
		if cur.State == Claiming {
			end = Abandoned
		} else if end == Unmounted && len(cur.Publications) != 0 {
			return ErrPublished
		}
		cur.State, cur.End, cur.Publications = Closing, end, []Publication{}
		if err := s.put(ctx, *cur); err != nil {
			return err
		}
	default:
		if cur.End != end && cur.End != Abandoned {
			return fmt.Errorf("%w: %s", ErrEnding, cur.End)
		}
	}
	release := s.release
	if cur.Refused {
		release = func(ctx context.Context, cur Stage) error { return s.releaseRefused(ctx, cur, false) }
	}
	return s.finish(ctx, cur, revoke, release)
}

// finish takes a Closing or Releasing stage to its end. release gives up its claim.
func (s *Store) finish(ctx context.Context, cur *Stage, revoke func(context.Context) error, release func(context.Context, Stage) error) error {
	if cur.State == Closing {
		if err := revoke(ctx); err != nil {
			return fmt.Errorf("revoke stage %d: %w", cur.Generation, err)
		}
		cur.State = Releasing
		if err := s.put(ctx, *cur); err != nil {
			return err
		}
	}
	if err := release(ctx, *cur); err != nil {
		return err
	}
	return s.remove(ctx, cur.Volume)
}

// compare returns nil if r names the current stage, ErrNotStaged if that
// generation is retired or older, whatever boot r names, and a refusal
// otherwise.
func (s *Store) compare(cur *Stage, r StageRef) error {
	if cur == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Stage > s.doc.LastStage {
			return ErrUnknownGeneration
		}
		return ErrNotStaged
	}
	switch {
	case r.Stage < cur.Generation:
		return ErrNotStaged
	case r.Stage > cur.Generation:
		return ErrUnknownGeneration
	case r.View != cur.View:
		return ErrMismatch
	case r.Boot != cur.Boot:
		return ErrOtherBoot
	}
	return nil
}

// release takes a Releasing stage out of the claim. It is complete when the
// claim shows the result, whoever made it visible.
func (s *Store) release(ctx context.Context, cur Stage) error {
	for range claimAttempts {
		r, err := ReadClaim(ctx, s.claims, cur.Volume)
		if err != nil {
			return err
		}
		c := r.Claim
		held, err := c.names(s.owner, cur)
		if err != nil {
			return err
		}
		switch {
		case held:
			c = c.endStage(cur)
		case cur.End == Abandoned && c.takeable(s.owner, cur.ReadOnly) == nil && c.Highest < cur.Generation:
			// The claim's own swap may still be on its way. Moving the revision
			// makes it lose; raising Highest retires the generation.
			c.Highest = cur.Generation
		case cur.End == Abandoned:
			return nil
		case !c.released(cur):
			return fmt.Errorf("%w: stage %d was never released: %w", ErrClaimMismatch, cur.Generation, c.denies(s.owner, cur))
		default:
			return nil
		}
		if err := swapClaim(ctx, s.claims, r, c); !errors.Is(err, coord.ErrConflict) {
			return err
		}
	}
	return coord.ErrConflict
}

// Publish records a pod target under the named stage and returns its
// publication generation; only then may the bind mount appear. An identical
// request returns the same generation. A stage of another guest boot than
// r.Boot is ErrOtherBoot: its mount is gone. A mode of the other kind than the
// stage's is ErrModeRefused.
func (s *Store) Publish(ctx context.Context, r PublishRequest) (uint64, error) {
	if err := r.Check(); err != nil {
		return 0, err
	}
	cur, done, err := s.begin(r.Volume)
	if err != nil {
		return 0, err
	}
	defer done()
	if err := s.compare(cur, r.StageRef); err != nil {
		return 0, err
	}
	if err := s.adopted(*cur, r.Authority); err != nil {
		return 0, err
	}
	if cur.State != Staged {
		return 0, fmt.Errorf("%w: %s", ErrNotStaged, cur.State)
	}
	if cur.ReadOnly != r.Mode.ReadOnly() {
		return 0, fmt.Errorf("%w: %s under stage %d", ErrModeRefused, r.Mode, cur.Generation)
	}
	if err := cur.servable(); err != nil {
		return 0, err
	}
	for _, p := range cur.Publications {
		if r.matches(p) {
			return p.Generation, nil
		}
	}
	var generation uint64
	err = s.update(ctx, func(d *document) error {
		for _, stage := range d.Stages {
			if slices.ContainsFunc(stage.Publications, func(p Publication) bool { return p.Target == r.Target }) {
				return ErrTargetBusy
			}
		}
		if d.LastPublication == math.MaxUint64 {
			return fmt.Errorf("%w: publication generation", ErrExhausted)
		}
		d.LastPublication++
		generation = d.LastPublication
		i, _ := d.find(r.Volume)
		d.Stages[i].Publications = append(d.Stages[i].Publications, Publication{Generation: generation, Pod: r.Pod, Target: r.Target, Mode: r.Mode})
		return nil
	})
	return generation, err
}

// Unpublish retires a publication whose bind mount the node service has
// removed. A retired or older generation is a successful no-op, from any guest
// boot, so a stale call never revokes a newer mount. A live publication of
// another boot is ErrOtherBoot; it ends with its stage in EndBoot.
func (s *Store) Unpublish(ctx context.Context, r PublishRequest, generation uint64) error {
	if err := r.Check(); err != nil {
		return err
	}
	cur, done, err := s.begin(r.Volume)
	if err != nil {
		return err
	}
	defer done()
	s.mu.Lock()
	last := s.doc.LastPublication
	var live *Publication
	for _, stage := range s.doc.Stages {
		for _, p := range stage.Publications {
			if p.Generation == generation {
				live = &p
				if stage.Volume != r.Volume || stage.View != r.View || stage.Generation != r.Stage || !r.matches(p) {
					s.mu.Unlock()
					return ErrMismatch
				}
			}
		}
	}
	s.mu.Unlock()
	if generation == 0 || generation > last {
		return ErrUnknownGeneration
	}
	if live == nil {
		return nil
	}
	if r.Boot != cur.Boot {
		return ErrOtherBoot
	}
	if err := s.adopted(*cur, r.Authority); err != nil {
		return err
	}
	cur.Publications = slices.DeleteFunc(cur.Publications, func(p Publication) bool { return p.Generation == generation })
	return s.put(ctx, *cur)
}

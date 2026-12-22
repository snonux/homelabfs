package csirecord

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

var errKilled = errors.New("killed")

// killer counts every durable step of the process: each file system change,
// each barrier, each claim swap and each revocation. At step at the process
// dies before or after the step takes effect; nothing works after that.
type killer struct {
	n, at int
	after bool
	dead  bool
	names []string
}

func (k *killer) do(name string, step func() error) error {
	if k.dead {
		return errKilled
	}
	k.n++
	k.names = append(k.names, name)
	if k.n != k.at {
		return step()
	}
	k.dead = true
	if k.after {
		_ = step()
	}
	return errKilled
}

type killFS struct {
	vfs.FS
	k *killer
}
type killFile struct {
	vfs.File
	k *killer
}

func (f killFS) Open(ctx context.Context, name string, flag int, perm iofs.FileMode) (file vfs.File, err error) {
	if flag == 0 {
		if f.k.dead {
			return nil, errKilled
		}
		return f.FS.Open(ctx, name, flag, perm)
	}
	err = f.k.do("create", func() error { file, err = f.FS.Open(ctx, name, flag, perm); return err })
	return killFile{file, f.k}, err
}
func (f killFS) Rename(ctx context.Context, from, to string) error {
	return f.k.do("rename", func() error { return f.FS.Rename(ctx, from, to) })
}
func (f killFS) SyncDir(ctx context.Context, name string) error {
	return f.k.do("syncdir", func() error { return f.FS.SyncDir(ctx, name) })
}
func (f killFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	err = f.k.do("write", func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}
func (f killFile) Sync(ctx context.Context) error {
	return f.k.do("sync", func() error { return f.File.Sync(ctx) })
}
func (f killFile) Close() error {
	if f.File == nil {
		return nil
	}
	return f.File.Close()
}

type killClaims struct {
	*MemoryClaims
	w *crashWorld
}

func (c killClaims) get(ctx context.Context, v ID) (ClaimRecord, error) {
	if c.w.k.dead {
		return ClaimRecord{}, errKilled
	}
	return c.MemoryClaims.get(ctx, v)
}

func (c killClaims) swap(ctx context.Context, revision int64, next Claim) error {
	old, err := c.MemoryClaims.get(ctx, next.Volume)
	if err != nil {
		return err
	}
	if old.Claim.Stage != 0 && next.Stage != old.Claim.Stage && !c.w.revoked[old.Claim.Stage] {
		c.w.t.Fatalf("%s: claim left stage %d before its front end was revoked", c.w.name, old.Claim.Stage)
	}
	return c.w.k.do("swap", func() error { return c.MemoryClaims.swap(ctx, revision, next) })
}

type crashWorld struct {
	t       *testing.T
	name    string
	k       *killer
	fs      *vfs.Simulator
	claims  *MemoryClaims
	store   *Store
	process bool // kill the process first, lose power only after the reopen
	boot    byte
	revoked map[uint64]bool
	// kills are later deaths, counted in steps after the previous one.
	kills []int
	// What completed calls have promised.
	stage uint64
	guest ID // the boot that staged it
	pubs  map[uint64]bool
}

func (w *crashWorld) auth() Authority { return auth(w.boot, 1) }

func (w *crashWorld) open() error {
	w.boot++
	s, err := Open(w.t.Context(), killFS{w.fs, w.k}, killClaims{w.claims, w}, tid(w.boot))
	if err != nil {
		return err
	}
	w.store = s
	for _, stage := range s.Stages() {
		if err := s.Readopt(w.t.Context(), stage.Volume, w.auth()); err != nil {
			return err
		}
	}
	return nil
}

// restart is the power loss and what must hold right after it.
func (w *crashWorld) restart() {
	w.k.dead, w.k.at = false, 0
	if len(w.kills) > 0 {
		w.k.at, w.kills = w.k.n+w.kills[0], w.kills[1:]
	}
	if w.process {
		free := &killer{}
		peek := func() []Stage {
			s, err := Open(w.t.Context(), killFS{w.fs, free}, w.claims, tid(200))
			if errors.Is(err, ErrNoRecords) {
				return nil
			}
			if err != nil {
				w.t.Fatalf("%s: reopen: %v", w.name, err)
			}
			return s.Stages()
		}
		seen := peek()
		w.fs.Crash()
		if again := peek(); !reflect.DeepEqual(seen, again) {
			w.t.Fatalf("%s: Open trusted records that a power loss took back:\n%+v\n%+v", w.name, seen, again)
		}
	}
	w.fs.Crash()
	if w.stage != 0 && !w.revoked[w.stage] {
		c, err := w.claims.get(w.t.Context(), volA)
		if err != nil || c.Claim.Worker != "r0" || c.Claim.Stage != w.stage {
			w.t.Fatalf("%s: completed stage %d lost its claim: %+v %v", w.name, w.stage, c.Claim, err)
		}
	}
}

// run repeats one call until it completes, restarting after every death.
func (w *crashWorld) run(call func(*Store) error) {
	for range 20 {
		var err error
		if w.store == nil {
			err = w.open()
			if err == nil {
				w.checkPromises()
			}
		}
		if err == nil {
			err = call(w.store)
		}
		if err == nil {
			return
		}
		if !w.k.dead {
			w.t.Fatalf("%s: %v (steps %v)", w.name, err, w.k.names)
		}
		if !errors.Is(err, errKilled) {
			w.t.Fatalf("%s: a dead process got %v", w.name, err)
		}
		w.restart()
		w.store = nil
	}
	w.t.Fatalf("%s: no progress", w.name)
}

func (w *crashWorld) checkPromises() {
	if w.stage == 0 {
		return
	}
	cur, ok := w.store.Current(volA)
	if !ok && w.revoked[w.stage] {
		return // The interrupted end was already complete.
	}
	if !ok || cur.Generation != w.stage {
		w.t.Fatalf("%s: completed stage %d is lost: %+v", w.name, w.stage, cur)
	}
	// In every state a crash can leave, another boot ends nothing.
	err := w.store.Unstage(w.t.Context(), refBoot(volA, tid(29), w.stage), w.auth(), func(context.Context) error {
		w.t.Fatalf("%s: another boot revoked stage %d", w.name, w.stage)
		return nil
	})
	if again, _ := w.store.Current(volA); !errors.Is(err, ErrOtherBoot) || !reflect.DeepEqual(cur, again) {
		w.t.Fatalf("%s: unstage from another boot: %v, %+v", w.name, err, again)
	}
	have := map[uint64]bool{}
	for _, p := range cur.Publications {
		have[p.Generation] = true
	}
	for g := range w.pubs {
		if cur.State == Staged && !have[g] {
			w.t.Fatalf("%s: completed publication %d is lost: %+v", w.name, g, cur)
		}
	}
}

func (w *crashWorld) pubReq(pod string) PublishRequest {
	r := pubReq(volA, w.stage, pod, w.auth())
	r.StageRef = refBoot(volA, w.guest, w.stage)
	return r
}

// script is the whole life of a volume on one worker. It returns every
// generation the calls answered.
func (w *crashWorld) script() []uint64 {
	ctx := w.t.Context()
	var out []uint64
	for {
		err := Create(ctx, killFS{w.fs, w.k}, testCluster, tid(2), "r0")
		if err == nil || errors.Is(err, iofs.ErrExist) {
			break
		}
		if !w.k.dead {
			w.t.Fatalf("%s: create: %v", w.name, err)
		}
		w.restart()
	}
	stage := func(boot ID) {
		var s uint64
		w.run(func(x *Store) (err error) { s, err = x.stage(ctx, stageReq(volA, boot, w.auth())); return err })
		w.stage, w.guest, w.pubs, out = s, boot, map[uint64]bool{}, append(out, s)
	}
	publish := func(pod string) uint64 {
		var g uint64
		w.run(func(x *Store) (err error) { g, err = x.Publish(ctx, w.pubReq(pod)); return err })
		w.pubs[g], out = true, append(out, g)
		return g
	}
	unpublish := func(pod string, g uint64) {
		delete(w.pubs, g) // Promised no longer once the call has begun.
		w.run(func(x *Store) error { return x.Unpublish(ctx, w.pubReq(pod), g) })
	}
	end := func(call func(*Store, StageRef, func(context.Context) error) error) {
		s := w.stage
		w.run(func(x *Store) error {
			return call(x, refBoot(volA, w.guest, s), func(context.Context) error {
				return w.k.do("revoke", func() error { w.revoked[s] = true; return nil })
			})
		})
		w.stage = 0
	}
	unstage := func(x *Store, r StageRef, f func(context.Context) error) error { return x.Unstage(ctx, r, w.auth(), f) }
	endBoot := func(x *Store, r StageRef, f func(context.Context) error) error { return x.EndBoot(ctx, r, w.auth(), f) }

	stage(boot1)
	g1, g2 := publish("p1"), publish("p2")
	unpublish("p1", g1)
	unpublish("p2", g2)
	end(unstage)
	stage(boot1)
	publish("p1")
	end(endBoot)
	stage(boot2)
	unpublish("p3", publish("p3"))
	end(unstage)
	return out
}

func runCrash(t *testing.T, name string, config vfs.Config, process, after bool, kills ...int) (*crashWorld, []uint64) {
	t.Helper()
	w := &crashWorld{t: t, name: name, k: &killer{after: after}, fs: simFS(t, config), claims: memoryClaims(t, volA), process: process, boot: 50, revoked: map[uint64]bool{}}
	if len(kills) > 0 {
		w.k.at, w.kills = kills[0], kills[1:]
	}
	return w, w.script()
}

// TestCrashAtEveryStep kills the process at each durable step, before and
// after it, and requires the same generations and the same final claim and
// records as an undisturbed run.
func TestCrashAtEveryStep(t *testing.T) {
	clean, wantOut := runCrash(t, "clean", vfs.Config{}, false, false)
	wantClaim, steps := mustClaim(t, clean.claims, volA), clean.k.n
	if wantClaim.Worker != "r0" || wantClaim.Stage != 0 || len(wantClaim.Unproven) != 1 {
		t.Fatalf("clean run: %+v", wantClaim)
	}
	t.Logf("%d durable steps: %v", steps, clean.k.names)
	check := func(t *testing.T, name string, config vfs.Config, process, after bool, kills ...int) {
		w, out := runCrash(t, name, config, process, after, kills...)
		if got := mustClaim(t, w.claims, volA); !reflect.DeepEqual(got, wantClaim) || !reflect.DeepEqual(out, wantOut) || len(w.store.Stages()) != 0 {
			t.Fatalf("%s: claim %+v, generations %v, want %v, stages %+v", name, got, out, wantOut, w.store.Stages())
		}
	}
	configs := []vfs.Config{{}, {DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep}, {DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep}}
	for seed := range uint64(4) {
		configs = append(configs, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	}
	for at := 1; at <= steps; at++ {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			t.Parallel()
			for _, after := range []bool{false, true} {
				for i, config := range configs {
					for _, process := range []bool{false, true} {
						check(t, fmt.Sprintf("step %d %s after=%v config=%d process=%v", at, clean.k.names[at-1], after, i, process), config, process, after, at)
					}
				}
				// A second death during recovery.
				for second := 1; second <= 12; second++ {
					check(t, fmt.Sprintf("step %d %s after=%v then +%d", at, clean.k.names[at-1], after, second), vfs.Config{}, false, after, at, second)
				}
			}
		})
	}
}

// failFS fails one barrier without killing the process.
type failFS struct {
	vfs.FS
	fail bool
}

func (f *failFS) SyncDir(ctx context.Context, name string) error {
	if f.fail {
		f.fail = false
		return iofs.ErrInvalid
	}
	return f.FS.SyncDir(ctx, name)
}

func TestFailedBarrierStopsTheStore(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	_, sim := newHost(t, claims, "r0", 2)
	fs := &failFS{FS: sim}
	x := reopen(t, fs, claims, 110)
	a := auth(110, 1)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	fs.fail = true
	_, err := x.Publish(ctx, pubReq(volA, s, "p1", a))
	want(t, err, ErrFailed, "failed barrier")
	_, err = x.Publish(ctx, pubReq(volA, s, "p1", a))
	want(t, err, ErrFailed, "later call")
	want(t, x.Unstage(ctx, ref(volA, s), a, revoked), ErrFailed, "later unstage")
	x = reopen(t, fs, claims, 111)
	b := auth(111, 1)
	want(t, x.Readopt(ctx, volA, b), nil, "readopt")
	mustPublish(t, x, pubReq(volA, s, "p1", b))
}

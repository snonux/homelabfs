package csirecord

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/vfs"
)

var errFault = errors.New("injected fault")

// faultFS fails one file operation of a write, once, and keeps running. The
// operation has no effect, or takes effect and still reports the failure. A
// short write reports no error at all.
type faultFS struct {
	vfs.FS
	op    string
	after bool
	hit   bool
}
type faultFile struct {
	vfs.File
	f *faultFS
}

func (f *faultFS) do(op string, step func() error) error {
	if op != f.op {
		return step()
	}
	f.op, f.hit = "", true
	if f.after {
		_ = step()
	}
	return errFault
}

func (f *faultFS) Open(ctx context.Context, name string, flag int, perm iofs.FileMode) (file vfs.File, err error) {
	if flag == 0 {
		return f.FS.Open(ctx, name, flag, perm)
	}
	err = f.do("create", func() error { file, err = f.FS.Open(ctx, name, flag, perm); return err })
	return faultFile{file, f}, err
}
func (f *faultFS) Rename(ctx context.Context, from, to string) error {
	return f.do("rename", func() error { return f.FS.Rename(ctx, from, to) })
}
func (f *faultFS) SyncDir(ctx context.Context, name string) error {
	return f.do("syncdir", func() error { return f.FS.SyncDir(ctx, name) })
}
func (f faultFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	if f.f.op == "short" {
		f.f.op, f.f.hit = "", true
		return f.File.WriteAt(ctx, p[:len(p)-1], off)
	}
	err = f.f.do("write", func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}
func (f faultFile) Sync(ctx context.Context) error {
	return f.f.do("sync", func() error { return f.File.Sync(ctx) })
}
func (f faultFile) Close() error { return f.f.do("close", f.File.Close) }

// N1: every failed operation of a write is reported, stops the store, and
// leaves the old or the new records, with and without a power loss after it.
func TestFailedWriteOperations(t *testing.T) {
	ctx := t.Context()
	for _, op := range []string{"create", "write", "short", "sync", "close", "rename", "syncdir"} {
		for _, after := range []bool{false, true} {
			for _, crash := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/after=%v/crash=%v", op, after, crash), func(t *testing.T) {
					claims := memoryClaims(t, volA)
					_, sim := newHost(t, claims, "r0", 2)
					fs := &faultFS{FS: sim}
					x := reopen(t, fs, claims, 110)
					a := auth(110, 1)
					s := mustStage(t, x, stageReq(volA, boot1, a))
					g1 := mustPublish(t, x, pubReq(volA, s, "p1", a))

					fs.op, fs.after = op, after
					_, err := x.Publish(ctx, pubReq(volA, s, "p2", a))
					want(t, err, ErrFailed, "failed write")
					if !fs.hit {
						t.Fatal("no fault injected")
					}
					want(t, x.Unpublish(ctx, pubReq(volA, s, "p1", a), g1), ErrFailed, "later call")
					want(t, x.Readopt(ctx, volA, auth(110, 2)), ErrFailed, "later readoption")
					if cur, ok := x.Current(volA); !ok || len(cur.Publications) != 1 {
						t.Fatalf("listing is not the last durable state: %+v", cur)
					}
					if crash {
						sim.Crash()
					}

					fs.op = op // Opening writes too.
					_, err = Open(ctx, fs, claims, tid(111))
					if err == nil {
						t.Fatal("Open ignored a failed write")
					}
					if crash {
						sim.Crash()
					}
					x = reopen(t, fs, claims, 112)
					b := auth(112, 1)
					want(t, x.Readopt(ctx, volA, b), nil, "readopt")
					if got := mustPublish(t, x, pubReq(volA, s, "p1", b)); got != g1 {
						t.Fatalf("completed publication changed from %d to %d", g1, got)
					}
					if got := mustPublish(t, x, pubReq(volA, s, "p2", b)); got != g1+1 {
						t.Fatalf("resumed publication is %d", got)
					}
				})
			}
		}
	}
}

// N2: a generation another worker's call returned is not returned again.
func TestResumedIntentGetsNewGeneration(t *testing.T) {
	ctx := t.Context()
	claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: true}
	x, _ := newHost(t, claims, "r0", 2)
	y, _ := newHost(t, claims, "r1", 3)
	_, err := x.stage(ctx, stageReq(volA, boot1, auth(102, 1)))
	want(t, err, coord.ErrUnavailable, "lost claim write")
	s := mustStage(t, y, stageReq(volA, boot1, auth(103, 1)))
	if cur, _ := x.Current(volA); cur.Generation != s {
		t.Fatalf("both hosts should have allocated %d, r0 has %d", s, cur.Generation)
	}
	want(t, y.Unstage(ctx, ref(volA, s), auth(103, 1), revoked), nil, "unstage")
	if again := mustStage(t, x, stageReq(volA, boot1, auth(102, 1))); again <= s {
		t.Fatalf("generation %d returned twice, second time as %d", s, again)
	}
}

func TestSwapKeepsHighest(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	setClaim(t, claims, func(c *Claim) { c.Highest = 5 })
	old, err := ReadClaim(ctx, claims, volA)
	want(t, err, nil, "read")
	lower := old.Claim
	lower.Highest = 4
	want(t, swapClaim(ctx, claims, old, lower), ErrClaimMismatch, "falling Highest")
	used := old.Claim.take(owner{Worker: "r0", Store: tid(2)}, Stage{Generation: 5, View: "music-writer", Boot: boot1})
	want(t, swapClaim(ctx, claims, old, used), ErrClaimMismatch, "generation already used")
	if got := mustClaim(t, claims, volA); got.Highest != 5 || got.Worker != "" {
		t.Fatalf("claim: %+v", got)
	}
}

// N3: the end is durable before the front end is touched.
func TestEndIsDurableBeforeRevocation(t *testing.T) {
	for _, end := range []End{Unmounted, Rebooted, Abandoned} {
		t.Run(string(end), func(t *testing.T) {
			ctx := t.Context()
			claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: end == Abandoned}
			x, fs := newHost(t, claims, "r0", 2)
			a := auth(102, 1)
			if _, err := x.stage(ctx, stageReq(volA, boot1, a)); (err != nil) != (end == Abandoned) {
				t.Fatal(err)
			}
			cur, _ := x.Current(volA)
			calls := 0
			check := func(ctx context.Context) error {
				calls++
				fs.Crash() // Only durable bytes survive.
				d, err := readRecords(ctx, fs)
				if err != nil || len(d.Stages) != 1 || d.Stages[0].State != Closing || d.Stages[0].End != end {
					t.Errorf("durable records during revocation: %+v %v", d.Stages, err)
				}
				return nil
			}
			call := x.Unstage
			if end == Rebooted {
				call = x.EndBoot
			}
			want(t, call(ctx, ref(volA, cur.Generation), a, check), nil, "end")
			if calls != 1 {
				t.Fatalf("%d revocations", calls)
			}
		})
	}
}

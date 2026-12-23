package csihost

import (
	"context"
	"errors"
	iofs "io/fs"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/vfs"
)

func tid(b byte) csirecord.ID { var id csirecord.ID; id[0], id[15] = 1, b; return id }

var (
	testCluster  = tid(1)
	volA         = tid(10)
	boot1, boot2 = tid(20), tid(21)
)

const testView = "music-writer"

// claims lets a test exchange the claim store under a running host.
type claims struct{ csirecord.ClaimStore }

func newClaims(t *testing.T) *csirecord.MemoryClaims {
	t.Helper()
	m := csirecord.NewMemoryClaims(testCluster)
	if err := csirecord.ProvisionClaim(t.Context(), m, volA); err != nil {
		t.Fatal(err)
	}
	return m
}

// killFS stops the process at its n-th write step: that step and every later
// one fail. after says that the step itself still happened.
type killFS struct {
	vfs.FS
	left   int // 0: never
	after  bool
	killed bool
}

var errKilled = errors.New("killed")

func (k *killFS) do(step func() error) error {
	if k.killed {
		return errKilled
	}
	if k.left > 0 {
		if k.left--; k.left == 0 {
			k.killed = true
			if k.after {
				_ = step()
			}
			return errKilled
		}
	}
	return step()
}

func (k *killFS) Open(ctx context.Context, name string, flag int, perm iofs.FileMode) (f vfs.File, err error) {
	if flag == 0 {
		return k.FS.Open(ctx, name, flag, perm)
	}
	if err := k.do(func() error { f, err = k.FS.Open(ctx, name, flag, perm); return err }); err != nil {
		if f != nil {
			_ = f.Close()
		}
		return nil, err
	}
	return killFile{f, k}, nil
}
func (k *killFS) Rename(ctx context.Context, from, to string) error {
	return k.do(func() error { return k.FS.Rename(ctx, from, to) })
}
func (k *killFS) SyncDir(ctx context.Context, name string) error {
	return k.do(func() error { return k.FS.SyncDir(ctx, name) })
}

type killFile struct {
	vfs.File
	k *killFS
}

func (f killFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	err = f.k.do(func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}
func (f killFile) Sync(ctx context.Context) error {
	return f.k.do(func() error { return f.File.Sync(ctx) })
}

// fakeLaunches is the host's view of the guest's VM process.
type fakeLaunches struct {
	now  string
	over map[string]bool
	// foreign are launches of a VM that is not observed now.
	foreign map[string]bool
	err     error
	during  func() // runs once, after Current answered following a proof: before the tie
	proved  bool
	looked  func() // runs at every Ended
	// notClient is why there is no proof that the VM is the NFS client; asked are the
	// launches that a proof was asked for.
	notClient error
	asked     []string
}

func (f *fakeLaunches) Client(_ context.Context, l string) error {
	f.asked = append(f.asked, l)
	f.proved = f.notClient == nil
	return f.notClient
}

func (f *fakeLaunches) Current(context.Context) (string, error) {
	now := f.now
	if f.during != nil && f.proved {
		defer f.during()
		f.during = nil
	}
	return now, f.err
}
func (f *fakeLaunches) Ended(_ context.Context, l string) (bool, error) {
	if f.looked != nil {
		f.looked()
	}
	return f.over[l], f.err
}

func (f *fakeLaunches) Mine(l string) bool { return !f.foreign[l] }

// reboot ends the current process and starts the next.
func (f *fakeLaunches) reboot() { f.over[f.now] = true; f.now += "+" }

// host is one host's disk and claim store across daemon lifetimes.
type host struct {
	t         *testing.T
	disk      *vfs.Simulator
	kill      *killFS
	memory    *csirecord.MemoryClaims
	claims    *claims
	launches  *fakeLaunches
	health    Health
	lives     byte
	drop      func(context.Context) error
	killBoots bool  // the kill's steps count the file of guest boots too
	bootsErr  error // of the last start
	log       *slog.Logger

	*Backend
	auth *nfsfront.Authority
	gate *Gate
}

func newHost(t *testing.T) *host {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(t.Context(), disk, testCluster, tid(2), "r0"); err != nil {
		t.Fatal(err)
	}
	m := newClaims(t)
	h := &host{t: t, disk: disk, memory: m, claims: &claims{m}, health: Serving, launches: &fakeLaunches{now: "vm1", over: map[string]bool{}}}
	h.start()
	return h
}

func (h *host) config(records *csirecord.Store) Config {
	h.gate, h.auth = &Gate{}, nfsfront.NewAuthority()
	var disk vfs.FS = h.disk
	if h.killBoots {
		disk = h.kill
	}
	var boots *Boots
	boots, h.bootsErr = OpenBoots(h.t.Context(), disk)
	return Config{Boots: boots, Log: h.log, Volume: volA, View: testView, Worker: "r0", Closure: strings.Repeat("ab", 32), Records: records, Claims: h.claims, Gate: h.gate, Authority: h.auth,
		Drop: func(ctx context.Context) error {
			if h.drop != nil {
				return h.drop(ctx)
			}
			return nil
		},
		Export: netip.MustParseAddrPort("192.168.250.1:20490"), RootFileID: 77, Health: func() Health { return h.health }, Stop: csihostapi.StopKilled,
		Launches: h.launches, Retry: time.Millisecond}
}

func (h *host) open() *csirecord.Store {
	h.t.Helper()
	h.lives++
	h.kill = &killFS{FS: h.disk}
	records, err := csirecord.Open(h.t.Context(), h.kill, h.claims, tid(100+h.lives))
	if err != nil {
		h.t.Fatal(err)
	}
	return records
}

// start begins a daemon lifetime, not yet settled. The one before it is
// abandoned as after a kill.
func (h *host) start() {
	h.t.Helper()
	b, err := New(h.config(h.open()))
	if err != nil {
		h.t.Fatal(err)
	}
	h.Backend = b
}

func (h *host) settleNow() error {
	return h.step(func() error { return h.settle(h.t.Context()) })
}

func (h *host) mustSettle() {
	h.t.Helper()
	if err := h.settleNow(); err != nil {
		h.t.Fatal("settle:", err)
	}
}

func (h *host) status() csihostapi.StatusResult {
	h.t.Helper()
	st, err := h.Status(h.t.Context(), volA, testView)
	if err != nil {
		h.t.Fatal(err)
	}
	return st
}

// want checks what Status and the front end's own gates say, together.
func (h *host) want(what string, reason csihostapi.Reason, answer csihostapi.Answer) csihostapi.StatusResult {
	h.t.Helper()
	st := h.status()
	if st.Reason != reason || st.Ready != (reason == "") || st.Answer != answer {
		h.t.Fatalf("%s: ready %v, reason %q, answer %q; want %q, %q", what, st.Ready, st.Reason, st.Answer, reason, answer)
	}
	if err := st.Authority.Check(); st.Ready && err != nil {
		h.t.Fatal(what, "ready without an authority:", err)
	}
	if _, serving := h.auth.Serving(); serving != (answer == csihostapi.AnswerServing) {
		h.t.Fatal(what, "the authority serves:", serving)
	}
	return st
}

func (h *host) request(boot csirecord.ID) csirecord.StageRequest {
	return csirecord.StageRequest{Volume: volA, View: testView, Boot: boot, Mode: csirecord.SingleNodeWriter, Authority: h.status().Authority}
}

func (h *host) mustStage(boot csirecord.ID) uint64 {
	h.t.Helper()
	st, err := h.Stage(h.t.Context(), h.request(boot))
	if err != nil {
		h.t.Fatal("stage:", err)
	}
	if st.Export != h.c.Export || st.RootFileID != 77 {
		h.t.Fatalf("stage result %+v", st)
	}
	return st.Stage
}

func ref(boot csirecord.ID, stage uint64) csirecord.StageRef {
	return csirecord.StageRef{Volume: volA, View: testView, Boot: boot, Stage: stage}
}

func (h *host) publish(boot csirecord.ID, stage uint64) csirecord.PublishRequest {
	return csirecord.PublishRequest{StageRef: ref(boot, stage), Pod: "pod-1", Target: "/pods/1/mount", Mode: csirecord.SingleNodeWriter, Authority: h.status().Authority}
}

func (h *host) unstage(boot csirecord.ID, stage uint64) error {
	return h.Unstage(h.t.Context(), ref(boot, stage), h.status().Authority)
}

func (h *host) claim() csirecord.Claim {
	h.t.Helper()
	r, err := csirecord.ReadClaim(h.t.Context(), h.memory, volA)
	if err != nil {
		h.t.Fatal(err)
	}
	return r.Claim
}

func wantErr(t *testing.T, what string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("%s: %v, want %v", what, err, target)
	}
}

func wantReason(t *testing.T, what string, err error, reason string) {
	t.Helper()
	var e *csihostapi.Error
	if !errors.As(err, &e) || e.Reason != reason {
		t.Fatalf("%s: %v, want reason %q", what, err, reason)
	}
}

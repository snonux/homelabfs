package launchguard

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func uid(b byte) record.UUID { return record.UUID{0: 0x42, 15: b} }

func hashOf(b byte) (h record.Hash) {
	for i := range h {
		h[i] = b
	}
	return h
}

var brokerKey = ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))

// allowlist enrols hfs-test0 and hfs-test1, not hfs-test2.
func allowlist() codec.Allowlist {
	a := codec.Allowlist{HostKeySHA256: hashOf(1), Datastore: codec.Datastore, Root: codec.DatastoreRoot}
	copy(a.AttestationKey[:], brokerKey.Public().(ed25519.PublicKey))
	for i, name := range codec.EnrolledNames[:2] {
		n := byte(i)
		a.Targets = append(a.Targets, codec.EnrolledTarget{Name: name, VM: uid(0x10 + n), Node: uid(0x20 + n), Cluster: uid(0x30),
			ConfigPath: "/" + codec.DatastoreRoot + "/" + name + "/" + name + ".conf", ConfigSHA256: hashOf(0xc0 + n),
			Datasets: []uint64{1000 + uint64(n)}, Disks: []record.Hash{hashOf(0xd0 + n)}})
	}
	return a
}

// world is an installed store with its copy, and the simulated f3.
type world struct {
	t                *testing.T
	dir, store, copy string
	allow            []byte
	host             *fakeHost
	said             []string
	slept            int
	onExclude        func() // just before the store's lock is taken
	onPermitted      func() // when the guard says that it permitted a launch, right behind its record
	kernel           fencebroker.Kernel
	noKernel         error
	onDisk           error // why the place of the permits is not emptied by a boot
}

// boot is boot n of the machine that the fixture runs on.
func boot(n byte) fencebroker.Kernel {
	return fencebroker.Kernel{Host: hashOf(0x80), Boot: uid(0x80 + n)}
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, dir: t.TempDir(), kernel: boot(2)}
	var err error
	if w.allow, err = codec.EncodeAllowlist(allowlist()); err != nil {
		t.Fatal(err)
	}
	w.store, w.copy = filepath.Join(w.dir, "store"), filepath.Join(w.dir, "copy")
	for _, d := range []string{"store", "store/ops", "store/guard", "store/attest", "store/audit", "store/permits", "copy", "copy/guard"} {
		if err := os.Mkdir(filepath.Join(w.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.write("store/lock", nil)
	w.write("store/allowlist.bin", w.allow)
	w.write("copy/allowlist.bin", w.allow)
	w.host = &fakeHost{w: w, appearsAfter: 2, facts: map[string]Facts{}}
	for _, target := range allowlist().Targets {
		target.Node, target.Cluster = record.UUID{}, record.UUID{}
		w.host.facts[target.Name] = Facts{Target: target, Stopped: true, Closed: true}
	}
	return w
}

func (w *world) write(name string, b []byte) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), b, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(name string) []byte {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.dir, name))
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func (w *world) guard() Guard {
	return Guard{Store: w.store, Copy: w.copy, Host: w.host, uid: os.Getuid(),
		Say: func(f string, a ...any) {
			if w.said = append(w.said, fmt.Sprintf(f, a...)); w.onPermitted != nil && strings.Contains(f, "permitted") {
				w.onPermitted()
			}
		},
		exclude: func(dir, copyDir string) (*filestore.Exclusion, error) {
			if w.onExclude != nil {
				w.onExclude()
			}
			return filestore.ExcludeUnprivileged(dir, copyDir)
		},
		sleep:    func(time.Duration) { w.slept++ },
		kernel:   func() (fencebroker.Kernel, error) { return w.kernel, w.noKernel },
		volatile: func(string) error { return w.onDisk }}
}

func (w *world) launch(name string, id Identity) (Started, error) {
	return w.guard().Launch(w.t.Context(), name, id)
}

// locks reports whether the helper's lock and a broker's locks are taken.
func (w *world) locks() (helper, broker bool) {
	w.t.Helper()
	f, err := os.Open(filepath.Join(w.store, "lock"))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	helper = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil
	s, err := filestore.OpenCopiedUnprivileged(w.store, w.copy)
	if err == nil {
		err = s.Close()
	} else if broker = errors.Is(err, filestore.ErrLocked); broker {
		err = nil
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return helper, broker
}

// wantLocks checks both locks at once.
func (w *world) wantLocks(want bool, when string) {
	w.t.Helper()
	if h, b := w.locks(); h != want || b != want {
		w.t.Errorf("%s: helper locked %v, broker locked out %v, want %v", when, h, b, want)
	}
}

// wantPermit checks the permit file of a guest.
func (w *world) wantPermit(name string, want bool, when string) {
	w.t.Helper()
	if _, err := os.Lstat(w.guard().permitPath(name)); (err == nil) != want || err != nil && !errors.Is(err, os.ErrNotExist) {
		w.t.Errorf("%s: permit of %s: %v, want %v", when, name, err, want)
	}
}

// refused launches and wants an error of kind, no start and no permit.
func (w *world) refused(what, name string, id Identity, kind error) {
	w.t.Helper()
	before := len(w.host.starts)
	if _, err := w.launch(name, id); !errors.Is(err, kind) {
		w.t.Errorf("%s: %v, want %v", what, err, kind)
	}
	if len(w.host.starts) != before {
		w.t.Errorf("%s: started %q", what, w.host.starts[before:])
	}
	if slices.Contains(codec.EnrolledNames, name) {
		w.wantPermit(name, false, what)
	}
}

// fakeHost checks at every call but the first look that both locks are held.
type fakeHost struct {
	w            *world
	facts        map[string]Facts
	lookErr      error // of every look before the start
	starts       []string
	notRun       error
	startErr     error
	onStart      func()
	appearsAfter int // looks after the start until the bhyve is visible
	afterErr     error
	looks        int
}

func (h *fakeHost) Look(name string) (Facts, error) {
	h.w.wantLocks(true, "during a look")
	h.w.wantPermit(name, slices.Contains(h.starts, name), "during a look")
	f := h.facts[name]
	if !slices.Contains(h.starts, name) {
		return f, h.lookErr
	}
	if h.looks++; h.looks < h.appearsAfter {
		return f, h.afterErr
	}
	return Facts{Target: f.Target, PID: "4242"}, nil
}

func (h *fakeHost) Start(name string) (bool, error) {
	h.w.wantLocks(true, "at the start")
	h.w.wantPermit(name, true, "at the start")
	h.starts = append(h.starts, name)
	if h.onStart != nil {
		h.onStart()
	}
	return h.notRun == nil, errors.Join(h.notRun, h.startErr)
}

// broker runs f with a broker over the files.
func (w *world) broker(f func(*fencebroker.Broker)) {
	w.t.Helper()
	s, err := filestore.OpenCopiedUnprivileged(w.store, w.copy)
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: brokerHost{}, Collateral: brokerHost{},
		Authorizer: brokerHost{}, Clock: &brokerClock{now: time.Unix(1_800_000_000, 0)}, Key: brokerKey, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{plan}})
	if err != nil {
		w.t.Fatal(err)
	}
	f(b)
	if err := s.Close(); err != nil {
		w.t.Fatal(err)
	}
}

var plan = fencebroker.Plan{Run: uid(0x70), Recovery: uid(0x71), Form: codec.Form1, PlanSHA256: hashOf(0x99),
	Targets: []fencebroker.PlanTarget{{VM: uid(0x10), Collateral: roles}}}

var roles = []fencebroker.Role{{Kind: fencebroker.RoleSequencer, Subject: uid(1)}, {Kind: fencebroker.RoleMount, Subject: uid(0x75)}}

var artifact = record.Artifact{Kind: 6, ID: uid(0x77), Length: 512, SHA256: hashOf(0x66)}

func authority(epoch uint64) []record.Authority {
	return []record.Authority{{Volume: uid(1), Generation: uid(0x51), Configuration: uid(0x52), Epoch: epoch, Owner: uid(0x20), Partner: uid(0x21),
		Members: []record.UUID{uid(0x20), uid(0x21), uid(0x22)}, CoordinatorTerm: 7, OwnerIncarnation: uid(0x60), PartnerIncarnation: uid(0x61)}}
}

// stop fences launch id of hfs-test0 to COMPLETED.
func (w *world) stop(id Identity, nonce byte) {
	w.t.Helper()
	raw, err := codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: plan.Run, PolicySHA256: codec.PolicyDigest(),
		AllowlistSHA256: sha256.Sum256(w.allow), Recovery: plan.Recovery,
		Target:             codec.Target{VM: uid(0x10), Launch: codec.NodeLaunch{Node: uid(0x20), Incarnation: id.Incarnation, Launch: id.Launch}},
		Form1:              codec.Form1Binding{PlanSHA256: plan.PlanSHA256, Predecessors: authority(4), Successors: authority(5)},
		ServingGenerations: []record.UUID{uid(0x73)}, Views: []record.UUID{uid(0x75)}, Nonce: hashOf(nonce), Authorization: artifact})
	if err != nil {
		w.t.Fatal(err)
	}
	w.broker(func(b *fencebroker.Broker) {
		if res, err := b.Submit(w.t.Context(), raw); err != nil || res.Outcome != fencebroker.Completed {
			w.t.Fatalf("Submit: %+v %v", res, err)
		}
	})
}

func (w *world) grant(id Identity) {
	w.t.Helper()
	w.broker(func(b *fencebroker.Broker) {
		if err := b.AuthorizeRecoveryLaunch(w.t.Context(), uid(0x10), codec.NodeLaunch{Node: uid(0x20), Incarnation: id.Incarnation, Launch: id.Launch}, artifact); err != nil {
			w.t.Fatal(err)
		}
	})
}

func identity(n byte) Identity { return Identity{Incarnation: uid(0x60 + n), Launch: uid(0x68 + n)} }

// tombstone is hfs-test0's record below store and copy.
var tombstone = func() string { vm := uid(0x10); return "guard/" + hex.EncodeToString(vm[:]) }()

// brokerHost stops every VM at once.
type brokerHost struct{}

func (brokerHost) Stop(context.Context, fencebroker.Call) error { return nil }
func (brokerHost) Observe(_ context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	return fencebroker.Observation{Launch: c.Launch, Exited: true, NoDomain: true, NoReplacement: true, Continuous: true, HostBoot: uid(0x82), Stopped: time.Unix(1_800_000_001, 0)}, nil
}
func (brokerHost) Roles(context.Context, codec.Allowlist, codec.EnrolledTarget, codec.Request) (fencebroker.Found, error) {
	return fencebroker.Found{Roles: roles, Evidence: "inventory"}, nil
}
func (brokerHost) Authorize(context.Context, codec.Request) (string, error) {
	return "authorization", nil
}

type brokerClock struct{ now time.Time }

func (c *brokerClock) Now() time.Time { return c.now }
func (c *brokerClock) Sleep(_ context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return nil
}

func (brokerHost) Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) ([]codec.GuestViews, string, error) {
	return nil, "", errors.New("no inventory of views here")
}

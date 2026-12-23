//go:build linux

package csicommand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeUnits is systemd as the launcher sees it. A stop takes a second.
type fakeUnits struct {
	mu       sync.Mutex
	units    map[string]unit
	argv     map[string][]string
	calls    []string
	stuck    bool // a stop has no effect
	startErr error
	listErr  error
	// listErrOnce: the next list fails and the ones after it do not.
	listErrOnce bool
}

func newUnits(old ...unit) *fakeUnits {
	f := &fakeUnits{units: map[string]unit{}, argv: map[string][]string{}}
	for _, u := range old {
		f.units[u.name] = u
	}
	return f
}

// set changes the fake while a launcher runs.
func (f *fakeUnits) set(change func()) { f.mu.Lock(); defer f.mu.Unlock(); change() }

func (f *fakeUnits) later(change func()) {
	time.AfterFunc(time.Second, func() { f.set(change) })
}

func (f *fakeUnits) list(_ context.Context, pattern string) (out []unit, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(f.units)) {
		if ok, _ := filepath.Match(pattern, name); ok {
			out = append(out, f.units[name])
		}
	}
	err = f.listErr
	if f.listErrOnce {
		f.listErr = nil
	}
	return out, err
}

func (f *fakeUnits) start(_ context.Context, name string, argv []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start")
	f.units[name], f.argv[name] = unit{name: name, state: "inactive", job: 7}, argv // the job waits
	f.later(func() {
		if f.units[name].job == 7 { // a stop takes the start's place
			f.units[name] = unit{name: name, state: "active"}
		}
	})
	return f.startErr
}

func (f *fakeUnits) stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop "+name)
	if !f.stuck {
		f.units[name] = unit{name: name, state: "deactivating", job: 8}
		f.later(func() { f.units[name] = unit{name: name, state: "inactive"} })
	}
	return nil
}

// ours returns the unit that the launcher started.
func (f *fakeUnits) ours(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.argv) != 1 {
		t.Fatalf("%d units started", len(f.argv))
	}
	return slices.Collect(maps.Keys(f.argv))[0]
}

func TestLaunchStopsWithThePod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const old, dead = "homelabfs-csi-node-0.service", "homelabfs-csi-node-1.service"
		// The dead one is still loaded because a mount command of it goes on.
		f := newUnits(unit{name: old, state: "active"}, unit{name: dead, state: "inactive"}, unit{name: "other.service", state: "active"})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- launch(ctx, f, []string{"/x", "node"}, quiet) }()
		time.Sleep(time.Hour)
		name := f.ours(t)
		f.mu.Lock()
		if want := []string{"stop " + old, "start"}; !slices.Equal(f.calls, want) || !regexp.MustCompile(`^homelabfs-csi-node-[0-9a-f]{16}\.service$`).MatchString(name) {
			t.Fatalf("calls %v, unit %s", f.calls, name)
		}
		if f.units[old].state != "inactive" || f.units["other.service"].state != "active" || !slices.Equal(f.argv[name], []string{"/x", "node"}) {
			t.Fatalf("%+v %v", f.units, f.argv)
		}
		f.mu.Unlock()
		cancel()
		if err := <-done; err != nil || f.units[name].state != "inactive" {
			t.Fatalf("%v %+v", err, f.units)
		}
	})
}

func TestLaunchFails(t *testing.T) {
	run := func(name string, f *fakeUnits, meanwhile func(), want string, check func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				done := make(chan error, 1)
				go func() { done <- launch(t.Context(), f, []string{"/x"}, quiet) }()
				time.Sleep(time.Hour)
				meanwhile()
				wantError(t, <-done, want)
				check(t)
			})
		})
	}
	nothing := func() {}
	f := newUnits()
	run("the driver ends by itself", f, func() {
		name := f.ours(t)
		f.set(func() { f.units[name] = unit{name: name, state: "failed"} })
	}, "ended by itself", func(*testing.T) {})
	g := newUnits()
	run("its unit is gone", g, func() { g.set(func() { clear(g.units) }) }, "ended by itself", func(*testing.T) {})
	h := newUnits(unit{name: "homelabfs-csi-node-0.service", state: "active"})
	h.stuck = true
	run("an earlier driver stays", h, nothing, "has not ended", func(t *testing.T) {
		if len(h.argv) != 0 {
			t.Error("a second driver was started")
		}
	})
	s := newUnits()
	s.startErr = errors.New("no reply")
	run("the outcome of the start is unknown", s, nothing, "no reply", func(t *testing.T) {
		if name := s.ours(t); s.units[name].state != "inactive" {
			t.Error("a unit that nobody waits for goes on")
		}
	})
	b := newUnits()
	run("the bus fails", b, func() { b.set(func() { b.listErr = errors.New("bus closed") }) }, "bus closed", func(t *testing.T) {
		if want := []string{"start", "stop " + b.ours(t)}; !slices.Equal(b.calls, want) {
			t.Errorf("calls %v", b.calls)
		}
	})
	o := newUnits()
	o.listErrOnce = true
	run("the bus fails once", o, func() { o.set(func() { o.listErr = errors.New("no reply") }) }, "no reply", func(t *testing.T) {
		if name := o.ours(t); o.units[name].state != "inactive" {
			t.Error("a unit that nobody waits for goes on")
		}
	})
}

func TestInstall(t *testing.T) {
	path := t.TempDir()
	dir, err := openDir(path, false)
	must(t, err)
	content := []byte("a binary")
	sum := sha256.Sum256(content)
	want := "homelabfs-csi-" + hex.EncodeToString(sum[:])
	check := func() {
		t.Helper()
		name, err := install(dir, bytes.NewReader(content))
		if err != nil || name != want {
			t.Fatal(name, err)
		}
		raw, err := os.ReadFile(filepath.Join(path, name))
		if err != nil || !bytes.Equal(raw, content) {
			t.Fatal(raw, err)
		}
		if st, err := os.Lstat(filepath.Join(path, name)); err != nil || st.Mode() != 0o500 {
			t.Fatal(st.Mode(), err)
		}
		files, err := os.ReadDir(path)
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
	}
	check()
	check()
	// One that was changed, or cut off, is replaced, and so is what a kill left.
	must(t, os.Remove(filepath.Join(path, want)))
	must(t, os.WriteFile(filepath.Join(path, want), []byte("something else"), 0o777))
	must(t, os.Symlink("/dev/full", filepath.Join(path, installTemp)))
	check()
	if _, err := install(dir, io.MultiReader(strings.NewReader("x"), failing{})); err == nil {
		t.Fatal("a copy that failed was installed")
	}
	if files, err := os.ReadDir(path); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestOneLauncherPerNode(t *testing.T) {
	path := t.TempDir()
	first, err := lockDir(path)
	must(t, err)
	_, err = lockDir(path)
	wantError(t, err, "another launcher")
	must(t, first.Close())
	second, err := lockDir(path)
	must(t, err)
	must(t, second.Close())
}

// The unit is the one that the specification describes.
func TestUnitContract(t *testing.T) {
	c := readContract(t)
	got := map[string]string{"Name": "homelabfs-csi-node-RANDOM.service"}
	if name, err := unitName(); err != nil || !strings.HasPrefix(name, "homelabfs-csi-node-") || !strings.HasSuffix(name, ".service") {
		t.Fatal(name, err)
	}
	for _, p := range unitProperties([]string{"/x", "node"}) {
		v := p.Value.Value()
		switch p.Name {
		case "Description", "ExecStart":
			continue
		case "TimeoutStopUSec":
			got["TimeoutStopSec"] = fmt.Sprint(v.(uint64) / 1e6)
		case "SendSIGKILL":
			got[p.Name] = map[bool]string{true: "yes", false: "no"}[v.(bool)]
		default:
			got[p.Name] = fmt.Sprint(v)
		}
	}
	if !maps.Equal(got, c.Unit) {
		t.Errorf("unit %v, specified %v", got, c.Unit)
	}
	want := strings.NewReplacer("=CLUSTER", "="+cluster, "=WORKER", "=worker-a", "=HOST_API", "=10.9.0.1:7443").Replace(strings.Join(c.Node, "\n"))
	launch, err := parseLaunch(c.NodeLaunch[1:])
	must(t, err)
	argv := nodeArgv("NAME", parseID(t, cluster), nodeEntry{Node: "n", Worker: "worker-a", HostAPI: "10.9.0.1:7443"}, launch.metrics, launch.kubelet)
	if argv[0] != guestInstallDir+"/NAME" || strings.Join(argv[1:], "\n") != want {
		t.Errorf("arguments %q", argv)
	}
	if _, ok := c.HostPaths[guestInstallDir]; !ok || !strings.HasPrefix(busSocket, "/run/dbus/") || c.HostPaths["/run/dbus"] == "" {
		t.Errorf("paths %v", c.HostPaths)
	}
}

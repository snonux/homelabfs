package daemoncli

// EW1b step C3 (task e65): all_origin_emergency_boot_gate runs the
// emergency boot gate before the replication listener opens.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// fixedGuard is a readable broker launch guard (tests only; the daemon has
// no guard source until C4).
type fixedGuard struct {
	guard registry.Guard
	err   error
}

func (g fixedGuard) Guard(context.Context, em.NodeLaunch) (registry.Guard, error) {
	return g.guard, g.err
}

func readableGuard(revision uint64) hostreg.GuardReader {
	return fixedGuard{guard: registry.Guard{Revision: revision, SHA256: hostregtest.Hash(0x9a)}}
}

// gateFixture is a registry fixture for the serve cluster: its cluster ID,
// its three nodes as the enrolled members, daemon designated designated.
func gateFixture(t *testing.T, s *serveCluster, designated int) *hostregtest.Fixture {
	t.Helper()
	return gateFixtureIn(t, s, designated, em.UUID(uuidN(1)))
}

// gateFixtureIn is gateFixture for a registry of cluster.
func gateFixtureIn(t *testing.T, s *serveCluster, designated int, cluster em.UUID) *hostregtest.Fixture {
	t.Helper()
	var members [3]em.UUID
	for m, c := range s.configs {
		id, err := fsapi.ParseUUID(c.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		members[m] = em.UUID(id)
	}
	return hostregtest.NewFor(t, cluster, members, members[designated])
}

// gateKeys sets every key the boot gate needs and the launch ID.
func gateKeys(policy, binding, launch string) func(*Config) {
	return func(c *Config) {
		emergencyControlKeys(policy, binding)(c)
		c.AllOriginEmergencyBootGate, c.AllOriginEmergencyLaunchID = true, launch
	}
}

func (s *serveCluster) setKeys(m int, set func(*Config)) {
	c := s.configs[m]
	set(&c)
	writeAllOrigin(s.t, configName(c), c)
	s.configs[m] = c
}

func (s *replicationServe) lastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

const testLaunch = "51515151-5151-4151-8151-515151515151"

// An active Control designates daemon 1, the guard is readable, and
// daemon 0 boots with the gate: it is BARRED. It persists its witness,
// listens, installs no authority and never becomes READY, and the peers
// that an installed authority tells to open normal sessions with it are
// refused. Without the gate the three daemons reach READY over those
// sessions, and this test fails.
func TestBootGateBarredAdmitsNoNormalSession(t *testing.T) {
	s := newServeCluster(t)
	f := gateFixture(t, s, 1)
	f.Enroll()
	f.Intent()
	_, intentRef := f.Current()
	s.setKeys(0, gateKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile, testLaunch))
	opts := defaultServeOptions
	opts.guard = readableGuard(3)
	s.start(opts)
	barred := s.serves[0]
	s.install(0, 1) // A is the barred daemon: B and C need a session with it
	witnessed := func() uint64 {
		w, _ := hostreg.ReadWitness(f.Binding.Witness, uint32(os.Geteuid()))
		return w.Revision
	}
	s.await("READY or a gated boot", func() bool { return s.allReady() || witnessed() == 2 })
	if s.allReady() {
		t.Fatal("the barred daemon accepted normal sessions: three daemons READY")
	}
	s.await("a refused dial by daemon 2", func() bool {
		return s.serves[2].lastError() != "" && s.serves[1].node.Replication().Installed()
	})
	w, err := hostreg.ReadWitness(f.Binding.Witness, uint32(os.Geteuid()))
	if err != nil || w != (gate.Witness{Registry: hostregtest.ID(0x0a), Revision: 2, Control: intentRef, GuardRevision: 3}) {
		t.Fatalf("witness %+v %v", w, err)
	}
	reply, err := emergencyCall(t, s.configs[0], statusRequest())
	var status emergencyStatus
	if err != nil || json.Unmarshal(reply, &status) != nil || status.BootGate != "BARRED" || status.Witness != "2" || status.Mode != "emergency" {
		t.Fatalf("status %s %v", reply, err)
	}
	// It listens (an admitted peer will need a session for its grant, C7).
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort(serveAddress(0), strconv.Itoa(s.configs[0].AllOriginPort)), 5*time.Second)
	if err != nil {
		t.Fatalf("the barred daemon does not listen: %v", err)
	}
	_ = conn.Close()
	// No authority, now or later; no session with either peer; not READY.
	check := func() {
		t.Helper()
		r := barred.node.Replication()
		if r.Installed() || r.Ready() == nil {
			t.Fatal("the barred daemon installed an authority or is READY")
		}
		if installed, err := barred.node.InstallAuthority(); installed || err == nil || !strings.Contains(err.Error(), "emergency boot gate") {
			t.Fatalf("install on the barred daemon: %v %v", installed, err)
		}
		for _, m := range []int{1, 2} {
			if _, ok := r.SessionWith(s.serves[m].node.Identity().Node); ok {
				t.Fatalf("the barred daemon holds a session with daemon %d", m)
			}
			if _, ok := s.serves[m].node.Replication().SessionWith(barred.node.Identity().Node); ok {
				t.Fatalf("daemon %d holds a session with the barred daemon", m)
			}
		}
	}
	check()
	time.Sleep(3 * opts.tick) // further dial rounds change nothing
	check()
	// A restart with the authority file already present installs nothing
	// either (the startup path, not InstallAuthority).
	s.stopOne(0)
	loaded, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	again, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSolo(t, again)
	if again.boot == nil || again.boot.Outcome != gate.Barred || again.node.Replication().Installed() {
		t.Fatalf("restart: boot %+v, installed %v", again.boot, again.node.Replication().Installed())
	}
}

// gateRefused starts daemon 0 with opts; the start must fail.
func gateRefused(t *testing.T, s *serveCluster, opts serveOptions) error {
	t.Helper()
	loaded, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	if err == nil {
		closeSolo(t, serve)
		t.Fatal("replication-serve started")
	}
	return err
}

func gateAddress(s *serveCluster) string {
	return net.JoinHostPort(serveAddress(0), strconv.Itoa(s.configs[0].AllOriginPort))
}

// Every refusal of the gate, through the real start: the start fails by
// name, no replication listener and no admin socket is open afterwards,
// and every file of the registry, the witness included, is as it was.
// The first three rows are the daemon's own state today: no launch ID
// configured, a malformed one, and no guard source (C4).
func TestBootGateRefuseOpensNoListener(t *testing.T) {
	uid := uint32(os.Geteuid())
	type world struct {
		s      *serveCluster
		f      *hostregtest.Fixture
		launch string
		opts   serveOptions
	}
	rewitness := func(edit func(*gate.Witness)) func(*testing.T, *world) {
		return func(t *testing.T, w *world) {
			cur, err := hostreg.ReadWitness(w.f.Binding.Witness, uid)
			if err != nil {
				t.Fatal(err)
			}
			edit(&cur)
			if err := hostreg.WriteWitness(w.f.Binding.Witness, cur); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name       string
		designated int
		cluster    em.UUID
		setup      func(t *testing.T, w *world)
		want       string
	}{
		{"no launch id configured", 1, em.UUID{}, func(_ *testing.T, w *world) { w.launch = "" }, "no launch id configured"},
		{"malformed launch id", 1, em.UUID{}, func(_ *testing.T, w *world) { w.launch = "f3-hfs-test0" }, "no launch id configured"},
		{"no guard source", 1, em.UUID{}, func(_ *testing.T, w *world) { w.opts.guard = nil }, "no launch-guard source"},
		{"guard unreadable", 1, em.UUID{}, func(_ *testing.T, w *world) { w.opts.guard = fixedGuard{err: os.ErrPermission} }, gate.ErrGuard.Error()},
		{"guard revision 0", 1, em.UUID{}, func(_ *testing.T, w *world) { w.opts.guard = readableGuard(0) }, gate.ErrGuard.Error()},
		{"guard below the witness", 1, em.UUID{}, rewitness(func(w *gate.Witness) { w.GuardRevision = 5 }), gate.ErrRollback.Error()},
		{"control below the witnessed revision", 1, em.UUID{}, rewitness(func(w *gate.Witness) { w.Revision = 9 }), gate.ErrRollback.Error()},
		{"witness of another registry", 1, em.UUID{}, rewitness(func(w *gate.Witness) { w.Registry = hostregtest.ID(0x0b) }), gate.ErrLineage.Error()},
		{"witnessed revision names another record", 1, em.UUID{}, rewitness(func(w *gate.Witness) { w.Revision = 2; w.Control.SHA256[0] ^= 1 }), gate.ErrLineage.Error()},
		{"witness missing", 1, em.UUID{}, func(t *testing.T, w *world) {
			if err := os.Remove(filepath.Join(w.f.Binding.Witness, hostreg.WitnessName)); err != nil {
				t.Fatal(err)
			}
		}, hostreg.ErrNoWitness.Error()},
		{"witness corrupt", 1, em.UUID{}, func(t *testing.T, w *world) {
			if err := os.WriteFile(filepath.Join(w.f.Binding.Witness, hostreg.WitnessName), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "witness"},
		{"control pending", 1, em.UUID{}, func(*testing.T, *world) {}, ""},
		{"designated node without its launch", 0, em.UUID{}, func(*testing.T, *world) {}, gate.ErrLaunch.Error()},
		{"not an enrolled member", 1, em.UUID{}, func(t *testing.T, w *world) {
			b := w.f.Binding
			b.Members = slices.Clone(b.Members)
			i := slices.Index(b.Members, w.s.configs[0].NodeID)
			b.Members[i] = hostregtest.UUIDString(hostregtest.ID(0x77))
			slices.Sort(b.Members)
			w.f.WriteBinding(b)
		}, "not an enrolled member"},
		{"control of another cluster", 1, hostregtest.ID(9), func(*testing.T, *world) {}, "control of another cluster"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &world{s: newServeCluster(t), launch: testLaunch, opts: defaultServeOptions}
			w.opts.guard = readableGuard(3)
			w.f = gateFixture(t, w.s, tc.designated)
			if !tc.cluster.IsZero() {
				w.f = gateFixtureIn(t, w.s, tc.designated, tc.cluster)
			}
			w.f.Enroll()
			if tc.name == "control pending" {
				name := filepath.Join(w.f.Binding.HostStore, registry.CurrentName)
				old, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				w.f.Intent()
				if err := os.WriteFile(name, old, 0o600); err != nil {
					t.Fatal(err)
				}
				tc.want = registry.ErrPending.Error()
			} else {
				w.f.Intent()
			}
			tc.setup(t, w)
			w.s.setKeys(0, gateKeys(writePolicy(t, ew1Policy(), 0o600), w.f.BindingFile, w.launch))
			root := filepath.Dir(w.f.BindingFile)
			before := controlTree(t, root)
			err := gateRefused(t, w.s, w.opts)
			if !errors.Is(err, hostreg.ErrBootRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("refused with %v, want the boot gate and %q", err, tc.want)
			}
			if conn, err := net.DialTimeout("tcp4", gateAddress(w.s), time.Second); err == nil {
				_ = conn.Close()
				t.Fatal("a listener is open after a refused boot")
			}
			if _, err := os.Lstat(filepath.Join(w.s.configs[0].ControlDir, serveAdminSocket)); !os.IsNotExist(err) {
				t.Fatalf("admin socket after a refused boot: %v", err)
			}
			if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
				t.Fatalf("a refused boot changed the registry files:\n%v\n%v", before, after)
			}
		})
	}
}

// A NORMAL boot (Control ENROLLED, guard readable) persists the witness
// with the guard revision it saw, keeps the normal behaviour behind the
// gate (three daemons READY over normal sessions) and reports NORMAL.
func TestBootGateNormalBootKeepsNormalSessions(t *testing.T) {
	s := newServeCluster(t)
	f := gateFixture(t, s, 1)
	f.Enroll()
	_, genesisRef := f.Current()
	s.setKeys(0, gateKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile, testLaunch))
	opts := defaultServeOptions
	opts.guard = readableGuard(3)
	s.start(opts)
	s.install(0, 1)
	s.await("three daemons READY behind a NORMAL gate", s.allReady)
	w, err := hostreg.ReadWitness(f.Binding.Witness, uint32(os.Geteuid()))
	if err != nil || w != (gate.Witness{Registry: hostregtest.ID(0x0a), Revision: 1, Control: genesisRef, GuardRevision: 3}) {
		t.Fatalf("witness %+v %v", w, err)
	}
	reply, err := emergencyCall(t, s.configs[0], statusRequest())
	var status emergencyStatus
	if err != nil || json.Unmarshal(reply, &status) != nil || status.BootGate != "NORMAL" || status.Witness != "1" || status.Mode != "normal" {
		t.Fatalf("status %s %v", reply, err)
	}
}

// Without the boot-gate key no gate is built, whatever else is set, and
// the two keys need their prerequisites.
func TestBootGateKeyAbsentBuildsNoGate(t *testing.T) {
	s := newServeCluster(t)
	f := gateFixture(t, s, 1)
	f.Enroll()
	f.Intent()
	policy := writePolicy(t, ew1Policy(), 0o600)
	root := filepath.Dir(f.BindingFile)
	before := controlTree(t, root)
	// The control key alone: an active Control, no launch ID, no guard,
	// and the daemon starts as in C2 with no gate and an unchanged witness.
	serve := startSolo(t, s, 0, defaultServeOptions, emergencyControlKeys(policy, f.BindingFile))
	if serve.boot != nil || serve.emergencyGate(s.configs[0]) != nil {
		t.Fatal("a boot gate exists without its key")
	}
	if installed, err := serve.node.InstallAuthority(); installed || err != nil {
		t.Fatalf("install without the gate: %v %v", installed, err)
	}
	closeSolo(t, serve)
	if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("the registry files changed without the gate key")
	}
	for _, tc := range []struct {
		name string
		set  func(*Config)
		want string
	}{
		{"gate without control", func(c *Config) {
			c.AllOriginAdmin, c.AllOriginAdminPolicy, c.AllOriginEmergency, c.AllOriginEmergencyBootGate = true, policy, true, true
		}, "all_origin_emergency_boot_gate requires all_origin_emergency_control"},
		{"launch id without gate", func(c *Config) {
			emergencyControlKeys(policy, f.BindingFile)(c)
			c.AllOriginEmergencyLaunchID = testLaunch
		}, "all_origin_emergency_launch_id requires all_origin_emergency_boot_gate"},
		{"apply without gate", func(c *Config) {
			emergencyControlKeys(policy, f.BindingFile)(c)
			c.AllOriginEmergencyApply = true
		}, "all_origin_emergency_apply requires all_origin_emergency_boot_gate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServeCluster(t)
			c := s.configs[0]
			tc.set(&c)
			writeAllOrigin(t, configName(c), c)
			if _, err := loadConfig(t.Context(), configName(c)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

package daemoncli

// EW1b step C2 (task e65): all_origin_emergency_control installs the
// enrolled host emergency registry read-only.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

// controlTree is every name under root with its mode and, for a regular
// file, the digest of its bytes.
func controlTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		out[name] = info.Mode().String()
		if info.Mode().IsRegular() {
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(raw)
			out[name] += " " + hex.EncodeToString(sum[:])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// emergencyControlKeys sets the three keys the control key needs plus the
// control key itself.
func emergencyControlKeys(policy, binding string) func(*Config) {
	return func(c *Config) {
		c.AllOriginAdmin, c.AllOriginAdminPolicy, c.AllOriginEmergency, c.AllOriginEmergencyControl = true, policy, true, binding
	}
}

func emergencyCall(t *testing.T, c Config, r emergencyadmin.EmergencyRequest) (json.RawMessage, error) {
	t.Helper()
	frame, err := emergencyadmin.EncodeEmergencyRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return admin.CallEmergency(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), frame)
}

func statusRequest() emergencyadmin.EmergencyRequest {
	return emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyStatus}
}

// With a test-enrolled registry on disk and the control key set, the
// daemon's emergency-status reports the registry and what it holds:
// mode, revision, phase, transition, generation, designated node and the
// current Control record. Without the wiring the reply is still
// {"registry_installed":false}, and this test fails.
func TestEmergencyStatusReportsEnrolledRegistry(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	_, genesisRef := f.Current()
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, emergencyControlKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile))
	reply, err := emergencyCall(t, s.configs[0], statusRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"registry_installed":true,"state":"ready","mode":"normal","revision":"1","phase":"ENROLLED",` +
		`"transition":"` + hostregtest.UUIDString(hostregtest.ID(0x30)) + `","generation":"` + hostregtest.UUIDString(hostregtest.ID(0x22)) +
		`","designated":"` + hostregtest.UUIDString(hostregtest.ID(0x44)) + `","control_sha256":"` + hex.EncodeToString(genesisRef.SHA256[:]) +
		`","boot_gate":"not-installed","witness":"not-installed"}`
	if string(reply) != want {
		t.Fatalf("status %s, want %s", reply, want)
	}
	// The registry is read once at startup: a later revision published by
	// the operator shows only after a restart (no reload, no reconcile).
	// The naming transition filter is exact.
	if _, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyStatus,
		Transition: hostregtest.UUIDString(hostregtest.ID(0x31))}); err == nil || err.Error() != "emergency: unknown transition" {
		t.Fatalf("status of another transition: %v", err)
	}
	if reply, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyStatus,
		Transition: hostregtest.UUIDString(hostregtest.ID(0x30))}); err != nil || string(reply) != want {
		t.Fatalf("status of the current transition: %s %v", reply, err)
	}
	// Previews refuse by name (no plan source), loss previews by theirs;
	// resume from the daemon UID is denied and audited once as in EW1a.
	node := hostregtest.UUIDString(hostregtest.ID(0x44))
	closure := []string{hostregtest.UUIDString(hostregtest.ID(0x99))}
	if _, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: node, Closures: closure}); err == nil || err.Error() != errNoEmergencyPlanner.Error() {
		t.Fatalf("preview: %v", err)
	}
	if _, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: node, Closures: closure, Loss: true}); err == nil || err.Error() != errEmergencyLossDeferred.Error() {
		t.Fatalf("loss preview: %v", err)
	}
	if _, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyResume, Transition: uuidN(9).String()}); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("resume from the daemon uid: %v", err)
	}
	closeSolo(t, serve)
	if got := auditOutcomes(t, s.configs[0]); !slices.Equal(got, []string{"emergency-resume:denied"}) {
		t.Fatalf("audit %v", got)
	}

	// An active phase reads as emergency mode after a restart.
	f.Intent()
	_, intentRef := f.Current()
	startSolo(t, s, 0, defaultServeOptions, func(*Config) {})
	reply, err = emergencyCall(t, s.configs[0], statusRequest())
	var got emergencyStatus
	if err != nil || json.Unmarshal(reply, &got) != nil {
		t.Fatalf("status after INTENT: %s %v", reply, err)
	}
	if want := (emergencyStatus{RegistryInstalled: true, State: "ready", Mode: "emergency", Revision: "2", Phase: "INTENT",
		Transition: hostregtest.UUIDString(hostregtest.ID(0x31)), Generation: hostregtest.UUIDString(hostregtest.ID(0x23)),
		Designated: node, ControlSHA256: hex.EncodeToString(intentRef.SHA256[:]), BootGate: "not-installed", Witness: "not-installed"}); got != want {
		t.Fatalf("status after INTENT %+v, want %+v", got, want)
	}
}

// startRefused loads the configuration and starts the serve path; the
// start must fail.
func startRefused(t *testing.T, s *serveCluster, set func(*Config)) error {
	t.Helper()
	c := s.configs[0]
	set(&c)
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		return err
	}
	serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), defaultServeOptions)
	if err == nil {
		closeSolo(t, serve)
		t.Fatal("replication-serve started")
	}
	return err
}

// Every defect of the binding, its directories or the registry refuses
// the start, names the key, opens no admin socket, and leaves every file
// under the fixture as it was: nothing is created, enrolled or repaired.
func TestEmergencyControlRefusesStart(t *testing.T) {
	restoreCurrent := func(advance func(f *hostregtest.Fixture)) func(*testing.T, *hostregtest.Fixture) {
		return func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			name := filepath.Join(f.Binding.HostStore, registry.CurrentName)
			old, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			advance(f)
			if err := os.WriteFile(name, old, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	rewrite := func(edit func(raw []byte) []byte, mode os.FileMode) func(*testing.T, *hostregtest.Fixture) {
		return func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			raw, err := os.ReadFile(f.BindingFile)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.BindingFile, edit(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(f.BindingFile, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	same := func(raw []byte) []byte { return raw }
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *hostregtest.Fixture)
		want  string
	}{
		{"binding symlinked", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			real := f.BindingFile + ".real"
			if err := os.Rename(f.BindingFile, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, f.BindingFile); err != nil {
				t.Fatal(err)
			}
		}, "too many levels of symbolic links"},
		{"binding group-writable", rewrite(same, 0o620), "no group or other write"},
		{"binding noncanonical", rewrite(func(raw []byte) []byte { return append(raw, '\n') }, 0o600), "noncanonical binding"},
		{"binding with an unknown field", rewrite(func(raw []byte) []byte {
			return []byte(strings.Replace(string(raw), `"minor":0,`, `"frontier_private_key":"00","minor":0,`, 1))
		}, 0o600), "unknown field"},
		{"binding missing", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			if err := os.Rename(f.BindingFile, f.BindingFile+".away"); err != nil {
				t.Fatal(err)
			}
		}, "no such file or directory"},
		{"directory missing", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			if err := os.Remove(f.Binding.Witness); err != nil {
				t.Fatal(err)
			}
		}, "binding witness"},
		{"directory group-readable", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			if err := os.Chmod(f.Binding.Journal, 0o750); err != nil {
				t.Fatal(err)
			}
		}, "binding journal must be a directory owned by the daemon uid with mode 0700"},
		{"pointer missing (never initialized)", func(*testing.T, *hostregtest.Fixture) {}, registry.ErrNotEnrolled.Error()},
		{"CURRENT older than the frontier", restoreCurrent(func(f *hostregtest.Fixture) { f.Intent(); f.Excluding() }), registry.ErrContinuity.Error()},
		{"audit frontier missing", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			if err := os.Remove(filepath.Join(f.Binding.AuditStore, registry.FrontierName)); err != nil {
				t.Fatal(err)
			}
		}, registry.ErrContinuity.Error()},
		{"another frontier key", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			b := f.Binding
			b.FrontierPublicKey = strings.Repeat("00", 31) + "01"
			f.WriteBinding(b)
		}, registry.ErrContinuity.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := hostregtest.New(t)
			tc.setup(t, f)
			root := filepath.Dir(f.BindingFile)
			before := controlTree(t, root)
			s := newServeCluster(t)
			err := startRefused(t, s, emergencyControlKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile))
			if !strings.Contains(err.Error(), "all_origin_emergency_control") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("start refused with %v, want all_origin_emergency_control and %q", err, tc.want)
			}
			if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
				t.Fatalf("fixture changed by a refused start:\n%v\n%v", before, after)
			}
			if _, err := os.Lstat(filepath.Join(s.configs[0].ControlDir, serveAdminSocket)); !os.IsNotExist(err) {
				t.Fatalf("admin socket after a refused start: %v", err)
			}
		})
	}
	t.Run("foreign owner", func(t *testing.T) {
		f := hostregtest.New(t)
		f.Enroll()
		if _, err := hostreg.LoadBinding(f.BindingFile, uint32(os.Geteuid())+1); err == nil || !strings.Contains(err.Error(), "owned by the daemon uid") {
			t.Fatalf("binding of another owner: %v", err)
		}
	})
}

// A pending publish does not refuse the start and is not completed by it:
// status says pending and nothing else, previews are refused, and every
// file is as it was (no Reconcile on boot, on status or on preview).
func TestEmergencyControlPendingPublishStaysPending(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	name := filepath.Join(f.Binding.HostStore, registry.CurrentName)
	old, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	f.Intent()
	if err := os.WriteFile(name, old, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(f.BindingFile)
	before := controlTree(t, root)
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, emergencyControlKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile))
	for range 2 {
		reply, err := emergencyCall(t, s.configs[0], statusRequest())
		if err != nil || string(reply) != `{"registry_installed":true,"state":"pending","boot_gate":"not-installed","witness":"not-installed"}` {
			t.Fatalf("status of a pending registry: %s %v", reply, err)
		}
	}
	if _, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyPreviewExit,
		Node: hostregtest.UUIDString(hostregtest.ID(0x55))}); err == nil || err.Error() != errEmergencyPending.Error() {
		t.Fatalf("preview of a pending registry: %v", err)
	}
	closeSolo(t, serve)
	if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("pending registry changed:\n%v\n%v", before, after)
	}
}

// Without the control key the daemon opens no binding and no store and
// answers as EW1a did, even with an enrolled registry next to it. The key
// needs all_origin_emergency, and its path is checked like the policy's.
func TestEmergencyControlAbsentChangesNothing(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	root := filepath.Dir(f.BindingFile)
	before := controlTree(t, root)
	s := newServeCluster(t)
	policy := writePolicy(t, ew1Policy(), 0o600)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
		c.AllOriginAdmin, c.AllOriginAdminPolicy, c.AllOriginEmergency = true, policy, true
	})
	if serve.admin.emergency != nil {
		t.Fatal("a registry is installed without the control key")
	}
	if in, err := installEmergencyControl(t.Context(), s.configs[0]); in != nil || err != nil {
		t.Fatalf("install without the key: %v %v", in, err)
	}
	reply, err := emergencyCall(t, s.configs[0], statusRequest())
	if err != nil || string(reply) != `{"registry_installed":false}` {
		t.Fatalf("status: %s %v", reply, err)
	}
	if _, err := emergencyCall(t, s.configs[0], emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyPreviewExit,
		Node: s.configs[1].NodeID}); err == nil || err.Error() != errNoEmergencyRegistry.Error() {
		t.Fatalf("preview: %v", err)
	}
	closeSolo(t, serve)
	if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("fixture changed without the key")
	}

	for _, tc := range []struct {
		name string
		set  func(*Config)
		want string
	}{
		{"control without emergency", func(c *Config) {
			c.AllOriginAdmin, c.AllOriginAdminPolicy, c.AllOriginEmergencyControl = true, policy, f.BindingFile
		},
			"all_origin_emergency_control requires all_origin_emergency"},
		{"control alone", func(c *Config) { c.AllOriginEmergencyControl = f.BindingFile }, "all_origin_emergency_control requires all_origin_emergency"},
		{"relative control", emergencyControlKeys(policy, "binding.json"), "all_origin_emergency_control must be clean, absolute"},
		{"control inside volume_dir", func(c *Config) { emergencyControlKeys(policy, filepath.Join(c.VolumeDir, "binding.json"))(c) },
			"all_origin_emergency_control overlaps volume_dir"},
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
	// serve, mount and nfs-serve refuse the key like every W1 key.
	c := s.configs[0]
	c.AllOriginEmergencyControl = f.BindingFile
	if !hasW1Key(c) {
		t.Fatal("the control key is not a W1 key")
	}
}

// controlCommand is an emergencyCommand over the fixture's registry, with
// the fixture's coordination policy and a planner that returns the
// fixture's activation plan against the current record.
func controlCommand(t *testing.T, f *hostregtest.Fixture) *emergencyCommand {
	t.Helper()
	in, err := hostreg.Open(t.Context(), f.Binding, f.Policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	return &emergencyCommand{policy: ew1Policy(), nodeID: "n", volumeID: "v", generation: "g", registry: in.Registry, minor: in.Binding.Minor,
		audit: func(context.Context, admin.Event) error { return nil },
		plan: func(_ context.Context, _ em.Control, ref em.ObjectRef, _ emergencyadmin.EmergencyRequest) ([]byte, error) {
			return f.ActivatePlan(ref), nil
		}}
}

// A preview returns the canonical plan document of a plan that extends the
// current record and passes the coordination check, and writes nothing:
// the listing and every digest under the fixture are the same before and
// after, for an accepted preview and for every refused one.
func TestPreviewWritesNothing(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	_, genesisRef := f.Current()
	root := filepath.Dir(f.BindingFile)
	before := controlTree(t, root)
	cmd := controlCommand(t, f)
	peer := admin.Peer{UID: uint32(os.Geteuid())}
	node, closure := hostregtest.UUIDString(hostregtest.ID(0x44)), []string{hostregtest.UUIDString(hostregtest.ID(0x99))}
	preview := func(r emergencyadmin.EmergencyRequest) (json.RawMessage, error) {
		t.Helper()
		r.Version = 1
		frame, err := emergencyadmin.EncodeEmergencyRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		return cmd.Serve(t.Context(), peer, frame)
	}
	activate := emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: node, Closures: closure}
	reply, err := preview(activate)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := emergencyadmin.DecodeEmergencyPlan(reply)
	if err != nil {
		t.Fatalf("reply is not a canonical plan document: %v", err)
	}
	want := f.ActivatePlan(genesisRef)
	sum := sha256.Sum256(want)
	if doc.Action != "activate" || doc.Designated != node || !slices.Equal(doc.Closures, closure) || string(doc.Object) != string(want) ||
		doc.PlanSHA256 != hex.EncodeToString(sum[:]) || doc.ExpectedControl.SHA256 != hex.EncodeToString(genesisRef.SHA256[:]) {
		t.Fatalf("plan document %+v", doc)
	}

	other := hostregtest.UUIDString(hostregtest.ID(0x55))
	for _, tc := range []struct {
		name string
		r    emergencyadmin.EmergencyRequest
		set  func()
		want string
	}{
		{"another node", emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: other, Closures: closure}, nil, "plan does not answer the preview request"},
		{"another closure", emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: node, Closures: []string{other}}, nil, "plan does not answer the preview request"},
		{"another action", emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyPreviewExit, Node: node}, nil, "plan does not answer the preview request"},
		{"loss", emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: node, Closures: closure, Loss: true}, nil, errEmergencyLossDeferred.Error()},
		{"stale plan", activate, func() {
			cmd.plan = func(context.Context, em.Control, em.ObjectRef, emergencyadmin.EmergencyRequest) ([]byte, error) {
				stale := genesisRef
				stale.SHA256[0] ^= 1
				return f.ActivatePlan(stale), nil
			}
		}, registry.ErrConflict.Error()},
		{"planner error", activate, func() {
			cmd.plan = func(context.Context, em.Control, em.ObjectRef, emergencyadmin.EmergencyRequest) ([]byte, error) {
				return nil, errors.New("no launch evidence")
			}
		}, "no launch evidence"},
		{"no planner", activate, func() { cmd.plan = nil }, errNoEmergencyPlanner.Error()},
	} {
		if tc.set != nil {
			tc.set()
		}
		if reply, err := preview(tc.r); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %s %v, want %q", tc.name, reply, err, tc.want)
		}
	}
	// Takeover rule 9: a loss_hold on the scope closure, and an unreadable
	// coordination policy (the daemon's state: no hold source), refuse.
	cmd = controlCommand(t, f)
	f.Policy.Set(func(o *em.PolicyObservation) {
		o.LossHolds = []em.LossHold{{Closure: hostregtest.ID(0x99), Transition: hostregtest.ID(0x41)}}
	})
	if _, err := preview(activate); !errors.Is(err, registry.ErrLossHold) {
		t.Fatalf("preview under loss_hold: %v", err)
	}
	in, err := hostreg.Open(t.Context(), f.Binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	cmd.registry = in.Registry
	if _, err := preview(activate); !errors.Is(err, registry.ErrCoordination) {
		t.Fatalf("preview without a policy reader: %v", err)
	}
	// An unlisted UID gets no preview and no status.
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: ew1Policy().Recovery[0] + 1}, mustFrame(t, activate)); err == nil || err.Error() != "permission denied" {
		t.Fatalf("unlisted preview: %v", err)
	}
	if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("previews changed the fixture:\n%v\n%v", before, after)
	}
}

func mustFrame(t *testing.T, r emergencyadmin.EmergencyRequest) []byte {
	t.Helper()
	r.Version = 1
	frame, err := emergencyadmin.EncodeEmergencyRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

// With a registry installed, a listed recovery principal is still denied
// every effect, audited once as denied, with the read-only error; the
// registry and its files do not change (no signer, no approval verifier).
func TestEmergencyControlRecoveryStaysDenied(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	root := filepath.Dir(f.BindingFile)
	before := controlTree(t, root)
	cmd := controlCommand(t, f)
	var events []admin.Event
	cmd.audit = func(_ context.Context, e admin.Event) error { events = append(events, e); return nil }
	recovery := admin.Peer{UID: ew1Policy().Recovery[0]}
	resume := mustFrame(t, emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyResume, Transition: hostregtest.UUIDString(hostregtest.ID(0x30))})
	if _, err := cmd.Serve(t.Context(), recovery, resume); err == nil || err.Error() != errEmergencyReadOnly.Error() {
		t.Fatalf("resume by a recovery principal: %v", err)
	}
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: uint32(os.Geteuid())}, resume); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("resume by the daemon uid: %v", err)
	}
	if len(events) != 2 || events[0].Outcome != "denied" || events[1].Outcome != "denied" {
		t.Fatalf("events %+v", events)
	}
	if after := controlTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("a denied recovery request changed the fixture")
	}
}

// Takeover rule 9: with accept-loss and the control key, the loss command
// reads the emergency state from the installed registry; without the
// control key it has no observer, as W2 left it.
func TestAcceptLossObservesInstalledRegistry(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	f.Intent()
	in, err := hostreg.Open(t.Context(), f.Binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	obs := registry.LossObserver{Registry: in.Registry}
	st, err := obs.Observe(t.Context(), record.UUID{})
	if err != nil || st != (loss.EmergencyState{Revision: 2, Member: true}) {
		t.Fatalf("observed %+v %v", st, err)
	}
	c := Config{NodeID: "n", VolumeID: "v", AllOriginAcceptLoss: true}
	audit, err := admin.OpenAudit(t.Context(), filepath.Join(privateTempDir(t), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audit.Close() }()
	if got := lossCommand(c, audit, nil, in).Effects.Emergency; got != obs {
		t.Fatalf("loss observer with a registry: %+v", got)
	}
	if got := lossCommand(c, audit, nil, nil).Effects.Emergency; got != nil {
		t.Fatalf("loss observer without a registry: %+v", got)
	}
}

// privateTempDir is a fresh directory with mode 0700.
func privateTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

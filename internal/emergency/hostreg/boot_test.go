package hostreg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// The boot tests build their registry with the exported fixture package's
// pieces by hand, because that package imports this one.

type guardOf registry.Guard

func (g guardOf) Guard(context.Context, em.NodeLaunch) (registry.Guard, error) {
	return registry.Guard(g), nil
}

func witness(rev uint64) gate.Witness {
	w := gate.Witness{Revision: rev, GuardRevision: 2, Control: em.ObjectRef{Kind: em.KindControl, Length: 391}}
	for i := range w.Registry {
		w.Registry[i] = 0x0a
	}
	w.Control.SHA256[0] = byte(rev)
	return w
}

// The witness file round-trips, and every other byte string, owner, mode
// or file type is refused. A missing file is ErrNoWitness.
func TestWitnessFileRefusesEverythingButItsCanonicalForm(t *testing.T) {
	uid := uint32(os.Geteuid())
	dir := t.TempDir()
	if _, err := ReadWitness(dir, uid); !errors.Is(err, ErrNoWitness) {
		t.Fatalf("missing witness: %v", err)
	}
	if err := WriteWitness(dir, gate.Witness{}); err == nil {
		t.Fatal("the zero witness was written")
	}
	want := witness(7)
	if err := WriteWitness(dir, want); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadWitness(dir, uid); err != nil || got != want {
		t.Fatalf("read %+v %v", got, err)
	}
	name := filepath.Join(dir, WitnessName)
	good, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temporary file left behind: %v", entries)
	}
	if _, err := ReadWitness(dir, uid+1); err == nil {
		t.Fatal("witness of another owner read")
	}
	s := string(good)
	for what, raw := range map[string]string{
		"empty":            "",
		"torn":             s[:len(s)/2],
		"trailing":         s + "\n",
		"unknown field":    strings.Replace(s, `{"control_length"`, `{"a":1,"control_length"`, 1),
		"zero revision":    strings.Replace(s, `"revision":"7"`, `"revision":"0"`, 1),
		"leading zero":     strings.Replace(s, `"revision":"7"`, `"revision":"07"`, 1),
		"number":           strings.Replace(s, `"revision":"7"`, `"revision":7`, 1),
		"zero guard":       strings.Replace(s, `"guard_revision":"2"`, `"guard_revision":"0"`, 1),
		"other schema":     strings.Replace(s, WitnessSchema, "homelabfs.emergency-witness/2", 1),
		"uppercase digest": strings.Replace(s, `"control_sha256":"07`, `"control_sha256":"0A`, 1),
	} {
		if raw == s {
			t.Fatalf("%s: the edit changed nothing", what)
		}
		if err := os.WriteFile(name, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if w, err := ReadWitness(dir, uid); err == nil {
			t.Errorf("%s: read %+v", what, w)
		}
	}
	if err := os.WriteFile(name, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0o620); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWitness(dir, uid); err == nil {
		t.Fatal("group-writable witness read")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), name); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWitness(dir, uid); err == nil || errors.Is(err, ErrNoWitness) {
		t.Fatalf("symlinked witness: %v", err)
	}
}

// A write that stops before the rename (a kill after the decision and
// before the witness is durable) leaves the old witness as the witness:
// the next start decides again from it. Only a completed write moves it.
func TestWitnessPersistedBeforeActing(t *testing.T) {
	uid := uint32(os.Geteuid())
	dir := t.TempDir()
	old, next := witness(1), witness(2)
	if err := WriteWitness(dir, old); err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("killed here")
	defer func() { witnessHook = nil }()
	for _, at := range []string{"create", "sync", "rename"} {
		witnessHook = func(step string) error {
			if step == at {
				return stopped
			}
			return nil
		}
		if err := WriteWitness(dir, next); !errors.Is(err, stopped) {
			t.Fatalf("stop at %s: %v", at, err)
		}
		if got, err := ReadWitness(dir, uid); err != nil || got != old {
			t.Fatalf("after a stop at %s the witness is %+v %v, want the old one", at, got, err)
		}
	}
	witnessHook = nil
	if err := WriteWitness(dir, next); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadWitness(dir, uid); err != nil || got != next {
		t.Fatalf("after the completed write: %+v %v", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temporary file left behind: %v", entries)
	}
}

// Boot refuses by name without a launch ID and takes it from nowhere else.
func TestBootRefusesWithoutLaunchID(t *testing.T) {
	in := &Installed{}
	self := cluster.Identity{Cluster: fsapi.UUID{1}, Node: fsapi.UUID{2}, Incarnation: fsapi.UUID{3}}
	for _, id := range []string{"", "0", "00000000-0000-0000-0000-000000000000", "51515151-5151-4151-8151-51515151515", "51515151-5151-4151-8151-51515151515G",
		"51515151-5151-4151-8151-51515151515A", " 51515151-5151-4151-8151-515151515151"} {
		b, err := in.Boot(t.Context(), self, id, guardOf{Revision: 1}, uint32(os.Geteuid()))
		if b != nil || !errors.Is(err, ErrBootRefused) || !errors.Is(err, ErrNoLaunchID) || !strings.Contains(err.Error(), "no launch id configured") {
			t.Fatalf("launch id %q: %v %v", id, b, err)
		}
	}
}

type fakeNormal struct{ negotiated, checked int }

func (f *fakeNormal) Check(cluster.Identity, transport.Frame, transport.Direction) error {
	f.checked++
	return nil
}
func (f *fakeNormal) Advertise() ([]byte, error) { return []byte("cap"), nil }
func (f *fakeNormal) Negotiate(cluster.Identity, fsapi.UUID, []byte) error {
	f.negotiated++
	return nil
}

type checkOnly struct{}

func (checkOnly) Check(cluster.Identity, transport.Frame, transport.Direction) error { return nil }

// Until a normal policy is installed the gated Authorizer negotiates no
// normal session and passes no frame to the normal Authorizer; the normal
// Authorizer must be one that negotiates.
func TestBootAuthorizerDeniesOutsideNormalMode(t *testing.T) {
	self := cluster.Identity{Cluster: fsapi.UUID{1}, Node: fsapi.UUID{2}, Incarnation: fsapi.UUID{3}}
	peer := cluster.Identity{Cluster: fsapi.UUID{1}, Node: fsapi.UUID{4}, Incarnation: fsapi.UUID{5}}
	b := &Boot{self: self, peers: []fsapi.UUID{peer.Node}}
	if err := b.Barred(); !errors.Is(err, gate.ErrDenied) {
		t.Fatalf("no gate yet: %v", err)
	}
	if err := b.Install(nil); err == nil {
		t.Fatal("installed before the authorizer exists")
	}
	if _, err := b.Authorizer(checkOnly{}); err == nil {
		t.Fatal("a normal Authorizer without negotiation was wrapped")
	}
	normal := &fakeNormal{}
	a, err := b.Authorizer(normal)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Barred(); !errors.Is(err, gate.ErrDenied) || errors.Is(err, gate.ErrInEmergency) {
		t.Fatalf("no policy yet: %v", err)
	}
	n := a.(transport.Negotiator)
	if err := n.Negotiate(peer, fsapi.UUID{9}, []byte("cap")); !errors.Is(err, gate.ErrDenied) {
		t.Fatalf("negotiate before a policy: %v", err)
	}
	if err := a.Check(peer, transport.Frame{}, transport.Direction(0)); !errors.Is(err, gate.ErrDenied) {
		t.Fatalf("check before a policy: %v", err)
	}
	if normal.negotiated != 0 || normal.checked != 0 {
		t.Fatalf("the normal Authorizer was consulted: %+v", normal)
	}
	if c, err := n.Advertise(); err != nil || string(c) != "cap" {
		t.Fatalf("advertise: %q %v", c, err)
	}
}

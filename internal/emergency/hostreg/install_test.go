package hostreg_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// tree is every name under the binding's directories with its mode and,
// for a file, the digest of its bytes.
func tree(t *testing.T, b hostreg.Binding) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, d := range b.Dirs() {
		err := filepath.WalkDir(d.Path, func(name string, e fs.DirEntry, err error) error {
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
	}
	return out
}

func sameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("tree changed: %d names before, %d after", len(before), len(after))
	}
	for name, v := range before {
		if after[name] != v {
			t.Fatalf("%s changed: %q -> %q", name, v, after[name])
		}
	}
}

func open(t *testing.T, f *hostregtest.Fixture) (*hostreg.Installed, error) {
	t.Helper()
	b, err := hostreg.LoadBinding(f.BindingFile, uint32(os.Geteuid()))
	if err != nil {
		return nil, err
	}
	if err := b.CheckDirs(uint32(os.Geteuid()), nil); err != nil {
		return nil, err
	}
	in, err := hostreg.Open(t.Context(), b, f.Policy)
	if err == nil {
		t.Cleanup(func() { _ = in.Close() })
	}
	return in, err
}

// An enrolled registry opens read-only at every revision, reads what the
// operator published, and the open writes nothing. A CAS through the
// installed registry is refused (no signer), also unchanged on disk.
func TestOpenReadsEnrolledRegistryWithoutWriting(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	f.Intent()
	want, wantRef := f.Current()
	before := tree(t, f.Binding)
	in, err := open(t, f)
	if err != nil {
		t.Fatal(err)
	}
	got, ref, err := in.Registry.Current()
	if err != nil || ref != wantRef || got.Revision != 2 || got.Phase != em.PhaseIntent || got.Transition != want.Transition {
		t.Fatalf("current %+v %v %v", got, ref, err)
	}
	next := got
	next.Revision, next.Previous, next.Phase = 3, &ref, em.PhaseExcluding
	if _, err := in.Registry.CAS(t.Context(), registry.Proposal{Expected: ref, Next: next, Guard: registry.Guard{Revision: 1}}); err == nil {
		t.Fatal("CAS through the read-only registry succeeded")
	}
	if err := in.Registry.Reconcile(t.Context()); err != nil {
		t.Fatalf("reconcile of a settled registry: %v", err)
	}
	sameTree(t, before, tree(t, f.Binding))
}

// Open never initializes and never repairs: no pointer is ErrNotEnrolled,
// a restored older CURRENT, a missing audit frontier and a CURRENT naming
// another object are lost continuity, and every refusal leaves the
// directories byte-identical.
func TestOpenRefusesWithoutWriting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *hostregtest.Fixture)
		want  error
	}{
		{"never enrolled", func(*testing.T, *hostregtest.Fixture) {}, registry.ErrNotEnrolled},
		{"CURRENT older than the frontier", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			name := filepath.Join(f.Binding.HostStore, registry.CurrentName)
			old, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			f.Intent()
			f.Excluding()
			if err := os.WriteFile(name, old, 0o600); err != nil {
				t.Fatal(err)
			}
		}, registry.ErrContinuity},
		{"audit frontier missing", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			if err := os.Remove(filepath.Join(f.Binding.AuditStore, registry.FrontierName)); err != nil {
				t.Fatal(err)
			}
		}, registry.ErrContinuity},
		{"CURRENT missing after revision 1", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			f.Intent()
			if err := os.Remove(filepath.Join(f.Binding.HostStore, registry.CurrentName)); err != nil {
				t.Fatal(err)
			}
		}, registry.ErrContinuity},
		{"another frontier key", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			b := f.Binding
			b.FrontierPublicKey = hex.EncodeToString(make([]byte, 31)) + "01"
			f.WriteBinding(b)
		}, registry.ErrContinuity},
		{"another registry", func(t *testing.T, f *hostregtest.Fixture) {
			f.Enroll()
			b := f.Binding
			b.Registry = hostregtest.UUIDString(hostregtest.ID(0x0b))
			f.WriteBinding(b)
		}, registry.ErrContinuity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := hostregtest.New(t)
			tc.setup(t, f)
			before := tree(t, f.Binding)
			if in, err := open(t, f); !errors.Is(err, tc.want) {
				t.Fatalf("open: %v %v, want %v", in, err, tc.want)
			}
			sameTree(t, before, tree(t, f.Binding))
		})
	}
}

// A pending publish (CURRENT one record behind the frontier) opens and
// stays pending: reads refuse with ErrPending and nothing is completed.
func TestOpenLeavesPendingPublishPending(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	name := filepath.Join(f.Binding.HostStore, registry.CurrentName)
	old, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	_, genesisRef := f.Current()
	f.Intent()
	if err := os.WriteFile(name, old, 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, f.Binding)
	in, err := open(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := in.Registry.Current(); !errors.Is(err, registry.ErrPending) {
		t.Fatalf("current of a pending registry: %v", err)
	}
	if err := in.Registry.Preview(t.Context(), f.ActivatePlan(genesisRef), nil, false, false); !errors.Is(err, registry.ErrPending) {
		t.Fatalf("preview of a pending registry: %v", err)
	}
	sameTree(t, before, tree(t, f.Binding))
}

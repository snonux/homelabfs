package hostreg_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

const patience = time.Minute // for what comes, on a slow machine too

func opened(t *testing.T, f *hostregtest.Fixture) *hostreg.Installed {
	t.Helper()
	in, err := hostreg.Open(t.Context(), f.Binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	return in
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// C40: the look finds what another process wrote since the start, which the open registry does not know, and
// takes everything that it cannot read for an emergency.
func TestStillNormal(t *testing.T) {
	for name, c := range map[string]struct {
		does func(*testing.T, *hostregtest.Fixture)
		want error
	}{
		"nothing": {func(*testing.T, *hostregtest.Fixture) {}, nil},
		"intent":  {func(_ *testing.T, f *hostregtest.Fixture) { f.Intent() }, hostreg.ErrEmergency},
		"a later phase": {func(_ *testing.T, f *hostregtest.Fixture) { f.Intent(); f.Excluding() },
			hostreg.ErrEmergency},
		"a publish half way": {func(t *testing.T, f *hostregtest.Fixture) {
			current := filepath.Join(f.Binding.HostStore, registry.CurrentName)
			before, err := os.ReadFile(current)
			must(t, err)
			f.Intent()
			must(t, os.WriteFile(current, before, 0o600))
		}, registry.ErrPending},
		"another record, normal too": {func(t *testing.T, f *hostregtest.Fixture) {
			other := hostregtest.NewFor(t, hostregtest.ID(1), [3]em.UUID{hostregtest.ID(0x44), hostregtest.ID(0x55), hostregtest.ID(0x66)}, hostregtest.ID(0x55))
			other.Enroll()
			for to, from := range map[string]string{f.Binding.HostStore: other.Binding.HostStore, f.Binding.AuditStore: other.Binding.AuditStore} {
				must(t, os.Rename(to, to+".old"))
				must(t, os.Rename(from, to))
			}
		}, hostreg.ErrChanged},
		"no registry": {func(t *testing.T, f *hostregtest.Fixture) {
			must(t, os.Remove(filepath.Join(f.Binding.HostStore, registry.CurrentName)))
			must(t, os.Remove(filepath.Join(f.Binding.AuditStore, registry.FrontierName)))
		}, registry.ErrNotEnrolled},
		"a damaged one": {func(t *testing.T, f *hostregtest.Fixture) {
			must(t, os.WriteFile(filepath.Join(f.Binding.HostStore, registry.CurrentName), []byte("?"), 0o600))
		}, errAny},
	} {
		t.Run(name, func(t *testing.T) {
			f := hostregtest.New(t)
			f.Enroll()
			still := opened(t, f).StillNormal(patience)
			must(t, still())
			c.does(t, f)
			before := tree(t, f.Binding)
			for range 2 {
				if err := still(); !errors.Is(err, c.want) && (c.want != errAny || err == nil) {
					t.Fatalf("%v, want %v", err, c.want)
				}
			}
			sameTree(t, before, tree(t, f.Binding))
		})
	}
}

var errAny = errors.New("any")

// A registry that was not readable at the start stays an emergency for this process, whatever becomes of it.
func TestStillNormalAfterAPendingStart(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	current := filepath.Join(f.Binding.HostStore, registry.CurrentName)
	before, err := os.ReadFile(current)
	must(t, err)
	f.Intent()
	after, err := os.ReadFile(current)
	must(t, err)
	must(t, os.WriteFile(current, before, 0o600))
	still := opened(t, f).StillNormal(patience)
	must(t, os.WriteFile(current, after, 0o600))
	if err := still(); !errors.Is(err, hostreg.ErrChanged) || !errors.Is(err, registry.ErrPending) {
		t.Fatal(err)
	}
}

// Beside a disk that hangs every call ends, and one read stays behind, not one for each call. When the disk is
// back, the next look is a new one.
func TestALookThatHangs(t *testing.T) {
	var began atomic.Int64
	let := make(chan struct{})
	still := hostreg.Looks(20*time.Millisecond, func(context.Context) error { began.Add(1); <-let; return nil })
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if err := still(); !errors.Is(err, hostreg.ErrSlowLook) {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if n := began.Load(); n != 1 {
		t.Fatalf("%d reads at the disk", n)
	}
	close(let)
	for end := time.Now().Add(patience); still() != nil; {
		if time.Now().After(end) {
			t.Fatal("the disk is back, and no look sees it")
		}
	}
	if began.Load() < 2 {
		t.Fatal("the answer of the read that hung was taken for a later one")
	}
}

// Every one of several calls at once looks from its own beginning on.
func TestEachLookIsFresh(t *testing.T) {
	var state atomic.Int64
	still := hostreg.Looks(patience, func(context.Context) error {
		if state.Load() > 0 {
			return hostreg.ErrEmergency
		}
		return nil
	})
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for range 50 {
				before := state.Load()
				if err := still(); before > 0 && err == nil {
					t.Error("an emergency from before the call was not seen")
				}
			}
			state.Add(1)
		})
	}
	all.Wait()
}

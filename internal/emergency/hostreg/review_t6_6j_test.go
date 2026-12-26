package hostreg_test

// Independent review of ad5 T6 slice 6j, part 23: the look at a registry that another process writes, or that is
// damaged or put back in part.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
)

// Attack 2: looks run while another process begins an emergency. A look that begins after the first refusal, or
// after the operator's command is through, never says normal again.
func TestReviewT66jLooksBesideAPublish(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	var stills [4]func() error
	for i := range stills {
		stills[i] = opened(t, f).StillNormal(patience)
	}
	var refused, through atomic.Bool
	var looks atomic.Int64
	var all sync.WaitGroup
	for _, still := range stills {
		for range 2 { // two at a time wait for each other
			all.Go(func() {
				for after := 0; after < 3; {
					late := refused.Load()
					if through.Load() {
						late, after = true, after+1
					}
					err := still()
					looks.Add(1)
					if err == nil && late {
						t.Error("normal again")
					}
					if err != nil {
						refused.Store(true)
					}
				}
			})
		}
	}
	for looks.Load() < 8 {
		if err := stills[0](); err != nil {
			t.Error(err)
			break
		}
	}
	f.Intent()
	through.Store(true)
	all.Wait()
}

// files are those of both stores, by name.
func files(t *testing.T, b hostreg.Binding) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, dir := range []string{b.HostStore, b.AuditStore} {
		must(t, filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			out[name], err = os.ReadFile(name)
			return err
		}))
	}
	return out
}

// Attack 2: behind an emergency each file alone is taken away, cut, changed in each of some places, made a link to
// itself elsewhere, or put back to what it was before. Not one of them makes the look say normal.
func TestReviewT66jNoSingleFileHidesAnEmergency(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	still := opened(t, f).StillNormal(patience)
	before := files(t, f.Binding)
	f.Intent()
	after := files(t, f.Binding)
	tries := 0
	for name, now := range after {
		attempts := map[string]func() error{
			"gone":  func() error { return os.Remove(name) },
			"empty": func() error { return os.WriteFile(name, nil, 0o600) },
			"cut":   func() error { return os.WriteFile(name, now[:len(now)/2], 0o600) },
			"a directory": func() error {
				if err := os.Remove(name); err != nil {
					return err
				}
				return os.Mkdir(name, 0o700)
			},
		}
		if old, ok := before[name]; ok {
			attempts["as before"] = func() error { return os.WriteFile(name, old, 0o600) }
		}
		for i := range min(len(now), 24) {
			at := i * len(now) / 24
			attempts[fmt.Sprintf("byte %d", at)] = func() error {
				bad := append([]byte(nil), now...)
				bad[at%len(now)] ^= 1
				return os.WriteFile(name, bad, 0o600)
			}
		}
		for how, do := range attempts {
			must(t, do())
			tries++
			if err := still(); err == nil {
				t.Errorf("%s %s: normal", strings.TrimPrefix(name, filepath.Dir(f.Binding.HostStore)), how)
			}
			must(t, os.RemoveAll(name))
			must(t, os.WriteFile(name, now, 0o600))
		}
	}
	if err := still(); err == nil || tries < 20 {
		t.Fatalf("%v after %d tries", err, tries)
	}
	t.Logf("%d files, %d tries", len(after), tries)
}

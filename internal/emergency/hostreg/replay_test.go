package hostreg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
)

const (
	rNonce1 = "11111111-1111-4111-8111-111111111111"
	rNonce2 = "22222222-2222-4222-8222-222222222222"
	rTrans  = "33333333-3333-4333-8333-333333333333"
)

func replayRec(nonce string, ordinal uint64) emergencyadmin.ConsumedApproval {
	return emergencyadmin.ConsumedApproval{Nonce: nonce, Transition: rTrans, PlanSHA256: strings.Repeat("ab", 32),
		ApprovalSHA256: strings.Repeat("cd", 32), Ordinal: ordinal}
}

// enrolledReplay makes the directory and ORDINAL as the enrollment step
// does.
func enrolledReplay(t *testing.T) (*ReplayStore, string) {
	t.Helper()
	witness := t.TempDir()
	dir := filepath.Join(witness, ReplayDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ReplayOrdinal), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return NewReplayStore(witness, uint32(os.Geteuid())), dir
}

func TestReplayStoreKeepsConsumedApprovals(t *testing.T) {
	s, dir := enrolledReplay(t)
	if recs, err := s.Load(); err != nil || len(recs) != 0 {
		t.Fatalf("fresh store: %v, %v", recs, err)
	}
	for _, c := range []emergencyadmin.ConsumedApproval{replayRec(rNonce1, 3), replayRec(rNonce2, 7)} {
		if err := s.Consume(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Consume(replayRec(rNonce1, 9)); err == nil {
		t.Fatal("a nonce was consumed twice")
	}
	recs, err := NewReplayStore(filepath.Dir(dir), uint32(os.Geteuid())).Load()
	if err != nil || len(recs) != 2 {
		t.Fatalf("reloaded: %v, %v", recs, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ReplayOrdinal)); err != nil || string(raw) != "7\n" {
		t.Fatalf("ordinal pointer %q, %v", raw, err)
	}
	if st, err := os.Stat(filepath.Join(dir, rNonce1)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("approval file mode: %v, %v", st, err)
	}
}

// A kill at each step: whatever is durable decides, and a consumed
// approval is never forgotten.
func TestReplayStoreCrashPoints(t *testing.T) {
	for step, wantConsumed := range map[string]bool{"create": false, "sync " + rNonce1: true, "ordinal": true, "sync " + replayTemp: true} {
		t.Run(step, func(t *testing.T) {
			s, _ := enrolledReplay(t)
			replayHook = func(at string) error {
				if at == step {
					return errors.New("killed")
				}
				return nil
			}
			defer func() { replayHook = nil }()
			if err := s.Consume(replayRec(rNonce1, 4)); err == nil {
				t.Fatal("consume reported success")
			}
			replayHook = nil
			recs, err := s.Load()
			if err != nil {
				t.Fatalf("the next start cannot read the state: %v", err)
			}
			if (len(recs) == 1) != wantConsumed {
				t.Fatalf("%d records, want consumed=%v", len(recs), wantConsumed)
			}
		})
	}
}

func TestReplayStoreRefusesEverythingButItsExactState(t *testing.T) {
	uid := uint32(os.Geteuid())
	for name, damage := range map[string]func(t *testing.T, dir string){
		"no directory":   func(t *testing.T, dir string) { must(t, os.RemoveAll(dir)) },
		"directory mode": func(t *testing.T, dir string) { must(t, os.Chmod(dir, 0o750)) },
		"directory symlink": func(t *testing.T, dir string) {
			must(t, os.Rename(dir, dir+".real"))
			must(t, os.Symlink(dir+".real", dir))
		},
		"no ordinal": func(t *testing.T, dir string) { must(t, os.Remove(filepath.Join(dir, ReplayOrdinal))) },
		"ordinal not a number": func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, ReplayOrdinal), []byte("x\n"), 0o600))
		},
		"ordinal no newline": func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, ReplayOrdinal), []byte("4"), 0o600))
		},
		"ordinal above every record": func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, ReplayOrdinal), []byte("5\n"), 0o600))
		},
		"record removed": func(t *testing.T, dir string) { must(t, os.Remove(filepath.Join(dir, rNonce1))) },
		"torn record":    func(t *testing.T, dir string) { must(t, os.Truncate(filepath.Join(dir, rNonce1), 20)) },
		"empty record":   func(t *testing.T, dir string) { must(t, os.Truncate(filepath.Join(dir, rNonce1), 0)) },
		"trailing byte":  func(t *testing.T, dir string) { appendByte(t, filepath.Join(dir, rNonce1)) },
		"record under another name": func(t *testing.T, dir string) {
			must(t, os.Rename(filepath.Join(dir, rNonce1), filepath.Join(dir, rNonce2)))
		},
		"record symlink": func(t *testing.T, dir string) {
			must(t, os.Rename(filepath.Join(dir, rNonce1), filepath.Join(dir, "..", "moved")))
			must(t, os.Symlink(filepath.Join(dir, "..", "moved"), filepath.Join(dir, rNonce1)))
		},
		"record group-writable": func(t *testing.T, dir string) { must(t, os.Chmod(filepath.Join(dir, rNonce1), 0o620)) },
		"stray file":            func(t *testing.T, dir string) { must(t, os.WriteFile(filepath.Join(dir, "notes"), []byte("x"), 0o600)) },
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := enrolledReplay(t)
			must(t, s.Consume(replayRec(rNonce1, 4)))
			damage(t, dir)
			if recs, err := NewReplayStore(filepath.Dir(dir), uid).Load(); err == nil {
				t.Fatalf("loaded %v", recs)
			}
		})
	}
	// Another owner's directory is not this daemon's state.
	s, dir := enrolledReplay(t)
	_ = s
	if _, err := NewReplayStore(filepath.Dir(dir), uid+1).Load(); err == nil {
		t.Fatal("loaded a directory of another uid")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func appendByte(t *testing.T, name string) {
	t.Helper()
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	_, err = f.Write([]byte{'\n'})
	must(t, errors.Join(err, f.Close()))
}

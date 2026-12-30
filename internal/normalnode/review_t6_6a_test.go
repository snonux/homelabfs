package normalnode

// Independent review of T6 slice 6a: a stored answer holds the node
// (docs/spec/Takeover/12-participant-messages.md). Findings 35 and 36 are cured, and their tests
// turned round.

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

func reviewDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// What a killed write, an empty store or a stranger leaves in a control directory holds no node
// without the key, and the start leaves it as it is.
func TestReviewT66aHarmlessLeftovers(t *testing.T) {
	attempt := func(c string) string {
		return filepath.Join(c, participant.Directory, id(1).String(), id(90).String())
	}
	for name, make := range map[string]func(t *testing.T, c string){
		"an empty store":        func(t *testing.T, c string) { reviewDo(t, os.Mkdir(filepath.Join(c, participant.Directory), 0o700)) },
		"a store without a try": func(t *testing.T, c string) { reviewDo(t, os.MkdirAll(filepath.Dir(attempt(c)), 0o700)) },
		"a try without a file":  func(t *testing.T, c string) { reviewDo(t, os.MkdirAll(attempt(c), 0o700)) },
		"temporary files, empty and full": func(t *testing.T, c string) {
			reviewDo(t, os.MkdirAll(attempt(c), 0o700))
			reviewDo(t, os.WriteFile(filepath.Join(attempt(c), "s00019.hfsntpa.tmp"), nil, 0o600))
			reviewDo(t, os.WriteFile(filepath.Join(attempt(c), "s00020.hfsntpa.tmp"), []byte("half"), 0o600))
		},
		"names that are nearly a version": func(t *testing.T, c string) {
			for _, n := range []string{"participant-v", "participant-vx", "participant-v1.bak", "participant-v2.old", "participant-v-2", "xparticipant-v2", "PARTICIPANT-V2"} {
				reviewDo(t, os.Mkdir(filepath.Join(c, n), 0o700))
			}
		},
		"odd names, a closed directory": func(t *testing.T, c string) {
			reviewDo(t, os.WriteFile(filepath.Join(c, "a\nb\xff"), nil, 0))
			reviewDo(t, os.Mkdir(filepath.Join(c, "closed"), 0))
		},
		"three thousand files": func(t *testing.T, c string) {
			for i := range 3000 {
				reviewDo(t, os.WriteFile(filepath.Join(c, fmt.Sprintf("f%d", i)), nil, 0o600))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHeldNode(t, nil)
			make(t, h.cfg.ControlDir)
			before := h.tree()
			if n := h.start(); !n.Replication().Installed() {
				_, err := n.InstallAuthority()
				t.Fatalf("a healthy node is held: %v", err)
			}
			if h.tree() != before {
				t.Fatal("the start changed the store")
			}
		})
	}
}

// What nobody can judge holds a node without the key, also in the first look of the start.
func TestReviewT66aStrangeStores(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, c string){
		"a dangling link in place of the store": func(t *testing.T, c string) { reviewDo(t, os.Symlink("gone", filepath.Join(c, participant.Directory))) },
		"a file in place of the store": func(t *testing.T, c string) {
			reviewDo(t, os.WriteFile(filepath.Join(c, participant.Directory), nil, 0o600))
		},
		"a later version, with a zero": func(t *testing.T, c string) { reviewDo(t, os.Mkdir(filepath.Join(c, "participant-v02"), 0o700)) },
		"a later version as a file": func(t *testing.T, c string) {
			reviewDo(t, os.WriteFile(filepath.Join(c, "participant-v3"), nil, 0o600))
		},
		"another cluster": func(t *testing.T, c string) {
			reviewDo(t, os.MkdirAll(filepath.Join(c, participant.Directory, id(9).String()), 0o700))
		},
		"a strange file": func(t *testing.T, c string) {
			reviewDo(t, os.MkdirAll(filepath.Join(c, participant.Directory, id(1).String()), 0o700))
			reviewDo(t, os.WriteFile(filepath.Join(c, participant.Directory, id(1).String(), "note"), nil, 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHeldNode(t, nil)
			make(t, h.cfg.ControlDir)
			n := h.start()
			if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrStoppedGates) || errors.Is(err, participant.ErrGatesStopped) {
				t.Fatalf("installed %v, %v", ok, err)
			}
			if h.grants.count() != 0 {
				t.Fatal("a held node asks etcd")
			}
		})
	}
}

// Two answers, one whole and one damaged: the whole one names the reason for its authority, and
// the damaged one holds every other.
func TestReviewT66aTwoAnswers(t *testing.T) {
	h := afterAnswer(t, participant.StepGate)
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepPreserve)); err != nil {
		t.Logf("the second step: %v", err)
	}
	reviewDo(t, n.Close())
	file := h.answerFile("s00019.hfsntpa")
	other := filepath.Join(filepath.Dir(filepath.Dir(file)), id(94).String())
	reviewDo(t, os.Mkdir(other, 0o700))
	raw, err := os.ReadFile(file)
	reviewDo(t, err)
	reviewDo(t, os.WriteFile(filepath.Join(other, "s00020.hfsntpa"), raw[:len(raw)-1], 0o600))
	h.cfg.Replication.Takeover = nil
	h.without(participant.ErrGatesStopped)
	h.change(func(a *record.NormalAuthority) { a.Closure = id(112) })
	next, err := record.EncodeNormalAuthority(h.auth)
	reviewDo(t, err)
	reviewDo(t, os.WriteFile(h.cfg.Replication.AuthorityFile, next, 0o600))
	h.without(participant.ErrBlocked)
}

// Many installs at once, while the answer appears under its name only after some looks: whoever
// looked after it was there is refused, and nobody installs once one was held for the gate.
func TestReviewT66aInstallsAtOnce(t *testing.T) {
	h := afterAnswer(t, participant.StepGate)
	h.cfg.Replication.Takeover = nil
	for range 20 {
		n := h.start()
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				var err error
				if i%2 == 0 {
					_, err = n.InstallAuthority()
				} else {
					err = n.repl.Install(h.auth)
				}
				if !errors.Is(err, participant.ErrGatesStopped) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		reviewDo(t, n.Close())
	}
}

// Finding 36, cured: the look reads only the names of the control directory, so a file that goes
// away meanwhile holds nobody.
func TestReviewT66aAFileThatGoesAwayHoldsNobody(t *testing.T) {
	h := newHeldNode(t, nil)
	n := h.start()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for k := 0; ; k++ {
				select {
				case <-stop:
					return
				default:
				}
				name := filepath.Join(h.cfg.ControlDir, fmt.Sprintf(".authority-install-%d-%d", i, k%50))
				_ = os.WriteFile(name, nil, 0o600)
				_ = os.Remove(name)
			}
		})
	}
	for range 3000 {
		n.answered.mu.Lock()
		n.answered.known = false
		n.answered.mu.Unlock()
		if err := n.refuseStoppedGates(t.Context(), h.auth); err != nil {
			t.Error(err)
			break
		}
	}
	close(stop)
	wg.Wait()
}

// Finding 35 in one node, cured: a socket, a pipe or a link in the control directory holds nobody,
// unless it has the name of another version of the store.
func TestReviewT66aASpecialFileHoldsByItsNameOnly(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, name string){
		"socket": func(t *testing.T, name string) {
			l, err := net.Listen("unix", name)
			reviewDo(t, err)
			t.Cleanup(func() { _ = l.Close() })
		},
		"pipe": func(t *testing.T, name string) { reviewDo(t, syscall.Mkfifo(name, 0o600)) },
		"link": func(t *testing.T, name string) { reviewDo(t, os.Symlink("nowhere", name)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir()) // a socket's name is short
			for _, c := range []struct {
				file  string
				holds bool
			}{{"x", false}, {"participant-v", false}, {"participant-v2", true}} {
				h := newHeldNode(t, nil)
				make(t, "made")
				file := filepath.Join(h.cfg.ControlDir, c.file)
				reviewDo(t, os.Rename("made", file))
				n := h.start()
				if ok, err := n.InstallAuthority(); ok == c.holds || errors.Is(err, participant.ErrNewer) != c.holds {
					t.Fatalf("%s: installed %v, %v", c.file, ok, err)
				}
				reviewDo(t, os.Remove(file))
				if ok, err := n.InstallAuthority(); !ok || err != nil {
					t.Fatalf("without %s: %v, %v", c.file, ok, err)
				}
			}
		})
	}
}

// A store that this process may not read holds the node. It needs a run without root.
func TestReviewT66aNoRightToRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	h := afterAnswer(t, participant.StepGate)
	h.cfg.Replication.Takeover = nil
	dir := filepath.Dir(h.answerFile("s00019.hfsntpa"))
	for _, name := range []string{h.answerFile("s00019.hfsntpa"), dir, filepath.Dir(dir), filepath.Join(h.cfg.ControlDir, participant.Directory)} {
		st, err := os.Stat(name)
		reviewDo(t, err)
		reviewDo(t, os.Chmod(name, 0))
		n := h.start()
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrStoppedGates) || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("%s: installed %v, %v", filepath.Base(name), ok, err)
		}
		reviewDo(t, os.Chmod(name, st.Mode().Perm()))
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrGatesStopped) {
			t.Fatalf("%s, readable again: installed %v, %v", filepath.Base(name), ok, err)
		}
		reviewDo(t, n.Close())
	}
}

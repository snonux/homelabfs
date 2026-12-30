package normalnode

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// afterAnswer leaves the disk of a node that answered step and ended.
func afterAnswer(t *testing.T, step uint16) *heldNode {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, step)); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatalf("the launch that answered installs: %v, %v", ok, err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	h.grants.say(nil)
	return h
}

// answers is the number of stored answers on the disk.
func (h *heldNode) answers() int {
	h.t.Helper()
	files, err := filepath.Glob(filepath.Join(h.cfg.ControlDir, participant.Directory, "*", "*", "*"))
	if err != nil {
		h.t.Fatal(err)
	}
	return len(files)
}

func (h *heldNode) answerFile(step string) string {
	h.t.Helper()
	files, err := filepath.Glob(filepath.Join(h.cfg.ControlDir, participant.Directory, "*", "*", step))
	if err != nil || len(files) != 1 {
		h.t.Fatal(files, err)
	}
	return files[0]
}

// without checks a node that runs without the key and installs nothing for want.
func (h *heldNode) without(want error) {
	h.t.Helper()
	tree := h.tree()
	reads := h.grants.count()
	n := h.start()
	defer func() { _ = n.Close() }()
	for range 2 {
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrStoppedGates) || !errors.Is(err, want) {
			h.t.Fatalf("without the key: installed %v, %v; want %v", ok, err, want)
		}
	}
	if err := n.repl.Install(h.auth); !errors.Is(err, ErrStoppedGates) { // the way of a transition
		h.t.Fatalf("without the key: an install past the authority file: %v", err)
	}
	if n.Replication().Installed() || permitted(n) || n.Replication().Ready() == nil {
		h.t.Fatal("without the key: the node has its rights")
	}
	if h.grants.count() != reads {
		h.t.Fatal("without the key: a held node asks etcd")
	}
	if got := h.tree(); got != tree {
		h.t.Fatalf("without the key: the answers were %s and are %s", tree, got)
	}
}

// tree is the names, sizes and bytes below the answer store.
func (h *heldNode) tree() (out string) {
	h.t.Helper()
	root := filepath.Join(h.cfg.ControlDir, participant.Directory)
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		out += name + "\n"
		if d.Type().IsRegular() {
			raw, err := os.ReadFile(name)
			out += string(raw)
			return err
		}
		return nil
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// C29. An answered D3 holds the node after a restart, before any promise, with the key and
// without it, and without the promise floor too. Another authority is not held.
func TestAnsweredGateHoldsARestartedNode(t *testing.T) {
	h := afterAnswer(t, participant.StepGate)
	n := h.start()
	h.held(n, HeldGates, FloorComplete)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	h.cfg.Replication.Takeover = nil
	h.without(participant.ErrGatesStopped)
	promises := h.cfg.Replication.Promises
	h.cfg.Replication.Promises = nil
	h.without(participant.ErrGatesStopped)

	h.cfg.Replication.Promises = promises
	h.change(func(a *record.NormalAuthority) { a.Closure = id(112) }) // a successor over the same volume, as far as this look goes
	raw, err := record.EncodeNormalAuthority(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := h.start(); !n.Replication().Installed() {
		_, err := n.InstallAuthority()
		t.Fatalf("another authority is held: %v", err)
	}
}

// Without the key and without answers a start is as before: it installs, and makes no store.
func TestNoStoreHoldsNobody(t *testing.T) {
	h := newHeldNode(t, nil)
	n := h.start()
	if !n.Replication().Installed() {
		t.Fatal("the control: not installed")
	}
	if h.tree() != "" {
		t.Fatal("a start without the key and without answers made a store")
	}
}

// An answer that cannot be read holds any authority, as it may have been a D3 for it.
func TestUnreadableAnswerHoldsARestartedNode(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, file string){
		"damaged": func(t *testing.T, file string) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)/2] ^= 1
			if err := os.WriteFile(file, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"empty": func(t *testing.T, file string) {
			if err := os.Truncate(file, 0); err != nil {
				t.Fatal(err)
			}
		},
		"of another attempt": func(t *testing.T, file string) {
			if err := os.Rename(filepath.Dir(file), filepath.Join(filepath.Dir(filepath.Dir(file)), id(93).String())); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := afterAnswer(t, participant.StepGate)
			spoil(t, h.answerFile("s00019.hfsntpa"))
			h.change(func(a *record.NormalAuthority) { a.Closure = id(112) }) // also one that the answer did not name
			raw, err := record.EncodeNormalAuthority(h.auth)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			n := h.start()
			h.held(n, HeldAnswer, FloorComplete)
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}
			h.cfg.Replication.Takeover = nil
			h.without(participant.ErrBlocked)
		})
	}
}

// Without the key a file that is read again is not taken from the look before.
func TestLookWithoutTheKeyReadsAgain(t *testing.T) {
	h := afterAnswer(t, participant.StepGate)
	h.cfg.Replication.Takeover = nil
	file := h.answerFile("s00019.hfsntpa")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(file, 0); err != nil {
		t.Fatal(err)
	}
	n := h.start()
	if _, err := n.InstallAuthority(); !errors.Is(err, participant.ErrBlocked) {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := n.InstallAuthority(); !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatalf("the file can be read again: %v", err)
	}
}

// Without the key the whole store may be one that this build does not know. After a look
// that failed the next one can pass.
func TestLookWithoutTheKeyAgain(t *testing.T) {
	h := newHeldNode(t, nil)
	later := filepath.Join(h.cfg.ControlDir, "participant-v2")
	if err := os.Mkdir(later, 0o700); err != nil {
		t.Fatal(err)
	}
	h.without(participant.ErrNewer)
	n := h.start()
	if ok, err := n.InstallAuthority(); ok || err == nil {
		t.Fatal(ok, err)
	}
	if err := os.Remove(later); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatalf("the next look: %v, %v", ok, err)
	}
}

// The daemon keeps its admin socket in the control directory. No special file there, with or
// without the key, makes an answer unreadable or keeps an authority out.
func TestLookBesideASocket(t *testing.T) {
	for _, takeover := range []*TakeoverOptions{nil, {Pause: time.Nanosecond}} {
		h := newHeldNode(t, takeover)
		if err := syscall.Mkfifo(filepath.Join(h.cfg.ControlDir, "replication-admin.sock"), 0o600); err != nil {
			t.Fatal(err)
		}
		n := h.start()
		if ok, err := n.InstallAuthority(); !ok || err != nil || !permitted(n) {
			t.Fatalf("key %v: installed %v, %v", takeover != nil, ok, err)
		}
	}
	h := afterAnswer(t, participant.StepGate)
	if err := syscall.Mkfifo(filepath.Join(h.cfg.ControlDir, "replication-admin.sock"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.Replication.Takeover = nil
	h.without(participant.ErrGatesStopped)
}

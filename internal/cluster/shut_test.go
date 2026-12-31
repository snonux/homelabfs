package cluster

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

var errCrash = errors.New("the test ends it here")

// stopped is the control directory of node 2 of cluster 1 that ran once.
func stopped(t *testing.T) (dir string, old []byte) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "control")
	old = []byte(`{"format_version":1,"node_id":"` + testID(2).String() + `"}` + "\n")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "node.json"), old, 0o600)); err != nil {
		t.Fatal(err)
	}
	l, err := Start(t.Context(), dir, testID(1), testID(2))
	if err == nil {
		err = l.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir, old
}

func shut(t *testing.T, dir string, transition fsapi.UUID, step func(string) error) error {
	t.Helper()
	s, err := HoldStopped(dir, testID(2))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	return s.Shut(t.Context(), transition, [32]byte{7}, step)
}

// A shut that ends behind each of its writes is finished by the next one. From the mark on nothing starts there, and a build that does not
// know the mark refuses from the first change of node.json on.
func TestAShutEndsAfterEachWriteAndGoesOn(t *testing.T) {
	marked := map[string]bool{vfs.PublishSpooled: false, vfs.PublishRenamed: true, vfs.PublishSynced: true, ShutMarkSynced: true, ShutEmptied: true, ShutWritten: true}
	for at, isMarked := range marked {
		t.Run(at, func(t *testing.T) {
			dir, old := stopped(t)
			if err := shut(t, dir, testID(9), func(step string) error {
				if step == at {
					return errCrash
				}
				return nil
			}); !errors.Is(err, errCrash) {
				t.Fatal(err)
			}
			if l, err := Start(t.Context(), dir, testID(1), testID(2)); isMarked != errors.Is(err, ErrShut) || !isMarked && err != nil {
				t.Fatalf("a start: %v", err)
			} else if l != nil {
				_ = l.Close()
			}
			s, err := HoldStopped(dir, testID(2))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(s.NodeJSON(), old) || s.Done() != (at == ShutWritten) {
				t.Errorf("%q, done: %t", s.NodeJSON(), s.Done())
			}
			_ = s.Close()
			for range 2 {
				if err := shut(t, dir, testID(9), nil); err != nil {
					t.Fatal(err)
				}
			}
			isShut(t, dir, testID(9), old)
		})
	}
}

func isShut(t *testing.T, dir string, transition fsapi.UUID, old []byte) {
	t.Helper()
	for name, err := range map[string]error{"a check": CheckNode(dir, testID(2)), "an offline command": second(HoldNode(dir, testID(2))), "a start": second(Start(t.Context(), dir, testID(1), testID(2)))} {
		if !errors.Is(err, ErrShut) || !strings.Contains(err.Error(), ShutMarkName) || !strings.Contains(err.Error(), transition.String()) {
			t.Errorf("%s: %v", name, err)
		}
	}
	m, _, err := ReadShutMark(dir)
	if err != nil || m.Transition != transition || !bytes.Equal(m.NodeJSON, old) {
		t.Errorf("%+v, %v", m, err)
	}
	f, err := openPrivate(filepath.Join(dir, "node.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := checkIdentity(f, testID(2)); err == nil || !strings.Contains(err.Error(), ShutMarkName) {
		t.Errorf("a build of before says: %v", err)
	}
}

func second[T any](_ T, err error) error { return err }

// A start that had opened node.json before the shut takes its lock behind it, and reads the new text (m5). So does one of an old build.
func TestAStartThatHadTheFileOpenSeesTheShut(t *testing.T) {
	dir, _ := stopped(t)
	early, err := openPrivate(filepath.Join(dir, "node.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = early.Close() }()
	if err := shut(t, dir, testID(9), nil); err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(early.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := checkLocked(early, dir, testID(2)); !errors.Is(err, ErrShut) {
		t.Errorf("this build: %v", err)
	}
	if err := checkIdentity(early, testID(2)); err == nil {
		t.Error("an old build starts")
	}
}

// Half of the new text, which a power cut can leave, is no identity, and the shut goes on. A whole other identity was put there by hand.
func TestAShutGoesOnFromAHalfWrittenNode(t *testing.T) {
	dir, old := stopped(t)
	node := filepath.Join(dir, "node.json")
	if err := shut(t, dir, testID(9), nil); err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(node)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range [][]byte{nil, whole[:1], whole[:len(whole)/2], whole[:len(whole)-3], old, bytes.Repeat([]byte{0}, 40)} {
		if err := os.WriteFile(node, text, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := shut(t, dir, testID(8), nil); err != nil { // the mark that is there stays
			t.Fatalf("%q: %v", text, err)
		}
		isShut(t, dir, testID(9), old)
	}
	other := bytes.Replace(old, []byte(testID(2).String()), []byte(testID(3).String()), 1)
	if err := os.WriteFile(node, other, 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := HoldStopped(dir, testID(2)); !errors.Is(err, ErrShut) || !strings.Contains(err.Error(), "made again") {
		t.Fatalf("%v, %v", s, err)
	}
}

// A mark that cannot be read shuts the directory as well.
func TestADamagedMarkRefuses(t *testing.T) {
	dir, _ := stopped(t)
	if err := os.WriteFile(filepath.Join(dir, ShutMarkName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{"a start": second(Start(t.Context(), dir, testID(1), testID(2))), "a shut": second(HoldStopped(dir, testID(2)))} {
		if !errors.Is(err, ErrShut) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// While a daemon runs, none of it can be had.
func TestNoShutBesideADaemon(t *testing.T) {
	dir, _ := stopped(t)
	l, err := Start(t.Context(), dir, testID(1), testID(2))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if s, err := HoldStopped(dir, testID(2)); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("%v, %v", s, err)
	}
}

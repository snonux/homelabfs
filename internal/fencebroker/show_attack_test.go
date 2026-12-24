package fencebroker_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of mb5-step8-show (REVIEW-mb5-authorizer.md, eighth part).

// Finding N1: the time is taken before the store is read, and a read beside a working broker takes a while. A
// record written meanwhile is newer than that time, so a clock that is right is called BEHIND, and a
// store with nothing open gets status 3. When this fails the gap is closed: turn it round.
func TestKnownGapAWorkingBrokerPutsTheClockBehind(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	b := s.open(-1)
	defer s.close()
	var out bytes.Buffer
	err := brokershow.Show(&out, func() (fencebroker.Reader, error) {
		s.Advance(50 * time.Millisecond)
		if err := completed(b.Submit(t.Context(), s.Request())); err != nil {
			return nil, err
		}
		return filestore.ReadUnprivileged(s.dir, s.copyDir)
	}, s.Now())
	if !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out.String(), "BEHIND") || !strings.Contains(out.String(), "open        nothing") {
		t.Errorf("%v: the gap is closed\n%s", err, &out)
	}
	if out, err := s.show(); err != nil {
		t.Errorf("a moment later: %v\n%s", err, out)
	}
}

// withProof is killed after the proof was stored and before the operation was COMPLETED.
func withProof(t *testing.T) *shown {
	t.Helper()
	for left := range 14 {
		s := newShown(t)
		_, err := s.open(left).Submit(t.Context(), s.Request())
		s.close()
		names, globErr := filepath.Glob(filepath.Join(s.dir, "attest", "*.bin"))
		if err != nil && globErr == nil && len(names) == 1 {
			return s
		}
	}
	t.Fatal("no kill leaves a stored proof")
	return nil
}

// Finding N2: the proof is in the store, and only the last step is missing. The command says that the proof is missing,
// that it needs an Authorizer and the inventory, and that a run would lose it. EndExpired
// completes it without either. When this fails the gap is closed: turn it round.
func TestKnownGapAStoredProofIsCalledMissing(t *testing.T) {
	t.Parallel()
	s := withProof(t)
	out, err := s.unchanged("stored proof")
	if !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out, "its proof is missing") || !strings.Contains(out, "its proof would be lost") {
		t.Errorf("%v: the gap is closed\n%s", err, out)
	}
	s.InventoryGone()
	b := s.open(-1)
	defer s.close()
	if err := b.EndExpired(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := completed(b.Submit(t.Context(), s.Request())); err != nil {
		t.Error(err)
	}
}

// otherAllowlist replaces the allowlist in store and copy.
func (s *shown) otherAllowlist(change func(*codec.Allowlist)) {
	s.t.Helper()
	list, err := codec.DecodeAllowlist(s.Allowlist())
	if err != nil {
		s.t.Fatal(err)
	}
	change(&list)
	raw, err := codec.EncodeAllowlist(list)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, dir := range []string{s.dir, s.copyDir} {
		name := filepath.Join(dir, fencebroker.AllowlistPath)
		if err := errors.Join(os.Remove(name), os.WriteFile(name, raw, 0o400)); err != nil {
			s.t.Fatal(err)
		}
	}
}

// Finding N3: the allowlist was replaced while an exit was open. No plan, Authorizer or inventory ends that exit any
// more, only the old allowlist, and the command names those three and not the reason. When this fails
// the gap is closed: turn it round.
func TestKnownGapAnotherAllowlistIsNotNamed(t *testing.T) {
	t.Parallel()
	s := withProof(t)
	s.otherAllowlist(func(a *codec.Allowlist) { a.HostKeySHA256 = jr.Hash{0xee} })
	out, err := s.unchanged("other allowlist")
	if !errors.Is(err, brokershow.StatusOpen) || strings.Contains(out, "allowlist") {
		t.Errorf("%v: the gap is closed\n%s", err, out)
	}
	b := s.open(-1)
	defer s.close()
	for range 3 {
		s.Advance(time.Hour)
		if err := b.EndExpired(t.Context()); !errors.Is(err, fencebroker.ErrTarget) {
			t.Errorf("%v", err)
		}
	}
}

// Finding N4: the records of a guest that is not enrolled any more are not checked, though its operation is listed. Its
// tombstone is gone, and the command promises an end that no run can bring. When this fails the gap is
// closed: turn it round.
func TestKnownGapAGuestThatIsNotEnrolledIsNotChecked(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	if _, err := s.open(5).Submit(t.Context(), s.Request()); err == nil {
		t.Fatal("not killed")
	}
	s.close()
	guard := fencebroker.TombstonePath(s.VM(0))
	if err := errors.Join(os.Remove(filepath.Join(s.dir, guard)), os.Remove(filepath.Join(s.copyDir, guard))); err != nil {
		t.Fatal(err)
	}
	if out, err := s.show(); !errors.Is(err, brokershow.StatusRecords) {
		t.Fatalf("enrolled: %v\n%s", err, out)
	}
	s.otherAllowlist(func(a *codec.Allowlist) {
		id := s.VM(0)
		id[len(id)-1] = 0x0f
		a.Targets[0].VM = id
	})
	s.Advance(fencebroker.TotalBudget)
	out, err := s.unchanged("not enrolled")
	if !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out, "(not enrolled)") || !strings.Contains(out, "ends it UNKNOWN at once") {
		t.Errorf("%v: the gap is closed\n%s", err, out)
	}
}

// A broker that is only working can be shown as status 5: it sits between the two writes of a tombstone, on a disk whose sync takes
// longer than the reader's tries. The text says that it counts only with the broker stopped, and so does the output.
func TestASlowCopyLooksLikeAnIncident(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	b := s.open(-1)
	defer s.close()
	if err := completed(b.Submit(t.Context(), s.Request())); err != nil {
		t.Fatal(err)
	}
	guard := filepath.Join(s.copyDir, fencebroker.TombstonePath(s.VM(0)))
	aside := filepath.Join(t.TempDir(), "guard")
	if err := os.Rename(guard, aside); err != nil {
		t.Fatal(err)
	}
	out, err := s.show()
	if !errors.Is(err, brokershow.StatusCopy) || !strings.Contains(out, "counts only with the broker stopped") {
		t.Errorf("%v\n%s", err, out)
	}
	if err := os.Rename(aside, guard); err != nil {
		t.Fatal(err)
	}
	if out, err := s.show(); err != nil {
		t.Errorf("the copy is there: %v\n%s", err, out)
	}
}

const showAs = "HFS_SHOW_AS_ANOTHER_USER"

// Another user learns nothing, gets no status that names damage, and nothing is created: not for a store of
// somebody else, a missing one or an empty directory.
func TestShowAsAnotherUser(t *testing.T) {
	if dirs := os.Getenv(showAs); dirs != "" {
		store, copied, _ := strings.Cut(dirs, ":")
		for _, read := range []func(string, string) (fencebroker.Reader, error){filestore.Read, filestore.ReadUnprivileged} {
			var out bytes.Buffer
			err := brokershow.Show(&out, func() (fencebroker.Reader, error) { return read(store, copied) }, time.Now())
			if err == nil || errors.As(err, new(brokershow.Status)) || out.Len() != 0 {
				t.Errorf("%v\n%s", err, &out)
			}
		}
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("the test starts itself through /proc")
	}
	s := newShown(t)
	if err := completed(s.open(-1).Submit(t.Context(), s.Request())); err != nil {
		t.Fatal(err)
	}
	defer s.close()
	empty := t.TempDir()
	missing := filepath.Join(empty, "none")
	for _, dirs := range [][2]string{{s.dir, s.copyDir}, {missing, s.copyDir}, {s.dir, missing}, {empty, empty}} {
		before := s.files() + tree(t, empty)
		run := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run", "^TestShowAsAnotherUser$")
		run.Dir = "/"
		run.Env = append(os.Environ(), showAs+"="+dirs[0]+":"+dirs[1])
		if os.Getuid() == 0 {
			run.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
		} else if dirs[0] == s.dir && dirs[1] == s.copyDir {
			continue // the caller's own store: only root can change the user
		}
		if out, err := run.CombinedOutput(); err != nil {
			t.Errorf("%v: %v\n%s", dirs, err, out)
		}
		if s.files()+tree(t, empty) != before {
			t.Errorf("%v: something changed", dirs)
		}
		if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%v: created: %v", dirs, err)
		}
	}
}

package fencebroker_test

import (
	"bytes"
	"crypto/sha256"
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

// Finding N1, closed: a read beside a working broker takes a while, and a record may be written meanwhile. The time is
// taken after the read, so a clock that is right is not called BEHIND.
func TestAWorkingBrokerDoesNotPutTheClockBehind(t *testing.T) {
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
	}, s.Now, nil)
	if err != nil || strings.Contains(out.String(), "BEHIND") || !strings.Contains(out.String(), "open        nothing") {
		t.Errorf("%v\n%s", err, &out)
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

// Finding N2, closed: the proof is in the store, and only the last step is missing. The command says so and names the plan
// that is needed. EndExpired completes it without an Authorizer and an inventory.
func TestAStoredProofNeedsOnlyItsPlan(t *testing.T) {
	t.Parallel()
	s := withProof(t)
	out, err := s.unchanged("stored proof")
	if !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out, "only the last step is missing") || !strings.Contains(out, "a run       would start") ||
		strings.Contains(out, "needs an Authorizer") || strings.Contains(out, "lost") {
		t.Errorf("%v\n%s", err, out)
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

// Finding N3, closed: the allowlist was replaced while an exit was open. No plan, Authorizer or inventory ends that exit any
// more, only the old allowlist, and the command says so.
func TestAnotherAllowlistIsNamed(t *testing.T) {
	t.Parallel()
	s := withProof(t)
	s.otherAllowlist(func(a *codec.Allowlist) { a.HostKeySHA256 = jr.Hash{0xee} })
	out, err := s.unchanged("other allowlist")
	if !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out, "ANOTHER allowlist") || !strings.Contains(out, "put the old allowlist back") ||
		!strings.Contains(out, "a run       would refuse to start") || strings.Contains(out, "with the plan of") {
		t.Errorf("%v\n%s", err, out)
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

// Finding N4, closed: a guest that is not enrolled any more has an open operation, and its tombstone is gone. Its records are
// checked too, and no end is promised.
func TestAGuestThatIsNotEnrolledIsChecked(t *testing.T) {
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
	if !errors.Is(err, brokershow.StatusRecords) || !strings.Contains(out, "(not enrolled) FAIL") || !strings.Contains(out, "no run can end it") ||
		strings.Contains(out, "ends it UNKNOWN at once") {
		t.Errorf("%v\n%s", err, out)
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
			err := brokershow.Show(&out, func() (fencebroker.Reader, error) { return read(store, copied) }, time.Now, nil)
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
	// A copy in a place that the other user can reach: under a umask of 077 nobody else may run the test program itself.
	top, err := os.MkdirTemp("/tmp", "hfs-show-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(top) })
	program := filepath.Join(top, "show")
	self, err := os.ReadFile("/proc/self/exe")
	if err := errors.Join(err, os.WriteFile(program, self, 0o700), os.Chmod(top, 0o755), os.Chmod(program, 0o755)); err != nil { //nolint:gosec // another user runs it
		t.Fatal(err)
	}
	for _, dirs := range [][2]string{{s.dir, s.copyDir}, {missing, s.copyDir}, {s.dir, missing}, {empty, empty}} {
		before := s.files() + tree(t, empty)
		run := exec.CommandContext(t.Context(), program, "-test.run", "^TestShowAsAnotherUser$")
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

// A stored proof that is not exactly the one a broker would sign does not count: a run would look again.
func TestOnlyTheOwnProofCounts(t *testing.T) {
	t.Parallel()
	s := withProof(t)
	names, err := filepath.Glob(filepath.Join(s.dir, "attest", "*.bin"))
	if err != nil || len(names) != 1 {
		t.Fatal(names, err)
	}
	raw, err := os.ReadFile(names[0])
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1 // in the signature
	sum := sha256.Sum256(raw)
	other := filepath.Join(s.dir, fencebroker.AttestationPath(sum))
	if err := errors.Join(os.Remove(names[0]), os.WriteFile(other, raw, 0o600)); err != nil {
		t.Fatal(err)
	}
	if out, err := s.show(); !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out, "its proof is missing") || !strings.Contains(out, "would refuse to start") {
		t.Errorf("%v\n%s", err, out)
	}
}

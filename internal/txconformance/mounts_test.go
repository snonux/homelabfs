//go:build unix

package txconformance_test

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// folderCommand stands for homelabfs transaction on an ordinary folder. fault is what it does wrong.
type folderCommand struct {
	root, fault string
	mu          sync.Mutex
	asked       map[uint64]string
	answers     map[uint64]admin.Transaction
	floor       uint64
}

func (f *folderCommand) ask(number uint64, words ...string) (admin.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := admin.Transaction{Number: number, State: admin.TransactionRetired, RetiredThrough: f.floor}
	if words[0] == admin.TransactRetire {
		f.floor = max(f.floor, number)
		got.RetiredThrough = f.floor
		return got, nil
	}
	if number <= f.floor {
		return got, nil
	}
	known, ok := f.answers[number]
	asks := words[0] == admin.TransactStatus || words[0] == admin.TransactCancel
	switch {
	case !ok && asks:
		return admin.Transaction{Number: number, State: admin.TransactionRefused, Reason: "never_asked"}, nil
	case ok && !asks && f.asked[number] != strings.Join(words, " "):
		return admin.Transaction{Number: number, State: admin.TransactionRefused, Reason: "number_taken", Claimed: true}, nil
	case ok && (asks || f.fault != "again"):
		return known, nil
	}
	got = f.does(words)
	got.Number, got.Claimed = number, true
	f.asked[number], f.answers[number] = strings.Join(words, " "), got
	return got, nil
}

// does is the change with the answers that the service gives.
func (f *folderCommand) does(words []string) admin.Transaction {
	no := func(reason string) admin.Transaction {
		return admin.Transaction{State: admin.TransactionRefused, Reason: reason}
	}
	from, to := filepath.Join(f.root, words[len(words)-2]), filepath.Join(f.root, words[len(words)-1])
	if at, err := os.Lstat(filepath.Dir(from)); err == nil && at.Mode()&os.ModeSymlink != 0 {
		return no("invalid")
	}
	src, err := os.Lstat(from)
	if _, parent := os.Lstat(filepath.Dir(to)); err != nil || parent != nil {
		return no("not_found")
	}
	if words[0] == admin.TransactLink && !src.Mode().IsRegular() {
		return no("unsupported")
	}
	if strings.HasPrefix(to, from+"/") {
		return no("cycle_or_root")
	}
	if dst, err := os.Lstat(to); err == nil {
		below, _ := os.ReadDir(to)
		switch {
		case len(below) > 0 && src.IsDir() && f.fault != "reason":
			return no("not_empty")
		case !slices.Contains(words, "--replace") || dst.IsDir() != src.IsDir() || len(below) > 0:
			return no("exists")
		}
	}
	switch {
	case words[0] == admin.TransactLink, f.fault == "half" && src.Mode().IsRegular():
		_ = os.Link(from, to)
	default:
		_ = syscall.Rename(from, to) // os.Rename puts no folder in the place of an empty one
	}
	var id fsapi.UUID
	binary.BigEndian.PutUint64(id[:], src.Sys().(*syscall.Stat_t).Ino)
	return admin.Transaction{State: admin.TransactionCommitted, Object: id.String()}
}

func folderSuite(t *testing.T, fault string) map[string]txconformance.Result {
	t.Helper()
	root := t.TempDir()
	ask := &folderCommand{root: root, fault: fault, asked: map[uint64]string{}, answers: map[uint64]admin.Transaction{}}
	// Through both ends of the lines, as with the mounts of another machine.
	toHere, answers := io.Pipe()
	ops, toThere := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- txconformance.ServeMounts(&txconformance.Folders{Roots: [2]string{root, root}}, ops, answers)
	}()
	suite := &txconformance.MountSuite{Mounts: txconformance.NewRemoteMounts(toThere, toHere), Ask: ask.ask, Budget: 5 * time.Second,
		Asker: fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}} //nolint:gosec // ids are not negative
	byName := map[string]txconformance.Result{}
	for _, r := range txconformance.Run(suite.Factory, txconformance.Cases()) {
		byName[r.Case] = r
	}
	_ = toThere.Close()
	if err := <-done; err != nil {
		t.Error(err)
	}
	return byName
}

// The suite over two paths to one folder of this machine, with a command that is right, and with some that are not.
func TestMountSuiteOverAFolder(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the fixture has a file of another user")
	}
	passed := 0
	for name, r := range folderSuite(t, "") {
		if name == "hardlink/open-unlink" {
			continue // only an NFS client keeps a name for an open file, by which the suite sees that it lives
		}
		if r.Status == txconformance.Fail || r.Status == txconformance.Skip && !strings.Contains(r.Detail, "skip: ") {
			t.Errorf("%s: %s %s", name, r.Status, r.Detail)
		} else if r.Status == txconformance.Pass {
			passed++
		}
	}
	if passed != 17 {
		t.Errorf("%d cases pass, want 17", passed)
	}
	for fault, names := range map[string][]string{"half": {"rename/file", "duplicates/same-id-retry"}, "again": {"duplicates/same-id-retry", "duplicates/retry-after-back"}, "reason": {"negatives/rejections"}} {
		results := folderSuite(t, fault)
		for _, name := range names {
			if r := results[name]; r.Status != txconformance.Fail {
				t.Errorf("a command with the fault %q: %s is %s %s", fault, name, r.Status, r.Detail)
			}
		}
	}
}

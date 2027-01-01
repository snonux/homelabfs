//go:build unix

package txconformance_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// wrongCommand is folderCommand with something wrong around it.
type wrongCommand struct {
	*folderCommand
	root string
	with func(w *wrongCommand, number uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error)
	last time.Time // of the last change
	undo func()
	done map[uint64]bool
}

func (w *wrongCommand) asks(number uint64, words ...string) (admin.Transaction, error) {
	return w.with(w, number, words, func() (admin.Transaction, error) { return w.ask(number, words...) })
}

func ends(w *wrongCommand, words []string) (from, to string) {
	return filepath.Join(w.root, words[len(words)-2]), filepath.Join(w.root, words[len(words)-1])
}

func moves(words []string) bool {
	return words[0] == admin.TransactRename || words[0] == admin.TransactLink
}

// staleMounts shows at one mount, for a while behind a change, what it showed before.
type staleMounts struct {
	txconformance.Mounts
	w     *wrongCommand
	mount int
	late  time.Duration
	old   map[string]txconformance.FileAnswer
	shown int
}

func (s *staleMounts) Do(op txconformance.FileOp) (txconformance.FileAnswer, error) {
	if op.Do != txconformance.OpWalk || op.Mount != s.mount {
		return s.Mounts.Do(op)
	}
	if old, ok := s.old[op.Path]; ok && time.Since(s.w.last) < s.late {
		s.shown++
		return old, nil
	}
	a, err := s.Mounts.Do(op)
	if err == nil {
		s.old[op.Path] = a
	}
	return a, err
}

// lateMount shows at mount 2 what was there before the change until mount 1 was looked at.
type lateMount struct {
	txconformance.Mounts
	w    *wrongCommand
	seen time.Time
	old  map[string]txconformance.FileAnswer
}

func (s *lateMount) Do(op txconformance.FileOp) (txconformance.FileAnswer, error) {
	if op.Do != txconformance.OpWalk {
		return s.Mounts.Do(op)
	}
	if op.Mount == 0 {
		s.seen = time.Now()
		return s.Mounts.Do(op)
	}
	if old, ok := s.old[op.Path]; ok && s.seen.Before(s.w.last) {
		return old, nil
	}
	a, err := s.Mounts.Do(op)
	if err == nil {
		s.old[op.Path] = a
	}
	return a, err
}

func wrongSuite(t *testing.T, cases []txconformance.Case, with func(*wrongCommand, uint64, []string, func() (admin.Transaction, error)) (admin.Transaction, error), over func(*wrongCommand, txconformance.Mounts) txconformance.Mounts) (failed []string, all map[string]txconformance.Result) {
	t.Helper()
	root := t.TempDir()
	w := &wrongCommand{folderCommand: &folderCommand{root: root, asked: map[uint64]string{}, answers: map[uint64]admin.Transaction{}}, root: root, with: with, done: map[uint64]bool{}}
	var mounts txconformance.Mounts = &txconformance.Folders{Roots: [2]string{root, root}}
	if over != nil {
		mounts = over(w, mounts)
	}
	suite := &txconformance.MountSuite{Mounts: mounts, Ask: w.asks, Budget: 2 * time.Second, Asker: fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}}
	all = map[string]txconformance.Result{}
	for _, r := range txconformance.Run(suite.Factory, cases) {
		all[r.Case] = r
		if r.Status == txconformance.Fail && r.Case != "hardlink/open-unlink" {
			failed = append(failed, r.Case)
		}
	}
	return failed, all
}

type wrongWith = func(w *wrongCommand, n uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error)

// Each of these commands is wrong. The suite has to notice. What it does not: times, and a mount at the node of the command that is late only until
// somebody has looked at the other one.
func TestReviewC1TheSuiteNoticesAWrongCommand(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root only")
	}
	right := func(_ *wrongCommand, _ uint64, _ []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
		return ask()
	}
	// behind does something after a change that was committed just now.
	behind := func(do func(w *wrongCommand, words []string)) wrongWith {
		return func(w *wrongCommand, n uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			got, err := ask()
			if moves(words) && got.State == admin.TransactionCommitted && !w.done[n] {
				w.done[n] = true
				do(w, words)
			}
			return got, err
		}
	}
	saves := func(where string) wrongWith {
		return func(w *wrongCommand, n uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			if !slices.Contains(words, "--replace") || w.done[n] {
				return ask()
			}
			w.done[n] = true
			from, to := ends(w, words)
			a, _ := os.Lstat(from)
			if b, err := os.Lstat(to); err != nil || b.IsDir() || a == nil || os.SameFile(a, b) {
				return ask()
			}
			_ = os.Link(to, filepath.Join(w.root, where))
			got, err := ask()
			if got.State != admin.TransactionCommitted {
				_ = os.Remove(filepath.Join(w.root, where))
			}
			return got, err
		}
	}
	resets := func(w *wrongCommand, words []string) {
		_, to := ends(w, words)
		at, err := os.Lstat(to)
		switch {
		case err != nil || at.Mode()&os.ModeSymlink != 0 || words[0] == admin.TransactLink:
		case at.IsDir():
			_ = os.Chmod(to, 0o755)
		default:
			_ = os.Chmod(to, 0o644)
		}
	}
	answers := func(change func(*admin.Transaction)) wrongWith {
		return func(_ *wrongCommand, _ uint64, _ []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			got, err := ask()
			change(&got)
			return got, err
		}
	}
	stale := func(mount int, late time.Duration) func(*wrongCommand, txconformance.Mounts) txconformance.Mounts {
		return func(w *wrongCommand, m txconformance.Mounts) txconformance.Mounts {
			return &staleMounts{Mounts: m, w: w, mount: mount, late: late, old: map[string]txconformance.FileAnswer{}}
		}
	}
	marks := behind(func(w *wrongCommand, _ []string) { w.last = time.Now() })
	for _, c := range []struct {
		name string
		with wrongWith
		over func(*wrongCommand, txconformance.Mounts) txconformance.Mounts
	}{
		{"committed, and says refused", answers(func(a *admin.Transaction) {
			if a.State == admin.TransactionCommitted {
				a.State, a.Reason, a.Object = admin.TransactionRefused, "exists", ""
			}
		}), nil},
		{"does nothing, and says committed", func(w *wrongCommand, n uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			if moves(words) && !slices.Contains(words, "--replace") {
				from, _ := ends(w, words)
				if at, err := os.Lstat(from); err == nil {
					return admin.Transaction{Number: n, State: admin.TransactionCommitted, Claimed: true, Object: objectOf(at)}, nil
				}
			}
			return ask()
		}, nil},
		{"a link is a copy", behind(func(w *wrongCommand, words []string) {
			if from, to := ends(w, words); words[0] == admin.TransactLink {
				data, _ := os.ReadFile(from)
				_ = os.Remove(to)
				_ = os.WriteFile(to, data, 0o644)
			}
		}), nil},
		{"the number is taken, and it does it", func(w *wrongCommand, _ uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			got, err := ask()
			if got.Reason == "number_taken" {
				_, to := ends(w, words)
				_ = os.WriteFile(to, nil, 0o644)
			}
			return got, err
		}, nil},
		{"a cancel undoes", func(w *wrongCommand, _ uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			got, err := ask()
			if moves(words) && got.State == admin.TransactionCommitted {
				from, to := ends(w, words)
				w.undo = func() { _ = syscall.Rename(to, from) }
			} else if words[0] == admin.TransactCancel && w.undo != nil {
				w.undo()
			}
			return got, err
		}, nil},
		{"the owner of a moved file is another", behind(func(w *wrongCommand, words []string) {
			_, to := ends(w, words)
			_ = os.Lchown(to, 7, 7)
		}), nil},
		{"mount 2 is late by a second", marks, stale(1, time.Second)},
		{"mount 1 is late by 1 ms", marks, stale(0, time.Millisecond)},
		{"mount 2 is late until somebody has looked at mount 1", marks, func(w *wrongCommand, m txconformance.Mounts) txconformance.Mounts {
			return &lateMount{Mounts: m, w: w, old: map[string]txconformance.FileAnswer{}}
		}},
		{"the replaced file stays as suite/old", saves("suite/old"), nil},
		{"the replaced file stays as /old", saves("old"), nil},
		{"a moved file has mode 644, a folder 755", behind(resets), nil},
		{"a moved file takes mode and owner of the replaced one", wrongTakes, nil},
		{"a moved thing belongs to the asker", behind(func(w *wrongCommand, words []string) {
			_, to := ends(w, words)
			_ = os.Lchown(to, os.Geteuid(), os.Getegid())
		}), nil},
		{"runs again if it can", func(w *wrongCommand, n uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			got, err := ask()
			if moves(words) && got.State == admin.TransactionCommitted {
				from, to := ends(w, words)
				if _, gone := os.Lstat(from); w.done[n] && gone == nil && words[0] == admin.TransactRename {
					_ = syscall.Rename(from, to)
				}
				w.done[n] = true
			}
			return got, err
		}, nil},
		{"to give up a number undoes a link or a replace", func(w *wrongCommand, n uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
			got, err := ask()
			if got.State == admin.TransactionCommitted && (words[0] == admin.TransactLink || slices.Contains(words, "--replace")) {
				_, to := ends(w, words)
				w.undo = func() { _ = os.RemoveAll(to) }
			} else if words[0] == admin.TransactRetire && w.undo != nil {
				w.undo()
				w.undo = nil
			}
			return got, err
		}, nil},
		{"answers for another number", answers(func(a *admin.Transaction) { a.Number += 7 }), nil},
		{"says that no number is given up", answers(func(a *admin.Transaction) { a.RetiredThrough = 0 }), nil},
	} {
		failed, _ := wrongSuite(t, txconformance.Cases(), c.with, c.over)
		t.Logf("%-60s %v", c.name, failed)
		if len(failed) == 0 {
			t.Errorf("nothing notices: %s", c.name)
		}
	}
	if failed, all := wrongSuite(t, txconformance.Cases(), right, nil); len(failed) > 0 {
		t.Errorf("the right one: %v %v", failed, slices.Collect(maps.Values(all)))
	}
}

func objectOf(at os.FileInfo) string {
	var id fsapi.UUID
	n := at.Sys().(*syscall.Stat_t).Ino
	for i := range 8 {
		id[7-i] = byte(n >> (8 * i))
	}
	return id.String()
}

// wrongTakes gives the file that moved the mode and the owner of the one that it replaced.
func wrongTakes(w *wrongCommand, _ uint64, words []string, ask func() (admin.Transaction, error)) (admin.Transaction, error) {
	var old os.FileInfo
	if slices.Contains(words, "--replace") {
		_, to := ends(w, words)
		old, _ = os.Lstat(to)
	}
	got, err := ask()
	if old != nil && got.State == admin.TransactionCommitted {
		_, to := ends(w, words)
		st := old.Sys().(*syscall.Stat_t)
		_ = os.Lchown(to, int(st.Uid), int(st.Gid))
		_ = os.Chmod(to, old.Mode().Perm())
	}
	return got, err
}

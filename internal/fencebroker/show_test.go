package fencebroker_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// shown is a store and copy on disk that a broker works on and brokershow looks at.
type shown struct {
	*fencebroker.StoreRig
	t            *testing.T
	dir, copyDir string
	held         *filestore.Copied
}

func newShown(t *testing.T) *shown {
	t.Helper()
	r := fencebroker.NewStoreRig(t)
	return &shown{StoreRig: r, t: t, dir: newFileStore(t, r.Allowlist()), copyDir: newFileStore(t, r.Allowlist())}
}

// open starts a broker whose put number left is killed; <0 is none.
func (s *shown) open(left int) *fencebroker.Broker {
	s.t.Helper()
	s.close()
	held, err := filestore.OpenCopiedUnprivileged(s.dir, s.copyDir)
	if err != nil {
		s.t.Fatal(err)
	}
	s.held = held
	if left < 0 {
		return s.Start(held)
	}
	return s.Start(&killer{Store: held, left: left})
}

func (s *shown) close() {
	if s.held != nil {
		if err := s.held.Close(); err != nil {
			s.t.Fatal(err)
		}
	}
	s.held = nil
}

func (s *shown) show() (string, error) {
	var out bytes.Buffer
	err := brokershow.Show(&out, func() (fencebroker.Reader, error) { return filestore.ReadUnprivileged(s.dir, s.copyDir) }, s.Now, nil)
	return out.String(), err
}

// files is every file and directory of store and copy: content, mode, inode and all times but that of
// the last access.
func (s *shown) files() string {
	s.t.Helper()
	var out strings.Builder
	for _, dir := range []string{s.dir, s.copyDir} {
		if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			i, err := d.Info()
			if err != nil {
				return err
			}
			var st syscall.Stat_t
			if err := syscall.Lstat(p, &st); err != nil {
				return err
			}
			var raw []byte
			if i.Mode().IsRegular() {
				if raw, err = os.ReadFile(p); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintf(&out, "%s %v %d %d %d %d %v %x\n", p, i.Mode(), i.Size(), st.Ino, st.Nlink, i.ModTime().UnixNano(), changeTime(&st), raw)
			return err
		}); err != nil {
			s.t.Fatal(err)
		}
	}
	return out.String()
}

// changeTime is the time of the last change of the inode, which has another name on FreeBSD.
func changeTime(st *syscall.Stat_t) any {
	v := reflect.ValueOf(st).Elem()
	for _, name := range []string{"Ctim", "Ctimespec"} {
		if f := v.FieldByName(name); f.IsValid() {
			return f.Interface()
		}
	}
	panic("no change time")
}

// unchanged shows, and fails if a byte or time changed.
func (s *shown) unchanged(what string) (string, error) {
	s.t.Helper()
	before := s.files()
	out, err := s.show()
	if s.files() != before {
		s.t.Errorf("%s: the store changed", what)
	}
	return out, err
}

func wantLines(t *testing.T, what, out string, lines ...string) {
	t.Helper()
	for _, l := range append(lines, "inventory   not looked at", "Authorizer  not looked at") {
		if !strings.Contains(out, l) {
			t.Errorf("%s: no %q in\n%s", what, l, out)
		}
	}
}

// Nothing open and nothing wrong is status 0, before and after a stop, with and without a broker
// that holds the store.
func TestShowOfAStoreWithNothingOpen(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	out, err := s.unchanged("empty")
	if err != nil {
		t.Errorf("empty: %v", err)
	}
	wantLines(t, "empty", out, "open        nothing", "hfs-test0 ok", "hfs-test1 ok", "hfs-test2 ok")
	b := s.open(-1)
	if err := completed(b.Submit(t.Context(), s.Request())); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"beside a broker", "without one"} {
		out, err := s.unchanged(what)
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
		wantLines(t, what, out, "open        nothing", "the newest record is of")
		s.close()
	}
	s.Advance(-time.Hour)
	if out, err = s.unchanged("clock behind"); !errors.Is(err, brokershow.StatusOpen) {
		t.Errorf("clock behind: %v", err)
	}
	wantLines(t, "clock behind", out, "BEHIND the newest record", "open        nothing")
}

// A broker is killed at each write of a stop. At each time what is shown is what EndExpired of the next broker
// then does, and showing changes nothing, also while the killed one still holds the store.
func TestShowSaysWhatARunDoes(t *testing.T) {
	t.Parallel()
	met := map[string]int{}
	for left := range 14 {
		for _, later := range []time.Duration{0, fencebroker.TotalBudget - time.Second, fencebroker.TotalBudget, -time.Hour} {
			s := newShown(t)
			b := s.open(left)
			_, err := b.Submit(t.Context(), s.Request())
			if err == nil {
				continue // no write left to kill
			}
			s.Advance(later)
			name := fmt.Sprintf("kill %d, %v later", left, later)
			held, err := s.unchanged(name)
			s.close()
			if err != nil && !errors.Is(err, brokershow.StatusOpen) {
				t.Fatalf("%s: %v", name, err)
			}
			out, err := s.unchanged(name)
			if out != held {
				t.Errorf("%s: beside the broker\n%swithout it\n%s", name, held, out)
			}
			none := strings.Contains(out, "open        nothing")
			if want := later < 0 && strings.Contains(out, "BEHIND") || !none; want != errors.Is(err, brokershow.StatusOpen) || !want && err != nil {
				t.Errorf("%s: %v\n%s", name, err, out)
			}
			if none {
				met["nothing"]++
				continue
			}
			refuses := strings.Contains(out, "a run       would refuse to start")
			if strings.Contains(out, "only the last step is missing") { // the plan is enough
				s.InventoryGone()
			}
			if want := later < 0 && strings.Contains(out, "BEHIND") || strings.Contains(out, "its proof is missing"); refuses != want {
				t.Errorf("%s: a run refuses to start: %v\n%s", name, refuses, out)
			}
			b = s.open(-1)
			if err := b.EndExpired(t.Context()); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			after, _ := s.show()
			ended := strings.Contains(after, "open        nothing")
			s.close()
			said := ""
			for _, c := range []string{"ends it UNKNOWN at once", "its proof is missing", "only the last step is missing", "waits for the rest of its time", "stores its start"} {
				if strings.Contains(out, c) {
					said += c
				}
			}
			met[said]++
			if want := said == "ends it UNKNOWN at once" || said == "its proof is missing" || said == "only the last step is missing"; want != ended {
				t.Errorf("%s: said %q, ended %v\n%s", name, said, ended, out)
			}
		}
	}
	for _, c := range []string{"ends it UNKNOWN at once", "its proof is missing", "only the last step is missing", "waits for the rest of its time", "stores its start"} {
		if met[c] == 0 {
			t.Errorf("never met: %q in %v", c, met)
		}
	}
}

// Damage: each kind has its status, names what is wrong, points to store-check, and changes nothing.
func TestShowOfADamagedStore(t *testing.T) {
	t.Parallel()
	guard := fencebroker.TombstonePath(fencebroker.NewStoreRig(t).VM(0))
	for name, c := range map[string]struct {
		change func(s *shown) error
		want   brokershow.Status
		say    string
	}{
		// What a kill between the two writes of the first tombstone leaves.
		"no tombstone in the copy":  {func(s *shown) error { return os.Remove(filepath.Join(s.copyDir, guard)) }, brokershow.StatusCopy, "INCIDENT"},
		"no tombstone in the store": {func(s *shown) error { return os.Remove(filepath.Join(s.dir, guard)) }, brokershow.StatusCopy, "INCIDENT"},
		"other bytes in the copy": {func(s *shown) error {
			return errors.Join(os.Chmod(filepath.Join(s.copyDir, guard), 0o600), os.WriteFile(filepath.Join(s.copyDir, guard), []byte("x"), 0o600))
		}, brokershow.StatusCopy, "INCIDENT"},
		"no tombstone at all": {func(s *shown) error {
			return errors.Join(os.Remove(filepath.Join(s.dir, guard)), os.Remove(filepath.Join(s.copyDir, guard)))
		}, brokershow.StatusRecords, "hfs-test0 FAIL"},
		"an audit gap": {func(s *shown) error {
			names, err := filepath.Glob(filepath.Join(s.dir, "audit", "*2.bin"))
			if err != nil || len(names) != 1 {
				return fmt.Errorf("%v %v", names, err)
			}
			return os.Remove(names[0])
		}, brokershow.StatusRecords, "records     FAIL"},
	} {
		s := newShown(t)
		if _, err := s.open(9).Submit(t.Context(), s.Request()); err == nil {
			t.Fatal("not killed")
		}
		s.close()
		if err := c.change(s); err != nil {
			t.Fatal(err)
		}
		out, err := s.unchanged(name)
		if !errors.Is(err, c.want) || !strings.Contains(out, c.say) || !strings.Contains(out, "store-check") || c.want == brokershow.StatusCopy && strings.Contains(out, "\nopen") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if name == "no tombstone at all" && !strings.Contains(out, "no run can end it") {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	s := newShown(t)
	s.dir += "-missing"
	if out, err := s.show(); err == nil || errors.As(err, new(brokershow.Status)) || out != "" {
		t.Errorf("no store: %q %v", out, err)
	}
}

// Showing all the time beside brokers that start, stop guests, grant and end: no start is kept out, no call
// fails, and at the end each byte is what it is without anybody looking.
func TestShowDisturbsNoBroker(t *testing.T) {
	t.Parallel()
	history := func(watched bool) (*shown, int) {
		s := newShown(t)
		stop, done := make(chan struct{}), sync.WaitGroup{}
		looks := 0
		if watched {
			done.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						// A broker that is only working is never shown as damage.
						if err := brokershow.Show(new(bytes.Buffer), func() (fencebroker.Reader, error) { return filestore.ReadUnprivileged(s.dir, s.copyDir) }, s.Now, nil); err != nil &&
							!errors.Is(err, brokershow.StatusOpen) && !errors.Is(err, filestore.ErrBusy) {
							t.Errorf("beside a working broker: %v", err)
						}
						looks++
					}
				}
			})
		}
		launch := s.Old(0)
		for n := range byte(6) {
			s.Host(false, 0)
			b := s.open(-1)
			if err := errors.Join(b.EndExpired(t.Context()), completed(b.Submit(t.Context(), s.RequestOn(0, launch, n+1)))); err != nil {
				t.Error(err)
			}
			launch = s.Fresh(n)
			if err := s.Authorize(launch); err != nil {
				t.Error(err)
			}
		}
		close(stop)
		done.Wait()
		s.close()
		return s, looks
	}
	alone, _ := history(false)
	watched, looks := history(true)
	if looks == 0 {
		t.Fatal("nobody looked")
	}
	for _, dirs := range [][2]string{{alone.dir, watched.dir}, {alone.copyDir, watched.copyDir}} {
		a, b := tree(t, dirs[0]), tree(t, dirs[1])
		if a != b {
			t.Errorf("the stores differ:\n%s\n%s", a, b)
		}
	}
}

// tree is every file below dir with its content.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		_, _ = fmt.Fprintf(&out, "%s %x\n", strings.TrimPrefix(p, dir), raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

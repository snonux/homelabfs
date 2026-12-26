//go:build linux

package daemoncli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 6m5, point 4: the power goes after each system call of the real daemon, in a start, in its commands, in its
// clean stop, and in the next start with the removal of what the one before left.

const tracedEnv = "HFS_REVIEW_TRACED"

// oftenEnv lets the index commit after each few keys and not after 16,384: so a small volume has commits in the middle
// of its replay and between its commands, as a large one has.
const oftenEnv = "HFS_REVIEW_OFTEN"

// everyCallEnv cuts after each call and not after each fifth: 6 minutes and not one.
const everyCallEnv = "HFS_REVIEW_EVERY_CALL"

func oftenCommitted(v volumeIdentity) (fsservice.Config, error) {
	c, err := nfsDefault(v)
	if os.Getenv(oftenEnv) != "" {
		c.Storage.IntervalBytes = 6 << 10
	}
	return c, err
}

// TestReviewTracedChild is the daemon under strace: twice a start, two files and a clean stop.
func TestReviewTracedChild(t *testing.T) {
	raw := os.Getenv(tracedEnv)
	if raw == "" {
		t.Skip("child: run only by TestReviewPowerCut*")
	}
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	for from := 2; from < 6; from += 2 {
		l := openVolumeWith(t, c, oftenCommitted)
		if l.old != nil {
			l.old.work.Wait()
		}
		for i := from; i < from+2; i++ {
			putTailFiles(t, l, i, i+1)
			fmt.Printf("ack %d\n", i+1)
		}
		closeTrimVolume(t, l)
	}
}

type powerRun struct {
	c      Config
	model  *diskModel
	trace  string
	older  string   // the journal of the volume when it had one file
	before string   // the journal at the beginning of the trace, with two
	old    []string // the workspaces at the beginning of the trace
	first  string   // the workspace of that time: older has all that it knows
	seen   map[[32]byte]bool
	states int
}

// tracedRun makes a volume with two files and records the daemon on it. later changes the
// configuration for the recorded starts and all after them.
func tracedRun(t *testing.T, often bool, later func(*Config)) *powerRun {
	t.Helper()
	if _, err := exec.LookPath("strace"); err != nil {
		t.Skip("no strace: this test shows nothing here")
	}
	p := &powerRun{c: removingVolume(t), trace: filepath.Join(t.TempDir(), "trace"), older: filepath.Join(t.TempDir(), "source"), seen: map[[32]byte]bool{}}
	l := swept(t, p.c)
	p.first = currentOf(l)
	putTailFiles(t, l, 0, 1)
	closeTrimVolume(t, l)
	copyOf(t, sourcePath(p.c), p.older)
	l = swept(t, p.c)
	putTailFiles(t, l, 1, 2)
	closeTrimVolume(t, l)
	p.before, p.old = filepath.Join(t.TempDir(), "source"), workspacesOf(t, p.c)
	copyOf(t, sourcePath(p.c), p.before)
	later(&p.c)
	p.model = modelOf(t, p.c.VolumeDir)
	raw, err := json.Marshal(p.c)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("strace", "-f", "-y", "-xx", "-s", "4000000", "-o", p.trace, "-e",
		"trace=openat,write,pwrite64,writev,pwritev,pwritev2,ftruncate,fallocate,copy_file_range,sendfile,fsync,fdatasync,msync,rename,renameat,renameat2,mkdirat,linkat,unlinkat",
		os.Args[0], "-test.run=^TestReviewTracedChild$", "-test.v")
	cmd.Env = append(os.Environ(), tracedEnv+"="+string(raw))
	if often {
		cmd.Env = append(cmd.Env, oftenEnv+"=1")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("strace does not run here: %v: %s", err, out)
	}
	return p
}

// cuts calls at for each different disk that a cut after each call can leave, with the number of files that were acknowledged.
func (p *powerRun) cuts(t *testing.T, at func(c Config, what string, acked int)) {
	t.Helper()
	acked, n, step := 2, 0, 5
	if os.Getenv(everyCallEnv) != "" {
		step = 1
	}
	r := rand.New(rand.NewPCG(6, 5))
	ways := []cutLoss{{lost, lost}, {kept, kept}, {kept, lost}, {lost, kept}, {mixed, mixed}, {mixed, mixed}}
	p.model.replayTrace(t, p.trace, func(c call) {
		if n++; n%step != 0 {
			return
		}
		for _, how := range ways {
			dir := t.TempDir()
			cut := p.c
			cut.VolumeDir, cut.ControlDir = filepath.Join(dir, "volume"), filepath.Join(dir, "control")
			p.model.write(t, cut.VolumeDir, how, r)
			if sum := sumOf(t, cut.VolumeDir, acked); !p.seen[sum] {
				p.seen[sum] = true
				p.states++
				copyOf(t, p.c.ControlDir, cut.ControlDir)
				at(cut, fmt.Sprintf("cut %d after %s, names %d, bytes %d", n, c.name, how.names, how.bytes), acked)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}
	}, func(said string) {
		if i := strings.Index(said, "ack "); i >= 0 {
			if _, err := fmt.Sscanf(said[i:], "ack %d", &acked); err != nil {
				t.Fatal(err)
			}
		}
	})
	p.model.requireEqual(t)
	t.Logf("%d calls, %d different disks, %d files acknowledged", n, p.states, acked)
	if n < 100 || acked != 6 {
		t.Fatal("the trace is not what this test is for")
	}
}

func sumOf(t *testing.T, dir string, acked int) (sum [32]byte) {
	t.Helper()
	h := sha256.New()
	_, _ = fmt.Fprintln(h, acked)
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(h, p[len(dir):])
		if e.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		_, _ = fmt.Fprintln(h, len(raw))
		_, _ = h.Write(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return [32]byte(h.Sum(nil))
}

// next is a start and a clean stop on that disk.
func nextStart(t *testing.T, c Config, what string, acked int) {
	t.Helper()
	l, err := openLocalWith(t.Context(), c, nfsDefault)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if l.old != nil {
		l.old.work.Wait()
	}
	checkTailFiles(t, l, acked)
	if err := l.close(); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// Each cut leaves a disk from which the volume starts with every acknowledged byte, also a second time.
func TestReviewPowerCutAtEachCallServesAll(t *testing.T) {
	for name, later := range map[string]func(*Config){
		"key":               func(*Config) {},
		"no key":            func(c *Config) { c.RemoveOldWorkspaces = false },
		"trim is set later": func(c *Config) { c.RemoveOldWorkspaces, c.Trim = false, true },
	} {
		t.Run(name, func(t *testing.T) {
			tracedRun(t, name == "key", later).cuts(t, func(c Config, what string, acked int) {
				nextStart(t, c, what, acked)
				nextStart(t, c, what, acked)
			})
		})
	}
}

// Each cut, and then the journal has lost its end as well: all but the first file, or only what the daemon acknowledged under
// the trace. A workspace that knows more, and of which the disk says that it served (LAST, WORKSPACE, STOPPED), stays
// through two starts and two clean stops, if its removal had not begun.
func TestReviewPowerCutAtEachCallKeepsTheEvidence(t *testing.T) {
	for _, often := range []bool{false, true} {
		for _, files := range []int{1, 2} {
			t.Run(fmt.Sprintf("often %v, the journal has %d files", often, files), func(t *testing.T) {
				p := tracedRun(t, often, func(*Config) {})
				short := map[int]string{1: p.older, 2: p.before}[files]
				stayed, first := 0, ""
				p.cuts(t, func(c Config, what string, acked int) {
					must := p.served(t, c, func(id string) bool {
						if !slices.Contains(p.old, id) && first == "" {
							first = id // its replay had two files
						}
						return id != p.first && (files == 1 || !slices.Contains(p.old, id) && (id != first || acked > 2))
					})
					if err := os.RemoveAll(sourcePath(c)); err != nil {
						t.Fatal(err)
					}
					copyOf(t, short, sourcePath(c))
					nextStart(t, c, what, files)
					nextStart(t, c, what, files)
					for _, id := range must {
						if stayed++; !slices.Contains(workspacesOf(t, c), id) {
							t.Errorf("%s: the evidence in %s went", what, id)
						}
					}
				})
				t.Logf("%d times evidence was to stay", stayed)
				if stayed < 60 {
					t.Fatal("too few")
				}
			})
		}
	}
}

// served are the workspaces of which the disk says that they served and that are whole, and that knows.
func (p *powerRun) served(t *testing.T, c Config, knows func(string) bool) (must []string) {
	t.Helper()
	pointer, _ := os.ReadFile(filepath.Join(workspacesDir(c), oldspace.Pointer))
	for _, id := range workspacesOf(t, c) {
		state := markerOf(t, c, id)
		if !knows(id) || !present(filepath.Join(workspacesDir(c), id, "progress")) || state == oldspace.Removing {
			continue
		}
		if state == oldspace.Marker || state == oldspace.Stopped || strings.Contains(string(pointer), id) {
			must = append(must, id)
		}
	}
	return must
}

// The index is synced before LAST, and never again while the daemon runs. A cut in a later commit can keep its newest
// meta page and lose others, and where they belong lie pages of an older commit, which are good in themselves. How
// often does such an index say less than it did when LAST was written? Before point 4 the directories of the objects spoke then.
func TestReviewAnIndexThatLosesPagesAfterLAST(t *testing.T) {
	p := tracedRun(t, true, func(*Config) {})
	dir := t.TempDir()
	index := filepath.Join(dir, "index.db")
	last := func(raw []byte) string {
		if err := os.WriteFile(index, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		data, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		id, some, err := storage.LastOperation(t.Context(), data)
		if e := data.Close(); e != nil {
			t.Fatal(e)
		}
		if err != nil {
			return "damaged"
		}
		return fmt.Sprint(id, some)
	}
	r, mixes := rand.New(rand.NewPCG(1, 2)), 0
	var less, damaged int
	var order []string // what the index said, the oldest first
	workspaces := p.model.root.now["workspaces"]
	p.model.replayTrace(t, p.trace, func(c call) {
		if c.name != "pwrite64" {
			return
		}
		for _, w := range workspaces.now {
			if !w.dir || w.now["data"] == nil {
				continue
			}
			n := w.now["data"].now["index.db"]
			if n == nil || len(n.disk) == 0 || string(n.disk) == string(n.data) {
				continue
			}
			durable := last(n.disk)
			order = append(order, durable, last(n.data)) // the first place of each counts
			for range 400 {
				mixes++
				switch got := last(n.left(mixed, false, r)); got {
				case "damaged":
					damaged++
				default:
					if at := slices.Index(order, got); at < 0 || at < slices.Index(order, durable) {
						less++
					}
				}
			}
		}
	}, func(string) {})
	t.Logf("%d mixed indexes: %d damaged, %d say less than at LAST", mixes, damaged, less)
	if mixes < 1000 {
		t.Fatal("too few")
	}
}

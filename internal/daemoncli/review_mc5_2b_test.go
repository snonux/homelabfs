//go:build linux

package daemoncli

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// The attacks of the second look at mc5, slice 2.

// TestReviewDigestCoversEveryKey changes each value of the two files by itself. A field that the
// digest misses, now or later, would let an automatic restart take it over unseen.
func TestReviewDigestCoversEveryKey(t *testing.T) {
	cert := filepath.Join(t.TempDir(), "file")
	put(t, cert, []byte("one"))
	put(t, cert+"x", []byte("one"))
	f := csiFile{APICert: cert, APIKey: cert, APIClientCA: cert, EtcdCA: cert, EtcdCert: cert, EtcdKey: cert}
	digest := func(c Config, f csiFile) string {
		t.Helper()
		d, err := checkedDigest(c, f)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	was := digest(Config{}, f)
	n := 0
	var change func(name string, v reflect.Value, now func() string)
	change = func(name string, v reflect.Value, now func() string) {
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				if n := v.Type().Field(i).Name; n == "layout" || n == "tightStart" {
					continue // never read from a file: a test's fixture, and nfs-serve's flag for one start (el5)
				}
				if !v.Type().Field(i).IsExported() {
					t.Errorf("%s.%s is not exported, so the digest cannot see it", name, v.Type().Field(i).Name)
					continue
				}
				change(name+"."+v.Type().Field(i).Name, v.Field(i), now)
			}
			return
		case reflect.String:
			v.SetString(v.String() + "x")
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Int, reflect.Int64:
			v.SetInt(7)
		case reflect.Uint32, reflect.Uint64:
			v.SetUint(7)
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		default:
			t.Fatalf("%s: a %s is new here", name, v.Kind())
		}
		if n++; now() == was {
			t.Errorf("%s does not count", name)
		}
		v.Set(old)
	}
	var c Config
	change("Config", reflect.ValueOf(&c).Elem(), func() string { return digest(c, f) })
	change("csiFile", reflect.ValueOf(&f).Elem(), func() string { return digest(Config{}, f) })
	if n < 60 {
		t.Error("only", n, "values")
	}
}

// tree is every file below dir with its content, and with times its time and inode.
func tree(t *testing.T, dir string, times bool) string {
	t.Helper()
	var out strings.Builder
	if err := filepath.WalkDir(dir, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		sum := [sha256.Size]byte{}
		if st.Mode().IsRegular() {
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			sum = sha256.Sum256(raw)
		}
		fmt.Fprintf(&out, "%s %s %x", name, st.Mode(), sum[:4])
		if times {
			fmt.Fprintf(&out, " %d %d", st.ModTime().UnixNano(), st.Sys().(*syscall.Stat_t).Ino)
		}
		out.WriteByte('\n')
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// TestReviewRefusedBeforeTheVolume: a daemon that read another configuration leaves nothing in the
// volume, not even a time. The records are written anew at each start; they say the same.
func TestReviewRefusedBeforeTheVolume(t *testing.T) {
	r := restartRig(t)
	s, _, stderr := gap(t, r)
	put(t, r.config, r.with(func(c *Config) { c.Trim = true }))
	control, volume, records := tree(t, r.c.ControlDir, true), tree(t, r.c.VolumeDir, true), tree(t, r.file.Dir, false)
	text := serveInGap(t, s, stderr)
	if !strings.Contains(text, "is not the one that the supervisor checked") {
		t.Fatal("not refused:", text)
	}
	if now := tree(t, r.c.VolumeDir, true); now != volume {
		t.Errorf("the volume was touched:\n%s\nwas\n%s", now, volume)
	}
	if now := tree(t, r.c.ControlDir, true); now != control {
		t.Errorf("the control directory was touched:\n%s\nwas\n%s", now, control)
	}
	if now := tree(t, r.file.Dir, false); now != records {
		t.Errorf("the records were touched:\n%s\nwas\n%s", now, records)
	}
}

// TestReviewFenceAtAnyMoment sends SIGUSR1 at many moments around a restart that works. Whoever
// has the export then, the guest ends with IO, and it stays so.
func TestReviewFenceAtAnyMoment(t *testing.T) {
	r := restartRig(t)
	seen := map[string]int{}
	for _, delay := range []time.Duration{0, 5, 10, 15, 20, 30, 40, 45, 50, 55, 60, 65, 70, 80, 100, 150} {
		if err := os.Remove(filepath.Join(r.file.Dir, killedFile)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
		pid := s.want("serving", "").PID
		g := r.guest()
		kill(t, pid)
		time.Sleep(delay * time.Millisecond)
		s.signal(syscall.SIGUSR1)
		var got uint32
		for deadline := time.Now().Add(20 * time.Second); got != nfs3StatusIO && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			got = g.status(18, opaque(nil, g.root), 30*time.Second)
		}
		time.Sleep(200 * time.Millisecond)
		if again := g.status(18, opaque(nil, g.root), 30*time.Second); got != nfs3StatusIO || again != nfs3StatusIO {
			t.Errorf("SIGUSR1 %d ms after the kill: %d, then %d", delay, got, again)
		}
		state := ""
		for len(s.states) > 0 {
			st := <-s.states
			state = st.Supervisor + " " + st.Reason
		}
		seen[state]++
		_ = s.cmd.Process.Kill()
		_ = s.ends()
		if pid := daemonPID(t, &supervisor{config: r.config}); pid != 0 {
			killGone(t, pid)
		}
	}
	for state, n := range seen {
		t.Logf("%d times %q", n, state)
	}
}

// TestReviewNewStageWhileProving: the node ends the stage and begins another one before the
// restarted daemon has proven itself. The new stage is served, and the restart stays spent.
func TestReviewNewStageWhileProving(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
	pid := s.want("serving", "").PID
	stage := r.ready().Stage.Generation
	kill(t, pid)
	for st := s.want("starting", "the only automatic restart"); st.PID == 0; st = s.want("starting", "") {
	}
	for deadline := time.Now().Add(30 * time.Second); !r.apiListens(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("fixture: no host API")
		}
	}
	r.unstage(stage)
	next := r.stage()
	pid = s.want("serving", "").PID
	r.wantNFS("the next stage", 0)
	if next.Stage == stage || r.status().Answer != csihostapi.AnswerServing {
		t.Errorf("stage %d after %d, %+v", next.Stage, stage, r.status())
	}
	kill(t, pid)
	s.refuses(spentLog)
}

// TestReviewReplacedProgramRuns measures the moment that is left for a replaced program: from its
// exec to the look that ends it. The file is swapped all the time beside the starts. The old
// program sleeps, the new one writes at once.
func TestReviewReplacedProgramRuns(t *testing.T) {
	r := restartRig(t)
	s, _, _ := gap(t, r)
	dir := t.TempDir()
	name := filepath.Join(dir, "homelabfs")
	for file, from := range map[string]string{"old": "sleep", "new": "yes"} {
		path, err := exec.LookPath(from)
		if err != nil {
			t.Skip(err)
		}
		put(t, filepath.Join(dir, file), get(t, path))
		if err := os.Chmod(filepath.Join(dir, file), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to string) {
		if err := os.Link(filepath.Join(dir, to), name+".next"); err != nil {
			t.Error(err)
		}
		if err := os.Rename(name+".next", name); err != nil {
			t.Error(err)
		}
		_ = os.Remove(name + ".next") // rename leaves it if both are the same file
	}
	link("old")
	s.program, _ = os.Stat(name)
	superviseChild = replacedChild(name) // gap restores it
	started, ended, foreign, longest := 0, 0, 0, time.Duration(0)
	for i := range 1500 {
		link("old")
		swapped := make(chan struct{})
		go func() {
			defer close(swapped)
			for until := time.Now().Add(time.Duration(i%50) * 20 * time.Microsecond); time.Now().Before(until); {
			}
			link("new")
		}()
		cmd, first, err := s.launch(true)
		begun := time.Now()
		if err != nil {
			<-swapped
			continue
		}
		started++
		d := &child{s: s, cmd: cmd, pid: cmd.Process.Pid, timer: time.NewTimer(time.Hour)}
		d.sameProgram()
		took := time.Since(begun)
		if !d.ending {
			select {
			case <-first.ready:
				t.Error("a replaced program was taken for the old one")
			case <-time.After(3 * time.Millisecond):
			}
			_ = cmd.Process.Kill()
		} else {
			ended++
			longest = max(longest, took)
			_ = cmd.Wait()
			<-first.ended
			select {
			case <-first.ready:
				foreign++
			default:
			}
		}
		_ = cmd.Wait()
		<-swapped
	}
	t.Logf("%d starts, %d ended, in %d of them the new program had written something; from exec to SIGKILL up to %s", started, ended, foreign, longest)
}

func replacedChild(name string) func(string) (*exec.Cmd, error) {
	return func(string) (*exec.Cmd, error) { return exec.Command(name), nil }
}

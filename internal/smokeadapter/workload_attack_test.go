package smokeadapter

// Attacks on the steps in which the probe writes: what it touches, how much, and what is
// left when it is killed at any of its calls.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// probeDriver runs the real probe's code on a directory instead of the mount. It writes each
// call that Python announces, and that names or changes a file, to stderr, and kills itself
// before the one with number KILL.
const probeDriver = `import json, os, signal, sys
source = open(sys.argv[1]).read().replace('\nif __name__ == "__main__":', '\nif False:')
probe = {"__name__": "probe"}
exec(compile(source, "probe", "exec"), probe)
export, kill, request = sys.argv[2], int(sys.argv[3]), json.loads(sys.argv[4])
count, on = 0, False
CALLS = ("os.mkdir", "os.rmdir", "os.rename", "os.remove", "os.link", "os.symlink", "os.chmod", "os.chown", "os.truncate", "sqlite3.connect", "os.fork", "mmap.__new__", "fcntl.flock", "fcntl.lockf", "subprocess.Popen", "os.exec", "os.posix_spawn", "socket.connect")
def hook(name, args):
    global count
    if not on or name != "open" and name not in CALLS:
        return
    if name == "open" and isinstance(args[0], str) and args[0].startswith(("/proc/self/", "/usr/")):
        return
    os.write(2, (json.dumps([name] + [a if isinstance(a, (str, int)) else None for a in args]) + "\n").encode())
    if count == kill:
        os.kill(os.getpid(), signal.SIGKILL)
    count += 1
def open_mount(self):
    self.nfs = {}
    return os.open(export, os.O_RDONLY | os.O_DIRECTORY)
probe["Probe"].open_mount = open_mount
sys.addaudithook(hook)
p = probe["Probe"](request)
on = True
said = p.run()
on = False
print(json.dumps(said))
`

// runProbe runs one step on export, killed before its call number kill, or not if negative.
func runProbe(t *testing.T, export, operation string, kill int) (said probed, calls [][]any, err error) {
	t.Helper()
	var req labrunner.SmokeRequest
	req.Operation, req.Volume, req.PlanHash, req.RootFileID = operation, "v", strings.Repeat("a", 64), 1
	req.Step.TimeoutSeconds = 20
	req.Plan.RunID, req.Plan.Budget.IOBytes = "run", 16<<20
	req.Plan.Live = &labrunner.LivePlan{MaxOperations: 1000, UID: 21001, GID: 21001, DeniedUID: 21002, Volumes: []labrunner.SmokeVolume{{ID: "v", MaxBytes: 16 << 20}}}
	raw, err := json.Marshal(req)
	must(t, err)
	c := exec.Command("python3", "-I", "-c", probeDriver, "../../tools/lab/smoke-probe.py", export, strconv.Itoa(kill), string(raw))
	var out, trace bytes.Buffer
	c.Stdout, c.Stderr = &out, &trace
	err = c.Run()
	for _, line := range strings.Split(trace.String(), "\n") {
		var call []any
		if json.Unmarshal([]byte(line), &call) == nil && len(call) != 0 {
			calls = append(calls, call)
		}
	}
	if err != nil {
		return said, calls, fmt.Errorf("%w: %s", err, trace.String()[max(0, trace.Len()-400):])
	}
	return said, calls, json.Unmarshal(out.Bytes(), &said)
}

// export is a directory with something in it that no step may touch.
func export(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0o755))
	must(t, os.WriteFile(dir+"/payload", []byte("of somebody else"), 0o600))
	return dir
}

// left lists what a step left, and fails if it is anywhere but in the step's own directory,
// or more than a few pages.
func left(t *testing.T, dir, operation string) []string {
	t.Helper()
	if raw, err := os.ReadFile(dir + "/payload"); err != nil || string(raw) != "of somebody else" {
		t.Errorf("%s changed what was there: %q, %v", operation, raw, err)
	}
	own := "hfs-smoke-run-" + operation
	var names []string
	var size int64
	must(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		if name == "." || name == "payload" || name == own {
			return nil
		}
		inside, ok := strings.CutPrefix(name, own+"/")
		info, err := d.Info()
		if !ok || err != nil || !d.IsDir() && !info.Mode().IsRegular() {
			t.Errorf("%s left %s, %v", operation, name, err)
		} else {
			names, size = append(names, inside), size+info.Size()
		}
		return nil
	}))
	if size > 128<<10 {
		t.Errorf("%s left %d bytes", operation, size)
	}
	return names
}

// TestProbeTouchesOnlyItsDirectory: every name that a step gives to the kernel has no "/" once
// it is in its own new directory, and it starts no program and no connection.
func TestProbeTouchesOnlyItsDirectory(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: needs root")
	}
	for operation := range probeChecks {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			dir := export(t)
			said, calls, err := runProbe(t, dir, operation, -1)
			if err != nil || !slices.Equal(said.Checks, probeChecks[operation]) || len(calls) < 5 {
				t.Fatalf("%q, %d calls, %v", said.Checks, len(calls), err)
			}
			for i, call := range calls {
				name := call[0].(string)
				if slices.Contains([]string{"subprocess.Popen", "os.exec", "os.posix_spawn", "socket.connect", "os.symlink"}, name) {
					t.Errorf("%v", call)
				}
				if i < 3 { // the export, its own directory by its descriptor, and the way into it
					continue
				}
				for _, a := range call[1:] {
					if s, ok := a.(string); ok && strings.Contains(s, "/") {
						t.Errorf("call %d outside its directory: %v", i, call)
					}
				}
			}
			names := left(t, dir, operation)
			t.Logf("%d calls, left %q", len(calls), names)
		})
	}
}

// A kill before any call leaves only names of the step's own directory, and a second run does
// not touch them.
func TestProbeKilledAnywhere(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: needs root")
	}
	for operation := range probeChecks {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			seen := map[string]bool{}
			kills := 0
			for ; ; kills++ {
				dir := export(t)
				if _, _, err := runProbe(t, dir, operation, kills); err == nil {
					break
				}
				names := left(t, dir, operation)
				for _, n := range names {
					seen[n] = true
				}
				if _, err := os.Stat(dir + "/hfs-smoke-run-" + operation); err != nil || kills%4 != 0 {
					continue
				}
				if _, _, err := runProbe(t, dir, operation, -1); err == nil || !strings.Contains(err.Error(), "FileExistsError") || !slices.Equal(left(t, dir, operation), names) {
					t.Errorf("killed at %d, and again: %v", kills, err)
				}
			}
			if kills < 5 {
				t.Errorf("only %d kills", kills)
			}
			// P3: the record names all of it.
			var req labrunner.SmokeRequest
			req.Operation, req.Plan.Live = operation, &labrunner.LivePlan{}
			o := operationOf(req, nil, 1)
			named := append(slices.Clone(o.Unpredicted), o.OnlyIfCut...)
			for _, f := range o.Files {
				named = append(named, f.Name)
			}
			for n := range seen {
				if !slices.Contains(named, n) {
					t.Errorf("left %q, the record names only %q", n, named)
				}
			}
			t.Logf("%d kills, seen %v", kills, seen)
		})
	}
}

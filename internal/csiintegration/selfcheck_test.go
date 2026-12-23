//go:build linux

package csiintegration

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The tests here are of the cases' own machinery. They need no NFS and are no cases of
// the script.

// 6d5, N10 of batch review 8: two empty lists of mounts were the same generations.
func TestGenerationsNeedTheMounts(t *testing.T) {
	const stage, pod = "/k/globalmount", "/k/pods/pod-1/mount"
	nfs := func(target string) mount { return mount{target: target, fstype: "nfs"} }
	local := func(target string) mount { return mount{target: target, fstype: "xfs"} }
	both := []string{stage, pod}
	for name, c := range map[string]struct {
		here    []mount
		targets []string
		good    bool
	}{
		"both":                  {[]mount{nfs(stage), nfs(pod)}, both, true},
		"staged only":           {[]mount{nfs(stage)}, both[:1], true},
		"none":                  {nil, both, false},
		"no stage":              {[]mount{nfs(pod)}, both, false},
		"no pod":                {[]mount{nfs(stage)}, both, false},
		"stage twice":           {[]mount{nfs(stage), nfs(stage), nfs(pod)}, both, false},
		"pod twice":             {[]mount{nfs(stage), nfs(pod), nfs(pod)}, both, false},
		"a local directory":     {[]mount{nfs(stage), local(pod)}, both, false},
		"covered stage":         {[]mount{nfs(stage), local(stage), nfs(pod)}, both, false},
		"a pod without records": {[]mount{nfs(stage), nfs(pod)}, both[:1], false},
	} {
		if err := oneNFSMountEach(c.here, c.targets); (err == nil) != c.good {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// 6d5: a case that fails or is killed leaves its directory, but no key in it. The case
// here makes the keys as every case does and is killed at once.
func TestNoKeyOutlivesItsCase(t *testing.T) {
	const inside = "HFS_CSI_KEYS_INSIDE"
	if dir := os.Getenv(inside); dir != "" {
		l := &lab{t: t, dir: dir, cluster: newID(t)}
		l.makeKeys()
		w := &worker{l: l, name: "r0"}
		must(t, os.Mkdir(w.path(), 0o700))
		w.makeCredentials("10.77.0.1")
		for _, key := range []string{w.apiKey, w.credentials("node.key")} {
			raw, err := os.ReadFile(key)
			must(t, err)
			if !isKey(raw) {
				t.Fatal("no key in ", key)
			}
		}
		must(t, os.WriteFile(l.path("made"), nil, 0o600))
		must(t, syscall.Kill(os.Getpid(), syscall.SIGKILL))
	}
	needNamespaces(t)
	dir := t.TempDir()
	c := isolated(os.Args[0], "-test.run=^TestNoKeyOutlivesItsCase$")
	c.Env = append(os.Environ(), inside+"="+dir, envOn+"=")
	out, err := c.CombinedOutput()
	if _, missing := os.Stat(filepath.Join(dir, "made")); missing != nil {
		t.Fatalf("the case made no keys: %v\n%s", err, out)
	}
	must(t, filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(name)
		if isKey(raw) {
			t.Errorf("the case left a key in %s", name)
		}
		return err
	}))
	if left, err := exec.Command("grep", "-F", dir, "/proc/self/mountinfo").Output(); err == nil {
		t.Errorf("the case left a mount on the machine: %s", left)
	}
}

func isKey(raw []byte) bool { return strings.Contains(string(raw), "PRIVATE KEY") }

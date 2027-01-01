package daemoncli

// P01, P02 and P04 of docs/Integration-tests.md over the mounts of the distributed core (task br3): the checks of cmd/hfs-behavior, which
// had run on a file system of one server only.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/behavior"
)

// TestLabMountBehaviorThreeVMs runs hfs-behavior on a stock Linux kernel, through a mount at A, through one at C, and at C again without
// B. Locks (P03) are those of the client alone, as the mount has nolock.
func TestLabMountBehaviorThreeVMs(t *testing.T) {
	v := startLabVMs(t, func(c *Config, listen string) {
		withLabMount(c, listen)
		withLabRetirement(c)
		withLabLarge(c)
		c.AllOriginNamelessEnd = true
	})
	bin := t.TempDir()
	build := exec.CommandContext(t.Context(), "go", "build", "-ldflags=-s -w", "-o", bin+"/", "./cmd/hfs-behavior")
	build.Dir, build.Env = "../..", append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	v.putFile(3, "hfs-behavior", filepath.Join(bin, "hfs-behavior"))
	v.on(3, nil, "chmod 711 "+v.dir+" && chmod 755 "+v.dir+"/hfs-behavior") // its helpers run as other users
	a, c, umount := v.mountWith(labGuestOptions)
	v.on(3, nil, "chmod 755 "+a)
	check := func(name, mount string) {
		t.Helper()
		report := v.dir + "/" + name
		_, err := v.tryFor(4*vmStep, 3, nil, v.dir+"/hfs-behavior -slower 10 -path "+mount+" -json "+report+".json -junit "+report+".xml")
		var got behavior.Report
		if e := json.Unmarshal(v.on(3, nil, "cat "+report+".json"), &got); e != nil || len(got.Results) == 0 {
			t.Fatalf("%s: no report: %v, %v", name, e, err)
		}
		for _, r := range got.Results {
			t.Logf("%s: %+v", name, r)
		}
		if err != nil || got.Failed() {
			t.Errorf("%s: %v", name, err)
		}
	}
	check("at-A", a)
	check("at-C", c)
	v.term(1)
	check("at-C-without-B", c)
	if left := v.on(3, nil, "ls -A "+a); len(left) != 0 {
		t.Errorf("left: %s", left)
	}
	umount()
	v.notOver(0)
	v.notOver(2)
	v.term(2)
	v.term(0)
}

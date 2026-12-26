package nfsfront

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func astraKillThenRetry(t *testing.T, mode string) {
	t.Helper()
	dir := initCrashVolume(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestReviewAstraCrashChild$", "-test.count=1", "-test.timeout=5m")
	cmd.Env = append(os.Environ(), "HFS_REVIEW_ASTRA_DIR="+dir, "HFS_REVIEW_ASTRA_MODE="+mode)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	line, err := bufio.NewReader(out).ReadBytes('\n')
	if err != nil {
		t.Fatal("child did not start", err)
	}
	var ready struct{ Listen string }
	if err := json.Unmarshal(line, &ready); err != nil || ready.Listen == "" {
		t.Fatal("ready", string(line), err)
	}
	c := dialAddr(t, ready.Listen)
	root := c.mnt("/")
	e := fhArgs(root)
	e.opaque([]byte("x"))
	e.uint32(createExclusive)
	e.fixed(astraVerf[:])
	c.sendNoReply(procCreate, e.b)
	mustDieKilled(t, cmd)
	astraAfterKill(t, dir, mode)
}

func astraAfterKill(t *testing.T, dir, mode string) {
	t.Helper()
	r := reopen(t, dir)
	c2 := r.dial()
	root := c2.mnt("/")
	st, fh := c2.lookup(root, "x")
	if st != nfs3OK && st != nfs3ErrNoEnt {
		t.Fatal(mode, "lookup", st)
	}
	again, own, a := c2.createExclusive(root, "x", astraVerf)
	if again != nfs3OK {
		t.Fatal(mode, "retry", again)
	}
	if st == nfs3OK && !bytes.Equal(own, fh) {
		t.Fatal(mode, "retry made another file")
	}
	at, mt := astraWantTimes(astraVerf)
	if a.atime[0] != at || a.mtime[0] != mt {
		t.Fatal(mode, "retry times", a)
	}
	other := astraVerf
	other[7] ^= 1
	if got, _, _ := c2.createExclusive(root, "x", other); got != nfs3ErrExist {
		t.Fatal(mode, "other verifier", got)
	}
}

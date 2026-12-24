package daemoncli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The metrics and nfs_csi keys together (merge of p15 and sa5). Under CSI
// publication the export admits calls only for a verified stage, so the
// volume is live but not ready without one and while the claim store cannot
// confirm it, and ready while staged. The metrics key adds no socket to the
// ones nfs_csi opens: it answers on the volume's one admin socket.
func TestMetricsUnderCSI(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	fastSampler(t)
	r := newCSIRig(t)
	r.init()
	sockets := func() int {
		r.ready() // the host API listens
		return len(slices.DeleteFunc(stableFDs(t), func(s string) bool { return !strings.Contains(s, "socket:") }))
	}
	_, stop := startNFSServe(t, r.config)
	without := sockets()
	if _, err := runCLI(t, "health", "--config", r.config); err == nil {
		t.Fatal("health answered without the metrics key")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	withRawKey(t, r.config, "metrics", true)
	ready := func() (string, error) { return runCLI(t, "health", "--config", r.config, "--probe", "ready") }
	notReady := func(when string) {
		t.Helper()
		if out, err := ready(); err == nil || !strings.Contains(out, `"live":true,"ready":false,"reason":"NFS front end not serving"`) {
			t.Fatalf("%s: health --probe ready: %v %s", when, err, out)
		}
	}
	_, stop = startNFSServe(t, r.config)
	if with := sockets(); with != without {
		t.Errorf("sockets %d with the metrics key, %d without", with, without)
	}
	notReady("no stage")
	staged := r.stage()
	r.wantNFS("staged", 0)
	awaitCLI(t, "ready while staged", func() bool { _, err := ready(); return err == nil })
	r.unstage(staged.Stage)
	awaitCLI(t, "not ready once unstaged", func() bool { _, err := ready(); return err != nil })
	notReady("unstaged")
	r.stage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	r.claims.SetAvailable(false)
	_, stop = startNFSServe(t, r.config)
	r.wantNFS("claim store down", nfs3StatusJukebox)
	notReady("claim store down")
	r.claims.SetAvailable(true)
	awaitCLI(t, "ready once readopted", func() bool { _, err := ready(); return err == nil })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// The CSI directory is the daemon's alone, so the textfile bridge refuses it
// as it refuses the daemon's other trees, and refuses if it cannot tell.
func TestMetricsTextfileOutsideCSIDir(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	withRawKey(t, r.config, "metrics", true)
	for _, bad := range []string{r.file.Dir, filepath.Join(r.file.Dir, "records")} {
		before := listing(t, bad)
		if _, err := runCLI(t, "metrics", "--config", r.config, "--textfile", bad); err == nil || !strings.Contains(err.Error(), "overlaps") {
			t.Errorf("textfile directory %s: %v", bad, err)
		}
		if got := listing(t, bad); !slices.Equal(got, before) {
			t.Errorf("files in %s: %v, before %v", bad, got, before)
		}
	}
	dir := textfileDir(t)
	if err := os.Remove(r.c.NFSCSI); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, "metrics", "--config", r.config, "--textfile", dir); err == nil || !strings.Contains(err.Error(), "nfs_csi") {
		t.Errorf("without the nfs_csi file: %v", err)
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Errorf("wrote %v", got)
	}
}

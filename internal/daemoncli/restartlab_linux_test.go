package daemoncli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestRestartLabRehearsal is what docs/lab/Restart-pair.md needs of this binary: a
// configuration with the key, and the end of a stage whose boot is over.
func TestRestartLabRehearsal(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: the real client of the host API, which asks for the stage, takes a source port below 1024")
	}
	r := newLabRig(t)
	volume := filepath.Join(filepath.Dir(r.base), "vol", "a")
	labNoError(t, createPrivate(filepath.Dir(volume)))
	r.once("prepare-restart", "HOMELABFS_LAB_VOLUME="+volume)
	var c Config
	raw, err := os.ReadFile(filepath.Join(r.base, "config.json"))
	labNoError(t, err)
	labNoError(t, json.Unmarshal(raw, &c))
	if !c.NFSRestartAfterKill || c.VolumeDir != volume || c.RemoveOldWorkspaces {
		t.Fatalf("the configuration is not the window's: %+v", c)
	}
	r.start("etcd")
	r.start("serve")
	r.once("claim")
	first, second := "HOMELABFS_LAB_BOOT="+uuidN(61).String(), "HOMELABFS_LAB_BOOT="+uuidN(62).String()
	staged := r.once("stage", first)
	if out, err := r.command("unstage-booted", first).CombinedOutput(); err == nil {
		t.Fatalf("the stage of this boot was given back as an old one:\n%s", out)
	}
	if gave := r.once("unstage-booted", second); gave.Stage != staged.Stage {
		t.Fatalf("staged %+v, gave back %+v", staged, gave)
	}
	if last := r.once("records"); last.State != "" || last.Claim == nil || last.Claim.Stage != 0 {
		t.Fatalf("after the end %+v", last)
	}
	r.once("stage", second)
}

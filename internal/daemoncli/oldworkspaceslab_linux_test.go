package daemoncli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestOldWorkspacesLabRehearsal is what docs/lab/Old-workspaces-pair.md needs of this
// binary: a configuration with the key and without guest_vm, a volume apart from the lab's
// folder, a stage and its end by the guest, after which no stage is recorded and the claim is free.
func TestOldWorkspacesLabRehearsal(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: the real client of the host API, which asks for the stage, takes a source port below 1024")
	}
	r := newLabRig(t)
	volume := filepath.Join(filepath.Dir(r.base), "small", "volume")
	labNoError(t, createPrivate(filepath.Dir(volume)))
	r.once("prepare-pair", "HOMELABFS_LAB_VOLUME="+volume)

	var c Config
	var f csiFile
	for name, into := range map[string]any{"config.json": &c, "csi.json": &f} {
		raw, err := os.ReadFile(filepath.Join(r.base, name))
		labNoError(t, err)
		labNoError(t, json.Unmarshal(raw, into))
	}
	if !c.RemoveOldWorkspaces || c.VolumeDir != volume || c.NFSLogicalBytes != 128<<20 || f.GuestVM != "" {
		t.Fatalf("the configuration is not the window's: %+v, %+v", c, f)
	}

	r.start("etcd")
	r.start("serve")
	r.once("claim")
	r.wantProbe("not staged", nfs3StatusIO)
	boot := "HOMELABFS_LAB_BOOT=" + uuidN(61).String()
	staged := r.once("stage", boot)
	r.wantProbe("staged", 0)
	if gave := r.once("unstage", boot); gave.Stage != staged.Stage {
		t.Fatalf("staged %+v, gave back %+v", staged, gave)
	}
	r.wantProbe("given back", nfs3StatusIO)
	last := r.once("records")
	if last.State != "" || last.Claim == nil || last.Claim.Stage != 0 || last.Claim.Unproven != 0 {
		t.Fatalf("after the end %+v", last)
	}
	if out, err := r.command("unstage", boot).CombinedOutput(); err == nil {
		t.Fatalf("a second unstage passed:\n%s", out)
	}
}

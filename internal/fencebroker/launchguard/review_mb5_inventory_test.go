package launchguard

import (
	"os"
	"path/filepath"
	"testing"
)

// Keep the filename and launch words unchanged. The scan must still
// report both variants and only the reviewed line may have its exception.
func TestReviewMb5SamePathAndLaunchWords(t *testing.T) {
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "tools/lab"), 0o700))
	for _, c := range []struct {
		path, reviewed, changed string
		label                   kind
	}{
		{"tools/lab/vms.sh", "echo 'would run: vm start hfs-test0'", "echo 'would run: vm start hfs-test1'", onlyText},
		{"tools/lab/restart-pair-rocky.py",
			"done = subprocess.run(['systemd-run', '--on-active=2', '--timer-property=AccuracySec=100ms', 'systemctl', 'reboot'], capture_output=True, text=True)",
			"done = subprocess.run(['systemd-run', '--on-active=5', '--timer-property=AccuracySec=100ms', 'systemctl', 'reboot'], capture_output=True, text=True)", aClient},
	} {
		path := filepath.Join(dir, c.path)
		must(t, os.WriteFile(path, []byte(c.reviewed+"\n"+c.changed+"\n"), 0o600))
		found, _ := scan(t, dir)
		original, edited := c.path+": "+c.reviewed, c.path+": "+c.changed
		if found[original] != 1 || found[edited] != 1 {
			t.Fatalf("scan missed a variant in %s", c.path)
		}
		if validLaunchKind(edited, c.label) {
			t.Errorf("accepted changed line in %s", c.path)
		}
		for _, k := range []kind{viaSwitch, theGuard, otherVM, aClient, cloudVM, onlyText, proof, open} {
			if validLaunchKind(original, k) != (k == c.label) {
				t.Errorf("wrong result for kind %d in %s", k, c.path)
			}
		}
	}
}

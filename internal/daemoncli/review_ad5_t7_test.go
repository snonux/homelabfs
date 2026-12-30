package daemoncli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of task ad5, T7 (docs/reviews/REVIEW-ad5-t7.md), finding 4.
// They hold what the code does today, and the cure turns them round.

// The setting is a term of the volume like the promise generation: nodes that differ in it
// cannot serve one authority, and the file takes that of A alone.
func TestReviewT7FirstTermsHaveNotTheSetting(t *testing.T) {
	if err := firstTermsOf(Config{AllOriginNamelessEnd: true}).agree(firstTermsOf(Config{})); err != nil {
		t.Errorf("cured: %v", err)
	}
}

// An identity file says nothing of the setting, and the authority made of three says "off".
func TestReviewT7IdentitiesInventTheSetting(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var files [3]string
	for i := range files {
		files[i] = filepath.Join(dir, fmt.Sprint(i))
		text := fmt.Sprintf(`{"format_version":2,"cluster_id":%q,"registry_revision":1,"registry_sha256":%q,"volume_id":%q,"promise_generation":%q,"replication_port":1,"all_origin_nfs_lab":false,"node_id":%q,"incarnation_id":%q}`,
			uuidN(1), strings.Repeat("ab", 32), uuidN(2), uuidN(3), uuidN(byte(10+i)), uuidN(byte(20+i)))
		if err := os.WriteFile(files[i], []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := identifiedAuthority(files, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.ManifestSHA256 != record.SettingsManifest(false) {
		t.Errorf("cured: %x", a.ManifestSHA256[:4])
	}
}

// No key set with all_origin_nameless_end passes either kind of authority-first today, so no
// tool makes an authority that says "on". It goes round once one does.
func TestReviewT7NoToolSaysOn(t *testing.T) {
	c, err := loadTakeover(t, func(c *Config) {
		c.AllOriginCluster, c.AllOriginPort, c.AllOriginNamelessEnd = "/cluster", 1, true
	})
	if err != nil {
		t.Fatal(err)
	}
	c.AllOriginTakeover, c.AllOriginReadiness = false, false
	if err := checkFirstMode(c, false); err == nil || !strings.Contains(err.Error(), "without readiness, checkpoints") {
		t.Error(err)
	}
	c.AllOriginReadiness = true
	if err := checkFirstMode(c, true); err == nil {
		t.Error("--ordered takes it")
	}
}

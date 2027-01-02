package daemoncli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Independent review of task ad5, T7 (docs/reviews/REVIEW-ad5-t7.md), finding 4.
// They held what the code did, and the cure turned them round.

// The setting is a term of the volume like the promise generation: nodes that differ in it
// cannot serve one authority, so no file is built of them.
func TestReviewT7FirstTermsHaveTheSetting(t *testing.T) {
	if err := firstTermsOf(Config{AllOriginNamelessEnd: true}).agree(firstTermsOf(Config{})); err == nil || !strings.Contains(err.Error(), "all_origin_nameless_end each on every node or on none") {
		t.Error(err)
	}
}

// An identity file of an earlier build says nothing of the setting. No authority is made of three such files: none says "off"
// for a node that nobody asked.
func TestReviewT7IdentitiesInventNoSetting(t *testing.T) {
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
	if a, err := identifiedAuthority(files[:], true, spareNode{}); err == nil || !strings.Contains(err.Error(), "all_origin_nameless_end") {
		t.Fatalf("%x, %v", a.ManifestSHA256[:4], err)
	}
}

// A daemon with all_origin_nameless_end needs checkpoints. Only --ordered for one that can be taken over takes those, and the
// plain way beside the kernel mount. Both carry the setting (TestReviewP10AnIdentityCarriesTheSetting).
func TestReviewT7OneToolSaysOn(t *testing.T) {
	c, err := loadTakeover(t, func(c *Config) {
		c.AllOriginCluster, c.AllOriginPort, c.AllOriginNamelessEnd = "/cluster", 1, true
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFirstMode(c, true); err != nil {
		t.Error(err)
	}
	c.AllOriginTakeover, c.AllOriginReadiness = false, false
	if err := checkFirstMode(c, false); err == nil || !strings.Contains(err.Error(), "with checkpoints only beside") {
		t.Error(err)
	}
	c.AllOriginNFSLabMount = true
	if err := checkFirstMode(c, false); err != nil {
		t.Error(err)
	}
	c.AllOriginNFSLabMount = false
	c.AllOriginReadiness = true
	if err := checkFirstMode(c, true); err == nil {
		t.Error("--ordered takes it without all_origin_takeover, and no such daemon has the ordered port")
	}
}

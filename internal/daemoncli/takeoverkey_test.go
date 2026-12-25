package daemoncli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// withTakeover sets all_origin_takeover and everything that it needs.
func withTakeover(t *testing.T, c *Config) {
	t.Helper()
	withEtcd(c)
	c.AllOriginEtcdKey = filepath.Join(t.TempDir(), "etcd.key")
	if err := os.WriteFile(c.AllOriginEtcdKey, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	withRetention(c)
	c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginReadiness, c.AllOriginTakeover = true, true, true, true, true
}

func loadTakeover(t *testing.T, set func(*Config)) (Config, error) {
	t.Helper()
	c, file := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	withTakeover(t, &c)
	set(&c)
	writeAllOrigin(t, file, c)
	return loadConfig(t.Context(), file)
}

// all_origin_takeover is taken with all that it needs, and refused by its own name if any is missing.
func TestTakeoverKeyNeeds(t *testing.T) {
	c, err := loadTakeover(t, func(*Config) {})
	if err != nil || !c.AllOriginTakeover {
		t.Fatalf("the whole set: %v, %v", c.AllOriginTakeover, err)
	}
	for name, set := range map[string]func(*Config){
		"retirement":                 func(c *Config) { c.AllOriginRetirement = false },
		"retirement and checkpoints": func(c *Config) { c.AllOriginRetirement, c.AllOriginCheckpoints = false, false },
		"readiness":                  func(c *Config) { c.AllOriginReadiness = false },
		"etcd": func(c *Config) {
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = nil, "", "", ""
		},
	} {
		if _, err := loadTakeover(t, set); err == nil || !strings.Contains(err.Error(), "all_origin_takeover requires") {
			t.Errorf("without %s: %v", name, err)
		}
		if _, err := loadTakeover(t, func(c *Config) { set(c); c.AllOriginTakeover = false }); err != nil {
			t.Errorf("without %s and without the key: %v", name, err)
		}
	}
}

// The key adds the takeover start to what the daemon is built from, and nothing else.
func TestTakeoverKeyAddsTheStart(t *testing.T) {
	c, err := loadTakeover(t, func(*Config) {})
	if err != nil {
		t.Fatal(err)
	}
	roles := &normalnode.RoleConfig{}
	on := serveReplication(c, roles, nil)
	c.AllOriginTakeover = false
	off := serveReplication(c, roles, nil)
	if on.Takeover == nil || off.Takeover != nil {
		t.Fatalf("with the key %v, without %v", on.Takeover, off.Takeover)
	}
	if on.Takeover = nil; !reflect.DeepEqual(on, off) {
		t.Fatalf("%+v\n%+v", on, off)
	}
}

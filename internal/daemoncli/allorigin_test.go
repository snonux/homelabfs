package daemoncli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// The default daemon configuration has no all-origin key and builds no
// replication service: the single-node path zq3 tests is unchanged.
func TestDefaultDaemonBuildsNoReplicationService(t *testing.T) {
	_, name := fixtureConfig(t)
	raw, err := os.ReadFile(name)
	if err != nil || strings.Contains(string(raw), "all_origin") {
		t.Fatalf("default configuration names all_origin: %v %s", err, raw)
	}
	c, err := loadConfig(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if c.AllOrigin || replicationConfig(c) != (normalnode.ReplicationConfig{}) {
		t.Fatalf("default configuration enables replication: %+v", replicationConfig(c))
	}
}

func writeAllOrigin(t *testing.T, name string, c Config) {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// With all_origin on, the configuration maps to the enabled wiring, and the
// disposable daemon refuses to serve before opening the volume.
func TestAllOriginConfigRefusesServe(t *testing.T) {
	c, name := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	loaded, err := loadConfig(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if got := replicationConfig(loaded); !got.Enabled || got.AuthorityFile != c.AllOriginAuthority {
		t.Fatalf("enabled configuration maps to %+v", got)
	}
	var out bytes.Buffer
	for _, command := range []string{"serve", "mount"} {
		err := Run(t.Context(), []string{command, "--config", name, "--disposable-validation", "--self-client"}, &out, &out)
		if err != errAllOriginServe {
			t.Fatalf("%s: %v, want the all-origin refusal", command, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(c.VolumeDir, "workspaces")); err != nil || len(entries) != 0 {
		t.Fatal("refusal opened the volume", err, entries)
	}
}

// An authority without all_origin, or a relative or unclean authority path,
// is an invalid configuration.
func TestAllOriginConfigNegatives(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"authority without all_origin": func(c *Config) { c.AllOriginAuthority = filepath.Join(c.ControlDir, "authority") },
		"relative authority":           func(c *Config) { c.AllOrigin, c.AllOriginAuthority = true, "authority" },
		"unclean authority":            func(c *Config) { c.AllOrigin, c.AllOriginAuthority = true, c.ControlDir+"/../authority" },
		"no authority":                 func(c *Config) { c.AllOrigin = true },
		"authority in the volume":      func(c *Config) { c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.VolumeDir, "authority") },
		"authority in the mount":       func(c *Config) { c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.Mountpoint, "authority") },
		"authority is the mount":       func(c *Config) { c.AllOrigin, c.AllOriginAuthority = true, c.Mountpoint },
		"missing parent": func(c *Config) {
			c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "absent", "authority")
		},
		"symlink parent": func(c *Config) {
			link := filepath.Join(filepath.Dir(c.ControlDir), "link")
			if err := os.Symlink(c.ControlDir, link); err != nil {
				panic(err)
			}
			c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(link, "authority")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, file := fixtureConfig(t)
			set(&c)
			writeAllOrigin(t, file, c)
			if _, err := loadConfig(t.Context(), file); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

// The controlled runtime (the zq3 path) refuses all_origin too, before it
// opens the volume, instead of serving single-node with it set.
func TestAllOriginConfigRefusesControlledRuntime(t *testing.T) {
	c, name := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	limits := fsservice.Limits{LogicalBytes: 4 << 20, Queue: 1, IOBytes: 1, Handles: 1, Lookups: 1, Reservations: 1, Locks: 1}
	if s, err := OpenControlled(t.Context(), name, limits); err != errAllOriginServe {
		if s != nil {
			_ = s.Close()
		}
		t.Fatalf("controlled runtime: %v, want the all-origin refusal", err)
	}
}

// The authority path may not be an ancestor of volume_dir or mountpoint: the
// served trees never sit below the authority. The error names the field.
func TestAllOriginAuthorityAncestorOfServedTree(t *testing.T) {
	for field, set := range map[string]func(*Config, string){
		"volume_dir": func(c *Config, d string) { c.VolumeDir = filepath.Join(d, "volume") },
		"mountpoint": func(c *Config, d string) { c.Mountpoint = filepath.Join(d, "mount") },
	} {
		t.Run(field, func(t *testing.T) {
			c, file := fixtureConfig(t)
			nest := filepath.Join(filepath.Dir(c.ControlDir), "nest")
			if err := os.Mkdir(nest, 0o700); err != nil {
				t.Fatal(err)
			}
			set(&c, nest)
			if field == "mountpoint" {
				if err := os.Mkdir(c.Mountpoint, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			writeAllOrigin(t, file, c)
			if _, err := loadConfig(t.Context(), file); err != nil {
				t.Fatalf("nested %s without all_origin: %v", field, err)
			}
			c.AllOrigin, c.AllOriginAuthority = true, nest
			writeAllOrigin(t, file, c)
			if _, err := loadConfig(t.Context(), file); err == nil || !strings.Contains(err.Error(), "overlaps "+field) {
				t.Fatalf("authority above %s: %v", field, err)
			}
		})
	}
}

// The served paths are validated before the all-origin keys, so an invalid
// volume_dir is reported as such and not as an authority overlap.
func TestAllOriginConfigValidatesPathsFirst(t *testing.T) {
	c, file := fixtureConfig(t)
	c.VolumeDir = ""
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, file, c)
	_, err := loadConfig(t.Context(), file)
	if err == nil || strings.Contains(err.Error(), "all_origin_authority") || !strings.Contains(err.Error(), "path must be clean") {
		t.Fatalf("invalid volume_dir reported as %v", err)
	}
}

// Status admission checks only the control directory on disk: it does not
// walk the authority's parent, while the full load still refuses it.
func TestAllOriginStatusSkipsAuthorityParent(t *testing.T) {
	c, file := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.Mountpoint, "..", "absent", "authority")
	c.AllOriginAuthority = filepath.Clean(c.AllOriginAuthority)
	writeAllOrigin(t, file, c)
	if _, err := loadStatusConfig(t.Context(), file); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := loadConfig(t.Context(), file); err == nil {
		t.Fatal("full load accepted a missing authority parent")
	}
}

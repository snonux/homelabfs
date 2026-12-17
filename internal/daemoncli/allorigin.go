package daemoncli

import (
	"errors"
	"fmt"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// errAllOriginServe refuses serving with the all-origin wiring on: the
// disposable validation daemon has no normal node start (cluster registry,
// transport, role state), so it cannot reach READY and must not serve.
var errAllOriginServe = errors.New("all_origin is set: the all-origin replication wiring (R11, off by default) needs a normal node start that this disposable validation daemon does not have; refusing to serve (the normal node start is homelabfs replication-serve)")

// checkAllOrigin validates the off-by-default all-origin keys. It runs after
// the administrative paths are validated. Status admission (statusOnly) does
// not read the authority, so it does not walk the authority's parent.
func checkAllOrigin(c Config, statusOnly bool) error {
	switch {
	case !c.AllOrigin && (c.AllOriginAuthority != "" || c.AllOriginCluster != "" || c.AllOriginPort != 0):
		return fmt.Errorf("all_origin_authority, all_origin_cluster and all_origin_port require all_origin")
	case !c.AllOrigin && hasW1Key(c):
		return fmt.Errorf("the W1 keys (all_origin_readiness, _promises, _promise_generation, _etcd_*, _admin, _transition) require all_origin")
	case !c.AllOrigin:
		return nil
	case c.AllOriginPort < 0 || c.AllOriginPort > 65535:
		return fmt.Errorf("all_origin_port out of range: %d", c.AllOriginPort)
	case c.AllOriginCluster != "" && (!filepath.IsAbs(c.AllOriginCluster) || filepath.Clean(c.AllOriginCluster) != c.AllOriginCluster || c.AllOriginCluster == "/"):
		return fmt.Errorf("all_origin_cluster must be clean, absolute and below root: %q", c.AllOriginCluster)
	case !filepath.IsAbs(c.AllOriginAuthority) || filepath.Clean(c.AllOriginAuthority) != c.AllOriginAuthority || c.AllOriginAuthority == "/":
		return fmt.Errorf("all_origin_authority must be clean, absolute and below root: %q", c.AllOriginAuthority)
	}
	// The served volume and mount trees never hold the authority or the
	// cluster file, and neither is their ancestor; the control directory may
	// hold them. Every ancestor must be a real directory (no symlink).
	for _, key := range []struct{ field, path string }{{"all_origin_authority", c.AllOriginAuthority}, {"all_origin_cluster", c.AllOriginCluster}} {
		for _, tree := range []struct{ field, path string }{{"volume_dir", c.VolumeDir}, {"mountpoint", c.Mountpoint}} {
			if key.path != "" && (containsPath(tree.path, key.path) || containsPath(key.path, tree.path)) {
				return fmt.Errorf("%s overlaps %s %s", key.field, tree.field, tree.path)
			}
		}
	}
	if err := checkW1Keys(c, statusOnly); err != nil {
		return err
	}
	if statusOnly {
		return nil
	}
	return checkPath(filepath.Dir(c.AllOriginAuthority), false)
}

// replicationConfig maps the configuration to the node's replication wiring.
// The default configuration maps to the zero value: no replication service.
func replicationConfig(c Config) normalnode.ReplicationConfig {
	if !c.AllOrigin {
		return normalnode.ReplicationConfig{}
	}
	return normalnode.ReplicationConfig{Enabled: true, AuthorityFile: c.AllOriginAuthority}
}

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
var errAllOriginServe = errors.New("all_origin is set: the all-origin replication wiring (R11, off by default) needs a normal node start that this disposable validation daemon does not have; refusing to serve")

// checkAllOrigin validates the off-by-default all-origin keys.
func checkAllOrigin(c Config) error {
	switch {
	case !c.AllOrigin && c.AllOriginAuthority != "":
		return fmt.Errorf("all_origin_authority requires all_origin")
	case !c.AllOrigin:
		return nil
	case !filepath.IsAbs(c.AllOriginAuthority) || filepath.Clean(c.AllOriginAuthority) != c.AllOriginAuthority || c.AllOriginAuthority == "/":
		return fmt.Errorf("all_origin_authority must be clean, absolute and below root: %q", c.AllOriginAuthority)
	}
	return nil
}

// replicationConfig maps the configuration to the node's replication wiring.
// The default configuration maps to the zero value: no replication service.
func replicationConfig(c Config) normalnode.ReplicationConfig {
	if !c.AllOrigin {
		return normalnode.ReplicationConfig{}
	}
	return normalnode.ReplicationConfig{Enabled: true, AuthorityFile: c.AllOriginAuthority}
}

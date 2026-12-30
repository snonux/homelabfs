package daemoncli

import (
	"log/slog"
	"net/netip"
	"strings"

	"git.buetow.org/homelabfs/internal/transport"
)

// all_origin_replication_interface (pr3; docs/Security.md, "The interface of the replication").

// validInterface admits the absent key and what FreeBSD and Linux take as a name.
func validInterface(name string) bool {
	return len(name) < 16 && !strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r > '~' || r == '/' || r == ':' || r == '%' })
}

func replicationNetwork(c Config, log *slog.Logger) transport.Network {
	if c.AllOriginReplicationInterface == "" {
		return transport.TCP{}
	}
	return &transport.Pinned{Interface: c.AllOriginReplicationInterface, Changed: func(node netip.Addr, err error) {
		if err != nil {
			log.Error("security: the replication does not leave its interface; no connection with this node until the way is back", "node", node.String(), "error", err)
			return
		}
		log.Info("security: the way of the replication is back on its interface", "node", node.String(), "interface", c.AllOriginReplicationInterface)
	}}
}

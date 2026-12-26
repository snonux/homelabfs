package daemoncli

// The NFS front-end keys (task 855, NFS5; docs/NFS-guest-path.md, "NFS5
// daemon configuration"). Every key is off by default and read only by the
// nfs-serve command; serve and mount refuse a configuration that sets one.
// With every key absent the daemon is main's: the same configuration, the
// same serve path, no TCP listener and an admin socket on which "nfs" is
// an unknown operation. Defaults recorded under Paul's standing rule (fail
// closed, smallest scope, feature deferred):
//
//   - nfs_listen is one IP address and port on a private network (RFC 1918
//     or an IPv6 unique local address, no zone). The wildcard (0.0.0.0, ::),
//     loopback, link-local, multicast, 255.255.255.255, public addresses
//     and host names are refused. Whether the address is on a host-only
//     link, or is a subnet's network or broadcast address, is not checked:
//     keeping the port off the LAN is the operator's duty. The port is 1024-65535 and not
//     2049, so it never takes a host NFS server's port and needs no
//     privilege to bind.
//   - nfs_client is exactly one IP address of the same family on the same
//     kind of network, not the listen address; there is no list or prefix.
//   - client source ports must be reserved (below 1024), as a kernel
//     client uses; there is no key to relax it.
//   - nfs_logical_bytes is required: the budget comes only from
//     nfsbudget.New (4-128 MiB in whole MiB); there is no implicit budget.
//   - nfs_max_connections is 1-16, default 4 (nfsfront's default).
//   - nfs_ready_timeout_ms is 1 s to 24 h, default 2 min; only nfs-supervise uses it.
//   - nfs_unpinned_reads is false by default: then every first LOOKUP or READ
//     of a file journals a pin, as before task 3d5.
//   - nfs_restart_after_kill needs nfs_csi; nfs-supervise and nfs-serve under it use it.
//   - the NFS keys and all_origin exclude each other: the replicated path
//     serves no filesystem yet.
//
// The tests admit loopback addresses and unreserved client ports through
// the unexported testNFSLoopback and testNFSUnreservedPorts, which no
// configuration can set.

import (
	"fmt"
	"net/netip"

	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// defaultNFSMaxConnections is the connection limit without
// nfs_max_connections; maxNFSConnections the largest accepted.
const (
	defaultNFSMaxConnections = 4
	maxNFSConnections        = 16
	// nfsReservedPort is the standard NFS port, left to a host NFS server.
	nfsReservedPort = 2049
)

// Test-only admission (never decoded from a configuration file). Both
// default to false, so production fails closed: loopback refused and
// reserved client ports required. testNFSUnreservedPorts is effective only
// together with testNFSLoopback.
var (
	testNFSLoopback        bool
	testNFSUnreservedPorts bool
)

// nfsSettings is a validated NFS key set.
type nfsSettings struct {
	listen         netip.AddrPort
	client         netip.Addr
	budget         nfsbudget.Budget
	maxConnections int
	// unreservedPorts admits client ports of 1024 and above (tests only).
	unreservedPorts bool
	unpinnedReads   bool      // task 3d5
	binary          ownBinary // no key: nfs-serve fills it once the export answers
}

// hasNFSKey reports whether any NFS key is set.
func hasNFSKey(c Config) bool {
	return c.NFSListen != "" || c.NFSClient != "" || c.NFSLogicalBytes != 0 || c.NFSMaxConnections != 0 || c.NFSCSI != "" || len(c.NFSViews) != 0 || c.NFSReadyTimeoutMS != 0 || c.NFSRestartAfterKill || c.NFSUnpinnedReads || c.RemoveOldWorkspaces
}

// nfsSettingsOf validates the NFS keys: nil without any of them, an error
// for an incomplete or refused set.
func nfsSettingsOf(c Config) (*nfsSettings, error) {
	if !hasNFSKey(c) {
		return nil, nil
	}
	if c.AllOrigin {
		return nil, fmt.Errorf("the nfs keys and all_origin exclude each other")
	}
	if c.NFSListen == "" || c.NFSClient == "" || c.NFSLogicalBytes == 0 {
		return nil, fmt.Errorf("nfs_listen, nfs_client and nfs_logical_bytes go together")
	}
	if c.RemoveOldWorkspaces && c.Trim {
		return nil, fmt.Errorf("remove_old_workspaces and trim exclude each other: a start with trim leaves no workspace, and may need the one that is there")
	}
	listen, err := netip.ParseAddrPort(c.NFSListen)
	if err != nil {
		return nil, fmt.Errorf("nfs_listen must be an IP address and port: %q", c.NFSListen)
	}
	if err := hostOnly(listen.Addr()); err != nil {
		return nil, fmt.Errorf("nfs_listen %q: %w", c.NFSListen, err)
	}
	if p := listen.Port(); p < 1024 || p == nfsReservedPort {
		return nil, fmt.Errorf("nfs_listen port must be 1024-65535 and not %d: %d", nfsReservedPort, p)
	}
	client, err := netip.ParseAddr(c.NFSClient)
	if err != nil {
		return nil, fmt.Errorf("nfs_client must be one IP address: %q", c.NFSClient)
	}
	if err := hostOnly(client); err != nil {
		return nil, fmt.Errorf("nfs_client %q: %w", c.NFSClient, err)
	}
	if client == listen.Addr() || client.Is4() != listen.Addr().Is4() {
		return nil, fmt.Errorf("nfs_client must differ from the listen address and use its family")
	}
	budget, err := nfsbudget.New(c.NFSLogicalBytes)
	if err != nil {
		return nil, fmt.Errorf("nfs_logical_bytes: %w", err)
	}
	if err := checkCSIKey(c); err != nil {
		return nil, err
	}
	if ms := c.NFSReadyTimeoutMS; ms != 0 && (ms < 1000 || ms > 24*3600*1000) {
		return nil, fmt.Errorf("nfs_ready_timeout_ms out of range: %d", ms)
	}
	limit := c.NFSMaxConnections
	if limit == 0 {
		limit = defaultNFSMaxConnections
	}
	if limit < 1 || limit > maxNFSConnections {
		return nil, fmt.Errorf("nfs_max_connections must be 1-%d: %d", maxNFSConnections, c.NFSMaxConnections)
	}
	return &nfsSettings{listen: listen, client: client, budget: budget, maxConnections: limit, unreservedPorts: testNFSLoopback && testNFSUnreservedPorts, unpinnedReads: c.NFSUnpinnedReads}, nil
}

// hostOnly refuses an address that is not a plain private (RFC 1918 or
// unique local) address. It does not check that the address is on a
// host-only link. Only the tests admit loopback.
func hostOnly(a netip.Addr) error {
	switch {
	case !a.IsValid() || a.Zone() != "" || a.Is4In6():
		return fmt.Errorf("not a plain IP address")
	case a.IsUnspecified():
		return fmt.Errorf("the wildcard address is refused")
	case a.IsLoopback() && testNFSLoopback:
		return nil
	case a.IsLoopback():
		return fmt.Errorf("loopback is refused")
	case !a.IsPrivate():
		return fmt.Errorf("not a private (RFC 1918 or unique local) address")
	}
	return nil
}

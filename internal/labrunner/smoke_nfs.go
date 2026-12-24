package labrunner

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"git.buetow.org/homelabfs/internal/nodemount"
)

const (
	// smokeProtocol is the adapter protocol. v1 described the removed 9p path;
	// its requests and receipts are refused.
	smokeProtocol = "hfs-live-v2"
	// smokeExport is the only path the daemon exports (internal/nfsfront). The
	// port, not the path, tells one volume's export from another's.
	smokeExport = "/"
	// smokeFilesystem is the type of an NFSv3 mount; NFSv4 shows "nfs4".
	smokeFilesystem = "nfs"
	// smokeHostFilesystem names the HomelabFS daemon's own NFS front end, as
	// opposed to the host's NFS server over any directory.
	smokeHostFilesystem = "homelabfs-nfs"
)

// SmokeNFSMount is the observed mount of a smoke volume: what the guest's kernel
// lists and stats, beside what the daemon on the host says about its export.
// The driver judges these values itself; a check's name proves nothing.
type SmokeNFSMount struct {
	// From the one line of the guest's /proc/self/mountinfo at the guest mount.
	Type         string   `json:"type"`
	Source       string   `json:"source"`
	Root         string   `json:"root"`
	Device       string   `json:"device"` // major:minor
	Options      []string `json:"options"`
	SuperOptions []string `json:"super_options"`
	// From stat in the guest, of the mounted root and of the directory above it.
	RootDevice   string `json:"root_device"`
	ParentDevice string `json:"parent_device"`
	RootInode    uint64 `json:"root_inode"`
	// From the daemon that serves the volume, never from the guest.
	RootFileID   uint64 `json:"root_file_id"`
	DaemonListen string `json:"daemon_listen"`
}

// checkSmokeServer holds a plan's server and port to what nfs-serve accepts
// (internal/daemoncli, nfsSettingsOf): one private address and no standard port,
// so a plan can name neither a host's own NFS server nor a public one.
func checkSmokeServer(v SmokeVolume) error {
	a, err := netip.ParseAddr(v.NFSServer)
	if err != nil || a.String() != v.NFSServer || a.Zone() != "" || a.Is4In6() || !a.IsPrivate() {
		return fmt.Errorf("live NFS server must be one plain private IP address: %q", v.NFSServer)
	}
	if v.NFSPort < 1024 || v.NFSPort > 65535 || v.NFSPort == 2049 {
		return fmt.Errorf("live NFS port must be 1024-65535 and not 2049: %d", v.NFSPort)
	}
	return nil
}

// checkSmokeMount refuses every mount but the approved one: another server, port
// or path, another version, a soft mount or any other option than the deployed
// profile, a directory below the mount point, and a root that is not the one the
// daemon exports. v is from a validated plan.
func checkSmokeMount(v SmokeVolume, m *SmokeNFSMount) error {
	if m == nil {
		return errors.New("receipt has no observed NFS mount")
	}
	server, err := netip.ParseAddr(v.NFSServer)
	if err != nil {
		return err
	}
	if m.Type != smokeFilesystem || m.Source != nodemount.SourceOf(server) || m.Root != smokeExport {
		return fmt.Errorf("guest mount is %s of %q, root %q, not the approved NFS export", m.Type, m.Source, m.Root)
	}
	if err := nodemount.CheckGuestOptions(uint16(v.NFSPort), m.Options, m.SuperOptions); err != nil {
		return fmt.Errorf("guest NFS mount: %w", err)
	}
	if err := checkMountAddresses(v.NFSServer, m.SuperOptions); err != nil {
		return err
	}
	if m.DaemonListen != netip.AddrPortFrom(server, uint16(v.NFSPort)).String() {
		return fmt.Errorf("daemon listens on %q, not on the approved address", m.DaemonListen)
	}
	if m.Device == "" || m.RootDevice != m.Device || m.ParentDevice == "" || m.ParentDevice == m.Device {
		return fmt.Errorf("mounted root is on device %q, mountinfo says %q, the parent is on %q", m.RootDevice, m.Device, m.ParentDevice)
	}
	if m.RootFileID == 0 || m.RootInode != m.RootFileID {
		return fmt.Errorf("mounted root is inode %d, the daemon exports %d", m.RootInode, m.RootFileID)
	}
	return nil
}

// checkMountAddresses requires the addresses the kernel really uses for NFS and
// MOUNT calls: the source is only the text that mount was given. An option listed
// twice is refused, because two values cannot both be true.
func checkMountAddresses(server string, super []string) error {
	seen := map[string]string{}
	for _, o := range super {
		name, value, _ := strings.Cut(o, "=")
		if _, twice := seen[name]; twice {
			return fmt.Errorf("guest NFS mount lists %s twice: %v", name, super)
		}
		seen[name] = value
	}
	for _, name := range []string{"addr", "mountaddr"} {
		if seen[name] != server {
			return fmt.Errorf("guest NFS mount uses %s=%q, not the approved server", name, seen[name])
		}
	}
	return nil
}

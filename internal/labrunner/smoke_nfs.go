package labrunner

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"git.buetow.org/homelabfs/internal/guestmount"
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
	// SmokeHostFilesystem names the HomelabFS daemon's own NFS front end, as
	// opposed to the host's NFS server over any directory.
	SmokeHostFilesystem = "homelabfs-nfs"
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

// checkSmokeServer holds a plan's server, port, client and quota to what nfs-serve accepts
// (internal/daemoncli, nfsSettingsOf): one private address and no standard port,
// so a plan can name neither a host's own NFS server nor a public one. It refuses
// IPv6, which nfs-serve accepts: the kernel lists such a mount with proto=tcp6, and
// the option rule accepts only proto=tcp, so the run could never pass.
func checkSmokeServer(v SmokeVolume) error {
	a, err := netip.ParseAddr(v.NFSServer)
	if err != nil || a.String() != v.NFSServer || a.Zone() != "" || a.Is4In6() || !a.IsPrivate() {
		return fmt.Errorf("live NFS server must be one plain private IP address: %q", v.NFSServer)
	}
	if a.Is6() {
		return fmt.Errorf("live NFS server must be IPv4, the mount rule does not know IPv6: %q", v.NFSServer)
	}
	if v.NFSPort < 1024 || v.NFSPort > 65535 || v.NFSPort == 2049 {
		return fmt.Errorf("live NFS port must be 1024-65535 and not 2049: %d", v.NFSPort)
	}
	c, err := netip.ParseAddr(v.NFSClient)
	if err != nil || c.String() != v.NFSClient || !c.Is4() || !c.IsPrivate() || c == a {
		return fmt.Errorf("live NFS client must be the guest's plain private IPv4 address, not the server's: %q", v.NFSClient)
	}
	if v.Formation != nil {
		return nil // checkSmokeFormation knows the size
	}
	// As internal/nfsbudget, which links the whole service.
	if v.MaxBytes < 4<<20 || v.MaxBytes > 128<<20 || v.MaxBytes%(1<<20) != 0 {
		return fmt.Errorf("live volume must have 4-128 whole MiB: %d bytes", v.MaxBytes)
	}
	return nil
}

// CheckSmokeMount refuses a mount of another server, port, path or version, one
// that lacks an option of the deployed profile or has one that the node service's
// rule names as unwanted (soft among them), a directory below the mount point, and a
// root that is not the one the daemon exports. An option that the rule does not know,
// such as nconnect or fatal_neterrors, passes. v is from a validated plan.
func CheckSmokeMount(v SmokeVolume, m *SmokeNFSMount) error {
	if m == nil {
		return errors.New("receipt has no observed NFS mount")
	}
	if err := CheckSmokeMountTable(v, *m); err != nil {
		return err
	}
	server, err := netip.ParseAddr(v.NFSServer)
	if err != nil {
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

// CheckSmokeMountTable is the part of the mount check that needs only the guest's
// mount table: export, options and addresses. v is from a validated plan.
func CheckSmokeMountTable(v SmokeVolume, m SmokeNFSMount) error {
	server, err := netip.ParseAddr(v.NFSServer)
	if err != nil {
		return err
	}
	if m.Type != smokeFilesystem || m.Source != guestmount.SourceOf(server) || m.Root != smokeExport {
		return fmt.Errorf("guest mount is %s of %q, root %q, not the approved NFS export", m.Type, m.Source, m.Root)
	}
	if err := guestmount.CheckGuestOptions(uint16(v.NFSPort), m.Options, m.SuperOptions); err != nil {
		return fmt.Errorf("guest NFS mount: %w", err)
	}
	return checkMountAddresses(v.NFSServer, m.SuperOptions)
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

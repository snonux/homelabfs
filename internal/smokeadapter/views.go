package smokeadapter

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/guestmount"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// viewsBody prints the lines of every task's mount table that name the device $1 or the
// server $2, a line that reads "--", and the kernel's list of NFS superblocks. It chooses
// too much rather than too little; guestViews.judge looks closer.
const viewsBody = `cat /proc/[0-9]*/task/[0-9]*/mountinfo 2>/dev/null | grep -F -e " $1 " -e "addr=$2" -e " $2:" | sort -u; echo --; cat /proc/fs/nfsfs/volumes 2>/dev/null; :`

// guestViews are all ways in the guest to one export: mounts in any mount namespace, and
// superblocks, which outlast a mount that was detached or has writes left
// (docs/spec/CSI.md, "Proof that a view is gone").
type guestViews struct {
	Mounts      []string `json:"mounts"`
	Superblocks []string `json:"superblocks"`
	foreign     []string // those that are not the recorded mount or a copy of it
}

// views looks for every view of v's export. name tells the looks of one step apart.
func (t *Transport) views(ctx context.Context, name string, v labrunner.SmokeVolume, m made) (guestViews, error) {
	out, err := t.script(ctx, Guest, script{name: name, body: viewsBody, args: []string{m.Device, v.NFSServer}})
	if err != nil {
		return guestViews{}, err
	}
	s, err := readViews(out, v, m)
	if err != nil {
		return s, refused("%w", err)
	}
	return s, nil
}

// readViews takes an NFS mount for one of v's export if it has the recorded device, whatever
// its root is, or if it is from the server's address and does not show another port. A mount
// of another type is none: the kernel gives the device number of a mount that is gone to the
// next one, often within seconds.
func readViews(out string, v labrunner.SmokeVolume, m made) (guestViews, error) {
	var s guestViews
	table, rows, ok := strings.Cut("\n"+out, "\n--\n")
	if !ok {
		return s, fmt.Errorf("the guest's mounts are cut: %.200q", out)
	}
	if table = strings.TrimPrefix(table, "\n"); table != "" {
		table += "\n"
	}
	entries, err := guestmount.ParseMountinfo(table)
	if err != nil {
		return s, err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.FSType, "nfs") || e.Device != m.Device && !fromServer(e, v) {
			continue
		}
		seen := fmt.Sprintf("%d %s %s at %s from %s", e.ID, e.Device, e.Root, e.Target, e.Source)
		s.Mounts = append(s.Mounts, seen)
		// The guest's services with a mount namespace of their own get a copy of each new
		// mount, with another ID at the same place. It goes when the mount goes.
		if e.Device != m.Device || e.Root != "/" || e.Target != v.GuestMount || e.Source != m.Source {
			s.foreign = append(s.foreign, "mount "+seen)
		}
	}
	return s, s.superblocks(rows, v, m)
}

// fromServer is for an NFS mount.
func fromServer(e guestmount.Entry, v labrunner.SmokeVolume) bool {
	port := slices.IndexFunc(e.SBOptions, func(o string) bool { return strings.HasPrefix(o, "port=") })
	if port >= 0 && e.SBOptions[port] != fmt.Sprintf("port=%d", v.NFSPort) {
		return false
	}
	return slices.Contains(e.SBOptions, "addr="+v.NFSServer) || strings.HasPrefix(e.Source, v.NFSServer+":")
}

// superblocks reads /proc/fs/nfsfs/volumes. No rows at all means that there is no NFS
// client.
func (s *guestViews) superblocks(rows string, v labrunner.SmokeVolume, m made) error {
	if rows == "" {
		return nil
	}
	server, err := netip.ParseAddr(v.NFSServer)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(rows, "\n"), "\n")
	if f := strings.Fields(lines[0]); len(f) < 4 || !slices.Equal(f[:4], []string{"NV", "SERVER", "PORT", "DEV"}) {
		return fmt.Errorf("unknown header of the NFS superblocks: %.200q", lines[0])
	}
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < 4 {
			return fmt.Errorf("malformed NFS superblock: %.200q", line)
		}
		port, err := strconv.ParseUint(f[2], 16, 16)
		if err != nil {
			return fmt.Errorf("malformed NFS superblock: %.200q", line)
		}
		if f[3] != m.Device && (f[1] != hex.EncodeToString(server.AsSlice()) || int(port) != v.NFSPort) {
			continue
		}
		s.Superblocks = append(s.Superblocks, f[3])
		if f[3] != m.Device {
			s.foreign = append(s.foreign, "NFS superblock "+f[3])
		}
	}
	return nil
}

// only says why there is more than the recorded mount and its copies, or nothing. The
// recorded one must be among them: a look that misses it proves nothing afterwards either.
func (s guestViews) only() error {
	if len(s.Mounts) == 0 || len(s.Superblocks) == 0 {
		return refused("the look at all namespaces does not find the recorded mount: %d mounts, %d superblocks", len(s.Mounts), len(s.Superblocks))
	}
	if len(s.foreign) != 0 {
		return refused("the export has another view that create did not make: %.700q", s.foreign)
	}
	return nil
}

// gone says which views are left, or nothing.
func (s guestViews) gone() error {
	if len(s.Mounts)+len(s.Superblocks) != 0 {
		return refused("the guest still has views of the export: mounts %.500q, superblocks %.200q", s.Mounts, s.Superblocks)
	}
	return nil
}

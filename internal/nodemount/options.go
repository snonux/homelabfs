package nodemount

// What a guest mount must look like. Nothing here touches a mount, so it builds
// everywhere: the Stage 2 smoke driver (internal/labrunner) judges a recorded
// mount by the same rule as the Manager, also on FreeBSD.

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// fixedOptions are the mount options of docs/spec/CSI.md "Mount options"
// without the ports. The last two are the profile NFS6 measured
// (docs/NFS6-result.md): another client's change shows after about 1 s.
var fixedOptions = []string{"vers=3", "proto=tcp", "mountproto=tcp", "nolock", "hard", "timeo=600", "retrans=2",
	"actimeo=1", "lookupcache=positive"}

// shown is how the kernel lists a requested option in mountinfo.
func shown(o string) []string {
	if v, ok := strings.CutPrefix(o, "actimeo="); ok {
		return []string{"acregmin=" + v, "acregmax=" + v, "acdirmin=" + v, "acdirmax=" + v}
	}
	if o == "lookupcache=positive" {
		return []string{"lookupcache=pos"}
	}
	return []string{o}
}

// unwanted are options that change what the mount promises. The kernel shows
// each of them only if it is set. checkOptions refuses every one that is not
// exactly what was asked for, so a second, different value is refused too.
var unwanted = []string{"soft", "softerr", "softreval", "noac", "nocto", "lookupcache", "acregmin", "acregmax",
	"acdirmin", "acdirmax", "noresvport", "fsc", "nosharecache"}

// noPrivilege are the options of every mount, the binds included: the volume is
// mounted in the guest's root namespace, where a pod's setuid file or device node
// must mean nothing. The kernel keeps them for each mount, as it does ro.
var noPrivilege = []string{"nosuid", "nodev"}

// withPorts puts the export's port before opts.
func withPorts(port uint16, opts []string) []string {
	return append([]string{fmt.Sprintf("port=%d", port), fmt.Sprintf("mountport=%d", port)}, opts...)
}

// optionFault says how a mount's options differ from the requested ones, "" if
// they do not. access is "ro" or "rw"; superAccess is the same for the
// superblock, "" if that is not judged.
func optionFault(requested []string, access, superAccess string, options, super []string) string {
	for _, o := range append([]string{access}, noPrivilege...) {
		if !slices.Contains(options, o) {
			return fmt.Sprintf("mounted without %s: %v", o, options)
		}
	}
	if superAccess != "" && !slices.Contains(super, superAccess) {
		return fmt.Sprintf("superblock without %s: %v", superAccess, super)
	}
	var expected []string
	for _, o := range requested {
		expected = append(expected, shown(o)...)
	}
	for _, o := range expected {
		if !slices.Contains(super, o) {
			return fmt.Sprintf("mounted without %s: %v", o, super)
		}
	}
	for _, o := range super {
		name, _, _ := strings.Cut(o, "=")
		if slices.Contains(unwanted, name) && !slices.Contains(expected, o) {
			return fmt.Sprintf("mounted with %s: %v", o, super)
		}
	}
	return ""
}

// CheckGuestOptions returns an error unless a writable guest mount has exactly
// the options that a Manager asks for and accepts. options and super are the
// per-mount and the superblock options of one mountinfo line.
func CheckGuestOptions(port uint16, options, super []string) error {
	if fault := optionFault(withPorts(port, fixedOptions), "rw", "rw", options, super); fault != "" {
		return errors.New(fault)
	}
	return nil
}

// SourceOf is the source that a mount of server's export has.
func SourceOf(server netip.Addr) string { return sourceOf(server) }

func sourceOf(server netip.Addr) string {
	if server.Is6() {
		return "[" + server.String() + "]:/"
	}
	return server.String() + ":/"
}

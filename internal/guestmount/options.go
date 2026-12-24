// Package guestmount says what a guest's NFS mount must look like. It only judges
// text and can touch no mount, so everybody may link it: the Stage 2 smoke driver
// (internal/labrunner) judges a recorded mount by the same rule as the Manager of
// internal/nodemount, also on FreeBSD. nodemount, which mounts, belongs to the CSI
// driver alone (csidriver.TestNoCommandLinksTheDriver).
package guestmount

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// FixedOptions are the mount options of docs/spec/CSI.md "Mount options"
// without the ports. The last two are the profile NFS6 measured
// (docs/NFS6-result.md): another client's change shows after about 1 s.
var FixedOptions = []string{"vers=3", "proto=tcp", "mountproto=tcp", "nolock", "hard", "timeo=600", "retrans=2",
	"actimeo=1", "lookupcache=positive"}

// Shown is how the kernel lists a requested option in mountinfo.
func Shown(o string) []string {
	if v, ok := strings.CutPrefix(o, "actimeo="); ok {
		return []string{"acregmin=" + v, "acregmax=" + v, "acdirmin=" + v, "acdirmax=" + v}
	}
	if o == "lookupcache=positive" {
		return []string{"lookupcache=pos"}
	}
	return []string{o}
}

// Unwanted are the options that change what the mount promises. The kernel shows
// each of them only if it is set. checkOptions refuses every one that is not
// exactly what was asked for, so a second, different value is refused too.
var Unwanted = []string{"soft", "softerr", "softreval", "noac", "nocto", "lookupcache", "acregmin", "acregmax",
	"acdirmin", "acdirmax", "noresvport", "fsc", "nosharecache"}

// NoPrivilege are the options of every mount, the binds included: the volume is
// mounted in the guest's root namespace, where a pod's setuid file or device node
// must mean nothing. The kernel keeps them for each mount, as it does ro.
var NoPrivilege = []string{"nosuid", "nodev"}

// WithPorts puts the export's port before opts.
func WithPorts(port uint16, opts []string) []string {
	return append([]string{fmt.Sprintf("port=%d", port), fmt.Sprintf("mountport=%d", port)}, opts...)
}

// OptionFault says how a mount's options differ from the requested ones, "" if
// they do not. access is "ro" or "rw"; superAccess is the same for the
// superblock, "" if that is not judged.
func OptionFault(requested []string, access, superAccess string, options, super []string) string {
	for _, o := range append([]string{access}, NoPrivilege...) {
		if !slices.Contains(options, o) {
			return fmt.Sprintf("mounted without %s: %v", o, options)
		}
	}
	if superAccess != "" && !slices.Contains(super, superAccess) {
		return fmt.Sprintf("superblock without %s: %v", superAccess, super)
	}
	var expected []string
	for _, o := range requested {
		expected = append(expected, Shown(o)...)
	}
	for _, o := range expected {
		if !slices.Contains(super, o) {
			return fmt.Sprintf("mounted without %s: %v", o, super)
		}
	}
	for _, o := range super {
		name, _, _ := strings.Cut(o, "=")
		if slices.Contains(Unwanted, name) && !slices.Contains(expected, o) {
			return fmt.Sprintf("mounted with %s: %v", o, super)
		}
	}
	return ""
}

// CheckGuestOptions returns an error unless a writable guest mount has exactly
// the options that a Manager asks for and accepts. options and super are the
// per-mount and the superblock options of one mountinfo line.
func CheckGuestOptions(port uint16, options, super []string) error {
	if fault := OptionFault(WithPorts(port, FixedOptions), "rw", "rw", options, super); fault != "" {
		return errors.New(fault)
	}
	return nil
}

// SourceOf is the source that a mount of server's export has.
func SourceOf(server netip.Addr) string {
	if server.Is6() {
		return "[" + server.String() + "]:/"
	}
	return server.String() + ":/"
}

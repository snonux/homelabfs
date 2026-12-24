package guestmount

// Reading a mountinfo table. Nothing here touches a mount, so it builds everywhere, and
// this package links nothing: the CSI node service (internal/nodemount) reads its own
// guest's table with it, and the Stage 2 smoke adapter a guest's table on the controller.

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Entry is one line of a mountinfo file.
type Entry struct {
	ID        int
	Parent    int    // ID of the mount that this one is on
	Device    string // major:minor
	Root      string
	Target    string
	Options   []string // per mount
	FSType    string
	Source    string
	SBOptions []string // per superblock
}

// ParseMountinfo reads a whole table; one line that it does not understand refuses it.
func ParseMountinfo(raw string) ([]Entry, error) {
	var out []Entry
	for line := range strings.Lines(raw) {
		line = strings.TrimSuffix(line, "\n")
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Split(left, " "), strings.Split(right, " ")
		if !ok || len(l) < 6 || len(r) < 3 {
			return nil, fmt.Errorf("malformed mountinfo line %q", line)
		}
		id, err := strconv.Atoi(l[0])
		if err != nil {
			return nil, fmt.Errorf("malformed mountinfo line %q", line)
		}
		parent, err := strconv.Atoi(l[1])
		if err != nil {
			return nil, fmt.Errorf("malformed mountinfo line %q", line)
		}
		out = append(out, Entry{ID: id, Parent: parent, Device: l[2], Root: unescape(l[3]), Target: unescape(l[4]),
			Options: strings.Split(l[5], ","), FSType: r[0], Source: unescape(r[1]), SBOptions: strings.Split(r[2], ",")})
	}
	return out, nil
}

// unescape undoes the kernel's octal escapes (space, tab, newline, backslash, #).
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// GuestMount is one line of a guest's mountinfo.
type GuestMount struct {
	ID           int
	Device       string // major:minor
	Root         string
	Type         string
	Source       string
	Options      []string // per mount
	SuperOptions []string // per superblock
	// Hidden is true if the path leads elsewhere, because another mount is over this one
	// or over a directory above it.
	Hidden bool
}

// MountsAt returns every mount that a mountinfo table lists at target, a clean
// absolute path, in the table's order. More than one means that they are stacked.
func MountsAt(table, target string) ([]GuestMount, error) {
	entries, err := ParseMountinfo(table)
	if err != nil {
		return nil, err
	}
	end, ok := leadsTo(entries, target)
	var out []GuestMount
	for _, e := range entries {
		if e.Target == target {
			out = append(out, GuestMount{ID: e.ID, Device: e.Device, Root: e.Root, Type: e.FSType, Source: e.Source, Options: e.Options, SuperOptions: e.SBOptions, Hidden: !ok || e.ID != end})
		}
	}
	return out, nil
}

// leadsTo is the ID of the mount that a walk down target ends in, as the kernel walks: at
// each directory it goes on to the mount whose parent is the present one, as long as there
// is one. The order of the table plays no part: a moved mount keeps its ID and its line.
// It is false if the table does not have exactly one way to go.
func leadsTo(entries []Entry, target string) (int, bool) {
	listed := map[int]bool{}
	on := map[string]map[int][]int{} // by directory: the mounts on each parent
	for _, e := range entries {
		listed[e.ID] = true
	}
	var first []int
	for _, e := range entries {
		if e.Target == "/" && (!listed[e.Parent] || e.Parent == e.ID) {
			first = append(first, e.ID) // the root of the walk is on no other mount here
			continue
		}
		if on[e.Target] == nil {
			on[e.Target] = map[int][]int{}
		}
		on[e.Target][e.Parent] = append(on[e.Target][e.Parent], e.ID)
	}
	if len(first) != 1 || path.Clean(target) != target || target[0] != '/' {
		return 0, false
	}
	dirs := []string{"/"}
	for i, c := range target {
		if c == '/' && i > 0 {
			dirs = append(dirs, target[:i])
		}
	}
	if target != "/" {
		dirs = append(dirs, target)
	}
	at := first[0]
	for _, dir := range dirs {
		for steps := 0; len(on[dir][at]) != 0; steps++ {
			if len(on[dir][at]) > 1 || steps > len(entries) {
				return 0, false
			}
			at = on[dir][at][0]
		}
	}
	return at, true
}

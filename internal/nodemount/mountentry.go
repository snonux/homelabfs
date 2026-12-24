package nodemount

// Reading a mountinfo table. Nothing here touches a mount, so it builds everywhere:
// the Stage 2 smoke adapter reads a guest's table on the controller.

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

// mountEntry is one line of a mountinfo file.
type mountEntry struct {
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

func parseMountinfo(raw string) ([]mountEntry, error) {
	var out []mountEntry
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
		out = append(out, mountEntry{ID: id, Parent: parent, Device: l[2], Root: unescape(l[3]), Target: unescape(l[4]),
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

// MountsAt returns every mount that a mountinfo table lists at target, in the
// table's order. More than one means that they are stacked.
func MountsAt(table, target string) ([]GuestMount, error) {
	entries, err := parseMountinfo(table)
	if err != nil {
		return nil, err
	}
	var out []GuestMount
	for _, e := range entries {
		if e.Target == target {
			out = append(out, GuestMount{ID: e.ID, Device: e.Device, Root: e.Root, Type: e.FSType, Source: e.Source, Options: e.Options, SuperOptions: e.SBOptions, Hidden: hidden(entries, e)})
		}
	}
	return out, nil
}

// hidden reports whether a walk along e's path ends in another mount than e. Upwards from
// e, the last mount over the nearest directory above must each time be the one that the
// mount below it is on.
func hidden(entries []mountEntry, e mountEntry) bool {
	if top, ok := topAt(entries, e.Target); !ok || top.ID != e.ID {
		return true
	}
	for range entries { // more steps than mounts would be a loop
		if e.Target == "/" {
			return false
		}
		if i := slices.IndexFunc(entries, func(o mountEntry) bool { return o.ID == e.Parent && o.Target == e.Target }); i >= 0 {
			e = entries[i] // e is stacked on it; the way to it is the same
			continue
		}
		above, ok := mountEntry{}, false
		for dir := path.Dir(e.Target); !ok; dir = path.Dir(dir) {
			if above, ok = topAt(entries, dir); !ok && (dir == "/" || dir == ".") {
				return true
			}
		}
		if above.ID != e.Parent {
			return true
		}
		e = above
	}
	return true
}

// topAt is the last mount of the table at target.
func topAt(entries []mountEntry, target string) (mountEntry, bool) {
	for _, e := range slices.Backward(entries) {
		if e.Target == target {
			return e, true
		}
	}
	return mountEntry{}, false
}

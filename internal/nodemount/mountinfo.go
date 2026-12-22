//go:build linux

package nodemount

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// mountEntry is one line of a mountinfo file.
type mountEntry struct {
	ID        int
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
		out = append(out, mountEntry{ID: id, Device: l[2], Root: unescape(l[3]), Target: unescape(l[4]),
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

// option returns the value of key in opts ("" for a bare flag).
func option(opts []string, key string) (string, bool) {
	for _, o := range opts {
		if k, v, _ := strings.Cut(o, "="); k == key {
			return v, true
		}
	}
	return "", false
}

// ofExport reports whether e is a mount of source and port. Every view of one
// host has the same source, so the port tells views apart. An entry that shows
// no port counts as a match (fail closed).
func (e mountEntry) ofExport(source string, port uint16) bool {
	p, shown := option(e.SBOptions, "port")
	return e.Source == source && (!shown || p == strconv.Itoa(int(port)))
}

func at(entries []mountEntry, target string) []mountEntry {
	var out []mountEntry
	for _, e := range entries {
		if e.Target == target {
			out = append(out, e)
		}
	}
	return out
}

func readMounts(path string) ([]mountEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseMountinfo(string(raw))
}

// gone reports errors that mean that a task ended while it was being read. A
// zombie has no mount namespace: its mountinfo answers EINVAL.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) || errors.Is(err, unix.EINVAL)
}

// allMounts reads the mount table of every task under proc. Threads count: each
// can have its own namespace. Tasks with the same namespace and the same root
// directory see the same table, so it is read once. Any error but a vanished
// task fails the scan: a table that cannot be read is not proof of absence.
func allMounts(proc string) ([]mountEntry, error) {
	pids, err := os.ReadDir(proc)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []mountEntry
	for _, p := range pids {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		tasks, err := os.ReadDir(filepath.Join(proc, p.Name(), "task"))
		if gone(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			dir := filepath.Join(proc, p.Name(), "task", t.Name())
			entries, err := taskMounts(dir, seen)
			if gone(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("mount namespace of task %s: %w", t.Name(), err)
			}
			out = append(out, entries...)
		}
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("no mount namespace is readable under %s", proc)
	}
	return out, nil
}

func taskMounts(dir string, seen map[string]bool) ([]mountEntry, error) {
	ns, err := os.Readlink(filepath.Join(dir, "ns/mnt"))
	if err != nil {
		return nil, err
	}
	root, err := os.Readlink(filepath.Join(dir, "root"))
	if err != nil {
		return nil, err
	}
	key := ns + "\x00" + root
	if seen[key] {
		return nil, nil
	}
	entries, err := readMounts(filepath.Join(dir, "mountinfo"))
	if err != nil {
		return nil, err
	}
	seen[key] = true
	return entries, nil
}

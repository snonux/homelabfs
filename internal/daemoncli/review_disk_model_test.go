//go:build linux

package daemoncli

import (
	"bufio"
	"encoding/hex"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A model of a disk that is fed with the system calls of the real daemon, as strace saw them, and knows what of
// it a power cut may take: a file has the bytes of its last sync, a directory the names of its last sync.

type inode struct {
	dir       bool
	now, safe map[string]*inode // of a directory: the names, and those of the last sync
	data      []byte
	disk      []byte // of a file: the bytes of the last sync
}

func newInode(dir bool) *inode {
	return &inode{dir: dir, now: map[string]*inode{}, safe: map[string]*inode{}}
}

// diskModel is the directory base.
type diskModel struct {
	base string
	root *inode
}

// modelOf is the directory as it is, all of it durable.
func modelOf(t *testing.T, base string) *diskModel {
	t.Helper()
	var read func(string) *inode
	read = func(name string) *inode {
		n := newInode(true)
		entries, err := os.ReadDir(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			child, p := newInode(false), filepath.Join(name, e.Name())
			if e.IsDir() {
				child = read(p)
			} else if child.data, err = os.ReadFile(p); err != nil {
				t.Fatal(err)
			}
			child.disk = slices.Clone(child.data)
			n.now[e.Name()], n.safe[e.Name()] = child, child
		}
		return n
	}
	return &diskModel{base, read(base)}
}

// find gives the parent, the name and the inode of p; nil for a path that is not below base or not there.
func (m *diskModel) find(p string) (parent *inode, name string, n *inode) {
	rel, ok := strings.CutPrefix(p, m.base)
	if !ok {
		return nil, "", nil
	}
	n = m.root
	for _, part := range strings.Split(strings.Trim(rel, "/"), "/") {
		if part == "" || part == "." {
			continue
		}
		if n == nil {
			return nil, "", nil
		}
		parent, name = n, part
		n = n.now[part]
	}
	return parent, name, n
}

// cutLoss is what a cut does to the names and the bytes that were not synced.
type cutLoss struct{ names, bytes int }

const (
	lost = iota
	kept
	mixed
)

// write makes the disk that a cut leaves. Below source, the journal and the reservations, the bytes are not mixed: a
// torn frame is a matter of repair-tail.
func (m *diskModel) write(t *testing.T, to string, how cutLoss, r *rand.Rand) {
	t.Helper()
	var put func(*inode, string, bool)
	put = func(n *inode, name string, journal bool) {
		if !n.dir {
			if err := os.WriteFile(name, n.left(how.bytes, journal, r), 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.Mkdir(name, 0o700); err != nil {
			t.Fatal(err)
		}
		names := n.safe
		if how.names == kept || how.names == mixed && r.IntN(2) == 0 { // a rename happened or did not
			names = n.now
		}
		sorted := make([]string, 0, len(names))
		for e := range names {
			sorted = append(sorted, e)
		}
		slices.Sort(sorted)
		for _, e := range sorted {
			put(names[e], filepath.Join(name, e), journal || e == "source" || e == "reservations")
		}
	}
	put(m.root, to, false)
}

func (n *inode) left(bytes int, journal bool, r *rand.Rand) []byte {
	switch {
	case bytes == kept, journal && bytes == mixed && r.IntN(2) == 0:
		return n.data
	case bytes == lost, journal:
		return n.disk
	}
	size := len(n.disk)
	if r.IntN(2) == 0 {
		size = len(n.data)
	}
	out := make([]byte, size)
	copy(out, n.disk)
	for at := 0; at < size; at += 4096 {
		if r.IntN(2) == 0 && at < len(n.data) {
			copy(out[at:min(at+4096, size)], n.data[at:])
		}
	}
	return out
}

// call is one system call. begun is what it changes when it begins, done when it has ended.
type call struct {
	pid, name, args, result string
}

var (
	callLine   = regexp.MustCompile(`^(\d+) +([a-z0-9_]+)\((.*)\) += (.*)$`)
	callBegins = regexp.MustCompile(`^(\d+) +([a-z0-9_]+)\((.*) <unfinished \.\.\.>$`)
	callEnds   = regexp.MustCompile(`^(\d+) +<\.\.\. ([a-z0-9_]+) resumed>(.*)\) += (.*)$`)
	hexBytes   = regexp.MustCompile(`(?:\\x[0-9a-f]{2})+`)
)

// replayTrace feeds the calls of a trace to m, in the order in which they ended. After each that changed or synced something,
// changed is called; said gets what the daemon wrote to its standard output.
func (m *diskModel) replayTrace(t *testing.T, trace string, changed func(call), said func(string)) {
	t.Helper()
	f, err := os.Open(trace)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	lines, open := bufio.NewReader(f), map[string]string{}
	synced := map[string]func(){}
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			break
		}
		line = strings.TrimSuffix(line, "\n")
		var c call
		if x := callBegins.FindStringSubmatch(line); x != nil {
			open[x[1]] = x[3]
			synced[x[1]] = m.sync(call{name: x[2], args: x[3]}) // what is written after this moment is not covered
			continue
		} else if x := callEnds.FindStringSubmatch(line); x != nil {
			c = call{x[1], x[2], open[x[1]] + x[3], x[4]}
		} else if x := callLine.FindStringSubmatch(line); x != nil {
			c = call{x[1], x[2], x[3], x[4]}
			synced[c.pid] = m.sync(c)
		} else {
			continue
		}
		if strings.HasPrefix(c.result, "-1") {
			continue
		}
		if c.name == "write" && strings.HasPrefix(c.args, "1<") {
			said(string(c.bytes(t)))
			continue
		}
		if end := synced[c.pid]; end != nil {
			end()
			changed(c)
		} else if m.change(t, c) {
			changed(c)
		}
	}
}

func unhex(s string) string {
	return hexBytes.ReplaceAllStringFunc(s, func(x string) string {
		raw, _ := hex.DecodeString(strings.ReplaceAll(x, `\x`, ""))
		return string(raw)
	})
}

var fdPath = regexp.MustCompile(`<([^>]*)>`)

// path is that of the descriptor at the beginning of the i-th argument, joined with the name after it if there is one.
func (c call) paths() (all []string) {
	args := strings.Split(c.args, ", ")
	for i, a := range args {
		x := fdPath.FindStringSubmatch(a)
		if x == nil {
			continue
		}
		p := unhex(x[1])
		if i+1 < len(args) && strings.HasPrefix(args[i+1], `"`) {
			if name := unhex(strings.Trim(args[i+1], `"`)); filepath.IsAbs(name) {
				p = name
			} else {
				p = filepath.Join(p, name)
			}
		}
		all = append(all, p)
	}
	return all
}

func (c call) bytes(t *testing.T) []byte {
	t.Helper()
	i, j := strings.Index(c.args, `"`), strings.LastIndex(c.args, `"`)
	raw, err := hex.DecodeString(strings.ReplaceAll(c.args[i+1:j], `\x`, ""))
	if err != nil || strings.Contains(c.args[j:], "...") {
		t.Fatalf("%s: %v", c.name, err)
	}
	return raw
}

// sync is what a sync that begins now makes durable; nil for another call.
func (m *diskModel) sync(c call) func() {
	if c.name != "fsync" && c.name != "fdatasync" {
		return nil
	}
	_, _, n := m.find(unhex(fdPath.FindStringSubmatch(c.args)[1]))
	if n == nil {
		return nil
	}
	if n.dir {
		names := map[string]*inode{}
		for k, v := range n.now {
			names[k] = v
		}
		return func() { n.safe = names }
	}
	data := slices.Clone(n.data)
	return func() { n.disk = data }
}

func (m *diskModel) change(t *testing.T, c call) bool {
	t.Helper()
	if c.name == "openat" && !strings.Contains(c.args, "O_CREAT") && !strings.Contains(c.args, "O_TRUNC") {
		return false
	}
	paths := []string{}
	if c.name == "pwrite64" || c.name == "write" || c.name == "ftruncate" {
		paths = append(paths, unhex(fdPath.FindStringSubmatch(c.args + "<>")[1]))
	} else {
		paths = c.paths()
	}
	if len(paths) == 0 {
		return false
	}
	parent, name, n := m.find(paths[0])
	if parent == nil {
		return false
	}
	switch c.name {
	case "openat":
		if n != nil {
			if strings.Contains(c.args, "O_TRUNC") {
				t.Fatal("O_TRUNC of a file that is there")
			}
			return false
		}
		parent.now[name] = newInode(false)
	case "mkdirat":
		parent.now[name] = newInode(true)
	case "unlinkat":
		delete(parent.now, name)
	case "renameat", "renameat2":
		toParent, toName, _ := m.find(paths[1])
		delete(parent.now, name)
		toParent.now[toName] = n
	case "pwrite64":
		n.writeAt(c.bytes(t), number(t, c.args[strings.LastIndex(c.args, ", ")+2:]))
	case "write": // only of files that are written once, from their beginning to their end
		n.writeAt(c.bytes(t), len(n.data))
	case "ftruncate":
		n.truncate(number(t, c.args[strings.LastIndex(c.args, ", ")+2:]))
	default:
		t.Fatalf("the model has no %s of %s", c.name, paths[0])
	}
	return true
}

func number(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (n *inode) truncate(size int) {
	data := make([]byte, size)
	copy(data, n.data)
	n.data = data
}

func (n *inode) writeAt(p []byte, at int) {
	if at+len(p) > len(n.data) {
		n.truncate(at + len(p))
	} else {
		n.data = slices.Clone(n.data) // a sync may hold the old one
	}
	copy(n.data[at:], p)
}

// requireEqual compares the model at the end of a trace with the real directory: else it says nothing about it.
func (m *diskModel) requireEqual(t *testing.T) {
	t.Helper()
	var compare func(*inode, string)
	compare = func(n *inode, name string) {
		if !n.dir {
			raw, err := os.ReadFile(name)
			if err != nil || string(raw) != string(n.data) {
				t.Fatalf("the model differs in %s: %d and %d bytes, %v", name, len(raw), len(n.data), err)
			}
			return
		}
		entries, err := os.ReadDir(name)
		if err != nil || len(entries) != len(n.now) {
			t.Fatalf("the model has other names in %s: %d and %d, %v", name, len(entries), len(n.now), err)
		}
		for _, e := range entries {
			if n.now[e.Name()] == nil {
				t.Fatalf("the model does not have %s in %s", e.Name(), name)
			}
			compare(n.now[e.Name()], filepath.Join(name, e.Name()))
		}
	}
	compare(m.root, m.base)
}

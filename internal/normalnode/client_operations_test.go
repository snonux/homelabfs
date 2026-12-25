package normalnode

import (
	"bytes"
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Task tg5, slice 1: MKDIR, SYMLINK, LINK, TRUNCATE and SETATTR of C's and B's
// clients. The same over sockets is in daemoncli (clientio_operations_test.go).

// callsAs runs command at node i as cred and returns its result, or the refusal
// of Dispatch as one.
func (c *clientWorld) callsAs(i int, cred fsapi.Cred, command fsapi.Command) fsapi.Result {
	c.t.Helper()
	command.Mount = cmp.Or(command.Mount, c.authority.Volumes[0].Volume)
	r := fsapi.NewRequest(cred)
	if err := c.clients[i].Dispatch(c.t.Context(), r, command); err != nil {
		return failed(err)
	}
	_ = c.code(r) // it waits, with a bound
	result, err := r.Completion().Wait(c.t.Context())
	if err != nil {
		c.t.Error(err)
	}
	return result
}

func ptr[T any](v T) *T { return &v }

// Every errno that A's planner has for these operations reaches the client, takes no
// slot and leaves the path open. What this path does not carry is refused by name
// before anything is sent.
func TestClientOperationErrors(t *testing.T) {
	c := newLedgerWorld(t, 9700, 64)
	volume := c.authority.Volumes[0].Volume
	root, user := c.rootOf(roleC), fsapi.Cred{UID: 1000, GID: 1000}
	file, dir := c.file(roleC, "file"), c.done(roleC, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "dir", Mode: 0o755}).Attr.Object
	link := c.done(roleC, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "link", Data: []byte("file")}).Attr.Object
	absent := fsapi.ObjectID{Home: volume, Allocation: sim.UUID(1, "absent")}
	foreign := fsapi.ObjectID{Home: sim.UUID(1, "another volume"), Allocation: sim.UUID(1, "x")}
	now := &fsapi.Timestamp{Seconds: 5}
	long := strings.Repeat("n", 256)
	c.net.settle()
	slots := c.published()

	mkdir := fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "new", Mode: 0o755}
	symlink := fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "new", Data: []byte("text")}
	hard := fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: volume, NewName: "new"}
	truncate := fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1}
	setattr := func(object fsapi.ObjectID, a fsapi.Attributes) fsapi.Command {
		return fsapi.Command{Operation: fsapi.Setattr, Object: object, Attributes: a}
	}
	with := func(command fsapi.Command, edit func(*fsapi.Command)) fsapi.Command {
		edit(&command)
		return command
	}
	mode := fsapi.Attributes{Mode: ptr(uint16(0o600))}
	for _, x := range []struct {
		what    string
		sent    bool // A refuses it
		cred    fsapi.Cred
		command fsapi.Command
		want    fsapi.Errno
	}{
		{"mkdir of a name that exists", true, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Name = "file" }), fsapi.Exists},
		{"mkdir in no directory", true, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Parent = absent }), fsapi.NotFound},
		{"mkdir in a file", true, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Parent = file }), fsapi.NotDirectory},
		{"mkdir without permission", true, user, mkdir, fsapi.Permission},
		{"mkdir of a reserved name", true, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Name = ".homelabfs-control-v1" }), fsapi.Invalid},
		{"mkdir of a dot", false, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Name = "." }), fsapi.Invalid},
		{"mkdir of a long name", false, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Name = long }), fsapi.NameTooLong},
		{"mkdir with a wrong mode", false, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Mode = 0o10000 }), fsapi.Invalid},
		{"mkdir on another volume", false, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Parent = foreign }), fsapi.Unsupported},

		{"symlink of a name that exists", true, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Name = "dir" }), fsapi.Exists},
		{"symlink in no directory", true, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Parent = absent }), fsapi.NotFound},
		{"symlink in a file", true, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Parent = file }), fsapi.NotDirectory},
		{"symlink without permission", true, user, symlink, fsapi.Permission},
		{"symlink to nothing", false, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Data = nil }), fsapi.Invalid},
		{"symlink with a long text", false, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Data = bytes.Repeat([]byte("t"), 4097) }), fsapi.Invalid},
		{"symlink with a zero byte", false, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Data = []byte("a\x00") }), fsapi.Invalid},
		{"symlink with a long name", false, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Name = long }), fsapi.NameTooLong},
		{"symlink with a mode", false, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Mode = 0o777 }), fsapi.Unsupported},
		{"symlink on another volume", false, fsapi.Cred{}, with(symlink, func(c *fsapi.Command) { c.Parent = foreign }), fsapi.Unsupported},

		{"link to a name that exists", true, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.NewName = "link" }), fsapi.Exists},
		{"link of nothing", true, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Object = absent }), fsapi.NotFound},
		{"link in no directory", true, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Destination = absent }), fsapi.NotFound},
		{"link in a file", true, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Destination = file }), fsapi.NotDirectory},
		{"link of a directory", true, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Object = dir }), fsapi.Unsupported},
		{"link of a symlink", true, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Object = link }), fsapi.Unsupported},
		{"link without permission", true, user, hard, fsapi.Permission},
		{"link with a long name", false, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.NewName = long }), fsapi.NameTooLong},
		{"link to another mount", false, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.DestinationMount = foreign.Home }), fsapi.CrossDevice},
		{"link of another volume's file", false, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Object = foreign }), fsapi.Unsupported},
		{"link into another volume", false, fsapi.Cred{}, with(hard, func(c *fsapi.Command) { c.Destination = foreign }), fsapi.Unsupported},

		{"truncate of a directory", true, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Object = dir }), fsapi.IsDirectory},
		{"truncate of a symlink", true, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Object = link }), fsapi.Invalid},
		{"truncate of nothing", true, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Object = absent }), fsapi.NotFound},
		{"truncate without permission", true, user, truncate, fsapi.Permission},
		{"truncate beyond the volume", true, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Size = 1 << 40 }), fsapi.NoSpace},
		{"truncate beyond what A's view takes", true, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Size = 1 << 20 }), fsapi.NoSpace},
		{"truncate to less than nothing", false, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Size = -1 }), fsapi.Invalid},
		{"truncate with a time", false, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.TruncateTimes.Mtime = now }), fsapi.Unsupported},
		{"truncate with a mode", false, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Attributes = mode }), fsapi.Unsupported},
		{"truncate by handle", false, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Handle = 1 }), fsapi.Unsupported},
		{"truncate on another volume", false, fsapi.Cred{}, with(truncate, func(c *fsapi.Command) { c.Object = foreign }), fsapi.Unsupported},

		{"setattr of nothing there", true, fsapi.Cred{}, setattr(absent, mode), fsapi.NotFound},
		{"setattr without permission", true, user, setattr(file, mode), fsapi.Permission},
		{"setattr of a symlink's mode", true, fsapi.Cred{}, setattr(link, mode), fsapi.Unsupported},
		{"setattr of setuid and owner", true, fsapi.Cred{}, setattr(file, fsapi.Attributes{Mode: ptr(uint16(0o4755)), UID: ptr(uint32(1))}), fsapi.Unsupported},
		{"setattr with a wrong mode", false, fsapi.Cred{}, setattr(file, fsapi.Attributes{Mode: ptr(uint16(0o10000))}), fsapi.Invalid},
		{"setattr with no time", false, fsapi.Cred{}, setattr(file, fsapi.Attributes{Mtime: &fsapi.Timestamp{Nanoseconds: 1_000_000_000}}), fsapi.Invalid},
		{"setattr of no attribute", false, fsapi.Cred{}, setattr(file, fsapi.Attributes{}), fsapi.Invalid},
		{"setattr with a time and now", false, fsapi.Cred{}, setattr(file, fsapi.Attributes{Atime: now, AtimeNow: true}), fsapi.Invalid},
		{"setattr with atime now", false, fsapi.Cred{}, setattr(file, fsapi.Attributes{AtimeNow: true}), fsapi.Unsupported},
		{"setattr with mtime now", false, fsapi.Cred{}, setattr(file, fsapi.Attributes{MtimeNow: true, Mode: mode.Mode}), fsapi.Unsupported},
		{"setattr on another volume", false, fsapi.Cred{}, setattr(foreign, mode), fsapi.Unsupported},

		{"append", false, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("x"), Flags: fsapi.OpenFlags{Append: true}}, fsapi.Unsupported},
		{"create that may find a file", false, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "new", Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true}}, fsapi.Unsupported},
		{"create on another volume", false, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Create, Parent: foreign, Name: "new", Flags: clientFlags}, fsapi.Unsupported},
		{"readdir", false, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 1}, fsapi.Unsupported},
		{"sync", false, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Sync, Object: file}, fsapi.Unsupported},
	} {
		before := c.net.requestsSent()
		if got := c.callsAs(roleC, x.cred, x.command).Code; got != x.want {
			t.Errorf("%s: %v, want %v; C: %v", x.what, got, x.want, c.net.carriers[roleC].LastError())
		}
		if sent := c.net.requestsSent() != before; sent != x.sent {
			t.Errorf("%s: sent %v", x.what, sent)
		}
		if !c.quiescent() {
			t.Fatalf("%s: A holds it", x.what)
		}
	}
	c.net.settle()
	if n := c.published(); n != slots {
		t.Fatalf("slot %d, not %d", n, slots)
	}
	c.enters()
	for _, i := range []int{roleB, roleC} {
		if code := c.callsAs(i, fsapi.Cred{}, with(mkdir, func(c *fsapi.Command) { c.Name = fmt.Sprint(i) })).Code; code != fsapi.OK {
			t.Fatalf("node %d afterwards: %v", i, code)
		}
	}
}

// The session ends at every message of each new operation in turn, and C comes back.
// It was done once or not at all, as C was told if C was told; A has nothing open.
func TestClientOperationSessionLost(t *testing.T) {
	for name, change := range map[string]func(root, file fsapi.ObjectID, volume fsapi.UUID) fsapi.Command{
		"mkdir": func(root, _ fsapi.ObjectID, _ fsapi.UUID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "new", Mode: 0o755}
		},
		"symlink": func(root, _ fsapi.ObjectID, _ fsapi.UUID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "new", Data: []byte("text")}
		},
		"link": func(root, file fsapi.ObjectID, volume fsapi.UUID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: volume, NewName: "new"}
		},
		"truncate": func(_, file fsapi.ObjectID, _ fsapi.UUID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 9}
		},
		"setattr": func(_, file fsapi.ObjectID, _ fsapi.UUID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o600))}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cut := func(k int64) (fsapi.Errno, bool, int64) {
				c := newLedgerWorld(t, 9750+uint64(k), 64)
				file := c.file(roleC, "file")
				c.net.settle()
				seen := c.cutAt(k)
				code := c.done(roleC, change(c.rootOf(roleC), file, c.authority.Volumes[0].Volume)).Code
				c.net.settle()
				n := seen()
				c.net.lose.set(nil)
				if k > 0 && n >= k {
					c.away(roleC, c.ac)
					c.net.settle()
					c.net.open(roleA, roleC)
				}
				c.until("A has nothing open", c.quiescent)
				c.net.settle()
				after := c.done(roleB, fsapi.Command{Operation: fsapi.Getattr, Object: file}).Attr
				_, found := c.looksUp(roleB, "new")
				applied := found == fsapi.OK || after.Size == 9 || after.Mode == 0o600
				effects := 0
				for _, claim := range c.everyClaim() {
					if claim.Evidence != nil && !claim.Evidence.NoEffect {
						effects++
					}
				}
				if (effects == 2) != applied || effects > 2 {
					t.Fatalf("cut %d: %d effects, applied %v", k, effects, applied)
				}
				c.enters()
				c.writes(roleB, "of B")
				c.writes(roleC, "of C")
				return code, applied, n
			}
			code, applied, total := cut(0)
			if code != fsapi.OK || !applied {
				t.Fatalf("without a cut: %v, %v", code, applied)
			}
			for k := int64(1); k <= total; k++ {
				if code, applied, _ := cut(k); code != fsapi.IO && (code != fsapi.OK || !applied) {
					t.Fatalf("cut %d: %v, applied %v", k, code, applied)
				}
			}
		})
	}
}

// history is one seeded run of two writing nodes, recorded from outside.
type history struct {
	*clientWorld
	tick    atomic.Uint64
	mu      sync.Mutex
	trace   sim.ConcurrentTrace
	objects map[string]fsapi.ObjectID
	kinds   map[string]int // of the committed calls
	byName  bool           // names move, so no object is read by ID
	d       fsapi.ObjectID // the directory d of a name history
}

func (h *history) path(name string) sim.ConcurrentPath {
	return sim.ConcurrentPath{Volume: h.authority.Volumes[0].Volume, Name: name}
}

func (h *history) origin(i int) sim.ConcurrentOrigin {
	return sim.ConcurrentOrigin{Node: h.nodes[i].launch.Node, Incarnation: h.nodes[i].launch.Incarnation}
}

// at is the parent and the last part of a path: the root, or the directory d.
func (h *history) at(name string) (fsapi.ObjectID, string) {
	if base, inside := strings.CutPrefix(name, "d/"); inside {
		return h.d, base
	}
	return h.rootOf(roleC), name
}

// calls runs command and records it as intent. A call that is Unavailable had no
// effect, whatever the reason, and is left out: a read that shows one fails the oracle.
func (h *history) calls(i int, intent sim.ConcurrentIntent, command fsapi.Command) {
	invoked := h.tick.Add(1)
	r := h.callsAs(i, intent.Cred, command)
	call := sim.ConcurrentCall{Origin: h.origin(i), Intent: intent, Invoked: invoked, Returned: h.tick.Add(1)}
	reply := sim.ConcurrentResult{Status: "rejected", Origin: call.Origin}
	switch r.Code {
	case fsapi.OK:
		if r.Attr == nil && intent.Kind == "rename" {
			return // both names were one object: nothing changed (TestClientRename)
		}
		reply.Status, reply.Code, reply.Object, reply.Count = "committed", "ok", r.Attr.Object, r.Count
		if intent.Kind == "write" {
			reply.Offset = intent.Offset
		}
	case fsapi.IO:
		reply.Status = "indeterminate"
	case fsapi.Exists:
		reply.Code = "exists"
	case fsapi.Permission:
		reply.Code = "permission"
	case fsapi.IsDirectory, fsapi.NotDirectory, fsapi.Unsupported:
		reply.Code = "type"
	case fsapi.NotFound:
		reply.Code = "not_found"
	case fsapi.NotEmpty:
		reply.Code = "not_empty"
	case fsapi.Invalid:
		reply.Code = "cycle"
	case fsapi.Unavailable:
		return
	default:
		h.t.Errorf("%+v: %v", intent, r.Code)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.trace.Calls)
	call.Attempt, call.Reply = fmt.Sprintf("call %d", n), &reply
	call.Identity = sim.ConcurrentIdentity{Principal: "client", Operation: sim.UUID(h.seed, call.Attempt)}
	h.trace.Calls = append(h.trace.Calls, call)
	if r.Code == fsapi.OK {
		h.kinds[intent.Kind]++
		switch intent.Kind {
		case "create", "mkdir":
			h.objects[intent.Source.Name] = r.Attr.Object
		case "link":
			h.objects[intent.Destination.Name] = r.Attr.Object
		}
	}
}

// probes records a LOOKUP, or a READ of a whole file.
func (h *history) probes(i int, name string) {
	const attributes = sim.ConcurrentIdentityField | sim.ConcurrentKindField | sim.ConcurrentModeField | sim.ConcurrentNlinkField | sim.ConcurrentSizeField
	for _, kind := range []string{"lookup", "read"} {
		p := sim.ConcurrentProbe{Kind: kind}
		parent, base := h.at(name)
		command := fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: base, Unreferenced: true}
		if kind == "read" {
			h.mu.Lock()
			p.Object = h.objects[name]
			h.mu.Unlock()
			if h.byName || !p.Object.Valid() {
				return
			}
			p.Length = 64
			command = fsapi.Command{Operation: fsapi.Read, Object: p.Object, Size: p.Length}
		} else {
			p.Path = h.path(name)
		}
		invoked := h.tick.Add(1)
		r := h.callsAs(i, fsapi.Cred{}, command)
		returned := h.tick.Add(1)
		switch r.Code {
		case fsapi.OK:
			p.Code = "ok"
			if kind == "read" {
				p.Data = r.Data
				break
			}
			p.Fields = attributes
			p.Observed = sim.ConcurrentObject{ID: r.Attr.Object, Kind: r.Attr.Kind, Mode: r.Attr.Mode, Nlink: r.Attr.Nlink, Size: r.Attr.Size}
			if r.Attr.Kind == fsapi.Directory {
				p.Fields &^= sim.ConcurrentSizeField
				p.Observed.Size = 0
			}
		case fsapi.NotFound:
			p.Code = "not_found"
		case fsapi.IsDirectory, fsapi.Invalid:
			p.Code = "type"
		case fsapi.Unavailable:
			return // lost with its session
		default:
			h.t.Errorf("%s of %q: %v", kind, name, r.Code)
			return
		}
		h.mu.Lock()
		if len(h.trace.Reads) < 16 {
			h.trace.Reads = append(h.trace.Reads, sim.ConcurrentRead{ID: fmt.Sprintf("read %d", len(h.trace.Reads)), Origin: h.origin(i), Invoked: invoked, Returned: returned, Probe: &p})
		}
		h.mu.Unlock()
	}
}

// historyNames are created, historyLinks only linked to.
var (
	historyNames = []string{"a", "b", "c"}
	historyLinks = []string{"x", "y", "z"}
)

// step is one random call of node i.
func (h *history) step(i int, rng *rand.Rand) {
	root, volume := h.rootOf(i), h.authority.Volumes[0].Volume
	name := historyNames[rng.IntN(len(historyNames))]
	h.mu.Lock()
	object := h.objects[name]
	h.mu.Unlock()
	cred := fsapi.Cred{}
	switch kind := rng.IntN(7); {
	case !object.Valid() && kind != 1 || kind == 0:
		h.calls(i, sim.ConcurrentIntent{Kind: "create", Source: h.path(name), Mode: 0o666, Umask: 0o022}, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o666, Umask: 0o022, Flags: clientFlags})
	case !object.Valid() || kind == 1:
		h.calls(i, sim.ConcurrentIntent{Kind: "mkdir", Source: h.path(name), Mode: 0o777, Umask: 0o027}, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: name, Mode: 0o777, Umask: 0o027})
	case kind == 2:
		to := slices.Concat(historyLinks, historyNames)[rng.IntN(5)]
		h.calls(i, sim.ConcurrentIntent{Kind: "link", Source: h.path(name), Destination: h.path(to)}, fsapi.Command{Operation: fsapi.LinkOp, Object: object, Destination: root, DestinationMount: volume, NewName: to})
	case kind == 3:
		size := rng.Int64N(20)
		h.calls(i, sim.ConcurrentIntent{Kind: "truncate", Source: h.path(name), Size: size, Cred: cred}, fsapi.Command{Operation: fsapi.Truncate, Object: object, Size: size})
	case kind == 4:
		mode := []uint16{0o600, 0o644, 0o4755}[rng.IntN(3)]
		h.calls(i, sim.ConcurrentIntent{Kind: "chmod", Source: h.path(name), Mode: mode}, fsapi.Command{Operation: fsapi.Setattr, Object: object, Attributes: fsapi.Attributes{Mode: &mode}})
	default:
		offset, data := rng.Int64N(8), bytes.Repeat([]byte{byte('A' + rng.IntN(26))}, 1+rng.IntN(8))
		h.calls(i, sim.ConcurrentIntent{Kind: "write", Source: h.path(name), Offset: offset, Data: data, Cred: cred}, fsapi.Command{Operation: fsapi.Write, Object: object, Offset: offset, Data: data})
	}
}

// B and C work on the same few names at once, and in every third run C's session
// ends in the middle. Some order of the calls explains every answer and every read.
func TestClientOperationHistories(t *testing.T) {
	var mu sync.Mutex
	kinds, doubts := map[string]int{}, 0
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(40) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				h := runHistory(t, 9800+seed, seed%3 == 2)
				mu.Lock()
				defer mu.Unlock()
				for kind, n := range h.kinds {
					kinds[kind] += n
				}
				for _, call := range h.trace.Calls {
					if call.Reply.Status == "indeterminate" {
						doubts++
					}
				}
			})
		}
	})
	for _, kind := range []string{"create", "mkdir", "link", "truncate", "chmod", "write"} {
		if kinds[kind] == 0 {
			t.Errorf("no %s was ever done", kind)
		}
	}
	if doubts == 0 {
		t.Error("no call was ever in doubt")
	}
	t.Logf("done: %v, in doubt: %d", kinds, doubts)
}

func newHistory(t *testing.T, seed uint64, edit ...func(*RoleConfig)) *history {
	h := &history{clientWorld: newNamesWorld(t, seed, 64, edit...), objects: map[string]fsapi.ObjectID{}, kinds: map[string]int{}}
	volume, root := h.authority.Volumes[0].Volume, h.rootOf(roleC)
	generation := sim.UUID(seed, "history")
	h.trace = sim.ConcurrentTrace{Version: 1, Seed: seed, Generation: generation, Members: []fsapi.UUID{volume},
		Baseline: sim.ConcurrentView{Generation: generation, CutKnown: true, Names: []sim.ConcurrentName{{Path: h.path("."), Object: root}},
			Objects: []sim.ConcurrentObject{{ID: root, Kind: fsapi.Directory, Mode: 0o755, Nlink: 2, Parent: root}}}}
	return h
}

func runHistory(t *testing.T, seed uint64, loses bool) *history {
	return newHistory(t, seed).run(loses, (*history).step, slices.Concat(historyNames, historyLinks))
}

// run lets both nodes take random steps at once, reads names afterwards and asks the
// oracle.
func (h *history) run(loses bool, step func(*history, int, *rand.Rand), names []string) *history {
	t, seed := h.t, h.seed
	if loses {
		k, n := int64(rand.New(rand.NewPCG(seed, 1)).IntN(40)+5), atomic.Int64{}
		h.net.lose.set(func(f transport.Frame) bool {
			if f.Session != h.ac {
				return false
			}
			at := n.Add(1)
			if at == k {
				go h.nodes[roleA].r.CloseSession(h.ac)
				go h.nodes[roleC].r.CloseSession(h.ac)
			}
			return at >= k
		})
	}
	before := len(h.trace.Calls)
	var workers sync.WaitGroup
	for _, i := range []int{roleB, roleC} {
		workers.Go(func() {
			rng := rand.New(rand.NewPCG(seed, uint64(i)+10))
			for n := range (16 - before) / 2 { // the oracle takes 16 calls
				step(h, i, rng)
				if n == 3 {
					h.probes(i, names[rng.IntN(3)])
				}
			}
		})
	}
	workers.Wait()
	h.net.settle()
	if loses {
		h.net.lose.set(nil)
		h.away(roleC, h.ac)
		h.net.settle()
		h.net.open(roleA, roleC)
	}
	h.until("A has nothing open", h.quiescent)
	h.net.settle()
	for n, name := range names {
		h.probes([]int{roleB, roleC}[n%2], name)
	}
	report := sim.CheckConcurrentHistory(t.Context(), h.trace, sim.ConcurrentLimits{States: 1_000_000})
	if report.Verdict != sim.ConcurrentPass {
		for _, call := range h.trace.Calls {
			t.Logf("%s [%d %d] %+v: %+v", call.Attempt, call.Invoked, call.Returned, call.Intent, *call.Reply)
		}
		for _, read := range h.trace.Reads {
			t.Logf("%s [%d %d] %+v", read.ID, read.Invoked, read.Returned, *read.Probe)
		}
		t.Fatalf("%s: %s after %d states", report.Verdict, report.Reason, report.States)
	}
	return h
}

// The oracle does notice: a short history passes, and fails with one link more.
func TestClientOperationHistoryOracle(t *testing.T) {
	h := newHistory(t, 9790)
	volume, root := h.authority.Volumes[0].Volume, h.rootOf(roleC)
	h.calls(roleC, sim.ConcurrentIntent{Kind: "create", Source: h.path("a"), Mode: 0o666}, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "a", Mode: 0o666, Flags: clientFlags})
	h.calls(roleB, sim.ConcurrentIntent{Kind: "link", Source: h.path("a"), Destination: h.path("x")}, fsapi.Command{Operation: fsapi.LinkOp, Object: h.objects["a"], Destination: root, DestinationMount: volume, NewName: "x"})
	h.probes(roleB, "a")
	limits := sim.ConcurrentLimits{States: 1_000_000}
	if r := sim.CheckConcurrentHistory(t.Context(), h.trace, limits); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("%s: %s", r.Verdict, r.Reason)
	}
	wrong := h.trace.Clone()
	wrong.Reads[0].Probe.Observed.Nlink++
	if r := sim.CheckConcurrentHistory(t.Context(), wrong, limits); r.Verdict != sim.ConcurrentFail {
		t.Fatalf("a wrong link count: %s: %s", r.Verdict, r.Reason)
	}
}

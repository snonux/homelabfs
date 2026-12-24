package normalnode

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of tg5, slice 1 (7d388cbc): the reviewer's attacks.

// rtg5World is a world whose A has a checkpoint producer and gets every frame; rtg5Room lets
// it make a pass, so that a long run does not end at the bounds of A's memory.
func rtg5World(t *testing.T, seed uint64) *retireWorld {
	t.Helper()
	return newRetireWorld(t, seed, 8)
}

func (c *retireWorld) rtg5Room() {
	c.t.Helper()
	if len(c.claims()) < 16 {
		return
	}
	c.net.settle()
	c.copies.feedAll()
	c.notes()
	c.mustPass(c.p)
	if n := len(c.claims()); n > 12 {
		c.t.Fatalf("a pass leaves %d claims: %v", n, c.p.observed().Kept)
	}
}

// rtg5Never wants that nothing is both denied and granted, and that A holds nothing at all
// of what it denied: no frame or other trace on its disk, nothing in the Machine, nothing in
// the ledger. It is reviewNever of the review of hb5-denials (cdfa3039).
func (c *clientWorld) rtg5Never(what string) (denied int) {
	c.t.Helper()
	c.net.settle()
	no, granted := map[fsapi.UUID]record.RequestReply{}, map[fsapi.UUID]bool{}
	for _, node := range []int{roleB, roleC} {
		for _, f := range c.r9Sent(roleA, node) {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if r, ok := m.Payload.(record.RequestReply); ok && r.State != 1 && r.State != 3 {
					no[r.Operation] = r
				}
			} else if isGrant(f) {
				r, err := record.DecodeNormal(f.Body)
				if err != nil {
					c.t.Fatal(err)
				}
				granted[r.Payload.(record.NormalGrant).Operation] = true
			}
		}
	}
	files := diskFiles(c.t, c.disks[roleA])
	onDisk := func(id fsapi.UUID) bool {
		for _, data := range files {
			if strings.Contains(data, string(id[:])) {
				return true
			}
		}
		return false
	}
	for id, r := range no {
		if granted[id] || onDisk(id) {
			c.t.Errorf("%s: %+v; granted %v, on A's disk %v", what, r, granted[id], onDisk(id))
		}
		c.machine(func(cl *closure) {
			if cl.machine.InUse(id) || cl.view.AskLedger(id) != nil {
				c.t.Errorf("%s: %+v, and A knows it", what, r)
			}
		})
	}
	for id := range granted {
		if !onDisk(id) { // else the look above is blind
			c.t.Fatalf("%s: a granted operation is not on A's disk", what)
		}
	}
	return len(no)
}

// rtg5Ends runs a command, wants an answer that is no doubt and no "try again", and
// wants A to be free afterwards. A plan that differs from its request in some corner,
// or one that A's view refuses for good, shows here.
func (c *retireWorld) rtg5Ends(i int, cred fsapi.Cred, what string, command fsapi.Command) fsapi.Result {
	c.t.Helper()
	c.rtg5Room()
	r := c.callsAs(i, cred, command)
	if r.Code == fsapi.IO || r.Code == fsapi.Unavailable || !c.quiescent() {
		c.t.Fatalf("%s: %v, A free %v; A: %v", what, r.Code, c.quiescent(), c.net.carriers[roleA].LastError())
	}
	return r
}

// rtg5Same wants B and C to see the attributes that a mutation returned.
func (c *clientWorld) rtg5Same(what string, want *fsapi.Attr) {
	c.t.Helper()
	for _, i := range []int{roleB, roleC} {
		if got := c.done(i, fsapi.Command{Operation: fsapi.Getattr, Object: want.Object}); got.Code != fsapi.OK || *got.Attr != *want {
			c.t.Fatalf("%s, node %d: %v %+v, not %+v", what, i, got.Code, got.Attr, *want)
		}
	}
}

// The corners of every argument.
func TestRtg5Corners(t *testing.T) {
	for n, who := range []string{"root", "many groups", "last user"} {
		t.Run(who, func(t *testing.T) { t.Parallel(); rtg5Corners(t, uint64(20100+n), who) })
	}
}

func rtg5Corners(t *testing.T, seed uint64, who string) {
	c := rtg5World(t, seed)
	volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
	file := c.file(roleC, "file")
	many := make([]uint32, 300)
	for i := range many {
		many[i] = uint32(300 - i/2) // unsorted, twice each
	}
	creds := map[string]fsapi.Cred{"root": {}, "many groups": {Groups: many}, "last user": {UID: math.MaxUint32, GID: math.MaxUint32, Groups: []uint32{math.MaxUint32, 0, 0}}}
	raw := make([]byte, 255)
	for i := range raw {
		raw[i] = byte(255 - i%200) // no UTF-8, no zero, no slash
	}
	raw = bytes.ReplaceAll(raw, []byte("/"), []byte("_"))
	names := []string{string(raw), strings.Repeat("\"", 255), strings.Repeat("\x01", 255), "\n", " ", "...", "\xff"}
	open := c.rtg5Ends(roleC, fsapi.Cred{}, "open directory", fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "open", Mode: 0o7777}).Attr
	c.rtg5Same("open directory", open)
	times := []fsapi.Timestamp{{}, {Seconds: math.MaxInt64, Nanoseconds: 999_999_999}, {Seconds: math.MinInt64}, {Seconds: -1, Nanoseconds: 1}}
	codes := map[fsapi.Errno]int{}
	{
		cred := creds[who]
		for n, name := range names {
			name = name[:min(len(name), 250)] + who[:2]
			for _, x := range []fsapi.Command{
				{Operation: fsapi.Mkdir, Parent: open.Object, Name: "d" + name, Mode: 0o7777, Umask: uint16(n)},
				{Operation: fsapi.SymlinkOp, Parent: open.Object, Name: "s" + name, Data: bytes.Repeat([]byte{byte(255 - n)}, []int{4096, 1}[min(n, 1)])},
				{Operation: fsapi.LinkOp, Object: file, Destination: open.Object, DestinationMount: volume, NewName: "l" + name},
			} {
				r := c.rtg5Ends([]int{roleB, roleC}[n%2], cred, fmt.Sprintf("%s, name %d, operation %d", who, n, x.Operation), x)
				codes[r.Code]++
				if r.Code == fsapi.OK {
					c.rtg5Same(fmt.Sprintf("%s, name %d, operation %d", who, n, x.Operation), r.Attr)
				}
			}
		}
		for n, at := range times {
			r := c.rtg5Ends(roleC, cred, fmt.Sprintf("%s, time %d", who, n), fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Atime: &at, Mtime: &times[len(times)-1-n]}})
			codes[r.Code]++
			if r.Code == fsapi.OK {
				c.rtg5Same("times", r.Attr)
			}
		}
		for _, id := range []uint32{0, 1, math.MaxInt32, math.MaxUint32 - 1, math.MaxUint32} {
			r := c.rtg5Ends(roleB, cred, fmt.Sprintf("%s, owner %d", who, id), fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{UID: &id, GID: &id}})
			codes[r.Code]++
			if r.Code == fsapi.OK {
				c.rtg5Same("owner", r.Attr)
			}
		}
		for _, size := range []int64{0, 0, 1, 4095, 4096, 4097, 64 << 10, 256 << 10, math.MaxInt32, math.MaxInt64 - 1, math.MaxInt64, 0} {
			r := c.rtg5Ends(roleC, cred, fmt.Sprintf("%s, size %d", who, size), fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: size})
			codes[r.Code]++
			if r.Code == fsapi.OK {
				c.rtg5Same("size", r.Attr)
			}
			r = c.rtg5Ends(roleB, cred, fmt.Sprintf("%s, write at %d", who, size), fsapi.Command{Operation: fsapi.Write, Object: file, Offset: size, Data: []byte("x")})
			codes[r.Code]++
		}
	}
	c.net.settle()
	t.Logf("%d denied", c.rtg5Never(who))
	t.Logf("%v", codes)
	if codes[fsapi.Unsupported] != 0 {
		t.Error("a corner is not carried")
	}
}

// Random valid calls of three users in directories of every mode, setgid too: A's plan
// is never another one than the request.
func TestRtg5NeverDiffers(t *testing.T) {
	var done, refused atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(6) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				c := rtg5World(t, 20200+seed)
				rng := rand.New(rand.NewPCG(seed, 5))
				volume, dirs, files := c.authority.Volumes[0].Volume, []fsapi.ObjectID{c.rootOf(roleC)}, []fsapi.ObjectID{c.file(roleC, "file")}
				for n := range 90 {
					dir, file := dirs[rng.IntN(len(dirs))], files[rng.IntN(len(files))]
					name, mode, umask := fmt.Sprint(rng.IntN(60)), uint16(rng.IntN(0o10000))|0o333, uint16(rng.IntN(0o1000))&0o444
					cred := []fsapi.Cred{{}, {UID: 7, GID: 8, Groups: []uint32{9, 8, 9}}, {UID: 9, GID: 9}}[rng.IntN(3)]
					x := []fsapi.Command{
						{Operation: fsapi.Create, Parent: dir, Name: name, Mode: mode, Umask: umask, Flags: clientFlags},
						{Operation: fsapi.Mkdir, Parent: dir, Name: name, Mode: mode, Umask: umask},
						{Operation: fsapi.SymlinkOp, Parent: dir, Name: name, Data: []byte(name)},
						{Operation: fsapi.LinkOp, Object: file, Destination: dir, DestinationMount: volume, NewName: name},
						{Operation: fsapi.Write, Object: file, Offset: rng.Int64N(50), Data: []byte(name)},
						{Operation: fsapi.Truncate, Object: file, Size: rng.Int64N(50)},
						{Operation: fsapi.Setattr, Object: append(dirs, files...)[rng.IntN(len(dirs)+len(files))], Attributes: []fsapi.Attributes{{Mode: &mode}, {UID: ptr(uint32(7))}, {GID: ptr(uint32(9))}, {Mode: &mode, Mtime: &fsapi.Timestamp{Seconds: int64(n)}}, {UID: ptr(uint32(9)), GID: ptr(uint32(8))}}[rng.IntN(5)]},
					}[rng.IntN(7)]
					r := c.rtg5Ends([]int{roleB, roleC}[rng.IntN(2)], cred, fmt.Sprintf("call %d: %+v", n, x), x)
					if r.Code == fsapi.NoSpace {
						t.Fatalf("call %d: no space", n)
					}
					if r.Code != fsapi.OK {
						refused.Add(1)
						continue
					}
					done.Add(1)
					if x.Operation != fsapi.Write { // its result has a count
						c.rtg5Same(fmt.Sprintf("call %d: %+v", n, x), r.Attr)
					}
					switch x.Operation {
					case fsapi.Create:
						files = append(files, r.Attr.Object)
					case fsapi.Mkdir:
						dirs = append(dirs, r.Attr.Object)
					}
				}
				c.rtg5Never(fmt.Sprint(seed))
			})
		}
	})
	if done.Load() < 200 || refused.Load() < 50 {
		t.Errorf("%d done, %d refused", done.Load(), refused.Load())
	}
	t.Logf("%d done, %d refused", done.Load(), refused.Load())
}

// Links to one file until A refuses. Then the refusal is final, and every other
// operation on this file, and on the volume, goes on.
func TestRtg5LinksUntilRefused(t *testing.T) {
	c := rtg5World(t, 20300)
	volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
	file := c.file(roleC, "file")
	made := 0
	var last fsapi.Result
	for n := range 300 {
		last = c.rtg5Ends([]int{roleB, roleC}[n%2], fsapi.Cred{}, fmt.Sprintf("link %d", n), fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: volume, NewName: fmt.Sprintf("link %d", n)})
		if last.Code != fsapi.OK {
			break
		}
		made++
	}
	t.Logf("%d links, then %v", made, last.Code)
	if last.Code == fsapi.OK || made == 0 {
		t.Fatal("never refused")
	}
	for what, x := range map[string]fsapi.Command{
		"write":    {Operation: fsapi.Write, Object: file, Data: []byte("x")},
		"truncate": {Operation: fsapi.Truncate, Object: file, Size: 3},
		"setattr":  {Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o600))}},
		"mkdir":    {Operation: fsapi.Mkdir, Parent: root, Name: "dir", Mode: 0o755},
	} {
		if r := c.rtg5Ends(roleB, fsapi.Cred{}, what, x); r.Code != fsapi.OK {
			t.Errorf("%s afterwards: %v", what, r.Code)
		}
	}
	a := c.done(roleB, fsapi.Command{Operation: fsapi.Getattr, Object: file}).Attr
	if a.Nlink != uint64(made+1) {
		t.Errorf("%d links, not %d", a.Nlink, made+1)
	}
}

// One file, written, cut, extended and changed by B and C in turn: after every answer
// both nodes read exactly the bytes of the model, holes as zeros, and the attributes
// that the answer had.
func TestRtg5ReadsAfterEveryAnswer(t *testing.T) {
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := rtg5World(t, 20400+seed)
			rng := rand.New(rand.NewPCG(seed, 6))
			file := c.file(roleC, "file")
			var model []byte
			mode := uint16(0o644)
			grow := func(n int) {
				if n > len(model) {
					model = append(model, make([]byte, n-len(model))...)
				}
			}
			for n := range 120 {
				i := []int{roleB, roleC}[rng.IntN(2)]
				var x fsapi.Command
				switch rng.IntN(3) {
				case 0:
					data, at := bytes.Repeat([]byte{byte('a' + n%26)}, 1+rng.IntN(5000)), rng.IntN(9000)
					x = fsapi.Command{Operation: fsapi.Write, Object: file, Offset: int64(at), Data: data}
					grow(at + len(data))
					model = slices.Clone(model)
					copy(model[at:], data)
				case 1:
					size := rng.IntN(14000)
					x = fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: int64(size)}
					grow(size)
					model = slices.Clone(model[:size]) // the cut bytes are gone for good
				default:
					mode = uint16(rng.IntN(0o1000))
					x = fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: ptr(mode)}}
				}
				if r := c.rtg5Ends(i, fsapi.Cred{}, fmt.Sprint(n), x); r.Code != fsapi.OK {
					t.Fatalf("call %d: %v", n, r.Code)
				}
				for _, reader := range []int{roleB, roleC} {
					var got []byte
					for {
						r := c.done(reader, fsapi.Command{Operation: fsapi.Read, Object: file, Offset: int64(len(got)), Size: 32 << 10})
						if r.Code != fsapi.OK {
							t.Fatalf("call %d, node %d: %v", n, reader, r.Code)
						}
						if len(r.Data) == 0 {
							break
						}
						got = append(got, r.Data...)
					}
					a := c.done(reader, fsapi.Command{Operation: fsapi.Getattr, Object: file}).Attr
					if !bytes.Equal(got, model) || a.Size != int64(len(model)) || a.Mode != mode {
						t.Fatalf("call %d, node %d: %d bytes, size %d, mode %o; want %d, %o; equal %v", n, reader, len(got), a.Size, a.Mode, len(model), mode, bytes.Equal(got, model))
					}
				}
			}
		})
	}
}

// C extends a file step by step while B writes into its first byte: no read that
// begins after an extension was answered, at either node, shows a smaller file.
func TestRtg5NoSmallerFileAfterTheAnswer(t *testing.T) {
	c := rtg5World(t, 20500)
	file := c.file(roleC, "file")
	for round := range 5 {
		c.rtg5Room()
		c.rtg5Extends(file, int64(round*15))
	}
}

// rtg5Again repeats a call that was not done because the other node held the slot for too
// long, as on a loaded machine.
func (c *clientWorld) rtg5Again(i int, command fsapi.Command) (r fsapi.Result) {
	for range 20 {
		if r = c.callsAs(i, fsapi.Cred{}, command); r.Code != fsapi.Unavailable {
			break
		}
	}
	return r
}

func (c *retireWorld) rtg5Extends(file fsapi.ObjectID, from int64) {
	var acked atomic.Int64
	acked.Store(from)
	ctx, stop := context.WithCancel(c.t.Context())
	defer stop()
	ends := make(chan error, 3)
	go func() {
		for n := range 14 {
			if r := c.rtg5Again(roleB, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte{byte(n)}}); r.Code != fsapi.OK {
				ends <- fmt.Errorf("write %d: %v", n, r.Code)
				return
			}
		}
		ends <- nil
	}()
	for _, i := range []int{roleB, roleC} {
		go func() {
			reads := 0
			for ; ctx.Err() == nil; reads++ {
				least := acked.Load()
				r := c.callsAs(i, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Getattr, Object: file})
				data := c.callsAs(i, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4096})
				if r.Code != fsapi.OK || data.Code != fsapi.OK || r.Attr.Size < least || int64(len(data.Data)) < least {
					ends <- fmt.Errorf("node %d: %v %v, %d bytes after %d", i, r.Code, data.Code, len(data.Data), least)
					return
				}
			}
			if reads == 0 {
				ends <- fmt.Errorf("node %d never read", i)
				return
			}
			ends <- nil
		}()
	}
	for size := from + 1; size <= from+15; size++ {
		if r := c.rtg5Again(roleC, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: size}); r.Code != fsapi.OK {
			c.t.Errorf("size %d: %v", size, r.Code)
			break
		}
		acked.Store(size)
	}
	stop()
	for range 3 {
		if err := <-ends; err != nil {
			c.t.Error(err)
		}
	}
}

// Between a denial and the same ID once more: a new session, and another client's slots.
// The denied ID is then done exactly once, and once it is done it is never denied as new.
func TestRtg5DeniedIDLater(t *testing.T) {
	c := newLedgerWorld(t, 20600, 64)
	c.resolves()
	a, b := c.file(roleC, "a"), c.file(roleC, "b")
	q := c.unlinks(roleC, "a", b)
	if code := c.asks(roleC, q, b); code != fsapi.Unavailable {
		t.Fatal(code)
	}
	c.away(roleC, c.ac)
	c.net.settle()
	c.writes(roleB, "between")
	c.net.open(roleA, roleC)
	c.net.settle()
	if code := c.asks(roleC, q, b); code != fsapi.Unavailable {
		t.Fatalf("after a new session: %v", code)
	}
	// The same ID for what the name has now.
	q.Document.Internal.Intent = record.Intent{Kind: 5, Arguments: record.Unlink{Parent: c.rootOf(roleC), Name: "a", Removed: a}}
	slots := c.published()
	if code := c.asks(roleC, q, a); code != fsapi.OK {
		t.Fatalf("the right object under the denied ID: %v; A: %v", code, c.net.carriers[roleA].LastError())
	}
	c.net.settle()
	if n := c.published(); n != slots+1 {
		t.Fatalf("slot %d after %d", n, slots)
	}
	c.away(roleC, c.sessionOf(roleC))
	c.net.settle()
	c.net.open(roleA, roleC)
	c.net.settle()
	if code := c.asks(roleC, q, a); code == fsapi.Unavailable || code == fsapi.NotFound {
		t.Fatalf("done, but C hears %v: never done", code)
	} else {
		t.Logf("done before: %v", code)
	}
	c.until("A has nothing open", c.quiescent)
	if n := c.published(); n != slots+1 {
		t.Fatalf("done twice: slot %d after %d", n, slots)
	}
	c.enters()
}

// Differences by the thousand, as a client that is told "try again" makes them: with the
// permanent ledger they use up nothing. Without it each reserves an ID in A's RAM.
func TestRtg5ManyDenials(t *testing.T) {
	for _, ledger := range []bool{true, false} {
		t.Run(fmt.Sprint(ledger), func(t *testing.T) {
			c := newHolderWorld(t, 20700)
			if ledger {
				c = newLedgerWorld(t, 20701, 64)
			}
			c.resolves()
			c.file(roleC, "a")
			b := c.file(roleC, "b")
			var codes []fsapi.Errno
			for range 300 {
				code := c.asks(roleC, c.unlinks(roleC, "a", b), b)
				if len(codes) == 0 || codes[len(codes)-1] != code {
					codes = append(codes, code)
				}
			}
			r, err := c.create(roleB, "later")
			if err != nil {
				t.Fatal(err)
			}
			code := c.code(r)
			t.Logf("ledger %v: denials %v, a CREATE afterwards: %v", ledger, codes, code)
			if ledger && (code != fsapi.OK || !slices.Equal(codes, []fsapi.Errno{fsapi.Unavailable})) {
				t.Fatal("the denials left something")
			}
			if !c.quiescent() {
				t.Fatal("A holds something")
			}
			if ledger {
				if n := c.rtg5Never("many"); n != 300 {
					t.Fatalf("%d denied", n)
				}
			}
		})
	}
}

// The REQUEST of a finished operation reaches A once more, when a plan of it would by now
// refuse or find something else. With the permanent ledger A says Stale before it plans.
// Without it A plans first, and what it says is in the log; it is never done again.
func TestRtg5RepeatOfADoneOperation(t *testing.T) {
	for _, ledger := range []bool{true, false} {
		c := newHolderWorld(t, 20800)
		if ledger {
			c = newLedgerWorld(t, 20801, 64)
		}
		c.resolves()
		a, b := c.file(roleC, "a"), c.file(roleC, "b")
		volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
		for _, x := range []fsapi.Command{
			{Operation: fsapi.Mkdir, Parent: root, Name: "dir", Mode: 0o755},
			{Operation: fsapi.SymlinkOp, Parent: root, Name: "symlink", Data: []byte("x")},
			{Operation: fsapi.LinkOp, Object: a, Destination: root, DestinationMount: volume, NewName: "link"},
			{Operation: fsapi.Truncate, Object: a, Size: 5},
			{Operation: fsapi.Setattr, Object: a, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o600))}},
		} {
			if r := c.done(roleC, x); r.Code != fsapi.OK {
				t.Fatal(r.Code)
			}
		}
		if code := c.asks(roleC, c.unlinks(roleC, "a", a), a); code != fsapi.OK {
			t.Fatal(code)
		}
		// Now "a" is another object, so the UNLINK's plan would differ.
		if r := c.done(roleC, fsapi.Command{Operation: fsapi.LinkOp, Object: b, Destination: root, DestinationMount: volume, NewName: "a"}); r.Code != fsapi.OK {
			t.Fatal(r.Code)
		}
		c.net.settle()
		slots := c.published()
		var done []record.NormalControl
		for _, f := range c.r9Sent(roleC, roleA) {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if _, ok := m.Payload.(record.Request); ok {
					done = append(done, m)
				}
			}
		}
		for n, m := range done {
			p, err := c.net.carriers[roleA].planner(t.Context(), m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.nodes[roleA].r.Request(t.Context(), m, p); err != nil {
				t.Fatal(err)
			}
			c.net.settle()
			q := m.Payload.(record.Request)
			var said fsapi.Errno
			for _, f := range c.r9Sent(roleA, roleC) {
				if m, err := record.DecodeControl(f.Body); err == nil {
					if a, ok := m.Payload.(record.RequestReply); ok && a.Operation == q.Operation {
						said = fsapi.Errno(a.Code)
					}
				}
			}
			t.Logf("ledger %v, kind %d: %v", ledger, q.Document.Internal.Intent.Kind, said)
			if said == fsapi.OK || ledger && said != fsapi.Stale {
				t.Errorf("ledger %v, request %d of %d: %v", ledger, n, len(done), said)
			}
		}
		c.net.settle()
		if len(done) != 9 || c.published() != slots || !c.quiescent() {
			t.Errorf("%d requests, slot %d after %d", len(done), c.published(), slots)
		}
	}
}

// A's claim has 512 bytes for every link of the file, whoever made it, beside the data of a
// write. So links take away from the largest write that the file's owner can still make.
func TestRtg5LinksLimitTheWrite(t *testing.T) {
	c := rtg5World(t, 20900)
	volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
	limit := c.clients[roleC].limit
	c.done(roleC, fsapi.Command{Operation: fsapi.Setattr, Object: root, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o777))}})
	owner, other := fsapi.Cred{UID: 1, GID: 1}, fsapi.Cred{UID: 2, GID: 2}
	r := c.callsAs(roleC, owner, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "file", Mode: 0o600, Flags: clientFlags})
	if r.Code != fsapi.OK {
		t.Fatal(r.Code)
	}
	fits := func(size int) bool {
		return c.rtg5Ends(roleC, owner, "write", fsapi.Command{Operation: fsapi.Write, Object: r.Attr.Object, Data: bytes.Repeat([]byte("x"), size)}).Code == fsapi.OK
	}
	if !fits(limit) {
		t.Fatal("without a link")
	}
	for n := 1; n <= 100; n++ {
		if code := c.rtg5Ends(roleB, other, "link", fsapi.Command{Operation: fsapi.LinkOp, Object: r.Attr.Object, Destination: root, DestinationMount: volume, NewName: fmt.Sprint(n)}).Code; code != fsapi.OK {
			t.Fatalf("link %d: %v", n, code)
		}
		if !slices.Contains([]int{1, 2, 3, 4, 5, 10, 20, 50, 100}, n) {
			continue
		}
		size := limit
		for size > 0 && !fits(size) {
			size -= 1024
		}
		t.Logf("%d links of another user: the owner can write %d bytes of %d at once", n, size, limit)
	}
}

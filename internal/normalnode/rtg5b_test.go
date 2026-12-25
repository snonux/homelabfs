package normalnode

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of tg5, slice 2 (92548c7d): the reviewer's attacks.

// rtg5bCall is one call of a node, the operations that it sent to A, and the slots that A
// had published before and after it.
type rtg5bCall struct {
	node     int
	command  fsapi.Command
	code     fsapi.Errno
	sent     []fsapi.UUID
	from, to uint64
}

// rtg5bRuns runs command at node i, which runs nothing else meanwhile, and notes it.
func (c *clientWorld) rtg5bRuns(i int, command fsapi.Command) rtg5bCall {
	call := rtg5bCall{node: i, command: command, from: c.published()}
	c.net.mu.Lock()
	first := len(c.net.sent)
	c.net.mu.Unlock()
	call.code = c.callsAs(i, fsapi.Cred{}, command).Code
	call.to = c.published()
	c.net.mu.Lock()
	frames := slices.Clone(c.net.sent[first:])
	c.net.mu.Unlock()
	for _, f := range frames {
		if f.Source != c.nodes[i].launch.Node {
			continue
		}
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok {
				call.sent = append(call.sent, q.Operation)
			}
		}
	}
	return call
}

type rtg5bName struct {
	parent fsapi.ObjectID
	name   string
}

type rtg5bNames map[rtg5bName]fsapi.ObjectID

func (n rtg5bNames) has(object fsapi.ObjectID) bool {
	for _, target := range n {
		if target == object {
			return true
		}
	}
	return false
}

// rtg5bLedger is what every name had after each slot, and the slot of each operation that
// had an effect.
func (c *clientWorld) rtg5bLedger() (states []rtg5bNames, slot map[fsapi.UUID]uint64) {
	c.t.Helper()
	states, slot = []rtg5bNames{{}}, map[fsapi.UUID]uint64{}
	for i, claim := range c.everyClaim() {
		if claim.Stage.Slot.Serial != uint64(i+1) || claim.Evidence == nil {
			c.t.Fatalf("slot %d at position %d, resolved %v", claim.Stage.Slot.Serial, i+1, claim.Evidence != nil)
		}
		now := maps.Clone(states[i])
		if !claim.Evidence.NoEffect {
			slot[claim.Stage.Claim] = claim.Stage.Slot.Serial
			for _, op := range claim.Stage.Operations {
				for _, e := range op.Entries {
					at := rtg5bName{e.After.Parent, e.After.Name}
					if had, ok := now[at]; ok != (e.Before.Target != nil) || ok && had != *e.Before.Target {
						c.t.Errorf("slot %d takes %q for %v, it was %v", i+1, at.name, e.Before.Target, had)
					}
					delete(now, at)
					if e.After.Target != nil {
						now[at] = *e.After.Target
					}
				}
			}
		}
		states = append(states, now)
	}
	return states, slot
}

// Two nodes move, remove and make a few names at random. In half of the runs C's session
// breaks at some message and comes back; in every third A turns requests away behind a slot
// that is 3 ms old, as on a machine that is far too slow, in every third after 60 ms, and
// else after the daemon's 5 s. Each answer is then judged by A's ledger:
//
//   - "not done" and every errno: none of the operations that the call sent has a slot with
//     an effect, now that everything has ended;
//   - a success: the last one has, and no other;
//   - in doubt: at most the last one has. So nothing was sent after the doubt;
//   - "not found", "exists", "not empty": true at a cut between the call's begin and its end.
func TestRtg5bEveryTryIsFinal(t *testing.T) {
	var mu sync.Mutex
	codes, tries := map[fsapi.Errno]int{}, map[int]int{}
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(24) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				calls := rtg5bRandom(t, seed)
				mu.Lock()
				defer mu.Unlock()
				for _, call := range calls {
					codes[call.code]++
					tries[len(call.sent)]++
				}
			})
		}
	})
	t.Logf("codes %v, REQUESTs of a call %v", codes, tries)
	if codes[fsapi.IO] == 0 || codes[fsapi.Unavailable] == 0 || codes[fsapi.NotFound] == 0 || codes[fsapi.NotEmpty] == 0 || tries[2] == 0 {
		t.Error("the runs exercise too little")
	}
}

func rtg5bRandom(t *testing.T, seed uint64) []rtg5bCall {
	wait := []time.Duration{3 * time.Millisecond, testHolderWait, 0}[seed%3]
	loses := seed%2 == 1
	entries := 0 // without the permanent ledger
	if seed%4 < 2 {
		entries = 200
	}
	c := newClientWorldLimited(t, 21000+seed, ClientOptions{HolderWait: wait, Retirement: entries > 0}, ledgerLimits(entries))
	root := c.rootOf(roleC)
	for _, name := range []string{"a", "b", "x"} {
		c.rtg5Again(roleC, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Flags: clientFlags})
	}
	c.rtg5Again(roleB, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "d", Mode: 0o755})
	first, broken := c.ac, make(chan struct{})
	if loses {
		k, n := int64(20+seed*7%120), atomic.Int64{}
		c.net.lose.set(func(f transport.Frame) bool {
			if f.Session != first {
				return false
			}
			at := n.Add(1)
			if at == k {
				close(broken)
			}
			return at >= k
		})
	}
	var calls [2][]rtg5bCall
	var both sync.WaitGroup
	for n, i := range []int{roleB, roleC} {
		both.Go(func() {
			rng := rand.New(rand.NewPCG(seed, uint64(i)))
			for range 24 {
				call := c.rtg5bRuns(i, c.rtg5bStep(rng, i, root))
				calls[n] = append(calls[n], call)
				if call.code == fsapi.Unavailable || call.code == fsapi.IO {
					time.Sleep(3 * time.Millisecond)
				}
			}
		})
	}
	ended := make(chan struct{})
	go func() { both.Wait(); close(ended) }()
	if loses {
		select {
		case <-broken:
			c.away(roleC, first)
			time.Sleep(time.Duration(seed%5) * time.Millisecond)
			c.ac = c.net.open(roleA, roleC)
		case <-ended:
		}
	}
	<-ended
	c.until("A has nothing open", c.quiescent)
	c.net.settle()

	states, slot := c.rtg5bLedger()
	for _, call := range slices.Concat(calls[0], calls[1]) {
		what := fmt.Sprintf("seed %d, node %d, operation %d of %q to %q: %v after %d REQUESTs, slots %d to %d", seed, call.node, call.command.Operation, call.command.Name, call.command.NewName, call.code, len(call.sent), call.from, call.to)
		for n, id := range call.sent {
			_, effect := slot[id]
			last := n == len(call.sent)-1
			may := last && (call.code == fsapi.OK || call.code == fsapi.IO)
			must := last && call.code == fsapi.OK
			if effect && !may || !effect && must {
				t.Errorf("%s: REQUEST %d has an effect: %v", what, n+1, effect)
			}
		}
		at := func(holds func(rtg5bNames) bool) bool {
			for s := call.from; s <= call.to; s++ {
				if holds(states[s]) {
					return true
				}
			}
			return false
		}
		x := call.command
		switch call.code {
		case fsapi.OK, fsapi.IO, fsapi.IsDirectory, fsapi.NotDirectory:
		case fsapi.Exists:
			wanted := rtg5bName{x.Parent, x.Name}
			if x.Operation == fsapi.RenameOp {
				wanted = rtg5bName{x.Destination, x.NewName}
			}
			if !at(func(n rtg5bNames) bool { _, there := n[wanted]; return there }) {
				t.Errorf("%s: it was free all the time", what)
			}
		case fsapi.Invalid: // a directory into itself
			if x.Operation != fsapi.RenameOp || x.Destination == root {
				t.Errorf("%s", what)
			}
		case fsapi.Unavailable:
			if wait == 0 && !loses && len(call.sent) != nameTries {
				t.Errorf("%s: for no reason", what)
			}
		case fsapi.NotFound:
			if !at(func(n rtg5bNames) bool {
				_, there := n[rtg5bName{x.Parent, x.Name}]
				gone := func(dir fsapi.ObjectID) bool { return dir.Valid() && dir != root && !n.has(dir) }
				return !there && x.Operation != fsapi.Create && x.Operation != fsapi.Mkdir || gone(x.Parent) || gone(x.Destination)
			}) {
				t.Errorf("%s: it was there all the time", what)
			}
		case fsapi.NotEmpty:
			if !at(func(n rtg5bNames) bool {
				for name := range n {
					if name.parent != root {
						return true
					}
				}
				return false
			}) {
				t.Errorf("%s: it was empty all the time", what)
			}
		default:
			t.Errorf("%s", what)
		}
	}
	for name, object := range states[len(states)-1] {
		c.sees(name.parent, name.name, object)
	}
	return slices.Concat(calls[0], calls[1])
}

func (c *clientWorld) rtg5bStep(rng *rand.Rand, i int, root fsapi.ObjectID) fsapi.Command {
	dir := root
	if r := c.callsAs(i, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "d", Unreferenced: true}); r.Code == fsapi.OK {
		dir = r.Attr.Object
	}
	at := func() (fsapi.ObjectID, string) {
		return []fsapi.ObjectID{root, root, root, dir}[rng.IntN(4)], []string{"a", "b", "x"}[rng.IntN(3)]
	}
	parent, name := at()
	switch n := rng.IntN(20); {
	case n < 10:
		to, newName := at()
		x := c.renameOf(parent, name, to, newName)
		if n == 0 {
			x = c.renameOf(root, "d", to, newName)
		}
		x.NoReplace = rng.IntN(8) == 0
		return x
	case n < 14:
		return unlinkOf(parent, name)
	case n < 15:
		return rmdirOf(root, "d")
	case n < 16:
		return fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "d", Mode: 0o755}
	}
	return fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: name, Mode: 0o644, Flags: clientFlags}
}

// A REQUEST that A denied, because the name had another object, reaches A once more when the
// name has the first object again. It then fits, and A keeps nothing of a denial.
func TestRtg5bOldRequestFitsAgain(t *testing.T) {
	for _, k := range []struct{ ledger, ends bool }{{true, false}, {false, false}, {true, true}} {
		t.Run(fmt.Sprintf("ledger %v, nameless objects end %v", k.ledger, k.ends), func(t *testing.T) {
			ledger, n := k.ledger, 0
			if ledger {
				n = 64
			}
			c := newClientWorldLimited(t, 21100, ClientOptions{Retirement: ledger}, ledgerLimits(n), func(c *RoleConfig) { c.NamelessEnd = k.ends })
			root := c.rootOf(roleC)
			a, b := c.file(roleC, "a"), c.file(roleC, "b")
			var once atomic.Bool
			c.net.lose.set(func(f transport.Frame) bool {
				if c.request(f) != nil && once.CompareAndSwap(false, true) {
					c.does(roleB, c.renameOf(root, "a", root, "kept"))
					c.does(roleB, c.renameOf(root, "b", root, "a"))
				}
				return false
			})
			call := c.rtg5bRuns(roleC, unlinkOf(root, "a"))
			if call.code != fsapi.OK || len(call.sent) != 2 {
				t.Fatalf("%v, %d REQUESTs", call.code, len(call.sent))
			}
			c.net.lose.set(nil)
			c.does(roleB, c.renameOf(root, "kept", root, "a"))
			c.nameless(b)
			c.net.settle()
			slots := c.published()
			var old []sentWire
			c.net.mu.Lock()
			for _, w := range c.net.wires {
				if q := c.request(w.frame); q != nil && q.Operation == call.sent[0] {
					old = append(old, w)
				}
			}
			c.net.mu.Unlock()
			if len(old) != 1 {
				t.Fatalf("%d copies of the denied REQUEST", len(old))
			}
			again := func(what string) {
				t.Helper()
				err := c.net.carriers[roleA].Deliver(old[0].class, old[0].wire)
				c.net.settle()
				t.Logf("%s: %v", what, err)
				if c.published() != slots || !c.quiescent() {
					t.Fatalf("%s: slot %d after %d, A free %v", what, c.published(), slots, c.quiescent())
				}
			}
			c.away(roleC, c.ac)
			again("with no session")
			c.ac = c.net.open(roleA, roleC)
			again("on the next session")
			c.sees(root, "a", a)
			c.does(roleC, unlinkOf(root, "a"))
			c.nameless(a)
		})
	}
}

// C renames a file over the one that B is writing. One of the two loses its connection at
// each message in turn, and comes back or does not. No acknowledged byte is lost, the name
// has what C was told, and the other node goes on, or A says why not. With the key
// all_origin_nameless_end the written file ends where the RENAME was done: then the claims
// have every acknowledged byte, and the new file has none of them.
func TestRtg5bRenameOverAWrittenFile(t *testing.T) {
	bothEnds(t, rtg5bRenameOverAWrittenFile)
}

func rtg5bRenameOverAWrittenFile(t *testing.T, edit ...func(*RoleConfig)) {
	var mu sync.Mutex
	codes, stuck := map[string]int{}, 0
	t.Run("cuts", func(t *testing.T) {
		for _, who := range []int{roleB, roleC} {
			for _, back := range []bool{true, false} {
				for k := int64(1); k <= 28; k += 2 - int64(who-roleB) { // each of C's messages, half of B's
					t.Run(fmt.Sprintf("node %d back %v message %d", who, back, k), func(t *testing.T) {
						t.Parallel()
						write, rename, open := rtg5bCut(t, who, back, k, edit...)
						mu.Lock()
						defer mu.Unlock()
						codes["write "+write.Error()]++
						codes["rename "+rename.Error()]++
						if open {
							stuck++
						}
					})
				}
			}
		}
	})
	t.Logf("%v, %d slots open for good", codes, stuck)
	if codes["rename "+fsapi.IO.Error()] == 0 || codes["write "+fsapi.IO.Error()] == 0 || stuck == 0 || (codes["write "+fsapi.NotFound.Error()] == 0) != (len(edit) == 0) {
		t.Error("the cuts hit too little")
	}
}

func rtg5bCut(t *testing.T, who int, back bool, k int64, edit ...func(*RoleConfig)) (write, rename fsapi.Errno, open bool) {
	c := newLedgerWorld(t, 21200+uint64(who)*100+uint64(k), 200, edit...)
	root := c.rootOf(roleC)
	file, other := c.file(roleC, "file"), c.file(roleC, "new")
	c.net.settle()
	session := c.sessionOf(who)
	at := c.lost(session, k)
	acked := make([]byte, 0, 12)
	doubt := false
	var both sync.WaitGroup
	both.Go(func() {
		for n := range 12 {
			data := []byte{byte('a' + n)}
			write = c.rtg5Again(roleB, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: int64(n), Data: data}).Code
			if write != fsapi.OK {
				doubt = write == fsapi.IO
				return
			}
			acked = append(acked, data...)
		}
	})
	both.Go(func() { rename = c.rtg5Again(roleC, c.renameOf(root, "new", root, "file")).Code })
	ended := make(chan struct{})
	go func() { both.Wait(); close(ended) }()
	select {
	case <-at:
		c.away(who, session)
		if back {
			c.net.settle()
			c.net.open(roleA, who)
		}
	case <-ended:
	}
	<-ended
	c.net.settle() // no carrier sends, and so reads lose, while it is taken away
	c.net.lose.set(nil)
	c.net.settle()
	reader := roleB + roleC - who // it never lost its session
	if back {
		c.until("A has nothing open", c.quiescent)
	}
	open = !c.quiescent()
	next := c.rtg5Again(reader, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "next", Mode: 0o755}).Code
	if open != (next != fsapi.OK) || open && (next != fsapi.Unavailable || c.nodes[roleA].r.SlotWait() == nil) {
		t.Errorf("a slot is open %v: the other node hears %v, A says %v", open, next, c.nodes[roleA].r.SlotWait())
	}
	found := c.done(reader, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "file", Unreferenced: true})
	if found.Code != fsapi.OK {
		t.Fatal(found.Code)
	}
	applied := found.Attr.Object == other
	if !applied && found.Attr.Object != file || rename == fsapi.OK && !applied || rename == fsapi.Unavailable && applied || rename != fsapi.OK && rename != fsapi.Unavailable && rename != fsapi.IO {
		t.Errorf("the rename: %v, applied %v", rename, applied)
	}
	if write == fsapi.NotFound && !applied {
		t.Error("the written file is gone and the rename was not done")
	}
	data := c.done(reader, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64})
	if applied && c.namelessEnds() {
		m := c.endingModel()
		if data.Code != fsapi.NotFound || m.late != 0 {
			t.Errorf("read %v of the ended file, %d changes after its end", data.Code, m.late)
		}
		if r := c.done(reader, fsapi.Command{Operation: fsapi.Read, Object: other, Size: 64}); r.Code != fsapi.OK || len(r.Data) != 0 {
			t.Errorf("the new file: %v %q", r.Code, r.Data)
		}
		data = fsapi.Result{Data: m.data[file]} // judged as the file is below
	}
	if data.Code != fsapi.OK || !bytes.HasPrefix(data.Data, acked) || len(data.Data) > len(acked)+1 || len(data.Data) > len(acked) && !doubt {
		t.Errorf("read %v %q, acknowledged %q, then %v", data.Code, data.Data, acked, write)
	}
	return write, rename, open
}

// A goes away for good at each message of C's RENAME. Nobody hears a success that A did not
// publish, nor "not done" for one that is, and without A nothing is found or done.
func TestRtg5bSequencerGone(t *testing.T) {
	codes := map[fsapi.Errno]int{}
	for k := int64(1); k <= 18; k++ {
		c := newLedgerWorld(t, 21600+uint64(k), 200)
		root := c.rootOf(roleC)
		c.file(roleC, "file")
		other := c.file(roleC, "new")
		c.net.settle()
		at := c.lost(c.ac, k)
		var rename fsapi.Errno
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			rename = c.callsAs(roleC, fsapi.Cred{}, c.renameOf(root, "new", root, "file")).Code
		}()
		select {
		case <-at:
		case <-ended:
		}
		c.away(roleC, c.ac)
		c.away(roleB, c.sessionOf(roleB))
		<-ended
		c.net.settle()
		codes[rename]++
		applied := false
		for _, claim := range c.everyClaim() {
			for _, e := range claim.Stage.Operations[0].Entries {
				applied = applied || claim.Evidence != nil && !claim.Evidence.NoEffect && e.After.Name == "file" && e.After.Target != nil && *e.After.Target == other
			}
		}
		if rename == fsapi.OK && !applied || rename == fsapi.Unavailable && applied || rename != fsapi.OK && rename != fsapi.Unavailable && rename != fsapi.IO {
			t.Errorf("message %d: %v, applied %v", k, rename, applied)
		}
		for _, i := range []int{roleB, roleC} {
			for _, x := range []fsapi.Command{unlinkOf(root, "file"), c.renameOf(root, "file", root, "z")} {
				if code := c.callsAs(i, fsapi.Cred{}, x).Code; code != fsapi.Unavailable {
					t.Errorf("message %d, node %d without A: %v", k, i, code)
				}
			}
		}
	}
	t.Log(codes)
	if codes[fsapi.IO] == 0 || codes[fsapi.Unavailable] == 0 {
		t.Error("the cuts hit too little")
	}
}

// rtg5bUse counts what the volume's bytes are used for.
func (c *retireWorld) rtg5bUse() (names, tombs, live, nameless, total int) {
	image, total := c.image()
	for _, e := range image.Entries {
		if e.Target == nil {
			tombs++
		} else {
			names++
		}
	}
	for _, o := range image.Objects {
		if o.Attr.Nlink == 0 {
			nameless++
		} else {
			live++
		}
	}
	for _, p := range image.Payloads {
		total += int(p.Size)
	}
	return names, tombs, live, nameless, total
}

// One small document, saved again and again as programs do it: how many saves the volume
// takes, and what is still possible afterwards. A makes its checkpoints and retires all
// the time, so only the volume's own bytes count. With the key all_origin_nameless_end they
// never fill the volume: the saves go on until the ledger is full, here one of
// savesLedger IDs. The journals roll, as the daemon's do; one that does not is full first.
func TestRtg5bSavesUntilFull(t *testing.T) {
	bothEnds(t, rtg5bSavesUntilFull)
}

const savesLedger = 480 // 160 saves of three operations; without the key 131 at most fit

func rtg5bSavesUntilFull(t *testing.T, edit ...func(*RoleConfig)) {
	ends := len(edit) > 0
	if ends {
		edit = append(edit, rolls, func(c *RoleConfig) { c.Limits.Ledger = savesLedger })
	}
	const size = 1 << 10
	type editor struct {
		name string
		save func(c *retireWorld, root fsapi.ObjectID, n int, do func(fsapi.Command) fsapi.Result) fsapi.Errno
	}
	fresh := func(root fsapi.ObjectID, name string, data int, do func(fsapi.Command) fsapi.Result) fsapi.Errno {
		r := do(fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o644, Flags: clientFlags})
		if r.Code != fsapi.OK || data == 0 {
			return r.Code
		}
		return do(fsapi.Command{Operation: fsapi.Write, Object: r.Attr.Object, Data: bytes.Repeat([]byte("x"), data)}).Code
	}
	for n, e := range []editor{
		{"rename over, one temporary name", func(c *retireWorld, root fsapi.ObjectID, n int, do func(fsapi.Command) fsapi.Result) fsapi.Errno {
			if code := fresh(root, ".tmp", size, do); code != fsapi.OK {
				return code
			}
			return do(c.renameOf(root, ".tmp", root, "document")).Code
		}},
		{"rename over, a new temporary name each time", func(c *retireWorld, root fsapi.ObjectID, n int, do func(fsapi.Command) fsapi.Result) fsapi.Errno {
			name := fmt.Sprintf(".document.%06d", n)
			if code := fresh(root, name, size, do); code != fsapi.OK {
				return code
			}
			return do(c.renameOf(root, name, root, "document")).Code
		}},
		{"an empty lock file, made and removed", func(c *retireWorld, root fsapi.ObjectID, n int, do func(fsapi.Command) fsapi.Result) fsapi.Errno {
			if code := fresh(root, ".lock", 0, do); code != fsapi.OK {
				return code
			}
			return do(unlinkOf(root, ".lock")).Code
		}},
		{"one file renamed to a new name each time", func(c *retireWorld, root fsapi.ObjectID, n int, do func(fsapi.Command) fsapi.Result) fsapi.Errno {
			long := strings.Repeat("n", 240) // so that fewer do
			return do(c.renameOf(root, fmt.Sprint("log.", n, long[:min(n, 1)*240]), root, fmt.Sprint("log.", n+1, long))).Code
		}},
	} {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			c := newRetireWorld(t, 21700+uint64(n), 8, edit...)
			root := c.rootOf(roleC)
			c.does(roleB, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "of B", Mode: 0o755}) // a pass wants a frame of each origin
			do := func(x fsapi.Command) fsapi.Result {
				c.rtg5Room()
				return c.callsAs(roleC, fsapi.Cred{}, x)
			}
			if code := fresh(root, "document", size, do); code != fsapi.OK {
				t.Fatal(code)
			}
			c.does(roleC, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "log.0", Flags: clientFlags})
			saves, code := 0, fsapi.OK
			early := 0 // the volume's bytes after 40 saves
			for ; code == fsapi.OK && saves < savesLedger; saves++ {
				if code = e.save(c, root, saves, do); saves == 40 && ends {
					_, _, _, _, early = c.rtg5bUse()
				}
			}
			names, tombs, live, nameless, total := c.rtg5bUse()
			t.Logf("%d times, then %v: %d names, %d removed names, %d objects with a name, %d without, %d bytes", saves-1, code, names, tombs, live, nameless, total)
			if code != fsapi.NoSpace {
				t.Fatalf("%v", code)
			}
			if ends {
				if u := c.use(); u.IDs != savesLedger && u.Objects != savesLedger || tombs+nameless > 0 || total > early+3<<10 {
					t.Fatalf("ledger %+v, %d removed names, %d nameless objects, %d bytes after 40 saves and %d now", u, tombs, nameless, early, total)
				}
				if code := do(unlinkOf(root, "document")).Code; code != fsapi.NoSpace {
					t.Fatalf("a full ledger ends all writing: %v", code)
				}
				k := c.newest()
				view, err := c.restore(k.whole)
				if err != nil {
					t.Fatal(err)
				}
				if !k.whole.NamelessEnd() || view.Close() != nil {
					t.Fatal("the checkpoint does not say it")
				}
				return
			}
			// Everything that has a name is removed.
			image, _ := c.image()
			for _, x := range image.Entries {
				if x.Target != nil && x.Name != "." && x.Name != ".." && x.Name != "of B" {
					if code := do(unlinkOf(x.Parent, x.Name)).Code; code != fsapi.OK {
						t.Errorf("unlink of %q on the full volume: %v", x.Name, code)
					}
				}
			}
			after := fresh(root, "after", size, do)
			_, _, live, nameless, total = c.rtg5bUse()
			t.Logf("all names removed: a new file of %d bytes: %v; %d objects with a name, %d without, %d bytes", size, after, live, nameless, total)
		})
	}
}

// Another node links a file until A refuses. Unlinking must always go on, or nobody gets out
// of this. A RENAME may not fit: the test shows from how many links on.
func TestRtg5bNamesOfAFileWithManyLinks(t *testing.T) {
	c := rtg5World(t, 21800)
	volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
	file := c.file(roleC, "file")
	c.file(roleC, "other")
	links := 1
	for ; ; links++ {
		if r := c.rtg5Ends(roleB, fsapi.Cred{}, "link", fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: volume, NewName: fmt.Sprint(links)}); r.Code != fsapi.OK {
			t.Logf("%d names, then %v", links, r.Code)
			break
		}
	}
	_, _, _, _, total := c.rtg5bUse()
	t.Logf("%d bytes of the volume", total)
	fits := map[string]bool{}
	for ; links > 1 && len(fits) < 2; links-- {
		for what, x := range map[string]fsapi.Command{
			"rename of one of its names": c.renameOf(root, "file", root, "moved"),
			"rename over one of them":    c.renameOf(root, "other", root, fmt.Sprint(links-1)),
		} {
			if fits[what] {
				continue
			}
			switch r := c.rtg5Ends(roleC, fsapi.Cred{}, what, x); r.Code {
			case fsapi.OK:
				t.Logf("%s: with %d names", what, links)
				fits[what] = true
			case fsapi.NoSpace:
			default:
				t.Fatalf("%s: %v", what, r.Code)
			}
		}
		if r := c.rtg5Ends(roleC, fsapi.Cred{}, "unlink", unlinkOf(root, fmt.Sprint(links-2))); r.Code != fsapi.OK {
			t.Fatalf("unlink with %d names: %v", links, r.Code)
		}
	}
	if len(fits) < 2 {
		t.Error("a file with many names can never be renamed again")
	}
}

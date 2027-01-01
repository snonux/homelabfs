package daemoncli

// Clients at several nodes that change the same few names and files at once (task jr3; finding D5 of the October audit). The clients of the failure
// rows each have names of their own, and each is judged alone. Here a round has at most 16 calls of all clients together, in a folder of its own, and
// sim.CheckConcurrentHistory looks for one order of them that explains every answer and every read. The times of a call are taken at one place, where
// the test runs: before it is given to its client and behind the answer. So no clocks of machines are compared, and an interval is a bit longer than
// the call, which can hide a fault and cannot make one up.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/sim"
)

// sharedCall is a call in the folder Dir of the root, which no call moves or removes. A call by content finds the object of Name first. In a
// round with such calls no name goes away or changes its object.
type sharedCall struct {
	Do       string // create, mkdir, unlink, rmdir, rename; write, truncate, chmod, link; lookup, read
	Dir      string // "" for the root itself
	Name, To string
	Data     string
	Offset   int64
	Size     int64
	Mode     uint16
}

// sharedAnswer is what the client was told.
type sharedAnswer struct {
	Code  string // ok, or why not as sim.ConcurrentResult has it; "none": it had no effect; "doubt": nobody can say
	Text  string `json:",omitempty"` // of the error
	File  uint64 // the number of the file in NFS, 0 if the client is not told
	Kind  string // file or directory
	Mode  uint16
	Nlink uint64
	Size  int64
	Data  string
	Count int64
}

// sharedFile is the number that NFS has for an object (fileID of nfsfront): all that a mount shows of an identity.
func sharedFile(id fsapi.ObjectID) uint64 {
	return max(1, binary.BigEndian.Uint64(id.Allocation[:8])^binary.BigEndian.Uint64(id.Allocation[8:]))
}

// sharedNative does the calls of a client inside a daemon.
type sharedNative struct {
	root func() (fsapi.ObjectID, error)
	call func(context.Context, fsapi.Command) (fsapi.Result, error)
}

func (x *sharedNative) does(ctx context.Context, c sharedCall) sharedAnswer {
	lookup := func(parent fsapi.ObjectID, name string) (fsapi.Result, error) {
		return x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: name, Unreferenced: true})
	}
	dir, err := x.root()
	var r fsapi.Result
	if err == nil && c.Dir != "" {
		if r, err = lookup(dir, c.Dir); err == nil {
			dir = r.Attr.Object
		}
	}
	if err != nil { // the call itself was not given
		a := sharedRefusal(err, true)
		if a.Code != "over" {
			a.Code = "none"
		}
		return a
	}
	var object fsapi.ObjectID
	if slices.Contains([]string{"write", "truncate", "chmod", "link", "read"}, c.Do) {
		if r, err = lookup(dir, c.Name); err != nil {
			return sharedRefusal(err, true)
		}
		object = r.Attr.Object
	}
	command := fsapi.Command{Parent: dir, Name: c.Name}
	switch c.Do {
	case "create":
		command = createCommand(dir, c.Name)
		command.Mode = c.Mode
	case "mkdir":
		command.Operation, command.Mode = fsapi.Mkdir, c.Mode
	case "unlink":
		command.Operation = fsapi.Unlink
	case "rmdir":
		command.Operation = fsapi.Rmdir
	case "rename":
		command.Operation, command.Destination, command.DestinationMount, command.NewName = fsapi.RenameOp, dir, dir.Home, c.To
	case "write":
		command = fsapi.Command{Operation: fsapi.Write, Object: object, Offset: c.Offset, Data: []byte(c.Data)}
	case "truncate":
		command = fsapi.Command{Operation: fsapi.Truncate, Object: object, Size: c.Size}
	case "chmod":
		command = fsapi.Command{Operation: fsapi.Setattr, Object: object, Attributes: fsapi.Attributes{Mode: &c.Mode}}
	case "link":
		command = fsapi.Command{Operation: fsapi.LinkOp, Object: object, Destination: dir, DestinationMount: dir.Home, NewName: c.To}
	case "read":
		command = fsapi.Command{Operation: fsapi.Read, Object: object, Size: 64}
	case "lookup":
		command.Operation, command.Unreferenced = fsapi.Lookup, true
	}
	if r, err = x.call(ctx, command); err != nil {
		return sharedRefusal(err, c.Do == "read" || c.Do == "lookup")
	}
	a := sharedAnswer{Code: "ok", Data: string(r.Data), Count: r.Count}
	if c.Do == "read" {
		a.File = sharedFile(object)
	}
	if r.Attr != nil {
		a.File, a.Mode, a.Nlink, a.Size, a.Kind = sharedFile(r.Attr.Object), r.Attr.Mode, r.Attr.Nlink, r.Attr.Size, "file"
		if r.Attr.Kind == fsapi.Directory {
			a.Kind = "directory"
		}
	}
	return a
}

// sharedRefusal names an error. Unavailable says that the call had no effect, and that is held against the nodes: a read that shows one fails the history.
func sharedRefusal(err error, looks bool) sharedAnswer {
	a := sharedAnswer{Code: "error", Text: err.Error()}
	for code, is := range map[string][]fsapi.Errno{"exists": {fsapi.Exists}, "not_found": {fsapi.NotFound}, "not_empty": {fsapi.NotEmpty}, "type": {fsapi.IsDirectory, fsapi.NotDirectory},
		"none": {fsapi.Unavailable, fsapi.Busy}, "doubt": {fsapi.IO, fsapi.Interrupted}} {
		for _, errno := range is {
			if errors.Is(err, errno) {
				a.Code = code
			}
		}
	}
	if errors.Is(err, fsapi.Unsupported) && strings.Contains(a.Text, "A takes no client calls") {
		a.Code = "over"
	}
	if looks && a.Code == "doubt" {
		a.Code = "none"
	}
	return a
}

// sharedClient is one client of a round. A mount is a kernel, which does not say which object it renamed or removed, and whose look at a name that
// moves is several calls.
type sharedClient struct {
	name   string
	origin sim.ConcurrentOrigin
	kernel bool
	does   func(sharedCall) sharedAnswer
	over   atomic.Bool // its node gives the order now and takes no more calls of a client inside it
}

// sharedRound is a folder in which the clients work at once.
type sharedRound struct {
	t       *testing.T
	seed    uint64
	name    string
	dir     string
	content bool // writes, sizes, modes and links of files that stay; else names that come, move and go
	volume  fsapi.UUID
	gate    func() // before each call

	tick  atomic.Uint64
	begun atomic.Int64
	mu    sync.Mutex
	trace sim.ConcurrentTrace
}

// sharedStats are over all rounds.
type sharedStats struct {
	done    map[string]int // by client and kind
	refused map[string]int
	doubts  int
	met     int // pairs of calls at two nodes on one name that overlap
	rounds  int
	refuted int // rounds whose history with a fault put into it was found to have no order
}

var (
	sharedFiles   = []string{"a", "b", "f"}
	sharedFolders = []string{"d", "e"}
	sharedLinks   = []string{"x", "y"}
)

const (
	sharedFields = sim.ConcurrentIdentityField | sim.ConcurrentKindField | sim.ConcurrentNlinkField | sim.ConcurrentSizeField
	sharedCalls  = 16 // that the oracle takes, and as many reads

	sharedPatience = 10 * time.Minute // for one call that is refused again and again
)

func (r *sharedRound) path(name string) sim.ConcurrentPath {
	return sim.ConcurrentPath{Volume: r.volume, Name: name}
}

func (r *sharedRound) object(file uint64) (id fsapi.ObjectID) {
	id = fsapi.ObjectID{Home: r.volume, Allocation: fsapi.UUID{1}}
	binary.BigEndian.PutUint64(id.Allocation[8:], file)
	return id
}

// sets has the client make the folder, unless top is the one of the round before, and what is in it at first: the baseline of the history.
func (r *sharedRound) sets(c *sharedClient, top *fsapi.ObjectID) {
	r.t.Helper()
	must := func(call sharedCall) sharedAnswer {
		r.t.Helper()
		for end := time.Now().Add(5 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
			a := c.does(call)
			if a.Code == "ok" {
				return a
			}
			if a.Code != "none" || time.Now().After(end) {
				r.t.Fatalf("round %s, %s: %+v: %+v", r.name, c.name, call, a)
			}
		}
	}
	if *top == (fsapi.ObjectID{}) {
		*top = r.object(must(sharedCall{Do: "mkdir", Name: r.dir, Mode: 0o755}).File)
	}
	for _, name := range slices.Concat(sharedFiles, sharedFolders, sharedLinks) { // the round before left them
		for a := c.does(sharedCall{Do: "lookup", Dir: r.dir, Name: name}); a.Code != "not_found"; a = c.does(sharedCall{Do: "lookup", Dir: r.dir, Name: name}) {
			if a.Code == "ok" {
				must(sharedCall{Do: map[string]string{"file": "unlink", "directory": "rmdir"}[a.Kind], Dir: r.dir, Name: name})
			} else if a.Code != "none" {
				r.t.Fatalf("round %s, %s: a look at %s: %+v", r.name, c.name, name, a)
			}
		}
	}
	generation := sim.UUID(r.seed, "shared "+r.name)
	r.trace = sim.ConcurrentTrace{Version: 1, Seed: r.seed, Generation: generation, Members: []fsapi.UUID{r.volume},
		Baseline: sim.ConcurrentView{Generation: generation, CutKnown: true, Names: []sim.ConcurrentName{{Path: r.path("."), Object: *top}}}}
	links := uint64(2)
	for _, name := range append(slices.Clone(sharedFiles[:2]), sharedFolders[0]) {
		object := sim.ConcurrentObject{Kind: fsapi.Regular, Mode: 0o644, Nlink: 1}
		if name == sharedFolders[0] {
			if r.content {
				continue
			}
			object.ID = r.object(must(sharedCall{Do: "mkdir", Dir: r.dir, Name: name, Mode: 0o755}).File)
			object.Kind, object.Mode, object.Nlink, object.Parent = fsapi.Directory, 0o755, 2, *top
			links++
		} else {
			object.ID = r.object(must(sharedCall{Do: "create", Dir: r.dir, Name: name, Mode: 0o644}).File)
			object.Data = []byte("of " + name)
			object.Size = int64(len(object.Data))
			must(sharedCall{Do: "write", Dir: r.dir, Name: name, Data: string(object.Data)})
		}
		r.trace.Baseline.Names = append(r.trace.Baseline.Names, sim.ConcurrentName{Path: r.path(name), Object: object.ID})
		r.trace.Baseline.Objects = append(r.trace.Baseline.Objects, object)
	}
	r.trace.Baseline.Objects = append(r.trace.Baseline.Objects, sim.ConcurrentObject{ID: *top, Kind: fsapi.Directory, Mode: 0o755, Nlink: links, Parent: *top})
}

// picks is a random change.
func (r *sharedRound) picks(rng *rand.Rand, kernel bool) sharedCall {
	one := func(names []string) string { return names[rng.IntN(len(names))] }
	two := func(names []string) (string, string) {
		i := rng.IntN(len(names))
		return names[i], names[(i+1+rng.IntN(len(names)-1))%len(names)]
	}
	c := sharedCall{Dir: r.dir}
	if r.content {
		c.Name = one(sharedFiles[:2])
		switch rng.IntN(8) {
		case 0, 1:
			c.Do, c.Size = "truncate", rng.Int64N(12)
		case 2:
			c.Do, c.Mode = "chmod", []uint16{0o600, 0o640, 0o664}[rng.IntN(3)]
		case 3:
			c.Do, c.To = "link", one(sharedLinks)
		default:
			c.Do, c.Offset, c.Data = "write", rng.Int64N(8), strings.Repeat(string(rune('A'+rng.IntN(26))), 1+rng.IntN(8))
		}
		return c
	}
	switch rng.IntN(10) {
	case 0, 1, 2, 3:
		c.Do = "rename"
		c.Name, c.To = two(sharedFiles)
	case 4, 5:
		c.Do, c.Name = "unlink", one(sharedFiles)
	case 6, 7:
		c.Do, c.Name, c.Mode = "create", one(sharedFiles), 0o644
	case 8:
		c.Do = "rename"
		c.Name, c.To = two(sharedFolders)
	default:
		c.Do, c.Name, c.Mode = "rmdir", one(sharedFolders), 0o755
		if !kernel && rng.IntN(2) == 0 { // a mount is not told what it made
			c.Do = "mkdir"
		}
	}
	return c
}

// gives has the client do the call, and records it. It returns false if the call had no effect, and so is no part of the history.
func (r *sharedRound) gives(c *sharedClient, call sharedCall) bool {
	invoked := r.tick.Add(1)
	r.begun.Add(1)
	a := c.does(call)
	returned := r.tick.Add(1)
	if a.Code == "over" {
		c.over.Store(true)
		return true
	}
	if a.Code == "none" {
		return false
	}
	intent := sim.ConcurrentIntent{Kind: call.Do, Source: r.path(call.Name), Mode: call.Mode, Offset: call.Offset, Size: call.Size}
	if call.To != "" {
		intent.Destination = r.path(call.To)
	}
	if call.Do == "write" {
		intent.Data = []byte(call.Data)
	}
	reply := sim.ConcurrentResult{Status: "rejected", Code: a.Code, Origin: c.origin}
	switch a.Code {
	case "ok":
		reply.Status = "committed"
		switch {
		case a.File != 0:
			reply.Object = r.object(a.File)
		case call.Do != "create" && call.Do != "mkdir":
			reply.ObjectUnknown = true
		}
		if call.Do == "write" {
			reply.Count, reply.Offset = a.Count, call.Offset
		}
	case "doubt":
		reply.Status, reply.Code = "indeterminate", ""
	case "exists", "not_found", "not_empty", "type":
	default:
		r.t.Errorf("round %s, %s: %+v: %+v", r.name, c.name, call, a)
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	attempt := fmt.Sprintf("%s %d", c.name, len(r.trace.Calls))
	r.trace.Calls = append(r.trace.Calls, sim.ConcurrentCall{Attempt: attempt, Identity: sim.ConcurrentIdentity{Principal: "client", Operation: sim.UUID(r.seed, r.name+attempt)},
		Origin: c.origin, Intent: intent, Invoked: invoked, Returned: returned, Reply: &reply})
	return true
}

// looks records what the client finds at a name or in a file. Behind all calls it holds all that it is told of.
func (r *sharedRound) looks(c *sharedClient, do, name string, behind bool) (a sharedAnswer) {
	invoked := r.tick.Add(1)
	a = c.does(sharedCall{Do: do, Dir: r.dir, Name: name})
	returned := r.tick.Add(1)
	p := sim.ConcurrentProbe{Kind: do, Path: r.path(name), Code: a.Code}
	switch a.Code {
	case "none", "over":
		return a
	case "not_found":
	case "ok":
		if do == "read" {
			p.Path, p.Object, p.Length, p.Data = sim.ConcurrentPath{}, r.object(a.File), 64, []byte(a.Data)
			break
		}
		p.Observed = sim.ConcurrentObject{ID: r.object(a.File), Kind: fsapi.Regular, Mode: a.Mode, Nlink: a.Nlink, Size: a.Size}
		p.Fields = sharedFields
		if behind || r.content {
			p.Fields |= sim.ConcurrentModeField // a kernel sets the mode of a new file in a second call
		} else if c.kernel {
			p.Fields = sim.ConcurrentIdentityField | sim.ConcurrentKindField
		}
		if a.Kind == "directory" {
			p.Observed.Kind = fsapi.Directory
			p.Fields &^= sim.ConcurrentSizeField
		}
		for field, zero := range map[sim.ConcurrentFields]func(){sim.ConcurrentModeField: func() { p.Observed.Mode = 0 }, sim.ConcurrentNlinkField: func() { p.Observed.Nlink = 0 }, sim.ConcurrentSizeField: func() { p.Observed.Size = 0 }} {
			if p.Fields&field == 0 {
				zero() // the oracle takes no value that it does not compare
			}
		}
	default:
		r.t.Errorf("round %s, %s: %s of %s: %+v", r.name, c.name, do, name, a)
		return a
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.trace.Reads) < sharedCalls {
		r.trace.Reads = append(r.trace.Reads, sim.ConcurrentRead{ID: fmt.Sprintf("look %d of %s", len(r.trace.Reads), c.name), Origin: c.origin, Invoked: invoked, Returned: returned, Probe: &p})
	}
	return a
}

// works has all clients change the folder at once, each with the same number of calls and one look in the middle.
func (r *sharedRound) works(clients []*sharedClient) {
	var all sync.WaitGroup
	for i, c := range clients {
		all.Go(func() {
			rng := rand.New(rand.NewPCG(r.seed, uint64(i)+1)) //nolint:gosec // a small number, and no secret
			each := sharedCalls / len(clients)
			for n := range each {
				call := r.picks(rng, c.kernel)
				for patience := sharedPatience; ; time.Sleep(100 * time.Millisecond) {
					r.gate()
					start := time.Now()
					if r.gives(c, call) {
						break
					}
					if patience -= time.Since(start) + 100*time.Millisecond; patience < 0 {
						r.t.Errorf("round %s, %s: %+v was never done", r.name, c.name, call)
						return
					}
				}
				if c.over.Load() {
					return
				}
				if n == each/2 {
					r.gate()
					if name := sharedFiles[rng.IntN(2)]; r.content && rng.IntN(2) == 0 {
						r.looks(c, "read", name, false)
					} else {
						r.looks(c, "lookup", name, false)
					}
				}
			}
		})
	}
	all.Wait()
}

// judged looks at every name when all calls have ended, and asks the oracle.
func (r *sharedRound) judged(clients []*sharedClient, all *sharedStats) {
	t := r.t
	t.Helper()
	clients = slices.DeleteFunc(slices.Clone(clients), func(c *sharedClient) bool { return c.over.Load() })
	names := slices.Concat(sharedFiles, sharedFolders)
	if r.content {
		names = slices.Concat(sharedFiles[:2], sharedLinks)
	}
	for n, name := range names {
		c, other := clients[n%len(clients)], clients[(n+1)%len(clients)]
		a := r.looks(c, "lookup", name, true)
		for end := time.Now().Add(time.Minute); a.Code == "none" && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			a = r.looks(c, "lookup", name, true)
		}
		if a.Code == "none" {
			t.Errorf("round %s: %s does not say what %s is: %s", r.name, c.name, name, a.Text)
		}
		if a.Code == "ok" && a.Kind == "file" {
			r.looks(other, "read", name, true)
		}
	}
	if t.Failed() {
		r.tells()
		t.FailNow()
	}
	doubts := 0
	for i, call := range r.trace.Calls {
		who, _, _ := strings.Cut(call.Attempt, " ")
		switch call.Reply.Status {
		case "committed":
			all.done[who+" "+call.Intent.Kind]++
		case "indeterminate":
			doubts++
		default:
			all.refused[call.Intent.Kind+" "+call.Reply.Code]++
		}
		for _, other := range r.trace.Calls[:i] {
			if other.Origin != call.Origin && other.Invoked < call.Returned && call.Invoked < other.Returned && (other.Intent.Source == call.Intent.Source || other.Intent.Destination == call.Intent.Source || other.Intent.Source == call.Intent.Destination) {
				all.met++
			}
		}
	}
	all.doubts += doubts
	all.rounds++
	start := time.Now()
	report := sim.CheckConcurrentHistory(t.Context(), r.trace, sim.ConcurrentLimits{States: 1_000_000})
	t.Logf("round %s, seed %d: %d calls, %d in doubt, %d reads: %s after %d states, %v", r.name, r.seed, len(r.trace.Calls), doubts, len(r.trace.Reads), report.Verdict, report.States, time.Since(start).Round(time.Millisecond))
	if report.Verdict != sim.ConcurrentPass {
		r.tells()
		t.Fatalf("round %s: %s: %s", r.name, report.Verdict, report.Reason)
	}
	if doubts == 0 {
		r.refutes(all)
	}
}

// refutes puts a fault into this very history, and counts whether the oracle sees it: the last look at a name that is there finds nothing. In some
// histories another order explains even that, and in some there are too many orders to try, so not every round counts.
func (r *sharedRound) refutes(all *sharedStats) {
	wrong := r.trace.Clone()
	for i := len(wrong.Reads) - 1; i >= 0; i-- {
		if p := wrong.Reads[i].Probe; p.Kind == "lookup" && p.Code == "ok" {
			wrong.Reads[i].Probe = &sim.ConcurrentProbe{Kind: p.Kind, Path: p.Path, Code: "not_found"}
			if sim.CheckConcurrentHistory(r.t.Context(), wrong, sim.ConcurrentLimits{States: 200_000}).Verdict == sim.ConcurrentFail {
				all.refuted++
			}
			return
		}
	}
}

func (r *sharedRound) tells() {
	for _, c := range r.trace.Calls {
		r.t.Logf("%s [%d %d] %s %s %s %q at %d, size %d, mode %o: %+v", c.Attempt, c.Invoked, c.Returned, c.Intent.Kind, c.Intent.Source.Name, c.Intent.Destination.Name, c.Intent.Data, c.Intent.Offset, c.Intent.Size, c.Intent.Mode, *c.Reply)
	}
	for _, l := range r.trace.Reads {
		r.t.Logf("%s [%d %d] %+v", l.ID, l.Invoked, l.Returned, *l.Probe)
	}
}

// said holds that the rounds were what they are for.
func (s *sharedStats) said(t *testing.T, clients []*sharedClient) {
	t.Helper()
	t.Logf("%d rounds, and %d of them refuted with a fault put in; %d pairs of calls at two nodes met at one name; %d calls in doubt\ndone: %v\nrefused: %v", s.rounds, s.refuted, s.met, s.doubts, s.done, s.refused)
	if s.met == 0 || s.refuted == 0 {
		t.Error("no two nodes were at one name at once, or the oracle took every fault")
	}
	for _, c := range clients {
		names, content := 0, 0
		for what, n := range s.done {
			if who, kind, _ := strings.Cut(what, " "); who == c.name {
				if slices.Contains([]string{"rename", "unlink", "create", "mkdir", "rmdir"}, kind) {
					names += n
				} else {
					content += n
				}
			}
		}
		if names == 0 || content == 0 {
			t.Errorf("%s changed %d names and %d files", c.name, names, content)
		}
	}
}

// sharedRaw is a mount as NFS calls without a kernel. Each change, and each look at a name, is one call.
type sharedRaw struct {
	rpc   *rpcClient
	root  []byte
	limit time.Duration // of the cluster, for a call that is to come again
}

func (r *sharedRaw) does(c sharedCall) sharedAnswer {
	dir := r.root
	word := func(attr []byte, n int) uint32 { return binary.BigEndian.Uint32(attr[4*n:]) }
	shows := func(attr []byte) sharedAnswer {
		a := sharedAnswer{Code: "ok", Kind: "file", Mode: uint16(word(attr, 1)), Nlink: uint64(word(attr, 2)), Size: int64(word(attr, 6)), File: binary.BigEndian.Uint64(attr[52:])} //nolint:gosec // small
		if word(attr, 0) == 2 {
			a.Kind = "directory"
		}
		return a
	}
	find := func(name string) ([]byte, sharedAnswer) {
		body, a := r.calls(3, opaque(opaque(nil, dir), []byte(name)))
		if a.Code != "ok" {
			return nil, a
		}
		n := binary.BigEndian.Uint32(body)
		return bytes.Clone(body[4 : 4+n]), shows(body[4+n+4:])
	}
	if c.Dir != "" {
		at, a := find(c.Dir)
		if a.Code != "ok" {
			return sharedAnswer{Code: "none", Text: a.Text}
		}
		dir = at
	}
	entry := opaque(opaque(nil, dir), []byte(c.Name))
	var file []byte
	is := sharedAnswer{}
	if slices.Contains([]string{"write", "truncate", "chmod", "link", "read", "lookup"}, c.Do) {
		if file, is = find(c.Name); is.Code != "ok" || c.Do == "lookup" {
			return is
		}
	}
	sattr := func(mode, size int64) (args []byte) {
		if args = be32(nil, 0); mode >= 0 {
			args = be32(be32(nil, 1), uint32(mode)) //nolint:gosec // small
		}
		args = be32(be32(args, 0), 0)
		if size < 0 {
			args = be32(args, 0)
		} else {
			args = be32(be32(be32(args, 1), 0), uint32(size)) //nolint:gosec // small
		}
		return be32(be32(args, 0), 0)
	}
	var body []byte
	a := sharedAnswer{}
	switch c.Do {
	case "create":
		if body, a = r.calls(8, append(be32(entry, 1), sattr(int64(c.Mode), -1)...)); a.Code == "ok" { // GUARDED
			return shows(body[8+binary.BigEndian.Uint32(body[4:])+4:])
		}
	case "mkdir":
		if body, a = r.calls(9, append(entry, sattr(int64(c.Mode), -1)...)); a.Code == "ok" {
			return shows(body[8+binary.BigEndian.Uint32(body[4:])+4:])
		}
	case "unlink":
		_, a = r.calls(12, entry)
	case "rmdir":
		_, a = r.calls(13, entry)
	case "rename":
		_, a = r.calls(14, opaque(opaque(entry, dir), []byte(c.To)))
	case "write":
		if body, a = r.calls(7, opaque(be32(be32(be32(be32(opaque(nil, file), 0), uint32(c.Offset)), uint32(len(c.Data))), 2), []byte(c.Data))); a.Code == "ok" { //nolint:gosec // small
			wcc := 4
			if binary.BigEndian.Uint32(body) == 1 {
				wcc += 24
			}
			if binary.BigEndian.Uint32(body[wcc:]) == 1 {
				wcc += 84
			}
			a.Count, a.File = int64(binary.BigEndian.Uint32(body[wcc+4:])), is.File
		}
	case "truncate":
		_, a = r.calls(2, be32(append(opaque(nil, file), sattr(-1, c.Size)...), 0))
		a.File = is.File
	case "chmod":
		_, a = r.calls(2, be32(append(opaque(nil, file), sattr(int64(c.Mode), -1)...), 0))
		a.File = is.File
	case "link":
		_, a = r.calls(15, opaque(opaque(opaque(nil, file), dir), []byte(c.To)))
		a.File = is.File
	case "read":
		if body, a = r.calls(6, be32(be32(be32(opaque(nil, file), 0), 0), 64)); a.Code == "ok" {
			body = body[4+84:]
			a.File, a.Data = is.File, string(body[12:12+binary.BigEndian.Uint32(body)])
		}
	}
	return a
}

// calls is one NFS call, again for as long as the daemon says that it is to come again.
func (r *sharedRaw) calls(proc uint32, args []byte) ([]byte, sharedAnswer) {
	for end := time.Now().Add(max(r.limit, time.Minute)); ; time.Sleep(20 * time.Millisecond) {
		_ = r.rpc.conn.SetDeadline(time.Now().Add(30 * time.Second))
		body, err := r.rpc.call(100003, 3, proc, args)
		if err != nil || len(body) < 4 {
			return nil, sharedAnswer{Code: "error", Text: fmt.Sprintf("procedure %d: %v", proc, err)}
		}
		st := binary.BigEndian.Uint32(body)
		if comesAgain(st) && time.Now().Before(end) {
			continue
		}
		code := map[uint32]string{0: "ok", 2: "not_found", 17: "exists", 20: "type", 21: "type", 66: "not_empty"}[st]
		return body[4:], sharedAnswer{Code: cmp.Or(code, "error"), Text: fmt.Sprintf("procedure %d: status %d", proc, st)}
	}
}

// sharedClientOf is a client inside a daemon of this process.
func sharedClientOf(s *catchUpCluster, m int) func(context.Context, sharedCall) sharedAnswer {
	return (&sharedNative{root: func() (fsapi.ObjectID, error) { return s.serves[m].node.Client().Root() }, call: func(ctx context.Context, c fsapi.Command) (fsapi.Result, error) {
		c.Mount = uuidN(7)
		request := fsapi.NewRequest(clientRoot)
		if err := s.serves[m].node.Client().Dispatch(ctx, request, c); err != nil {
			return fsapi.Result{}, err
		}
		r, err := request.Completion().Wait(ctx)
		if err == nil && r.Code != fsapi.OK {
			err = r.Code
		}
		return r, err
	}}).does
}

// sharedAt is a client at node m.
func sharedAt(name string, m, n int, kernel bool, does func(sharedCall) sharedAnswer) *sharedClient {
	return &sharedClient{name: name + "-" + string(rune('A'+m)) + itoa(n), origin: sim.ConcurrentOrigin{Node: uuidN(byte(1 + m)), Incarnation: uuidN(byte(201 + m))}, kernel: kernel, does: does} //nolint:gosec // small
}

// sharedRun are rounds one after the other, by turns on names and on files. Two of four rounds are for the first two clients alone: the oracle can
// try every order of such a history.
type sharedRun struct {
	t      *testing.T
	volume fsapi.UUID
	all    *sharedStats
	rounds int
	// The folder of the rounds. The volume of a lab has room for 64 KiB and keeps some of it for each name that it ever had, so each round takes the
	// names of the one before, unless a call of that one is in doubt and may still come.
	dir string
	top fsapi.ObjectID
}

func newSharedRun(t *testing.T, volume fsapi.UUID) *sharedRun {
	return &sharedRun{t: t, volume: volume, all: &sharedStats{done: map[string]int{}, refused: map[string]int{}}}
}

func (s *sharedRun) next(clients []*sharedClient) *sharedRound {
	n := s.rounds
	s.rounds++
	if s.dir == "" {
		s.dir, s.top = "s"+itoa(n), fsapi.ObjectID{}
	}
	r := &sharedRound{t: s.t, seed: uint64(4000 + n), name: itoa(n), dir: s.dir, content: n%2 == 1, volume: s.volume, gate: func() {}} //nolint:gosec // small
	r.sets(clients[0], &s.top)
	return r
}

func (s *sharedRun) judges(r *sharedRound, clients []*sharedClient) {
	s.t.Helper()
	before := s.all.doubts
	r.judged(clients, s.all)
	if s.all.doubts != before {
		s.dir = ""
	}
}

func (s *sharedRun) does(rounds int, clients []*sharedClient) {
	for range rounds {
		now := clients
		if s.rounds%4 >= 2 {
			now = clients[:min(2, len(clients))]
		}
		r := s.next(now)
		r.works(now)
		s.judges(r, now)
	}
}

// across is a round in which fault comes while the clients work, and then ends. If stop is set no client begins a call behind the fault until it has ended.
func (s *sharedRun) across(clients []*sharedClient, stop bool, fault, ends func()) {
	s.t.Helper()
	r := s.next(clients)
	var stopped atomic.Bool
	over, done := make(chan struct{}), make(chan struct{})
	r.gate = func() {
		if stopped.Load() {
			<-over
		}
	}
	go func() { defer close(done); r.works(clients) }()
	for r.begun.Load() < int64(2*len(clients)) {
		select {
		case <-done:
			s.t.Fatal("the round was over before the fault")
		case <-time.After(5 * time.Millisecond):
		}
	}
	func() {
		defer close(over)
		fault()
		stopped.Store(stop)
		ends()
	}()
	<-done
	s.judges(r, clients)
}

// Three real daemons, and two clients each inside B and C on the same names at once. The kernels and the faults are in TestLabRowSharedNamesThreeVMs and its neighbour.
func TestClientsShareNames(t *testing.T) {
	s := newClientCluster(t)
	for m := range s.configs {
		withLabRetirement(&s.configs[m])
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.run(retentionServeOptions)
	var clients []*sharedClient
	for n := range 4 {
		m := 2 - n%2
		does := sharedClientOf(s, m)
		clients = append(clients, sharedAt("client", m, n/2, false, func(c sharedCall) sharedAnswer { return does(t.Context(), c) }))
	}
	run := newSharedRun(t, uuidN(7))
	run.does(12, clients)
	run.all.said(t, clients)
}

// The same with the volume mounted at A and at C, as NFS calls without a kernel. With an export no client goes inside a daemon, and B has none
// here (TestThreeMountsShareNames).
func TestMountsShareNames(t *testing.T) {
	x := startLabMounts(t, withLabRetirement)
	var clients []*sharedClient
	for _, m := range []int{2, 0} {
		clients = append(clients, sharedAt("mount", m, 0, false, (&sharedRaw{rpc: x.rpc[m], root: x.root, limit: x.limit}).does))
	}
	run := newSharedRun(t, uuidN(7))
	run.does(12, clients)
	run.all.said(t, clients)
}

package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func newTakeoverMount(t *testing.T, seed uint64) *labMountWorld {
	t.Helper()
	w := &labMountWorld{clientWorld: newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, ReplyTimeout: gcWait, Barriers: true, LabMount: true, Retirement: true, LabTakeover: true}, ledgerLimits(2000))}
	var err, rootErr error
	w.mount, err = w.clients[roleC].LabMount(t.Context())
	w.root, rootErr = w.clients[roleC].Root()
	if err = errors.Join(err, rootErr); err != nil {
		t.Fatal(err)
	}
	return w
}

// begins runs q beside the test, and its result comes on the channel.
func (w *labMountWorld) begins(q fsapi.Command) <-chan fsapi.Result {
	q.Mount = w.root.Home
	out := make(chan fsapi.Result, 1)
	go func() { out <- w.mount.call(w.t.Context(), fsapi.Cred{}, q) }()
	return out
}

func (w *labMountWorld) waits(what string, out <-chan fsapi.Result) {
	w.t.Helper()
	select {
	case r := <-out:
		w.t.Fatalf("%s: answered %v with no session", what, r.Code)
	case <-time.After(5 * doubtPause):
	}
}

func (w *labMountWorld) told(what string, out <-chan fsapi.Result) fsapi.Result {
	w.t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(gcWait):
		w.t.Fatalf("%s: no answer", what)
		return fsapi.Result{}
	}
}

// The session with A is lost at each message of a CREATE and comes back. The caller hears nothing before that, and then the truth: a
// CREATE that is told as not done can be done, and one that is told as done is there.
func TestLabMountOverALostSession(t *testing.T) {
	tried := int64(0)
	for k := int64(1); k <= 6; k++ {
		w := newTakeoverMount(t, 90300+uint64(k))
		w.net.settle()
		seen := w.cutAt(k)
		out := w.begins(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: "file", Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}})
		for end := time.Now().Add(gcWait); seen() < k && len(out) == 0 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		if seen() < k {
			break // the CREATE needs fewer messages
		}
		w.net.lose.set(nil)
		w.net.settle()
		if w.mount.Failed() {
			t.Fatalf("message %d: the mount ended", k)
		}
		w.ac = w.net.open(roleA, roleC)
		r := w.told("the CREATE", out)
		tried = k
		if r.Code == fsapi.Unavailable { // as a client that asks again
			r = w.do(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: "file", Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}})
		}
		if r.Code != fsapi.OK || r.Attr == nil {
			t.Fatalf("message %d: %v", k, r.Code)
		}
		if got := w.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: w.root, Name: "file"}); got.Attr.Object != r.Attr.Object {
			t.Fatalf("message %d: another file is there", k)
		}
		if n := w.clients[roleC].open.Load(); n != 0 {
			t.Fatalf("message %d: %d changes are still in doubt", k, n)
		}
		if r := w.syncDir(); r.Code != fsapi.OK {
			t.Fatalf("message %d: the sync behind it: %v", k, r.Code)
		}
	}
	if tried < 3 { // the REQUEST, its reply, and one behind them
		t.Errorf("only %d messages were lost", tried)
	}
}

// With no session a sync has no answer, and the next session gives it one.
func TestLabMountSyncOverALostSession(t *testing.T) {
	w := newTakeoverMount(t, 90320)
	w.file("file")
	w.net.settle()
	w.cutAt(1)
	out := w.begins(fsapi.Command{Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability})
	w.waits("the sync", out)
	if w.mount.Failed() || !w.mount.Away() {
		t.Fatalf("failed %v, away %v", w.mount.Failed(), w.mount.Away())
	}
	w.net.lose.set(nil)
	w.net.settle()
	w.ac = w.net.open(roleA, roleC)
	if r := w.told("the sync", out); r.Code != fsapi.OK || w.mount.Away() {
		t.Fatalf("%v, away %v", r.Code, w.mount.Away())
	}
}

// A daemon that stops must not wait for the takeover: the calls that wait end, with IO, as nobody knows what became of them.
func TestLabMountQuitEndsTheWait(t *testing.T) {
	w := newTakeoverMount(t, 90330)
	w.file("file")
	w.net.settle()
	w.cutAt(1)
	out := w.begins(fsapi.Command{Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability})
	w.waits("the sync", out)
	w.mount.Quit()
	w.mount.Quit()
	if r := w.told("the sync", out); r.Code != fsapi.IO {
		t.Fatal(r.Code)
	}
}

// A change was done, and the etcd gate ended before its caller was told. The mount waits for the next authority instead of an end with IO.
func TestLabMountOverAGateThatEnds(t *testing.T) {
	w := newTakeoverMount(t, 90340)
	g := &EtcdGate{node: w.hosts[roleC], changed: make(chan struct{})}
	w.nodes[roleC].r.etcdGate = g
	hash := w.nodes[roleC].r.hashNow()
	g.Open(hash)
	w.closesAtRequest(g)
	before := w.published()
	out := w.begins(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: "file", Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}})
	w.until("the file to be published", func() bool { return w.published() == before+1 })
	w.waits("the CREATE at the closed gate", out)
	g.End(hash)
	w.waits("the CREATE behind the end", out)
	if n := w.clients[roleC].open.Load(); n != 1 || w.mount.Failed() {
		t.Fatalf("%d changes in doubt, failed %v", n, w.mount.Failed())
	}
	w.mount.Quit()
	if r := w.told("the CREATE", out); r.Code != fsapi.IO || w.clients[roleC].open.Load() != 0 {
		t.Fatalf("%v, %d changes in doubt", r.Code, w.clients[roleC].open.Load())
	}
}

// What the caller of a change in doubt is told behind a takeover.
func TestToldByTheLostSequencer(t *testing.T) {
	write := fsapi.Command{Operation: fsapi.Write, Data: []byte("bytes")}
	for name, c := range map[string]struct {
		q     fsapi.Command
		a     nextview.Answer
		found bool
		code  fsapi.Errno
		known bool
	}{
		"nobody has it: it was not done, and never will be": {write, nextview.Answer{}, false, fsapi.Unavailable, true},
		"done":                        {write, nextview.Answer{Value: record.GrantResult{AcceptedBytes: 5}}, true, fsapi.OK, false},
		"done, but not all bytes":     {write, nextview.Answer{Value: record.GrantResult{AcceptedBytes: 4}}, true, fsapi.IO, true},
		"refused":                     {write, nextview.Answer{NoEffect: true, Value: record.GrantResult{Code: uint16(fsapi.NoSpace)}}, true, fsapi.NoSpace, true},
		"without effect, and no code": {write, nextview.Answer{NoEffect: true}, true, fsapi.Unavailable, true},
		"a name is gone":              {fsapi.Command{Operation: fsapi.Unlink}, nextview.Answer{}, true, fsapi.OK, true},
		"a new directory":             {fsapi.Command{Operation: fsapi.Mkdir}, nextview.Answer{}, true, fsapi.OK, false},
	} {
		if r, known := toldBy(c.q, c.a, c.found); r.Code != c.code || known != c.known {
			t.Errorf("%s: %v, known %v", name, r.Code, known)
		}
	}
}

func TestSyncLost(t *testing.T) {
	for _, err := range []error{origin.ErrUncertain, origin.ErrFull, origin.ErrRefused} {
		if !syncLost(errors.Join(errors.New("a sync"), err)) {
			t.Errorf("%v can be cured", err)
		}
	}
	if syncLost(errors.New("no session")) {
		t.Error("a lost session ends the mount")
	}
}

// Two options never go together: a node that returns has no history of what it was told.
func TestLabTakeoverNeedsItsOptions(t *testing.T) {
	good := ClientOptions{Barriers: true, LabMount: true, Retirement: true, LabTakeover: true}
	for name, edit := range map[string]func(*ClientOptions){
		"no mount":      func(o *ClientOptions) { o.LabMount = false },
		"no retirement": func(o *ClientOptions) { o.Retirement = false },
		"a restart":     func(o *ClientOptions) { o.LabRestart = true },
	} {
		o := good
		edit(&o)
		if _, err := new(Node).prepareClient(ReplicationConfig{OrderedReplica: true, Client: &o}); err == nil {
			t.Error(name)
		}
	}
}

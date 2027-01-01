package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

type labMountWorld struct {
	*clientWorld
	mount *LabMount
	relay *LabRelay
	root  fsapi.ObjectID
}

func newLabMount(t *testing.T, seed uint64) *labMountWorld {
	t.Helper()
	w := &labMountWorld{clientWorld: newClientWorldWith(t, seed, ClientOptions{Barriers: true, LabMount: true, ReplyTimeout: gcWait})}
	var errA, errC, errRoot error
	w.mount, errC = w.clients[roleC].LabMount(t.Context())
	w.relay, errA = w.clients[roleA].LabRelay()
	w.root, errRoot = w.clients[roleC].Root()
	if err := errors.Join(errA, errC, errRoot); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *labMountWorld) as(cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	w.t.Helper()
	q.Mount = w.root.Home
	r := fsapi.NewRequest(cred)
	if err := w.mount.Dispatch(w.t.Context(), r, q); err != nil {
		w.t.Fatal(err)
	}
	out, err := r.Completion().Wait(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *labMountWorld) do(q fsapi.Command) fsapi.Result { w.t.Helper(); return w.as(fsapi.Cred{}, q) }

func (w *labMountWorld) ok(q fsapi.Command) fsapi.Result {
	w.t.Helper()
	r := w.do(q)
	if r.Code != fsapi.OK {
		w.t.Fatalf("operation %d %q: %v", q.Operation, q.Name, r.Code)
	}
	return r
}

func (w *labMountWorld) file(name string) fsapi.ObjectID {
	w.t.Helper()
	return w.ok(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: name, Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true}}).Attr.Object
}

func (w *labMountWorld) syncDir() fsapi.Result {
	w.t.Helper()
	return w.do(fsapi.Command{Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability})
}

// The volume has an answer for its root as soon as it can be mounted, only C has
// it, and nobody but the lab export may dispatch.
func TestLabMountStart(t *testing.T) {
	w := newLabMount(t, 90201)
	if a := w.ok(fsapi.Command{Operation: fsapi.Getattr, Object: w.root}).Attr; a.Kind != fsapi.Directory || a.Mode != 0o755 {
		t.Fatalf("root %+v", a)
	}
	if again, err := w.clients[roleC].LabMount(t.Context()); err != nil || again != w.mount || w.published() != 1 {
		t.Fatalf("again: %v, %d changes", err, w.published())
	}
	for _, i := range []int{roleA, roleB} {
		if _, err := w.clients[i].LabMount(t.Context()); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("node %d has the mount: %v", i, err)
		}
	}
	for _, i := range []int{roleB, roleC} {
		if _, err := w.clients[i].LabRelay(); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("node %d relays: %v", i, err)
		}
	}
	if _, err := w.dispatch(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: w.root}); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a caller beside the export: %v", err)
	}
	if _, err := w.clients[roleC].LabEndpoint(); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("the other lab profile: %v", err)
	}
}

func TestLabMountHandles(t *testing.T) {
	w := newLabMount(t, 90202)
	f := w.file("file")
	open := func(a fsapi.AccessMode) fsapi.Result {
		return w.ok(fsapi.Command{Operation: fsapi.Open, Object: f, Flags: fsapi.OpenFlags{Access: a}})
	}
	out := open(fsapi.WriteOnly)
	if r := w.ok(fsapi.Command{Operation: fsapi.Write, Handle: out.Handle, Generation: out.Generation, Data: []byte("bytes")}); r.Count != 5 {
		t.Fatalf("wrote %d", r.Count)
	}
	w.ok(fsapi.Command{Operation: fsapi.Sync, Handle: out.Handle, Generation: out.Generation, Durability: fsapi.FileDurability})
	in := open(fsapi.ReadOnly)
	read := fsapi.Command{Operation: fsapi.Read, Handle: in.Handle, Generation: in.Generation, Size: 64}
	if r := w.ok(read); string(r.Data) != "bytes" {
		t.Fatalf("read %q", r.Data)
	}
	for name, x := range map[string]struct {
		q    fsapi.Command
		want fsapi.Errno
	}{
		"write by a handle to read": {fsapi.Command{Operation: fsapi.Write, Handle: in.Handle, Generation: in.Generation, Data: []byte("x")}, fsapi.Permission},
		"read by a handle to write": {fsapi.Command{Operation: fsapi.Read, Handle: out.Handle, Generation: out.Generation, Size: 1}, fsapi.Permission},
		"another object":            {fsapi.Command{Operation: fsapi.Read, Handle: in.Handle, Generation: in.Generation, Object: w.root, Size: 1}, fsapi.Stale},
		"another generation":        {fsapi.Command{Operation: fsapi.Read, Handle: in.Handle, Generation: fsapi.UUID{7}, Size: 1}, fsapi.Stale},
		"a directory":               {fsapi.Command{Operation: fsapi.Open, Object: w.root, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}, fsapi.IsDirectory},
		"an open that truncates":    {fsapi.Command{Operation: fsapi.Open, Object: f, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly, Truncate: true}}, fsapi.Unsupported},
		"statfs":                    {fsapi.Command{Operation: fsapi.Statfs, Object: w.root}, fsapi.Unsupported},
	} {
		if r := w.do(x.q); r.Code != x.want {
			t.Errorf("%s: %v, want %v", name, r.Code, x.want)
		}
	}
	for _, h := range []fsapi.Result{in, out} {
		w.ok(fsapi.Command{Operation: fsapi.Release, Handle: h.Handle, Generation: h.Generation})
	}
	if r := w.do(read); r.Code != fsapi.Stale || len(w.mount.handles) != 0 {
		t.Fatalf("read by a closed handle: %v, %d open", r.Code, len(w.mount.handles))
	}
}

// A CREATE that may find a file, a truncation as open(2) sends it, and touch.
func TestLabMountCreateTruncateTouch(t *testing.T) {
	w := newLabMount(t, 90203)
	f := w.file("file")
	w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("bytes")})
	if again := w.file("file"); again != f {
		t.Fatal("CREATE made a second file")
	}
	made := fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: "file", Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}}
	if r := w.do(made); r.Code != fsapi.Exists {
		t.Fatalf("exclusive: %v", r.Code)
	}
	w.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: "dir", Mode: 0o755})
	made.Name, made.Flags = "dir", fsapi.OpenFlags{Access: fsapi.WriteOnly, Create: true, Truncate: true}
	if r := w.do(made); r.Code != fsapi.Exists {
		t.Fatalf("CREATE over a directory: %v", r.Code)
	}
	made.Name = "file"
	if a := w.ok(made).Attr; a.Object != f || a.Size != 0 {
		t.Fatalf("CREATE with a truncation: %+v", a)
	}
	before := w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("more")}).Attr
	a := w.ok(fsapi.Command{Operation: fsapi.Truncate, Object: f, Size: 2, TruncateTimes: fsapi.TruncateTimes{MtimeNow: true}}).Attr
	if a.Size != 2 || a.Mtime == before.Mtime {
		t.Fatalf("truncated: %+v", a)
	}
	start := time.Now().Unix()
	a = w.ok(fsapi.Command{Operation: fsapi.Setattr, Object: f, Attributes: fsapi.Attributes{AtimeNow: true, MtimeNow: true}}).Attr
	if a.Atime.Seconds < start || a.Mtime != a.Atime {
		t.Fatalf("touched: %+v", a)
	}
	other := fsapi.Cred{UID: 1000, GID: 1000}
	if r := w.as(other, fsapi.Command{Operation: fsapi.Setattr, Object: f, Attributes: fsapi.Attributes{MtimeNow: true}}); r.Code != fsapi.Permission || r.NotOwner {
		t.Fatalf("touched by another user: %v", r.Code)
	}
	if r := w.as(other, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("x")}); r.Code != fsapi.Permission {
		t.Fatalf("written by another user: %v", r.Code)
	}
}

// Every change can be synced until the bound, one barrier serves all that ended
// before it, and beyond the bound a change is refused before it has an effect.
func TestLabMountBarriers(t *testing.T) {
	w := newLabMount(t, 90204)
	c := w.clients[roleC]
	if r := w.syncDir(); r.Code != fsapi.OK || c.syncs.Load() != 1 {
		t.Fatalf("first: %v, %d barriers", r.Code, c.syncs.Load())
	}
	f := w.file("file")
	w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("a")})
	for range 3 {
		if r := w.syncDir(); r.Code != fsapi.OK || c.syncs.Load() != 2 {
			t.Fatalf("shared: %v, %d barriers", r.Code, c.syncs.Load())
		}
	}
	n := w.published()
	for ; ; n++ {
		r := w.do(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte{byte(n)}})
		if r.Code == fsapi.NoSpace {
			break
		}
		if s := w.syncDir(); r.Code != fsapi.OK || s.Code != fsapi.OK {
			t.Fatalf("change %d: %v, sync %v", n+1, r.Code, s.Code)
		}
	}
	if n < 60 || n > uint64(w.mount.client.barrierLimit) || w.published() != n || w.mount.Failed() {
		t.Fatalf("%d changes, %d published, failed %v", n, w.published(), w.mount.Failed())
	}
	if r := w.ok(fsapi.Command{Operation: fsapi.Read, Object: f, Size: 9}); !bytes.Equal(r.Data, []byte{byte(n - 1)}) {
		t.Fatalf("read %v after change %d", r.Data, n)
	}
}

// Many clients at once: each finds what it synced, and none ends the mount.
func TestLabMountTogether(t *testing.T) {
	w := newLabMount(t, 90205)
	var all sync.WaitGroup
	for i := range 6 {
		all.Go(func() {
			call := func(q fsapi.Command) fsapi.Result {
				q.Mount = w.root.Home
				return w.mount.call(context.Background(), fsapi.Cred{}, q)
			}
			name := fmt.Sprint("file", i)
			made := call(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: name, Flags: clientFlags})
			if made.Code != fsapi.OK {
				t.Errorf("%s: %v", name, made.Code)
				return
			}
			f := made.Attr.Object
			for k := range 3 {
				data := []byte(fmt.Sprint(name, " ", k))
				wrote := call(fsapi.Command{Operation: fsapi.Write, Object: f, Data: data})
				synced := call(fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability})
				got := call(fsapi.Command{Operation: fsapi.Read, Object: f, Size: 64})
				if wrote.Code != fsapi.OK || synced.Code != fsapi.OK || !bytes.Equal(got.Data, data) {
					t.Errorf("%s: %v, %v, %q", name, wrote.Code, synced.Code, got.Data)
				}
			}
		})
	}
	all.Wait()
	w.mount.mu.Lock()
	defer w.mount.mu.Unlock()
	if w.mount.failed || w.mount.covered != w.mount.changes || w.mount.running != 0 || w.clients[roleC].syncs.Load() > int64(w.mount.changes) {
		t.Fatalf("%+v, %d barriers", w.mount.changes, w.clients[roleC].syncs.Load())
	}
}

// A passes records to C, whole and in order; without a server at C the client
// has to come again, and nothing ends.
func TestLabRelayCarriesRecords(t *testing.T) {
	w := newLabMount(t, 90206)
	if got, err := w.relay.Relay(t.Context(), []byte("early")); err != nil || len(got) != 0 {
		t.Fatalf("before C serves: %q, %v", got, err)
	}
	var seen [][]byte
	w.mount.Serve(func(_ context.Context, record []byte) []byte {
		seen = append(seen, record)
		return append([]byte("re: "), record...)
	})
	for _, record := range [][]byte{[]byte("one"), bytes.Repeat([]byte{0, 255}, 8500), []byte("three")} {
		got, err := w.relay.Relay(t.Context(), record)
		if len(record) > 17000 {
			t.Fatal("not a record of this test")
		}
		if err != nil || !bytes.Equal(got, append([]byte("re: "), record...)) || !bytes.Equal(seen[len(seen)-1], record) {
			t.Fatalf("%d bytes: %v", len(record), err)
		}
	}
	if len(seen) != 3 || w.relay.Failed() || w.mount.Failed() {
		t.Fatalf("%d calls ran", len(seen))
	}
}

// The connection breaks with the call, or with its answer. A gives no success,
// sends nothing again, and both ends stop.
func TestLabRelayLostMessage(t *testing.T) {
	for lost := int64(1); lost <= 2; lost++ {
		w := newLabMount(t, 90210+uint64(lost))
		var ran atomic.Int64
		w.mount.Serve(func(_ context.Context, r []byte) []byte { ran.Add(1); return r })
		w.net.settle()
		seen := w.cutAt(lost)
		if _, err := w.relay.Relay(t.Context(), []byte("call")); !errors.Is(err, fsapi.IO) || !w.relay.Failed() {
			t.Fatalf("message %d: %v", lost, err)
		}
		w.until("C has seen the end", w.mount.Failed)
		if _, err := w.relay.Relay(t.Context(), []byte("next")); !errors.Is(err, fsapi.IO) {
			t.Fatalf("message %d: the next call: %v", lost, err)
		}
		if r := w.do(fsapi.Command{Operation: fsapi.Getattr, Object: w.root}); r.Code != fsapi.IO {
			t.Fatalf("message %d: C still answers: %v", lost, r.Code)
		}
		if ran.Load() != lost-1 || seen() != lost {
			t.Fatalf("message %d: ran %d times, %d messages", lost, ran.Load(), seen())
		}
		if _, err := w.clients[roleA].LabRelay(); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("A gave out an ended relay: %v", err)
		}
		if _, err := w.clients[roleC].LabMount(t.Context()); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("C gave out an ended mount: %v", err)
		}
	}
}

// C hangs in a call. A waits for a while, then its client gets an error, and the
// run is over at both ends.
func TestLabRelayLimitsItsWaitForC(t *testing.T) {
	w := newLabMount(t, 90220)
	w.clients[roleA].replyTimeout = 20 * time.Millisecond
	release := make(chan struct{})
	defer close(release)
	w.mount.Serve(func(context.Context, []byte) []byte { <-release; return nil })
	if _, err := w.relay.Relay(t.Context(), []byte("call")); !errors.Is(err, fsapi.IO) || !w.relay.Failed() {
		t.Fatalf("%v", err)
	}
}

// A change in doubt ends the mount: nobody can say what later reads would show.
func TestLabMountChangeInDoubt(t *testing.T) {
	w := newLabMount(t, 90230)
	w.net.settle()
	w.cutAt(2) // the REQUEST goes, its grant does not come
	r := w.do(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: "file", Flags: clientFlags})
	if r.Code != fsapi.IO || !w.mount.Failed() {
		t.Fatalf("%v, failed %v", r.Code, w.mount.Failed())
	}
}

// A call holds the relay for as long as C takes. A knows its used bytes all the same.
func TestLabRelaySaysUsedBytesDuringACall(t *testing.T) {
	w := newLabMount(t, 1)
	w.relay.mu.Lock()
	defer w.relay.mu.Unlock()
	if n, known := w.relay.UsedBytes(); !known || n == 0 {
		t.Errorf("%d, %v", n, known)
	}
	if n, known := (&LabRelay{}).UsedBytes(); known {
		t.Errorf("a relay without a view says %d", n)
	}
}

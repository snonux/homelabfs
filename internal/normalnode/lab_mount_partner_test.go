package normalnode

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// partnerMounts is a volume that is mounted at B and at C, with A's relay (ClientOptions.LabPartner). A record is the procedure
// number of an NFS call at its place, and a name: proc 8 creates that file and syncs, every other one reads the root.
type partnerMounts struct {
	*labMountWorld
	mounts [3]*LabMount // none at A
	ran    [3]atomic.Int64
	within atomic.Pointer[func(node int)] // called in a call, before it does anything
	ab     fsapi.UUID
}

func nfsRecord(proc uint32, name string) []byte {
	return append(binary.BigEndian.AppendUint32(make([]byte, 20), proc), name...)
}

func newPartnerMounts(t *testing.T, seed uint64) *partnerMounts {
	t.Helper()
	o := ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, ReplyTimeout: gcWait, Barriers: true, LabMount: true, Retirement: true, LabTakeover: true, LabPartner: true}
	w := &partnerMounts{labMountWorld: &labMountWorld{clientWorld: newClientWorldLimited(t, seed, o, ledgerLimits(2000))}}
	if _, err := w.clients[roleB].LabMount(t.Context()); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("B mounts before C made the root readable: %v", err)
	}
	for _, role := range []int{roleC, roleB} {
		m, err := w.clients[role].LabMount(t.Context())
		if err != nil {
			t.Fatalf("node %d: %v", role, err)
		}
		w.mounts[role] = m
		m.Serve(w.server(role))
	}
	w.mount = w.mounts[roleC]
	var err error
	if w.root, err = w.clients[roleA].Root(); err != nil {
		t.Fatal(err)
	}
	w.until("A knows who serves", func() bool { w.relay, err = w.clients[roleA].LabRelay(); return err == nil })
	w.until("A knows that B serves", func() bool { return w.hears(roleB) })
	if w.published() != 1 {
		t.Fatalf("%d changes, and only C makes the first", w.published())
	}
	return w
}

// hears says whether A knows that node takes calls on its session of now.
func (w *partnerMounts) hears(node int) bool {
	r := w.clients[roleA].carrier.lab
	link, err := r.to(w.nodes[node].launch.Node)
	return err == nil && r.listens(link)
}

func (w *partnerMounts) server(role int) func(context.Context, []byte) []byte {
	return func(ctx context.Context, raw []byte) []byte {
		w.ran[role].Add(1)
		if f := w.within.Load(); f != nil {
			(*f)(role)
		}
		do := func(q fsapi.Command) fsapi.Errno {
			q.Mount = w.root.Home
			return w.mounts[role].call(ctx, fsapi.Cred{}, q).Code
		}
		code := fsapi.OK
		if raw[23] == 8 {
			code = do(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: string(raw[24:]), Mode: 0o644, Flags: clientFlags})
			if code == fsapi.OK {
				code = do(fsapi.Command{Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability})
			}
		} else {
			code = do(fsapi.Command{Operation: fsapi.Getattr, Object: w.root})
		}
		return fmt.Appendf(nil, "%d at %d", code, role)
	}
}

// relays passes one call on and wants the answer of node, OK.
func (w *partnerMounts) relays(what string, record []byte, node int) {
	w.t.Helper()
	got, err := w.relay.Relay(w.t.Context(), record)
	if want := fmt.Sprintf("%d at %d", fsapi.OK, node); err != nil || string(got) != want {
		w.t.Fatalf("%s: %q, %v, want %q", what, got, err, want)
	}
}

// opens is a new session between A and node, on which A waits for that node's word.
func (w *partnerMounts) opens(node int) fsapi.UUID {
	w.t.Helper()
	id := w.net.open(roleA, node)
	w.until("the word of the node", func() bool { return w.hears(node) })
	return id
}

func (w *partnerMounts) loses(node int) {
	id, ok := w.nodes[node].r.SessionWith(w.nodes[roleA].launch.Node)
	if !ok {
		w.t.Fatal("no session")
	}
	w.nodes[roleA].r.CloseSession(id)
	w.net.settle()
}

// C goes between two calls, and A's clients write on through B, with no error and in one order. C comes back and takes the calls again
// once B is gone, and with neither they wait.
func TestLabPartnerTakesTheCallsOfA(t *testing.T) {
	w := newPartnerMounts(t, 91000)
	w.relays("with all three", nfsRecord(8, "one"), roleC)
	w.loses(roleC)
	w.relays("without C", nfsRecord(8, "two"), roleB)
	w.relays("a read without C", nfsRecord(1, ""), roleB)
	for _, name := range []string{"one", "two"} {
		if r := w.mounts[roleB].call(t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Lookup, Mount: w.root.Home, Parent: w.root, Name: name}); r.Code != fsapi.OK {
			t.Errorf("%s at B: %v", name, r.Code)
		}
	}
	w.opens(roleC)
	w.relays("C is back, and B goes on", nfsRecord(8, "three"), roleB)
	w.loses(roleB)
	w.relays("without B", nfsRecord(8, "four"), roleC)
	w.loses(roleC)
	if got, err := w.relay.Relay(t.Context(), nfsRecord(8, "five")); err != nil || len(got) != 0 || w.relay.Failed() || !w.relay.Away() {
		t.Fatalf("with neither: %q, %v, failed %v", got, err, w.relay.Failed())
	}
	w.opens(roleB)
	w.relays("B is back", nfsRecord(8, "five"), roleB)
	if w.relay.Away() || w.relay.By() != w.nodes[roleB].launch.Node || w.published() != 6 {
		t.Fatalf("away %v, %d changes", w.relay.Away(), w.published())
	}
	if w.mounts[roleB].Failed() || w.mounts[roleC].Failed() {
		t.Fatal("a mount ended")
	}
}

// The session ends within a call, before its node has asked for a change. A knows that nothing happened and never will, so B gets the same
// call, and its client sees no error. The first node does not begin it any more.
func TestACallWithoutAnEffectGoesToTheOtherNode(t *testing.T) {
	for name, record := range map[string][]byte{"a change": nfsRecord(8, "one"), "a read": nfsRecord(1, "")} {
		t.Run(name, func(t *testing.T) {
			w := newPartnerMounts(t, 91010)
			w.within.Store(new(func(node int) {
				if node == roleC {
					w.loses(roleC)
				}
			}))
			before := w.published()
			w.relays("cut in the call", record, roleB)
			w.net.settle()
			want := before
			if changes(record) {
				want++
			}
			if w.ran[roleC].Load() != 1 || w.ran[roleB].Load() != 1 || w.published() != want {
				t.Fatalf("ran %d times at C and %d at B, %d changes", w.ran[roleC].Load(), w.ran[roleB].Load(), w.published())
			}
		})
	}
}

// The session ends at each message that C sends within a change. A's client is told IO if the change may have been done, and the next call goes to
// B. Then the change is there or it never comes, also once C is back.
func TestACallInDoubtIsNotRepeated(t *testing.T) {
	doubt := 0
	for k := int64(1); k <= 8; k++ {
		w := newPartnerMounts(t, 91020+uint64(k))
		w.net.settle()
		seen := w.cutAt(k)
		got, err := w.relay.Relay(t.Context(), nfsRecord(8, "file"))
		if seen() < k {
			break // the call needs fewer messages
		}
		if err != nil {
			doubt++
			if !errors.Is(err, fsapi.IO) {
				t.Fatalf("message %d: %v", k, err)
			}
		} else if want := fmt.Sprintf("%d at %d", fsapi.OK, roleB); string(got) != want {
			t.Fatalf("message %d: %q", k, got)
		}
		w.net.lose.set(nil)
		w.net.settle()
		if w.relay.Failed() {
			t.Fatalf("message %d: the relay ended", k)
		}
		there := func() bool {
			r := w.mounts[roleB].call(t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Lookup, Mount: w.root.Home, Parent: w.root, Name: "file"})
			return r.Code == fsapi.OK
		}
		before := there()
		if err == nil && !before {
			t.Fatalf("message %d: told as done, and is not there", k)
		}
		if _, open := w.holder(); !open { // else A grants nothing before C is back
			w.relays("the next call", nfsRecord(8, "next"), roleB)
			if there() != before {
				t.Fatalf("message %d: the change came behind a later one", k)
			}
		}
		slots := w.published()
		w.opens(roleC)
		w.net.settle()
		if got, err := w.relay.Relay(t.Context(), nfsRecord(8, "last")); err != nil || string(got[:2]) != "0 " { // from B, or from C if nobody asked meanwhile
			t.Fatalf("message %d: with C back: %q, %v", k, got, err)
		}
		if n := w.published() - slots; n > 2 || n > 1 && before {
			t.Fatalf("message %d: %d changes for one call", k, n)
		}
	}
	if doubt < 2 {
		t.Errorf("only %d calls were in doubt", doubt)
	}
	t.Logf("%d calls in doubt", doubt)
}

// holder is who has A's one slot.
func (w *partnerMounts) holder() (who fsapi.UUID, open bool) {
	cl := w.nodes[roleA].r.clientClosure()
	_ = cl.serial.quiet(func() error { h, is := cl.machine.Holder(); who, open = h.Launch.Node, is; return nil })
	return who, open
}

// A node that no longer serves says so with an empty answer. Its session stays, for the calls that it ends itself, and the other node gets the call.
func TestANodeThatServesNoMore(t *testing.T) {
	w := newPartnerMounts(t, 91040)
	w.mounts[roleC].Serve(func(context.Context, []byte) []byte { return nil })
	w.relays("C has closed", nfsRecord(8, "one"), roleB)
	w.relays("and again", nfsRecord(8, "two"), roleB)
	if _, ok := w.nodes[roleC].r.SessionWith(w.nodes[roleA].launch.Node); !ok {
		t.Error("the session with C ended")
	}
	w.mounts[roleB].Serve(func(context.Context, []byte) []byte { return nil })
	if got, err := w.relay.Relay(t.Context(), nfsRecord(8, "three")); err != nil || len(got) != 0 || w.relay.Failed() {
		t.Errorf("nobody serves: %q, %v", got, err)
	}
	w.relay.Lost()
	if _, err := w.relay.Relay(t.Context(), nfsRecord(1, "")); !errors.Is(err, fsapi.IO) || !w.relay.Failed() {
		t.Errorf("A's own front end ended: %v", err)
	}
}

// Clients of B and C write at once: each finds what it synced, and the view and A's room for syncs hold both.
func TestTwoMountsTogether(t *testing.T) {
	w := newPartnerMounts(t, 91050)
	var all sync.WaitGroup
	for _, role := range []int{roleB, roleC} {
		for i := range 3 {
			all.Go(func() {
				call := func(q fsapi.Command) fsapi.Result {
					q.Mount = w.root.Home
					for {
						r := w.mounts[role].call(t.Context(), fsapi.Cred{}, q)
						if r.Code != fsapi.Unavailable || t.Context().Err() != nil {
							return r
						}
						time.Sleep(time.Millisecond)
					}
				}
				name := fmt.Sprint("file", role, i)
				made := call(fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: name, Flags: clientFlags})
				if made.Code != fsapi.OK {
					t.Errorf("%s: %v", name, made.Code)
					return
				}
				for k := range 3 {
					data := []byte(fmt.Sprint(name, " ", k))
					wrote := call(fsapi.Command{Operation: fsapi.Write, Object: made.Attr.Object, Data: data})
					synced := call(fsapi.Command{Operation: fsapi.Sync, Object: made.Attr.Object, Durability: fsapi.FileDurability})
					got := call(fsapi.Command{Operation: fsapi.Read, Object: made.Attr.Object, Size: 64})
					if wrote.Code != fsapi.OK || synced.Code != fsapi.OK || string(got.Data) != string(data) {
						t.Errorf("%s: %v, %v, %q", name, wrote.Code, synced.Code, got.Data)
					}
				}
			})
		}
	}
	all.Wait()
	if w.mounts[roleB].Failed() || w.mounts[roleC].Failed() || w.published() != 25 {
		t.Fatalf("%d changes", w.published())
	}
}

func TestLabPartnerNeedsATakeoverMount(t *testing.T) {
	o := ClientOptions{Barriers: true, LabMount: true, Retirement: true, LabPartner: true, ReplyTimeout: 1}
	if _, err := new(Node).prepareClient(ReplicationConfig{Client: &o}); err == nil {
		t.Error("taken")
	}
}

func TestWhatACallMayChange(t *testing.T) {
	for proc := range uint32(24) {
		want := proc == 2 || proc >= 7 && proc <= 15 || proc > 21
		if changes(nfsRecord(proc, "")) != want {
			t.Errorf("procedure %d", proc)
		}
	}
	if !changes(nil) || !changes(nfsRecord(1<<8, "")) || !changes(nfsRecord(1, "")[:23]) {
		t.Error("a call that is not known")
	}
}

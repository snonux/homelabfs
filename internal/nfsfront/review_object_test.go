package nfsfront

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Omitted mode and a full byte-preserving name. No directory read is
// possible until CREATE publishes the first cut.
func TestReviewObjectGuarded(t *testing.T) {
	o := newObjectRPC(t)
	name := bytes.Repeat([]byte{0xff}, 255)
	makeArgs := func(uid bool) []byte {
		e := fhArgs(encodeHandle(testID(1)))
		e.opaque(name)
		e.uint32(createGuarded)
		e.bool(false)
		e.bool(uid)
		if uid {
			e.uint32(1000)
		}
		for range 4 {
			e.uint32(0)
		}
		return e.b
	}
	o.run(procCreate, makeArgs(true), nfs3ErrNotSupp)
	step := objectCreateStep()
	step.cmd.Name, step.cmd.Mode, step.res.Attr.Mode = string(name), 0600, 0600
	dir := fsapi.Command{Operation: fsapi.Sync, Object: testID(1), Durability: fsapi.DirectoryDurability}
	o.run(procCreate, makeArgs(false), nfs3OK, step, objectStep{cmd: dir})
	// A new guarded request for an existing file cannot run a second
	// directory barrier or return the original file's attributes.
	d := o.run(procCreate, makeArgs(false), nfs3ErrExist, objectStep{step.cmd, fsapi.Result{Code: fsapi.Exists}})
	pre, post := d.bool(), d.bool()
	if pre || post || d.err != nil || len(d.b) != 0 {
		t.Fatal("guard refusal included attributes or extra bytes")
	}
}

// The same RPC can get JUKEBOX before the write was submitted. Once it
// has been submitted, even an interrupted barrier must not invite retry.
func TestReviewObjectUncertainBarrier(t *testing.T) {
	o := newObjectRPC(t)
	payload := []byte{0, 1, 0, 2}
	msg := rpcCall(70, progNFS, versNFS, procWrite, writeArgs(encodeHandle(testID(2)), 2, payload))
	get := fsapi.Command{Operation: fsapi.Getattr, Object: testID(2)}
	interrupt := fsapi.Result{Code: fsapi.Interrupted}
	o.steps = []objectStep{{get, interrupt}}
	if reply := o.handle(msg); !isJukebox(reply) || len(o.steps) != 0 {
		t.Fatalf("preflight %x", reply)
	}
	write := fsapi.Command{Operation: fsapi.Write, Object: testID(2), Offset: 2, Data: payload}
	written := objectFile(6)
	written.Count = 4
	sync := fsapi.Command{Operation: fsapi.Sync, Object: testID(2), Durability: fsapi.FileDurability}
	o.steps = []objectStep{{get, objectFile(0)}, {write, written}, {sync, interrupt}}
	reply := o.handle(msg)
	if accept, status, ok := replyStatus(reply); !ok || accept != acceptSuccess || status == nil || *status != nfs3ErrIO || len(o.steps) != 0 {
		t.Fatalf("uncertain barrier %x", reply)
	}
	if next := o.handle(msg); !bytes.Equal(next, reply) {
		t.Fatalf("uncertain WRITE repeated with a different reply: %x", next)
	}
}

// A short positive read is allowed. EOF depends on this object and offset,
// never on how many bytes the caller requested.
func TestReviewObjectReadEnds(t *testing.T) {
	o := newObjectRPC(t)
	for _, tc := range []struct {
		off    int64
		body   string
		eof    bool
		status uint32
	}{
		{0, "x", false, nfs3OK},
		{3, "y", true, nfs3OK},
		{4, "", true, nfs3OK},
		{8, "", true, nfs3OK},
		{3, "yz", false, nfs3ErrIO},
	} {
		e := fhArgs(encodeHandle(testID(2)))
		e.uint64(uint64(tc.off))
		e.uint32(4)
		get := fsapi.Command{Operation: fsapi.Getattr, Object: testID(2)}
		read := fsapi.Command{Operation: fsapi.Read, Object: testID(2), Offset: tc.off, Size: 4}
		d := o.run(procRead, e.b, tc.status, objectStep{get, objectFile(4)},
			objectStep{read, fsapi.Result{Data: []byte(tc.body), Count: int64(len(tc.body))}})
		if tc.status != nfs3OK {
			if d.bool() || d.err != nil || len(d.b) != 0 {
				t.Fatal("inconsistent read returned data or metadata")
			}
			continue
		}
		attr, ok := postOp(d)
		if !ok || attr.size != 4 || d.uint32() != uint32(len(tc.body)) || d.bool() != tc.eof ||
			string(d.opaque(4)) != tc.body || d.err != nil || len(d.b) != 0 {
			t.Fatalf("wrong READ reply at %d", tc.off)
		}
	}
}

func TestReviewObjectAuthorityThroughReply(t *testing.T) {
	o := newObjectRPC(t)
	o.steps = []objectStep{objectCreateStep(), {cmd: fsapi.Command{Operation: fsapi.Sync, Object: testID(1), Durability: fsapi.DirectoryDurability}}}
	msg := rpcCall(76, progNFS, versNFS, procCreate, createArgs(encodeHandle(testID(1)), "file"))
	reply, epoch, held, _ := o.answer(t.Context(), nil, netip.Addr{}, msg)
	if !held {
		t.Fatal("CREATE escaped authority")
	}
	defer o.auth.done()
	if _, status, ok := replyStatus(reply); !ok || status == nil || *status != nfs3OK || len(o.steps) != 0 {
		t.Fatalf("CREATE not complete: %x", reply)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := o.auth.Revoke(ctx); !errors.Is(err, ErrNotClosed) {
		t.Fatalf("revocation overlooked a pending reply: %v", err)
	}
	if err := o.auth.Grant(2); !errors.Is(err, ErrNotClosed) {
		t.Fatalf("advanced epoch while reply pending: %v", err)
	}
	if err := o.reply(nil, reply, epoch, held); !errors.Is(err, errDropped) {
		t.Fatalf("reply escaped after revoke: %v", err)
	}
	if got := o.handle(msg); !isJukebox(got) {
		t.Fatalf("cached reply escaped after revoke: %x", got)
	}
}

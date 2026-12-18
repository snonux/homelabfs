package nfsfront

import (
	"container/list"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Duplicate request cache (task 655, NFS3). A kernel client retransmits a
// call with the same xid when it has no reply, also on a new connection
// after a reconnect. A second execution of a non-idempotent call can give a
// wrong answer: a GUARDED CREATE that already succeeded answers EXIST, a
// REMOVE answers NOENT. The cache keeps the replies of recent
// non-idempotent calls and answers a retransmission with the first reply.
//
// It lives in memory and is bounded by an entry count; replies of these
// procedures are small (maxCachedReply). After a restart it is empty, so a
// retransmission runs again: EXCLUSIVE CREATE survives that through its
// durable verifier (durability.go); for the other procedures this is the
// usual NFSv3 limit.

// DefaultDuplicateCacheEntries bounds the cache when Config leaves it zero.
const DefaultDuplicateCacheEntries = 1024

// maxDuplicateCacheEntries is the largest configurable bound.
const maxDuplicateCacheEntries = 1 << 16

// maxCachedReply bounds one cached reply. Every cached procedure answers
// with status, handles and attributes only, far below this.
const maxCachedReply = 4096

// nonIdempotent lists the NFSv3 procedures whose replies are cached. WRITE
// is included because its reply carries the verifier and count of the first
// execution. Procedures not yet implemented are listed too, so their
// implementations are covered when they arrive.
var nonIdempotent = map[uint32]bool{
	procSetattr: true, procWrite: true, procCreate: true, procMkdir: true,
	procSymlink: true, procMknod: true, procRemove: true, procRmdir: true,
	procRename: true, procLink: true,
}

// drcKey identifies one call: the client address (not its port, which may
// change on reconnect), xid, program, version, procedure, credentials and a
// digest of the arguments. The arguments and credentials make an xid reused
// by another client on the same address a different call.
//
// The serving epoch is part of the key: a reply cached under one epoch never
// answers a retry under another, and a retry under a new epoch never waits on
// a call still running under an old one (755 review). The epoch is the one
// the call was admitted under (Server.answer); a reply, cached or fresh, is
// written only while that epoch is still current (Server.reply).
type drcKey struct {
	epoch                 uint64
	addr                  netip.Addr
	xid, prog, vers, proc uint32
	uid, gid              uint32
	args                  [sha256.Size]byte
}

func newDRCKey(addr netip.Addr, epoch uint64, c *call, args []byte) drcKey {
	h := sha256.New()
	for _, g := range c.cred.Groups {
		h.Write([]byte{byte(g >> 24), byte(g >> 16), byte(g >> 8), byte(g)})
	}
	h.Write([]byte{0})
	h.Write(args)
	k := drcKey{epoch: epoch, addr: addr.Unmap(), xid: c.xid, prog: c.prog, vers: c.vers, proc: c.proc, uid: c.cred.UID, gid: c.cred.GID}
	h.Sum(k.args[:0])
	return k
}

type drcEntry struct {
	key   drcKey
	done  chan struct{}
	reply []byte
	elem  *list.Element
}

// wait returns the entry's reply once the first execution has finished, or
// nil if stop closes first.
func (e *drcEntry) wait(stop <-chan struct{}) []byte {
	select {
	case <-e.done:
		return e.reply
	case <-stop:
		return nil
	}
}

type drc struct {
	mu      sync.Mutex
	max     int
	entries map[drcKey]*drcEntry
	order   *list.List // oldest first
}

// newDRC returns a cache of at most n replies; n == 0 disables it (nil).
func newDRC(n int) *drc {
	if n == 0 {
		return nil
	}
	return &drc{max: n, entries: make(map[drcKey]*drcEntry), order: list.New()}
}

// begin returns the entry for k. dup reports a retransmission: the caller
// waits for e and answers with its reply. Otherwise the caller executes the
// call and must finish e.
func (d *drc) begin(k drcKey) (e *drcEntry, dup bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.entries[k]; ok {
		return e, true
	}
	e = &drcEntry{key: k, done: make(chan struct{})}
	e.elem = d.order.PushBack(e)
	d.entries[k] = e
	d.evict()
	return e, false
}

// evict drops the oldest finished entries above the bound. Entries still
// running stay; there is at most one per connection.
func (d *drc) evict() {
	for el := d.order.Front(); el != nil && len(d.entries) > d.max; {
		next := el.Next()
		e := el.Value.(*drcEntry)
		select {
		case <-e.done:
			d.order.Remove(el)
			delete(d.entries, e.key)
		default:
		}
		el = next
	}
}

// finish publishes the reply to waiting retransmissions. A reply that must
// not be repeated (nil, too large, or "try again later") is not kept.
func (d *drc) finish(e *drcEntry, reply []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e.reply = reply
	close(e.done)
	if reply == nil || len(reply) > maxCachedReply || isJukebox(reply) {
		if d.entries[e.key] == e {
			d.order.Remove(e.elem)
			delete(d.entries, e.key)
		}
		return
	}
	d.evict()
}

func (d *drc) len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.entries)
}

// replyStatus decodes the accept_stat and, for a successful NFS reply, the
// nfsstat3 of an encoded accepted reply.
func replyStatus(reply []byte) (accept uint32, status *uint32, ok bool) {
	d := &decoder{b: reply}
	d.uint32() // xid
	d.uint32() // REPLY
	if d.uint32() != replyAccepted {
		return 0, nil, false
	}
	d.uint32()
	d.opaque(400)
	accept = d.uint32()
	if d.err != nil {
		return 0, nil, false
	}
	if accept == acceptSuccess && len(d.b) >= 4 {
		st := d.uint32()
		status = &st
	}
	return accept, status, true
}

// isJukebox: NFS3ERR_JUKEBOX asks the client to retry later, so the retry
// must run again instead of repeating the refusal.
func isJukebox(reply []byte) bool {
	_, st, ok := replyStatus(reply)
	return ok && st != nil && *st == nfs3ErrJukebox
}

// defaults fills the zero deadlines and cache bound and checks their range.
func (c *Config) defaults() error {
	if c.IdleTimeout == 0 {
		c.IdleTimeout = DefaultIdleTimeout
	}
	if c.RecordTimeout == 0 {
		c.RecordTimeout = DefaultRecordTimeout
	}
	if c.DuplicateCacheEntries == 0 {
		c.DuplicateCacheEntries = DefaultDuplicateCacheEntries
	}
	if c.IdleRelease == 0 {
		c.IdleRelease = DefaultIdleRelease
	}
	if c.References == 0 {
		c.References = DefaultReferences
	}
	switch {
	case c.OpenHandles == 0:
		c.OpenHandles = DefaultOpenHandles
	case c.OpenHandles < 0:
		c.OpenHandles = 0
	case c.OpenHandles > maxOpenHandles:
		return fmt.Errorf("nfsfront: %w: open handle cache bound", fsapi.Invalid)
	}
	if c.IdleRelease < time.Second || c.References < 1 || c.References > maxReferences {
		return fmt.Errorf("nfsfront: %w: idle release below one second or reference bound", fsapi.Invalid)
	}
	if c.IdleTimeout < 0 || c.RecordTimeout < 0 || c.DuplicateCacheEntries < 0 || c.DuplicateCacheEntries > maxDuplicateCacheEntries {
		return fmt.Errorf("nfsfront: %w: timeouts or duplicate cache bound", fsapi.Invalid)
	}
	return nil
}

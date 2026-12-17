package nfsfront

import (
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"
)

// TraceEvent is one line of the call and reply log (Config.Trace). It is a
// debugging aid for the dev entry point (finding NFS1-F1): every
// connection, every call and every reply or missing reply, in order.
type TraceEvent struct {
	Time  time.Time `json:"t"`
	Conn  uint64    `json:"conn"`
	Peer  string    `json:"peer"`
	Event string    `json:"ev"` // refused, open, call, reply, noreply, close
	XID   uint32    `json:"xid,omitempty"`
	Prog  uint32    `json:"prog,omitempty"`
	Vers  uint32    `json:"vers,omitempty"`
	Proc  uint32    `json:"proc,omitempty"`
	Bytes int       `json:"bytes,omitempty"`
	// Accept is the accept_stat; absent for a denied reply.
	Accept *uint32 `json:"accept,omitempty"`
	// Status is the first word of a successful reply body: nfsstat3 or
	// mountstat3; absent when there is none.
	Status *uint32 `json:"status,omitempty"`
	// Cache is "hit" for a reply from the duplicate request cache and
	// "wait" for one that waited for the first execution.
	Cache  string `json:"cache,omitempty"`
	Micros int64  `json:"us,omitempty"`
	Err    string `json:"err,omitempty"`
}

type tracer struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func newTracer(w io.Writer) *tracer {
	if w == nil {
		return nil
	}
	return &tracer{enc: json.NewEncoder(w)}
}

// log writes one event. Write errors are ignored: tracing never changes
// what the server answers.
func (t *tracer) log(ev TraceEvent) {
	if t == nil {
		return
	}
	ev.Time = time.Now().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = t.enc.Encode(ev)
}

// connTrace is one connection's view of the tracer.
type connTrace struct {
	t    *tracer
	id   uint64
	peer string
}

func (c connTrace) event(ev TraceEvent) {
	if c.t == nil {
		return
	}
	ev.Conn, ev.Peer = c.id, c.peer
	c.t.log(ev)
}

// header decodes xid, program, version and procedure of a call for the
// log, without validating it.
func traceHeader(msg []byte) TraceEvent {
	d := &decoder{b: msg}
	ev := TraceEvent{XID: d.uint32(), Bytes: len(msg)}
	d.uint32()
	d.uint32()
	ev.Prog, ev.Vers, ev.Proc = d.uint32(), d.uint32(), d.uint32()
	return ev
}

func (c connTrace) reply(call TraceEvent, reply []byte, cache string, start time.Time) {
	if c.t == nil {
		return
	}
	ev := TraceEvent{XID: call.XID, Prog: call.Prog, Vers: call.Vers, Proc: call.Proc, Bytes: len(reply), Cache: cache, Micros: time.Since(start).Microseconds()}
	if reply == nil {
		ev.Event = "noreply"
		c.event(ev)
		return
	}
	ev.Event = "reply"
	if accept, st, ok := replyStatus(reply); ok {
		ev.Accept, ev.Status = &accept, st
	}
	c.event(ev)
}

func peerString(a net.Addr) string {
	if a == nil {
		return ""
	}
	return a.String()
}

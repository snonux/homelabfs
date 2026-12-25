package origintxn

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// failLog fails once: the append of the first frame of a kind, or the sync behind it.
type failLog struct {
	*memLog
	kind         uint16
	append       bool
	armed, fired bool
	all          [][]byte // every frame that came
}

var errDisk = errors.New("the disk said no")

func (l *failLog) Append(frame []byte) error {
	l.all = append(l.all, bytes.Clone(frame))
	if ref, err := record.NormalReference(frame); err == nil && ref.Kind == l.kind && !l.fired {
		if l.append {
			l.fired = true
			return errDisk
		}
		l.armed = true
	}
	return l.memLog.Append(frame)
}

func (l *failLog) Sync() error {
	if l.armed {
		l.armed, l.fired = false, true
		return errDisk
	}
	return l.memLog.Sync()
}

func (l *failLog) count(kind uint16) (n int) {
	for _, f := range l.all {
		if ref, err := record.NormalReference(f); err == nil && ref.Kind == kind {
			n++
		}
	}
	return n
}

// The sync behind an origin's choice or result fails, or the append before it. Whatever
// asks again, nothing goes out that is not durable, and the origin never writes a second
// choice or result for one grant, for the journal may hold the first one all the same.
// After a failed append it writes and sends nothing more.
func TestAnOriginSendsNothingUnsynced(t *testing.T) {
	for name, c := range map[string]struct {
		kind   uint16
		append bool
	}{
		"sync of the choice": {record.NormalChoiceKind, false}, "sync of the result": {record.NormalResultKind, false},
		"append of the choice": {record.NormalChoiceKind, true}, "append of the result": {record.NormalResultKind, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, BugNone)
			log := &failLog{memLog: r.logs[r.lw], kind: c.kind, append: c.append}
			o := r.org[r.lw]
			o.log = log
			var got []Message // all that came to the origin until it failed
			r.hold = func(m Message) bool {
				if m.To == r.lw && !log.fired && (m.Kind == MsgGrant || m.Kind == MsgPrepared || m.Kind == MsgSelection) {
					got = append(got, m)
				}
				return false
			}
			r.setup(r.lw)
			if !log.fired || len(r.failed) != 1 || !errors.Is(r.failed[0], errDisk) || len(o.Outbox()) != 0 {
				t.Fatalf("not as planned: %v, %v", log.fired, r.failed)
			}
			last := got[len(got)-1]
			i := slices.IndexFunc(got, func(m Message) bool { return m.Kind == MsgGrant && m.Grant == last.Grant })
			o.Decline = 1 // whoever decides again would decide otherwise
			for range 2 {
				for _, m := range []Message{last, got[i]} {
					err := o.Handle(m)
					out := o.Outbox()
					if c.append {
						if !errors.Is(err, errDisk) || len(out) != 0 {
							t.Fatalf("after a failed append: %v, %d messages", err, len(out))
						}
						continue
					}
					if err != nil || len(out) != 1 {
						t.Fatalf("again: %v, %d messages", err, len(out))
					}
					for _, f := range out[0].Frames {
						ref, err := record.NormalReference(f)
						if err != nil {
							t.Fatal(err)
						}
						if ref.Stream.Origin == r.lw.Node && !slices.ContainsFunc(log.durable, func(d []byte) bool { return bytes.Equal(d, f) }) {
							t.Fatalf("a frame of kind %d goes out unsynced", ref.Kind)
						}
					}
					if err := r.mem[out[0].To].Handle(out[0]); err != nil {
						t.Fatalf("M: %v", err)
					}
				}
			}
			if n := log.count(c.kind); n != 1 {
				t.Fatalf("%d frames of kind %d were written", n, c.kind)
			}
			if o.Decline != 1 {
				t.Fatal("it decided again")
			}
		})
	}
}

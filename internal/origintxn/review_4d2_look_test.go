package origintxn

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of r15 slice 4d-2 (the wire of the one order), attack 4: "a phase choice or
// result needs no DURABLE because an origin sends it only after its sync".

// lookLog is a journal whose Sync fails once, right behind the first result.
type lookLog struct {
	*memLog
	armed, failed bool
}

var errLookSync = errors.New("look: the disk said no")

func (l *lookLog) Append(frame []byte) error {
	if r, err := record.DecodeNormal(frame); err == nil {
		if _, ok := r.Payload.(record.NormalResult); ok && !l.failed {
			l.armed = true
		}
	}
	return l.memLog.Append(frame)
}

func (l *lookLog) Sync() error {
	if l.armed {
		l.armed, l.failed = false, true
		return errLookSync
	}
	return l.memLog.Sync()
}

// The sync of a result fails. Origin.selected has put the frame into the slot before the
// sync, so a repeated selection finds it there and sends it without a new sync, with
// Through at its sequence. In one process M refuses that message, for the origin never
// noted the selection and sends nil in its place. On the wire of 4d-2 an origin other
// than A sends only its own frame (book.out, MsgResult), and the receiver puts A's
// selection beside it and sets Through to the frame's own sequence (book.in), so M
// retains a result that no sync covers, and A can answer with it.
//
// RED on purpose (finding W1 of REVIEW-r15-4d2-look.md).
func TestLook4d2AResultWhoseSyncFailedIsSentAllTheSame(t *testing.T) {
	r := newRig(t, BugNone)
	log := &lookLog{memLog: r.logs[r.lw]}
	r.org[r.lw].log = log
	var selection *Message
	r.hold = func(m Message) bool {
		if m.Kind == MsgSelection && m.To == r.lw && !log.failed {
			c := m
			selection = &c // the last one before the failure is the one whose result fails
		}
		return false
	}
	r.setup(r.lw)
	if !log.failed || selection == nil || len(r.failed) != 1 || !errors.Is(r.failed[0], errLookSync) {
		t.Fatalf("the sync did not fail as planned: failed %v, %v", log.failed, r.failed)
	}
	// The selection comes again, as it does on the next session.
	if err := r.org[r.lw].Handle(*selection); err != nil {
		t.Fatalf("the repeated selection: %v", err)
	}
	out := r.org[r.lw].Outbox()
	if len(out) == 0 {
		t.Log("held: the origin sends nothing behind a failed sync")
		return
	}
	m := out[len(out)-1]
	if m.Kind != MsgResult || len(m.Frames) != 2 {
		t.Fatalf("%+v", m)
	}
	synced := slices.ContainsFunc(log.durable, func(f []byte) bool { return bytes.Equal(f, m.Frames[0]) })
	ref, err := record.NormalReference(m.Frames[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the origin sends a result: synced %v, Through %d, its sequence %d, selection beside it %v", synced, m.Through, ref.Sequence, m.Frames[1] != nil)
	if synced {
		return
	}
	// In one process:
	if err := r.mem[m.To].Handle(m); err == nil {
		t.Error("in one process M retained a result that was never synced")
	} else {
		t.Logf("in one process M refuses it: %v", err)
	}
	// Over the wire (book.out sends Frames[:1]; book.in adds the selection that M has
	// from A and sets Through to the sequence of the frame):
	wire := Message{Kind: MsgResult, From: m.From, To: m.To, Grant: m.Grant, Frames: [][]byte{m.Frames[0], selection.Frames[0]}, Through: ref.Sequence}
	if err := r.mem[m.To].Handle(wire); err == nil {
		t.Error("over the wire M retains a result that the origin never synced: the frame alone does not say that it is durable")
	}
}

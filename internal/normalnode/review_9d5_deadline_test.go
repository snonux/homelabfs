package normalnode

import (
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// A reply can wake a waiter before Send returns. Cancelling the waiter
// must not cancel Send, but a blocked Send must still end by the call's
// deadline. Compare deadlines rather than relying on elapsed time.
func TestConfirm9d5SendBoundedByWholeRead(t *testing.T) {
	w := newClientWorldWith(t, 98500, ClientOptions{ReadTimeout: time.Minute, HolderWait: 2 * time.Minute})
	w.file(roleC, "first")
	w.net.settle()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	observed := make(chan time.Time, 1)
	w.net.sending.set(func(send context.Context, f transport.Frame) {
		m, err := record.DecodeControl(f.Body)
		if err != nil {
			return
		}
		if _, ok := m.Payload.(record.ReadRequest); !ok {
			return
		}
		d, _ := send.Deadline()
		select {
		case observed <- d:
		default:
		}
	})
	cmd := readdirOf(w.rootOf(roleC), 1)
	cmd.Mount = w.authority.Volumes[0].Volume
	got := w.clients[roleC].readUntil(ctx, clientCall{request: fsapi.NewRequest(fsapi.Cred{}), command: cmd})
	if got.Code != fsapi.OK || len(got.Entries) != 1 {
		t.Fatal(got)
	}
	if got.Generation != w.closureOfA().view.Generation() {
		t.Fatal("cursor generation differs from A's serving view")
	}
	select {
	case d := <-observed:
		if d.IsZero() || d.After(want) {
			t.Fatalf("READDIR send may block beyond read deadline by %v", d.Sub(want))
		}
	default:
		t.Fatal("no READDIR sent")
	}
}

package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The first write of a successor is in the queue behind a write of a client that set the same time, and nobody knew of a slot as it was
// queued. Its turn comes and it is dropped (H2 of docs/reviews/REVIEW-ad5-t12.md). Alone it is sent, and for another authority never.
func TestTheFirstWriteLooksAgainAtItsTurn(t *testing.T) {
	for what, x := range map[string]struct {
		client bool
		hash   func(record.Hash) record.Hash
		sent   int
		code   fsapi.Errno
	}{
		"alone":             {false, func(h record.Hash) record.Hash { return h }, 1, fsapi.OK},
		"behind a client":   {true, func(h record.Hash) record.Hash { return h }, 1, fsapi.Unavailable},
		"another authority": {false, func(record.Hash) record.Hash { return record.Hash{9} }, 0, fsapi.Unavailable},
	} {
		t.Run(what, func(t *testing.T) {
			c := newClientWorld(t, 7, 0)
			k, root := c.clients[roleC], c.rootOf(roleC)
			now, _ := k.repl.installedHash()
			if k.newest(now) != nil {
				t.Fatal("a slot before the first write")
			}
			want, before := fsapi.Timestamp{Seconds: 1234567890, Nanoseconds: 5}, fsapi.Timestamp{Seconds: 1}
			var told *fsapi.Request
			if x.client {
				var err error
				if told, err = c.dispatch(roleC, fsapi.Command{Operation: fsapi.Setattr, Object: root, Attributes: fsapi.Attributes{Atime: &want}}); err != nil {
					t.Fatal(err)
				}
			}
			first := fsapi.NewRequest(fsapi.Cred{})
			command := fsapi.Command{Operation: fsapi.Setattr, Mount: root.Home, Object: root, Attributes: fsapi.Attributes{Atime: &before}}
			if err := k.dispatchFirst(t.Context(), first, command, x.hash(now)); err != nil {
				t.Fatal(err)
			}
			if got := c.code(first); got != x.code || c.net.requestsSent() != x.sent {
				t.Fatalf("%v, and %d requests were sent, want %v and %d", got, c.net.requestsSent(), x.code, x.sent)
			}
			if !x.client {
				return
			}
			if got := c.code(told); got != fsapi.OK {
				t.Fatal(got)
			}
			r, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: root})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := r.Completion().Wait(t.Context()); err != nil || got.Attr == nil || got.Attr.Atime != want {
				t.Fatalf("%+v, %v", got, err)
			}
		})
	}
}

package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The session with A is lost at each message of a MKDIR. While C is away A copies, releases, checkpoints and retires all that it can.
// Then the same A comes back, and the caller is told the truth: a MKDIR that is told as not done can be done.
func TestReviewMountDoubtWhileARetires(t *testing.T) {
	for _, k := range []int64{2, 7, 12, 13} { // of 13: the REQUEST is gone, the grant, the last two, behind which A retired everything
		w := newRetireTakeoverMount(t, 90500+uint64(k), 1)
		w.writesSynced(w.file("file"), "one")
		w.net.settle()
		seen := w.cutAt(k)
		q := fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: "dir", Mode: 0o755}
		out := w.begins(q)
		for end := time.Now().Add(2 * time.Second); seen() < k && len(out) == 0 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		if seen() < k {
			t.Fatalf("the MKDIR has no message %d", k)
		}
		w.net.settle()
		var err error
		for range 3 {
			err = w.round()
		}
		live := w.live()
		w.net.lose.set(nil)
		w.net.settle()
		w.ac = w.net.open(roleA, roleC)
		r := w.told("the MKDIR", out)
		t.Logf("message %d: %v, slot %d, live %v, the last round %v", k, r.Code, w.published(), live, err)
		if r.Code == fsapi.Unavailable {
			r = w.do(q)
		}
		if r.Code != fsapi.OK || r.Attr == nil {
			t.Fatalf("message %d: %v", k, r.Code)
		}
		if s := w.syncDir(); s.Code != fsapi.OK || w.clients[roleC].open.Load() != 0 {
			t.Fatalf("message %d: the sync: %v", k, s.Code)
		}
		if err := w.round(); err != nil {
			t.Fatalf("message %d: A retires no more: %v", k, err)
		}
	}
}

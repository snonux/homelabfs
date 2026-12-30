package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// A has a session with C and says nothing of a change, as with a disk that hangs. A daemon at C that stops must not wait for that: the
// front end waits for each call before it closes, and the sessions end only behind it.
func TestReviewMountQuitWhileASaysNothing(t *testing.T) {
	w := newTakeoverMount(t, 90400)
	w.file("file")
	w.net.settle()
	a := w.nodes[roleA].r.local.Node
	w.net.lose.set(func(f transport.Frame) bool { return f.Session == w.ac && f.Source == a })
	out := w.begins(fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: "dir", Mode: 0o755})
	w.waits("the MKDIR", out)
	w.mount.Quit()
	select {
	case r := <-out:
		if r.Code != fsapi.IO {
			t.Error(r.Code)
		}
	case <-time.After(15 * time.Second): // more than labReplyTimeout, the bound without the key
		t.Error("the call still waits 15 s after Quit")
		w.nodes[roleC].r.CloseSession(w.ac) // so that the test ends
		<-out
	}
}

//go:build linux

package daemoncli

// A lab mount whose nodes started again before the takeover (task hb5, part 7c; docs/design/Lab-mount.md, "Over a takeover"): the export
// stays closed under the first authority, and opens with every confirmed write once a takeover names the new launches.

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// connects waits for a daemon at the address of the mount. The next call has the number of the one before, as that of a kernel.
func (c *mountClient) connects() {
	c.mu.Lock()
	c.repeated++
	c.mu.Unlock()
	_ = c.rpc.conn.Close()
	for c.t.Context().Err() == nil {
		conn, err := net.DialTimeout("tcp", c.hard, time.Second)
		if err == nil {
			c.t.Cleanup(func() { _ = conn.Close() })
			c.rpc = &rpcClient{conn: conn, r: bufio.NewReader(conn), xid: c.rpc.xid - 1}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// wasDone is for a call that was sent twice, and that is refused for what the first one did. A CREATE goes on with the file that is there.
func (c *mountClient) wasDone(what string, proc uint32, args []byte) []byte {
	c.mu.Lock()
	c.untrue++
	c.mu.Unlock()
	c.t.Logf("%s of %s was done, and its client is told that it failed", what, c.name)
	if proc != 8 {
		return []byte{}
	}
	file := c.ask("LOOKUP", 3, args[:len(args)-7*4]) // without how and the attributes
	if file == nil {
		return nil
	}
	return append(be32(nil, 1), file...)
}

// againLab is a mounted volume with a client at C that is as stubborn as a kernel with a hard mount.
type againLab struct {
	*coldLab
	one   *mountClient
	stop  chan struct{}
	saved []byte // the handle of a file from before
	runs  sync.WaitGroup
	mute  atomic.Bool // what A says is lost
	doubt bool        // C stopped while a call waited for a leading node
}

func newAgainLab(t *testing.T) *againLab {
	t.Helper()
	l := &againLab{stop: make(chan struct{})}
	l.coldLab = &coldLab{wholeLab: newMountLab(t, true, &l.mute, &atomic.Bool{})}
	l.one = l.mountAt(2, "one")
	l.saved = l.one.rpc.createUnchecked(t, l.one.root, "saved")
	l.one.rpc.write(t, l.saved, 0, []byte("before"), 2)
	l.one.hard = l.configs[2].AllOriginNFSLabListen
	l.runs.Go(func() { l.one.changes(l.stop) })
	l.moves()
	return l
}

func (l *againLab) moves() {
	l.t.Helper()
	before := l.one.count()
	l.p.await("changes of the client at C", func() bool { return l.one.count() > before+3 })
}

// closed: these nodes started again, and for a while none of them listens or is ready. Log and status say what a person has to do.
func (l *againLab) closed(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("daemon "+itoa(m)+" under the old authority", func() bool { return l.serves[m].node.Replication().Installed() })
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		for _, m := range nodes {
			l.shut(m)
		}
	}
	for _, m := range nodes {
		r, err := admin.Call(l.t.Context(), filepath.Join(l.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "status"})
		if err != nil || r.Status == nil || len(r.Status.Volumes) != 1 || r.Status.Volumes[0].State != "BLOCKED" || !strings.Contains(r.Status.Volumes[0].WaitReason, "takeover-start") {
			l.t.Fatalf("the status of daemon %d: %+v, %v", m, r.Status, err)
		}
		if log := l.logs[m].String(); !strings.Contains(log, "started again") || !strings.Contains(log, "takeover-start at node C") || !strings.Contains(log, "hang") ||
			!strings.Contains(log, map[int]string{0: "also if only A was down", 1: "A and C go on without it", 2: "end it cleanly once more"}[m]) {
			l.t.Fatalf("daemon %d says nothing: %s", m, log)
		}
	}
}

func (l *againLab) shut(m int) {
	l.t.Helper()
	if conn, err := net.Dial("tcp", l.configs[m].AllOriginNFSLabListen); err == nil {
		_ = conn.Close()
		l.t.Fatalf("daemon %d listens", m)
	}
	if _, err := l.serves[m].node.Client().LabMount(l.t.Context()); err == nil {
		l.t.Fatalf("daemon %d gives its mount", m)
	}
	if strings.Contains(l.logs[m].String(), labReady) {
		l.t.Fatalf("daemon %d serves", m)
	}
}

// takesOver gives the command at C, and approves what it asks for.
func (l *againLab) takesOver(how ...string) {
	l.t.Helper()
	attempt := ""
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), how...)...)
		attempt = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
}

// servesFiles: the client at C goes on with its handles, and what it and the others were told is there.
func (l *againLab) servesFiles(others ...*mountClient) {
	l.t.Helper()
	l.moves()
	close(l.stop)
	l.runs.Wait()
	l.t.Logf("%d rounds; %d calls sent again, %d of them refused for what they had done before; %d got IO", l.one.count(), l.one.repeated, l.one.untrue, l.one.unknown)
	fresh := l.mountAt(2, "fresh")
	if !bytes.Equal(fresh.root, l.one.root) {
		l.t.Error("the root has another handle")
	}
	if got := string(fresh.rpc.read(l.t, l.saved, 0, 100)); got != "before" {
		l.t.Errorf("behind the old handle: %q", got)
	}
	if l.one.unknown != 0 && !l.doubt { // a leading node was there at each stop, so each call that ran got its true answer
		l.t.Error("a daemon that stopped answered IO")
	}
	if l.one.untrue > l.one.repeated+l.one.unknown {
		l.t.Error("a call was refused for what no earlier one did")
	}
	for _, c := range append(others, l.one) {
		fresh.has(c.files)
	}
}

// Only C is stopped while a client writes there, once or twice before anybody commands the takeover. A lives. Its own clients get IO
// from the moment that C is gone, and mount at C later.
func TestAMountComesBackWithOnlyC(t *testing.T) {
	for _, starts := range []int{1, 2} {
		t.Run(itoa(starts), func(t *testing.T) {
			l := newAgainLab(t)
			ofA, stopA := l.mountAt(0, "a"), make(chan struct{})
			var clientA sync.WaitGroup
			clientA.Go(func() { ofA.changes(stopA) })
			l.p.await("changes at A", func() bool { return ofA.count() > 2 })
			close(stopA)
			clientA.Wait()
			for i := range starts {
				l.goesDown(2)
				l.rises(2, byte(42+i))
				l.closed(2)
			}
			_ = ofA.rpc.conn.SetDeadline(time.Now().Add(time.Minute))
			if body, err := ofA.rpc.call(100003, 3, 9, append(dirop(ofA.root, "at-a"), make([]byte, 24)...)); err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 5 {
				t.Errorf("the mount at A answers %x, %v", body, err)
			}
			l.takesOver("--stops-recorded")
			l.nowStops(1, 0, starts)
			l.servesFiles(ofA)
			if l.one.repeated == 0 {
				t.Error("no call met the stop")
			}
		})
	}
}

// All three are stopped while a client writes. B and C start again, and one command at C brings the export back. B leads and has none.
func TestAMountComesBackFromAColdStart(t *testing.T) {
	l := newAgainLab(t)
	for _, m := range []int{2, 0, 1} {
		l.goesDown(m)
	}
	l.rises(1, 41)
	l.rises(2, 42)
	l.closed(1, 2)
	l.takesOver("--cold")
	l.nowStops(1, 1, 1)
	l.servesFiles()
	l.p.await("B says that it has no export", func() bool { return strings.Contains(l.logs[1].String(), "this node is B") })
}

// A falls silent under a change, and C is stopped while that one waits. Its client gets IO, as nobody knows more, and tries again behind the
// takeover: the change was done once or never.
func TestAMountComesBackWithAChangeInDoubt(t *testing.T) {
	l := newAgainLab(t)
	l.doubt = true
	l.mute.Store(true)
	l.p.await("C sees that A is gone", func() bool { return strings.Contains(l.logs[2].String(), "no session with a leading node") })
	l.goesDown(2)
	l.goesDown(0)
	l.rises(2, 42)
	l.closed(2)
	l.takesOver("--stops-recorded")
	l.servesFiles()
}

// Only B was started again, and serves nobody. The mount at C goes on under A, and over the takeover behind the loss of A.
func TestAMountGoesOnBesideANewB(t *testing.T) {
	l := newAgainLab(t)
	l.goesDown(1)
	l.rises(1, 41)
	l.closed(1)
	l.moves()
	l.goesDown(0)
	l.takesOver("--cold")
	l.servesFiles()
	if l.one.repeated+l.one.untrue+l.one.unknown != 0 {
		t.Error("the client noticed more than a wait")
	}
}

// Only the daemon of C ended, and its guest runs on. No takeover is possible beside that: the export stays closed until the guest was
// stopped too.
func TestNoMountComesBackInALivingGuest(t *testing.T) {
	l := newAgainLab(t)
	l.stopOne(2)
	l.startsHere(2)
	l.closed(2)
	l.p.await("the refusal", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded")...)
		return refusedWith(r, err, takeover.BlockCannotFence)
	})
	l.shut(2)
	l.goesDown(2)
	l.rises(2, 42)
	l.closed(2)
	l.takesOver("--stops-recorded")
	l.servesFiles()
}

// C had its authority on the disk and ended before A or B heard of it, so they take its second launch for the first, and it is READY. It
// serves nobody all the same: that no session comes to be is not what keeps such a launch out. The export never opened, so nothing was ever
// selected, not even the root, and no takeover is possible for good. The log says beforehand what that means and what is left to do.
func TestASecondLaunchThatPassesForTheFirst(t *testing.T) {
	var gone atomic.Bool
	gone.Store(true)
	l := &againLab{coldLab: &coldLab{}}
	l.wholeLab = newMountLabWith(t, true, &atomic.Bool{}, &atomic.Bool{}, labSteps{
		first: func(m int, below transport.Network) transport.Network {
			if m == 2 {
				return &silence{below, &gone, &gone}
			}
			return below
		},
		installed: func(w *wholeLab) {
			w.p.lives[2] = append(w.p.lives[2], launchOf(w.serves[2]))
			w.stopOne(2)
			w.p.ontoCopy(2)
			w.startOne(2, w.opts())
		}})
	if n := len(l.p.lives[2]); n != 2 || l.p.lives[2][0] == l.p.lives[2][1] {
		t.Fatalf("C has %d launches", n)
	}
	l.p.await("C is READY", func() bool { return l.serves[2].node.Replication().Ready() == nil })
	l.closed(2)
	if log := l.logs[2].String(); !strings.Contains(log, "no-selected-slot") || !strings.Contains(log, "a new control_dir on every node") {
		t.Errorf("C does not say what is left: %s", log)
	}
	refused := func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded")...)
		return errors.Is(err, errTakeoverRefused) && r.Attempt == "" && slices.Contains(planNamesOf(r.Refused), takeover.BlockNoSlot) // beside others
	}
	l.p.await("the refusal", refused)
	for range 5 {
		time.Sleep(200 * time.Millisecond)
		if !refused() {
			t.Error("another answer")
		}
	}
	l.shut(2)
}

// Nodes start again once the export was open, and before any client wrote: the root is there, so a takeover brings the mount back as ever.
// B alone is not needed: A and C go on.
func TestAStopBeforeAClientWrote(t *testing.T) {
	for _, x := range []struct {
		name string
		down []int
		how  string
	}{{"C", []int{2}, "--stops-recorded"}, {"A", []int{0}, "--stops-recorded"}, {"all", []int{0, 1, 2}, "--cold"}, {"B", []int{1}, ""}} {
		t.Run(x.name, func(t *testing.T) {
			l := &againLab{coldLab: &coldLab{wholeLab: newMountLab(t, true, &atomic.Bool{}, &atomic.Bool{})}}
			root := l.mountAt(2, "before").root
			for _, m := range x.down {
				l.goesDown(m)
			}
			for _, m := range x.down {
				l.rises(m, byte(40+m))
			}
			l.closed(x.down...)
			if x.how != "" {
				l.takesOver(x.how)
			}
			one := l.mountAt(2, "one")
			if !bytes.Equal(one.root, root) {
				t.Error("the root has another handle")
			}
			one.rpc.write(t, one.rpc.createUnchecked(t, one.root, "first"), 0, []byte("a write"), 2)
			if got := string(one.rpc.read(t, one.rpc.lookup(t, one.root, "first"), 0, 100)); got != "a write" {
				t.Errorf("%q", got)
			}
		})
	}
}

// A client sends its calls once more to the next launch of C, as a kernel does that lost the answers. The new launch does not know them. A call
// that gives the same when it is done twice gets the answer that was lost. The others are refused for what they did
// themselves, and a REMOVE takes away what another client put there since. Lab-mount.md says so.
func TestARepeatedCallMeetsTheNextLaunch(t *testing.T) {
	l := newAgainLab(t)
	close(l.stop)
	l.runs.Wait()
	c, none := l.one, make([]byte, 24)
	c.rpc.createUnchecked(t, c.root, "from")
	c.rpc.createUnchecked(t, c.root, "gone")
	c.rpc.createUnchecked(t, c.root, "new-since")
	c.rpc.nfs3(t, "MKDIR", 9, append(dirop(c.root, "gone-dir"), none...))
	calls := []struct {
		what  string
		proc  uint32
		args  []byte
		again uint32
	}{
		{"MKDIR", 9, append(dirop(c.root, "dir"), none...), 17},
		{"RMDIR", 13, dirop(c.root, "gone-dir"), 2},
		{"REMOVE", 12, dirop(c.root, "gone"), 2},
		{"CREATE GUARDED", 8, append(be32(dirop(c.root, "guarded"), 1), none...), 17},
		{"RENAME", 14, append(dirop(c.root, "from"), dirop(c.root, "to")...), 2},
		{"CREATE UNCHECKED", 8, append(be32(dirop(c.root, "unchecked"), 0), none...), 0},
		{"WRITE", 7, opaque(be32(be32(binary.BigEndian.AppendUint64(opaque(nil, l.saved), 0), 5), 2), []byte("later")), 0},
		{"REMOVE of a name that is new since", 12, dirop(c.root, "new-since"), 0},
	}
	send := func(when string, want func(int) uint32) {
		for i, x := range calls {
			_ = c.rpc.conn.SetDeadline(time.Now().Add(time.Minute))
			body, err := c.rpc.call(100003, 3, x.proc, x.args)
			if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != want(i) {
				t.Errorf("%s, %s: %x, %v instead of %d", x.what, when, body, err, want(i))
			}
		}
	}
	first := c.rpc.xid
	send("the first time", func(int) uint32 { return 0 })
	l.goesDown(2)
	l.rises(2, 42)
	l.takesOver("--stops-recorded")
	other := l.mountAt(2, "other")
	other.rpc.createUnchecked(t, other.root, "new-since")
	c.connects()
	c.rpc.xid = first
	send("once more", func(i int) uint32 { return calls[i].again })
	if body, err := other.rpc.call(100003, 3, 3, dirop(other.root, "new-since")); err != nil || binary.BigEndian.Uint32(body) != 2 {
		t.Errorf("the name that is new since: %x, %v", body, err)
	}
}

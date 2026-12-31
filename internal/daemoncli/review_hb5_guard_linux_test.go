//go:build linux

package daemoncli

// Review of hb5 part 7c: nodes of a lab mount over a takeover that end by a crash and start again. A crash is the disk of a moment: the
// whole process stands still (SIGSTOP), the disks are copied, and from then on nothing that the old daemons say reaches anybody.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/testport"
	"git.buetow.org/homelabfs/internal/transport"
)

func isThere(name string) bool { _, err := os.Stat(name); return err == nil }

// cutNet is the network of a node that is gone from the moment that the file mark is there.
type cutNet struct {
	transport.Network
	mark string
}

type cutNetConn struct {
	net.Conn
	mark string
}

type cutNetListener struct {
	net.Listener
	mark string
}

func (n cutNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	if isThere(n.mark) {
		return nil, errors.New("cut")
	}
	c, err := n.Network.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return cutNetConn{c, n.mark}, nil
}

func (n cutNet) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return cutNetListener{l, n.mark}, nil
}

func (l cutNetListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return cutNetConn{c, l.mark}, nil
}

func (c cutNetConn) Write(b []byte) (int, error) {
	if isThere(c.mark) {
		_ = c.Close()
		return 0, errors.New("cut")
	}
	return c.Conn.Write(b)
}

func (c cutNetConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if isThere(c.mark) {
		_ = c.Close()
		return 0, errors.New("cut")
	}
	return n, err
}

// crashLab is a mounted volume whose nodes can crash.
type crashLab struct {
	*againLab
	mark, front string
	open        atomic.Bool // the new daemon of C may be reached
}

// newCrashLab: the nodes of gone will crash. Clients of C come through a proxy, which gives them nothing that the crashed one says.
func newCrashLab(t *testing.T, gone ...int) *crashLab {
	t.Helper()
	l := &crashLab{againLab: &againLab{stop: make(chan struct{})}, mark: filepath.Join(t.TempDir(), "crashed")}
	testNFSLoopback, testNFSUnreservedPorts = true, true
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	nodes := map[string]bool{}
	l.coldLab = &coldLab{wholeLab: newWholeLabWith(t, func(m int, c *Config) {
		withLabMount(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		c.AllOriginNFSLabTakeover, c.AllOriginNamelessEnd = true, true
		if err := os.RemoveAll(filepath.Join(c.ControlDir, "normal-journal")); err != nil {
			t.Fatal(err)
		}
		for _, g := range gone {
			nodes[c.NodeID] = nodes[c.NodeID] || g == m
		}
	}, func(o *serveOptions) {
		o.network = func(c Config, below transport.Network) transport.Network {
			if nodes[c.NodeID] {
				return cutNet{below, l.mark}
			}
			return below
		}
	})}
	front, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = front.Close() })
	l.front = front.Addr().String()
	go func() {
		for {
			c, err := front.Accept()
			if err != nil {
				return
			}
			go l.passes(c)
		}
	}()
	return l
}

func (l *crashLab) passes(c net.Conn) {
	defer func() { _ = c.Close() }()
	lost := func() bool { return isThere(l.mark) && !l.open.Load() }
	if lost() {
		time.Sleep(50 * time.Millisecond)
		return
	}
	to, err := net.Dial("tcp", l.configs[2].AllOriginNFSLabListen)
	if err != nil {
		time.Sleep(50 * time.Millisecond)
		return
	}
	defer func() { _ = to.Close() }()
	go func() { _, _ = io.Copy(to, c); _ = to.Close() }()
	old := !l.open.Load()
	b := make([]byte, 1<<20)
	for {
		n, err := to.Read(b)
		if old && isThere(l.mark) || err != nil {
			return
		}
		if _, err := c.Write(b[:n]); err != nil {
			return
		}
	}
}

// writesHard starts a client of C with a hard mount.
func (l *crashLab) writesHard() {
	l.t.Helper()
	at := l.mountAt(2, "plain")
	l.saved = at.rpc.createUnchecked(l.t, at.root, "saved")
	at.rpc.write(l.t, l.saved, 0, []byte("before"), 2)
	rpc := dialRPC(l.t, l.front)
	l.one = &mountClient{t: l.t, rpc: rpc, root: at.root, name: "one", files: map[string]string{}, hard: l.front}
	l.runs.Go(func() { l.one.changes(l.stop) })
	l.moves()
}

// crash copies the disks of the nodes in one moment and ends the old daemons.
func (l *crashLab) crash(nodes ...int) {
	l.t.Helper()
	images := l.t.TempDir()
	script := "kill -STOP $PPID; sleep 0.05; "
	for _, m := range nodes {
		script += fmt.Sprintf("mkdir %[1]s/%[2]d; cp -a %[3]s %[1]s/%[2]d/control; ", images, m, l.configs[m].ControlDir)
	}
	script += "touch " + l.mark + "; kill -CONT $PPID"
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil { //nolint:gosec // paths of this test
		l.t.Fatalf("%v: %s", err, out)
	}
	for _, m := range nodes {
		l.cancels[m]()
	}
	for _, m := range nodes {
		<-l.done[m] // what it says of its end does not matter
		l.done[m] = nil
		l.isRecorded(m)
		c := l.configs[m]
		c.ControlDir = filepath.Join(images, itoa(m), "control")
		c.AllOriginAuthority = filepath.Join(c.ControlDir, "authority")
		l.configs[m] = c
	}
}

func (l *crashLab) judges(others ...*mountClient) {
	l.t.Helper()
	l.open.Store(true)
	l.servesFiles(others...)
}

// All three crash in one moment while clients write at C and at A. Every write that one of them was told of is there behind the cold start.
func TestReviewGuardCrashOfAll(t *testing.T) {
	for i := range 3 {
		t.Run(itoa(i), func(t *testing.T) {
			l := newCrashLab(t, 0, 1, 2)
			l.writesHard()
			a := l.mountAt(0, "a")
			var told sync.WaitGroup
			files := map[string]string{}
			var done atomic.Int32
			told.Go(func() { // a soft client of A, which believes each OK that came before the crash
				for n := 0; ; n++ {
					name := fmt.Sprintf("a%d", n%3)
					_ = a.rpc.conn.SetDeadline(time.Now().Add(time.Minute))
					again := func(proc uint32, args []byte) (body []byte, err error) {
						for {
							if body, err = a.rpc.call(100003, 3, proc, args); err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 10008 || isThere(l.mark) {
								return body, err
							}
							time.Sleep(20 * time.Millisecond)
						}
					}
					body, err := again(8, append(be32(dirop(a.root, name), 0), make([]byte, 24)...))
					if isThere(l.mark) || err != nil || len(body) < 48 || binary.BigEndian.Uint32(body) != 0 {
						t.Logf("the last CREATE at A: %v %.8x", err, body)
						return
					}
					data := fmt.Sprintf("%06d of a", n)
					body, err = again(7, opaque(be32(be32(be32(be32(opaque(nil, body[12:48]), 0), 0), uint32(len(data))), 2), []byte(data)))
					if isThere(l.mark) || err != nil || binary.BigEndian.Uint32(body) != 0 {
						t.Logf("the last WRITE at A: %v %.8x", err, body)
						delete(files, name) // in doubt: the old or the new one
						return
					}
					files[name] = data
					done.Add(1)
				}
			})
			l.p.await("writes at A", func() bool { return done.Load() > 4 })
			time.Sleep(time.Duration(13+37*i) * time.Millisecond)
			l.crash(0, 1, 2)
			told.Wait()
			l.rises(1, 41)
			l.rises(2, 42)
			l.closed(1, 2)
			l.takesOver("--cold")
			l.judges(&mountClient{t: t, name: "a", files: files})
			if len(files) < 2 {
				t.Error("A's client was told of too little")
			}
			t.Logf("A's client: %v", files)
		})
	}
}

// Only C crashes, A and B live.
func TestReviewGuardCrashOfC(t *testing.T) {
	for i := range 3 {
		t.Run(itoa(i), func(t *testing.T) {
			l := newCrashLab(t, 2)
			l.writesHard()
			time.Sleep(time.Duration(230+170*i) * time.Millisecond)
			l.crash(2)
			l.rises(2, 42)
			l.closed(2)
			l.takesOver("--stops-recorded")
			l.judges()
		})
	}
}

// B crashes, then C, each at its own moment: B with the frames that C wrote later missing.
func TestReviewGuardCrashOfCBehindANewB(t *testing.T) {
	l := newCrashLab(t, 2)
	l.writesHard()
	l.goesDown(1)
	l.rises(1, 41)
	l.closed(1)
	l.moves()
	l.crash(2)
	l.rises(2, 42)
	l.closed(1, 2)
	l.takesOver("--cold")
	l.judges()
}

// Only A starts again: in a new guest (g), or its daemon alone (d). The mount at C goes on behind a takeover without --cold; in a new guest it
// needs --stops-recorded, of which A's log speaks only for C.
func TestReviewGuardOnlyA(t *testing.T) {
	for _, guest := range []bool{true, false} {
		for _, how := range []string{"", "--stops-recorded", "--cold"} {
			t.Run(map[bool]string{true: "g", false: "d"}[guest]+map[string]string{"": "", "--stops-recorded": "s", "--cold": "c"}[how], func(t *testing.T) {
				l := newAgainLab(t)
				if guest {
					l.goesDown(0)
					l.rises(0, 40)
				} else {
					l.stopOne(0)
					l.startsHere(0)
				}
				l.closed(0)
				attempt, why := "", ""
				for end := time.Now().Add(20 * time.Second); attempt == "" && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
					more := l.named()
					if how != "" {
						more = append(more, how)
					}
					r, _, err := l.give(2, "takeover-start", more...)
					attempt, why = r.Attempt, fmt.Sprintf("%+v %v", r.Refused, err)
				}
				if attempt == "" {
					close(l.stop)
					l.one.rpc.conn.Close()
					t.Logf("refused: %s", why)
					if how != "--cold" && (how != "" || !guest) {
						t.Error("no takeover")
					}
					return
				}
				if how == "--cold" || how == "" && guest {
					t.Error("not refused")
				}
				if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
					t.Fatalf("%+v", c)
				}
				l.servesFiles()
				t.Log("FINISHED")
			})
		}
	}
}

// B was started again and is of no use to anybody. Lab-mount.md says that the mount at C goes on under A: for how long?
func TestReviewGuardManyChangesBesideANewB(t *testing.T) {
	l := newAgainLab(t)
	l.goesDown(1)
	l.rises(1, 41)
	l.closed(1)
	from := l.one.count()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end) && l.one.count() < from+80 && !t.Failed(); time.Sleep(50 * time.Millisecond) {
	}
	t.Logf("%d rounds beside the new B", l.one.count()-from)
	close(l.stop)
	l.runs.Wait()
}

// A falls silent in the moment in which C is told to stop: C still has its session, so it waits for true answers. How long, and what then?
func TestReviewGuardStopBesideAMuteA(t *testing.T) {
	l := newAgainLab(t)
	l.doubt = true
	l.mute.Store(true)
	time.Sleep(20 * time.Millisecond)
	began := time.Now()
	l.stopOne(2)
	took := time.Since(began)
	t.Logf("the stop took %v; the client: %d IO", took, l.one.unknown)
	if took > 8*time.Second {
		t.Error("the stop took too long")
	}
	l.isRecorded(2)
	l.goesDown(0)
	l.rises(2, 42)
	l.closed(2)
	l.takesOver("--stops-recorded")
	l.servesFiles()
}

// C starts again once more at C3 of the takeover, and again right behind its end.
func TestReviewGuardCAgainInAndBehindTheTakeover(t *testing.T) {
	l := newAgainLab(t)
	l.goesDown(2)
	l.rises(2, 42)
	l.closed(2)
	first := ""
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded")...)
		first = r.Attempt
		return err == nil
	})
	l.comesTo(2, "C3", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	l.goesDown(2)
	l.rises(2, 43)
	l.joined(2)
	l.shut(2)
	l.takesOver("--stops-recorded", "--supersede", first)
	l.moves()
	l.stopOne(2)
	l.isRecorded(2)
	l.rises(2, 44)
	time.Sleep(3 * time.Second)
	l.shut(2)
	if log := l.logs[2].String(); !strings.Contains(log, "behind a takeover") {
		t.Error("C does not say that it is behind a takeover")
	}
	close(l.stop)
	_ = l.one.rpc.conn.Close()
}

// The same with calls of A's clients under way at C, which are no connection of C's front end: the stop is as short, and ends well.
func TestReviewGuardStopBesideRelayedCalls(t *testing.T) {
	for i := range 4 {
		t.Run(itoa(i), func(t *testing.T) {
			l := newAgainLab(t)
			a := l.mountAt(0, "a")
			sent := make(chan string, 1)
			go func() {
				for n := 0; ; n++ {
					_ = a.rpc.conn.SetDeadline(time.Now().Add(time.Minute))
					body, err := a.rpc.call(100003, 3, 9, append(dirop(a.root, "a"+itoa(n)), make([]byte, 24)...))
					if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 0 && binary.BigEndian.Uint32(body) != 10008 {
						sent <- fmt.Sprintf("MKDIR %d at A: %v %.8x", n, err, body)
						return
					}
				}
			}()
			time.Sleep(time.Duration(200+7*i) * time.Millisecond)
			if i%2 == 0 {
				l.mute.Store(true)
				time.Sleep(time.Duration(i) * time.Millisecond)
			}
			began := time.Now()
			l.stopOne(2)
			took := time.Since(began)
			t.Logf("the stop took %v; %s", took, <-sent)
			if took > 6*time.Second {
				t.Error("the stop took too long")
			}
			close(l.stop)
			_ = l.one.rpc.conn.Close()
		})
	}
}

// RED, a finding: C's daemon was started twice before the first authority was made. The new launch is READY and its export is closed. Log and
// status tell the operator to give takeover-start, which is refused for good (no-selected-slot: nothing was ever written). Before hb5 the
// second start was refused, with the way out (new control_dirs). With that refusal back for a node without an authority file this test ends
// at the start of C.
func TestReviewGuardRedStartedTwiceBeforeTheVolume(t *testing.T) {
	l := &againLab{coldLab: &coldLab{wholeLab: newMountLabWith(t, true, &atomic.Bool{}, &atomic.Bool{}, func(m int, c *Config) {
		if m != 2 {
			return
		}
		node, err := fsapi.ParseUUID(c.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		life, err := cluster.Start(t.Context(), c.ControlDir, uuidN(1), node)
		if err = errors.Join(err, life.Close()); err != nil {
			t.Fatal(err)
		}
	})}}
	l.p.await("C is READY", func() bool { return l.serves[2].node.Replication().Ready() == nil })
	l.closed(2)
	r, err := l.p.call(2, clientRoot, createCommand(l.p.root(2), "direct"))
	t.Logf("a call beside the mount: %+v, %v", r, err)
	l.p.await("A says that it is ready", func() bool { return strings.Contains(l.logs[0].String(), labReady) })
	a := dialRPC(t, l.configs[0].AllOriginNFSLabListen)
	_ = a.conn.SetDeadline(time.Now().Add(3 * time.Second))
	body, err := a.call(100005, 3, 1, opaque(nil, []byte("/")))
	t.Logf("a mount at A: %x, %v", body, err)
	for i := range 60 {
		r, _, err := l.give(2, "takeover-start", l.named()...)
		if err == nil {
			return
		}
		if i == 59 {
			t.Errorf("the status says takeover-start, and that says %+v", r.Refused)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// A RENAME is repeated behind the takeover, and another client made the old name anew since. The new file takes the place of the one that
// the first RENAME put there, so that one is lost with its data. Lab-mount.md says only that the new one is renamed.
func TestReviewGuardARepeatedRenameLosesTheFirstFile(t *testing.T) {
	l := newAgainLab(t)
	close(l.stop)
	l.runs.Wait()
	c := l.one
	c.rpc.write(t, c.rpc.createUnchecked(t, c.root, "from"), 0, []byte("precious"), 2)
	args, first := append(dirop(c.root, "from"), dirop(c.root, "to")...), c.rpc.xid
	c.rpc.nfs3(t, "RENAME", 14, args)
	l.goesDown(2)
	l.rises(2, 42)
	l.takesOver("--stops-recorded")
	other := l.mountAt(2, "other")
	other.rpc.write(t, other.rpc.createUnchecked(t, other.root, "from"), 0, []byte("another"), 2)
	c.connects()
	c.rpc.xid = first
	c.rpc.nfs3(t, "RENAME", 14, args)
	if got := string(other.rpc.read(t, other.rpc.lookup(t, other.root, "to"), 0, 100)); got != "another" {
		t.Errorf("behind the repeated RENAME: %q", got)
	}
}

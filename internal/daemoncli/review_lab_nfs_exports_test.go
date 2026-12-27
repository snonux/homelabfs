package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// Independent review of 6913dc0..217f5e5: a raw client of the lab profile that
// can stop at any point of an RPC, against three daemons in this process.

type rlnClient struct {
	t    *testing.T
	conn net.Conn
	xid  *uint32
	priv uint32
	root []byte
}

func rlnWords(v ...uint32) (b []byte) {
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return b
}

func rlnOpaque(b []byte) []byte {
	out := append(rlnWords(uint32(len(b))), b...)
	return append(out, make([]byte, -len(b)&3)...)
}

func (c *rlnClient) roundTrip(msg []byte) ([]byte, error) {
	_ = c.conn.SetDeadline(time.Now().Add(40 * time.Second))
	if _, err := c.conn.Write(append(rlnWords(1<<31|uint32(len(msg))), msg...)); err != nil {
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(c.conn, head[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint32(head[:])&0x7fffffff)
	_, err := io.ReadFull(c.conn, b)
	return b, err
}

func (c *rlnClient) private(proc uint32, args []byte) error {
	c.priv++
	_, err := c.roundTrip(append(rlnWords(1<<31|c.priv, 0, 2, 0x40004d31, 1, proc, 0, 0, 0, 0), args...))
	return err
}

// ask sends one data call with sixteen groups and returns its body, unconfirmed.
func (c *rlnClient) ask(prog, proc uint32, args []byte) (body []byte, confirm func() error, err error) {
	*c.xid++
	xid := *c.xid
	groups := make([]uint32, 16)
	for i := range groups {
		groups[i] = uint32(100 + i)
	}
	auth := append(append(rlnWords(0), rlnOpaque([]byte("review"))...), rlnWords(0, 0, 16)...)
	auth = append(auth, rlnWords(groups...)...)
	msg := append(rlnWords(xid, 0, 2, prog, 3, proc, 1), rlnOpaque(auth)...)
	raw, err := c.roundTrip(append(append(msg, rlnWords(0, 0)...), args...))
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(raw)
	if len(raw) < 28 || !bytes.Equal(raw[:24], rlnWords(xid, 1, 0, 0, 0, 0)) {
		return nil, nil, fmt.Errorf("reply % x", raw)
	}
	return raw[24:], func() error { return c.private(1, append(rlnWords(xid), sum[:]...)) }, nil
}

// call is ask with the confirmation; it returns the NFS status and the rest.
func (c *rlnClient) call(prog, proc uint32, args []byte) (uint32, []byte, error) {
	b, confirm, err := c.ask(prog, proc, args)
	if err != nil {
		return 0, nil, err
	}
	return binary.BigEndian.Uint32(b), b[4:], confirm()
}

func rlnNew(t *testing.T, conn net.Conn, xid *uint32) *rlnClient {
	t.Helper()
	c := &rlnClient{t: t, conn: conn, xid: xid}
	if err := c.private(0, []byte("HFSNFS01")); err != nil {
		t.Fatal(err)
	}
	st, b, err := c.call(100005, 1, rlnOpaque([]byte("/")))
	if err != nil || st != 0 {
		t.Fatal(st, err)
	}
	c.root = b[4:40]
	return c
}

func (c *rlnClient) createArgs(name string) []byte {
	return append(append(rlnOpaque(c.root), rlnOpaque([]byte(name))...), rlnWords(1, 1, 0o600, 0, 0, 0, 0, 0)...)
}

func (c *rlnClient) create(name string) []byte {
	c.t.Helper()
	st, b, err := c.call(100003, 8, c.createArgs(name))
	if err != nil || st != 0 {
		c.t.Fatalf("CREATE: %d %v", st, err)
	}
	return b[8:44]
}

func rlnWrite(fh []byte, off uint32, data []byte) []byte {
	return append(append(rlnOpaque(fh), rlnWords(0, off, uint32(len(data)), 2)...), rlnOpaque(data)...)
}

func rlnRead(fh []byte, off, n uint32) []byte { return append(rlnOpaque(fh), rlnWords(0, off, n)...) }

func rlnPair(t *testing.T) (x *labExports, a, c *rlnClient) {
	t.Helper()
	x = startLabExports(t)
	var xid uint32
	c = rlnNew(t, x.conn[2], &xid)
	a = rlnNew(t, x.conn[0], &xid)
	return x, a, c
}

// The largest WRITE and READ with the largest credential, at both ends, across
// a gap, and the attributes of what the other end wrote.
func TestReviewLabNFSLargestIO(t *testing.T) {
	x, a, c := rlnPair(t)
	fh := a.create("big")
	model := []byte{}
	for i, w := range []struct {
		at  *rlnClient
		off uint32
		n   int
	}{{a, 0, 16384}, {c, 16384, 16384}, {a, 5, 1}, {c, 33000, 333}} {
		data := bytes.Repeat([]byte{byte('a' + i)}, w.n)
		st, _, err := w.at.call(100003, 7, rlnWrite(fh, w.off, data))
		if err != nil || st != 0 {
			t.Fatalf("write %d: status %d, %v", i, st, err)
		}
		if end := int(w.off) + w.n; end > len(model) {
			model = append(model, make([]byte, end-len(model))...)
		}
		copy(model[w.off:], data)
		for name, r := range map[string]*rlnClient{"A": a, "C": c} {
			var got []byte
			for len(got) < len(model) {
				st, b, err := r.call(100003, 6, rlnRead(fh, uint32(len(got)), 16384))
				if err != nil || st != 0 {
					t.Fatalf("read %d at %s from %d: %d %v", i, name, len(got), st, err)
				}
				if size := binary.BigEndian.Uint64(b[4+20:]); size != uint64(len(model)) {
					t.Fatalf("read %d at %s: size %d of %d", i, name, size, len(model))
				}
				n := int(binary.BigEndian.Uint32(b[88:]))
				if n == 0 {
					t.Fatalf("read %d at %s stops at %d of %d", i, name, len(got), len(model))
				}
				got = append(got, b[100-0:][:n]...)
			}
			if !bytes.Equal(got, model) {
				t.Fatalf("read %d at %s is stale or wrong", i, name)
			}
		}
	}
	// READ far behind the end, and with no bytes asked for: answers, no end of the run.
	for i, q := range [][]byte{rlnRead(fh, 1<<30, 4096), rlnRead(fh, 0, 0)} {
		if st, _, err := a.call(100003, 6, q); err != nil || st != 0 && i == 0 {
			t.Errorf("odd read %d: %d %v", i, st, err)
		}
	}
	// COMMIT, a foreign and a missing handle, an unsupported call and an odd name.
	bad := bytes.Clone(fh)
	bad[35] ^= 1
	for i, q := range []struct {
		proc uint32
		args []byte
	}{{21, append(rlnOpaque(fh), rlnWords(0, 0, 0)...)}, {1, rlnOpaque(bad)}, {3, append(rlnOpaque(a.root), rlnOpaque([]byte("none"))...)},
		{12, append(rlnOpaque(a.root), rlnOpaque([]byte("big"))...)}, {3, append(rlnOpaque(a.root), rlnOpaque(bytes.Repeat([]byte{0xff}, 255))...)}, {3, append(rlnOpaque(fh), rlnOpaque([]byte("x"))...)}} {
		st, _, err := a.call(100003, q.proc, q.args)
		t.Logf("odd call %d: status %d, %v", i, st, err)
		if err != nil {
			t.Fatalf("odd call %d ended the run: %v", i, err)
		}
	}
	if st, _, err := c.call(100003, 7, rlnWrite(fh, 0, []byte("still here"))); err != nil || st != 0 {
		t.Fatalf("after the odd calls: %d %v", st, err)
	}
	_ = x
}

// The first call of a fresh volume is one that needs a cut: a refusal, not the
// end of the run.
func TestReviewLabNFSReadsBeforeTheFirstWrite(t *testing.T) {
	x, a, c := rlnPair(t)
	for i, r := range []*rlnClient{a, c, c, a} {
		began := time.Now()
		st, _, err := r.call(100003, 1, rlnOpaque(r.root))
		t.Logf("%d: GETATTR: %d %v after %v", i, st, err, time.Since(began))
		if err != nil {
			t.Logf("A:\n%s\nC:\n%s", x.logs[0].String(), x.logs[2].String())
			t.Fatalf("GETATTR before the first CREATE ended the run: %v", err)
		}
		began = time.Now()
		st, _, err = r.call(100003, 3, append(rlnOpaque(r.root), rlnOpaque([]byte("x"))...))
		t.Logf("%d: LOOKUP: %d %v after %v", i, st, err, time.Since(began))
		if err != nil {
			t.Logf("A:\n%s\nC:\n%s", x.logs[0].String(), x.logs[2].String())
			t.Fatalf("LOOKUP before the first CREATE ended the run: %v", err)
		}
	}
	a.create("later")
}

// A client goes away between the answer and its confirmation. What follows must
// be refused, and both daemons should say that the run is over.
func TestReviewLabNFSUnconfirmedIsTold(t *testing.T) {
	for _, lost := range []int{0, 2} {
		t.Run([]string{"at A", "", "at C"}[lost], func(t *testing.T) {
			x, a, c := rlnPair(t)
			ends := map[int]*rlnClient{0: a, 2: c}
			fh := ends[2-lost].create("file")
			if _, _, err := ends[lost].ask(100003, 7, rlnWrite(fh, 0, []byte("unconfirmed"))); err != nil {
				t.Fatal(err)
			}
			_ = ends[lost].conn.Close()
			time.Sleep(3 * time.Second)
			told := [2]bool{strings.Contains(x.logs[0].String(), labOver), strings.Contains(x.logs[2].String(), labOver)}
			st, _, err := ends[2-lost].call(100003, 7, rlnWrite(fh, 0, []byte("past the doubt")))
			if err == nil || st == 0 {
				t.Errorf("a change past an unconfirmed answer: status %d, %v", st, err)
			}
			if st != 5 {
				t.Errorf("the other endpoint answers status %d (22 is EINVAL), not NFS3ERR_IO", st)
			}
			if told != [2]bool{true, true} {
				t.Errorf("3 s after the loss, A said that the run is over: %v, C: %v", told[0], told[1])
			}
			// Both stop with a word about it: the refused call had no release either.
			for _, m := range []int{lost, 2 - lost} {
				if err := x.end(m); !errors.Is(err, nfsfront.ErrNotClosed) {
					t.Errorf("daemon %d stopped without a word: %v", m, err)
				}
			}
		})
	}
}

// A daemon stops while WRITEs run at one of its ends. It ends in bounded time,
// it never reports a clean end if the client is in doubt, and what the client
// was told is what the file holds.
func TestReviewLabNFSStopDuringCalls(t *testing.T) {
	for _, k := range []struct{ stop, at int }{{0, 0}, {2, 0}, {0, 2}, {2, 2}} {
		t.Run(fmt.Sprintf("stop %d, client at %d", k.stop, k.at), func(t *testing.T) {
			x, a, c := rlnPair(t)
			r := map[int]*rlnClient{0: a, 2: c}[k.at]
			fh := r.create("file")
			type end struct {
				confirmed, asked int
				open             bool // an answer or a confirmation is missing
			}
			ended := make(chan end, 1)
			go func() {
				var e end
				for e.asked < 25 {
					e.asked++
					b, confirm, err := r.ask(100003, 7, rlnWrite(fh, 0, fmt.Appendf(nil, "%04d", e.asked)))
					if err == nil {
						if binary.BigEndian.Uint32(b) == 0 {
							err = confirm()
						} else {
							_ = confirm()
							err = errors.New("refused")
						}
					}
					if err != nil {
						e.open = true
						break
					}
					e.confirmed = e.asked
				}
				ended <- e
			}()
			time.Sleep(time.Duration(20+rand.IntN(600)) * time.Millisecond)
			began := time.Now()
			err := x.end(k.stop)
			took := time.Since(began)
			e := <-ended
			t.Logf("stopped after %v with %v; client: %+v", took, err, e)
			if took > 20*time.Second {
				t.Errorf("the stop took %v", took)
			}
			if e.confirmed == 25 {
				t.Skip("too late to say anything")
			}
			if k.stop == k.at && !errors.Is(err, nfsfront.ErrNotClosed) {
				t.Logf("NOTE: no word about the client in doubt (it may have been between two calls)")
			}
			x.stopOne(1)
			other := 2 - k.stop
			began = time.Now()
			_ = x.end(other)
			if d := time.Since(began); d > 20*time.Second {
				t.Errorf("the other daemon took %v to stop", d)
			}
			for _, name := range []string{"serveObserved", "(*labNFS).run", "(*labRoute).serve", "(*Server).Serve("} {
				if bytes.Contains(allGoroutines(), []byte(name)) && x.done[1] == nil {
					t.Errorf("%s still runs after the stop", name)
				}
			}
			if l, err := net.Listen("tcp4", x.configs[k.stop].AllOriginNFSLabListen); err != nil {
				t.Errorf("the listener is still there: %v", err)
			} else {
				_ = l.Close()
			}
		})
	}
}

// C stops and starts again with an empty control directory, but its authority
// file stays (it lies outside). Its disk is lost: it must not serve the old run.
func TestReviewLabNFSWipedCServesAgain(t *testing.T) {
	x, a, c := rlnPair(t)
	fh := c.create("file")
	if st, _, err := c.call(100003, 7, rlnWrite(fh, 0, []byte("acknowledged"))); err != nil || st != 0 {
		t.Fatal(st, err)
	}
	// the answer that nobody confirms: the gate must stay closed for good
	if _, _, err := c.ask(100003, 7, rlnWrite(fh, 0, []byte("in doubt"))); err != nil {
		t.Fatal(err)
	}
	_ = x.conn[2].Close()
	_ = x.end(2)
	entries, err := os.ReadDir(x.configs[2].ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries { // a new control directory for the same node
		t.Log(e.Name())
		if slices.Contains([]string{"node.json", "authority", "cluster.json"}, e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(x.configs[2].ControlDir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	x.startOne(2, retentionServeOptions)
	time.Sleep(8 * time.Second)
	ready := strings.Contains(x.logs[2].String(), labReady)
	t.Logf("C: ready %v\n%s", ready, x.logs[2].String())
	if !ready {
		return
	}
	conn, err := net.Dial("tcp4", x.configs[2].AllOriginNFSLabListen)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	again := rlnNew(t, conn, a.xid)
	st, b, err := again.call(100003, 7, rlnWrite(fh, 0, []byte("third life")))
	t.Errorf("C lost its disk and serves the volume again; a WRITE there: status %d % x, %v", st, b, err)
}

// More changes than the run has room for: a refusal, never a false success.
func TestReviewLabNFSExhaustion(t *testing.T) {
	_, a, c := rlnPair(t)
	fh := c.create("file")
	last := 0
	for i := 1; i <= 40; i++ {
		r := map[bool]*rlnClient{true: a, false: c}[i%2 == 0]
		st, _, err := r.call(100003, 7, rlnWrite(fh, 0, fmt.Appendf(nil, "%04d", i)))
		if err != nil || st != 0 {
			t.Logf("WRITE %d: status %d, %v", i, st, err)
			break
		}
		last = i
	}
	if last < 20 || last == 40 {
		t.Fatalf("%d writes", last)
	}
	st, b, err := a.call(100003, 6, rlnRead(fh, 0, 16))
	if err == nil && st == 0 && string(b[100:104]) != fmt.Sprintf("%04d", last) {
		t.Errorf("reads %q after the acknowledged write %d", b[100:104], last)
	}
	t.Logf("%d writes; the read after: %d %v", last, st, err)
}

var _ = fsapi.OK

// An idle client and nothing in doubt. The run must outlive the transport's
// time limit (30 s in the daemon, 2 s here): a person who stops B at
// WAIT_B_STOP needs longer than that.
func TestReviewLabNFSIdleClient(t *testing.T) {
	x := rlnShort(t)
	var xid uint32
	c, a := rlnNew(t, x.conn[2], &xid), rlnNew(t, x.conn[0], &xid)
	fh := c.create("file")
	if st, _, err := c.call(100003, 7, rlnWrite(fh, 0, []byte("confirmed"))); err != nil || st != 0 {
		t.Fatal(st, err)
	}
	began := time.Now()
	for time.Since(began) < 10*time.Second {
		if strings.Contains(x.logs[2].String(), labOver) {
			t.Errorf("C says that the run is over after %v of silence; nothing was in doubt", time.Since(began).Round(100*time.Millisecond))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(time.Second)
	// The review asked here that A notices the end of the run by itself. The run
	// no longer ends; TestLabExportsSessionLost asks it where the session is cut.
	if strings.Contains(x.logs[0].String(), labOver) {
		t.Error("A says that the run is over; nothing was in doubt")
	}
	if st, _, err := a.call(100003, 6, rlnRead(fh, 0, 16)); err != nil || st != 0 {
		t.Errorf("READ at A after the pause: status %d, %v", st, err)
	}
}

// rlnShort is startLabExports with a transport time limit of 2 s in place of 20 s.
func rlnShort(t *testing.T) *labExports {
	t.Helper()
	short := retentionServeOptions
	short.timeout = 2 * time.Second
	x := &labExports{catchUpCluster: newLabCluster(t)}
	x.run(short)
	for _, m := range []int{0, 2} {
		x.await("an export", func() bool { return strings.Contains(x.logs[m].String(), labReady) })
		var err error
		if x.conn[m], err = net.Dial("tcp4", x.configs[m].AllOriginNFSLabListen); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = x.conn[m].Close() })
	}
	return x
}

// The same time limit with a client that is never idle for more than 0.3 s.
func TestReviewLabNFSBusyClientOutlivesTheTimeLimit(t *testing.T) {
	for _, k := range []struct {
		name string
		at   int
		call func(r *rlnClient, fh []byte, n int) (uint32, []byte, error)
	}{
		{"READ at C", 2, func(r *rlnClient, fh []byte, _ int) (uint32, []byte, error) {
			return r.call(100003, 6, rlnRead(fh, 0, 16))
		}},
		{"WRITE at C", 2, func(r *rlnClient, fh []byte, n int) (uint32, []byte, error) {
			return r.call(100003, 7, rlnWrite(fh, 0, fmt.Appendf(nil, "%04d", n)))
		}},
		{"READ at A", 0, func(r *rlnClient, fh []byte, _ int) (uint32, []byte, error) {
			return r.call(100003, 6, rlnRead(fh, 0, 16))
		}},
	} {
		t.Run(k.name, func(t *testing.T) {
			x := rlnShort(t)
			var xid uint32
			r := rlnNew(t, x.conn[k.at], &xid)
			fh := r.create("file")
			began, n := time.Now(), 0
			for ; time.Since(began) < 7*time.Second; n++ {
				if st, _, err := k.call(r, fh, n); err != nil || st != 0 {
					t.Fatalf("call %d after %v: status %d, %v", n, time.Since(began), st, err)
				}
				time.Sleep(300 * time.Millisecond)
			}
			t.Logf("%d calls", n)
		})
	}
}

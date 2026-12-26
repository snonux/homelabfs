package csihostapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
)

func (h *host) clientConfig(addr string) ClientConfig {
	return ClientConfig{Cluster: testCluster, Worker: "r0", Host: netip.MustParseAddrPort(addr), Certificate: h.node(), ServerCA: h.serverCA.cert}
}

func (h *host) newClient(addr string) *Client {
	h.t.Helper()
	c, err := NewClient(h.clientConfig(addr))
	if err != nil {
		h.t.Fatal(err)
	}
	c.anyPort = true
	return c
}

func wantError(t *testing.T, err error, code Code, reason string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || *e != (Error{code, reason}) {
		t.Fatalf("got %v, want %s %s", err, code, reason)
	}
}

func TestClientLifecycle(t *testing.T) {
	h := running(t, nil)
	c, ctx := h.newClient(h.addr), t.Context()
	st, err := c.Status(ctx, volA, "music-writer")
	if err != nil || !st.Ready || st.Stage != nil || st.Authority != h.backend.auth {
		t.Fatalf("%+v, %v", st, err)
	}
	s, err := c.Stage(ctx, h.stageA())
	if err != nil || s != (StageResult{1, testExport, testFileID}) {
		t.Fatalf("%+v, %v", s, err)
	}
	p := h.publishA(1)
	g, err := c.Publish(ctx, p)
	if err != nil || g != 1 {
		t.Fatalf("%d, %v", g, err)
	}
	if st, err = c.Status(ctx, volA, "music-writer"); err != nil || st.Stage == nil || len(st.Stage.Publications) != 1 {
		t.Fatalf("%+v, %v", st, err)
	}
	u := UnstageRequest{refA(1), h.backend.auth}
	wantError(t, c.Unstage(ctx, u), CodeRefused, "live-publications")
	if err := errors.Join(c.Unpublish(ctx, UnpublishRequest{p, g}), c.Unstage(ctx, u)); err != nil {
		t.Fatal(err)
	}
	_, err = c.Status(ctx, volForeign, "music-writer")
	wantError(t, err, CodeDenied, "view-not-allowed")
	wantError(t, AsError(csirecord.ErrClaimHeld), CodeUnavailable, "claim-held")
}

// heard is a listener that notes when the guest opens a connection, which it can only do
// with frames of its own.
type heard struct {
	net.Listener
	guest *atomic.Bool
}

func (l heard) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil {
		l.guest.Store(true)
	}
	return conn, err
}

// TestEachStageIsHeard: the host proves the guest by a frame of the last seconds (task
// cc5). Each Stage, also one that repeats a refused one after a long silence, reaches the
// backend only after new frames of the guest: no connection is kept from call to call.
func TestEachStageIsHeard(t *testing.T) {
	h := start(t, nil)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var guest, proved atomic.Bool
	h.backend.before = func(context.Context) error {
		if !guest.Load() {
			t.Error("the backend was asked without a new frame of the guest")
		}
		if !proved.Load() {
			return &Error{CodeUnavailable, "guest-not-client"}
		}
		return nil
	}
	h.runOn(heard{l, &guest})
	c := h.newClient(h.addr)
	for try := range 4 {
		guest.Store(false) // a long silence
		proved.Store(try >= 2)
		_, err := c.Stage(t.Context(), h.stageA())
		if try < 2 {
			wantError(t, err, CodeUnavailable, "guest-not-client")
		} else if err != nil {
			t.Fatal(err)
		}
		if n := h.backend.calls.Load(); n != int64(try+1) {
			t.Fatalf("%d calls after %d tries", n, try+1)
		}
	}
}

// A real server admits the client's own source port. Binding one needs root.
func TestClientReservedSourcePort(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	h := start(t, nil)
	h.server.anyPort = false
	h.run()
	c := h.newClient(h.addr)
	c.anyPort = false
	for range 3 {
		if _, err := c.Status(t.Context(), volA, "music-writer"); err != nil {
			t.Fatal(err)
		}
	}
}

// 6d5: only a test's switch frees a client from the reserved port, and root's never.
func TestClientAnyPortIsForTests(t *testing.T) {
	h := start(t, nil)
	defer func(old bool) { testAnyPort = old }(testAnyPort)
	for _, on := range []bool{false, true} {
		testAnyPort = on
		c, err := NewClient(h.clientConfig("127.0.0.1:7443"))
		if err != nil {
			t.Fatal(err)
		}
		if want := on && os.Geteuid() != 0; c.anyPort != want {
			t.Errorf("switch %v, uid %d: any port %v", on, os.Geteuid(), c.anyPort)
		}
	}
}

// The kernel's NFS client uses the ports from 665 on.
func TestClientSourcePortRange(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	h := running(t, nil)
	c := h.newClient(h.addr)
	c.anyPort = false
	for range 20 {
		conn, err := c.dial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if p := conn.LocalAddr().(*net.TCPAddr).Port; p < 512 || p > 664 {
			t.Errorf("source port %d", p)
		}
		_ = conn.(*net.TCPConn).SetLinger(0) // a normal close would keep the port for a minute
		_ = conn.Close()
	}
}

func TestClientRefusesAnotherViewsStage(t *testing.T) {
	h := running(t, nil)
	c := h.newClient(h.addr)
	if _, err := c.Stage(t.Context(), h.stageA()); err != nil {
		t.Fatal(err)
	}
	st, err := c.Status(t.Context(), volA, "music-writer")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(Response{Version: Version, Result: raw})
	if err != nil {
		t.Fatal(err)
	}
	addr, _, _ := h.scripted(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...))
	other := h.newClient(addr)
	if _, err := other.Status(t.Context(), volA, "music-writer"); err != nil {
		t.Fatal(err)
	}
	for _, v := range []ViewRequest{{volB, "music-writer"}, {volA, "music-state"}} {
		_, err := other.Status(t.Context(), v.Volume, v.View)
		wantError(t, err, CodeInternal, "malformed-response")
	}
}

func TestAnswered(t *testing.T) {
	for reason, want := range map[string]bool{"host-unreachable": false, "host-deadline": false, "malformed-response": true, "claim-held": true} {
		if Answered(fmt.Errorf("x: %w", &Error{CodeUnavailable, reason})) != want {
			t.Error(reason)
		}
	}
	if !Answered(nil) || Answered(errors.New("x")) {
		t.Error("no answer of the host")
	}
	failed, _ := wireError(csirecord.ErrFailed)
	if !Answered(failed) || OutcomeKnown(failed) || !OutcomeKnown(nil) || !OutcomeKnown(&Error{CodeUnavailable, "claim-held"}) || OutcomeKnown(&Error{CodeUnavailable, reasonUnreachable}) {
		t.Error("outcome")
	}
}

// The client never has more handshakes open than the server allows.
func TestClientConcurrency(t *testing.T) {
	h := running(t, nil)
	c := h.newClient(h.addr)
	var all sync.WaitGroup
	for range 40 {
		all.Go(func() {
			if _, err := c.Status(t.Context(), volA, "music-writer"); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if e := h.events.take(); len(e) != 0 {
		t.Fatalf("events %v", e)
	}
}

func TestClientConfig(t *testing.T) {
	h := start(t, nil)
	for name, change := range map[string]func(*ClientConfig){
		"cluster":            func(c *ClientConfig) { c.Cluster = csirecord.ID{} },
		"other worker":       func(c *ClientConfig) { c.Worker = "r1" },
		"public host":        func(c *ClientConfig) { c.Host = netip.MustParseAddrPort("8.8.8.8:1") },
		"no port":            func(c *ClientConfig) { c.Host = netip.AddrPortFrom(loopback, 0) },
		"no certificate":     func(c *ClientConfig) { c.Certificate = tls.Certificate{} },
		"no server CA":       func(c *ClientConfig) { c.ServerCA = nil },
		"leaf as server CA":  func(c *ClientConfig) { c.ServerCA = &x509.Certificate{} },
		"server certificate": func(c *ClientConfig) { c.Certificate = h.serverCA.issue("", forServer) },
	} {
		c := h.clientConfig("127.0.0.1:1")
		change(&c)
		if _, err := NewClient(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	other := newCA(t)
	h.run()
	k := h.clientConfig(h.addr)
	k.ServerCA = other.cert
	c, err := NewClient(k)
	if err != nil {
		t.Fatal(err)
	}
	c.anyPort = true
	_, err = c.Status(t.Context(), volA, "music-writer")
	wantError(t, err, CodeUnavailable, "host-unreachable")
	h.wantNoCall()
}

// scripted is a host that answers every request with one fixed frame, or, for
// an empty one, never. ended gets the read error that ends each connection.
func (h *host) scripted(reply []byte) (addr string, requests *atomic.Int64, ended chan error) {
	h.t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = l.Close() })
	requests, ended = &atomic.Int64{}, make(chan error, 8)
	config := &tls.Config{Certificates: []tls.Certificate{h.serverCA.issue("", forServer)}, ClientAuth: tls.RequireAnyClientCert}
	go func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = raw.Close() }()
				conn := tls.Server(raw, config)
				var head [4]byte
				if _, err := io.ReadFull(conn, head[:]); err != nil {
					ended <- err
					return
				}
				if _, err := io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint32(head[:]))); err != nil {
					ended <- err
					return
				}
				requests.Add(1)
				if len(reply) > 0 {
					_, _ = conn.Write(reply)
				}
				_, err := conn.Read(head[:])
				ended <- err
			}()
		}
	}()
	return l.Addr().String(), requests, ended
}

// A call that gives up resets its connection before it returns, so the caller
// can repeat the request.
func TestClientResetsAbandonedCall(t *testing.T) {
	h := start(t, nil)
	addr, requests, ended := h.scripted(nil)
	c := h.newClient(addr)
	// It must have sent its request before it gives up.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err := c.Stage(ctx, h.stageA())
	wantError(t, err, CodeDeadline, "host-deadline")
	select {
	case err := <-ended:
		if requests.Load() != 1 || err == nil || errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "reset") {
			t.Fatalf("%d requests, ended with %v", requests.Load(), err)
		}
	case <-time.After(testDeadline):
		t.Fatal("the connection is still open")
	}
}

func TestClientRefusesMalformedResponses(t *testing.T) {
	h := start(t, nil)
	frame := func(body string) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
	}
	good := `{"Version":1,"Result":{"Stage":1,"Export":"127.0.0.1:20490","RootFileID":77},"Error":null}`
	for body, reason := range map[string]string{
		good:                                     "",
		good + " ":                               "malformed-response",
		strings.Replace(good, `n":1`, `n":2`, 1): "malformed-response",
		strings.Replace(good, `Stage":1`, `Stage":0`, 1):              "malformed-response",
		strings.Replace(good, "127.0.0.1", "127.0.0.2", 1):            "malformed-response",
		strings.Replace(good, `ID":77`, `ID":0`, 1):                   "malformed-response",
		`{"Version":1,"Result":null,"Error":null}`:                    "malformed-response",
		`{"Version":1,"Result":null,"Error":{"Code":"","Reason":""}}`: "malformed-response",
	} {
		addr, _, _ := h.scripted(frame(body))
		_, err := h.newClient(addr).Stage(t.Context(), h.stageA())
		if reason != "" {
			wantError(t, err, CodeInternal, reason)
		} else if err != nil {
			t.Fatal(err)
		}
	}
	addr, _, _ := h.scripted([]byte{0xff, 0xff, 0xff, 0xff})
	_, err := h.newClient(addr).Stage(t.Context(), h.stageA())
	wantError(t, err, CodeUnavailable, "host-unreachable")
}

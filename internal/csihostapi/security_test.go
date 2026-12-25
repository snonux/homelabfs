package csihostapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/testport"
)

// TestSECHostAPICertificates is SEC06: only the colocated worker's node service
// gets a connection, and nothing it sends is read before.
func TestSECHostAPICertificates(t *testing.T) {
	h := running(t, nil)
	own := Identity(testCluster, "r0")
	other := newCA(t)
	uri := func(s string) *url.URL { u, _ := url.Parse(s); return u }
	for name, test := range map[string]struct {
		certs []tls.Certificate
		want  secevent.Reason
	}{
		"none":              {nil, secevent.HostAPIHandshakeFailed},
		"another CA":        {[]tls.Certificate{other.issue(own, nil)}, secevent.HostAPIHandshakeFailed},
		"the server's CA":   {[]tls.Certificate{h.serverCA.issue(own, nil)}, secevent.HostAPIHandshakeFailed},
		"expired":           {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) })}, secevent.HostAPIHandshakeFailed},
		"not yet valid":     {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.NotBefore = time.Now().Add(time.Minute) })}, secevent.HostAPIHandshakeFailed},
		"server usage":      {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} })}, secevent.HostAPIHandshakeFailed},
		"another worker":    {[]tls.Certificate{h.ca.issue(Identity(testCluster, "r1"), nil)}, secevent.HostAPIWorkerRefused},
		"worker prefix":     {[]tls.Certificate{h.ca.issue(own+"0", nil)}, secevent.HostAPIWorkerRefused},
		"another cluster":   {[]tls.Certificate{h.ca.issue(Identity(tid(9), "r0"), nil)}, secevent.HostAPIWorkerRefused},
		"another role":      {[]tls.Certificate{h.ca.issue(strings.Replace(own, "/node/", "/controller/", 1), nil)}, secevent.HostAPIWorkerRefused},
		"only a CN":         {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.URIs, c.Subject.CommonName = nil, "r0" })}, secevent.HostAPIWorkerRefused},
		"two identities":    {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.URIs = append(c.URIs, uri(Identity(testCluster, "r1"))) })}, secevent.HostAPIWorkerRefused},
		"a DNS name":        {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.DNSNames = []string{"r0"} })}, secevent.HostAPIWorkerRefused},
		"an IP name":        {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)} })}, secevent.HostAPIWorkerRefused},
		"an email name":     {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.EmailAddresses = []string{"r0@example.com"} })}, secevent.HostAPIWorkerRefused},
		"unknown usage":     {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.UnknownExtKeyUsage = []asn1.ObjectIdentifier{{1, 2, 3}} })}, secevent.HostAPIWorkerRefused},
		"no usage":          {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.ExtKeyUsage = nil })}, secevent.HostAPIWorkerRefused},
		"any usage":         {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageAny} })}, secevent.HostAPIWorkerRefused},
		"client and server": {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.ExtKeyUsage = append(c.ExtKeyUsage, x509.ExtKeyUsageServerAuth) })}, secevent.HostAPIWorkerRefused},
		"a CA":              {[]tls.Certificate{h.ca.issue(own, func(c *x509.Certificate) { c.IsCA, c.BasicConstraintsValid = true, true })}, secevent.HostAPIWorkerRefused},
	} {
		// In TLS 1.3 the client learns of the refusal at its first read.
		c, err := h.dial(test.certs...)
		if err == nil {
			_, err = c.try(OpStatus, viewA())
		}
		if err == nil {
			t.Fatalf("%s: served", name)
		}
		if e := h.wantEvent(test.want); e.Volume.Valid() || e.Kind != 0 {
			t.Fatalf("%s: event %v", name, e)
		}
	}
	h.wantNoCall()
	c := h.connect()
	c.want(c.call(OpStatus, viewA(), nil), "", "")
}

func TestSECHostAPINeedsTLS13(t *testing.T) {
	h := running(t, nil)
	roots := x509.NewCertPool()
	roots.AddCert(h.serverCA.cert)
	if conn, err := tls.Dial("tcp4", h.addr, &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{h.node()}, MaxVersion: tls.VersionTLS12}); err == nil {
		_ = conn.Close()
		t.Fatal("TLS 1.2 accepted")
	}
	h.wantEvent(secevent.HostAPIHandshakeFailed)
	conn, err := net.Dial("tcp4", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	body := frame(t, OpStatus, viewA())
	_, _ = conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...))
	h.wantEvent(secevent.HostAPIHandshakeFailed)
	h.wantNoCall()
}

// TestSECHostAPICertificateExpiresOnOpenConnection: expiry stops new requests
// and ends nothing that is published.
func TestSECHostAPICertificateExpiresOnOpenConnection(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	c.want(c.call(OpStage, h.stageA(), nil), "", "")
	calls := h.backend.calls.Load()
	h.skew.Store(int64(2 * time.Hour))
	c.want(c.call(OpUnstage, UnstageRequest{refA(1), h.backend.auth}, nil), CodeDenied, "certificate-expired")
	h.wantEvent(secevent.HostAPICredentialExpired)
	if _, err := c.receive(); err != io.EOF {
		t.Fatalf("connection still open: %v", err)
	}
	if h.backend.calls.Load() != calls || len(h.backend.store.Stages()) != 1 {
		t.Fatal("an expired certificate changed something")
	}
	renewed, err := h.dial(h.ca.issue(Identity(testCluster, "r0"), func(c *x509.Certificate) { c.NotAfter = time.Now().Add(9 * time.Hour) }))
	if err != nil {
		t.Fatal(err)
	}
	renewed.want(renewed.call(OpUnstage, UnstageRequest{refA(1), h.backend.auth}, nil), "", "")
}

// TestSECHostAPIChainOnOpenConnection: the CA's own expiry counts as well, and
// so does a clock that shows a time before the certificate.
func TestSECHostAPIChainOnOpenConnection(t *testing.T) {
	for name, skew := range map[string]time.Duration{"CA expired": 2000 * time.Hour, "not yet valid": -2 * time.Hour} {
		h := running(t, nil)
		c, err := h.dial(h.ca.issue(Identity(testCluster, "r0"), func(c *x509.Certificate) {
			c.NotAfter = time.Now().Add(3000 * time.Hour) // after the CA's
		}))
		if err != nil {
			t.Fatal(err)
		}
		c.want(c.call(OpStatus, viewA(), nil), "", "")
		h.skew.Store(int64(skew))
		if e := c.call(OpStatus, viewA(), nil); e == nil || *e != (Error{CodeDenied, "certificate-expired"}) {
			t.Fatalf("%s: got %v", name, e)
		}
		h.wantEvent(secevent.HostAPICredentialExpired)
	}
}

// TestSECHostAPIReplyDeadline is SEC07: a caller that never reads loses its
// connection, so eight of them cannot hold every place.
func TestSECHostAPIReplyDeadline(t *testing.T) {
	h := start(t, nil)
	h.server.limits.reply = 50 * time.Millisecond
	near, far := net.Pipe() // no buffer: an unread reply blocks at once
	defer func() { _ = near.Close() }()
	handshakes, connections := make(chan struct{}, 1), make(chan struct{}, 1)
	handshakes <- struct{}{}
	done := make(chan struct{})
	go func() { defer close(done); h.server.connection(t.Context(), far, handshakes, connections) }()
	roots := x509.NewCertPool()
	roots.AddCert(h.serverCA.cert)
	c := &client{t, tls.Client(near, &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{h.node()}, ServerName: "127.0.0.1"})}
	if err := c.send(frame(t, OpStatus, viewA())); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second): // less than the 5 s that a TLS close may take
		t.Fatal("a caller that does not read keeps its connection")
	}
	if len(connections) != 0 {
		t.Fatal("the place is still taken")
	}
}

// TestSECHostAPIReservedSourcePort: an unprivileged process on the guest gets
// no handshake.
func TestSECHostAPIReservedSourcePort(t *testing.T) {
	h := start(t, nil)
	h.server.anyPort = false
	for port, want := range map[int]bool{1: true, 1023: true, 1024: false, 40000: false} {
		if got := h.server.admits(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); got != want {
			t.Errorf("port %d: admitted %v", port, got)
		}
	}
	h.run()
	if c, err := h.dial(h.node()); err == nil {
		if _, err = c.try(OpStatus, viewA()); err == nil {
			t.Fatal("an unreserved source port was served")
		}
	}
	h.wantEvent(secevent.HostAPIConnectionRefused)
	h.wantNoCall()
}

func TestSECHostAPIClientAddress(t *testing.T) {
	h := running(t, func(_ *host, c *Config) { c.Client = netip.MustParseAddr("127.0.0.2") })
	if c, err := h.dial(h.node()); err == nil {
		if _, err = c.try(OpStatus, viewA()); err == nil {
			t.Fatal("a foreign address was served")
		}
	}
	h.wantEvent(secevent.HostAPIConnectionRefused)
	h.wantNoCall()
}

// TestSECHostAPIMalformed is SEC07: only canonical requests are decoded, and
// the connection stays usable because the frame was complete.
func TestSECHostAPIMalformed(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	good := string(frame(t, OpStage, h.stageA()))
	swap := func(old, new string) string {
		if strings.Count(good, old) != 1 {
			t.Fatalf("%q is not once in %s", old, good)
		}
		return strings.Replace(good, old, new, 1)
	}
	for _, body := range []string{
		"x", "null", "[]", "{}", good + " ", " " + good, good + good, good[:len(good)-1],
		swap(`"Version":1`, `"Version":2`), swap(`"Version":1,`, ``), swap(`"Version"`, `"version"`), swap(`"Version":1`, `"Version":1,"Version":1`),
		swap(`"Version":1`, `"Worker":"r1","Version":1`), swap(`"Boot":`, `"Worker":"r1","Boot":`), swap(`"View":"music-writer",`, ``),
		swap(`"View":"music-writer"`, `"View":"sync-data","View":"music-writer"`), swap(`"Epoch":1`, `"Epoch":-1`), swap(`"Epoch":1`, `"Epoch":1.0`),
		swap(volA.String(), strings.ToUpper(volA.String())), swap(volA.String(), "00"), swap(`"music-writer"`, `"music\u002dwriter"`),
		`{"Version":1,"Operation":"Stage","Request":null}`, `{"Version":1,"Operation":"Stage","Request":{}}`,
		strings.Repeat("[", MaxRequest),
	} {
		if err := c.send([]byte(body)); err != nil {
			t.Fatal(err)
		}
		r, err := c.receive()
		if err != nil {
			t.Fatalf("%.80q: %v", body, err)
		}
		c.want(r.Error, CodeInvalid, "malformed-request")
		h.wantEvent(secevent.HostAPIRequestMalformed)
	}
	for _, change := range []func(*csirecord.StageRequest){
		func(r *csirecord.StageRequest) { r.Boot = csirecord.ID{} },
		func(r *csirecord.StageRequest) { r.Authority.Epoch = 0 },
		func(r *csirecord.StageRequest) { r.Authority.Closure = "ab" },
	} {
		r := h.stageA()
		change(&r)
		c.want(c.call(OpStage, r, nil), CodeInvalid, "invalid-request")
		h.wantEvent(secevent.HostAPIRequestMalformed)
	}
	for _, change := range []func(*csirecord.PublishRequest){
		func(r *csirecord.PublishRequest) { r.Stage = 0 },
		func(r *csirecord.PublishRequest) { r.Pod = "a/b" },
		func(r *csirecord.PublishRequest) { r.Target = "/pods/../etc" },
		func(r *csirecord.PublishRequest) { r.Target = "/" + strings.Repeat("x", 4096) },
	} {
		p := h.publishA(1)
		change(&p)
		c.want(c.call(OpPublish, p, nil), CodeInvalid, "invalid-request")
		h.wantEvent(secevent.HostAPIRequestMalformed)
		c.want(c.call(OpUnpublish, UnpublishRequest{p, 1}, nil), CodeInvalid, "invalid-request")
		h.wantEvent(secevent.HostAPIRequestMalformed)
	}
	c.want(c.call(OpUnstage, UnstageRequest{refA(1), csirecord.Authority{}}, nil), CodeInvalid, "invalid-request")
	h.wantEvent(secevent.HostAPIRequestMalformed)
	h.wantNoCall()
	c.want(c.call(OpStage, h.stageA(), nil), "", "")
}

// TestSECHostAPIOversize is SEC07: the length alone refuses, no body is read.
func TestSECHostAPIOversize(t *testing.T) {
	h := running(t, nil)
	for _, size := range []uint32{0, MaxRequest + 1, 1 << 31, 1<<32 - 1} {
		c := h.connect()
		if _, err := c.conn.Write(binary.BigEndian.AppendUint32(nil, size)); err != nil {
			t.Fatal(err)
		}
		r, err := c.receive()
		if err != nil {
			t.Fatal(err)
		}
		c.want(r.Error, CodeInvalid, "request-size")
		h.wantEvent(secevent.HostAPIRequestMalformed)
		if _, err := c.receive(); err != io.EOF {
			t.Fatalf("connection still open: %v", err)
		}
	}
	h.wantNoCall()
	// The longest valid target still fits.
	p := h.publishA(1)
	p.Target = "/" + strings.Repeat("<", 4095)
	if n := len(frame(t, OpUnpublish, UnpublishRequest{p, 1<<64 - 1})); n > MaxRequest {
		t.Fatalf("a valid request has %d bytes", n)
	}
	c := h.connect()
	c.want(c.call(OpPublish, p, nil), CodeRefused, "unknown-generation")
}

// TestSECHostAPIExpiredRequest is SEC07: a stalled request is refused at its
// deadline and never runs.
func TestSECHostAPIExpiredRequest(t *testing.T) {
	h := start(t, nil)
	h.server.limits.request = 50 * time.Millisecond
	h.run()
	body := frame(t, OpStage, h.stageA())
	whole := append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
	for _, n := range []int{1, 4, len(whole) - 1} {
		c := h.connect()
		if _, err := c.conn.Write(whole[:n]); err != nil {
			t.Fatal(err)
		}
		r, err := c.receive()
		if err != nil {
			t.Fatal(err)
		}
		c.want(r.Error, CodeDeadline, "request-expired")
		h.wantEvent(secevent.HostAPIRequestExpired)
	}
	// It arrived, but its time is over before it runs.
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, e := h.server.answer(expired, body); e == nil || *e != (Error{CodeDeadline, "request-expired"}) {
		t.Fatalf("got %v", e)
	}
	h.wantEvent(secevent.HostAPIRequestExpired)
	h.wantNoCall()
}

// TestDeadlineReachesTheBackend: a call that runs too long ends with an
// unknown outcome, and the connection goes on.
func TestDeadlineReachesTheBackend(t *testing.T) {
	h := start(t, func(h *host, _ *Config) {
		h.backend.before = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	})
	// A request that is slow to come to the backend is refused before it.
	h.server.limits.request = 2 * time.Second
	h.run()
	c := h.connect()
	for range 2 {
		c.want(c.call(OpStage, h.stageA(), nil), CodeDeadline, "deadline")
	}
}

// TestSECHostAPIConnectionBounds is SEC07: silent callers without a certificate
// cannot take a connection from the node service, and each bound recovers.
func TestSECHostAPIConnectionBounds(t *testing.T) {
	h := start(t, nil)
	// All silent callers must be there before the first one's time is over.
	h.server.limits.handshake = 5 * time.Second
	h.run()
	c := h.connect()
	c.want(c.call(OpStatus, viewA(), nil), "", "") // its handshake is over
	silent := make([]net.Conn, maxHandshakes+1)
	for i := range silent {
		var err error
		if silent[i], err = net.Dial("tcp4", h.addr); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = silent[i].Close() }()
	}
	h.wantEvent(secevent.HostAPIConnectionRefused)
	c.want(c.call(OpStatus, viewA(), nil), "", "")
	for i := range maxHandshakes { // They time out and free their places.
		_ = silent[i].SetReadDeadline(time.Now().Add(3 * testDeadline))
		if _, err := io.Copy(io.Discard, silent[i]); err != nil {
			t.Fatal(err)
		}
	}
	for n := 0; n < maxHandshakes; time.Sleep(time.Millisecond) {
		for _, e := range h.events.take() {
			if e.Reason != secevent.HostAPIHandshakeFailed {
				t.Fatalf("event %v", e)
			}
			n++
		}
	}
	open := []*client{c}
	for len(open) < maxConnections {
		next := h.connect()
		next.want(next.call(OpStatus, viewA(), nil), "", "")
		open = append(open, next)
	}
	over, err := h.dial(h.node())
	if err == nil {
		_, err = over.try(OpStatus, viewA())
	}
	if err == nil {
		t.Fatal("one connection too many was served")
	}
	h.wantEvent(secevent.HostAPIConnectionRefused)
	_ = open[1].conn.Close()
	for end := time.Now().Add(testDeadline); ; time.Sleep(time.Millisecond) {
		if again, err := h.dial(h.node()); err == nil {
			if _, err = again.try(OpStatus, viewA()); err == nil {
				return
			}
		}
		if time.Now().After(end) {
			t.Fatal("a closed connection kept its place")
		}
	}
}

func TestIdleConnectionIsClosed(t *testing.T) {
	h := start(t, nil)
	h.server.limits.idle = 50 * time.Millisecond
	h.run()
	if _, err := h.connect().receive(); err != io.EOF {
		t.Fatalf("got %v", err)
	}
}

// TestStopWaitsForTheRunningCall: a stop never interrupts a step.
func TestStopWaitsForTheRunningCall(t *testing.T) {
	entered, leave := make(chan struct{}), make(chan struct{})
	h := running(t, func(h *host, _ *Config) {
		h.backend.before = func(ctx context.Context) error { close(entered); <-leave; return ctx.Err() }
	})
	c := h.connect()
	if err := c.send(frame(t, OpStage, h.stageA())); err != nil {
		t.Fatal(err)
	}
	<-entered
	h.stop()
	if _, err := c.receive(); err == nil {
		t.Fatal("a stopped server answered")
	}
	select {
	case err := <-h.done:
		t.Fatalf("stopped during a call: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(leave)
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	close(h.done)
	if len(h.backend.store.Stages()) != 1 {
		t.Fatal("the running call was interrupted")
	}
}

func TestListenAndServe(t *testing.T) {
	h := start(t, nil)
	h.server.c.Listen = netip.AddrPortFrom(loopback, uint16(testport.Reserve(t)))
	used, err := net.Listen("tcp4", h.server.c.Listen.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.server.ListenAndServe(t.Context()); err == nil {
		t.Fatal("served on a used port")
	}
	_ = used.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { h.done <- h.server.ListenAndServe(ctx) }()
	h.addr = h.server.c.Listen.String()
	for end := time.Now().Add(testDeadline); ; time.Sleep(time.Millisecond) {
		if c, err := h.dial(h.node()); err == nil {
			c.want(c.call(OpStatus, viewA(), nil), "", "")
			break
		}
		if time.Now().After(end) {
			t.Fatal("not serving")
		}
	}
	cancel()
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
}

func TestConfigRefused(t *testing.T) {
	h := start(t, nil)
	if _, err := New(h.config()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"cluster":             func(c *Config) { c.Cluster = csirecord.ID{} },
		"worker":              func(c *Config) { c.Worker = "" },
		"worker with a slash": func(c *Config) { c.Worker = "r0/x" },
		"backend":             func(c *Config) { c.Backend = nil },
		"wildcard":            func(c *Config) { c.Listen = netip.MustParseAddrPort("0.0.0.0:20480") },
		"public":              func(c *Config) { c.Listen = netip.MustParseAddrPort("192.0.2.1:20480") },
		"mapped":              func(c *Config) { c.Listen = netip.MustParseAddrPort("[::ffff:10.0.0.1]:20480") },
		"reserved port":       func(c *Config) { c.Listen = netip.AddrPortFrom(loopback, 443) },
		"NFS port":            func(c *Config) { c.Listen = netip.AddrPortFrom(loopback, 2049) },
		"no client":           func(c *Config) { c.Client = netip.Addr{} },
		"wildcard client":     func(c *Config) { c.Client = netip.MustParseAddr("0.0.0.0") },
		"client family":       func(c *Config) { c.Client = netip.MustParseAddr("fd00::1") },
		"no certificate":      func(c *Config) { c.Certificate = tls.Certificate{} },
		"no private key":      func(c *Config) { c.Certificate.PrivateKey = nil },
		"wrong certificate":   func(c *Config) { c.Certificate = h.node() },
		"client usage": func(c *Config) {
			c.Certificate = h.serverCA.issue("", func(c *x509.Certificate) { forServer(c); c.ExtKeyUsage[0] = x509.ExtKeyUsageClientAuth })
		},
		"no CA":      func(c *Config) { c.ClientCA = nil },
		"leaf as CA": func(c *Config) { c.ClientCA, _ = x509.ParseCertificate(h.node().Certificate[0]) },
		"no views":   func(c *Config) { c.Views = nil },
		"view twice": func(c *Config) {
			c.Views = []View{canaryViews[0], {Volume: volA, Name: "music-writer", ReadOnly: true}}
		},
		"view without volume": func(c *Config) { c.Views = []View{{Name: "music-writer"}} },
		"view name":           func(c *Config) { c.Views = []View{{Volume: volA, Name: "Music"}} },
	} {
		c := h.config()
		change(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	testLoopback = false
	defer func() { testLoopback = true }()
	if _, err := New(h.config()); err == nil {
		t.Error("loopback accepted outside tests")
	}
	c := h.config()
	c.Listen, c.Client = netip.MustParseAddrPort("10.0.0.1:20480"), netip.MustParseAddr("10.0.0.1")
	if _, err := New(c); err == nil || !strings.Contains(err.Error(), "client address") {
		t.Errorf("the host as its own client: %v", err)
	}
}

// TestWireBytes pins one frame of each kind: the types come from csirecord,
// whose own changes must not alter the protocol unseen.
func TestWireBytes(t *testing.T) {
	a := csirecord.Authority{Incarnation: tid(3), Epoch: 1, Closure: strings.Repeat("ab", 32)}
	r := UnpublishRequest{csirecord.PublishRequest{StageRef: refA(5), Pod: "p", Target: "/t", Mode: csirecord.SingleNodeWriter, Authority: a}, 6}
	want := `{"Version":1,"Operation":"Unpublish","Request":{"Volume":"` + volA.String() +
		`","View":"music-writer","Boot":"01000000-0000-0000-0000-000000000014","Stage":5,"Pod":"p","Target":"/t","Mode":"SINGLE_NODE_WRITER","Authority":{"Incarnation":"` + tid(3).String() + `","Epoch":1,"Closure":"` + strings.Repeat("ab", 32) + `"},"Publication":6}}`
	if got := frame(t, OpUnpublish, r); string(got) != want {
		t.Fatalf("request %s\nwant    %s", got, want)
	}
	for result, want := range map[any]string{
		StageResult{5, netip.MustParseAddrPort("10.0.0.1:20490"), 7}: `{"Version":1,"Result":{"Stage":5,"Export":"10.0.0.1:20490","RootFileID":7},"Error":null}`,
		Empty{}: `{"Version":1,"Result":{},"Error":null}`,
	} {
		if got, err := encodeResponse(result, nil); err != nil || string(got[4:]) != want {
			t.Fatalf("response %s, %v\nwant %s", got[4:], err, want)
		}
	}
	got, err := encodeResponse(nil, &Error{CodeDenied, "view-not-allowed"})
	if err != nil || string(got[4:]) != `{"Version":1,"Result":null,"Error":{"Code":"denied","Reason":"view-not-allowed"}}` {
		t.Fatalf("refusal %s, %v", got[4:], err)
	}
}

// FuzzHostAPIRequest: whatever arrives, only a canonical request for a listed
// view reaches the backend.
func FuzzHostAPIRequest(f *testing.F) {
	h := &host{backend: &recordBackend{auth: csirecord.Authority{Incarnation: tid(3), Epoch: 1, Closure: strings.Repeat("ab", 32)}}}
	for o, r := range h.requests(volA, "music-writer") {
		f.Add(frame(f, o, r))
	}
	f.Add([]byte(`{"Version":1,"Operation":"Stage","Request":null}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		b := &recordBackend{before: func(context.Context) error { return csirecord.ErrBusy }}
		s := &Server{c: Config{Backend: b}, views: map[viewKey]View{{volA, "music-writer"}: {}}}
		_, e := s.answer(t.Context(), body)
		if b.calls.Load() == 0 {
			return
		}
		var q Request
		if err := json.Unmarshal(body, &q); err != nil || e == nil {
			t.Fatalf("%q reached the backend: %v, %v", body, err, e)
		}
		if again, err := json.Marshal(q); err != nil || !bytes.Equal(again, body) || !bytes.Contains(body, []byte(`"Volume":"`+volA.String()+`","View":"music-writer"`)) {
			t.Fatalf("%q reached the backend", body)
		}
	})
}

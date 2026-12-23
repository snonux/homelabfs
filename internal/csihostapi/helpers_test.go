package csihostapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestMain(m *testing.M) {
	testLoopback = true
	os.Exit(m.Run())
}

func tid(b byte) csirecord.ID { var id csirecord.ID; id[0], id[15] = 1, b; return id }

var (
	testCluster  = tid(1)
	volA, volB   = tid(10), tid(11)
	volRO        = tid(12)
	volForeign   = tid(13)
	boot1, boot2 = tid(20), tid(21)
	loopback     = netip.MustParseAddr("127.0.0.1")
	testExport   = netip.AddrPortFrom(loopback, 20490)
	testFileID   = uint64(77)
	canaryViews  = []View{{Volume: volA, Name: "music-writer"}, {Volume: volB, Name: "sync-data"}, {Volume: volRO, Name: "reader", ReadOnly: true}, {Volume: volRO, Name: "part", Subtree: true}, {Volume: volRO, Name: "ro-part", ReadOnly: true, Subtree: true}}
	testDeadline = 10 * time.Second // of a client; a hang is a failure
)

// authority is a CA made for one test.
type authority struct {
	t    *testing.T
	cert *x509.Certificate
	key  ed25519.PrivateKey
}

func newCA(t *testing.T) *authority {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(1000 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, c, c, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	if c, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	return &authority{t, c, key}
}

// issue signs a node service certificate for uri after change has altered it.
func (a *authority) issue(uri string, change func(*x509.Certificate)) tls.Certificate {
	a.t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		a.t.Fatal(err)
	}
	u, err := url.Parse(uri)
	if err != nil {
		a.t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, URIs: []*url.URL{u}}
	if change != nil {
		change(c)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, a.cert, pub, a.key)
	if err != nil {
		a.t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func forServer(c *x509.Certificate) {
	c.URIs, c.IPAddresses, c.ExtKeyUsage = nil, []net.IP{net.IPv4(127, 0, 0, 1)}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
}

// recordBackend is the smallest Backend over the real records: it shows that
// the interface fits them. calls counts what reached it.
type recordBackend struct {
	claims *csirecord.MemoryClaims
	store  *csirecord.Store
	mu     sync.Mutex
	auth   csirecord.Authority // the installed one; only the test changes it
	calls  atomic.Int64
	// during, if set, runs inside Stage, after the installed authority was
	// read and before the records are asked.
	during func()
	// recorded, if set, runs inside Stage after the records answered.
	recorded func()
	// before, if set, runs first in every call and can fail it.
	before func(context.Context) error
	// status and staged, if set, alter a result.
	status func(*StatusResult)
	staged func(*StageResult)
	claim  func(*csirecord.Claim)
	// pause, if set, can hold a call; what it returns runs after the call.
	pause func(Operation) func()
}

func newRecordBackend(t *testing.T) *recordBackend {
	t.Helper()
	claims := csirecord.NewMemoryClaims(testCluster)
	for _, v := range []csirecord.ID{volA, volB, volRO} {
		if err := csirecord.ProvisionClaim(t.Context(), claims, v); err != nil {
			t.Fatal(err)
		}
	}
	return &recordBackend{claims: claims, store: newStore(t, claims, "r0", 2), auth: authorityOf(3)}
}

func authorityOf(incarnation byte) csirecord.Authority {
	return csirecord.Authority{Incarnation: tid(incarnation), Epoch: 1, Closure: strings.Repeat("ab", 32)}
}

// newStore opens the records of a worker's host. Its store ID is n and its
// incarnation n+1.
func newStore(t *testing.T, claims csirecord.ClaimStore, worker string, n byte) *csirecord.Store {
	t.Helper()
	fs, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(t.Context(), fs, testCluster, tid(n), worker); err != nil {
		t.Fatal(err)
	}
	store, err := csirecord.Open(t.Context(), fs, claims, tid(n+1))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func (b *recordBackend) installed() csirecord.Authority {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.auth
}

// transition installs the next export authority and readopts the stage, if
// there is one, as a daemon does.
func (b *recordBackend) transition(ctx context.Context, volume csirecord.ID) error {
	b.mu.Lock()
	b.auth.Epoch++
	a := b.auth
	b.mu.Unlock()
	return b.store.Readopt(ctx, volume, a)
}

// settle readopts a stage that was recorded under a replaced authority. A
// transition that ran during Stage found no stage, or a busy one.
func (b *recordBackend) settle(ctx context.Context, volume csirecord.ID) error {
	a := b.installed()
	if cur, ok := b.store.Current(volume); !ok || cur.Authority == a {
		return nil
	}
	return b.store.Readopt(ctx, volume, a)
}

func (b *recordBackend) held(o Operation) (after func()) {
	b.mu.Lock()
	pause := b.pause
	b.mu.Unlock()
	if pause == nil {
		return func() {}
	}
	return pause(o)
}

func (b *recordBackend) enter(ctx context.Context) error {
	b.calls.Add(1)
	if b.before != nil {
		return b.before(ctx)
	}
	return nil
}

func (b *recordBackend) Status(ctx context.Context, volume csirecord.ID, _ string) (StatusResult, error) {
	if err := b.enter(ctx); err != nil {
		return StatusResult{}, err
	}
	st := StatusResult{Ready: true, ReadOnly: volume == volRO, Answer: "refusing", Stop: "clean", Authority: b.installed()}
	if b.settle(ctx, volume) != nil {
		st.Ready, st.Reason = false, ReasonUnverified
	}
	if cur, ok := b.store.Current(volume); ok {
		st.Stage, st.Answer = &cur, "serving"
	}
	if b.status != nil {
		b.status(&st)
	}
	return st, nil
}

func (b *recordBackend) Stage(ctx context.Context, r csirecord.StageRequest) (StageResult, error) {
	defer b.held(OpStage)()
	if err := b.enter(ctx); err != nil {
		return StageResult{}, err
	}
	a := b.installed()
	defer b.held(StageChecked)()
	if b.during != nil {
		b.during()
	}
	s, err := b.store.Stage(ctx, r, a)
	if b.recorded != nil {
		b.recorded()
	}
	if b.installed() != a {
		return StageResult{}, errors.Join(csirecord.ErrStaleAuthority, b.settle(ctx, r.Volume))
	}
	st := StageResult{Stage: s, Export: testExport, RootFileID: testFileID}
	if b.staged != nil {
		b.staged(&st)
	}
	return st, err
}

func (b *recordBackend) Unstage(ctx context.Context, r csirecord.StageRef, a csirecord.Authority) error {
	defer b.held(OpUnstage)()
	if err := b.enter(ctx); err != nil {
		return err
	}
	return b.store.Unstage(ctx, r, a, func(context.Context) error { return nil })
}

func (b *recordBackend) Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error) {
	defer b.held(OpPublish)()
	if err := b.enter(ctx); err != nil {
		return 0, err
	}
	return b.store.Publish(ctx, r)
}

func (b *recordBackend) Unpublish(ctx context.Context, r csirecord.PublishRequest, g uint64) error {
	defer b.held(OpUnpublish)()
	if err := b.enter(ctx); err != nil {
		return err
	}
	return b.store.Unpublish(ctx, r, g)
}

func (b *recordBackend) Claim(ctx context.Context, volume csirecord.ID) (csirecord.Claim, error) {
	if err := b.enter(ctx); err != nil {
		return csirecord.Claim{}, err
	}
	r, err := csirecord.ReadClaim(ctx, b.claims, volume)
	if b.claim != nil {
		b.claim(&r.Claim)
	}
	return r.Claim, err
}

// events collects every security event.
type events struct {
	mu  sync.Mutex
	all []secevent.Event
}

func (e *events) record(v secevent.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.all = append(e.all, v)
}

func (e *events) take() []secevent.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.all
	e.all = nil
	return out
}

// host is one running server with its CAs.
type host struct {
	t        *testing.T
	ca       *authority // of client certificates
	serverCA *authority
	backend  *recordBackend
	events   *events
	server   *Server
	addr     string
	skew     atomic.Int64 // added to the server's clock
	stop     context.CancelFunc
	done     chan error
}

// start runs a server for worker r0; change may alter it before it listens.
func start(t *testing.T, change func(*host, *Config)) *host {
	t.Helper()
	h := &host{t: t, ca: newCA(t), serverCA: newCA(t), backend: newRecordBackend(t), events: &events{}, done: make(chan error, 1)}
	c := h.config()
	if change != nil {
		change(h, &c)
	}
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Now().Add(time.Duration(h.skew.Load())) }
	s.anyPort = true
	h.server = s
	return h
}

func (h *host) config() Config {
	return Config{
		Cluster: testCluster, Worker: "r0",
		Listen: netip.AddrPortFrom(loopback, 20480), Client: loopback,
		Certificate: h.serverCA.issue("", forServer), ClientCA: h.ca.cert,
		Views: canaryViews, Backend: h.backend, SecurityEvents: h.events.record,
	}
}

func (h *host) run() *host {
	h.t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		h.t.Fatal(err)
	}
	return h.runOn(l)
}

func (h *host) runOn(l net.Listener) *host {
	h.t.Helper()
	h.addr = l.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	h.stop = cancel
	go func() { h.done <- h.server.serve(ctx, l) }()
	h.t.Cleanup(func() {
		cancel()
		select {
		case err, open := <-h.done:
			if open && err != nil {
				h.t.Errorf("serve: %v", err)
			}
		case <-time.After(testDeadline):
			h.t.Error("the server did not stop")
		}
	})
	return h
}

func running(t *testing.T, change func(*host, *Config)) *host {
	t.Helper()
	return start(t, change).run()
}

func (h *host) node() tls.Certificate { return h.ca.issue(Identity(testCluster, "r0"), nil) }

func (h *host) dial(certs ...tls.Certificate) (*client, error) {
	roots := x509.NewCertPool()
	roots.AddCert(h.serverCA.cert)
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: testDeadline}, "tcp4", h.addr, &tls.Config{RootCAs: roots, Certificates: certs, ServerName: "127.0.0.1"})
	if err != nil {
		return nil, err
	}
	h.t.Cleanup(func() { _ = conn.Close() })
	return &client{h.t, conn}, conn.SetDeadline(time.Now().Add(testDeadline))
}

// connect dials as worker r0's node service.
func (h *host) connect() *client {
	h.t.Helper()
	c, err := h.dial(h.node())
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

// wantEvent waits for exactly one event, because the server can still be
// recording it when the client already knows of the refusal.
func (h *host) wantEvent(r secevent.Reason) secevent.Event {
	h.t.Helper()
	var got []secevent.Event
	for end := time.Now().Add(testDeadline); len(got) == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		got = h.events.take()
	}
	if len(got) != 1 || got[0].Reason != r || got[0].Cluster != fsapi.UUID(testCluster) {
		h.t.Fatalf("events %v, want one %s", got, r)
	}
	return got[0]
}

func (h *host) wantNoCall() {
	h.t.Helper()
	if n := h.backend.calls.Load(); n != 0 {
		h.t.Fatalf("%d calls reached the backend", n)
	}
}

type client struct {
	t    *testing.T
	conn *tls.Conn
}

func (c *client) send(body []byte) error {
	_, err := c.conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...))
	return err
}

func (c *client) receive() (Response, error) {
	var head [4]byte
	if _, err := io.ReadFull(c.conn, head[:]); err != nil {
		return Response{}, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > MaxResponse {
		return Response{}, errors.New("oversize response")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.conn, body); err != nil {
		return Response{}, err
	}
	return decode[Response](body)
}

// call sends one request and decodes its result into out, if there is one.
func (c *client) call(o Operation, request, out any) *Error {
	c.t.Helper()
	r, err := c.try(o, request)
	if err != nil {
		c.t.Fatalf("%s: %v", o, err)
	}
	if r.Error == nil && out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			c.t.Fatal(err)
		}
	}
	return r.Error
}

func (c *client) try(o Operation, request any) (Response, error) {
	if err := c.send(frame(c.t, o, request)); err != nil {
		return Response{}, err
	}
	return c.receive()
}

func frame(t testing.TB, o Operation, request any) []byte {
	t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(Request{Version: Version, Operation: o, Request: raw})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func (c *client) want(e *Error, code Code, reason string) {
	c.t.Helper()
	if code == "" && e != nil || code != "" && (e == nil || *e != Error{code, reason}) {
		c.t.Fatalf("got %v, want %s %s", e, code, reason)
	}
}

func viewA() ViewRequest { return ViewRequest{volA, "music-writer"} }

func (h *host) stageA() csirecord.StageRequest {
	return csirecord.StageRequest{Volume: volA, View: "music-writer", Boot: boot1, Mode: csirecord.SingleNodeWriter, Authority: h.backend.auth}
}

func refA(stage uint64) csirecord.StageRef {
	return csirecord.StageRef{Volume: volA, View: "music-writer", Boot: boot1, Stage: stage}
}

// inBoot is the same reference from another guest boot.
func inBoot(boot csirecord.ID, r csirecord.StageRef) csirecord.StageRef {
	r.Boot = boot
	return r
}

func (h *host) publishA(stage uint64) csirecord.PublishRequest {
	return csirecord.PublishRequest{StageRef: refA(stage), Pod: "pod-1", Target: "/pods/1/mount", Mode: csirecord.SingleNodeWriter, Authority: h.backend.auth}
}

// requests is one valid request of every operation for a view.
func (h *host) requests(volume csirecord.ID, view string) map[Operation]any {
	s, p := h.stageA(), h.publishA(1)
	s.Volume, s.View, p.Volume, p.View = volume, view, volume, view
	x := ExclusionRequest{Volume: volume, View: view, Worker: "r1", Stage: 1}
	return map[Operation]any{
		OpStatus: ViewRequest{volume, view}, OpClaimStatus: ViewRequest{volume, view}, OpStage: s,
		OpUnstage: UnstageRequest{p.StageRef, h.backend.auth}, OpPublish: p, OpUnpublish: UnpublishRequest{p, 1},
		OpRequestExclusion: x, OpExclusionStatus: x,
	}
}

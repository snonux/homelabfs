package daemoncli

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
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/secevent"
)

var (
	csiTestCluster = csirecord.ID(uuidN(41))
	csiTestBoot    = csirecord.ID(uuidN(42))
)

// csiRig is a volume under CSI publication with a claim store in memory.
type csiRig struct {
	// Input paths in the original single-view digest order, before encoding.
	digestInputs []string
	pki          *etcdPKI
	t            *testing.T
	c            Config
	config       string
	file         csiFile
	claims       *csirecord.MemoryClaims
	client       tls.Certificate
	roots        *x509.CertPool
	volume       csirecord.ID
}

func newCSIRig(t *testing.T) *csiRig {
	t.Helper()
	withTestLoopback(t)
	csihostapi.AdmitLoopbackForTest(true)
	t.Cleanup(func() { csihostapi.AdmitLoopbackForTest(false) })
	p := newEtcdPKI(t)
	issue := func(name string, change func(*x509.Certificate)) (cert, key string) {
		pub, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		p.serial++
		leaf := &x509.Certificate{SerialNumber: big.NewInt(p.serial), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
		change(leaf)
		der, err := x509.CreateCertificate(rand.Reader, leaf, p.root, pub, p.key)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		return p.write(t, name+".crt", "CERTIFICATE", der), p.write(t, name+".key", "PRIVATE KEY", raw)
	}
	serverCert, serverKey := issue("api", func(c *x509.Certificate) {
		c.IPAddresses, c.ExtKeyUsage = []net.IP{net.ParseIP("127.0.0.2")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	})
	nodeCert, nodeKey := issue("node", func(c *x509.Certificate) {
		u, err := url.Parse(csihostapi.Identity(csiTestCluster, "r0"))
		if err != nil {
			t.Fatal(err)
		}
		c.URIs, c.ExtKeyUsage = []*url.URL{u}, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	})
	etcdCA, etcdCert, etcdKey := p.client(t)
	r := &csiRig{t: t, pki: p, roots: x509.NewCertPool(), claims: csirecord.NewMemoryClaims(csiTestCluster)}
	r.digestInputs = []string{serverCert, serverKey, p.ca, etcdCA, etcdCert, etcdKey}
	ca, err := os.ReadFile(p.ca)
	if err != nil || !r.roots.AppendCertsFromPEM(ca) {
		t.Fatal(err)
	}
	if r.client, err = tls.LoadX509KeyPair(nodeCert, nodeKey); err != nil {
		t.Fatal(err)
	}
	r.c, r.config = nfsFixture(t, func(c *Config) {
		loopbackNFS(t, "127.0.0.1")(c)
		base := filepath.Dir(c.VolumeDir)
		c.NFSCSI = filepath.Join(base, "csi.json")
		r.file = csiFile{FormatVersion: 1, ClusterID: csiTestCluster.String(), Worker: "r0", View: "music-writer", Dir: filepath.Join(base, "csi"), APIPort: freePort(t),
			APICert: serverCert, APIKey: serverKey, APIClientCA: p.ca, EtcdEndpoints: []string{closedEndpoint(t)}, EtcdCA: etcdCA, EtcdCert: etcdCert, EtcdKey: etcdKey}
	})
	r.save()
	id, err := fsapi.ParseUUID(r.c.VolumeID)
	if err != nil {
		t.Fatal(err)
	}
	r.volume = csirecord.ID(id)
	if err := csirecord.ProvisionClaim(t.Context(), r.claims, r.volume); err != nil {
		t.Fatal(err)
	}
	old := openCSIClaims
	openCSIClaims = func(context.Context, csiFile, csirecord.ID) (csirecord.ClaimStore, func() error, error) {
		return r.claims, func() error { return nil }, nil
	}
	t.Cleanup(func() { openCSIClaims = old })
	return r
}

func (r *csiRig) save() {
	r.t.Helper()
	raw, err := json.Marshal(r.file)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.c.NFSCSI, raw, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// twoCAs is a file with the client CA twice.
func (r *csiRig) twoCAs() string {
	r.t.Helper()
	raw, err := os.ReadFile(r.file.APIClientCA)
	if err != nil {
		r.t.Fatal(err)
	}
	name := filepath.Join(filepath.Dir(r.c.NFSCSI), "two.crt")
	if err := os.WriteFile(name, append(slices.Clone(raw), raw...), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return name
}

func (r *csiRig) init() {
	r.t.Helper()
	if err := Run(r.t.Context(), []string{"nfs-csi-init", "--config", r.config, "--disposable-validation"}, io.Discard, io.Discard); err != nil {
		r.t.Fatal(err)
	}
}

// call sends one request to the host API over mutual TLS. A refusal comes back
// as the error; anything else that fails is retried, as the API may just start.
func (r *csiRig) call(o csihostapi.Operation, request, result any) *csihostapi.Error {
	r.t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		r.t.Fatal(err)
	}
	body, err := json.Marshal(csihostapi.Request{Version: 1, Operation: o, Request: raw})
	if err != nil {
		r.t.Fatal(err)
	}
	addr := net.JoinHostPort("127.0.0.2", itoa(r.file.APIPort))
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		reply, err := func() (v csihostapi.Response, err error) {
			dialer := &net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}
			conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{Certificates: []tls.Certificate{r.client}, RootCAs: r.roots})
			if err != nil {
				return v, err
			}
			defer func() { _ = conn.Close() }()
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
			if _, err := conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)); err != nil {
				return v, err
			}
			var head [4]byte
			if _, err := io.ReadFull(conn, head[:]); err != nil {
				return v, err
			}
			answer := make([]byte, binary.BigEndian.Uint32(head[:]))
			if _, err := io.ReadFull(conn, answer); err != nil {
				return v, err
			}
			return v, json.Unmarshal(answer, &v)
		}()
		switch {
		case err != nil && time.Now().After(deadline):
			r.t.Fatal("host API:", err)
		case err != nil:
			continue
		case reply.Error != nil:
			return reply.Error
		}
		if err := json.Unmarshal(reply.Result, result); err != nil {
			r.t.Fatal(err)
		}
		return nil
	}
}

func (r *csiRig) status() (st csihostapi.StatusResult) {
	r.t.Helper()
	if e := r.call(csihostapi.OpStatus, csihostapi.ViewRequest{Volume: r.volume, View: r.file.View}, &st); e != nil {
		r.t.Fatal(e)
	}
	return st
}

// ready waits until the view is ServingReady.
func (r *csiRig) ready() csihostapi.StatusResult {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		st := r.status()
		if st.Ready {
			return st
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("never ready: %+v", st)
		}
	}
}

// stage stages, repeating a call that met the backend's own step.
func (r *csiRig) stage() (st csihostapi.StageResult) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		e := r.call(csihostapi.OpStage, csirecord.StageRequest{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Mode: csirecord.SingleNodeWriter, Authority: r.ready().Authority}, &st)
		if e == nil {
			return st
		}
		if e.Reason != "busy" || time.Now().After(deadline) {
			r.t.Fatal(e)
		}
	}
}

func (r *csiRig) unstage(stage uint64) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		e := r.call(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: csirecord.StageRef{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Stage: stage}, Authority: r.ready().Authority}, &csihostapi.Empty{})
		if e == nil {
			return
		}
		if e.Reason != "busy" || time.Now().After(deadline) {
			r.t.Fatal(e)
		}
	}
}

// nfsStatus is what one volume call on the root (FSSTAT) answers. Each call has
// its own connection, which ends as a kernel client's does.
func (r *csiRig) nfsStatus() uint32 {
	r.t.Helper()
	c := dialRPC(r.t, r.c.NFSListen)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, 18, opaque(nil, c.mountRoot(r.t)))
	if err != nil || len(body) < 4 {
		r.t.Fatal("FSSTAT:", err)
	}
	return binary.BigEndian.Uint32(body)
}

func (r *csiRig) wantNFS(what string, status uint32) {
	r.t.Helper()
	if got := r.nfsStatus(); got != status {
		r.t.Fatalf("%s: the export answers %d, want %d", what, got, status)
	}
}

// rootFileID is the fileid in GETATTR of the export's root.
func (r *csiRig) rootFileID() uint64 {
	r.t.Helper()
	c := dialRPC(r.t, r.c.NFSListen)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, 1, opaque(nil, c.mountRoot(r.t)))
	if err != nil || len(body) != 4+84 || binary.BigEndian.Uint32(body) != 0 {
		r.t.Fatalf("GETATTR: %v %x", err, body)
	}
	return binary.BigEndian.Uint64(body[4+52:]) // after type to rdev and fsid
}

// TestCSIServeEndToEnd: over the real host API and the real export, a volume
// serves only while it is staged; after a restart it answers JUKEBOX until the
// claim was checked, then serves the same stage.
func TestCSIServeEndToEnd(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	ready, stop := startNFSServe(t, r.config)
	if ready["csi_listen"] != net.JoinHostPort("127.0.0.2", itoa(r.file.APIPort)) || ready["drill_hold"] != false || ready["fail_for_good"] != true {
		t.Fatalf("ready line %v", ready)
	}
	if st := r.ready(); st.Stop != csihostapi.StopUnknown || st.Answer != csihostapi.AnswerRefusing || st.Stage != nil {
		t.Fatalf("first status %+v", st)
	}
	r.wantNFS("no stage", nfs3StatusIO)
	staged := r.stage()
	if staged.Export.String() != r.c.NFSListen {
		t.Fatalf("stage result %+v", staged)
	}
	r.wantNFS("staged", 0)
	if id := r.rootFileID(); id != staged.RootFileID {
		t.Fatalf("root fileid %d, Stage returned %d", id, staged.RootFileID)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	r.claims.SetAvailable(false)
	_, stop = startNFSServe(t, r.config)
	st := r.status()
	if st.Ready || st.Reason != csihostapi.ReasonUnverified || st.Answer != csihostapi.AnswerWaiting || st.Stop != csihostapi.StopClean || st.Stage == nil {
		t.Fatalf("status without the claim store %+v", st)
	}
	r.wantNFS("claim store down", nfs3StatusJukebox)
	if n := readNFS(t, r.c); n.Serving {
		t.Fatalf("nfs observation %+v", n)
	}
	r.claims.SetAvailable(true)
	if st := r.ready(); st.Stage == nil || st.Stage.Generation != staged.Stage {
		t.Fatalf("readopted %+v", st)
	}
	if again := r.stage(); again != staged {
		t.Fatalf("staged again as %+v, first %+v", again, staged)
	}
	r.wantNFS("readopted", 0)
	r.unstage(staged.Stage)
	r.wantNFS("unstaged", nfs3StatusIO)
	claim, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume)
	if err != nil || claim.Claim.Worker != "" {
		t.Fatalf("claim %+v %v", claim, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIServeSignals: SIGUSR1 fails the volume for good; SIGUSR2, which would
// revoke behind the backend's back, does nothing.
func TestCSIServeSignals(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	sigs := withNFSSignals(t)
	_, stop := startNFSServe(t, r.config)
	r.stage()
	sigs <- syscall.SIGUSR2
	sigs <- syscall.SIGUSR1
	for deadline := time.Now().Add(30 * time.Second); r.status().Reason != csihostapi.ReasonBlocked; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never blocked")
		}
	}
	// serving is false after SIGUSR1 (review of 3m5, V2); an authority that SIGUSR2 had revoked would show a closed domain.
	if n := readNFS(t, r.c); n.Serving || n.DomainClosed || n.RootFileID == 0 {
		t.Fatalf("the volume failed for good and still serves, or SIGUSR2 revoked the authority: %+v", n)
	}
	for deadline := time.Now().Add(20 * time.Second); len(readNFS(t, r.c).BinarySHA256) != 64; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no digest of the own program")
		}
	}
	r.wantNFS("failed for good", nfs3StatusIO)
	_ = stop()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestCSIServeRefusesToStart where the records or the file are not what they
// must be, and leaves the directory as it is.
func TestCSIServeRefusesToStart(t *testing.T) {
	r := newCSIRig(t)
	serve := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		started := writerFunc(func(p []byte) (int, error) { cancel(); return len(p), nil }) // the ready line
		return Run(ctx, []string{"nfs-serve", "--config", r.config, "--disposable-validation"}, started, io.Discard)
	}
	want := func(what, text string) {
		t.Helper()
		if err := serve(); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v, want %q", what, err, text)
		}
	}
	want("no directory", "nfs-csi-init")
	if _, err := os.Lstat(r.file.Dir); !os.IsNotExist(err) {
		t.Fatal("nfs-serve made the directory")
	}
	r.init()
	if err := Run(t.Context(), []string{"nfs-csi-init", "--config", r.config, "--disposable-validation"}, io.Discard, io.Discard); err == nil {
		t.Error("a second nfs-csi-init replaced the records")
	}
	good := r.file
	for text, change := range map[string]func(*csiFile){
		"records are of worker": func(f *csiFile) { f.Worker = "r1" },
		"incarnation or claim":  func(f *csiFile) { f.ClusterID = uuidN(43).String() },
		"api_port":              func(f *csiFile) { f.APIPort = 2049 },
		"overlaps":              func(f *csiFile) { f.Dir = filepath.Join(r.c.ControlDir, "csi") },
		"format":                func(f *csiFile) { f.FormatVersion = 2 },
		"exactly one PEM":       func(f *csiFile) { f.APIClientCA = f.APIKey },
		"must hold exactly one": func(f *csiFile) { f.APIClientCA = r.twoCAs() },
		"is nfs_listen's port":  func(f *csiFile) { f.APIPort = int(netip.MustParseAddrPort(r.c.NFSListen).Port()) },
		"is not one for":        func(f *csiFile) { f.APICert, f.APIKey = f.EtcdCert, f.EtcdKey },
	} {
		if text == "incarnation or claim" { // the memory store has the right cluster; the real one takes the file's
			old := openCSIClaims
			openCSIClaims = func(_ context.Context, _ csiFile, cluster csirecord.ID) (csirecord.ClaimStore, func() error, error) {
				return csirecord.NewMemoryClaims(cluster), func() error { return nil }, nil
			}
			t.Cleanup(func() { openCSIClaims = old })
			change(&r.file)
			r.save()
			want(text, text)
			openCSIClaims, r.file = old, good
			continue
		}
		change(&r.file)
		r.save()
		want(text, text)
		r.file = good
	}
	r.save()
	for field, name := range map[string]string{"api_key": r.file.APIKey, "etcd_key": r.file.EtcdKey} {
		if err := os.Chmod(name, 0o640); err != nil {
			t.Fatal(err)
		}
		want("readable key", field+" must")
		if err := os.Chmod(name, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The three CAs of this rig are one file, so the first field is named.
	for field, name := range map[string]string{"api_cert": r.file.APICert, "etcd_cert": r.file.EtcdCert, "api_client_ca": r.file.APIClientCA} {
		for _, mode := range []os.FileMode{0o664, 0o646} {
			if err := os.Chmod(name, mode); err != nil {
				t.Fatal(err)
			}
			want("writable certificate", field+" must")
		}
		if err := os.Chmod(name, 0o644); err != nil { // reading it is no harm
			t.Fatal(err)
		}
	}
	etcdCA := filepath.Join(filepath.Dir(r.c.NFSCSI), "etcd-ca.crt")
	raw, err := os.ReadFile(r.file.EtcdCA)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(etcdCA, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(etcdCA, 0o666); err != nil {
		t.Fatal(err)
	}
	r.file.EtcdCA = etcdCA
	r.save()
	want("writable etcd CA", "etcd_ca must")
	r.file = good
	r.save()
	if err := os.Remove(filepath.Join(r.file.Dir, "records", "records")); err != nil {
		t.Fatal(err)
	}
	want("lost records", "no record file")
	if got := listing(t, filepath.Join(r.file.Dir, "records")); len(got) != 0 {
		t.Fatal("made records:", got)
	}
}

// TestCSISecondDaemonRefused: the records' lock is this directory's own, apart
// from the volume's.
func TestCSISecondDaemonRefused(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	h, err := openCSI(t.Context(), r.c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCSI(t.Context(), r.c); err == nil || !strings.Contains(err.Error(), "another daemon") {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	if h, err = openCSI(t.Context(), r.c); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIUnreachableEtcdStarts with the real client: the daemon serves the API
// and answers JUKEBOX for a recorded stage.
func TestCSIUnreachableEtcdStarts(t *testing.T) {
	etcd := openCSIClaims
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	staged := r.stage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	openCSIClaims = etcd
	_, stop = startNFSServe(t, r.config)
	if st := r.status(); st.Reason != csihostapi.ReasonUnverified || st.Stage == nil || st.Stage.Generation != staged.Stage {
		t.Fatalf("status %+v", st)
	}
	r.wantNFS("no etcd", nfs3StatusJukebox)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIKeyAbsentChangesNothing: without nfs_csi, nfs-serve makes no file, no
// listener and no goroutine that it did not make before. The reference is
// nfs-serve's own body, called below the key's branch.
func TestCSIKeyAbsentChangesNothing(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	withTestLoopback(t)
	called := false
	old := openCSIClaims
	openCSIClaims = func(context.Context, csiFile, csirecord.ID) (csirecord.ClaimStore, func() error, error) {
		called = true
		return nil, nil, io.ErrUnexpectedEOF
	}
	t.Cleanup(func() { openCSIClaims = old })
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	if raw, err := os.ReadFile(file); err != nil || strings.Contains(string(raw), "csi") {
		t.Fatal("the default configuration names CSI:", err)
	}
	base := filepath.Dir(c.VolumeDir)
	// Every lifetime makes one workspace and the admin audit; its random name
	// aside, both runs must leave the same.
	left := func() []string {
		names := listing(t, base)
		workspaces, err := os.ReadDir(filepath.Join(c.VolumeDir, "workspaces"))
		if err != nil {
			t.Fatal(err)
		}
		for i := range names {
			for _, w := range workspaces {
				names[i] = strings.ReplaceAll(names[i], w.Name(), "W")
			}
		}
		slices.Sort(names)
		return slices.Compact(names)
	}
	// Go keeps one goroutine for good after the first signal.Notify of a process.
	_, stopSignals := nfsServeSignals()
	stopSignals()
	g0, f0 := stableGoroutines(), stableFDs(t)

	// Reference: the parts that nfs-serve is made of, without its wiring.
	n, err := nfsSettingsOf(c)
	if err != nil {
		t.Fatal(err)
	}
	local, err := openLocalWith(t.Context(), c, func(v volumeIdentity) (fsservice.Config, error) { return nfsServiceConfig(v, n.budget) })
	if err != nil {
		t.Fatal(err)
	}
	administration, err := startAdmin(t.Context(), c, local, nil)
	if err != nil {
		t.Fatal(err)
	}
	gParts, fParts := stableGoroutines(), stableFDs(t)
	if err := administration.close(); err != nil {
		t.Fatal(err)
	}
	if err := local.close(); err != nil {
		t.Fatal(err)
	}
	if g := settledGoroutines(g0); g != g0 {
		t.Fatal("the reference left goroutines", g0, g)
	}
	before := left()

	ready, stop := startNFSServe(t, file)
	// Run, the copy of its output, Serve, the front end's idle loop and the two that ask
	// the disk for nfs-status (selfreport.go).
	const own = 6
	if g := settledGoroutines(gParts + own); g != gParts+own {
		t.Errorf("goroutines %d, want %d", g, gParts+own)
	}
	sockets := func(fds []string) int {
		return len(slices.DeleteFunc(slices.Clone(fds), func(s string) bool { return !strings.Contains(s, "socket:") }))
	}
	if f := stableFDs(t); len(f) != len(fParts)+1 || sockets(f) != sockets(fParts)+1 {
		t.Errorf("files %d (sockets %d), want %d (%d): one listener more\nnow    %v\nbefore %v", len(f), sockets(f), len(fParts)+1, sockets(fParts)+1, f, fParts)
	}
	if _, ok := ready["csi_listen"]; ok || ready["drill_hold"] != true || len(ready) != 9 {
		t.Errorf("ready line %v", ready)
	}
	if nfs := readNFS(t, c); !nfs.Serving || nfs.Epoch != 1 {
		t.Errorf("not served from the start: %+v", nfs)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := left(); !slices.Equal(got, before) || called {
		t.Errorf("files %v, before %v; claim store opened: %v", got, before, called)
	}
	if g, f := settledGoroutines(g0), stableFDs(t); g != g0 || len(f) != len(f0) {
		t.Errorf("left: goroutines %d -> %d, files %d -> %d", g0, g, len(f0), len(f))
	}
}

// TestCSIStopNeedsAClosedDomain: while the front end may still answer, the stop is
// no clean one and the next daemon cannot have the records.
func TestCSIStopNeedsAClosedDomain(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	h, err := openCSI(t.Context(), r.c)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeStop(r.file.Dir, csihostapi.StopKilled); err != nil {
		t.Fatal(err)
	}
	notClosed := errors.New("not closed")
	if err := errors.Join(h.stopped(notClosed, false, true), h.close()); !errors.Is(err, notClosed) {
		t.Fatal(err)
	}
	if _, err := openCSI(t.Context(), r.c); err == nil || !strings.Contains(err.Error(), "another daemon") {
		t.Fatal("the lock was given up:", err)
	}
	if s := readStop(r.file.Dir); s != csihostapi.StopKilled {
		t.Fatal("recorded as", s)
	}
	if err := errors.Join(h.stopped(nil, true, true), h.close()); err != nil {
		t.Fatal(err)
	}
	if s := readStop(r.file.Dir); s != csihostapi.StopClean {
		t.Fatal("recorded as", s)
	}
	if h, err = openCSI(t.Context(), r.c); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIPortTakenAtStart: the export serves without the host API, which comes up
// once its port is free.
func TestCSIPortTakenAtStart(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	taken, err := net.Listen("tcp", net.JoinHostPort("127.0.0.2", itoa(r.file.APIPort)))
	if err != nil {
		t.Fatal(err)
	}
	_, stop := startNFSServe(t, r.config)
	for deadline := time.Now().Add(30 * time.Second); r.nfsStatus() != nfs3StatusIO; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) { // JUKEBOX until the backend looked
			t.Fatal("the export does not answer")
		}
	}
	if err := taken.Close(); err != nil {
		t.Fatal(err)
	}
	r.stage()
	r.wantNFS("staged", 0)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIRepeatsUnderAPod: a pod writes without a pause while Stage and Publish are
// repeated, each of which moves the authority. Its calls see lost connections and
// JUKEBOX, never an error, and every write that was answered is there.
func TestCSIRepeatsUnderAPod(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	staged := r.stage()
	first := dialRPC(t, r.c.NFSListen)
	root := first.mountRoot(t)
	create := be32(opaque(opaque(nil, root), []byte("data")), 0) // UNCHECKED
	create = be32(be32(create, 1), 0o644)                        // mode
	for range 5 {
		create = be32(create, 0)
	}
	body, err := first.call(100003, 3, 8, create)
	if err != nil || len(body) < 12 || binary.BigEndian.Uint32(body) != 0 || binary.BigEndian.Uint32(body[4:]) != 1 {
		t.Fatalf("CREATE: %v %x", err, body)
	}
	file := slices.Clone(body[12 : 12+binary.BigEndian.Uint32(body[8:])])

	const repeats = 12
	pod := csirecord.PublishRequest{StageRef: csirecord.StageRef{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Stage: staged.Stage}, Pod: "pod-1", Target: "/pods/1/mount", Mode: csirecord.SingleNodeWriter}
	publish := func() {
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var g csihostapi.PublishResult
			pod.Authority = r.ready().Authority
			if e := r.call(csihostapi.OpPublish, pod, &g); e == nil {
				return
			} else if e.Reason != "busy" || time.Now().After(deadline) {
				t.Error(e)
				return
			}
		}
	}
	publish()
	before := r.ready().Authority.Epoch
	var over atomic.Bool
	var made atomic.Int64
	written := make(chan int, 1)
	go func() {
		client := &retryingClient{t: t, addr: r.c.NFSListen, c: first}
		n := 0
		for ; !over.Load() || n < 100; n++ {
			write := binary.BigEndian.AppendUint64(opaque(nil, file), uint64(n)*8)
			stable := uint32(n % 3 & 2) // mostly UNSTABLE, some FILE_SYNC
			write = opaque(be32(be32(write, 8), stable), binary.BigEndian.AppendUint64(nil, uint64(n)+1))
			if s := client.status(7, write, 30*time.Second); s != 0 {
				t.Errorf("WRITE %d answered %d", n, s)
				break
			}
			made.Add(1)
		}
		written <- n
	}()
	for range repeats {
		if again := r.stage(); again != staged {
			t.Errorf("staged as %+v, first %+v", again, staged)
		}
		publish()
	}
	during := made.Load()
	over.Store(true)
	n := <-written
	if st := r.ready(); st.Authority.Epoch < before+2*repeats || len(st.Stage.Publications) != 1 {
		t.Errorf("epoch %d after %d: %+v", st.Authority.Epoch, before, st)
	}
	reader := &retryingClient{t: t, addr: r.c.NFSListen}
	if s := reader.status(1, opaque(nil, file), 30*time.Second); s != 0 {
		t.Fatal("GETATTR:", s)
	}
	for i := range n {
		args := be32(binary.BigEndian.AppendUint64(opaque(nil, file), uint64(i)*8), 8)
		body, err := reader.c.call(100003, 3, 6, args)
		if err != nil || len(body) < 8 || binary.BigEndian.Uint32(body) != 0 || binary.BigEndian.Uint64(body[len(body)-8:]) != uint64(i)+1 {
			t.Fatalf("write %d of %d is lost: %v %x", i, n, err, body)
		}
	}
	t.Log(n, "writes,", during, "of them during", 2*repeats, "moves")
	_ = reader.c.conn.Close()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIKeyNeedsNFS: the key alone, or with a bad path, is refused, and serve
// refuses it like every nfs key.
func TestCSIKeyNeedsNFS(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"alone":         func(c *Config) { c.NFSCSI = "/etc/csi.json" },
		"relative":      func(c *Config) { validNFS(c); c.NFSCSI = "csi.json" },
		"in the volume": func(c *Config) { validNFS(c); c.NFSCSI = filepath.Join(c.VolumeDir, "csi.json") },
	} {
		c, file := fixtureConfig(t)
		set(&c)
		writeAllOrigin(t, file, c)
		if _, err := loadConfig(t.Context(), file); err == nil {
			t.Error("accepted", name)
		}
	}
	_, file := nfsFixture(t, func(c *Config) { validNFS(c); c.NFSCSI = "/nonexistent/csi.json" })
	if err := Run(t.Context(), []string{"serve", "--config", file, "--disposable-validation", "--self-client"}, io.Discard, io.Discard); err != errNFSKeysServe {
		t.Error("serve:", err)
	}
}

// TestStopFile: only the two exact values count.
func TestStopFile(t *testing.T) {
	dir := t.TempDir()
	if s := readStop(dir); s != csihostapi.StopUnknown {
		t.Fatal(s)
	}
	for _, s := range []csihostapi.Stop{csihostapi.StopKilled, csihostapi.StopClean} {
		if err := writeStop(dir, s); err != nil {
			t.Fatal(err)
		}
		if got := readStop(dir); got != s {
			t.Fatal(got, s)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, stopFile), []byte("clean"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := readStop(dir); s != csihostapi.StopUnknown {
		t.Fatal(s)
	}
}

// TestLimitedLog holds back what is above the budget and counts it.
func TestLimitedLog(t *testing.T) {
	var out strings.Builder
	h := limitLog(slog.NewTextHandler(&out, nil), 2, time.Minute).WithAttrs([]slog.Attr{slog.String("a", "b")})
	at := func(d time.Duration, text string) {
		if err := h.Handle(t.Context(), slog.NewRecord(time.Unix(1000, 0).Add(d), slog.LevelError, text, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 5 {
		at(time.Duration(i)*time.Second, "early")
	}
	at(2*time.Minute, "late")
	if s := out.String(); strings.Count(s, "early") != 2 || strings.Count(s, "suppressed_before=3") != 1 || strings.Count(s, "\n") != 3 {
		t.Fatal(s)
	}
}

// TestReportEvents: one line for many refusals.
func TestReportEvents(t *testing.T) {
	sink, err := secevent.NewSink(secevent.Config{Capacity: 4, Burst: 4, Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		sink.Record(secevent.Event{Reason: secevent.HostAPIConnectionRefused})
	}
	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		reportEvents(ctx, sink, time.Millisecond, slog.New(slog.NewJSONHandler(pw, nil)))
	}()
	var line map[string]any
	if err := json.NewDecoder(pr).Decode(&line); err != nil || line["new"] != float64(10) || line["suppressed"] != float64(6) {
		t.Fatal(line, err)
	}
	cancel()
	<-done
}

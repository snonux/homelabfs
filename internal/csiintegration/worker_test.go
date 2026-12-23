//go:build linux

package csiintegration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// worker is one guest, its host's address and the volumes served there.
type worker struct {
	l               *lab
	name            string
	ns              netns
	guest, host     netip.Addr
	apiCert, apiKey string // the host API's
	exports         []*export

	driver *proc
	conn   *grpc.ClientConn
	node   csi.NodeClient
	calls  int
}

func (l *lab) newWorker(name string, n int) *worker {
	l.t.Helper()
	w := &worker{l: l, name: name, ns: newNetns(l.t), guest: netip.AddrFrom4([4]byte{10, 77, byte(n), 2}), host: netip.AddrFrom4([4]byte{10, 77, byte(n), 1})}
	join(l.t, w.ns, l.hosts, fmt.Sprintf("guest%d", n), w.guest.String(), w.host.String())
	for _, dir := range []string{"", "state", "kubelet", "kubelet/plugins", "kubelet/plugins/driver", "kubelet/plugins/kubernetes.io", "kubelet/plugins/kubernetes.io/csi", "kubelet/pods"} {
		must(l.t, os.Mkdir(w.path(dir), 0o700))
	}
	w.makeCredentials(w.host.String())
	return w
}

// makeCredentials issues the host API's certificate and the driver's.
func (w *worker) makeCredentials(host string) {
	l := w.l
	l.t.Helper()
	w.apiCert, w.apiKey = l.pki.issue(w.name+"-api", serverFor(host))
	must(l.t, os.Mkdir(w.credentials(), 0o700))
	cert, key := l.pki.issue(w.name+"-node", clientOf(csihostapi.Identity(l.cluster, w.name)))
	for from, to := range map[string]string{cert: "node.crt", key: "node.key", l.pki.ca: "host-ca.crt"} {
		raw, err := os.ReadFile(from)
		must(l.t, err)
		must(l.t, os.WriteFile(w.credentials(to), raw, 0o600))
	}
}

// credentials is the driver's credentials directory, or a file there.
func (w *worker) credentials(parts ...string) string {
	return w.l.path(append([]string{"keys", w.name}, parts...)...)
}

func (w *worker) path(parts ...string) string {
	return w.l.path(append([]string{w.name}, parts...)...)
}

func (w *worker) socket() string { return w.path("kubelet/plugins/driver/csi.sock") }

// export returns a volume of this worker's host.
func (w *worker) export(name string) *export {
	w.l.t.Helper()
	for _, e := range w.exports {
		if e.name == name {
			return e
		}
	}
	w.l.t.Fatalf("no volume %s at %s", name, w.name)
	return nil
}

// startDriver starts homelabfs-csi's own node service as it is by default, with one
// host API: that of the worker's first volume.
func (w *worker) startDriver() {
	w.l.t.Helper()
	w.startNode("--host-api=" + w.exports[0].address())
}

// startDriverForAll starts it with the host API of every volume of the worker, each
// with a credentials directory of its own.
func (w *worker) startDriverForAll() {
	w.l.t.Helper()
	var list []string
	for _, e := range w.exports {
		dir := w.credentials(e.volume.String())
		must(w.l.t, os.MkdirAll(dir, 0o700))
		for _, name := range []string{"node.crt", "node.key", "host-ca.crt"} {
			raw, err := os.ReadFile(w.credentials(name))
			must(w.l.t, err)
			must(w.l.t, os.WriteFile(filepath.Join(dir, name), raw, 0o600))
		}
		list = append(list, e.volume.String()+"="+e.address())
	}
	w.startNode("--host-apis=" + strings.Join(list, ","))
}

func (w *worker) startNode(host string) {
	w.l.t.Helper()
	w.run("driver", "node", "--endpoint=unix://"+w.socket(), "--cluster="+w.l.cluster.String(), "--worker="+w.name, host,
		"--credentials="+w.credentials(), "--state="+w.path("state"), "--kubelet-dir="+w.path("kubelet"))
}

// address is where the volume's host API listens.
func (e *export) address() string {
	return netip.AddrPortFrom(e.w.host, uint16(e.api)).String()
}

// run starts a driver process and waits until it answers.
func (w *worker) run(role string, args ...string) {
	w.l.t.Helper()
	w.driver = w.l.start(w.ns, w.name+"-driver", role, args...)
	conn, err := grpc.NewClient("unix://"+w.socket(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	must(w.l.t, err)
	w.conn, w.node = conn, csi.NewNodeClient(conn)
	w.l.until("driver at "+w.name, func() error {
		if w.driver.ended() {
			w.l.t.Fatalf("the driver at %s ended: %v (log in %s)", w.name, w.driver.err, w.l.dir)
		}
		ctx, cancel := context.WithTimeout(w.l.t.Context(), 5*time.Second)
		defer cancel()
		_, err := w.node.NodeGetInfo(ctx, &csi.NodeGetInfoRequest{}, grpc.WaitForReady(true))
		return err
	})
}

// stopDriver ends the driver with SIGTERM, which it follows cleanly, or SIGKILL.
func (w *worker) stopDriver(s syscall.Signal) {
	w.l.t.Helper()
	if w.driver == nil {
		return
	}
	w.driver.signal(s)
	if err := w.driver.wait(); s == syscall.SIGTERM && err != nil {
		w.l.t.Fatalf("the driver at %s: %v", w.name, err)
	}
	_ = w.conn.Close()
	w.driver = nil
}

// ask sends one request to a host API in the driver's place: from the guest, with
// its certificate and a reserved port. The real client has no call for some of the
// operations and none that repeats an old request.
func (e *export) ask(o csihostapi.Operation, request, result any) error {
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	body, err := json.Marshal(csihostapi.Request{Version: csihostapi.Version, Operation: o, Request: raw})
	if err != nil {
		return err
	}
	var reply csihostapi.Response
	if err := e.w.ns.do(func() error { return e.exchange(body, &reply) }); err != nil {
		return fmt.Errorf("%s: %w", o, err)
	}
	if reply.Error != nil {
		return reply.Error
	}
	return json.Unmarshal(reply.Result, result)
}

func (e *export) exchange(body []byte, reply *csihostapi.Response) error {
	w := e.w
	cert, err := tls.LoadX509KeyPair(w.credentials("node.crt"), w.credentials("node.key"))
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AddCert(w.l.pki.root)
	w.calls++
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: w.guest.AsSlice(), Port: 300 + w.calls%200}} // the driver's are from 512
	raw, err := d.Dial("tcp", e.address())
	if err != nil {
		return err
	}
	defer func() { _ = raw.Close() }()
	if t, ok := raw.(*net.TCPConn); ok {
		_ = t.SetLinger(0) // the port is free again at once
	}
	_ = raw.SetDeadline(time.Now().Add(30 * time.Second))
	conn := tls.Client(raw, &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: roots, ServerName: w.host.String()})
	if _, err := conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)); err != nil {
		return err
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	answer := make([]byte, min(binary.BigEndian.Uint32(head[:]), csihostapi.MaxResponse))
	if _, err := io.ReadFull(conn, answer); err != nil {
		return err
	}
	return json.Unmarshal(answer, reply)
}

func (e *export) status() (st csihostapi.StatusResult, err error) {
	return st, e.ask(csihostapi.OpStatus, csihostapi.ViewRequest{Volume: e.volume, View: viewName}, &st)
}

func (e *export) claim() (c csihostapi.ClaimResult) {
	e.w.l.t.Helper()
	must(e.w.l.t, e.ask(csihostapi.OpClaimStatus, csihostapi.ViewRequest{Volume: e.volume, View: viewName}, &c))
	return c
}

// wantClaim checks who holds the volume, for every host the same.
func (e *export) wantClaim(worker string, stage uint64) {
	e.w.l.t.Helper()
	if c := e.claim(); c.Worker != worker || c.Stage != stage || c.Unproven != 0 {
		e.w.l.t.Fatalf("claim %+v, want worker %q with stage %d", c, worker, stage)
	}
}

// staging is where kubelet stages the volume.
func (e *export) staging() string {
	return e.w.path("kubelet/plugins/kubernetes.io/csi", e.name, "globalmount")
}

// target is where kubelet wants the volume for a pod.
func (e *export) target(pod string) string {
	return filepath.Join(e.w.path("kubelet/pods"), pod, "volumes/kubernetes.io~csi", e.name, "mount")
}

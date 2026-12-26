//go:build linux || freebsd

package daemoncli

// The lab's daemon with guest_vm (task qc5, docs/lab/Guest-vm-window.md). The product
// refuses the key (guestVMReleased) and has no switch for it. This test binary is the only
// one that lifts the refusal, so no installed daemon can: it runs the daemon's own Run with
// the real observer. The binary is also the window's claim store (a one-member etcd) and
// the guest's side. Environment variables choose the role, because fence-host.sh counts a
// process whose arguments name a VM as that VM.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"go.etcd.io/etcd/client/pkg/v3/transport"
	"go.etcd.io/etcd/server/v3/embed"
)

const (
	labPrefix = "LAB "
	labWorker = "r0"
	labView   = "canary"
	// labCertLife outlives a window; the keys are worthless after it.
	labCertLife = 24 * time.Hour
)

// labSaid is the one line that a role prints. A field that does not belong to it is absent.
type labSaid struct {
	Role  string    `json:"role"`
	UID   int       `json:"uid"`
	State string    `json:"state,omitempty"` // of the stage record; none without a stage
	End   string    `json:"end,omitempty"`
	Boot  string    `json:"boot,omitempty"`
	Stage uint64    `json:"stage,omitempty"`
	NFS   *uint32   `json:"nfs,omitempty"` // the export's status: 0 served, 5 IO, 10008 JUKEBOX
	Claim *labClaim `json:"claim,omitempty"`
	Error string    `json:"error,omitempty"`
}

type labClaim struct {
	Worker   string `json:"worker"`
	Stage    uint64 `json:"stage"`
	Unproven int    `json:"unproven"`
}

func (s labSaid) say() {
	raw, _ := json.Marshal(s)
	fmt.Println(labPrefix + string(raw))
}

// labGuest is what the guest needs, beside its certificate: guest/ below the lab's
// directory is copied to it as a whole.
type labGuest struct {
	Cluster csirecord.ID   `json:"cluster"`
	Volume  csirecord.ID   `json:"volume"`
	API     netip.AddrPort `json:"api"`
	Export  string         `json:"export"`
	// Loopback is only true in the rehearsal.
	Loopback bool `json:"loopback"`
}

// TestGuestVMLab is one role, in a process of its own.
func TestGuestVMLab(t *testing.T) {
	role := os.Getenv("HOMELABFS_LAB_ROLE")
	if role == "" {
		t.Skip("HOMELABFS_LAB_ROLE names no role: only the lab window and its rehearsal run this")
	}
	run, ok := map[string]func(*testing.T, string){"prepare": labPrepare, "etcd": labEtcd, "serve": labServe,
		"claim": labFirstClaim, "records": labRecords, "stage": labStage, "probe": labProbe,
		"prepare-pair": labPreparePair, "unstage": labUnstage, // oldworkspaceslab_test.go
		"prepare-restart": labPrepareRestart, "unstage-booted": labUnstageBooted}[role] // restartlab_test.go
	if !ok {
		t.Fatal("unknown role", role)
	}
	dir := os.Getenv("HOMELABFS_LAB_DIR")
	if !filepath.IsAbs(dir) {
		t.Fatal("HOMELABFS_LAB_DIR must be absolute")
	}
	if labFake() != "" {
		withTestLoopback(t)
		csihostapi.AdmitLoopbackForTest(true)
	}
	run(t, dir)
}

// labFake is the file with a made-up VM's launches, one in each line. Only the rehearsal
// sets it; with it the addresses are loopback ones.
func labFake() string { return os.Getenv("HOMELABFS_LAB_FAKE_VM") }

func labPort(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if _, err := netip.ParseAddrPort("127.0.0.1:" + v); err != nil {
		t.Fatal(name, err)
	}
	return v
}

func labNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// labCA issues the window's certificates.
type labCA struct {
	t      *testing.T
	root   *x509.Certificate
	key    ed25519.PrivateKey
	serial int64
}

// issue writes name.crt and name.key. Without a CA of its own the certificate is the CA.
func (c *labCA) issue(name string, usage x509.ExtKeyUsage, ip net.IP, id string) {
	c.t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	labNoError(c.t, err)
	c.serial++
	leaf := &x509.Certificate{SerialNumber: big.NewInt(c.serial), Subject: pkix.Name{CommonName: "homelabfs-lab-" + filepath.Base(name)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(labCertLife), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	if ip != nil {
		leaf.IPAddresses = []net.IP{ip}
	}
	if id != "" {
		u, err := url.Parse(id)
		labNoError(c.t, err)
		leaf.URIs = []*url.URL{u}
	}
	parent, signer := c.root, c.key
	if parent == nil {
		leaf.IsCA, leaf.BasicConstraintsValid, leaf.KeyUsage, leaf.ExtKeyUsage = true, true, x509.KeyUsageCertSign, nil
		parent, signer, c.root, c.key = leaf, key, leaf, key
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, parent, pub, signer)
	labNoError(c.t, err)
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	labNoError(c.t, err)
	labNoError(c.t, os.WriteFile(name+".crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	labNoError(c.t, os.WriteFile(name+".key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0o600))
}

// labPrepare is the guest_vm window's: the VM that HOMELABFS_LAB_VM names is the worker.
func labPrepare(t *testing.T, dir string) {
	vm := os.Getenv("HOMELABFS_LAB_VM")
	if vm == "" {
		t.Fatal("HOMELABFS_LAB_VM is not set")
	}
	labMake(t, dir, func(_ *Config, f *csiFile) { f.GuestVM = vm })
}

// labMake makes the disposable volume, the keys and the configuration, all new and all
// below dir, which must not exist. The CA's own key is not kept. own sets what one lab has
// of its own in the two files, before anything is made from them.
func labMake(t *testing.T, dir string, own func(*Config, *csiFile)) {
	for _, d := range []string{dir, dir + "/mount", dir + "/pki", dir + "/guest"} {
		labNoError(t, createPrivate(d))
	}
	listen := netip.MustParseAddr(os.Getenv("HOMELABFS_LAB_LISTEN"))
	cluster, err := freshID()
	labNoError(t, err)
	volume, err := freshID()
	labNoError(t, err)
	pki := dir + "/pki/"
	ca := &labCA{t: t}
	ca.issue(pki+"ca", 0, nil, "")
	labNoError(t, os.Remove(pki+"ca.key"))
	ca.issue(pki+"etcd", x509.ExtKeyUsageServerAuth, net.IPv4(127, 0, 0, 1), "")
	ca.issue(pki+"etcd-client", x509.ExtKeyUsageClientAuth, nil, "")
	ca.issue(pki+"api", x509.ExtKeyUsageServerAuth, listen.AsSlice(), "")
	ca.issue(dir+"/guest/node", x509.ExtKeyUsageClientAuth, nil, csihostapi.Identity(csirecord.ID(cluster), labWorker))
	raw, err := os.ReadFile(pki + "ca.crt")
	labNoError(t, err)
	labNoError(t, os.WriteFile(dir+"/guest/ca.crt", raw, 0o600))

	n, err := initNode(t.Context(), dir+"/control")
	labNoError(t, err)
	export := net.JoinHostPort(listen.String(), labPort(t, "HOMELABFS_LAB_PORT"))
	c := Config{FormatVersion: 1, NodeID: n.NodeID, VolumeID: volume.String(), ControlDir: dir + "/control", VolumeDir: dir + "/volume", Mountpoint: dir + "/mount",
		NFSListen: export, NFSClient: os.Getenv("HOMELABFS_LAB_CLIENT"), NFSLogicalBytes: 64 << 20, NFSCSI: dir + "/csi.json"}
	api := netip.MustParseAddrPort(net.JoinHostPort(listen.String(), labPort(t, "HOMELABFS_LAB_API_PORT")))
	file := csiFile{FormatVersion: 1, ClusterID: cluster.String(), Worker: labWorker, View: labView, Dir: dir + "/csi", APIPort: int(api.Port()),
		APICert: pki + "api.crt", APIKey: pki + "api.key", APIClientCA: pki + "ca.crt", EtcdEndpoints: []string{"https://127.0.0.1:" + labPort(t, "HOMELABFS_LAB_ETCD_PORT")},
		EtcdCA: pki + "ca.crt", EtcdCert: pki + "etcd-client.crt", EtcdKey: pki + "etcd-client.key"}
	own(&c, &file)
	_, err = initVolume(t.Context(), c)
	labNoError(t, err)
	labNoError(t, writeNewJSON(t.Context(), dir+"/config.json", c))
	labNoError(t, writeNewJSON(t.Context(), c.NFSCSI, file))
	labNoError(t, writeNewJSON(t.Context(), dir+"/guest/guest.json", labGuest{csirecord.ID(cluster), csirecord.ID(volume), api, export, labFake() != ""}))
	labNoError(t, Run(t.Context(), []string{"nfs-csi-init", "--config", dir + "/config.json", "--disposable-validation"}, os.Stdout, os.Stderr))
	labSaid{Role: os.Getenv("HOMELABFS_LAB_ROLE"), UID: os.Geteuid()}.say()
}

// labUntilSignal ends with SIGTERM or SIGINT.
func labUntilSignal(t *testing.T) context.Context {
	ctx, stop := signal.NotifyContext(t.Context(), syscall.SIGTERM, syscall.SIGINT)
	t.Cleanup(stop)
	return ctx
}

// labEtcd is the claim store: one member on loopback that wants the client certificate.
func labEtcd(t *testing.T, dir string) {
	ctx := labUntilSignal(t)
	cfg := embed.NewConfig()
	cfg.Dir = dir + "/etcd"
	cfg.LogLevel, cfg.Logger, cfg.LogOutputs = "error", "zap", []string{"stderr"}
	cfg.ListenClientUrls = []url.URL{{Scheme: "https", Host: "127.0.0.1:" + labPort(t, "HOMELABFS_LAB_ETCD_PORT")}}
	cfg.AdvertiseClientUrls = cfg.ListenClientUrls
	cfg.ListenPeerUrls = []url.URL{{Scheme: "http", Host: "127.0.0.1:" + labPort(t, "HOMELABFS_LAB_PEER_PORT")}}
	cfg.AdvertisePeerUrls = cfg.ListenPeerUrls
	cfg.InitialCluster = cfg.InitialClusterFromName(cfg.Name)
	cfg.ClientTLSInfo = transport.TLSInfo{CertFile: dir + "/pki/etcd.crt", KeyFile: dir + "/pki/etcd.key", TrustedCAFile: dir + "/pki/ca.crt", ClientCertAuth: true, MinVersion: tls.VersionTLS13}
	server, err := embed.StartEtcd(cfg)
	labNoError(t, err)
	defer server.Close()
	select {
	case <-server.Server.ReadyNotify():
	case <-time.After(30 * time.Second):
		t.Fatal("etcd is not ready")
	}
	labSaid{Role: "etcd", UID: os.Geteuid()}.say()
	select {
	case <-ctx.Done():
	case err := <-server.Err():
		t.Fatal(err)
	}
}

// labServe is nfs-serve with the refusal of guest_vm lifted, and nothing else changed.
func labServe(t *testing.T, dir string) {
	allowGuestVM(t)
	if fake := labFake(); fake != "" {
		openLaunches = func(string, netip.Addr) (csihost.Launches, error) { return fileLaunches(fake), nil }
	}
	c, err := loadConfig(t.Context(), dir+"/config.json")
	labNoError(t, err)
	if os.Getenv("HOMELABFS_LAB_AFTER_KILL") != "" {
		// A killed daemon leaves it, and the next one refuses to start over it.
		labNoError(t, os.Remove(socketPath(c)))
	}
	ready := writerFunc(func(p []byte) (int, error) {
		n, err := os.Stdout.Write(p)
		labSaid{Role: "serve", UID: os.Geteuid()}.say()
		return n, err
	})
	labNoError(t, Run(labUntilSignal(t), []string{"nfs-serve", "--config", dir + "/config.json", "--disposable-validation"}, ready, os.Stderr))
}

// labFirstClaim is the operator's step: nobody has ever staged the new volume.
func labFirstClaim(t *testing.T, dir string) {
	c, err := loadConfig(t.Context(), dir+"/config.json")
	labNoError(t, err)
	labNoError(t, Run(t.Context(), []string{"nfs-csi-claim", "--config", dir + "/config.json", "--confirm", admin.CSIClaimConfirmation(c.VolumeID)}, os.Stdout, os.Stderr))
	labSaid{Role: "claim", UID: os.Geteuid()}.say()
}

// labRecords shows the stage record, from the file of the daemon that may run, and the
// claim. It changes neither. A claim that cannot be read is the Error of the line.
func labRecords(t *testing.T, dir string) {
	said := labSaid{Role: "records", UID: os.Geteuid()}
	raw, err := os.ReadFile(dir + "/csi/records/records")
	labNoError(t, err)
	_, body, _ := bytes.Cut(raw, []byte("\n"))
	var records struct{ Stages []csirecord.Stage }
	labNoError(t, json.Unmarshal(body, &records))
	if len(records.Stages) == 1 {
		s := records.Stages[0]
		said.State, said.End, said.Boot, said.Stage = string(s.State), string(s.End), s.Boot.String(), s.Generation
	}
	c, err := loadConfig(t.Context(), dir+"/config.json")
	labNoError(t, err)
	file, cluster, err := loadCSI(c)
	labNoError(t, err)
	volume, err := fsapi.ParseUUID(c.VolumeID)
	labNoError(t, err)
	if claims, done, err := openCSIClaims(t.Context(), file, cluster); err != nil {
		said.Error = err.Error()
	} else {
		if r, err := csirecord.ReadClaim(t.Context(), claims, csirecord.ID(volume)); err != nil {
			said.Error = err.Error()
		} else {
			said.Claim = &labClaim{r.Claim.Worker, r.Claim.Stage, len(r.Claim.Unproven)}
		}
		labNoError(t, done())
	}
	said.say()
}

func labGuestFile(t *testing.T, dir string) (g labGuest) {
	raw, err := os.ReadFile(dir + "/guest/guest.json")
	labNoError(t, err)
	labNoError(t, json.Unmarshal(raw, &g))
	return g
}

// labNode is the client of the CSI node service, with its certificate and boot ID.
func labNode(t *testing.T, dir string) (g labGuest, client *csihostapi.Client, boot csirecord.ID) {
	t.Helper()
	g = labGuestFile(t, dir)
	pair, err := tls.LoadX509KeyPair(dir+"/guest/node.crt", dir+"/guest/node.key")
	labNoError(t, err)
	raw, err := os.ReadFile(dir + "/guest/ca.crt")
	labNoError(t, err)
	block, _ := pem.Decode(raw)
	ca, err := x509.ParseCertificate(block.Bytes)
	labNoError(t, err)
	client, err = csihostapi.NewClient(csihostapi.ClientConfig{Cluster: g.Cluster, Worker: labWorker, Host: g.API, Certificate: pair, ServerCA: ca})
	labNoError(t, err)
	boot, err = labBoot(g)
	labNoError(t, err)
	return g, client, boot
}

// labStage asks as the CSI node service does. It repeats a refusal for a minute, as
// kubelet does, and shows the last one.
func labStage(t *testing.T, dir string) {
	g, client, boot := labNode(t, dir)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
		st, err := client.Status(t.Context(), g.Volume, labView)
		if err == nil {
			var staged csihostapi.StageResult
			if staged, err = client.Stage(t.Context(), csirecord.StageRequest{Volume: g.Volume, View: labView, Boot: boot, Mode: csirecord.SingleNodeWriter, Authority: st.Authority}); err == nil {
				labSaid{Role: "stage", UID: os.Geteuid(), Boot: boot.String(), Stage: staged.Stage}.say()
				return
			}
		}
		if time.Now().After(deadline) {
			labSaid{Role: "stage", UID: os.Geteuid(), Boot: boot.String(), Error: err.Error()}.say()
			t.Fatal("not staged:", err)
		}
	}
}

// labBoot is this guest's own boot ID; only the rehearsal makes one up. It reads what
// csidriver.BootID reads, which exists on Linux only, while this file builds for f3 too.
func labBoot(g labGuest) (id csirecord.ID, err error) {
	text := os.Getenv("HOMELABFS_LAB_BOOT")
	if !g.Loopback {
		raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return id, err
		}
		text = strings.TrimSpace(string(raw))
	}
	u, err := fsapi.ParseUUID(text)
	return csirecord.ID(u), err
}

// labProbe mounts nothing: it asks the export for the root's FSSTAT, as a mount would.
func labProbe(t *testing.T, dir string) {
	g := labGuestFile(t, dir)
	conn, err := labDial(g)
	labNoError(t, err)
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	c := &rpcClient{conn: conn, r: bufio.NewReader(conn), xid: 0xc50000}
	defer func() { _ = conn.Close() }()
	body, err := c.call(100003, 3, 18, opaque(nil, c.mountRoot(t)))
	if err != nil || len(body) < 4 {
		t.Fatal("FSSTAT:", err)
	}
	status := binary.BigEndian.Uint32(body)
	labSaid{Role: "probe", UID: os.Geteuid(), NFS: &status}.say()
}

// labDial takes a reserved port, which the export wants; that needs root in the guest.
func labDial(g labGuest) (conn net.Conn, err error) {
	if g.Loopback {
		return net.DialTimeout("tcp", g.Export, 5*time.Second)
	}
	for port := 1023; port > 900; port-- {
		d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{Port: port}}
		if conn, err = d.Dial("tcp", g.Export); !errors.Is(err, syscall.EADDRINUSE) && !errors.Is(err, syscall.EADDRNOTAVAIL) {
			return conn, err
		}
	}
	return nil, err
}

// fileLaunches is the rehearsal's VM: the file's last line runs, the earlier ones ended.
type fileLaunches string

func (f fileLaunches) lines() ([]string, error) {
	raw, err := os.ReadFile(string(f))
	return strings.Fields(string(raw)), err
}

func (f fileLaunches) Current(context.Context) (string, error) {
	l, err := f.lines()
	if err != nil || len(l) == 0 {
		return "", errors.Join(errors.New("no process runs the VM"), err)
	}
	return l[len(l)-1], nil
}

func (f fileLaunches) Ended(_ context.Context, launch string) (bool, error) {
	l, err := f.lines()
	if err != nil || !slices.Contains(l, launch) {
		return false, errors.Join(errors.New("unknown launch"), err)
	}
	return l[len(l)-1] != launch, nil
}

func (fileLaunches) Mine(string) bool { return true }

func (fileLaunches) Client(context.Context, string) error { return nil }

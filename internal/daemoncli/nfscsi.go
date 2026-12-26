package daemoncli

// CSI publication under nfs-serve (task sa5, docs/spec/CSI.md), off by
// default: only the key nfs_csi turns it on. Without it nfs-serve runs
// runNFSServe's own body and nothing here. With it this lifetime differs in
// four ways: the export serves only for a verified stage, the host's records and
// the claim store are opened, the host API listens on its own port, and
// SIGUSR2, the drill hold, is ignored, because the publication backend alone
// decides about the authority.
//
// Defaults (Paul's standing rule: fail closed, smallest scope):
//
//   - one daemon serves one volume. Without nfs_views it serves one view of it, the
//     whole volume, read-write unless read_only is set. With nfs_views it serves those
//     extra whole-volume views too, each on its own port, still with one exclusive
//     stage of the volume (D7). While a stage is recorded that view's kind does not
//     change: the backend refuses the start. There is no key for a subtree view (D8);
//   - broken or missing records, files or keys refuse the start. An
//     unreachable claim store does not: the export answers JUKEBOX;
//   - a host API that cannot listen is retried and logged; the export goes on;
//   - without guest_vm nobody observes the guest's VM process, so a stage of an
//     earlier guest boot stays and blocks (Config.Launches). With it nothing starts
//     (guestVMReleased), and once released only on FreeBSD/amd64 (tasks xb5, cc5).

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vmproc"
	"golang.org/x/sys/unix"
)

// csiFile is the file that nfs_csi names. Every field but read_only, shared_readers and guest_vm is
// required.
type csiFile struct {
	FormatVersion int    `json:"format_version"`
	ClusterID     string `json:"cluster_id"`
	Worker        string `json:"worker"`
	View          string `json:"view"`
	// ReadOnly makes the view read-only: the front end refuses every mutation.
	ReadOnly      bool `json:"read_only,omitempty"`
	SharedReaders bool `json:"shared_readers,omitempty"`
	// Dir belongs to this daemon alone: records/, stop and the lock on it.
	Dir string `json:"dir"`
	// APIPort is the host API's port, on nfs_listen's address.
	APIPort       int      `json:"api_port"`
	APICert       string   `json:"api_cert"`
	APIKey        string   `json:"api_key"`
	APIClientCA   string   `json:"api_client_ca"`
	EtcdEndpoints []string `json:"etcd_endpoints"`
	EtcdCA        string   `json:"etcd_ca"`
	EtcdCert      string   `json:"etcd_cert"`
	EtcdKey       string   `json:"etcd_key"`
	// GuestVM is bhyve's name of the VM that is this worker. It turns the observer of
	// the VM's process on. Refused for now (errGuestVM).
	GuestVM string `json:"guest_vm,omitempty"`
	// Views come from the main configuration, never the CSI file.
	Views []csiView `json:"-"`
}

var csiFileFields = []string{"format_version", "cluster_id", "worker", "view", "read_only", "dir", "api_port", "api_cert", "api_key", "api_client_ca", "etcd_endpoints", "etcd_ca", "etcd_cert", "etcd_key", "guest_vm"}

const (
	csiRetry       = time.Second     // between two tries to settle or to listen
	csiSteady      = time.Minute     // a run of the host API that ends its last failure
	csiEtcdTimeout = 3 * time.Second // per request; a Stage needs up to six
)

// openCSIClaims opens the claim store. Tests replace it.
var openCSIClaims = func(ctx context.Context, f csiFile, cluster csirecord.ID) (csirecord.ClaimStore, func() error, error) {
	client, err := coord.DialEtcd(ctx, coord.EtcdConfig{Endpoints: f.EtcdEndpoints, CAFile: f.EtcdCA, CertFile: f.EtcdCert, KeyFile: f.EtcdKey, DialTimeout: csiEtcdTimeout})
	if err != nil {
		return nil, nil, fmt.Errorf("claim store: %w", err)
	}
	claims, err := csirecord.NewEtcdClaims(client, cluster, csiEtcdTimeout)
	if err != nil {
		return nil, nil, errors.Join(err, client.Close())
	}
	return claims, client.Close, nil
}

// guestVMReleased lifts the refusal of guest_vm at the start. It becomes true only by
// a decision after the review of task cc5. The proof ran alone on f3; what is not measured
// yet is in docs/spec/CSI-records.md.
const guestVMReleased = false

// guestVMAllowed is the constant, except in tests of what comes after the refusal.
var guestVMAllowed = guestVMReleased

var errGuestVM = errors.New("nfs_csi: guest_vm is refused: the proof that the named VM is the NFS client (task cc5) is not released, it was never tried beside a second running VM, and with a wrong one the end of another VM would take the stage from a guest that runs; remove the key")

// observer is the observer of the guest's VM process, or nil without guest_vm. It looks
// at nothing yet. The supervisor asks too, before it stops a daemon for a restart.
func (f csiFile) observer(c Config) (csihost.Launches, error) {
	if f.GuestVM == "" {
		return nil, nil
	}
	if !guestVMAllowed {
		return nil, errGuestVM
	}
	// The export and the host API both admit this address alone, so every Stage and
	// every NFS call come from it.
	n, err := nfsSettingsOf(c)
	if err != nil {
		return nil, err
	}
	l, err := openLaunches(f.GuestVM, n.client)
	if err != nil {
		return nil, fmt.Errorf("nfs_csi: guest_vm: %w", err)
	}
	return l, nil
}

// openLaunches makes the read-only observer of the VM's process. Tests replace it.
var openLaunches = func(vm string, client netip.Addr) (csihost.Launches, error) { return vmproc.New(vm, client) }

// csiServiceConfig is the volume's service configuration. Tests look into it.
var csiServiceConfig = nfsServiceConfig

// checkCSIKey checks nfs_csi's form without reading the file.
func checkCSIKey(c Config) error {
	if len(c.NFSViews) != 0 {
		if c.NFSCSI == "" {
			return errors.New("nfs_views needs nfs_csi")
		}
		if err := checkCSIViews(c, csiFile{Views: c.NFSViews}); err != nil {
			return err
		}
	}
	if c.NFSCSI == "" {
		if c.NFSRestartAfterKill {
			return errors.New("nfs_restart_after_kill needs nfs_csi")
		}
		return nil
	}
	return outside(c, "nfs_csi", c.NFSCSI, false)
}

// outside refuses a path that is not clean and absolute, or that overlaps the
// volume or the mount point and, if apart, the control directory.
func outside(c Config, field, name string, apart bool) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || name == "/" {
		return fmt.Errorf("%s must be clean, absolute and below root: %q", field, name)
	}
	trees := []string{c.VolumeDir, c.Mountpoint}
	if apart {
		trees = append(trees, c.ControlDir)
	}
	for _, tree := range trees {
		if containsPath(tree, name) || containsPath(name, tree) {
			return fmt.Errorf("%s %s overlaps %s", field, name, tree)
		}
	}
	return nil
}

// loadCSI reads and checks the file. It opens no key and no directory.
func loadCSI(c Config) (f csiFile, cluster csirecord.ID, err error) {
	if err := readJSON(c.NFSCSI, &f); err != nil {
		return f, cluster, fmt.Errorf("nfs_csi: %w", err)
	}
	id, err := fsapi.ParseUUID(f.ClusterID)
	switch {
	case err != nil || !id.Valid():
		return f, cluster, fmt.Errorf("nfs_csi: cluster_id %q", f.ClusterID)
	case f.FormatVersion != formatVersion:
		return f, cluster, fmt.Errorf("nfs_csi: format %d", f.FormatVersion)
	case f.APIPort < 1024 || f.APIPort > 65535 || f.APIPort == nfsReservedPort:
		return f, cluster, fmt.Errorf("nfs_csi: api_port %d", f.APIPort)
	}
	if export, err := netip.ParseAddrPort(c.NFSListen); err == nil && int(export.Port()) == f.APIPort {
		return f, cluster, fmt.Errorf("nfs_csi: api_port %d is nfs_listen's port", f.APIPort)
	}
	f.Views = c.NFSViews
	if err := checkCSIViews(c, f); err != nil {
		return f, cluster, err
	}
	if err := outside(c, "nfs_csi: dir", f.Dir, true); err != nil {
		return f, cluster, err
	}
	for _, key := range []struct{ field, name string }{{"api_cert", f.APICert}, {"api_key", f.APIKey}, {"api_client_ca", f.APIClientCA}, {"etcd_ca", f.EtcdCA}, {"etcd_cert", f.EtcdCert}, {"etcd_key", f.EtcdKey}} {
		if err := outside(c, "nfs_csi: "+key.field, key.name, false); err != nil {
			return f, cluster, err
		}
	}
	return f, csirecord.ID(id), nil
}

// checkFiles is checkPrivateKeyFile's rule for the two keys. The certificates may
// be read by anyone but written only by root or the daemon's user: who can change
// api_client_ca can issue the worker's identity.
func (f csiFile) checkFiles() error {
	var err error
	for _, x := range []struct {
		field, name string
		private     bool
	}{{"api_key", f.APIKey, true}, {"etcd_key", f.EtcdKey, true}, {"api_cert", f.APICert, false}, {"api_client_ca", f.APIClientCA, false}, {"etcd_ca", f.EtcdCA, false}, {"etcd_cert", f.EtcdCert, false}} {
		err = errors.Join(err, csiFileMode(x.field, x.name, x.private))
	}
	return err
}

func csiFileMode(field, name string, private bool) error {
	var st unix.Stat_t
	if err := unix.Lstat(name, &st); err != nil {
		return fmt.Errorf("nfs_csi: %s: %w", field, err)
	}
	regular, own := st.Mode&unix.S_IFMT == unix.S_IFREG, st.Uid == uint32(os.Geteuid())
	switch {
	case private && (!regular || !own || st.Mode&0o077 != 0):
		return fmt.Errorf("nfs_csi: %s must be a regular file owned by the daemon uid with no group or other access: %s", field, name)
	case !regular || !own && st.Uid != 0 || st.Mode&0o022 != 0:
		return fmt.Errorf("nfs_csi: %s must be a regular file owned by root or the daemon uid and written by nobody else: %s", field, name)
	}
	return nil
}

// runNFSCSIInit makes the directory with the first, empty record file. It is a
// separate step, and refuses an existing directory: lost records may still have
// mounts and a claim, so nothing ever recreates them unasked. It writes no claim.
func runNFSCSIInit(ctx context.Context, args []string, stderr io.Writer) error {
	f := flag.NewFlagSet("nfs-csi-init", flag.ContinueOnError)
	f.SetOutput(stderr)
	name := f.String("config", "", "private version 1 JSON configuration file")
	validation := f.Bool("disposable-validation", false, "explicit disposable validation")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *name == "" || !*validation || f.NArg() != 0 {
		return errors.New("nfs-csi-init requires --config FILE --disposable-validation and no positional arguments")
	}
	c, err := loadConfig(ctx, *name)
	if err != nil {
		return err
	}
	if c.NFSCSI == "" {
		return errors.New("nfs-csi-init requires nfs_csi")
	}
	file, cluster, err := loadCSI(c)
	if err != nil {
		return err
	}
	store, err := freshID()
	if err != nil {
		return err
	}
	records := filepath.Join(file.Dir, "records")
	for _, dir := range []string{file.Dir, records} {
		if err := createPrivate(dir); err != nil {
			return err
		}
	}
	fs, err := vfs.NewOS(ctx, records)
	if err != nil {
		return err
	}
	return errors.Join(csirecord.Create(ctx, fs, cluster, csirecord.ID(store), file.Worker), fs.Close())
}

// csiHost is what one lifetime opens for publication, besides the export.
type csiHost struct {
	file    csiFile
	cluster csirecord.ID
	dir     *os.File // holds the lock
	stop    csihostapi.Stop
	fs      *vfs.OS
	claims  csirecord.ClaimStore
	records *csirecord.Store
	// launches and boots are nil without guest_vm.
	launches csihost.Launches
	boots    *csihost.Boots
	// closers run in reverse order.
	closers []func() error
	// retained: the front end's domain is open, so nothing here is given up.
	retained bool
}

// openCSI opens the records under the directory's lock. It listens nowhere.
func openCSI(ctx context.Context, c Config) (_ *csiHost, err error) {
	h := &csiHost{}
	if h.file, h.cluster, err = loadCSI(c); err != nil {
		return nil, err
	}
	if h.launches, err = h.file.observer(c); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, h.close())
		}
	}()
	records := filepath.Join(h.file.Dir, "records")
	for _, dir := range []string{h.file.Dir, records} {
		if err := privateDir(dir); err != nil {
			return nil, fmt.Errorf("nfs_csi: %w (nfs-csi-init creates it)", err)
		}
	}
	if h.dir, err = os.Open(h.file.Dir); err != nil {
		return nil, err
	}
	h.closers = append(h.closers, h.dir.Close)
	if err := unix.Flock(int(h.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("nfs_csi: another daemon uses %s: %w", h.file.Dir, err)
	}
	if err := h.file.checkFiles(); err != nil {
		return nil, err
	}
	h.stop = readStop(h.file.Dir)
	return h, h.openRecords(ctx, records)
}

// openRecords opens the record store under a fresh incarnation, and the claim store. It
// writes the record file, so the caller holds the lock on the nfs_csi directory. After an
// error the caller closes h.
func (h *csiHost) openRecords(ctx context.Context, records string) (err error) {
	if h.fs, err = vfs.NewOS(ctx, records); err != nil {
		return err
	}
	h.closers = append(h.closers, h.fs.Close)
	var closeClaims func() error
	if h.claims, closeClaims, err = openCSIClaims(ctx, h.file, h.cluster); err != nil {
		return err
	}
	h.closers = append(h.closers, closeClaims)
	if h.file.SharedReaders {
		h.claims = csirecord.SharedReaders(h.claims)
	}
	incarnation, err := freshID()
	if err != nil {
		return err
	}
	h.records, err = csirecord.Open(ctx, h.fs, h.claims, csirecord.ID(incarnation))
	return err
}

// stopped takes the outcome of the front end's end: err, and whether its domain is
// closed. served says that it ever listened. An open domain may still answer, so
// the records' lock stays held as long as this process lives, and the stop file
// says killed.
func (h *csiHost) stopped(err error, closed, served bool) error {
	h.retained = !closed
	if err == nil && closed && served {
		err = writeStop(h.file.Dir, csihostapi.StopClean)
	}
	return err
}

func (h *csiHost) close() error {
	if h.retained {
		return nil
	}
	var err error
	for i := len(h.closers) - 1; i >= 0; i-- {
		err = errors.Join(err, h.closers[i]())
	}
	h.closers = nil
	return err
}

// apiConfig is the host API's configuration with everything but the backend.
func (h *csiHost) apiConfig(n *nfsSettings, volume fsapi.UUID, logger *slog.Logger) (csihostapi.Config, *secevent.Sink, error) {
	var none csihostapi.Config
	cert, err := tls.LoadX509KeyPair(h.file.APICert, h.file.APIKey)
	if err != nil {
		return none, nil, fmt.Errorf("nfs_csi: api certificate: %w", err)
	}
	raw, err := os.ReadFile(h.file.APIClientCA)
	if err != nil {
		return none, nil, fmt.Errorf("nfs_csi: %w", err)
	}
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return none, nil, errors.New("nfs_csi: api_client_ca must hold exactly one PEM certificate")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return none, nil, fmt.Errorf("nfs_csi: api_client_ca: %w", err)
	}
	// The API's own sink: a caller without a certificate must not use up the
	// budget of another producer's events.
	sink, err := secevent.NewSink(secevent.Config{Capacity: 256, Burst: 64, Interval: time.Minute})
	if err != nil {
		return none, nil, err
	}
	var views []csihostapi.View
	for _, v := range h.file.views() {
		views = append(views, csihostapi.View{Volume: csirecord.ID(volume), Name: v.View, ReadOnly: v.ReadOnly})
	}
	return csihostapi.Config{Cluster: h.cluster, Worker: h.file.Worker, Listen: netip.AddrPortFrom(n.listen.Addr(), uint16(h.file.APIPort)), Client: n.client,
		Certificate: cert, ClientCA: ca, Views: views,
		SecurityEvents: sink.Record, Log: slog.New(limitLog(logger.Handler(), 10, time.Minute))}, sink, nil
}

// closureDigest names the closure authority of a single-node volume: it has no
// vector, so the volume's own generation and configuration stand for it.
func closureDigest(v volumeIdentity) string {
	sum := sha256.Sum256([]byte("homelabfs.csi-closure/1 single-node " + v.VolumeID + " " + v.Generation + " " + v.Configuration))
	return hex.EncodeToString(sum[:])
}

func serviceHealth(s *fsservice.Service) func() csihost.Health {
	return func() csihost.Health {
		switch s.State() {
		case fsservice.Serving:
			return csihost.Serving
		case fsservice.Blocked:
			return csihost.Blocked
		}
		return csihost.Recovering
	}
}

// csiReady is nfs-serve's ready line with the host API's address and the directory
// whose lock this daemon holds.
type csiReady struct {
	nfsReady
	CSIListen string   `json:"csi_listen"`
	CSIDir    csiDirID `json:"csi_dir"`
	// TellsNoRestart says that a noRestart line follows if there is a reason for one.
	TellsNoRestart bool `json:"tells_no_restart,omitempty"`
	// Checked is the checkedDigest of what this daemon read; only with TellsNoRestart.
	Checked string `json:"checked,omitempty"`
	// ReadOnly says that the front end refuses every mutation.
	ReadOnly      bool `json:"read_only,omitempty"`
	SharedReaders bool `json:"shared_readers,omitempty"`
	// Views lists the primary and extra listeners only in multi-view mode.
	Views []csiView `json:"views,omitempty"`
}

// csiDirID tells one directory from another behind the same name.
type csiDirID struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

func dirID(dir *os.File) (csiDirID, error) {
	var st unix.Stat_t
	err := unix.Fstat(int(dir.Fd()), &st)
	return csiDirID{st.Dev, st.Ino}, err
}

// runNFSCSIServe is runNFSServe for a volume under CSI publication. The order at
// the end is: the API and the backend stop, then nfsLifetime.close, and only a
// closed domain is recorded as a clean stop. The records stay as they are, so
// the next lifetime readopts the stage.
func runNFSCSIServe(ctx context.Context, c Config, n *nfsSettings, output io.Writer, logger *slog.Logger) (retErr error) {
	sigs, stopSignals := nfsServeSignals()
	defer stopSignals()
	h, err := openCSI(ctx, c)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, h.close()) }()
	d := &csiServe{c: c, n: n, h: h, logger: logger, tell: newTeller(c)}
	if err := d.asChecked(); err != nil {
		return err
	}
	if err := d.openVolume(ctx); err != nil {
		return err
	}
	defer func() {
		err := d.closeExtras()
		closed := d.extrasQuiesced()
		err = errors.Join(err, d.l.closeDomains(closed))
		retErr = errors.Join(retErr, h.stopped(err, d.l.auth.Quiesced() && closed, d.served))
	}()
	if err := errors.Join(d.build(ctx), d.asChecked()); err != nil {
		return err
	}
	if err := d.listen(); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer func() { cancel(); running.Wait() }() // before l.close
	running.Go(func() { d.backend.Run(work) })
	running.Go(func() { serveHostAPI(work, d.hostAPI.ListenAndServe, logger) })
	running.Go(func() { reportEvents(work, d.sink, 10*time.Second, logger) })
	if err := d.announce(output); err != nil {
		return err
	}
	defer n.binary.start(ctx, takeOwnBinary, logger)()
	return d.wait(ctx, sigs)
}

// csiServe holds the parts of one runNFSCSIServe, which alone ends them. Its methods run
// once each, in the order below.
type csiServe struct {
	c      Config
	n      *nfsSettings
	h      *csiHost
	logger *slog.Logger
	tell   *teller // nil without nfs_restart_after_kill

	checked string // asChecked: the digest of what was read

	// openVolume
	l        *nfsLifetime
	policy   *fsservice.LocalReclamation // may be nil
	identity volumeIdentity
	info     fsservice.FrontendInfo

	// build
	records   csiDirID
	api       csihostapi.Config
	sink      *secevent.Sink
	gate      *csihost.Gate
	backend   *csihost.Host
	hostAPI   *csihostapi.Server
	extras    []extraView
	extraDone chan error

	// listen
	listener net.Listener
	served   bool // the export ever listened
}

// openVolume opens the volume, with a closed authority. After an error there is nothing
// to close.
func (d *csiServe) openVolume(ctx context.Context) error {
	local, err := openLocalWith(ctx, d.c, func(v volumeIdentity) (fsservice.Config, error) {
		d.identity = v
		fc, err := csiServiceConfig(v, d.n.budget)
		d.policy, _ = fc.Reclamation.(*fsservice.LocalReclamation)
		if d.tell != nil {
			fc.Blocking = func(reason string) { d.tell.no("the volume is blocked: " + reason) }
		}
		return fc, err
	})
	if err != nil {
		return err
	}
	d.l = &nfsLifetime{local: local, logger: d.logger, auth: nfsfront.NewAuthority()}
	d.info = local.service.FrontendInfo()
	return nil
}

// build makes the front end, the backend and the host API, and starts the admin socket.
// Nothing answers the guest or the node yet.
func (d *csiServe) build(ctx context.Context) (err error) {
	h, l := d.h, d.l
	if d.api, d.sink, err = h.apiConfig(d.n, d.info.Volume, d.logger); err != nil {
		return err
	}
	d.gate = &csihost.Gate{}
	front := nfsFrontConfig(l.local, d.n, l.auth)
	front.Claim = d.gate
	front.View = nfsfront.View{ReadOnly: h.file.ReadOnly}
	if d.records, err = dirID(h.dir); err != nil {
		return err
	}
	extra, err := d.extraFronts()
	if err != nil {
		return err
	}
	views, err := nfsfront.NewViewSet(append([]nfsfront.Config{front}, extra...)...)
	if err != nil {
		return err
	}
	if d.policy != nil {
		d.policy.SetReferences(views.Holds)
	}
	d.bindServers(views.Servers())
	if err := d.newBackend(ctx); err != nil {
		return err
	}
	d.api.Backend = d.backend
	if d.hostAPI, err = csihostapi.New(d.api); err != nil {
		return err
	}
	// The export admits a call only for a current claim (nfsfront.ClaimSource),
	// so the metrics (p15) must not call the volume serving without one.
	l.local.frontend = d.anyServing
	if h.launches != nil {
		l.local.guestRefused = d.backend.GuestRefused
	}
	l.admin, err = startAdmin(ctx, d.c, l.local, csiObservation(d.observe, l.local.service, d.backend, d.tell != nil), provisionHook(d.backend), endRefusedHook(d.backend))
	return err
}

func (d *csiServe) newBackend(ctx context.Context) (err error) {
	h, server := d.h, d.l.server
	if h.launches != nil {
		// Beside the records, whose directory is this daemon's and locked. A file that
		// cannot be used must not stop the export of running pods: its boots are unknown.
		if h.boots, err = csihost.OpenBoots(ctx, h.fs); err != nil {
			d.logger.Error("the guest boots of earlier lifetimes are unknown; after a guest reboot their stage blocks until an operator acts", "error", err)
		}
	}
	primary, err := d.viewBackend(h.file.View, server.ReadOnly(), d.gate, d.l.auth, server, d.n.listen)
	if err != nil {
		return err
	}
	backends := []*csihost.Backend{primary}
	for i := range d.extras {
		x := d.extras[i]
		b, err := d.viewBackend(x.file.View, x.server.ReadOnly(), x.gate, x.auth, x.server, x.listen)
		if err != nil {
			return err
		}
		backends = append(backends, b)
	}
	d.backend, err = csihost.NewHost(backends...)
	return err
}

// listen opens the export, which answers JUKEBOX until the backend has settled.
func (d *csiServe) listen() (err error) {
	if d.listener, err = net.Listen("tcp", d.n.listen.String()); err != nil {
		return err
	}
	// Durable before the first answer: whatever ends this lifetime other than
	// the clean close of runNFSCSIServe was a kill.
	if err := writeStop(d.h.file.Dir, csihostapi.StopKilled); err != nil {
		return errors.Join(err, d.listener.Close())
	}
	d.served = true
	l := d.l
	l.done = make(chan error, 1)
	l.listening.Store(true)
	go func() {
		err := l.server.Serve(d.listener)
		l.listening.Store(false)
		l.done <- err
	}()
	if len(d.extras) > 0 {
		d.extraDone = make(chan error, len(d.extras))
	}
	return d.listenExtra()
}

// announce writes the ready line, which the supervisor waits for.
func (d *csiServe) announce(output io.Writer) error {
	listen, client, api := d.listener.Addr().String(), d.n.client.String(), d.api.Listen.String()
	d.n.logUnpinnedReads(d.logger)
	d.l.local.logTrim(d.logger)
	d.logger.Info("disposable NFS front end ready under CSI publication", "listen", listen, "client", client, "volume", d.c.VolumeID, "view", d.h.file.View, "read_only", d.l.server.ReadOnly(), "csi_listen", api, "last_stop", string(d.h.stop), "guest_vm", d.h.file.GuestVM)
	return d.tell.ready(output, csiReady{nfsReady: nfsReady{Profile: validationName, Listen: listen, Client: client, VolumeID: d.info.Volume.String(),
		Generation: d.info.Generation.String(), LogicalBytes: d.n.budget.LogicalBytes, FailForGood: true, UnpinnedReads: d.n.unpinnedReads, Trim: d.c.Trim},
		CSIListen: api, CSIDir: d.records, Checked: d.checked, ReadOnly: d.l.server.ReadOnly(), SharedReaders: d.h.file.SharedReaders, Views: d.h.file.readyViews()})
}

// wait serves until ctx ends or the listener does.
func (d *csiServe) wait(ctx context.Context, sigs <-chan os.Signal) error {
	for {
		select {
		case <-ctx.Done():
			// First of all: whoever sent SIGTERM may send SIGKILL next, and wants no new daemon.
			d.tell.no("told to end")
			d.logger.Info("stopping NFS front end", "reason", ctx.Err())
			return nil
		case err := <-d.l.done:
			d.l.done = nil
			return fmt.Errorf("NFS listener: %w", err)
		case err := <-d.extraDone:
			return fmt.Errorf("NFS listener: %w", err)
		case sig := <-sigs:
			if sig == syscall.SIGUSR2 {
				d.logger.Warn("the drill hold does not exist under CSI publication; signal ignored", "signal", sig.String())
				continue
			}
			d.l.signal(ctx, sig, d.logger)
		}
	}
}

// csiObservation adds what the supervisor asks to the "nfs" observation. What the export
// answers is there only with nfs_restart_after_kill.
func csiObservation(nfs func(context.Context) (admin.NFS, error), service *fsservice.Service, backend *csihost.Host, answer bool) func(context.Context) (admin.NFS, error) {
	return func(ctx context.Context) (admin.NFS, error) {
		n, err := nfs(ctx)
		stage, _ := backend.ClaimIO()
		n.CSI = &admin.NFSCSI{OperationMS: service.OperationAge().Milliseconds(), ClaimIOStage: stage}
		if answer {
			st, failed := backend.Status(ctx, csirecord.ID{}, "")
			n.CSI.Answer = string(st.Answer)
			err = errors.Join(err, failed)
		}
		return n, err
	}
}

// serveHostAPI keeps the API listening. Its failure must not end the export,
// which running pods need. serve is the server's ListenAndServe: it returns at
// once when the address cannot be opened. A failure ends when a later run has
// lasted for csiSteady: an API that listens and then fails at once has not recovered.
func serveHostAPI(ctx context.Context, serve func(context.Context) error, logger *slog.Logger) {
	const op = "host API"
	faults := newFaultLog(time.Now, func(_ string, _ fsapi.UUID, err error, suppressed int) {
		if err == nil {
			logger.Info("CSI host API listens again", "suppressed_before", suppressed)
			return
		}
		logger.Error("CSI host API does not listen; trying again", suppressedAttr([]any{"error", err.Error()}, suppressed)...)
	})
	for ctx.Err() == nil {
		reported := make(chan struct{})
		steady := time.AfterFunc(csiSteady, func() {
			faults.report(op, fsapi.UUID{}, nil)
			close(reported)
		})
		err := serve(ctx)
		if !steady.Stop() {
			<-reported // before the failure of the same run
		}
		if ctx.Err() != nil {
			return
		}
		faults.report(op, fsapi.UUID{}, err)
		select {
		case <-ctx.Done():
		case <-time.After(csiRetry):
		}
	}
}

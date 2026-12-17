//go:build linux || freebsd

package controlledruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"golang.org/x/sys/unix"
)

const physicalContract = "homelabfs-stop-adoption/1"

//go:embed probe/installed.py
var installedProbe string

// GuestObserver pins the operator's trusted guest-root channel and installed
// artifact manifest. Observe executes the fixed read-only probe, never accepts
// a caller's claimed observation. The manifest describes every loaded module.
type GuestObserver struct {
	SSH, KnownHosts, Identity             string
	SSHHash, KnownHostsHash, ManifestHash [32]byte
	Host                                  string
}

type kernelAdmission struct {
	Version          string                          `json:"version"`
	BootID           string                          `json:"boot_id"`
	ProviderNonce    string                          `json:"provider_nonce"`
	PhysicalContract string                          `json:"physical_contract"`
	Protocols        map[string]guestbridge.Protocol `json:"domain_protocols"`
	Domains          []guestbridge.Context           `json:"domains"`
	Observations     []kernelDomainObservation       `json:"observations"`
}
type kernelDomainObservation struct {
	Scope               guestbridge.Context           `json:"scope"`
	Revision            uint64                        `json:"revision"`
	Fence               uint64                        `json:"fence"`
	Phase               string                        `json:"phase"`
	EventHash           string                        `json:"event_hash"`
	AcknowledgementHash string                        `json:"acknowledgement_hash"`
	Terminal            *guestbridge.TerminalSnapshot `json:"terminal,omitempty"`
}

type installedObservation struct {
	Version       string            `json:"version"`
	ManifestHash  string            `json:"manifest_hash"`
	BootID        string            `json:"boot_id"`
	KernelBuildID string            `json:"kernel_build_id"`
	Modules       map[string]string `json:"modules"`
	ABI           string            `json:"abi"`
	Admission     kernelAdmission   `json:"admission"`
}

// Admission owns one immutable admitted boot/provider/domain inventory. Refresh
// requires the same complete observation; change or uncertainty fences it. The
// protected file is evidence only: reopening cannot restore live authority.
//
// Two locks keep the guest probe (an SSH round trip of up to ten seconds) off
// the admission path. mu guards the state below and is only ever held for
// in-memory work: check, checkACK, Facts.admission and every QUERY/CALL
// admission take it, so it is never held across a probe. refreshMu serializes
// whole refreshes (probe plus commit) so that observations commit in the order
// they were taken; advance rejects a revision/fence regression, and two
// overlapping probes committing out of order would otherwise fence a healthy
// guest. Lock order is refreshMu, then mu, then the supervisor's mu.
type Admission struct {
	refreshMu  sync.Mutex
	mu         sync.Mutex
	supervisor *Supervisor
	observer   GuestObserver
	installed  installedObservation
	endpoint   guestbridge.Endpoint
	process    fsapi.UUID
	// refreshed is when installed was committed (the 5 s reuse and 15 s
	// freshness bounds); observedAt is when the probe that produced it started.
	// A refresh request coalesces onto a committed probe that started no
	// earlier than the request needs, never onto an older one.
	refreshed  time.Time
	observedAt time.Time
	fenced     bool
	stopped    map[string]uint64
	// probeRetries counts refreshes recovered by the single probe retry
	// (task cy4) and lastProbeRetry is the latest one's first-failure class;
	// lifecycle OBSERVE evidence reports both.
	probeRetries   uint64
	lastProbeRetry string
	// probes counts the phase probes refreshSince ran (a retry inside one
	// counts once) and probeTime their total duration, both guarded by mu,
	// for the lifecycle OBSERVE evidence (diagnostics only, task c45).
	probes    uint64
	probeTime time.Duration
	// channel, when set (RuntimeConfig.ObserverChannel, task r45), carries
	// every phase probe over one persistent authenticated observer channel
	// instead of a new SSH command per probe; nil runs the one-shot probe.
	// Fencing closes it for good.
	channel *observerChannel
	// probe is a private test seam for the guest observation; nil (every
	// runtime constructor) runs the pinned observer's phase probe.
	probe func(context.Context) (installedObservation, error)
	// now is a private test seam for the reuse and freshness clock after
	// construction; nil (every runtime constructor) reads the wall clock. The
	// recall workload model drives it on modelled time, so a loaded test host
	// cannot change which requests reuse an observation (i84).
	now func() time.Time
	// pause is a private test seam for the pause before a probe retry; nil
	// (every runtime constructor) sleeps on a timer, honouring ctx.
	pause func(context.Context, time.Duration) error
	// wall is a private test seam for the wall clock the retry compares ctx's
	// deadline against; nil (every runtime constructor) reads time.Now. It is
	// separate from now, which may run on modelled time.
	wall func() time.Time
}

// clock is the time the reuse and freshness rules compare against.
func (a *Admission) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// ObserveAdmission measures an actual running guest through the pinned SSH
// executable/known-host channel, then protects its exact binding to the live
// supervisor exporter and endpoint. Missing kernel sysfs support refuses.
func ObserveAdmission(ctx context.Context, s *Supervisor, observer GuestObserver, domains []guestbridge.Context) (*Admission, error) {
	if s == nil || len(domains) == 0 || len(domains) > 64 {
		return nil, fsapi.Invalid
	}
	s.mu.Lock()
	if err := s.checkLive(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	endpoint, process := s.record.Endpoint, s.record.ProcessID
	s.mu.Unlock()
	started := time.Now()
	observed, err := observer.observe(ctx)
	if err != nil {
		return nil, err
	}
	a := &Admission{supervisor: s, observer: observer, endpoint: endpoint, process: process, stopped: map[string]uint64{}}
	if err = a.accept(observed, domains); err != nil {
		return nil, err
	}
	for _, state := range observed.Admission.Observations {
		if state.Phase != "LIVE" || state.Revision != 1 || state.Fence != 1 {
			return nil, fsapi.Unavailable
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record.Endpoint != endpoint || s.record.ProcessID != process || s.checkLive() != nil {
		return nil, fsapi.Stale
	}
	raw, err := json.Marshal(struct {
		Endpoint    guestbridge.Endpoint
		Process     fsapi.UUID
		Observation installedObservation
	}{endpoint, process, observed})
	if err != nil {
		return nil, err
	}
	f, err := ownedFile(s.directory, "guest-admission.json", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = s.directory.Sync()
	}
	if err != nil {
		return nil, err
	}
	a.installed, a.refreshed, a.observedAt = observed, time.Now(), started
	return a, nil
}

// Refresh performs read-only guest I/O before entering any controller or service
// lock. A changed boot, module, inventory or native owner permanently fences it;
// no time limit or disconnect retires its protected obligations. On success the
// installed observation comes from a probe that started after this call: its
// own, or one that another caller started later and committed first (both
// measure the guest after the call began).
func (a *Admission) Refresh(ctx context.Context) error {
	return a.refreshSince(ctx, a.clock())
}

// refreshIfOlder is the ordinary-request reuse rule: an observation committed
// less than maxAge ago is reused, otherwise it refreshes. While another probe is
// in flight it waits for that probe instead of starting a second SSH session,
// because a probe that started within maxAge satisfies the same bound. The two
// paths use different age bases on purpose: the fast path keeps the historical
// commit-time (refreshed) rule that check's 15 s limit also uses, while the
// slow path's coalescing compares probe start times (observedAt), because only
// a probe's start says when the guest was measured.
func (a *Admission) refreshIfOlder(ctx context.Context, maxAge time.Duration) error {
	a.mu.Lock()
	fresh := a.clock().Sub(a.refreshed) < maxAge
	a.mu.Unlock()
	if fresh {
		return nil
	}
	return a.refreshSince(ctx, a.clock().Add(-maxAge))
}

// refreshSince ensures the installed observation comes from a probe that
// started at or after notBefore. It snapshots under mu, runs the probe with no
// admission lock held (only refreshMu, which QUERY/CALL admission checks never
// take), then revalidates and commits under mu. refreshMu makes snapshot, probe
// and commit one ordered step, so commit compares against exactly the
// observation the snapshot saw.
//
// A probe that failed without completing an observation (SSH, TIMEOUT, START
// or UNSTABLE) is run once more after probeRetryPause, still under refreshMu,
// when ctx allows it; only the second result reaches commit (phaseProbe and
// probe_retry.go state the rule and its timing budget, task cy4).
//
// A retry that commits is counted in probeRetries, with its first failure's
// class in lastProbeRetry, for the lifecycle OBSERVE evidence. Every probe
// run, committed or not, is counted in probes with its duration in
// probeTime (task c45). The request's guestbridge.RequestTiming, when ctx
// carries one, also gets the probe count and the refreshMu wait.
//
// Waiting for refreshMu is not cancellable: a caller queued behind an
// in-flight refresh waits for it, up to about 22.2 s behind a refresh with a
// long or no deadline (probe_retry.go states the budget). If ctx expired
// meanwhile, the caller returns ctx's error without probing; a probe started
// on a dead context would fail and its commit would fence a healthy guest.
func (a *Admission) refreshSince(ctx context.Context, notBefore time.Time) error {
	timing, waiting := guestbridge.RequestTimingOf(ctx), time.Now()
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()
	if timing != nil { // diagnostics only (task c45)
		timing.RefreshWait += time.Since(waiting)
	}
	a.mu.Lock()
	fenced, covered := a.fenced, !a.observedAt.Before(notBefore)
	a.mu.Unlock()
	if fenced {
		return fsapi.Unavailable
	}
	if covered {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	began := time.Now()
	started, observed, retried, err := a.phaseProbe(ctx)
	took := time.Since(began)
	if timing != nil {
		timing.Probes++
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.probes++
	a.probeTime += took
	if err = a.commit(observed, err, started); err == nil && retried != "" {
		a.probeRetries++
		a.lastProbeRetry = retried
	}
	return err
}

// runPhaseProbe runs the guest phase observation; no admission lock is held.
func (a *Admission) runPhaseProbe(ctx context.Context) (installedObservation, error) {
	if a.probe != nil {
		return a.probe(ctx)
	}
	if a.channel != nil {
		return a.channel.observe(ctx)
	}
	return a.observer.observePhase(ctx)
}

// commit validates one probe result against the installed observation and
// installs it; mu is held. Any failure, identity change, high-water regression
// or native change fences the admission permanently. The result is the final
// one of a refresh: when phaseProbe retried, it is the retry's observation or
// its error (a GuestProbeError with Attempt 2), never the first failure, and a
// retried observation passes exactly the same checks.
func (a *Admission) commit(observed installedObservation, err error, started time.Time) error {
	if a.fenced {
		return fsapi.Unavailable
	}
	if err == nil {
		err = a.accept(observed, a.installed.Admission.Domains)
	}
	oldIdentity, newIdentity := a.installed, observed
	oldIdentity.Admission.Observations, newIdentity.Admission.Observations = nil, nil
	if err != nil || !sameJSON(newIdentity, oldIdentity) {
		a.fence()
		if err != nil {
			return err
		}
		return fsapi.Stale
	}
	if err = a.advance(observed); err != nil {
		a.fence()
		return err
	}
	if err = a.native(); err != nil {
		a.fence()
		return err
	}
	a.installed, a.refreshed, a.observedAt = observed, a.clock(), started
	return nil
}

// fence fences the admission permanently and ends its observer channel, if
// any; mu is held. commit runs after the probe returned (both under
// refreshMu), so the channel is idle here.
func (a *Admission) fence() {
	a.fenced = true
	if a.channel != nil {
		a.channel.close()
	}
}

// measuredACK reports whether the installed observation, from a probe that
// started less than maxAge ago, already records ack as scope's published
// acknowledgement. Why that record still proves the acknowledged phase:
//   - the kernel publishes a phase record (with the exact ACK payload hash)
//     only after completing that phase's physical duties, before sending it;
//   - the ACK bytes bind session, scope, recall, sequence and phase, so the
//     record cannot stand for another phase or recall;
//   - per-domain phases are monotone within a revision (advance enforces the
//     revision/fence high-water), so the completed duties are not undone; a
//     later phase only means the guest went further. The guest can move on
//     without a new host event in one case: after the host ACCEPTED an
//     INSTALLED_DRAIN ACK its drain worker (patch 0004 hfs_mmap_drained)
//     advances to DRAINED under the same INSTALL_DRAIN event. That worker is
//     queued only after ACCEPTED, so it cannot advance past an ACK the host
//     has not accepted yet.
//
// It is not everything a new probe would show. A fresh probe would also
// catch a reboot (boot ID), a module/provider-nonce/inventory change or a
// fenced guest; with reuse an ACK can be accepted up to maxAge after its
// probe started even if the guest changed in between. That is the same
// window ordinary requests already accept; the native endpoint is still
// checked on every callback. checkACK still checks fence, phase and event
// hash under mu. A miss (the usual case for an ACK's first send) needs a
// probe.
func (a *Admission) measuredACK(scope guestbridge.Context, ack []byte, maxAge time.Duration) bool {
	hash := hashBytes(ack)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fenced || a.clock().Sub(a.observedAt) >= maxAge {
		return false
	}
	for _, observation := range a.installed.Admission.Observations {
		if observation.Scope == scope && observation.Phase != "LIVE" && observation.AcknowledgementHash == hash {
			return true
		}
	}
	return false
}

func (o GuestObserver) observe(ctx context.Context) (installedObservation, error) {
	return o.runProbe(ctx, "")
}
func (o GuestObserver) observePhase(ctx context.Context) (installedObservation, error) {
	return o.runProbe(ctx, " phase")
}

// runProbe executes the embedded probe through the pinned SSH channel and
// decodes its closed observation. A failed run returns a
// guestbridge.GuestProbeError carrying the exit status, a bounded stderr
// excerpt and a closed reason (probeFailure).
func (o GuestObserver) runProbe(ctx context.Context, phaseArgument string) (installedObservation, error) {
	var result installedObservation
	if !validSSHHost(o.Host) || o.ManifestHash == ([32]byte{}) || !filepath.IsAbs(o.Identity) {
		return result, fsapi.Invalid
	}
	if _, err := checkDescriptorExec(); err != nil {
		return result, err
	}
	ssh, err := pinnedRead(o.SSH, o.SSHHash, 64<<20, false)
	if err != nil {
		return result, err
	}
	defer func() { _ = ssh.Close() }()
	stage, err := o.stagePinnedInputs()
	if err != nil {
		return result, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	output, err := o.execProbe(ctx, ssh, stage, phaseArgument)
	if err != nil {
		return result, err
	}
	if err = strictJSON(output, &result); err != nil {
		return result, err
	}
	if result.ManifestHash != hex.EncodeToString(o.ManifestHash[:]) {
		return result, fsapi.Permission
	}
	return result, nil
}

// stagePinnedInputs copies the pinned known-hosts and identity bytes into one
// private bounded run directory and returns it; the caller removes it.
// OpenSSH closes inherited descriptors during startup, so /dev/fd paths would
// silently stop pinning after closefrom().
func (o GuestObserver) stagePinnedInputs() (string, error) {
	hosts, err := pinnedRead(o.KnownHosts, o.KnownHostsHash, 1<<20, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = hosts.Close() }()
	key, err := os.OpenFile(o.Identity, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = key.Close() }()
	if err = checkOwned(key, false); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp("/tmp", "hfs-observe-")
	if err != nil {
		return "", err
	}
	for name, source := range map[string]*os.File{"known_hosts": hosts, "identity": key} {
		data, err := io.ReadAll(io.LimitReader(source, (1<<20)+1))
		if err == nil && len(data) > 1<<20 {
			err = fsapi.NoSpace
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(stage, name), data, 0600)
		}
		if err != nil {
			_ = os.RemoveAll(stage)
			return "", err
		}
	}
	return stage, nil
}

// execProbe runs the probe over the pinned ssh descriptor within its own
// ten-second bound and returns its bounded stdout. Only the stderr tail is
// kept, for the failure's excerpt.
//
// Keepalive (task 825, r35 pre-mortem PM-8, the R33-1 class): OpenSSH
// survives a server silence shorter than ServerAliveInterval *
// ServerAliveCountMax and declares the server lost at interval * (count + 1).
// 5 s x 2 survives any pause under the 10 s bound (the old 2 s x 2 dropped a
// 4 to 6 s pause as SSH and spent the retry's budget); a probe that pauses
// longer ends at the bound as TIMEOUT, before the keepalive's 15 s.
func (o GuestObserver) execProbe(ctx context.Context, ssh *os.File, stage, phaseArgument string) ([]byte, error) {
	args := append(sshProbeOptions(stage), "--", "root@"+o.Host, "python3 -I -c '"+strings.ReplaceAll(installedProbe, "'", "'\\''")+"'"+phaseArgument)
	bounded, cancel := context.WithTimeout(ctx, phaseProbeTimeout)
	defer cancel()
	command := exec.CommandContext(bounded, "/dev/fd/3", args...)
	command.ExtraFiles = []*os.File{ssh}
	command.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	command.WaitDelay = time.Second
	var output boundedProbeOutput
	var stderr probeStderrTail
	command.Stdout, command.Stderr = &output, &stderr
	if err := command.Run(); err != nil {
		return nil, probeFailure(err, bounded.Err() != nil, stderr.Bytes())
	}
	return output.Bytes(), nil
}

// sshProbeOptions are the pinned ssh options of every observer session, the
// one-shot probe's and the persistent channel's: no configuration file, batch
// mode, strict host-key checking against the staged pinned known-hosts copy
// only, the staged identity only, and no forwarding.
func sshProbeOptions(stage string) []string {
	return []string{"-F", "/dev/null", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oGlobalKnownHostsFile=/dev/null", "-oUserKnownHostsFile=" + filepath.Join(stage, "known_hosts"), "-oIdentitiesOnly=yes", "-oIdentityFile=" + filepath.Join(stage, "identity"), "-oConnectTimeout=5", "-oServerAliveInterval=5", "-oServerAliveCountMax=2", "-oClearAllForwardings=yes"}
}

type boundedProbeOutput struct{ bytes.Buffer }

func (b *boundedProbeOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 256<<10 {
		return 0, fsapi.NoSpace
	}
	return b.Buffer.Write(p)
}

func (a *Admission) accept(o installedObservation, domains []guestbridge.Context) error {
	if o.Version != "homelabfs-installed-observation/1" || o.Admission.Version != "homelabfs-kernel-admission/1" || o.ABI != physicalContract || o.Admission.PhysicalContract != physicalContract || o.BootID != o.Admission.BootID || !validUUIDString(o.BootID) || !validUUIDString(o.Admission.ProviderNonce) || !validBuildID(o.KernelBuildID) || len(o.Modules) > 256 || len(domains) != len(o.Admission.Domains) || len(domains) != len(o.Admission.Observations) || len(domains) != len(o.Admission.Protocols) {
		return fsapi.Permission
	}
	for _, id := range o.Modules {
		if !validBuildID(id) {
			return fsapi.Permission
		}
	}
	seen := map[string]bool{}
	for _, scope := range o.Admission.Domains {
		if !runtimeProtocol(o.Admission.Protocols[scope.Session]) || seen[scope.Session] || scope.GuestBoot != o.BootID || scope.FuseSession != a.endpoint.FuseSession || scope.ExporterIncarnation != a.process.String() {
			return fsapi.Permission
		}
		found := false
		for _, expected := range domains {
			if expected == scope {
				found = true
			}
		}
		if !found {
			return fsapi.Permission
		}
		seen[scope.Session] = true
	}
	seen = map[string]bool{}
	for _, observation := range o.Admission.Observations {
		if seen[observation.Scope.Session] || observation.Revision == 0 || observation.Fence == 0 {
			return fsapi.Permission
		}
		found := false
		for _, scope := range domains {
			if observation.Scope == scope {
				found = true
			}
		}
		if !found {
			return fsapi.Permission
		}
		if observation.Terminal != nil {
			protocol := o.Admission.Protocols[observation.Scope.Session]
			if protocol != guestbridge.TerminalProtocol() || observation.Terminal.Validate() != nil || observation.Terminal.Scope != observation.Scope || observation.Terminal.Revision != observation.Revision || (observation.Phase != "TERMINAL_PENDING" && observation.Phase != "TERMINAL_RETIRED") {
				return fsapi.Permission
			}
		} else if observation.Phase == "TERMINAL_PENDING" || observation.Phase == "TERMINAL_RETIRED" {
			return fsapi.Permission
		}
		switch observation.Phase {
		case "TERMINAL_PENDING", "TERMINAL_RETIRED":
			if (observation.EventHash == "") != (observation.AcknowledgementHash == "") {
				return fsapi.Permission
			}
		case "LIVE":
			if observation.EventHash != "" || observation.AcknowledgementHash != "" {
				return fsapi.Permission
			}
		case "STOPPED", "INSTALLED_DRAIN", "DRAINED", "INSTALLED_FINAL", "REOPENED":
			if len(observation.EventHash) != 64 || len(observation.AcknowledgementHash) != 64 || !isHex(observation.EventHash) || !isHex(observation.AcknowledgementHash) {
				return fsapi.Permission
			}
		default:
			return fsapi.Permission
		}
		seen[observation.Scope.Session] = true
	}
	return nil
}

func (a *Admission) native() error {
	s := a.supervisor
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record.Endpoint != a.endpoint || s.record.ProcessID != a.process {
		return fsapi.Stale
	}
	return s.checkLive()
}

func (a *Admission) check(scope guestbridge.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fenced || a.clock().Sub(a.refreshed) > 15*time.Second {
		return fsapi.Unavailable
	}
	if err := a.native(); err != nil {
		return err
	}
	for _, enrolled := range a.installed.Admission.Domains {
		if enrolled == scope {
			return nil
		}
	}
	return fsapi.Permission
}

func pinnedRead(path string, want [32]byte, maximum int64, private bool) (*os.File, error) {
	if !filepath.IsAbs(path) || want == ([32]byte{}) {
		return nil, fsapi.Invalid
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat()
	if err == nil && (!stat.Mode().IsRegular() || stat.Mode().Perm()&0022 != 0 || stat.Size() > maximum) {
		err = fsapi.Permission
	}
	if err == nil && private {
		err = checkOwned(f, false)
	}
	if err == nil {
		h := sha256.New()
		_, err = io.Copy(h, io.LimitReader(f, maximum+1))
		if err == nil && !bytes.Equal(h.Sum(nil), want[:]) {
			err = fsapi.Permission
		}
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func strictJSON(raw []byte, into any) error {
	if _, err := guestbridge.Canonical(raw); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	return nil
}

func validSSHHost(host string) bool {
	return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`).MatchString(host)
}
func validBuildID(id string) bool {
	return len(id) >= 16 && len(id) <= 128 && len(id)%2 == 0 && isHex(id)
}
func isHex(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && hex.EncodeToString(b) == id
}
func validUUIDString(s string) bool { _, err := fsapi.ParseUUID(s); return err == nil }
func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// advance retains a bounded high-water for each original domain. A measured
// old-revision reopen cannot validate universal unadopted exclusion.
func (a *Admission) advance(next installedObservation) error {
	for _, state := range next.Admission.Observations {
		var prior kernelDomainObservation
		for _, old := range a.installed.Admission.Observations {
			if old.Scope == state.Scope {
				prior = old
			}
		}
		if prior.Terminal != nil {
			if state.Terminal == nil || !sameJSON(prior.Terminal, state.Terminal) || state.Phase != "TERMINAL_PENDING" && state.Phase != "TERMINAL_RETIRED" || prior.Phase == "TERMINAL_RETIRED" && state.Phase != "TERMINAL_RETIRED" {
				return fsapi.Stale
			}
		}
		if prior.Revision == 0 || state.Revision < prior.Revision || state.Fence < prior.Fence {
			return fsapi.Stale
		}
		stopped := a.stopped[state.Scope.Session]
		if state.Phase == "STOPPED" {
			if a.stopped == nil {
				a.stopped = map[string]uint64{}
			}
			a.stopped[state.Scope.Session] = state.Revision
		}
		if state.Phase == "REOPENED" && (stopped == 0 || state.Revision <= stopped) {
			return fsapi.Stale
		}
		if state.Phase == "LIVE" && stopped != 0 && state.Revision <= stopped {
			return fsapi.Stale
		}
	}
	return nil
}

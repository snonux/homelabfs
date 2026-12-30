package labrunner

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LivePlan binds separately deployed smoke resources and the adapter protocol.
// Adapters are pinned local executables, not arbitrary command strings.
type LivePlan struct {
	Driver             string        `json:"driver"`
	Adapter            string        `json:"adapter"`
	Probe              string        `json:"probe"`
	Candidate          string        `json:"candidate"`
	KnownHosts         string        `json:"known_hosts"`
	Stage1Plan         string        `json:"stage1_plan"`
	Stage1Evidence     string        `json:"stage1_evidence"`
	DeploymentEvidence string        `json:"deployment_evidence"`
	Volumes            []SmokeVolume `json:"volumes"`
	MaxOperations      int           `json:"max_operations"`
	UID                int           `json:"uid"`
	GID                int           `json:"gid"`
	DeniedUID          int           `json:"denied_uid"`
	// GuestWrites switches on the steps in which the probe writes (L02 to L06, L09). Without
	// it the adapter refuses them. Left out, it changes no plan's hash.
	GuestWrites bool `json:"guest_writes,omitempty"`
	// FailedRun switches on L10 after a failed run, which unmounts, stops the daemon and keeps
	// the volume. Without it the adapter refuses that. Left out, it changes no plan's hash.
	FailedRun bool `json:"failed_run,omitempty"`
	// DaemonFacts lets the adapter hold what the daemon says of its use and its host to the
	// plan and to what it said after create (docs/Live-smoke-tests.md). With it a clean L10
	// can pass, and then it removes the volume. It needs FailedRun: a clean L10 that refuses
	// leaves mount and daemon to the preservation.
	DaemonFacts bool `json:"daemon_facts,omitempty"`
	// MinFreeBytes is what the owner's file system must still have free at the end of the run, and
	// with a formation that of each node.
	// With DaemonFacts and without this no health of the host is proven.
	MinFreeBytes int64 `json:"min_free_bytes,omitempty"`
	// ReplicaInspect switches on L07 and L08, which ask every replica of a volume what it has
	// (docs/Live-smoke-tests.md, "How the adapter asks"). Without it the adapter refuses them.
	// It needs ReplicaSSH in every volume. Left out, both change no plan's hash.
	ReplicaInspect bool `json:"replica_inspect,omitempty"`
}

// SmokeVolume describes one local-primary dedicated volume and its guest mount.
// HostDir is the run-owned directory of the serving daemon on the host; nothing
// is mounted there. Export is the path the guest mounts from NFSServer, always "/".
type SmokeVolume struct {
	ID         string   `json:"id"`
	Guest      string   `json:"guest"`
	Owner      string   `json:"owner"`
	Epoch      uint64   `json:"epoch"`
	Replicas   []string `json:"replicas"`
	GuestMount string   `json:"guest_mount"`
	HostDir    string   `json:"host_dir"`
	Export     string   `json:"export"`
	NFSServer  string   `json:"nfs_server"`
	NFSPort    int      `json:"nfs_port"`
	// NFSClient is the one address of the guest from which the daemon takes calls.
	NFSClient string `json:"nfs_client"`
	// MaxBytes is the daemon's logical budget (nfs_logical_bytes).
	MaxBytes int64 `json:"max_bytes"`
	// GuestSSH and HostSSH are how the adapter reaches Guest and Owner.
	GuestSSH SmokeSSH `json:"guest_ssh"`
	HostSSH  SmokeSSH `json:"host_ssh"`
	// ReplicaSSH is how the adapter reaches each of Replicas, in their order, the owner too.
	// Only with live.replica_inspect.
	ReplicaSSH []SmokeSSH `json:"replica_ssh,omitempty"`
	// Formation makes create form the volume on its three nodes, each with a replication-serve
	// of its own. Without it create makes a volume of the owner alone. Left out, it changes no
	// plan's hash.
	Formation *SmokeFormation `json:"formation,omitempty"`
}

// SmokeSteps generates the complete, reviewable baseline schedule. It performs
// no I/O. Deadlines remain explicit inputs and must fit the approved budget. Cleanup has two
// attempts: after a clean one that failed or refused, the runner asks for preservation.
func SmokeSteps(p Plan, seconds int) []Step {
	if p.Live == nil {
		return nil
	}
	var steps []Step
	add := func(id, phase, test, op, volume, effects string, paired []string) {
		attempts := 1
		if phase == "cleanup" {
			attempts = 2
		}
		steps = append(steps, Step{ID: id, Phase: phase, Test: test, Action: "driver", Artifact: p.Live.Driver, Args: []string{"--step", id}, Contract: "live-smoke-v1:" + op + ":" + volume, Effects: effects, TimeoutSeconds: seconds, MaxAttempts: attempts, Idempotent: phase == "cleanup", AppliesAfter: paired})
	}
	add("live-preflight", "setup", "", "preflight", "all", "read-only", nil)
	for i, v := range p.Live.Volumes {
		add(fmt.Sprintf("create-%d", i), "setup", "", "create", v.ID, "run-owned", nil)
	}
	for i, v := range p.Live.Volumes {
		for n := 1; n <= 9; n++ {
			test := fmt.Sprintf("L%02d", n)
			effects := "read-only"
			if n >= 2 && n <= 6 || n == 9 {
				effects = "run-owned"
			}
			add(fmt.Sprintf("%s-%d", test, i), "test", test, test, v.ID, effects, nil)
		}
	}
	add("live-collect", "collect", "", "collect", "all", "read-only", nil)
	for i, v := range p.Live.Volumes {
		paired := []string{fmt.Sprintf("create-%d", i)}
		for n := 2; n <= 9; n++ {
			if n <= 6 || n == 9 {
				paired = append(paired, fmt.Sprintf("L%02d-%d", n, i))
			}
		}
		add(fmt.Sprintf("L10-%d", i), "cleanup", "", "L10", v.ID, "run-owned", paired)
	}
	return steps
}

func (p Plan) validateLive() error {
	l := p.Live
	if p.Schema != 1 || !validID(p.RunID) || p.Profile != "live-smoke" || l == nil || p.PreparedGuests || len(p.Disruptions) != 0 || !p.PreserveFailures {
		return errors.New("stage2 requires live-smoke, dedicated live inputs, failure preservation and no lifecycle/disruptions")
	}
	if p.Created.IsZero() || !p.Expires.After(p.Created) || p.Expires.Sub(p.Created) > 24*time.Hour {
		return errors.New("live plan validity must be positive and at most 24 hours")
	}
	if !cleanAbsolute(p.StateDir) || !cleanAbsolute(p.EvidenceDir) || pathOverlap(p.StateDir, p.EvidenceDir) {
		return errors.New("live controller state/evidence must be separate absolute directories")
	}
	for _, check := range []func() error{p.validateLiveBudget, p.validateLiveArtifacts, p.validateSmokeVolumes, p.validateLiveSchedule} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

// validateLiveBudget requires explicit bounds and one target and one resource
// for each volume.
func (p Plan) validateLiveBudget() error {
	l := p.Live
	b := p.Budget
	if b.GuestMemoryBytes != 0 || b.CPUs != 0 || b.RestorationSeconds != 0 || b.HostHeadroomBytes <= 0 || b.DiskBytes <= 0 || b.IOBytes <= 0 || b.ArtifactBytes <= 0 || b.RetentionHours <= 0 || b.RuntimeSeconds <= 0 || b.RuntimeSeconds > 86400 || b.CleanupSeconds <= 0 || b.CleanupSeconds > 86400 || l.MinFreeBytes < 0 || l.MaxOperations < 700*len(l.Volumes) || l.MaxOperations > 10000 || l.UID <= 0 || l.GID <= 0 || l.DeniedUID <= 0 || l.UID == l.DeniedUID {
		return errors.New("live budgets/identities must be explicit and bounded; VM allocations and restoration are forbidden")
	}
	if int64(b.RetentionHours) > int64((1<<63-1)/time.Hour) {
		return errors.New("live retention hours exceed the representable retention duration")
	}
	if len(l.Volumes) == 0 || len(l.Volumes) > 3 || len(p.Targets) != len(l.Volumes) || len(p.Resources) != len(l.Volumes) || len(p.Steps) > 64 || len(p.Artifacts) > 32 {
		return errors.New("live smoke requires one to three dedicated guest/volume/resource pairs")
	}
	if l.DaemonFacts && !l.FailedRun {
		return errors.New("live.daemon_facts needs live.failed_run: without it nothing could preserve the volume after a refused clean cleanup")
	}
	return nil
}

func (p Plan) validateLiveArtifacts() error {
	l := p.Live
	artifacts := map[string]bool{}
	for _, a := range p.Artifacts {
		if !validID(a.ID) || artifacts[a.ID] || !cleanAbsolute(a.Path) || a.Version == "" || len(a.SHA256) != 64 || strings.Trim(a.SHA256, "0123456789abcdef") != "" {
			return errors.New("live artifacts require unique IDs, absolute paths, versions and SHA-256")
		}
		artifacts[a.ID] = true
	}
	for _, id := range []string{l.Driver, l.Adapter, l.Probe, l.Candidate, l.KnownHosts, l.Stage1Plan, l.Stage1Evidence, l.DeploymentEvidence} {
		if !artifacts[id] {
			return fmt.Errorf("missing pinned live input %q", id)
		}
	}
	if l.Driver == l.Adapter {
		return errors.New("live driver and deployment adapter must be distinct")
	}
	return nil
}

// validateSmokeVolumes refuses volumes that could be taken for one another. Every
// export is "/", so server and port are what tells two volumes apart; they are
// compared without the owner, because two hosts may use one host-only address.
func (p Plan) validateSmokeVolumes() error {
	l, b := p.Live, p.Budget
	seen := map[string]bool{}
	endpoints := map[string]bool{}
	var size int64
	for i, v := range l.Volumes {
		prefix := "hfs-smoke-" + p.RunID + "-"
		if !validID(v.ID) || !strings.HasPrefix(v.ID, prefix) || seen[v.ID] || seen[v.Guest] || !validID(v.Guest) || !validID(v.Owner) || v.Epoch == 0 || len(v.Replicas) < 2 || len(v.Replicas) > 4 || v.MaxBytes <= 0 || v.MaxBytes > b.DiskBytes-size {
			return errors.New("live volumes require unique run-owned IDs, guest, owner, epoch, replicas and quota")
		}
		seen[v.ID] = true
		seen[v.Guest] = true
		size += v.MaxBytes
		if err := p.validateSmokeVolume(v, p.Targets[i], p.Resources[i]); err != nil {
			return err
		}
		endpoint := net.JoinHostPort(v.NFSServer, strconv.Itoa(v.NFSPort))
		if endpoints[endpoint] {
			return fmt.Errorf("live volumes require different NFS servers or ports: %s is named twice", endpoint)
		}
		endpoints[endpoint] = true
		if v.Formation == nil {
			continue
		}
		for j, address := range v.Formation.Addresses { // beside the owner's a node listens here too
			own := []int{v.Formation.Port}
			if v.Replicas[j] != v.Owner {
				own = append(own, v.NFSPort)
			}
			for _, port := range own {
				endpoint := net.JoinHostPort(address, strconv.Itoa(port))
				if endpoints[endpoint] {
					return fmt.Errorf("live volumes require different ports on one node: %s is named twice", endpoint)
				}
				endpoints[endpoint] = true
			}
		}
	}
	return p.checkSmokeEndpoints()
}

// SmokeHostRoot holds the host directories of all smoke runs. It must survive a boot:
// FreeBSD empties /var/run at each one.
const SmokeHostRoot = "/var/db/homelabfs-smoke"

// SmokeHostDir is the run-owned directory of a volume on its owner.
func SmokeHostDir(runID, volume string) string { return SmokeHostRoot + "/" + runID + "/" + volume }

// SmokeControlRoot holds the control directories, with the sockets, of all smoke volumes.
// It may vanish at a boot. SmokeHostRoot is too long for a socket's name.
const SmokeControlRoot = "/var/run/homelabfs-smoke"

// SmokeControlDir is a volume's control directory: 12 digits of the SHA-256 of RUN/VOLUME.
func SmokeControlDir(runID, volume string) string {
	return SmokeControlRoot + "/" + shortSmokeName(runID, volume)
}

func shortSmokeName(runID, volume string) string {
	sum := sha256.Sum256([]byte(runID + "/" + volume))
	return hex.EncodeToString(sum[:6])
}

// packagesDigest is the form in which this repository's plans name a package list.
var packagesDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// validateSmokeVolume binds one volume to its replicas, guest, host and mount.
func (p Plan) validateSmokeVolume(v SmokeVolume, t Target, r Resource) error {
	replicas := map[string]bool{}
	for _, node := range v.Replicas {
		if !validID(node) || replicas[node] {
			return errors.New("invalid replica set")
		}
		replicas[node] = true
	}
	if !replicas[v.Owner] {
		return errors.New("local primary must belong to replica set")
	}
	if p.Live.ReplicaInspect && len(v.ReplicaSSH) != len(v.Replicas) || !p.Live.ReplicaInspect && len(v.ReplicaSSH) != 0 {
		return fmt.Errorf("live.replica_inspect and one replica_ssh for each of the %d replicas go together: %s has %d", len(v.Replicas), v.ID, len(v.ReplicaSSH))
	}
	if v.GuestMount != "/mnt/hfs-smoke/"+v.ID || v.HostDir != SmokeHostDir(p.RunID, v.ID) || v.Export != smokeExport {
		return errors.New("live mount, host directory and export must use the dedicated smoke namespace")
	}
	if err := checkSmokeServer(v); err != nil {
		return err
	}
	if err := p.checkSmokeFormation(v); err != nil {
		return err
	}
	if t.Name != v.Guest || t.Host != v.Owner || t.InitialState != "Running" || t.Address == "" || t.Kernel == "" || t.Packages == "" {
		return errors.New("live inventory must identify each already running Rocky guest and colocated FreeBSD owner")
	}
	if !packagesDigest.MatchString(t.Packages) {
		return fmt.Errorf("%s: packages must be sha256: and 64 lower-case hexadecimal digits: %q", t.Name, t.Packages)
	}
	if r.Name != v.ID || r.Kind != "smoke-volume" || r.Target != v.Guest || r.Location != v.GuestMount || r.MaxBytes != v.MaxBytes {
		return errors.New("live resources must exactly match approved smoke volumes")
	}
	if pathOverlap(p.StateDir, v.GuestMount) || pathOverlap(p.EvidenceDir, v.GuestMount) || pathOverlap(p.StateDir, v.HostDir) || pathOverlap(p.EvidenceDir, v.HostDir) {
		return errors.New("controller oracle/evidence must be outside smoke mounts")
	}
	return nil
}

// validateLiveSchedule accepts only the generated steps, within the budget.
func (p Plan) validateLiveSchedule() error {
	b := p.Budget
	if len(p.Tests) != 9 {
		return errors.New("baseline requires L01 through L09; L10 is mandatory cleanup")
	}
	for i, t := range p.Tests {
		if t.Name != fmt.Sprintf("L%02d", i+1) {
			return errors.New("baseline selections must be ordered L01 through L09 with explicit seeds")
		}
	}
	expected := SmokeSteps(p, 1)
	if len(expected) != len(p.Steps) {
		return errors.New("incomplete live schedule")
	}
	forward, cleanup := 0, 0
	for i, s := range p.Steps {
		x := expected[i]
		x.TimeoutSeconds = s.TimeoutSeconds
		x.MaxAttempts = s.MaxAttempts
		if s.TimeoutSeconds < 1 || s.TimeoutSeconds > 86400 || s.MaxAttempts < 1 || s.MaxAttempts > 3 || s.Phase != "cleanup" && s.MaxAttempts != 1 || !reflect.DeepEqual(s, x) {
			return fmt.Errorf("live step %d differs from the supported non-disruptive schedule", i)
		}
		if s.Phase == "cleanup" && s.MaxAttempts < 2 && p.Live.FailedRun {
			return fmt.Errorf("step %s needs max_attempts 2 with live.failed_run: one for preservation after a refused clean cleanup", s.ID)
		}
		if s.Phase == "cleanup" {
			cleanup += s.TimeoutSeconds * s.MaxAttempts
		} else {
			forward += s.TimeoutSeconds
		}
	}
	if forward > b.RuntimeSeconds || cleanup > b.CleanupSeconds {
		return errors.New("live step deadlines exceed approved phase budgets")
	}
	return nil
}

func pathOverlap(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

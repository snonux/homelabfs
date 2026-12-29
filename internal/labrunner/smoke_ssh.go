package labrunner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"reflect"
	"regexp"
	"strings"
)

// SmokeProbe is the name that the guest probe of this protocol gives itself.
const SmokeProbe = "hfs-rocky-smoke-v2"

// SmokeSSH is how the deployment adapter reaches one machine: directly, by
// address. HostKeyAlias is the name of its host key in the plan's known_hosts.
// The key that logs in is not named here: it comes from the operator's agent.
type SmokeSSH struct {
	Address      string `json:"address"`
	Port         int    `json:"port"`
	User         string `json:"user"`
	HostKeyAlias string `json:"host_key_alias"`
}

var (
	smokeUser  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	smokeAlias = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)
)

// Check accepts one plain unicast IP address, a port, a login user and an alias
// that ssh and known_hosts take literally.
func (e SmokeSSH) Check() error {
	a, err := netip.ParseAddr(e.Address)
	if err != nil || a.String() != e.Address || a.Zone() != "" || a.Is4In6() || a.IsUnspecified() || a.IsMulticast() || e.Address == "255.255.255.255" {
		return fmt.Errorf("SSH address must be one plain unicast IP address: %q", e.Address)
	}
	if e.Port < 1 || e.Port > 65535 {
		return fmt.Errorf("SSH port must be 1-65535: %d", e.Port)
	}
	if !smokeUser.MatchString(e.User) {
		return fmt.Errorf("SSH user: %q", e.User)
	}
	if !smokeAlias.MatchString(e.HostKeyAlias) {
		return fmt.Errorf("SSH host key alias must be lower-case letters, digits, dots and hyphens: %q", e.HostKeyAlias)
	}
	return nil
}

// checkSmokeEndpoints requires that every machine of the plan has one endpoint,
// and that no two machines share an address or a host key alias: with either, a
// command meant for one could be sent to the other.
func (p Plan) checkSmokeEndpoints() error {
	machines := map[string]SmokeSSH{}
	owner := map[string]string{} // of an address or an alias
	add := func(name string, e SmokeSSH) error {
		if err := e.Check(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if a, _ := netip.ParseAddr(e.Address); a.IsLoopback() {
			return fmt.Errorf("%s: loopback is the controller, not a deployed machine", name)
		}
		if known, ok := machines[name]; ok && known != e {
			return fmt.Errorf("%s has two different SSH endpoints", name)
		}
		machines[name] = e
		for _, key := range []string{"address " + e.Address, "host key alias " + e.HostKeyAlias} {
			if other, taken := owner[key]; taken && other != name {
				return fmt.Errorf("%s and %s have the same %s", other, name, key)
			}
			owner[key] = name
		}
		return nil
	}
	for i, v := range p.Live.Volumes {
		if v.GuestSSH.Address != p.Targets[i].Address {
			return fmt.Errorf("%s: SSH address %q is not the target's address %q", v.Guest, v.GuestSSH.Address, p.Targets[i].Address)
		}
		if err := errors.Join(add(v.Guest, v.GuestSSH), add(v.Owner, v.HostSSH)); err != nil {
			return err
		}
		for j, e := range v.ReplicaSSH { // as many as Replicas: validateSmokeVolume
			if err := add(v.Replicas[j], e); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReadArtifact returns the bytes of a pinned artifact of at most limit bytes. It
// hashes what it returns, so a file that changes later changes nothing.
func (p Plan) ReadArtifact(id string, limit int64) ([]byte, error) {
	for _, a := range p.Artifacts {
		if a.ID != id {
			continue
		}
		f, err := os.Open(a.Path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		raw, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(raw)) > limit {
			return nil, fmt.Errorf("artifact %s exceeds %d bytes", id, limit)
		}
		if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != a.SHA256 {
			return nil, fmt.Errorf("artifact changed: %s", id)
		}
		return raw, nil
	}
	return nil, fmt.Errorf("plan has no artifact %q", id)
}

// readPinned is ReadJSON for a pinned artifact.
func (p Plan) readPinned(id string, value any) error {
	raw, err := p.ReadArtifact(id, maxJSON)
	if err != nil {
		return err
	}
	return decodeJSON(id, raw, value)
}

// VerifyStage1 checks that the plan's candidate passed Stage 1.
func (p Plan) VerifyStage1() error { return verifyStage1(p) }

// ReadSmokeRequest reads the adapter's one request and holds every field of it to
// the plan inside: the hash, the step, and what the step's contract names.
func ReadSmokeRequest(r io.Reader) (SmokeRequest, error) {
	const limit = 4 << 20
	in := &io.LimitedReader{R: r, N: limit + 1}
	d := json.NewDecoder(in)
	d.DisallowUnknownFields()
	var req SmokeRequest
	if err := d.Decode(&req); err != nil {
		return SmokeRequest{}, fmt.Errorf("smoke request: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF || in.N == 0 {
		return SmokeRequest{}, errors.New("smoke request must be exactly one bounded JSON value")
	}
	if req.Protocol != smokeProtocol || req.Plan.Stage != "stage2" || req.RootFileID != 0 {
		return SmokeRequest{}, errors.New("not a request of the smoke driver of this version")
	}
	h, err := req.Plan.Hash()
	if err != nil {
		return SmokeRequest{}, err
	}
	if h != req.PlanHash {
		return SmokeRequest{}, errors.New("smoke request names another plan hash")
	}
	for _, s := range req.Plan.Steps {
		if s.ID != req.Step.ID {
			continue
		}
		parts := strings.Split(s.Contract, ":")
		if !reflect.DeepEqual(s, req.Step) || req.Operation != parts[1] || req.Volume != parts[2] {
			break
		}
		return req, req.Plan.VerifyArtifacts()
	}
	return SmokeRequest{}, errors.New("smoke request does not match a step of its plan")
}

// RefusedSmokeReceipt is the terminal answer to a request on which nothing was
// done, or whose every action has a known end.
func RefusedSmokeReceipt(req SmokeRequest, message string) SmokeReceipt {
	return SmokeReceipt{Protocol: smokeProtocol, PlanHash: req.PlanHash, Step: req.Step.ID, Volume: req.Volume, Terminal: true, Message: message}
}

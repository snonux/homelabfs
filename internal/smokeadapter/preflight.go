package smokeadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// noReplicas is the reason for the checks that nothing proves of a volume without
// live.volumes[].formation, listed in docs/Live-smoke-runner.md; none is filled in here.
const noReplicas = "only a volume that create made on three nodes has replicas to ask"

const authorizationSchema = "hfs-smoke-authorization-v1"

// authorization is the plan's deployment evidence: the operator's record of which
// candidate was deployed where, for this run.
type authorization struct {
	Schema          string              `json:"schema"`
	RunID           string              `json:"run_id"`
	CandidateSHA256 string              `json:"candidate_sha256"`
	Machines        []authorizedMachine `json:"machines"`
}

type authorizedMachine struct {
	Guest string `json:"guest"`
	authorizedGuest
	Owner string `json:"owner"`
	authorizedOwner
	// Replicas are the volume's nodes beside the owner, only with live.replica_inspect.
	Replicas []authorizedReplica `json:"replicas,omitempty"`
}

// The host keys are fingerprints as ssh-keygen -l shows them.
type authorizedGuest struct {
	Address string `json:"guest_address"`
	Port    int    `json:"guest_port"`
	User    string `json:"guest_user"`
	HostKey string `json:"guest_host_key"`
}

type authorizedOwner struct {
	Address string `json:"owner_address"`
	Port    int    `json:"owner_port"`
	User    string `json:"owner_user"`
	HostKey string `json:"owner_host_key"`
}

type authorizedReplica struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	HostKey string `json:"host_key"`
}

// authorizedMachines are the machines of a plan as its record must name them.
func authorizedMachines(p labrunner.Plan) ([]authorizedMachine, error) {
	known, err := p.ReadArtifact(p.Live.KnownHosts, 64<<10)
	if err != nil {
		return nil, err
	}
	keys, err := hostKeys(known, aliases(p)...)
	if err != nil {
		return nil, err
	}
	var all []authorizedMachine
	for _, v := range p.Live.Volumes {
		g, o := v.GuestSSH, v.HostSSH
		m := authorizedMachine{v.Guest, authorizedGuest{g.Address, g.Port, g.User, fingerprint(keys[g.HostKeyAlias])},
			v.Owner, authorizedOwner{o.Address, o.Port, o.User, fingerprint(keys[o.HostKeyAlias])}, nil}
		for name, e := range otherReplicas(v) {
			m.Replicas = append(m.Replicas, authorizedReplica{name, e.Address, e.Port, e.User, fingerprint(keys[e.HostKeyAlias])})
		}
		all = append(all, m)
	}
	return all, nil
}

// authorized reads the record and holds it to the plan: the same run, candidate and
// machines, in the order of the plan's volumes, no more and no fewer.
func authorized(p labrunner.Plan) (authorization, error) {
	var a authorization
	raw, err := p.ReadArtifact(p.Live.DeploymentEvidence, 64<<10)
	if err != nil {
		return a, refused("%w", err)
	}
	if _, err := exactObject(raw); err != nil {
		return a, refused("deployment evidence: %w", err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		return a, refused("deployment evidence: %w", err)
	}
	want, err := authorizedMachines(p)
	if err != nil {
		return a, refused("%w", err)
	}
	if a.Schema != authorizationSchema || a.RunID != p.RunID || a.CandidateSHA256 != candidate(p).SHA256 || !reflect.DeepEqual(a.Machines, want) {
		return a, refused("deployment evidence is about another run, candidate or set of machines")
	}
	return a, nil
}

func candidate(p labrunner.Plan) labrunner.Artifact {
	i := slices.IndexFunc(p.Artifacts, func(a labrunner.Artifact) bool { return a.ID == p.Live.Candidate })
	if i < 0 {
		return labrunner.Artifact{}
	}
	return p.Artifacts[i]
}

// authorize checks the inputs without which no machine is contacted, whatever the
// operation: the candidate, its authorization and the plan's time. Only cleanup may
// follow after the plan has expired, as in the runner (Plan.CheckApproval). Nothing here
// is remote, so nothing is uncertain.
func (a adapter) authorize(req labrunner.SmokeRequest, f findings) bool {
	const stage1, record = "stage1-candidate-pass", "deployment-authorized"
	p, c := req.Plan, candidate(req.Plan)
	seen, err := authorized(p)
	_ = f.note(stage1, "candidate", map[string]string{"version": c.Version, "sha256": c.SHA256}, a.stage1(p))
	_ = f.note(record, "record", seen, err)
	if now := time.Now(); now.Before(p.Created) || now.After(p.Expires) && req.Step.Phase != "cleanup" {
		f.lacks(record, "the plan is not valid now")
	}
	return len(f.missing[stage1])+len(f.missing[record]) == 0
}

// preflight reads the guest and every storage host of every volume. A host that keeps several
// volumes is looked at once.
func (a adapter) preflight(ctx context.Context, req labrunner.SmokeRequest, f findings, _ *labrunner.SmokeReceipt) error {
	looked := map[string]bool{}
	for _, v := range req.Plan.Live.Volumes {
		f.needs("pinned-ssh", v.Guest, v.Owner)
		f.needs("versions", v.Guest, v.Owner)
		f.needs("headroom", v.Owner)
		f.needs("health-before", v.Guest, v.Owner)
		for name := range otherReplicas(v) {
			for _, check := range []string{"pinned-ssh", "versions", "headroom", "health-before"} {
				f.needs(check, name)
			}
		}
	}
	for i, v := range req.Plan.Live.Volumes {
		if err := a.preflightVolume(ctx, req, v, req.Plan.Targets[i], looked, f); err != nil {
			return err
		}
	}
	return nil
}

func (a adapter) preflightVolume(ctx context.Context, req labrunner.SmokeRequest, v labrunner.SmokeVolume, target labrunner.Target, looked map[string]bool, f findings) error {
	t, err := a.connect(ctx, req, v, "pinned-ssh", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	guest, err := t.guestVersions(ctx, target)
	if err := f.note("versions", v.Guest, guest, err); err != nil {
		return err
	}
	mounts, err := t.guestMounts(ctx, v)
	if err == nil && len(mounts) != 0 {
		err = refused("%d mounts at %s before the volume exists", len(mounts), v.GuestMount)
	}
	if err := f.note("health-before", v.Guest, map[string]int{"mounts": len(mounts)}, err); err != nil {
		return err
	}
	if err := t.preflightHost(ctx, Host, v.Owner, looked, f); err != nil {
		return err
	}
	for name, e := range otherReplicas(v) {
		if looked[name] {
			continue
		}
		err := t.CheckSystem(ctx, replicaOn(name))
		if nerr := f.note("pinned-ssh", name, e, err); nerr != nil {
			return nerr
		}
		if err != nil {
			continue // not the machine of the plan
		}
		if err := t.preflightHost(ctx, replicaOn(name), name, looked, f); err != nil {
			return err
		}
	}
	return nil
}

// preflightHost looks at one storage host.
func (t *Transport) preflightHost(ctx context.Context, m Machine, name string, looked map[string]bool, f findings) error {
	if looked[name] {
		return nil
	}
	looked[name] = true
	p := t.req.Plan
	host, err := t.versionsOn(ctx, m, candidate(p))
	if err := f.note("versions", name, host, err); err != nil {
		return err
	}
	free, err := t.headroom(ctx, m, p.Budget, p.Live.MinFreeBytes, len(placesOn(p, name)) > 1)
	if err == nil && p.Live.DaemonFacts && p.Live.MinFreeBytes <= 0 {
		err = refused("%s", noFloor)
	}
	if err := f.note("headroom", name, free, err); err != nil {
		return err
	}
	health, err := t.healthBefore(ctx, m, placesOn(p, name))
	return f.note("health-before", name, health, err)
}

// connect opens the transport and looks at the system of both machines, as proof of
// check. The transport is nil if that failed; the error is nil unless it is uncertain.
func (a adapter) connect(ctx context.Context, req labrunner.SmokeRequest, v labrunner.SmokeVolume, check string, f findings) (*Transport, error) {
	t, err := openVolume(a.ssh, req, v.ID)
	if err != nil {
		return nil, f.note(check, v.ID, nil, err)
	}
	for _, m := range []struct {
		machine  Machine
		name     string
		endpoint labrunner.SmokeSSH
	}{{Guest, v.Guest, v.GuestSSH}, {Host, v.Owner, v.HostSSH}} {
		if err := t.CheckSystem(ctx, m.machine); err != nil {
			return nil, errors.Join(f.note(check, m.name, m.endpoint, err), t.Close())
		}
		if err := f.note(check, m.name, m.endpoint, nil); err != nil {
			return nil, err
		}
	}
	return t, nil
}

package evidence

import (
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Representation-only conversions from record types to the admin wire
// spellings. Sorting is the codec's job.

func u64(n uint64) string { return strconv.FormatUint(n, 10) }

func optU64(n *uint64) *string {
	if n == nil {
		return nil
	}
	s := u64(*n)
	return &s
}

func launchOf(l record.Launch) admin.EvidenceLaunch {
	return admin.EvidenceLaunch{Node: l.Node.String(), Incarnation: l.Incarnation.String()}
}

func streamOf(s record.OriginStream) admin.EvidenceStream {
	return admin.EvidenceStream{Cluster: s.Cluster.String(), Volume: s.Volume.String(), Generation: s.Generation.String(),
		Configuration: s.Configuration.String(), Epoch: u64(s.Epoch), Origin: s.Origin.String(), Journal: s.Journal.String()}
}

func refOf(r record.NormalRef) admin.EvidenceRef {
	return admin.EvidenceRef{Stream: streamOf(r.Stream), Sequence: u64(r.Sequence), Creator: launchOf(r.Creator), Kind: r.Kind, SHA256: hexOf(r.SHA256)}
}

// optRef is null for a nil or zero ref: a zero ref names nothing.
func optRef(r *record.NormalRef) *admin.EvidenceRef {
	if r == nil || *r == (record.NormalRef{}) {
		return nil
	}
	out := refOf(*r)
	return &out
}

func ids(in []record.UUID) []string {
	out := make([]string, 0, len(in))
	for _, id := range in {
		out = append(out, id.String())
	}
	return out
}

func authorities(in []record.NormalAuthority) ([]admin.EvidenceAuthority, error) {
	var out []admin.EvidenceAuthority
	for _, a := range in {
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		e := admin.EvidenceAuthority{Hash: hexOf(h), RecoveryGeneration: a.RecoveryGeneration.String(), RegistryRevision: u64(a.RegistryRevision),
			Admitted: ids(a.Admitted), Sequencer: launchOf(a.Sequencer), OwnerPartner: launchOf(a.OwnerPartner)}
		for _, v := range a.Volumes {
			e.Volumes = append(e.Volumes, admin.EvidenceVolume{Volume: v.Volume.String(), Epoch: u64(v.Epoch), Replicas: ids(v.Replicas)})
		}
		out = append(out, e)
	}
	return out, nil
}

func promiseOf(p *record.TransitionPromise) *admin.EvidencePromise {
	if p == nil {
		return nil
	}
	return &admin.EvidencePromise{RegistryRevision: u64(p.RegistryRevision), Epoch: u64(p.Epoch), Term: u64(p.Term), Transition: p.Transition.String()}
}

func convertCuts(v *admin.RecoveryEvidence, in Input) {
	for _, i := range in.Issued {
		v.Issued = append(v.Issued, admin.EvidenceIssued{Sequencer: launchOf(i.Sequencer), IssuedThrough: optU64(i.IssuedThrough), Continuous: i.Continuous})
	}
	for _, s := range in.Selected {
		v.Selected = append(v.Selected, admin.EvidenceSelected{Volume: s.Volume.String(), Serial: optU64(s.Serial), Certificate: optRef(s.Certificate),
			Visible: optU64(s.Visible), Installed: optU64(s.Installed), Checkpoint: optU64(s.Checkpoint)})
	}
	for _, s := range in.Sources {
		c := s.Coverage
		v.Sources = append(v.Sources, admin.EvidenceSource{Stream: streamOf(c.Stream), Holder: launchOf(c.Holder), Through: u64(c.Through), Last: optRef(&c.Last), Verified: s.Verified})
	}
}

func convertOrigins(v *admin.RecoveryEvidence, in Input) {
	for _, o := range in.Origins {
		v.Origins = append(v.Origins, admin.EvidenceOrigin{Launch: launchOf(o.Launch), InReplicas: o.InReplicas, Report: string(o.Report), Ref: optRef(o.Ref), LostRAM: o.LostRAM})
	}
	for _, x := range in.Exclusions {
		e := admin.EvidenceExclusion{Launch: launchOf(x.Launch), Route: string(x.Route), CacheDomainsCovered: x.CacheDomainsCovered}
		if x.Attestation != nil {
			h := hexOf(*x.Attestation)
			e.Attestation = &h
		}
		v.Exclusions = append(v.Exclusions, e)
	}
	for _, s := range in.Slots {
		e := admin.EvidenceSlot{Serial: u64(s.Serial), Grant: optRef(s.Grant), Class: s.Class.String(), Result: string(s.Result)}
		if s.Class == 0 {
			e.Class = "unknown"
		}
		if s.Commit != nil {
			c := map[bool]string{true: "COMMIT", false: "DECLINE"}[*s.Commit]
			e.Choice = &c
		}
		if s.Request != nil {
			r := s.Request.String()
			e.Request = &r
		}
		v.Slots = append(v.Slots, e)
	}
}

func convertRefLists(v *admin.RecoveryEvidence, in Input) {
	for _, c := range in.Contradictions {
		v.Contradictions = append(v.Contradictions, admin.EvidenceContradiction{First: refOf(c[0]), Second: refOf(c[1])})
	}
	for _, d := range in.Dependencies {
		v.Dependencies = append(v.Dependencies, admin.EvidenceDependency{Kind: d.Kind, Ref: refOf(d.Ref)})
	}
	for _, p := range in.Pins {
		v.Pins = append(v.Pins, admin.EvidencePin{Category: p.Category, Stream: streamOf(p.Stream), ID: p.ID, From: optU64(p.From)})
	}
	for _, u := range in.Usable {
		v.Usable = append(v.Usable, admin.EvidenceUsable{Kind: u.Kind, Holder: launchOf(u.Holder), Ref: refOf(u.Ref)})
	}
}

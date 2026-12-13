package fullrestart

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
)

// GuardLaunch is one guarded VM launch in the fence broker's durable launch
// guard: the host boot ID it was granted under, and whether the broker's
// own supervisor observed this exact launch end before any later launch of
// that guest was granted.
type GuardLaunch struct {
	Launch   record.Launch
	HostBoot record.UUID
	Ended    bool
}

// Guard is the broker's view. Continuous is false once the registry was
// lost or restored from an older copy (or read from the f2 sink); OnlyPath
// is false when the guarded launcher is not the only launch path. A zero
// CurrentBoot is an unknown host boot ID.
type Guard struct {
	Continuous  bool
	OnlyPath    bool
	CurrentBoot record.UUID
	Launches    []GuardLaunch
}

// Proof is route evidence the caller already verified: a native-vm-stop-v1
// fence attestation, or the four facts of lifetime-exclusion with
// CacheDomainsCovered for fact 3.
type Proof struct {
	Launch              record.Launch
	Route               evidence.Route
	Attestation         record.Hash
	CacheDomainsCovered bool
}

// Exclude returns the route that positively excludes predecessor launch l,
// or RouteNone. enrolled is whether l's guest is on the broker allowlist
// (hfs-test0..2 in the lab; every node in the sim broker). The guard routes
// need a continuous registry and the only launch path; host-boot-succession
// needs both boot IDs known and different; guard-recorded-stop needs the
// supervisor's observed end. native-vm-stop-v1 needs enrollment;
// lifetime-exclusion needs covered cache domains.
func Exclude(l record.Launch, enrolled bool, g *Guard, proofs []Proof) evidence.Exclusion {
	if enrolled && g != nil && g.Continuous && g.OnlyPath {
		for _, rec := range g.Launches {
			if rec.Launch != l {
				continue
			}
			switch {
			case rec.HostBoot.Valid() && g.CurrentBoot.Valid() && rec.HostBoot != g.CurrentBoot:
				return guardExclusion(l, evidence.HostBootSuccession, fmt.Sprintf("%s/%s", rec.HostBoot, g.CurrentBoot))
			case rec.Ended:
				return guardExclusion(l, evidence.GuardRecordedStop, rec.HostBoot.String())
			}
			break
		}
	}
	sorted := slices.Clone(proofs)
	slices.SortStableFunc(sorted, func(a, b Proof) int { return cmp.Compare(a.Route, b.Route) })
	for _, p := range sorted {
		ok := p.Launch == l && (p.Route == evidence.NativeVMStop && enrolled || p.Route == evidence.LifetimeExclusion && p.CacheDomainsCovered)
		if ok {
			h, covered := p.Attestation, p.CacheDomainsCovered || p.Route == evidence.NativeVMStop
			return evidence.Exclusion{Launch: l, Route: p.Route, Attestation: &h, CacheDomainsCovered: &covered}
		}
	}
	return evidence.Exclusion{Launch: l, Route: evidence.RouteNone}
}

// guardExclusion binds the guard facts that excluded l. Ending the guest
// ends every domain inside it, so its cache domains are covered.
func guardExclusion(l record.Launch, r evidence.Route, facts string) evidence.Exclusion {
	h := record.Hash(sha256.Sum256(fmt.Appendf(nil, "homelabfs/rc16-guard/%s/%s/%s/%s", r, l.Node, l.Incarnation, facts)))
	covered := true
	return evidence.Exclusion{Launch: l, Route: r, Attestation: &h, CacheDomainsCovered: &covered}
}

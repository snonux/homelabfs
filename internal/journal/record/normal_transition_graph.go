package record

import "bytes"

// ManifestGraph is the explicit input of VerifyTransitionManifest: the two
// manifest frames held at A and B, the successor NormalAuthority object and
// every predecessor authority, and the creator bytes the manifest names
// (forwarded reports are resolved through ResolveForwarded first).
type ManifestGraph struct {
	A, B         []byte
	Successor    NormalAuthority
	Predecessors []NormalAuthority
	Frames       map[NormalRef][]byte
}

// VerifyTransitionManifest checks the kind-18 graph rules (Normal-format.md,
// "Transition kinds 17 and 18"). Passing proves byte-graph consistency only:
// not sync, retention, positive exclusion or serving rights. A missing input
// (successor, predecessor or named frame) fails like a missing edge.
func VerifyTransitionManifest(g ManifestGraph) error {
	m, err := manifestPair(g.A, g.B)
	if err != nil {
		return err
	}
	successor, err := NormalAuthorityHash(g.Successor)
	if err != nil {
		return err
	}
	if successor != m.Successor || g.Successor.Sequencer != m.Sequencer || g.Successor.OwnerPartner != m.Partner {
		return failure("transition manifest successor authority missing or different")
	}
	if err := manifestPredecessors(m, g.Successor, g.Predecessors); err != nil {
		return err
	}
	frames, err := ResolveForwarded(g.Frames)
	if err != nil {
		return err
	}
	recovery, err := manifestRecovery(m, successor, frames)
	if err != nil {
		return err
	}
	return manifestReports(m, recovery, frames)
}

// manifestPair decodes both manifest frames: two distinct creators (A and B)
// carrying byte-equal payloads.
func manifestPair(a, b []byte) (TransitionManifest, error) {
	ra, err := DecodeNormal(a)
	if err != nil {
		return TransitionManifest{}, err
	}
	rb, err := DecodeNormal(b)
	if err != nil {
		return TransitionManifest{}, err
	}
	m, ok := ra.Payload.(TransitionManifest)
	if _, okB := rb.Payload.(TransitionManifest); !ok || !okB {
		return TransitionManifest{}, failure("transition manifest frame of another kind")
	}
	if ra.Creator == rb.Creator || !bytes.Equal(a[24+normalHeaderBytes:len(a)-4], b[24+normalHeaderBytes:len(b)-4]) {
		return TransitionManifest{}, failure("transition manifest copies at A and B differ")
	}
	return m, nil
}

// manifestPredecessors binds the explicit predecessor authorities to the
// manifest's set and checks that every successor volume's epoch exceeds that
// of every predecessor holding the same volume and equals the promise epoch
// (RC01 G-P3). Terms are not in NormalAuthority; their order is the promise
// store's rule.
func manifestPredecessors(m TransitionManifest, successor NormalAuthority, predecessors []NormalAuthority) error {
	have := map[Hash]NormalAuthority{}
	for _, p := range predecessors {
		h, err := NormalAuthorityHash(p)
		if err != nil {
			return err
		}
		have[h] = p
	}
	if len(have) != len(m.Predecessors) {
		return failure("transition manifest predecessor authority missing or extra")
	}
	for _, h := range m.Predecessors {
		if _, ok := have[h]; !ok {
			return failure("transition manifest predecessor authority missing or extra")
		}
	}
	if _, ok := have[m.Promise.PredecessorAuthority]; !ok {
		return failure("transition manifest promise names no predecessor")
	}
	for _, v := range successor.Volumes {
		for _, p := range have {
			for _, pv := range p.Volumes {
				if pv.Volume == v.Volume && (v.Epoch <= pv.Epoch || v.Epoch != m.Promise.Epoch) {
					return failure("transition manifest epoch does not exceed predecessor")
				}
			}
		}
	}
	return nil
}

// manifestRecovery resolves both Recoveries refs: actual bytes, byte-equal
// NormalRecovery payloads, Authority equal to the successor and Predecessors
// hashing to the manifest's predecessor set.
func manifestRecovery(m TransitionManifest, successor Hash, frames map[NormalRef][]byte) (NormalRecovery, error) {
	var payloads [][]byte
	var recovery NormalRecovery
	for _, ref := range m.Recoveries {
		b, ok := frames[ref]
		if !ok {
			return recovery, failure("transition manifest recovery bytes missing")
		}
		got, err := NormalReference(b)
		if err != nil {
			return recovery, err
		}
		r, err := DecodeNormal(b)
		if err != nil {
			return recovery, err
		}
		if got != ref {
			return recovery, failure("transition manifest recovery bytes differ")
		}
		recovery = r.Payload.(NormalRecovery)
		payloads = append(payloads, b[24+normalHeaderBytes:len(b)-4])
	}
	if !bytes.Equal(payloads[0], payloads[1]) {
		return recovery, failure("transition manifest recovery copies differ")
	}
	if h, err := NormalAuthorityHash(recovery.Authority); err != nil || h != successor {
		return recovery, failure("transition manifest recovery authority is not the successor")
	}
	if len(recovery.Predecessors) != len(m.Predecessors) {
		return recovery, failure("transition manifest recovery predecessors differ")
	}
	for _, p := range recovery.Predecessors {
		h, err := NormalAuthorityHash(p)
		if err != nil || !containsHash(m.Predecessors, h) {
			return recovery, failure("transition manifest recovery predecessors differ")
		}
	}
	return recovery, nil
}

// manifestReports resolves every listed report (direct or forwarded) and
// requires every report embedded in the recovery to equal the payload of one
// listed close report.
func manifestReports(m TransitionManifest, recovery NormalRecovery, frames map[NormalRef][]byte) error {
	var listed [][]byte
	for _, ref := range m.Reports {
		b, ok := frames[ref]
		if !ok {
			return failure("transition manifest report bytes missing")
		}
		got, err := NormalReference(b)
		if err != nil {
			return err
		}
		if got != ref {
			return failure("transition manifest report bytes differ")
		}
		r, err := DecodeNormal(b)
		if err != nil {
			return err
		}
		if f, ok := r.Payload.(ForwardedReport); ok {
			if r, err = DecodeNormal(f.Frame); err != nil {
				return err
			}
		}
		if c, ok := r.Payload.(OriginCloseReport); ok {
			p, err := marshal(c)
			if err != nil {
				return err
			}
			listed = append(listed, p)
		}
	}
	for _, c := range recovery.Reports {
		p, err := marshal(c)
		if err != nil {
			return err
		}
		found := false
		for _, l := range listed {
			found = found || bytes.Equal(l, p)
		}
		if !found {
			return failure("transition manifest omits a recovery report")
		}
	}
	return nil
}

func containsHash(hs []Hash, h Hash) bool {
	for _, x := range hs {
		if x == h {
			return true
		}
	}
	return false
}

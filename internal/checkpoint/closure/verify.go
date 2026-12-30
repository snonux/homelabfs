package closure

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Rule names the E6 rule a manifest broke.
type Rule string

const (
	RuleDecode     Rule = "decode"     // bytes are not one valid closure checkpoint object
	RuleDigest     Rule = "digest"     // payload SHA-256 is not the expected D
	RuleIdentity   Rule = "identity"   // cluster, closure or authority hash differ from the installed authority
	RuleVolumes    Rule = "volumes"    // not exactly one cut per member volume of the authority
	RuleCut        Rule = "cut"        // K is not the newest volume cut
	RuleSources    Rule = "sources"    // a listed stream is not of a member volume of this cluster
	RuleObligation Rule = "obligation" // a stream of the obligation inventory is not listed
	RuleSlots      Rule = "slots"      // slot chain is not contiguous from the predecessor's K to K
	RuleCoverage   Rule = "coverage"   // a needed frame lies outside every listed source cut
	RuleIssued     Rule = "issued"     // Unresolved is not exactly the issued grants above K
	RuleResults    Rule = "results"    // not one PENDING/INDETERMINATE observation per unresolved grant
	RuleGraph      Rule = "graph"      // an unresolved grant has no dependency node
	RuleArchive    Rule = "archive"    // an archive range lies outside its listed source cut
	RulePins       Rule = "pins"       // a pin names an unlisted stream
	RulePolicies   Rule = "policies"   // a policy ref is not a ReplicaPolicy (kind 33 is not defined yet)
	RulePromise    Rule = "promise"    // Promise is not the supplied latest promise of the authority lineage
)

// Refusal is a typed fail-closed verdict. A refused manifest grants nothing:
// no release, no staging install and no bootstrap.
type Refusal struct {
	Rule   Rule
	Detail string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("closure checkpoint refused (%s): %s", r.Rule, r.Detail)
}

func refuse(rule Rule, format string, args ...any) error {
	return &Refusal{Rule: rule, Detail: fmt.Sprintf(format, args...)}
}

// Inputs are the explicit, already verified facts the manifest is checked
// against. Authority is the installed authority at capture. Required is the
// obligation inventory: every stream of a member volume created by a node in
// S or still obligated (outside-R origins included); each must be listed.
// Predecessor is the previous published checkpoint of this closure, needed
// exactly when the manifest names one. Promise is the latest
// TransitionPromise ref of the authority lineage (absent for a genesis
// lineage); the verifier compares, it never consults a promise store.
// Transactions is the typed transaction graph of the committed view; a
// manifest may name transaction frames (kinds 40-53) only when it is set.
// Start is the start inside the same authority that a mixed manifest goes on from
// (behind.go). It is the predecessor then, and Predecessor is absent.
type Inputs struct {
	Authority   record.NormalAuthority
	Required    []record.OriginStream
	Predecessor *record.ClosureCheckpoint
	// Followed says that this manifest, by its digest, was verified beside its predecessor before
	// (as each one is before its install). A named predecessor may be absent then, and that the
	// first slot follows its cut is not looked at again. A new caller must have the same guarantee:
	// without it a gap between the two would pass. Never set it for a manifest that is only fetched.
	Followed     bool
	Promise      *record.NormalRef
	Transactions *TxnGraph
	Start        *record.MixedClosureCheckpoint
}

// VerifyObject decodes one HFSNOBJ closure checkpoint, requires its payload
// digest to be exactly d, and verifies it.
func VerifyObject(raw []byte, d record.Hash, in Inputs) (record.ClosureCheckpoint, error) {
	m, err := record.DecodeClosureCheckpoint(raw)
	if err != nil {
		return record.ClosureCheckpoint{}, refuse(RuleDecode, "%v", err)
	}
	got, err := record.ClosureCheckpointDigest(m)
	if err != nil || got != d {
		return record.ClosureCheckpoint{}, refuse(RuleDigest, "payload digest %x, want %x", got, d)
	}
	return m, Verify(m, in)
}

// Verify checks the E6 semantic rules of a decoded manifest. It is a pure
// function: it reads no disk, clock or network and verifies no referenced
// bytes (VerifyFrames does that for the slot mapping). Passing it proves the
// manifest is internally complete against the inputs, not that its
// artifacts exist, are durable, or that release is permitted.
func Verify(m record.ClosureCheckpoint, in Inputs) error {
	if err := checkIdentity(m, in.Authority); err != nil {
		return err
	}
	if err := checkVolumes(m, in.Authority); err != nil {
		return err
	}
	cuts, err := checkSources(m, in)
	if err != nil {
		return err
	}
	pred, err := before(in.Predecessor, in.Start)
	if err != nil {
		return err
	}
	if err := goesOn(m, cuts, in.Start); err != nil {
		return err
	}
	for _, check := range []func(record.ClosureCheckpoint, sourceIndex) error{
		func(m record.ClosureCheckpoint, s sourceIndex) error { return checkSlots(m, s, pred, in.Followed) },
		func(m record.ClosureCheckpoint, s sourceIndex) error { return checkPromise(m, s, in.Promise) },
		checkIssued, checkResults, checkGraph, checkArchive, checkPins, checkPolicies,
		func(m record.ClosureCheckpoint, s sourceIndex) error { return checkTransactions(m, s, in.Transactions) },
	} {
		if err := check(m, cuts); err != nil {
			return err
		}
	}
	return nil
}

func checkIdentity(m record.ClosureCheckpoint, a record.NormalAuthority) error {
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		return refuse(RuleIdentity, "authority: %v", err)
	}
	if m.Cluster != a.Cluster || m.Closure != a.Closure || m.Authority != h {
		return refuse(RuleIdentity, "manifest is not bound to the installed authority")
	}
	return nil
}

// checkVolumes requires exactly one cut per member volume, with the member's
// generation, and K equal to the newest of them; every cut shares K's
// authority hash and sequencer lifetime and lies at or below K.
func checkVolumes(m record.ClosureCheckpoint, a record.NormalAuthority) error {
	if len(m.Volumes) != len(a.Volumes) {
		return refuse(RuleVolumes, "%d volume cuts for %d member volumes", len(m.Volumes), len(a.Volumes))
	}
	newest := m.Volumes[0].Cut
	for i, v := range m.Volumes {
		if v.Volume != a.Volumes[i].Volume || v.Generation != a.Volumes[i].Generation {
			return refuse(RuleVolumes, "volume cut %d is not member volume %s", i, a.Volumes[i].Volume)
		}
		if v.Cut.Slot.Authority != m.Cut.Slot.Authority || v.Cut.Slot.Sequencer != m.Cut.Slot.Sequencer || v.Cut.Slot.Serial > m.Cut.Slot.Serial {
			return refuse(RuleCut, "volume %s cut is not in K's lineage at or below K", v.Volume)
		}
		if v.Cut.Slot.Serial > newest.Slot.Serial {
			newest = v.Cut
		}
	}
	if newest != m.Cut {
		return refuse(RuleCut, "K is not the newest volume cut")
	}
	return nil
}

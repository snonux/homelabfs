package txconformance

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Oracle is the external anchored-ID/result oracle. It keeps its own flat
// path model of the expected namespace, never the target's structures, and a
// ledger of every anchored ID: the one protected digest, the one terminal
// outcome and whether its effect has been applied. It is safe for concurrent
// use by several origins. Docs: Transactions.md
// "Failure cases and verification obligations" (invariants 1, 3 and 5).
type Oracle struct {
	mu       sync.Mutex
	expected State
	pins     map[fsapi.ObjectID]int
	ids      map[fsapi.TransactionID]*idRecord
}

type idRecord struct {
	originals map[fsapi.Digest]fsapi.OriginalRequest
	digest    fsapi.Digest
	claimed   bool
	terminal  *fsapi.TransactionOutcome
}

// NewOracle adopts a target's initial snapshot after checking that it is
// exactly the fixture: the same entries, kinds, bytes, owners and modes, and
// every seeded object homed in its creating volume.
func NewOracle(fx Fixture, initial State) (*Oracle, error) {
	want := 0
	for _, volume := range fx.Volumes {
		for _, node := range volume.Nodes {
			want++
			if err := checkSeed(volume.Volume, node, initial); err != nil {
				return nil, err
			}
		}
	}
	if len(initial.Entries) != want {
		return nil, fmt.Errorf("initial snapshot has %d entries, fixture %d", len(initial.Entries), want)
	}
	o := &Oracle{expected: cloneState(initial), pins: map[fsapi.ObjectID]int{}, ids: map[fsapi.TransactionID]*idRecord{}}
	return o, o.Check(initial)
}

func checkSeed(volume fsapi.UUID, node Node, s State) error {
	object, ok := s.Entries[VolumePath{volume, node.Path}]
	if !ok {
		return fmt.Errorf("seed %s missing", node.Path)
	}
	state := s.Objects[object]
	want := ObjectState{Kind: node.Kind, UID: node.UID, GID: node.GID, Mode: node.Mode, Nlink: 1, Symlink: node.Target}
	if node.Kind == fsapi.Regular {
		want.Hash = sha256.Sum256([]byte(node.Data))
	}
	if object.Home != volume || !sameObject(want, state) {
		return fmt.Errorf("seed %s: home %v state %+v, want %+v", node.Path, object.Home, state, want)
	}
	return nil
}

func sameObject(want, got ObjectState) bool {
	if want.Kind == fsapi.Directory {
		want.Nlink, got.Nlink = 0, 0
	}
	return want == got
}

func cloneState(s State) State {
	return State{Entries: maps.Clone(s.Entries), Objects: maps.Clone(s.Objects), Generation: s.Generation}
}

// Expected returns a copy of the oracle's expected visible state.
func (o *Oracle) Expected() State {
	o.mu.Lock()
	defer o.mu.Unlock()
	return cloneState(o.expected)
}

// Lookup returns the expected object at p.
func (o *Oracle) Lookup(p VolumePath) (fsapi.ObjectID, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	object, ok := o.expected.Entries[p]
	return object, ok
}

// Check compares a snapshot with the expected state: identical entries, the
// same live objects (no premature reclaim, no leak) with identical state, and
// a visibility generation that never decreases.
func (o *Oracle) Check(s State) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s.Generation < o.expected.Generation {
		return fmt.Errorf("visibility generation went back from %d to %d", o.expected.Generation, s.Generation)
	}
	for path, want := range o.expected.Entries {
		if got, ok := s.Entries[path]; !ok || got != want {
			return fmt.Errorf("entry %v/%s: got %v (present %t), want %v", path.Volume, path.Path, got, ok, want)
		}
	}
	for path := range s.Entries {
		if _, ok := o.expected.Entries[path]; !ok {
			return fmt.Errorf("unexpected entry %v/%s", path.Volume, path.Path)
		}
	}
	for object, want := range o.expected.Objects {
		got, ok := s.Objects[object]
		if !ok {
			return fmt.Errorf("object %v missing (premature reclaim or lost install)", object)
		}
		if !sameObject(want, got) {
			return fmt.Errorf("object %v: got %+v, want %+v", object, got, want)
		}
	}
	if len(s.Objects) != len(o.expected.Objects) {
		return fmt.Errorf("snapshot has %d live objects, expected %d (leak)", len(s.Objects), len(o.expected.Objects))
	}
	o.expected.Generation = s.Generation
	return nil
}

// Submitted records the original bytes sent for an anchored ID. Several
// origins may send different bytes for one ID; the oracle keeps every one by
// digest, because only the anchor decides which claim wins.
func (o *Oracle) Submitted(original fsapi.OriginalRequest) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.submitted(original)
}

func (o *Oracle) submitted(original fsapi.OriginalRequest) {
	id := original.Spec().ID
	rec, ok := o.ids[id]
	if !ok {
		rec = &idRecord{originals: map[fsapi.Digest]fsapi.OriginalRequest{}}
		o.ids[id] = rec
	}
	rec.originals[original.Digest()] = original
}

// Observe checks one Execute/GetStatus/Cancel reply for request bytes sent as
// sent, and applies a first COMMITTED outcome to the expected state exactly once.
func (o *Oracle) Observe(sent fsapi.OriginalRequest, out fsapi.TransactionOutcome) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := out.Validate(); err != nil {
		return err
	}
	id := sent.Spec().ID
	if out.ID != id {
		return fmt.Errorf("reply for %d answers %d", id.Number, out.ID.Number)
	}
	o.submitted(sent)
	rec := o.ids[id]
	if out.Claimed {
		if rec.claimed && rec.digest != out.RequestDigest {
			return fmt.Errorf("id %d: two protected digests", id.Number)
		}
		rec.claimed, rec.digest = true, out.RequestDigest
	}
	conflict := out.State == fsapi.Rejected && out.Code == fsapi.IDConflict
	if conflict != (out.Claimed && out.RequestDigest != sent.Digest()) {
		return fmt.Errorf("id %d: ID_CONFLICT must answer exactly the foreign-digest replies", id.Number)
	}
	if !ledgerTerminal(out) {
		return o.nonterminal(rec, out)
	}
	if rec.terminal != nil {
		if !sameTerminal(*rec.terminal, out) {
			return fmt.Errorf("id %d: terminal outcome changed from %s to %s", id.Number, describe(*rec.terminal), describe(out))
		}
		return nil
	}
	copied := out
	rec.terminal = &copied
	if out.State == fsapi.Committed {
		// Apply the bytes that won the claim, not the first ones submitted.
		winner, ok := rec.originals[out.RequestDigest]
		if !ok {
			return fmt.Errorf("id %d: committed digest matches no submitted original", id.Number)
		}
		return o.apply(winner.Spec(), *out.Result)
	}
	return nil
}

func (o *Oracle) nonterminal(rec *idRecord, out fsapi.TransactionOutcome) error {
	if out.State == fsapi.Pending && rec.terminal != nil {
		return fmt.Errorf("id %d: PENDING after terminal %s", out.ID.Number, describe(*rec.terminal))
	}
	if out.State == fsapi.Rejected && out.Code == fsapi.UnknownID && rec.claimed {
		return fmt.Errorf("id %d: UNKNOWN_ID for a protected claim", out.ID.Number)
	}
	return nil
}

// Terminal returns the recorded terminal outcome for id, if any.
func (o *Oracle) Terminal(id fsapi.TransactionID) (fsapi.TransactionOutcome, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	rec, ok := o.ids[id]
	if !ok || rec.terminal == nil {
		return fsapi.TransactionOutcome{}, false
	}
	return *rec.terminal, true
}

// ledgerTerminal reports outcomes that are the claim's own immutable result.
// ID_CONFLICT answers different bytes; UNKNOWN_ID and RETIRED_ID answer an
// identity, not a claim; PENDING and INDETERMINATE are not terminal.
func ledgerTerminal(out fsapi.TransactionOutcome) bool {
	switch out.State {
	case fsapi.Committed, fsapi.Aborted:
		return true
	case fsapi.Rejected:
		return out.Claimed && out.Code != fsapi.IDConflict
	}
	return false
}

func sameTerminal(a, b fsapi.TransactionOutcome) bool {
	if a.State != b.State || a.Code != b.Code || a.RequestDigest != b.RequestDigest {
		return false
	}
	if (a.Result == nil) != (b.Result == nil) || (a.AbortDecision == nil) != (b.AbortDecision == nil) {
		return false
	}
	if a.AbortDecision != nil && *a.AbortDecision != *b.AbortDecision {
		return false
	}
	if a.Result == nil {
		return true
	}
	ra, rb := a.Result, b.Result
	sameReplaced := (ra.Replaced == nil) == (rb.Replaced == nil) && (ra.Replaced == nil || *ra.Replaced == *rb.Replaced)
	return ra.Object == rb.Object && sameReplaced && ra.Decision == rb.Decision && ra.Visibility == rb.Visibility
}

func describe(o fsapi.TransactionOutcome) string {
	return fmt.Sprintf("{state %d code %d stage %d uncertainty %d}", o.State, o.Code, o.Stage, o.Uncertainty)
}

func endpointPath(e fsapi.Endpoint) VolumePath {
	return VolumePath{Volume: e.Volume, Path: strings.Join(e.Components, "/")}
}

// apply computes the committed effect from the oracle's own model and checks
// the receipt's moved/linked and replaced object IDs against it.
func (o *Oracle) apply(spec fsapi.TransactionSpec, result fsapi.CommittedResult) error {
	src, dst := endpointPath(spec.Source), endpointPath(spec.Destination)
	object, ok := o.expected.Entries[src]
	if !ok {
		return fmt.Errorf("committed %d but the oracle has no source %s", spec.ID.Number, src.Path)
	}
	if result.Object != object {
		return fmt.Errorf("committed %d moved %v, oracle expects %v", spec.ID.Number, result.Object, object)
	}
	replaced, exists := o.expected.Entries[dst]
	if exists && replaced == object {
		if result.Replaced != nil {
			return fmt.Errorf("same-object rename %d reported a replacement", spec.ID.Number)
		}
		return nil
	}
	if exists != (result.Replaced != nil) || exists && *result.Replaced != replaced {
		return fmt.Errorf("committed %d replacement mismatch", spec.ID.Number)
	}
	if exists {
		delete(o.expected.Entries, dst)
		o.dropLink(replaced)
	}
	if spec.Operation == fsapi.Link {
		o.expected.Entries[dst] = object
		o.bumpLink(object, 1)
		return nil
	}
	o.move(src, dst)
	return nil
}

// move renames src and every descendant path to dst.
func (o *Oracle) move(src, dst VolumePath) {
	moved := map[VolumePath]fsapi.ObjectID{}
	for path, object := range o.expected.Entries {
		if path.Volume != src.Volume {
			continue
		}
		if path.Path == src.Path || strings.HasPrefix(path.Path, src.Path+"/") {
			moved[VolumePath{dst.Volume, dst.Path + strings.TrimPrefix(path.Path, src.Path)}] = object
			delete(o.expected.Entries, path)
		}
	}
	maps.Copy(o.expected.Entries, moved)
}

func (o *Oracle) bumpLink(object fsapi.ObjectID, delta int) {
	state := o.expected.Objects[object]
	state.Nlink = uint64(int(state.Nlink) + delta)
	o.expected.Objects[object] = state
}

// dropLink removes one name of object; it stays live while handles pin it. A
// directory has exactly one name, whatever link count the platform reports.
func (o *Oracle) dropLink(object fsapi.ObjectID) {
	if state := o.expected.Objects[object]; state.Kind == fsapi.Directory {
		state.Nlink = 1
		o.expected.Objects[object] = state
	}
	o.bumpLink(object, -1)
	o.reclaim(object)
}

func (o *Oracle) reclaim(object fsapi.ObjectID) {
	if o.expected.Objects[object].Nlink == 0 && o.pins[object] == 0 {
		delete(o.expected.Objects, object)
	}
}

// Wrote records a successful ordinary write of data through any alias.
func (o *Oracle) Wrote(object fsapi.ObjectID, data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	state := o.expected.Objects[object]
	state.Hash = sha256.Sum256(data)
	o.expected.Objects[object] = state
}

// Chmodded records a successful mode change through any alias.
func (o *Oracle) Chmodded(object fsapi.ObjectID, mode uint16) {
	o.mu.Lock()
	defer o.mu.Unlock()
	state := o.expected.Objects[object]
	state.Mode = mode
	o.expected.Objects[object] = state
}

// Unlinked records a successful ordinary unlink of path.
func (o *Oracle) Unlinked(path VolumePath) {
	o.mu.Lock()
	defer o.mu.Unlock()
	object := o.expected.Entries[path]
	delete(o.expected.Entries, path)
	o.dropLink(object)
}

// Pinned records an opened handle or mapping on object.
func (o *Oracle) Pinned(object fsapi.ObjectID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pins[object]++
}

// Unpinned records a closed handle; an unlinked object is then reclaimed.
func (o *Oracle) Unpinned(object fsapi.ObjectID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pins[object]--
	o.reclaim(object)
}

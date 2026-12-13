package emergency

import "fmt"

// Writers and readers of the shared checkpoint/exit encodings. Writers run
// on validated values; readers check counts against caps and the remaining
// input before allocating and leave value rules to Validate.

func (w *writer) objectID(id ObjectID) {
	w.uuid(id.Home)
	w.uuid(id.Allocation)
}

func (w *writer) objectIDs(set []ObjectID) {
	w.u32(uint32(len(set)))
	for _, id := range set {
		w.objectID(id)
	}
}

func (w *writer) visibility(v Visibility) {
	w.uuid(v.Affinity.Closure)
	w.u64(v.Affinity.ManifestVersion)
	w.raw(v.Affinity.ManifestSHA256[:])
	w.u64(v.Generation)
}

func (w *writer) visibilities(set []Visibility) {
	w.u32(uint32(len(set)))
	for _, v := range set {
		w.visibility(v)
	}
}

func (w *writer) closureKeys(set []ClosureKey) {
	w.u32(uint32(len(set)))
	for _, k := range set {
		w.closureKey(k)
	}
}

func (w *cwriter) recordRef(r RecordRef, minor uint16) {
	b, err := r.Encode(minor)
	if err != nil {
		w.fail(err)
		return
	}
	w.raw(b)
}

func (w *cwriter) authorityRefs(set []AuthorityRef) {
	w.u32(uint32(len(set)))
	for _, a := range set {
		w.authorityRef(a)
	}
}

func (w *cwriter) acceptance(a CheckpointAcceptance, minor uint16) {
	w.u8(a.Tag)
	w.uuid(a.Volume)
	w.uuid(a.Checkpoint)
	w.objectRef(a.Manifest)
	w.recordRef(a.Acceptance, minor)
	if a.Tag == AcceptanceEmergency {
		w.recordRef(a.Protection, minor)
	}
}

func (w *cwriter) acceptances(set []CheckpointAcceptance, minor uint16) {
	w.u32(uint32(len(set)))
	for _, a := range set {
		w.acceptance(a, minor)
	}
}

func (w *cwriter) pairReceipt(p PairReceipt, minor uint16) {
	w.nodeLaunch(p.Node)
	w.positions(p.Durable)
	w.recordRefs(p.Records, minor)
	w.objectRefs(p.Objects)
	w.files(p.Files)
	w.objectRef(p.Checkpoint)
}

func (w *cwriter) pairReceipts(set []PairReceipt, minor uint16) {
	w.u32(uint32(len(set)))
	for _, p := range set {
		w.pairReceipt(p, minor)
	}
}

func (w *cwriter) coverage(c Coverage2, minor uint16) {
	w.uuid(c.Replica)
	w.optionalUUID(c.Incarnation)
	w.u8(c.Method)
	w.positions(c.Through)
	w.objectRef(c.Source)
	w.recordRefs(c.Suffix, minor)
	w.recordRefs(c.Pins, minor)
}

// historiesOf writes the histories of the minor.
func (w *cwriter) historiesOf(h20 []History, h21 []History3, minor uint16) {
	if minor == Minor20 {
		w.u32(uint32(len(h20)))
		for _, h := range h20 {
			w.history(h)
		}
		return
	}
	w.u32(uint32(len(h21)))
	for _, h := range h21 {
		w.history3(h)
	}
}

func (w *cwriter) obligation(o Obligation, minor uint16) {
	w.uuid(o.Replica)
	w.historiesOf(o.Histories, o.Histories3, minor)
	w.u8(o.Literal)
	w.u32(uint32(len(o.Coverage)))
	for _, c := range o.Coverage {
		w.coverage(c, minor)
	}
	w.recordRefs(o.Pins, minor)
}

func (w *cwriter) obligations(set []Obligation, minor uint16) {
	w.u32(uint32(len(set)))
	for _, o := range set {
		w.obligation(o, minor)
	}
}

// blobs writes array<blob> with u32 lengths.
func (w *writer) blobs(set [][]byte) {
	w.u32(uint32(len(set)))
	for _, b := range set {
		w.u32(uint32(len(b)))
		w.raw(b)
	}
}

func (r *reader) objectIDs(max int) []ObjectID {
	n := r.count(max, 2*uuidLen)
	if n == 0 {
		return nil
	}
	out := make([]ObjectID, n)
	for i := range out {
		out[i] = ObjectID{Home: r.uuid(), Allocation: r.uuid()}
	}
	return out
}

func (r *reader) visibility() Visibility {
	v := Visibility{Affinity: AffinityRef{Closure: r.uuid(), ManifestVersion: r.u64(), ManifestSHA256: r.hash()}}
	v.Generation = r.u64()
	return v
}

func (r *reader) visibilities() []Visibility {
	n := r.count(MaxClosures, visibilityLen)
	if n == 0 {
		return nil
	}
	out := make([]Visibility, n)
	for i := range out {
		out[i] = r.visibility()
	}
	return out
}

func (r *reader) closureKeys() []ClosureKey {
	n := r.count(MaxClosures, uuidLen+8+4)
	if n == 0 {
		return nil
	}
	out := make([]ClosureKey, n)
	for i := range out {
		out[i] = r.closureKey()
	}
	return out
}

// authorityRefs reads an authority vector of at most max entries. Tags are
// checked before each body; body rules are left to Validate.
func (r *reader) authorityRefs(minor uint16, max int) []AuthorityRef {
	n := r.count(max, minAuthorityRef)
	if n == 0 {
		return nil
	}
	out := make([]AuthorityRef, n)
	for i := range out {
		out[i] = r.authorityRef(minor)
	}
	return out
}

// minAcceptance is the smallest acceptance: tag, two UUIDs, a manifest ref
// and one RecordRef.
const minAcceptance = 1 + 2*uuidLen + ObjectRefLength + minRecordRef

func (r *reader) acceptance(minor uint16) CheckpointAcceptance {
	a := CheckpointAcceptance{Tag: r.u8()}
	if r.err != nil {
		return CheckpointAcceptance{}
	}
	if err := checkAcceptanceTag(a.Tag, minor); err != nil {
		r.err = err
		return CheckpointAcceptance{}
	}
	a.Volume, a.Checkpoint, a.Manifest = r.uuid(), r.uuid(), r.objectRef()
	a.Acceptance = r.recordRef(minor)
	if a.Tag == AcceptanceEmergency {
		a.Protection = r.recordRef(minor)
	}
	return a
}

func (r *reader) acceptances(minor uint16) []CheckpointAcceptance {
	n := r.count(MaxArray, minAcceptance)
	if n == 0 {
		return nil
	}
	out := make([]CheckpointAcceptance, n)
	for i := range out {
		out[i] = r.acceptance(minor)
	}
	return out
}

const minPairReceipt = nodeLaunchLen + 4 + 4 + 4 + 4 + ObjectRefLength

func (r *reader) pairReceipts(minor uint16) []PairReceipt {
	n := r.count(2*MaxClosures, minPairReceipt)
	if n == 0 {
		return nil
	}
	out := make([]PairReceipt, n)
	for i := range out {
		p := PairReceipt{Node: r.nodeLaunch(), Durable: r.positions(MaxArray)}
		p.Records = r.recordRefs(minor)
		p.Objects = r.objectRefs()
		p.Files = r.files()
		p.Checkpoint = r.objectRef()
		out[i] = p
	}
	return out
}

const minCoverage = uuidLen + 1 + 1 + 4 + ObjectRefLength + 4 + 4

func (r *reader) coverage(minor uint16) Coverage2 {
	c := Coverage2{Replica: r.uuid(), Incarnation: r.optionalUUID(), Method: r.u8()}
	c.Through = r.positions(MaxArray)
	c.Source = r.objectRef()
	c.Suffix = r.recordRefs(minor)
	c.Pins = r.recordRefs(minor)
	return c
}

// historiesOf reads the histories of the minor.
func (r *reader) historiesOf(minor uint16) ([]History, []History3) {
	if minor == Minor20 {
		return r.histories(), nil
	}
	return nil, r.histories3()
}

const minObligation = uuidLen + 4 + 1 + 4 + 4

func (r *reader) obligation(minor uint16) Obligation {
	o := Obligation{Replica: r.uuid()}
	o.Histories, o.Histories3 = r.historiesOf(minor)
	o.Literal = r.u8()
	if n := r.count(MaxArray, minCoverage); n > 0 {
		o.Coverage = make([]Coverage2, n)
		for i := range o.Coverage {
			o.Coverage[i] = r.coverage(minor)
		}
	}
	o.Pins = r.recordRefs(minor)
	return o
}

func (r *reader) obligations(minor uint16) []Obligation {
	n := r.count(MaxArray, minObligation)
	if n == 0 {
		return nil
	}
	out := make([]Obligation, n)
	for i := range out {
		out[i] = r.obligation(minor)
	}
	return out
}

// blobs reads array<blob>: at most max blobs, each 1..maxLen bytes.
func (r *reader) blobs(max, maxLen int) [][]byte {
	n := r.count(max, 4+1)
	if n == 0 {
		return nil
	}
	out := make([][]byte, n)
	for i := range out {
		l := r.u32()
		if r.err == nil && (l == 0 || uint64(l) > uint64(maxLen)) {
			r.err = fmt.Errorf("%w: blob of %d bytes", ErrBound, l)
		}
		if b := r.take(int(l)); b != nil {
			out[i] = append([]byte(nil), b...)
		}
	}
	return out
}

package emergency

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// cwriter is the control-object writer: a writer with a sticky error for
// the elements whose encoding can fail (RecordRef, NormalRef). Encoders
// validate first, so an error here means an invalid value slipped through.
type cwriter struct {
	writer
	err error
}

func (w *cwriter) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

func (w *writer) originStream(s record.OriginStream) {
	for _, id := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		w.uuid(UUID(id))
	}
	w.u64(s.Epoch)
	w.uuid(UUID(s.Origin))
	w.uuid(UUID(s.Journal))
}

func (w *cwriter) normalRef(n record.NormalRef) {
	b, err := normalRefBytes(n)
	if err != nil {
		w.fail(err)
		return
	}
	w.raw(b)
}

func (w *cwriter) recordRefs(set []RecordRef, minor uint16) {
	w.u32(uint32(len(set)))
	for _, r := range set {
		b, err := r.Encode(minor)
		if err != nil {
			w.fail(err)
			return
		}
		w.raw(b)
	}
}

func (w *cwriter) cut(c Cut) {
	w.u8(c.Tag)
	if c.Tag == CutEmergency {
		w.position(c.Position)
		return
	}
	s := c.Selected.Slot
	w.raw(s.Authority[:])
	w.uuid(UUID(s.Sequencer.Node))
	w.uuid(UUID(s.Sequencer.Incarnation))
	w.u64(s.Serial)
	w.normalRef(c.Selected.Certificate)
}

func (w *cwriter) cuts(set []Cut) {
	w.u32(uint32(len(set)))
	for _, c := range set {
		w.cut(c)
	}
}

func (w *cwriter) sourceCut(s record.SourceCut) {
	w.originStream(s.Stream)
	w.u64(s.Anchor)
	w.u64(s.Through)
	if s.Last == nil {
		w.u8(0)
		return
	}
	w.u8(1)
	w.normalRef(*s.Last)
}

func (w *writer) optionalObjectRef(r *ObjectRef) {
	if r == nil {
		w.u8(0)
		return
	}
	w.u8(1)
	w.objectRef(*r)
}

func (w *writer) optionalNodeLaunch(n *NodeLaunch) {
	if n == nil {
		w.u8(0)
		return
	}
	w.u8(1)
	w.nodeLaunch(*n)
}

func (w *cwriter) history(h History) {
	w.uuid(h.Volume)
	w.positions(h.Predecessors)
	w.position(h.Selected)
	w.recordRefs(h.Suffix, Minor20)
	w.optionalObjectRef(h.Baseline)
}

func (w *cwriter) history3(h History3) {
	w.uuid(h.Volume)
	w.cuts(h.Predecessors)
	w.cut(h.Selected)
	w.u32(uint32(len(h.Sources)))
	for _, s := range h.Sources {
		w.sourceCut(s)
	}
	w.recordRefs(h.Suffix, Minor21)
	if h.Baseline == nil {
		w.u8(0)
		return
	}
	w.u8(1)
	w.u8(h.Baseline.Tag)
	if h.Baseline.Tag == CutEmergency {
		w.objectRef(h.Baseline.Object)
	} else {
		w.normalObjectRef(h.Baseline.Normal)
	}
}

func (w *writer) exclusion(e Exclusion) {
	w.u8(e.Tag)
	if e.Tag == CutEmergency {
		w.position(e.Position)
		return
	}
	w.originStream(e.Stream)
	w.u64(e.After)
}

func (w *cwriter) coordination(c Coordination, minor uint16) {
	w.uuid(c.Lineage)
	w.uuids(c.Predecessors)
	w.raw(c.ConfigurationSHA256[:])
	w.recordRefs(c.Promises, minor)
}

func (w *writer) launches(set []NodeLaunch) {
	w.u32(uint32(len(set)))
	for _, l := range set {
		w.nodeLaunch(l)
	}
}

func (w *writer) viewDomains(set []ViewDomain) {
	w.u32(uint32(len(set)))
	for _, d := range set {
		w.nodeLaunch(d.Launch)
		w.uuids(d.ServingGenerations)
		w.uuids(d.Views)
	}
}

func (w *writer) artifact(a ArtifactV1) {
	w.u16(a.Kind)
	w.uuid(a.ID)
	w.u64(a.Length)
	w.raw(a.SHA256[:])
}

func (w *writer) observation(o PolicyObservation) {
	w.u64(o.RegistryRevision)
	w.u64(o.ModificationRevision)
	w.raw(o.PolicySHA256[:])
	w.u8(o.Source)
	w.u8(o.Mode)
	w.u32(uint32(len(o.LossHolds)))
	for _, h := range o.LossHolds {
		w.uuid(h.Closure)
		w.uuid(h.Transition)
	}
}

func (w *writer) namespaces(set []Namespace) {
	w.u32(uint32(len(set)))
	for _, n := range set {
		w.uuid(n.Registry)
		w.u64(n.Serial)
	}
}

func (w *writer) objectRefs(set []ObjectRef) {
	w.u32(uint32(len(set)))
	for _, r := range set {
		w.objectRef(r)
	}
}

func (r *reader) originStream() record.OriginStream {
	s := record.OriginStream{Cluster: record.UUID(r.uuid()), Volume: record.UUID(r.uuid()),
		Generation: record.UUID(r.uuid()), Configuration: record.UUID(r.uuid())}
	s.Epoch = r.u64()
	s.Origin, s.Journal = record.UUID(r.uuid()), record.UUID(r.uuid())
	return s
}

func (r *reader) normalRef() record.NormalRef {
	b := r.take(record.NormalRefSize)
	if r.err != nil {
		return record.NormalRef{}
	}
	n, err := record.DecodeNormalRef(b)
	if err != nil {
		r.err = fmt.Errorf("%w: normal ref: %v", ErrValue, err)
		return record.NormalRef{}
	}
	return n
}

// minRecordRef is the smallest RecordRef: tags, stream kind, two absent
// optionals, a Position and a hash.
const minRecordRef = 2 + 1 + 2 + positionLen + 32

func (r *reader) recordRefs(minor uint16) []RecordRef {
	n := r.count(MaxArray, minRecordRef)
	if n == 0 {
		return nil
	}
	out := make([]RecordRef, n)
	for i := range out {
		out[i] = r.recordRef(minor)
	}
	return out
}

func (r *reader) cut() Cut {
	c := Cut{Tag: r.u8()}
	switch {
	case r.err != nil:
		return Cut{}
	case c.Tag == CutEmergency:
		c.Position = r.position()
	case c.Tag == CutNormal3:
		s := &c.Selected.Slot
		s.Authority = record.Hash(r.hash())
		s.Sequencer = record.Launch{Node: record.UUID(r.uuid()), Incarnation: record.UUID(r.uuid())}
		s.Serial = r.u64()
		c.Selected.Certificate = r.normalRef()
	default:
		r.err = fmt.Errorf("%w: cut tag %d", ErrUnsupportedTag, c.Tag)
	}
	return c
}

func (r *reader) cuts() []Cut {
	n := r.count(MaxArray, 1+positionLen)
	if n == 0 {
		return nil
	}
	out := make([]Cut, n)
	for i := range out {
		out[i] = r.cut()
	}
	return out
}

func (r *reader) sourceCut() record.SourceCut {
	s := record.SourceCut{Stream: r.originStream(), Anchor: r.u64(), Through: r.u64()}
	switch r.u8() {
	case 0:
	case 1:
		last := r.normalRef()
		s.Last = &last
	default:
		if r.err == nil {
			r.err = fmt.Errorf("%w: optional presence byte", ErrValue)
		}
	}
	return s
}

// present reads a strict 0/1 optional presence byte.
func (r *reader) present() bool {
	switch v := r.u8(); {
	case r.err != nil:
		return false
	case v == 1:
		return true
	case v != 0:
		r.err = fmt.Errorf("%w: optional presence byte", ErrValue)
	}
	return false
}

func (r *reader) optionalObjectRef() *ObjectRef {
	if !r.present() {
		return nil
	}
	ref := r.objectRef()
	return &ref
}

func (r *reader) optionalNodeLaunch() *NodeLaunch {
	if !r.present() {
		return nil
	}
	n := r.nodeLaunch()
	return &n
}

func (r *reader) history() History {
	h := History{Volume: r.uuid(), Predecessors: r.positions(MaxArray), Selected: r.position()}
	h.Suffix = r.recordRefs(Minor20)
	h.Baseline = r.optionalObjectRef()
	return h
}

func (r *reader) histories() []History {
	n := r.count(MaxClosureVolumes*MaxClosures, uuidLen+4+positionLen+4+1)
	if n == 0 {
		return nil
	}
	out := make([]History, n)
	for i := range out {
		out[i] = r.history()
	}
	return out
}

func (r *reader) history3() History3 {
	h := History3{Volume: r.uuid(), Predecessors: r.cuts(), Selected: r.cut()}
	if n := r.count(MaxArray, originStreamLen+17); n > 0 {
		h.Sources = make([]record.SourceCut, n)
		for i := range h.Sources {
			h.Sources[i] = r.sourceCut()
		}
	}
	h.Suffix = r.recordRefs(Minor21)
	if !r.present() {
		return h
	}
	b := &BaselineRef{Tag: r.u8()}
	switch {
	case r.err != nil:
	case b.Tag == CutEmergency:
		b.Object = r.objectRef()
	case b.Tag == CutNormal3:
		b.Normal = r.normalObjectRef()
	default:
		r.err = fmt.Errorf("%w: baseline tag %d", ErrUnsupportedTag, b.Tag)
	}
	h.Baseline = b
	return h
}

func (r *reader) histories3() []History3 {
	n := r.count(MaxClosureVolumes*MaxClosures, uuidLen+4+1+positionLen+4+4+1)
	if n == 0 {
		return nil
	}
	out := make([]History3, n)
	for i := range out {
		out[i] = r.history3()
	}
	return out
}

func (r *reader) exclusion() Exclusion {
	e := Exclusion{Tag: r.u8()}
	switch {
	case r.err != nil:
	case e.Tag == CutEmergency:
		e.Position = r.position()
	case e.Tag == CutNormal3:
		e.Stream, e.After = r.originStream(), r.u64()
	default:
		r.err = fmt.Errorf("%w: exclusion tag %d", ErrUnsupportedTag, e.Tag)
	}
	return e
}

func (r *reader) exclusions() []Exclusion {
	n := r.count(MaxArray, 1+positionLen)
	if n == 0 {
		return nil
	}
	out := make([]Exclusion, n)
	for i := range out {
		out[i] = r.exclusion()
	}
	return out
}

func (r *reader) coordination(minor uint16) Coordination {
	c := Coordination{Lineage: r.uuid(), Predecessors: r.uuids(MaxArray), ConfigurationSHA256: r.hash()}
	c.Promises = r.recordRefs(minor)
	return c
}

func (r *reader) launches(max int) []NodeLaunch {
	n := r.count(max, nodeLaunchLen)
	if n == 0 {
		return nil
	}
	out := make([]NodeLaunch, n)
	for i := range out {
		out[i] = r.nodeLaunch()
	}
	return out
}

func (r *reader) viewDomains() []ViewDomain {
	n := r.count(MaxArray, nodeLaunchLen+8)
	if n == 0 {
		return nil
	}
	out := make([]ViewDomain, n)
	for i := range out {
		out[i] = ViewDomain{Launch: r.nodeLaunch(), ServingGenerations: r.uuids(MaxArray), Views: r.uuids(MaxArray)}
	}
	return out
}

func (r *reader) artifact() ArtifactV1 {
	return ArtifactV1{Kind: r.u16(), ID: r.uuid(), Length: r.u64(), SHA256: r.hash()}
}

func (r *reader) observation() PolicyObservation {
	o := PolicyObservation{RegistryRevision: r.u64(), ModificationRevision: r.u64(), PolicySHA256: r.hash()}
	o.Source, o.Mode = r.u8(), r.u8()
	if n := r.count(MaxArray, 2*uuidLen); n > 0 {
		o.LossHolds = make([]LossHold, n)
		for i := range o.LossHolds {
			o.LossHolds[i] = LossHold{Closure: r.uuid(), Transition: r.uuid()}
		}
	}
	return o
}

func (r *reader) namespaces() []Namespace {
	n := r.count(MaxNamespaceBars, namespaceLen)
	if n == 0 {
		return nil
	}
	out := make([]Namespace, n)
	for i := range out {
		out[i] = Namespace{Registry: r.uuid(), Serial: r.u64()}
	}
	return out
}

func (r *reader) objectRefs() []ObjectRef {
	n := r.count(MaxArray, ObjectRefLength)
	if n == 0 {
		return nil
	}
	out := make([]ObjectRef, n)
	for i := range out {
		out[i] = r.objectRef()
	}
	return out
}

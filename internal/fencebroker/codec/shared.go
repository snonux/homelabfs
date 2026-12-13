package codec

import (
	"bytes"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	maxVector   = 64
	maxSet      = 4096
	minObject   = 24
	maxObject   = 4194304
	maxExternal = 1 << 30
	authMin     = 16*3 + 8 + 16*2 + 4 + 16*3 + 8 + 16*2 // smallest Authority encoding
)

func sortedUUIDs(v []record.UUID, lo, hi int) bool {
	if len(v) < lo || len(v) > hi {
		return false
	}
	for i, u := range v {
		if u == (record.UUID{}) || (i > 0 && bytes.Compare(v[i-1][:], u[:]) >= 0) {
			return false
		}
	}
	return true
}

func isZero(v any) bool { return reflect.ValueOf(v).IsZero() }

// validAuthority applies the Journal-format Authority rules.
func validAuthority(a record.Authority) bool {
	var zero record.UUID
	return a.Volume != zero && a.Generation != zero && a.Configuration != zero &&
		a.Owner != zero && a.Partner != zero && a.Owner != a.Partner &&
		sortedUUIDs(a.Members, 3, maxSet) &&
		slices.Contains(a.Members, a.Owner) && slices.Contains(a.Members, a.Partner) &&
		a.CoordinatorTerm >= 1 && a.OwnerIncarnation != zero && a.PartnerIncarnation != zero
}

// validAuthorities requires 1..64 valid authorities sorted uniquely by volume.
func validAuthorities(v []record.Authority) bool {
	if len(v) < 1 || len(v) > maxVector {
		return false
	}
	for i, a := range v {
		if !validAuthority(a) || (i > 0 && bytes.Compare(v[i-1].Volume[:], a.Volume[:]) >= 0) {
			return false
		}
	}
	return true
}

func writeAuthority(w *writer, a record.Authority) {
	w.uuid(a.Volume)
	w.uuid(a.Generation)
	w.uuid(a.Configuration)
	w.u64(a.Epoch)
	w.uuid(a.Owner)
	w.uuid(a.Partner)
	w.uuids(a.Members)
	w.u64(a.CoordinatorTerm)
	w.uuid(a.OwnerIncarnation)
	w.uuid(a.PartnerIncarnation)
}

func readAuthority(r *reader) record.Authority {
	return record.Authority{
		Volume: r.uuid(), Generation: r.uuid(), Configuration: r.uuid(), Epoch: r.u64(),
		Owner: r.uuid(), Partner: r.uuid(), Members: r.uuids(maxSet),
		CoordinatorTerm: r.u64(), OwnerIncarnation: r.uuid(), PartnerIncarnation: r.uuid(),
	}
}

// appendAuthority appends one validated Authority encoding.
func appendAuthority(b []byte, a record.Authority) ([]byte, error) {
	if !validAuthority(a) {
		return nil, ErrMalformed
	}
	w := &writer{b: b}
	writeAuthority(w, a)
	return w.b, nil
}

func writeAuthorities(w *writer, v []record.Authority) {
	w.count(len(v))
	for _, a := range v {
		writeAuthority(w, a)
	}
}

func readAuthorities(r *reader) []record.Authority {
	n := r.count(maxVector, authMin)
	if n == 0 {
		return nil
	}
	v := make([]record.Authority, n)
	for i := range v {
		v[i] = readAuthority(r)
	}
	return v
}

func validLaunch(l NodeLaunch) bool {
	var zero record.UUID
	return l.Node != zero && l.Incarnation != zero && l.Launch != zero
}

func writeTarget(w *writer, t Target) {
	w.uuid(t.VM)
	w.uuid(t.Launch.Node)
	w.uuid(t.Launch.Incarnation)
	w.uuid(t.Launch.Launch)
}

func readTarget(r *reader) Target {
	return Target{VM: r.uuid(), Launch: NodeLaunch{Node: r.uuid(), Incarnation: r.uuid(), Launch: r.uuid()}}
}

func validObjectRef(o ObjectRef, kind uint16) bool {
	return o.Kind == kind && o.Length >= minObject && o.Length <= maxObject
}

func writeObjectRef(w *writer, o ObjectRef) {
	w.u16(o.Kind)
	w.u32(o.Length)
	w.hash(o.SHA256)
}

func readObjectRef(r *reader) ObjectRef {
	return ObjectRef{Kind: r.u16(), Length: r.u32(), SHA256: r.hash()}
}

func validArtifact(a record.Artifact, kind uint16) bool {
	return a.Kind == kind && a.ID != (record.UUID{}) && a.Length >= 1 && a.Length <= maxExternal
}

func writeArtifact(w *writer, a record.Artifact) {
	w.u16(a.Kind)
	w.uuid(a.ID)
	w.u64(a.Length)
	w.hash(a.SHA256)
}

func readArtifact(r *reader) record.Artifact {
	return record.Artifact{Kind: r.u16(), ID: r.uuid(), Length: r.u64(), SHA256: r.hash()}
}

func validTime(t record.Time) bool { return t.Nanoseconds < 1_000_000_000 }

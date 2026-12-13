package codec

import (
	"bytes"
	"crypto/sha256"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const maxDescriptor = 65536

// validAuthorityRef checks one tagged authority for the given volume; only
// the selected tag's fields may be set.
func validAuthorityRef(volume record.UUID, a AuthorityRef) bool {
	switch a.Tag {
	case 1:
		return validAuthority(a.Normal) && a.Normal.Volume == volume &&
			a.Volume == (record.UUID{}) && a.Emergency == (ObjectRef{})
	case 2:
		return a.Volume == volume && validObjectRef(a.Emergency, 1) && isZero(a.Normal)
	}
	return false
}

func validPredecessors(v []PredecessorAuthority) bool {
	if len(v) < 1 || len(v) > maxVector {
		return false
	}
	for i, p := range v {
		if p.Volume == (record.UUID{}) || !validAuthorityRef(p.Volume, p.Authority) ||
			(i > 0 && bytes.Compare(v[i-1].Volume[:], p.Volume[:]) >= 0) {
			return false
		}
	}
	return true
}

// validDescriptor checks the tag and, for tag 1, that the body is exactly
// one Authority. Tag-2 bodies are compared with the Plan by the consumer.
func validDescriptor(d []byte) bool {
	if len(d) < 2 || len(d) > maxDescriptor {
		return false
	}
	switch d[0] {
	case 1:
		r := &reader{b: d[1:]}
		a := readAuthority(r)
		return r.done() && validAuthority(a)
	case 2:
		return true
	}
	return false
}

func validForm2(b Form2Binding) bool {
	if !validObjectRef(b.Plan, 2) || !validPredecessors(b.FencePredecessors) {
		return false
	}
	refs := b.SuccessorRefs
	if len(refs) < 1 || len(refs) > maxVector || len(b.Descriptors) != len(refs) {
		return false
	}
	for i, ref := range refs {
		if (i > 0 && refs[i-1].Index >= ref.Index) || !validDescriptor(b.Descriptors[i]) ||
			sha256.Sum256(b.Descriptors[i]) != ref.DescriptorSHA256 {
			return false
		}
	}
	return true
}

func writeForm2(w *writer, b Form2Binding) {
	writeObjectRef(w, b.Plan)
	w.count(len(b.FencePredecessors))
	for _, p := range b.FencePredecessors {
		w.uuid(p.Volume)
		w.u8(p.Authority.Tag)
		if p.Authority.Tag == 1 {
			writeAuthority(w, p.Authority.Normal)
		} else {
			w.uuid(p.Authority.Volume)
			writeObjectRef(w, p.Authority.Emergency)
		}
	}
	w.count(len(b.SuccessorRefs))
	for _, ref := range b.SuccessorRefs {
		w.u16(ref.Index)
		w.hash(ref.DescriptorSHA256)
	}
	w.count(len(b.Descriptors))
	for _, d := range b.Descriptors {
		w.blob(d)
	}
}

func readPredecessor(r *reader) PredecessorAuthority {
	p := PredecessorAuthority{Volume: r.uuid()}
	p.Authority.Tag = r.u8()
	switch p.Authority.Tag {
	case 1:
		p.Authority.Normal = readAuthority(r)
	case 2:
		p.Authority.Volume = r.uuid()
		p.Authority.Emergency = readObjectRef(r)
	default:
		r.bad = true
	}
	return p
}

func readForm2(r *reader) Form2Binding {
	b := Form2Binding{Plan: readObjectRef(r)}
	if n := r.count(maxVector, 17+16+38); n > 0 {
		b.FencePredecessors = make([]PredecessorAuthority, n)
		for i := range b.FencePredecessors {
			b.FencePredecessors[i] = readPredecessor(r)
		}
	}
	if n := r.count(maxVector, 34); n > 0 {
		b.SuccessorRefs = make([]ProspectiveRef, n)
		for i := range b.SuccessorRefs {
			b.SuccessorRefs[i] = ProspectiveRef{Index: r.u16(), DescriptorSHA256: r.hash()}
		}
	}
	if n := r.count(maxVector, 4); n > 0 {
		b.Descriptors = make([][]byte, n)
		for i := range b.Descriptors {
			b.Descriptors[i] = r.blob(maxDescriptor)
		}
	}
	return b
}

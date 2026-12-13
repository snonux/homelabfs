package codec

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// sameVolumes reports whether two sorted authority vectors name one volume set.
func sameVolumes(a, b []record.Authority) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Volume != b[i].Volume {
			return false
		}
	}
	return true
}

func validBinding(r Request) bool {
	switch r.Form {
	case Form1:
		b := r.Form1
		return isZero(r.Form2) && validAuthorities(b.Predecessors) &&
			validAuthorities(b.Successors) && sameVolumes(b.Predecessors, b.Successors)
	case Form2:
		return isZero(r.Form1) && validForm2(r.Form2)
	}
	return false
}

func validRequest(r Request) error {
	if err := checkForm(r.Form); err != nil {
		return err
	}
	var zero record.UUID
	ok := r.Run != zero && r.Recovery != zero && r.Target.VM != zero && validLaunch(r.Target.Launch) &&
		validBinding(r) && sortedUUIDs(r.ServingGenerations, 1, maxSet) &&
		sortedUUIDs(r.Views, 0, maxSet) && r.Nonce != (record.Hash{}) &&
		validArtifact(r.Authorization, 6)
	if !ok {
		return fmt.Errorf("%w: request fields", ErrMalformed)
	}
	return nil
}

func appendRequestPayload(b []byte, r Request) []byte {
	w := &writer{b: b}
	w.uuid(r.Run)
	w.hash(r.PolicySHA256)
	w.hash(r.AllowlistSHA256)
	w.uuid(r.Recovery)
	writeTarget(w, r.Target)
	if r.Form == Form1 {
		w.hash(r.Form1.PlanSHA256)
		writeAuthorities(w, r.Form1.Predecessors)
		writeAuthorities(w, r.Form1.Successors)
	} else {
		writeForm2(w, r.Form2)
	}
	w.uuids(r.ServingGenerations)
	w.uuids(r.Views)
	w.hash(r.Nonce)
	writeArtifact(w, r.Authorization)
	return w.b
}

func readRequestPayload(p []byte, form uint8) (Request, bool) {
	rd := &reader{b: p}
	r := Request{Form: form, Run: rd.uuid(), PolicySHA256: rd.hash(), AllowlistSHA256: rd.hash(), Recovery: rd.uuid()}
	r.Target = readTarget(rd)
	if form == Form1 {
		r.Form1.PlanSHA256 = rd.hash()
		r.Form1.Predecessors = readAuthorities(rd)
		r.Form1.Successors = readAuthorities(rd)
	} else {
		r.Form2 = readForm2(rd)
	}
	r.ServingGenerations = rd.uuids(maxSet)
	r.Views = rd.uuids(maxSet)
	r.Nonce = rd.hash()
	r.Authorization = readArtifact(rd)
	return r, rd.done()
}

// EncodeRequest validates r and returns its exact request artefact bytes.
func EncodeRequest(r Request) ([]byte, error) {
	if err := validRequest(r); err != nil {
		return nil, err
	}
	b := appendEnvelope(nil, KindRequest, r.Form, appendRequestPayload(nil, r))
	if len(b) > MaxArtifact {
		return nil, fmt.Errorf("%w: request too large", ErrMalformed)
	}
	return b, nil
}

// DecodeRequest strictly decodes a request artefact of the pinned form.
func DecodeRequest(data []byte, form uint8) (Request, error) {
	if err := checkForm(form); err != nil {
		return Request{}, err
	}
	payload, n, err := parseEnvelope(data, KindRequest, form)
	if err != nil {
		return Request{}, err
	}
	r, ok := readRequestPayload(payload, form)
	if !ok || n != len(data) {
		return Request{}, fmt.Errorf("%w: request payload", ErrMalformed)
	}
	if err := validRequest(r); err != nil {
		return Request{}, err
	}
	return r, nil
}

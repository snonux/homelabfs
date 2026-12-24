package emergency

import (
	"crypto/sha256"
	"reflect"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// RequestDocument2 classes (Emergency-format.md l.562-578).
const (
	DocumentOriginal uint8 = 1 // OriginalRequest2
	DocumentInternal uint8 = 2 // InternalRequest2
	DocumentLegacy   uint8 = 3 // exact blob<RequestDocumentV1>, old claims only
)

// RequestDocument2 = class:u8 || body. Classes 1 and 2 carry api/internal
// version 2, the RequestID2 and the exact v1 fields after the v1 id: Original
// holds the OriginalRequest fields after ID, Internal the InternalRequest
// fields after ID (their ID field is unused; Version reads 2 after decoding
// and is ignored by the encoder). Class 3 carries
// Legacy, the exact strict v1 RequestDocument bytes (class byte then body).
type RequestDocument2 struct {
	Class    uint8
	ID       RequestID2
	Original *record.OriginalRequest
	Internal *record.InternalRequest
	Legacy   []byte
}

const documentVersion2 = 2

var (
	typeOriginal = reflect.TypeFor[record.OriginalRequest]()
	typeInternal = reflect.TypeFor[record.InternalRequest]()
)

// documentFieldCount leaves out what a later request version added at the end.
func documentFieldCount(t reflect.Type) int {
	n := t.NumField()
	for n > 0 && t.Field(n-1).Tag.Get("wire") == "since=2" {
		n--
	}
	return n
}

// v1ID converts the inner RequestIDV1 to the shared v1 type.
func v1ID(id RequestIDV1) record.RequestID {
	return fsapi.TransactionID{Session: fsapi.SessionID{
		Principal: fsapi.Principal{Realm: fsapi.UUID(id.Principal.Realm), Subject: string(id.Principal.Subject)},
		Anchor:    fsapi.UUID(id.Anchor), Nonce: fsapi.UUID(id.Nonce),
	}, Number: id.Number}
}

// document decodes one RequestDocument2. Class 3 exists only in 2.0 (2.1
// has no v1 history, D1) and only in a kind-17 claim, because it cannot
// authorize a new claim (l.567-569). Both are decided 2026-12-13 under the
// owner's delegation; the owner may override.
func (d *tDecoder) document(path string) RequestDocument2 {
	doc := RequestDocument2{Class: d.r.u8()}
	if d.r.err != nil {
		return doc
	}
	switch doc.Class {
	case DocumentOriginal, DocumentInternal:
		if v := d.r.u16(); d.r.err == nil && v != documentVersion2 {
			d.fail(errorf(ErrVersion, "%s: request document version %d", path, v))
			return doc
		}
		doc.ID = d.r.requestID2(d.minor)
		d.documentFields(&doc, path)
	case DocumentLegacy:
		if d.minor != Minor20 {
			d.fail(errorf(ErrUnsupportedTag, "%s: class-3 document in 2.1", path))
			return doc
		}
		if d.ctx != nil && d.ctx.header.Kind != RecordRequestClaim {
			d.fail(errorf(ErrValue, "%s: class-3 document outside a claim", path))
			return doc
		}
		n := d.r.u32()
		if d.r.err == nil && (n < 1 || n > record.MaxBlob) {
			d.fail(errorf(ErrBound, "%s: legacy document length %d", path, n))
		}
		doc.Legacy = append([]byte(nil), d.r.take(int(n))...)
		if d.r.err == nil {
			d.fail(checkLegacyDocument(doc.Legacy))
		}
	default:
		d.fail(errorf(ErrUnsupportedTag, "%s: request document class %d", path, doc.Class))
	}
	return doc
}

// documentFields decodes the v1 fields after the id and validates them with
// the strict v1 encoder, lowered with the inner v1 identity.
func (d *tDecoder) documentFields(doc *RequestDocument2, path string) {
	t, name := typeOriginal, "Original"
	if doc.Class == DocumentInternal {
		t, name = typeInternal, "Internal"
	}
	v := reflect.New(t).Elem()
	for i := 2; i < documentFieldCount(t); i++ {
		d.value(v.Field(i), fieldTag(t, i), join(path, name+"."+t.Field(i).Name))
	}
	if d.r.err != nil {
		return
	}
	v.Field(0).SetUint(documentVersion2)
	switch body := v.Addr().Interface().(type) {
	case *record.OriginalRequest:
		lowered := *body
		lowered.Version, lowered.ID = 1, v1ID(doc.ID.ID)
		if _, err := record.EncodeOriginal(lowered); err != nil {
			d.fail(errorf(ErrValue, "%s: %v", path, err))
		}
		doc.Original = body
	case *record.InternalRequest:
		lowered := *body
		lowered.Version, lowered.ID = 1, v1ID(doc.ID.ID)
		if _, _, err := record.EncodeInternal(lowered); err != nil {
			d.fail(errorf(ErrValue, "%s: %v", path, err))
		}
		doc.Internal = body
	}
}

// checkLegacyDocument strictly decodes an exact v1 RequestDocument with the
// unchanged v1 decoders.
func checkLegacyDocument(b []byte) error {
	var err error
	switch b[0] {
	case DocumentOriginal:
		var original record.OriginalRequest
		if original, err = record.DecodeOriginal(b[1:]); err == nil && original.Version != 1 {
			return errorf(ErrVersion, "legacy document of request version %d", original.Version)
		}
	case DocumentInternal:
		_, err = record.DecodeInternal(b[1:])
	default:
		return errorf(ErrUnsupportedTag, "legacy document class %d", b[0])
	}
	if err != nil {
		return errorf(ErrValue, "legacy document: %v", err)
	}
	return nil
}

// body returns the bytes after the class byte.
func (doc RequestDocument2) body(minor uint16) ([]byte, error) {
	w := &writer{}
	switch doc.Class {
	case DocumentOriginal, DocumentInternal:
		w.u16(documentVersion2)
		id, err := doc.ID.Encode(minor)
		if err != nil {
			return nil, err
		}
		w.raw(id)
		v := reflect.ValueOf(doc.Original)
		if doc.Class == DocumentInternal {
			v = reflect.ValueOf(doc.Internal)
		}
		if v.IsNil() {
			return nil, errorf(ErrValue, "request document class %d without body", doc.Class)
		}
		e := &tEncoder{w: w, minor: minor}
		if o := doc.Original; doc.Class == DocumentOriginal && (o.SourceParentObject != nil || o.DestinationParentObject != nil) {
			return nil, errorf(ErrValue, "request document with an expected parent object")
		}
		for i := 2; i < documentFieldCount(v.Elem().Type()); i++ {
			e.value(v.Elem().Field(i), "")
		}
		if e.err != nil {
			return nil, e.err
		}
	case DocumentLegacy:
		w.u32(uint32(len(doc.Legacy)))
		w.raw(doc.Legacy)
	default:
		return nil, errorf(ErrUnsupportedTag, "request document class %d", doc.Class)
	}
	return w.b, nil
}

func (doc RequestDocument2) encode(minor uint16) ([]byte, error) {
	b, err := doc.body(minor)
	if err != nil {
		return nil, err
	}
	return append([]byte{doc.Class}, b...), nil
}

// Digest is the request digest (l.569-577): class 1 hashes the exact
// OriginalRequest2; class 2 hashes HOMELABFS-INTERNAL-2 NUL then the exact
// InternalRequest2; class 3 dispatches on the inner v1 class and hashes the
// exact inner v1 bytes with the v1 rule. The class byte and the class-3
// blob length are never hashed.
func (doc RequestDocument2) Digest(minor uint16) ([32]byte, error) {
	b, err := doc.body(minor)
	if err != nil {
		return [32]byte{}, err
	}
	switch doc.Class {
	case DocumentOriginal:
		return sha256.Sum256(b), nil
	case DocumentInternal:
		return sha256.Sum256(append([]byte("HOMELABFS-INTERNAL-2\x00"), b...)), nil
	}
	if err := checkLegacyDocument(doc.Legacy); err != nil {
		return [32]byte{}, err
	}
	if doc.Legacy[0] == DocumentOriginal {
		return sha256.Sum256(doc.Legacy[1:]), nil
	}
	return sha256.Sum256(append([]byte("HOMELABFS-INTERNAL\x00"), doc.Legacy[1:]...)), nil
}

// requestID2 reads one RequestID2 of the minor, checking the tag first.
func (r *reader) requestID2(minor uint16) RequestID2 {
	id := RequestID2{Tag: r.u8()}
	if r.err != nil {
		return RequestID2{}
	}
	if err := checkRequestTag(id.Tag, minor); err != nil {
		r.err = err
		return RequestID2{}
	}
	switch id.Tag {
	case RequestTagEmergency:
		id.Cluster = r.uuid()
		id.Namespace = Namespace{Registry: r.uuid(), Serial: r.u64()}
	case RequestTagNormal3:
		id.Cluster = r.uuid()
		id.Normal = record.NormalNamespace{Registry: record.UUID(r.uuid()), Generation: record.UUID(r.uuid()), Serial: r.u64()}
	}
	id.ID = RequestIDV1{Principal: r.principal(), Anchor: r.uuid(), Nonce: r.uuid(), Number: r.u64()}
	if r.err == nil {
		r.err = id.Validate(minor)
	}
	return id
}

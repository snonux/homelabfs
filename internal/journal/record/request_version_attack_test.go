package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// writtenRequest is the canonical request as the spec writes it, without either
// codec: Journal-format, part 1.
func writtenRequest(s fsapi.TransactionSpec) []byte {
	b := binary.BigEndian.AppendUint16(nil, s.Version)
	text := func(v string) { b = append(binary.BigEndian.AppendUint32(b, uint32(len(v))), v...) }
	object := func(o fsapi.ExpectedObject) {
		if !o.Set {
			b = append(b, 0)
			return
		}
		b = append(append(append(b, 1), o.Value.Home[:]...), o.Value.Allocation[:]...)
	}
	id := s.ID.Session
	b = append(b, id.Principal.Realm[:]...)
	text(id.Principal.Subject)
	b = append(append(b, id.Anchor[:]...), id.Nonce[:]...)
	b = binary.BigEndian.AppendUint64(b, s.ID.Number)
	b = append(b, byte(s.Operation))
	for _, e := range []fsapi.Endpoint{s.Source, s.Destination} {
		b = append(append(b, e.Volume[:]...), e.View[:]...)
		b = binary.BigEndian.AppendUint32(b, uint32(len(e.Components)))
		for _, c := range e.Components {
			text(c)
		}
	}
	b = append(b, byte(s.Replacement))
	object(s.ExpectedSource)
	for _, v := range []fsapi.ExpectedRevision{s.SourceParent, s.SourceName, s.DestinationParent, s.DestinationName} {
		if !v.Set {
			b = append(b, 0)
			continue
		}
		b = binary.BigEndian.AppendUint64(append(b, 1), v.Value)
	}
	if s.Version == 2 {
		object(s.SourceParentObject)
		object(s.DestinationParentObject)
	}
	return b
}

// Both codecs write each version as the spec has it. Version 1 ends where it
// always did, and no request of one version reads as one of the other.
func TestAttackRequestVersionsKeepApart(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 41))
	seen := map[uint16]int{}
	for i := range 400 {
		s := attackSpec(r)
		seen[s.Version]++
		original, err := fsapi.NewOriginalRequest(s)
		if err != nil {
			t.Fatal(err)
		}
		want := writtenRequest(s)
		wire, err := DecodeOriginal(want)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		again, err := EncodeOriginal(wire)
		if err != nil || !bytes.Equal(again, want) || !bytes.Equal(original.CanonicalBytes(), want) || original.Digest() != sha256.Sum256(want) {
			t.Fatalf("%d: version %d has other bytes than the spec: %v", i, s.Version, err)
		}
		other := bytes.Clone(want)
		other[1] = 3 - other[1]
		if _, err := DecodeOriginal(other); err == nil {
			t.Fatalf("%d: a request of version %d reads as the other one", i, s.Version)
		}
	}
	if seen[1] == 0 || seen[2] == 0 {
		t.Fatalf("versions %v", seen)
	}
}

// Whatever still decodes after a change of its bytes is written as exactly
// those bytes: one value, one encoding. No cut and no addition decodes.
func TestAttackOneEncodingOfVersion2(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 42))
	for i := 0; i < 12; i++ {
		s := attackSpec(r)
		s.Version = fsapi.TransactionVersionParents
		s.Source, s.Destination = attackEndpoint(r, false), attackEndpoint(r, false)
		s.ID.Session.Principal.Subject = "u"
		good := writtenRequest(s)
		for at := range good {
			if _, err := DecodeOriginal(good[:at]); err == nil {
				t.Fatalf("%d: %d of %d bytes decode", i, at, len(good))
			}
			for _, x := range []byte{1, 2, 0x80, 0xff} {
				bad := bytes.Clone(good)
				bad[at] ^= x
				v, err := DecodeOriginal(bad)
				if err != nil {
					continue
				}
				if again, err := EncodeOriginal(v); err != nil || !bytes.Equal(again, bad) {
					t.Fatalf("%d: byte %d: a second encoding of one value: %v", i, at, err)
				}
			}
		}
		if _, err := DecodeOriginal(append(bytes.Clone(good), 0)); err == nil {
			t.Fatalf("%d: a byte behind the request decodes", i)
		}
	}
}

// A claim in a journal carries version 2. A claim of a version that the reader
// does not know is what an older program meets: it stops, and never takes the
// frame for a torn end that may be cut off. It calls the frame corrupt though,
// not unsupported, which is the finding this test keeps.
func TestAttackClaimOfAnUnknownRequestVersion(t *testing.T) {
	w := newTxnWorld(t)
	original, _ := txnRequest(w)
	parent := ObjectID{Home: txnV2, Allocation: fixtureUUID(0x79)}
	original.Version, original.DestinationParentObject = 2, &parent
	w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
		return TxnSession{Header: h, Principal: original.ID.Session.Principal, Anchor: txnV1, Nonce: original.ID.Session.Nonce, State: TxnSessionOpen}
	})
	var session NormalRef
	for ref, rec := range w.records {
		if _, ok := rec.Payload.(TxnSession); ok {
			session = ref
		}
	}
	id := TxnID{Request: original.ID, Digest: txnDigest(original)}
	claim, _, _ := w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
		return TxnClaim{Header: h, ID: id, Session: session, Original: original}
	})
	raw := w.frames[claim]
	back, err := DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Payload.(TxnClaim).Original; got.DestinationParentObject == nil || *got.DestinationParentObject != parent {
		t.Fatalf("%+v", got)
	}
	// The digest binds the version and the objects.
	request, err := EncodeOriginal(original)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(raw, request)
	if at < 0 {
		t.Fatal("fixture: the request is not in the frame")
	}
	patch := func(offset int, value byte) []byte {
		b := bytes.Clone(raw)
		b[offset] = value
		binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)))
		return b
	}
	if _, err := DecodeNormal(patch(at+len(request)-1, request[len(request)-1]^0x10)); err == nil {
		t.Fatal("a claim with another parent under the same digest decodes")
	}
	_, err = DecodeNormal(patch(at+1, 3))
	var format *Error
	if !errors.As(err, &format) || format.Kind == Torn {
		t.Fatalf("a claim of version 3: %v", err)
	}
	if format.Kind != Corrupt {
		t.Fatalf("version 3 is refused by name: the finding is cured, change this test: %v", err)
	}
}

// Every body of kind 43 against the rule of the spec, written a second time.
func TestAttackSessionOperations(t *testing.T) {
	r := rand.New(rand.NewPCG(4, 43))
	f := newControlFixture(t)
	legal := 0
	for i := range 4000 {
		v := f.txnSession(uint8(1+r.IntN(2)), uint64(r.IntN(2)*7), r.IntN(2) == 0)
		v.Operations = nil
		for range r.IntN(4) {
			v.Operations = append(v.Operations, fixtureUUID(byte(1+r.IntN(6))))
		}
		if r.IntN(20) == 0 {
			v.Operations = append(v.Operations, UUID{})
		}
		different := map[UUID]bool{}
		for _, op := range v.Operations {
			different[op] = op != UUID{}
		}
		n := len(v.Operations)
		want := len(different) == n && !slices.Contains(v.Operations, UUID{})
		switch {
		case v.Op == TransactionRegister:
			want = want && n >= 2 && v.Through == 0 && !v.Close
		case v.Through != 0 && v.Close:
			want = want && n == 2
		default:
			want = want && n == 1 && (v.Through != 0 || v.Close)
		}
		b, err := EncodeControl(NormalControl{f.oa, v})
		if (err == nil) != want {
			t.Fatalf("%d: %+v: %v", i, v, err)
		}
		if !want {
			continue
		}
		legal++
		c, err := DecodeControl(b)
		if err != nil {
			t.Fatal(err)
		}
		for at, op := range c.Payload.(TransactionSession).Operations {
			if op != v.Operations[at] {
				t.Fatalf("%d: the operations came in another order", i)
			}
		}
	}
	if legal < 100 {
		t.Fatalf("only %d legal bodies", legal)
	}
}

// Every valid answer against an Execute of either version: it passes exactly if
// it can be about these bytes. "No effect" without a claim passes, because it
// has no digest: O may believe it only from an A that takes asks in order.
func TestAttackAnswersToAnExecute(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 44))
	f := newControlFixture(t)
	passed, refused := map[fsapi.OutcomeState]int{}, map[fsapi.OutcomeState]int{}
	for i := range 60000 {
		request := txnOriginal()
		if i%2 == 1 {
			request = txnOriginalParents()
		}
		ask := fixtureUUID(0xe1)
		execute := NormalControl{f.oa, TransactionExecute{Ask: ask, Operation: fixtureUUID(0xf1), Original: request, Credentials: f.g.Credentials}}
		o := attackOutcome(r, request.ID)
		if o.Claimed && r.IntN(3) > 0 {
			o.RequestDigest = fsapi.Digest(txnDigest(request))
		}
		if o.Validate() != nil {
			continue
		}
		own := o.RequestDigest == fsapi.Digest(txnDigest(request))
		want := !o.Claimed || own
		if o.State == fsapi.Rejected && o.Code == fsapi.IDConflict {
			want = !own
		}
		if o.State == fsapi.Rejected && o.Code == fsapi.UnknownID {
			want = false
		}
		answer := NormalControl{f.ao, NewTransactionAnswer(ask, o)}
		if err := CheckTransactionAnswer(execute, answer); (err == nil) != want {
			t.Fatalf("%d: %+v: %v", i, o, err)
		}
		for _, other := range []any{TransactionStatus{Ask: ask, ID: request.ID}, TransactionCancel{Ask: ask, ID: request.ID}} {
			if err := CheckTransactionAnswer(NormalControl{f.oa, other}, answer); err != nil {
				t.Fatalf("%d: %T: %v", i, other, err) // O compares the digest itself
			}
		}
		if want {
			passed[o.State]++
		} else {
			refused[o.State]++
		}
	}
	for _, state := range []fsapi.OutcomeState{fsapi.Rejected, fsapi.Pending, fsapi.Indeterminate} {
		if passed[state] == 0 || refused[state] == 0 {
			t.Fatalf("state %d: %d passed, %d refused", state, passed[state], refused[state])
		}
	}
}

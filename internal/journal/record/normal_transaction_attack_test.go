package record

import (
	"bytes"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func attackUUID(r *rand.Rand) (u UUID) {
	for i := range u {
		u[i] = byte(r.Uint32())
	}
	u[15] |= 1
	return u
}

// attackName is any legal name: raw bytes, not only UTF-8.
func attackName(r *rand.Rand, size int) string {
	b := make([]byte, size)
	for i := range b {
		for b[i] == 0 || b[i] == '/' || b[i] == '.' {
			b[i] = byte(r.Uint32())
		}
	}
	return string(b)
}

func attackEndpoint(r *rand.Rand, full bool) fsapi.Endpoint {
	e := fsapi.Endpoint{Volume: attackUUID(r), View: attackUUID(r)}
	n, size := 1+r.IntN(6), 1+r.IntN(255)
	if full {
		n, size = fsapi.MaxPathComponents, fsapi.MaxPathBytes/fsapi.MaxPathComponents
	}
	for range n {
		e.Components = append(e.Components, attackName(r, size))
	}
	return e
}

func attackSpec(r *rand.Rand) fsapi.TransactionSpec {
	revision := func(least uint64) fsapi.ExpectedRevision {
		if r.IntN(2) == 0 {
			return fsapi.ExpectedRevision{}
		}
		return fsapi.ExpectedRevision{Set: true, Value: max(least, r.Uint64()>>uint(r.IntN(64)))}
	}
	s := fsapi.TransactionSpec{Version: fsapi.TransactionVersion, Operation: fsapi.NamespaceOperation(1 + r.IntN(2)), Replacement: fsapi.ReplacementPolicy(1 + r.IntN(2)),
		Source: attackEndpoint(r, r.IntN(8) == 0), Destination: attackEndpoint(r, r.IntN(8) == 0),
		SourceParent: revision(1), SourceName: revision(0), DestinationParent: revision(1), DestinationName: revision(0)}
	s.ID = fsapi.TransactionID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: attackUUID(r), Subject: attackName(r, 1+r.IntN(1024))}, Anchor: attackUUID(r), Nonce: attackUUID(r)}, Number: 1 + r.Uint64()>>1}
	if s.Operation == fsapi.Link {
		s.Replacement = fsapi.NoReplace
	}
	object := func() (o fsapi.ExpectedObject) {
		if r.IntN(2) == 0 {
			o = fsapi.ExpectedObject{Set: true, Value: ObjectID{Home: attackUUID(r), Allocation: attackUUID(r)}}
		}
		return o
	}
	s.ExpectedSource = object()
	if r.IntN(2) == 0 {
		s.Version, s.SourceParentObject, s.DestinationParentObject = fsapi.TransactionVersionParents, object(), object()
	}
	return s
}

// attackSpecOf is the way back that A will need: nothing in the product has it.
func attackSpecOf(o OriginalRequest) fsapi.TransactionSpec {
	revision := func(v *uint64) fsapi.ExpectedRevision {
		if v == nil {
			return fsapi.ExpectedRevision{}
		}
		return fsapi.ExpectedRevision{Set: true, Value: *v}
	}
	s := fsapi.TransactionSpec{Version: o.Version, ID: o.ID, Operation: fsapi.NamespaceOperation(o.Operation), Replacement: fsapi.ReplacementPolicy(o.Replacement), Source: fsapi.Endpoint(o.Source), Destination: fsapi.Endpoint(o.Destination),
		SourceParent: revision(o.SourceParent), SourceName: revision(o.SourceName), DestinationParent: revision(o.DestinationParent), DestinationName: revision(o.DestinationName)}
	for from, to := range map[*ObjectID]*fsapi.ExpectedObject{o.ExpectedSource: &s.ExpectedSource, o.SourceParentObject: &s.SourceParentObject, o.DestinationParentObject: &s.DestinationParentObject} {
		if from != nil {
			*to = fsapi.ExpectedObject{Set: true, Value: *from}
		}
	}
	return s
}

// Whatever O can build as a request reaches A as the same request: same bytes,
// same digest, same credentials. Nothing legal at O is lost or too large.
func TestAttackEveryRequestArrivesAsItWas(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 40))
	f := newControlFixture(t)
	for i := range 400 {
		original, err := fsapi.NewOriginalRequest(attackSpec(r))
		if err != nil {
			t.Fatal(err)
		}
		wire, err := DecodeOriginal(original.CanonicalBytes())
		if err != nil {
			t.Fatalf("%d: legal at O, not on the wire: %v", i, err)
		}
		groups := make([]uint32, r.IntN(1025))
		for g := range groups {
			groups[g] = uint32(g) * 3
		}
		sent := TransactionExecute{Ask: attackUUID(r), Operation: attackUUID(r), Original: wire, Credentials: Credentials{UID: r.Uint32(), GID: r.Uint32(), Groups: groups}}
		b, err := EncodeControl(NormalControl{f.oa, sent})
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		c, err := DecodeControl(b)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		got := c.Payload.(TransactionExecute)
		back, err := fsapi.NewOriginalRequest(attackSpecOf(got.Original))
		if err != nil {
			t.Fatalf("%d: A cannot rebuild the request: %v", i, err)
		}
		if !back.Equal(original) || got.Operation != sent.Operation || got.Credentials.UID != sent.Credentials.UID || got.Credentials.GID != sent.Credentials.GID || !slices.Equal(got.Credentials.Groups, groups) {
			t.Fatalf("%d: A sees another request", i)
		}
	}
}

func attackOutcome(r *rand.Rand, id fsapi.TransactionID) fsapi.TransactionOutcome {
	o := fsapi.TransactionOutcome{ID: id, Claimed: r.IntN(2) == 0, State: fsapi.OutcomeState(1 + r.IntN(6)), Code: fsapi.TransactionCode(r.IntN(18)), Stage: fsapi.TransactionStage(r.IntN(6)), Uncertainty: fsapi.Uncertainty(r.IntN(4))}
	if r.IntN(2) == 0 {
		o.Stage = 0
	}
	if r.IntN(2) == 0 {
		o.Code = 0
	}
	if r.IntN(2) == 0 {
		o.Uncertainty = 0
	}
	if o.Claimed {
		copy(o.RequestDigest[:], attackName(r, 32))
	}
	at := fsapi.Position{Volume: attackUUID(r), Generation: attackUUID(r), Configuration: attackUUID(r), Epoch: 1 + r.Uint64()>>1, Sequence: 1 + r.Uint64()>>2}
	d := fsapi.DecisionRef{ID: fsapi.DecisionID{Coordinator: at.Volume, Generation: at.Generation, Configuration: at.Configuration, Epoch: at.Epoch, Term: 1 + r.Uint64()>>1, Request: id}, Record: at}
	switch o.State {
	case fsapi.Committed:
		home := id.Session.Anchor
		o.Result = &fsapi.CommittedResult{Object: ObjectID{Home: home, Allocation: attackUUID(r)}, Decision: d, Visibility: fsapi.Visibility{Closure: attackUUID(r), Manifest: 1, Generation: 1 + r.Uint64()>>1},
			Positions: []fsapi.Position{at, {Volume: home, Generation: attackUUID(r), Configuration: attackUUID(r), Epoch: 1}}}
		for range []int{0, 1, 62}[r.IntN(3)] {
			o.Result.Positions = append(o.Result.Positions, fsapi.Position{Volume: attackUUID(r), Generation: attackUUID(r), Configuration: attackUUID(r), Epoch: 1, Sequence: r.Uint64()})
		}
		if r.IntN(2) == 0 {
			o.Result.Replaced = &ObjectID{Home: at.Volume, Allocation: attackUUID(r)}
		}
	case fsapi.Aborted:
		o.AbortDecision = &d
	}
	return o
}

// Every outcome that the API calls valid can be told to O, and O reads the same
// one. The wire takes no outcome that the API calls invalid.
func TestAttackEveryOutcomeCanBeAnswered(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 44))
	f := newControlFixture(t)
	seen := map[fsapi.OutcomeState]int{}
	for i := range 20000 {
		o := attackOutcome(r, fixtureRequestID())
		b, err := EncodeControl(NormalControl{f.ao, NewTransactionAnswer(fixtureUUID(0xe1), o)})
		if (err == nil) != (o.Validate() == nil) {
			t.Fatalf("%d: API says %v, wire says %v: %+v", i, o.Validate(), err, o)
		}
		if err != nil {
			continue
		}
		seen[o.State]++
		c, err := DecodeControl(b)
		if err != nil {
			t.Fatal(err)
		}
		if o.Result != nil {
			slices.SortFunc(o.Result.Positions, func(x, y Position) int { return bytes.Compare(x.Volume[:], y.Volume[:]) })
		}
		got := c.Payload.(TransactionAnswer).Outcome()
		again, err := EncodeControl(NormalControl{f.ao, NewTransactionAnswer(fixtureUUID(0xe1), got)})
		if err != nil || !bytes.Equal(again, b) || got.State != o.State || got.RequestDigest != o.RequestDigest || got.Validate() != nil {
			t.Fatalf("%d: O reads another outcome: %+v", i, got)
		}
	}
	for s := fsapi.Rejected; s <= fsapi.RetiredID; s++ {
		if seen[s] < 50 {
			t.Fatalf("state %d met %d times", s, seen[s])
		}
	}
}

// One value, one encoding: whatever single byte of a body changes, or appears or
// goes, the result is refused or is exactly the encoding of what it decodes to.
func TestAttackOneValueOneEncoding(t *testing.T) {
	taken, refused := 0, 0
	try := func(h ControlHeader, kind uint16, body []byte) {
		data := rawTransaction(t, h, kind, body)
		c, err := DecodeControl(data)
		if err != nil {
			refused++
			return
		}
		taken++
		if again, err := EncodeControl(c); err != nil || !bytes.Equal(again, data) {
			t.Fatalf("kind %d: two encodings of %+v: %v", kind, c.Payload, err)
		}
	}
	for _, c := range newControlFixture(t).transactions() {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatal(err)
		}
		kind, body := controlKind(c.Payload), b[24+controlHeaderBytes:len(b)-4]
		for i := range body {
			for _, v := range []byte{0, 1, 2, 3, 7, 0x7f, 0x80, 0xff, body[i] + 1, body[i] ^ 0x40} {
				if m := bytes.Clone(body); m[i] != v {
					m[i] = v
					try(c.Header, kind, m)
				}
			}
			try(c.Header, kind, slices.Delete(bytes.Clone(body), i, i+1))
			try(c.Header, kind, slices.Insert(bytes.Clone(body), i, 0))
		}
		for other := ControlTransactionExecuteKind; other <= ControlTransactionRefusalKind; other++ {
			try(c.Header, other, body) // the body of one kind under the number of another
		}
	}
	if taken < 1000 || refused < 1000 {
		t.Fatalf("%d taken, %d refused: the mutations miss the schemas", taken, refused)
	}
}

// No body makes the reader take much more room than it brought itself: the
// largest valid request, and bodies of the largest size with lying counts.
func TestAttackDecodingRoom(t *testing.T) {
	f := newControlFixture(t)
	status, err := marshal(TransactionStatus{Ask: fixtureUUID(0xe1), ID: fixtureRequestID()})
	if err != nil {
		t.Fatal(err)
	}
	status = status[:len(status)-4] // up to the count of groups
	bodies := map[string][]byte{}
	for name, count := range map[string]uint32{"1024 groups": 1024, "4096 groups": 4096, "all ones": 1<<32 - 1} {
		b := append(bytes.Clone(status), byte(count>>24), byte(count>>16), byte(count>>8), byte(count))
		bodies[name] = append(b, make([]byte, MaxTransactionControl-len(b))...)
	}
	for name, body := range bodies {
		data := rawTransaction(t, f.oa, ControlTransactionStatusKind, body)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range 100 {
			if _, err := DecodeControl(data); err == nil {
				t.Fatalf("%s: accepted", name)
			}
		}
		runtime.ReadMemStats(&after)
		if per := (after.TotalAlloc - before.TotalAlloc) / 100; per > 8*MaxTransactionControl {
			t.Fatalf("%s: %d bytes taken for one message", name, per)
		}
	}
}

// Three findings of the first review, cured: a refusal of a later version, an
// answer about other bytes, and an answer that denies the request it was given.
func TestAttackWhatTheFormatCanSayNow(t *testing.T) {
	f := newControlFixture(t)
	ask := NormalControl{f.oa, TransactionExecute{Ask: fixtureUUID(0xe1), Operation: fixtureUUID(0xf1), Original: txnOriginal(), Credentials: f.g.Credentials}}
	refusal, err := marshal(TransactionRefusal{Ask: fixtureUUID(0xe1), Kind: ControlTransactionExecuteKind, Reason: TransactionNoService})
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []byte{0, 2, 3, 255} { // an unknown reason is a refusal of this ask, as NO_SERVICE is
		refusal[len(refusal)-1] = reason
		c, err := DecodeControl(rawTransaction(t, f.ao, ControlTransactionRefusalKind, refusal))
		if (err == nil) != (reason != 0) {
			t.Fatalf("reason %d: %v", reason, err)
		}
		if err == nil && (c.Payload.(TransactionRefusal).Reason != reason || CheckTransactionAnswer(ask, c) != nil) {
			t.Fatalf("reason %d does not answer its ask", reason)
		}
	}
	// A COMMIT of other bytes under the same ID is no answer to this Execute.
	request, err := EncodeOriginal(txnOriginal())
	if err != nil {
		t.Fatal(err)
	}
	original, err := fsapi.NewOriginalRequest(attackSpecOf(txnOriginal()))
	if err != nil || !bytes.Equal(original.CanonicalBytes(), request) {
		t.Fatal("fixture", err)
	}
	other := txnCommitted()
	if fsapi.Digest(other.Digest) != original.Digest() || CheckTransactionAnswer(ask, NormalControl{f.ao, other}) != nil {
		t.Fatal("the commit of this request is refused")
	}
	other.Digest[0]++
	if fsapi.Digest(other.Digest) == original.Digest() {
		t.Fatal("fixture: the digests agree")
	}
	if err := CheckTransactionAnswer(ask, NormalControl{f.ao, other}); err == nil {
		t.Fatal("a commit of other bytes passes")
	}
	// UNKNOWN_ID proves that a request is absent. As the answer to an Execute it
	// contradicts itself.
	unknown := TransactionAnswer{Ask: fixtureUUID(0xe1), ID: fixtureRequestID(), State: uint8(fsapi.Rejected), Code: uint8(fsapi.UnknownID)}
	if err := CheckTransactionAnswer(ask, NormalControl{f.ao, unknown}); err == nil {
		t.Fatal("UNKNOWN_ID passes as the answer to an Execute")
	}
}

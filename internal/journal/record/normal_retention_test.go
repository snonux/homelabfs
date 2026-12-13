package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

// retentionFixture builds RC05 frames on normalFixture: the holder is the
// origin O (stream g.Origin), the sequencer A writes policy frames.
type retentionFixture struct {
	g         NormalGrant
	authority Hash
	sequencer OriginStream
}

func newRetentionFixture(t testing.TB) retentionFixture {
	t.Helper()
	g := normalFixture(t)
	h, err := NormalAuthorityHash(g.Authority)
	if err != nil {
		t.Fatal(err)
	}
	return retentionFixture{g: g, authority: h, sequencer: normalRecord(g, false, 1, nil).Stream}
}

func retentionHash(s string) Hash { return sha256.Sum256([]byte(s)) }

func floors(through uint64) []CategoryFloor {
	out := make([]CategoryFloor, RetentionCategories)
	for i := range out {
		out[i] = CategoryFloor{Category: uint16(i + 1), State: FloorNone}
	}
	out[1] = CategoryFloor{Category: 2, State: FloorAt, Floor: through + 1}
	return out
}

func (f retentionFixture) release(seq, through uint64) NormalRecord {
	last := NormalRef{f.g.Origin, through, f.g.OriginLaunch, NormalChoiceKind, retentionHash("frame at through")}
	p := SourceRelease{Authority: f.authority, Stream: f.g.Origin, Through: through, Last: last, Index: 0, Seal: retentionHash("seal"), Checkpoint: retentionHash("checkpoint"), Lease: fixtureUUID(0xd1), Floors: floors(through)}
	return normalRecord(f.g, true, seq, p)
}

func (f retentionFixture) policy(seq, serial uint64, previous *NormalRef, policy, reason uint8) NormalRecord {
	p := ReplicaPolicy{Authority: f.authority, Volume: f.g.Origin.Volume, Replica: fixtureUUID(0x88), Serial: serial, Previous: previous, Policy: policy, Reason: reason, Approval: retentionHash("approval"), Suffix: []StreamStart{}}
	if policy == PolicyBaselineRequired {
		ck := retentionHash("checkpoint")
		p.Checkpoint, p.Suffix = &ck, []StreamStart{{f.g.Origin, 6}}
	}
	return normalRecord(f.g, false, seq, p)
}

func TestRetentionRoundTripIsMinorTwo(t *testing.T) {
	f := newRetentionFixture(t)
	first := f.policy(1, 1, nil, PolicyIncremental, PolicyReasonOperator)
	for _, r := range []NormalRecord{f.release(9, 5), first, f.policy(2, 2, nil, PolicyBaselineRequired, PolicyReasonOperator)} {
		if p, ok := r.Payload.(ReplicaPolicy); ok && p.Serial == 2 {
			ref := mustRef(t, first)
			p.Previous = &ref
			r.Payload = p
		}
		b, err := EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		kind := binary.BigEndian.Uint16(b[12:])
		if binary.BigEndian.Uint16(b[8:]) != 3 || binary.BigEndian.Uint16(b[10:]) != 2 || (kind != NormalSourceReleaseKind && kind != NormalReplicaPolicyKind) {
			t.Fatalf("want HFSNREC 3.2 envelope, got %x", b[:16])
		}
		back, err := DecodeNormal(b)
		if err != nil {
			t.Fatal(err)
		}
		again, err := EncodeNormal(back)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("kind %d noncanonical roundtrip: %v", kind, err)
		}
		for _, minor := range []uint16{0, 1, 3} {
			_, err = DecodeNormal(withMinor(b, minor))
			requireError(t, err, Unsupported)
		}
		if _, err := DecodeControl(b); err == nil {
			t.Fatal("control reader accepted a retention record")
		}
		ref, err := NormalReference(b)
		if err != nil || ref.Kind != kind {
			t.Fatalf("reference kind %d: %v", ref.Kind, err)
		}
	}
	if NormalSourceReleaseKind != 32 || NormalReplicaPolicyKind != 33 {
		t.Fatal("provisional RC05 kind numbers changed")
	}
}

func mustRef(t testing.TB, r NormalRecord) NormalRef {
	t.Helper()
	b, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// TestNormalRefKindHoles keeps undefined kinds 16, 20..31 and 34+ unknown
// even though NormalRef.Kind widened to cover 19, 32 and 33.
func TestNormalRefKindHoles(t *testing.T) {
	f := newRetentionFixture(t)
	for _, kind := range []uint16{16, 20, 31, 34} {
		r := f.release(9, 5)
		p := r.Payload.(SourceRelease)
		p.Last.Kind = kind
		r.Payload = p
		_, err := EncodeNormal(r)
		requireError(t, err, Corrupt)
	}
	for _, kind := range []uint16{NormalPromiseKind, NormalLifetimeSealKind, NormalSourceReleaseKind, NormalReplicaPolicyKind} {
		r := f.release(9, 5)
		p := r.Payload.(SourceRelease)
		p.Last.Kind = kind
		r.Payload = p
		if _, err := EncodeNormal(r); err != nil {
			t.Fatalf("kind %d: %v", kind, err)
		}
	}
}

func TestSourceReleaseValidation(t *testing.T) {
	f := newRetentionFixture(t)
	other := f.g.Origin
	other.Origin = fixtureUUID(0x66)
	for _, test := range []struct {
		name string
		edit func(*NormalRecord, *SourceRelease)
	}{
		{"last stream", func(_ *NormalRecord, p *SourceRelease) { p.Last.Stream = other }},
		{"last sequence", func(_ *NormalRecord, p *SourceRelease) { p.Last.Sequence = 4 }},
		{"ten floors", func(_ *NormalRecord, p *SourceRelease) { p.Floors = p.Floors[:10] }},
		{"duplicate category", func(_ *NormalRecord, p *SourceRelease) { p.Floors[3].Category = 3 }},
		{"unknown category", func(_ *NormalRecord, p *SourceRelease) { p.Floors[10].Category = 12 }},
		{"unknown floor", func(_ *NormalRecord, p *SourceRelease) { p.Floors[4] = CategoryFloor{5, FloorUnknown, 0} }},
		{"floor at through", func(_ *NormalRecord, p *SourceRelease) { p.Floors[4] = CategoryFloor{5, FloorAt, 5} }},
		{"zero floor", func(_ *NormalRecord, p *SourceRelease) { p.Floors[4] = CategoryFloor{5, FloorAt, 0} }},
		{"none with floor", func(_ *NormalRecord, p *SourceRelease) { p.Floors[4] = CategoryFloor{5, FloorNone, 9} }},
		{"own stream not after through", func(r *NormalRecord, _ *SourceRelease) { r.Sequence = 5 }},
		{"foreign volume", func(_ *NormalRecord, p *SourceRelease) {
			p.Stream.Volume, p.Last.Stream.Volume = fixtureUUID(0x12), fixtureUUID(0x12)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := f.release(9, 5)
			p := r.Payload.(SourceRelease)
			p.Floors = append([]CategoryFloor(nil), p.Floors...)
			test.edit(&r, &p)
			r.Payload = p
			_, err := EncodeNormal(r)
			requireError(t, err, Corrupt)
		})
	}
	// A copy release names another stream of the same volume and may name a
	// Through at or above the record's own sequence.
	r := f.release(2, 5)
	p := r.Payload.(SourceRelease)
	p.Stream, p.Last.Stream, p.Last.Creator = other, other, Launch{other.Origin, fixtureUUID(0x67)}
	r.Payload = p
	if _, err := EncodeNormal(r); err != nil {
		t.Fatalf("copy release: %v", err)
	}
}

func TestReplicaPolicyValidation(t *testing.T) {
	f := newRetentionFixture(t)
	first := mustRef(t, f.policy(1, 1, nil, PolicyIncremental, PolicyReasonOperator))
	wrongKind := first
	wrongKind.Kind = NormalSourceReleaseKind
	for _, test := range []struct {
		name string
		r    NormalRecord
		edit func(*NormalRecord, *ReplicaPolicy)
	}{
		{"serial two without previous", f.policy(2, 2, nil, PolicyIncremental, PolicyReasonOperator), nil},
		{"serial one with previous", f.policy(2, 1, &first, PolicyIncremental, PolicyReasonOperator), nil},
		{"reassert without previous", f.policy(1, 1, nil, PolicyIncremental, PolicyReasonReassert), nil},
		{"previous not a policy", f.policy(2, 2, &wrongKind, PolicyIncremental, PolicyReasonOperator), nil},
		{"baseline without checkpoint", f.policy(2, 2, &first, PolicyBaselineRequired, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) { p.Checkpoint = nil }},
		{"baseline without suffix", f.policy(2, 2, &first, PolicyBaselineRequired, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) { p.Suffix = []StreamStart{} }},
		{"incremental with checkpoint", f.policy(2, 2, &first, PolicyIncremental, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) { ck := retentionHash("x"); p.Checkpoint = &ck }},
		{"incremental with suffix", f.policy(2, 2, &first, PolicyIncremental, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) { p.Suffix = []StreamStart{{f.g.Origin, 2}} }},
		{"foreign volume", f.policy(2, 2, &first, PolicyIncremental, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) { p.Volume = fixtureUUID(0x12) }},
		{"unsorted suffix", f.policy(2, 2, &first, PolicyBaselineRequired, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) {
			s := f.g.Origin
			s.Origin = fixtureUUID(0x01)
			p.Suffix = []StreamStart{{f.g.Origin, 6}, {s, 6}}
		}},
		{"unknown reason", f.policy(2, 2, &first, PolicyIncremental, PolicyReasonOperator), func(_ *NormalRecord, p *ReplicaPolicy) { p.Reason = 6 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := test.r
			p := r.Payload.(ReplicaPolicy)
			if test.edit != nil {
				test.edit(&r, &p)
			}
			r.Payload = p
			_, err := EncodeNormal(r)
			requireError(t, err, Corrupt)
		})
	}
	// REASSERT of a serial-1 policy keeps serial 1 and names its predecessor.
	if _, err := EncodeNormal(f.policy(2, 1, &first, PolicyIncremental, PolicyReasonReassert)); err != nil {
		t.Fatalf("serial-1 reassert: %v", err)
	}
}

// policyChain returns A1's serial 1 and 2 frames and A2's REASSERT of serial 2
// after a promotion, plus the sequencer map that admits both authorities.
func policyChain(t *testing.T, f retentionFixture) ([][]byte, map[Hash]Launch, []NormalRecord) {
	t.Helper()
	r1 := f.policy(1, 1, nil, PolicyIncremental, PolicyReasonOperator)
	ref1 := mustRef(t, r1)
	r2 := f.policy(2, 2, &ref1, PolicyBaselineRequired, PolicyReasonOperator)
	ref2 := mustRef(t, r2)
	a2 := f.g.Authority
	a2.ManifestVersion++
	a2.Sequencer = Launch{fixtureUUID(0x66), fixtureUUID(0x69)}
	a2.OwnerPartner = Launch{fixtureUUID(0x88), fixtureUUID(0x89)}
	h2, err := NormalAuthorityHash(a2)
	if err != nil {
		t.Fatal(err)
	}
	p3 := r2.Payload.(ReplicaPolicy)
	p3.Authority, p3.Previous, p3.Reason = h2, &ref2, PolicyReasonReassert
	s3 := f.sequencer
	s3.Origin, s3.Journal = a2.Sequencer.Node, fixtureUUID(0x6a)
	r3 := NormalRecord{Stream: s3, Sequence: 1, Operation: f.g.Operation, Creator: a2.Sequencer, Payload: p3}
	records := []NormalRecord{r1, r2, r3}
	chain := make([][]byte, len(records))
	for i, r := range records {
		b, err := EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		chain[i] = b
	}
	return chain, map[Hash]Launch{f.authority: f.g.Authority.Sequencer, h2: a2.Sequencer}, records
}

func TestReplicaPolicyChain(t *testing.T) {
	f := newRetentionFixture(t)
	chain, sequencers, records := policyChain(t, f)
	latest, err := VerifyReplicaPolicyChain(chain, sequencers)
	if err != nil {
		t.Fatal(err)
	}
	if p := latest.Payload.(ReplicaPolicy); p.Reason != PolicyReasonReassert || p.Serial != 2 {
		t.Fatalf("latest policy %+v", p)
	}
	encode := func(rs ...NormalRecord) [][]byte {
		out := [][]byte{}
		for _, r := range rs {
			b, err := EncodeNormal(r)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, b)
		}
		return out
	}
	ref1 := mustRef(t, records[0])
	skip := f.policy(2, 3, &ref1, PolicyIncremental, PolicyReasonOperator)
	changed := records[2]
	p := changed.Payload.(ReplicaPolicy)
	p.Suffix = []StreamStart{{f.g.Origin, 7}}
	changed.Payload = p
	otherReplica := f.policy(2, 2, &ref1, PolicyIncremental, PolicyReasonOperator)
	q := otherReplica.Payload.(ReplicaPolicy)
	q.Replica = fixtureUUID(0x44)
	otherReplica.Payload = q
	wrongPrevious := f.policy(2, 2, &ref1, PolicyIncremental, PolicyReasonOperator)
	w := wrongPrevious.Payload.(ReplicaPolicy)
	bad := ref1
	bad.SHA256[0] ^= 1
	w.Previous = &bad
	wrongPrevious.Payload = w
	for _, test := range []struct {
		name       string
		chain      [][]byte
		sequencers map[Hash]Launch
	}{
		{"empty", nil, sequencers},
		{"starts mid-chain", chain[1:], sequencers},
		{"serial skip", encode(records[0], skip), sequencers},
		{"reassert changes policy", encode(records[0], records[1], changed), sequencers},
		{"other replica", encode(records[0], otherReplica), sequencers},
		{"wrong previous", encode(records[0], wrongPrevious), sequencers},
		{"unknown authority", chain, map[Hash]Launch{f.authority: f.g.Authority.Sequencer}},
		{"creator is not sequencer", chain, map[Hash]Launch{f.authority: f.g.OriginLaunch, records[2].Payload.(ReplicaPolicy).Authority: records[2].Creator}},
		{"not a policy", encode(f.release(9, 5)), sequencers},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := VerifyReplicaPolicyChain(test.chain, test.sequencers); err == nil {
				t.Fatal("chain accepted")
			}
		})
	}
}

// retentionLiterals hand-assemble one vector per RC05 kind field by field,
// without the reflective wire encoder, so the goldens are codec-independent.
func retentionLiterals() (release, policy []byte) {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	h := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	u16 := func(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
	count := func(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
	stream := bytes.Join([][]byte{u(1), u(2), u(3), u(4), u64(7), u(5), u(6)}, nil)
	creator := append(u(5), u(8)...)
	seqStream := bytes.Join([][]byte{u(1), u(2), u(3), u(4), u64(7), u(11), u(12)}, nil)
	seqCreator := append(u(11), u(13)...)
	var floorBytes [][]byte
	for c := uint16(1); c <= 11; c++ {
		if c == 2 {
			floorBytes = append(floorBytes, u16(c), []byte{2}, u64(5))
			continue
		}
		floorBytes = append(floorBytes, u16(c), []byte{1}, u64(0))
	}
	releaseBody := bytes.Join([][]byte{
		stream, u64(9), u(7), creator, make([]byte, 12), // creator header
		h(0xa1), stream, u64(4), // Authority, Stream, Through
		stream, u64(4), creator, u16(NormalChoiceKind), h(0xf4), // Last
		u64(0), h(0xc1), h(0xc2), u(10), // Index, Seal, Checkpoint, Lease
		count(11), bytes.Join(floorBytes, nil), // Floors
	}, nil)
	policyBody := bytes.Join([][]byte{
		seqStream, u64(3), u(7), seqCreator, make([]byte, 12), // creator header
		h(0xa1), u(2), u(5), u64(2), // Authority, Volume, Replica, Serial
		{1}, seqStream, u64(2), seqCreator, u16(NormalReplicaPolicyKind), h(0xf2), // Previous
		{2, 1}, h(0xe1), // Policy, Reason, Approval
		{1}, h(0xc2), // Checkpoint
		count(1), stream, u64(5), // Suffix
	}, nil)
	frame := func(kind uint16, body []byte) []byte {
		b := []byte("HFSNREC\x00\x00\x03\x00\x02")
		b = append(b, u16(kind)...)
		b = append(b, 0, 0)
		b = binary.BigEndian.AppendUint32(b, uint32(28+len(body)))
		b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
		b = append(append(b, body...), 0, 0, 0, 0)
		fixCRC(b)
		return b
	}
	return frame(NormalSourceReleaseKind, releaseBody), frame(NormalReplicaPolicyKind, policyBody)
}

const (
	sourceReleaseSHA256 = "a57c4c901aee2bf51ceb18d7cc850f65974e1e27f654370c3158702398553e92"
	replicaPolicySHA256 = "8754f12b1e9137f1bfec7f282ffb169f8288125277f2e471df46aff40721f977"
)

func TestRetentionIndependentLiterals(t *testing.T) {
	release, policy := retentionLiterals()
	for _, test := range []struct {
		name, sum string
		literal   []byte
		size      int
	}{
		{"normal3_source_release", sourceReleaseSHA256, release, 735},
		{"normal3_replica_policy", replicaPolicySHA256, policy, 634},
	} {
		b := golden(t, test.name)
		sum := sha256.Sum256(b)
		if len(b) != test.size || hex.EncodeToString(sum[:]) != test.sum {
			t.Fatalf("%s changed: %d %x", test.name, len(b), sum)
		}
		if !bytes.Equal(b, test.literal) {
			t.Fatalf("%s differs from the hand-assembled fields", test.name)
		}
		back, err := DecodeNormal(b)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := EncodeNormal(back); err != nil || !bytes.Equal(again, b) {
			t.Fatalf("%s roundtrip changed: %v", test.name, err)
		}
	}
	s := OriginStream{fixtureUUID(1), fixtureUUID(2), fixtureUUID(3), fixtureUUID(4), 7, fixtureUUID(5), fixtureUUID(6)}
	r, err := DecodeNormal(release)
	if err != nil {
		t.Fatal(err)
	}
	if p := r.Payload.(SourceRelease); p.Stream != s || p.Through != 4 || p.Floors[1] != (CategoryFloor{2, FloorAt, 5}) || p.Last.Sequence != 4 {
		t.Fatalf("decoded release %+v", p)
	}
	r, err = DecodeNormal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if p := r.Payload.(ReplicaPolicy); p.Serial != 2 || p.Previous == nil || p.Previous.Kind != NormalReplicaPolicyKind || len(p.Suffix) != 1 || p.Suffix[0] != (StreamStart{s, 5}) {
		t.Fatalf("decoded policy %+v", p)
	}
}

func FuzzDecodeNormalRetention(f *testing.F) {
	release, policy := retentionLiterals()
	f.Add(release)
	f.Add(policy)
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, candidate := range [][]byte{data, fixedCRC(data)} {
			r, err := DecodeNormal(candidate)
			if err != nil {
				continue
			}
			again, err := EncodeNormal(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, candidate) {
				t.Fatal("noncanonical normal roundtrip")
			}
		}
	})
}

func TestNormalRefCodec(t *testing.T) {
	f := newRetentionFixture(t)
	ref := mustRef(t, f.release(9, 5))
	b, err := EncodeNormalRef(ref)
	if err != nil || len(b) != NormalRefSize {
		t.Fatalf("encode: %d %v", len(b), err)
	}
	back, err := DecodeNormalRef(b)
	if err != nil || back != ref {
		t.Fatalf("decode: %v", err)
	}
	for _, bad := range [][]byte{b[:NormalRefSize-1], append(bytes.Clone(b), 0)} {
		if _, err := DecodeNormalRef(bad); err == nil {
			t.Fatal("wrong-size ref accepted")
		}
	}
	hole := bytes.Clone(b)
	binary.BigEndian.PutUint16(hole[144:], 20)
	_, err = DecodeNormalRef(hole)
	requireError(t, err, Corrupt)
	ref.Creator.Node = fixtureUUID(0x01)
	_, err = EncodeNormalRef(ref)
	requireError(t, err, Corrupt)
}

// TestRetentionGraphDependencies pins the RC18 clarification: in
// VerifyNormalGraph, ReplicaPolicy.Previous and SourceRelease.Last are
// ordinary typed dependencies.
func TestRetentionGraphDependencies(t *testing.T) {
	newGraph := func(t *testing.T) (*lifetimeFixture, retentionFixture) {
		f := newLifetimeFixture(t)
		r := newRetentionFixture(t)
		return f, r
	}
	t.Run("policy chain resolves", func(t *testing.T) {
		f, r := newGraph(t)
		first := f.add(t, r.policy(1, 1, nil, PolicyIncremental, PolicyReasonOperator))
		f.add(t, r.policy(2, 2, &first, PolicyBaselineRequired, PolicyReasonOperator))
		if err := f.verify(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("policy omits previous", func(t *testing.T) {
		f, r := newGraph(t)
		first := f.add(t, r.policy(1, 1, nil, PolicyIncremental, PolicyReasonOperator))
		second := f.add(t, r.policy(2, 2, &first, PolicyBaselineRequired, PolicyReasonOperator))
		f.nodes[second] = RecoveryNode{second, []NormalRef{}}
		requireMessage(t, f.verify(), "omitted typed dependency")
	})
	t.Run("release omits last", func(t *testing.T) {
		f, r := newGraph(t)
		release := f.add(t, r.release(9, 5))
		f.nodes[release] = RecoveryNode{release, []NormalRef{}}
		requireMessage(t, f.verify(), "omitted typed dependency")
	})
	t.Run("release names a frame missing from the graph", func(t *testing.T) {
		f, r := newGraph(t)
		f.add(t, r.release(9, 5))
		requireMessage(t, f.verify(), "incomplete/cyclic graph")
	})
}

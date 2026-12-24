package baseline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task 9d5, slice 6c4: version 2, whose claims lie in artifacts of their own.

// artifacts stands for a store: bytes by name.
type artifacts map[string][]byte

func (a artifacts) read(_ context.Context, ref record.ArtifactRef) ([]byte, error) {
	data, ok := a[ref.Name]
	if !ok {
		return nil, fsapi.NotFound
	}
	return data, nil
}

// put stores data as closurestore does. The chunk root is not looked at here.
func (a artifacts) put(data []byte) record.ArtifactRef {
	sum := sha256.Sum256(data)
	ref := record.ArtifactRef{Name: hex.EncodeToString(sum[:]), Length: uint64(len(data)), SHA256: sum, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{1}}
	a[ref.Name] = data
	return ref
}

// testClaims are the claims of the slots 1 to n under authority, the last one of cut if n
// is its serial. Slot 1 builds on before.
func testClaims(t *testing.T, authority record.Hash, n int, cut record.SelectedRef, before *record.SelectedRef) (claims []logicalview.Claim) {
	t.Helper()
	for serial := 1; serial <= n; serial++ {
		selected := cut
		selected.Slot.Authority, selected.Slot.Serial = authority, uint64(serial)
		if selected.Slot != cut.Slot {
			selected.Certificate.Sequence, selected.Certificate.SHA256 = uint64(serial), record.Hash{authority[0], byte(serial)}
		}
		stage := logicalview.Stage{Slot: selected.Slot, Previous: before, Claim: claimID(authority, serial), Intent: []byte{byte(serial)}}
		claims = append(claims, resolvedClaim(t, stage, selected))
		before = &claims[len(claims)-1].Evidence.Selected
	}
	return claims
}

func claimID(authority record.Hash, serial int) fsapi.UUID {
	u := id(byte(serial))
	u[0], u[1] = 0x77, authority[0]
	return u
}

func resolvedClaim(t *testing.T, stage logicalview.Stage, selected record.SelectedRef) logicalview.Claim {
	t.Helper()
	raw, err := json.Marshal(stage)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	return logicalview.Claim{Stage: stage, Digest: digest, Evidence: &logicalview.Evidence{Digest: digest, Selected: selected, Result: []byte("result"), Proof: []byte("proof")}}
}

// known is the state whose ledger has the IDs of claims, in the state given.
func known(t *testing.T, state uint8, claims ...logicalview.Claim) logicalview.RecoveryState {
	t.Helper()
	s := testState(t)
	for _, c := range claims {
		s.Identities = append(s.Identities, logicalview.RecoveryIdentity{ID: c.Stage.Claim, State: state})
	}
	slices.SortFunc(s.Identities, func(a, b logicalview.RecoveryIdentity) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	s.Allocations = []logicalview.RecoveryAllocation{{Object: s.Used[1], Claim: claims[0].Stage.Claim}}
	return s
}

// ranges writes claims in artifacts that end after the given numbers of claims.
func (a artifacts) ranges(t *testing.T, claims []logicalview.Claim, ends ...int) (out []Range) {
	t.Helper()
	from := 0
	for _, end := range ends {
		raw, r, err := EncodeClaims(testAuthority().Cluster, testAuthority().Closure, claims[from:end])
		if err != nil {
			t.Fatal(err)
		}
		r.Artifact = a.put(raw)
		out, from = append(out, r), end
	}
	return out
}

// second is version 2 of testState with its seven claims in ranges of 3, 3 and 1.
func second(t *testing.T, state uint8) (Baseline, artifacts, []logicalview.Claim) {
	t.Helper()
	b, err := New(testAuthority(), testState(t))
	if err != nil {
		t.Fatal(err)
	}
	claims, store := testClaims(t, b.Cut.Slot.Authority, 7, b.Cut, nil), artifacts{}
	if b, err = New(testAuthority(), known(t, state, claims...)); err != nil {
		t.Fatal(err)
	}
	if b, err = b.WithRanges(store.ranges(t, claims, 3, 6, 7)); err != nil {
		t.Fatal(err)
	}
	return b, store, claims
}

func manifestOf(t *testing.T, b Baseline) ([]byte, record.ClosureCheckpoint) {
	t.Helper()
	raw, s, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw, record.ClosureCheckpoint{Cluster: b.Cluster, Closure: b.Closure, Authority: b.Cut.Slot.Authority, Cut: b.Cut,
		Volumes: []record.VolumeCut{{Volume: b.Volume, Generation: b.Generation, Cut: b.Cut}}, Catalog: s.Catalog, Payload: s.Payload, Ledgers: s.Ledgers}
}

// collect returns every claim that a reader gets.
func collect(t *testing.T, b Baseline, a artifacts) (out []logicalview.Claim, err error) {
	t.Helper()
	err = b.ClaimsFrom(a.read).EachClaim(t.Context(), func(c logicalview.Claim) error { out = append(out, c); return nil })
	sameVerdict(t, b, a, err)
	return out, err
}

// What version 2 writes it reads again, claims, ledger and ranges, and the bytes do not
// depend on whether the view still had the claims. Any changed byte is refused.
func TestBaselineV2RoundTrip(t *testing.T) {
	b, store, claims := second(t, claimLive)
	raw, m := manifestOf(t, b)
	got, err := Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	if again, _, err := got.Encode(); err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("another encoding: %v", err)
	}
	if !got.Ranged() || !slices.Equal(got.Ranges, b.Ranges) || len(got.State.Identities) != 8 || len(got.State.Used) != 3 || len(got.State.Allocations) != 1 ||
		got.State.Allocations[0].Claim != claims[0].Stage.Claim || len(got.State.Claims) != 0 {
		t.Fatalf("%+v", got.State)
	}
	read, err := collect(t, got, store)
	want, _ := json.Marshal(claims)
	if have, _ := json.Marshal(read); err != nil || !bytes.Equal(have, want) {
		t.Fatalf("%d other claims: %v", len(read), err)
	}
	retired, _, _ := second(t, claimRetired)
	if other, _ := manifestOf(t, retired); !bytes.Equal(other, raw) {
		t.Fatal("the bytes depend on what the view retired")
	}
	for i := range raw {
		bad := slices.Clone(raw)
		bad[i] ^= 1
		if _, err := Decode(m, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("byte %d: %v", i, err)
		}
	}
}

// Version 1 is written and read byte for byte as before: version 2 changes nothing there.
func TestBaselineV1StillReads(t *testing.T) {
	raw, m := made(t)
	b, err := Decode(m, raw)
	if err != nil || b.Ranged() || binary.BigEndian.Uint32(raw[8:]) != 1 {
		t.Fatalf("not version 1: %v", err)
	}
	ledgers, err := json.Marshal(b.State)
	if err != nil || !bytes.HasSuffix(raw, ledgers) {
		t.Fatalf("its ledgers are not the JSON of the state: %v", err)
	}
	second, _, _ := second(t, claimRetired)
	if raw, _ := manifestOf(t, second); binary.BigEndian.Uint32(raw[8:]) != 2 {
		t.Fatal("version 2 does not say so")
	}
}

// A ledgers section with the right digest is still held to its rules.
func TestBaselineV2ChecksItsLedgers(t *testing.T) {
	good, _, _ := second(t, claimRetired)
	_, m := manifestOf(t, good)
	ledgers, err := good.encodeRanged()
	if err != nil {
		t.Fatal(err)
	}
	try := func(ledgers []byte) error {
		raw, m := withLedgers(t, good, m, ledgers)
		_, err := Decode(m, raw)
		return err
	}
	if err := try(ledgers); err != nil {
		t.Fatal(err)
	}
	core := 4 + int(binary.BigEndian.Uint32(ledgers))
	edit := func(f func(raw []byte) []byte) []byte { return f(slices.Clone(ledgers)) }
	floor := len(ledgers) - 3*rangeBytes - 4 - 8
	for name, raw := range map[string][]byte{
		"empty":       {},
		"trailing":    append(slices.Clone(ledgers), 0),
		"cut off":     ledgers[:len(ledgers)-1],
		"many IDs":    edit(func(raw []byte) []byte { binary.BigEndian.PutUint32(raw[core:], 1<<32-1); return raw }),
		"no ranges":   edit(func(raw []byte) []byte { binary.BigEndian.PutUint32(raw[floor+8:], 0); return raw[:floor+12] }),
		"state 2":     edit(func(raw []byte) []byte { raw[core+4+idBytes+16] = claimLive; return raw }),
		"IDs swapped": edit(func(raw []byte) []byte { swap(raw[core+4:], idBytes); return raw }),
		"objects swapped": edit(func(raw []byte) []byte {
			swap(raw[core+4+8*idBytes+4:], objectBytes)
			return raw
		}),
		"a space in the JSON": edit(func(raw []byte) []byte {
			binary.BigEndian.PutUint32(raw, uint32(core-4+1))
			return slices.Insert(raw, core, ' ')
		}),
	} {
		if err := try(raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := try(edit(func(raw []byte) []byte { raw[floor+7] = 1; return raw })); !errors.Is(err, ErrReceiptFloor) {
		t.Errorf("a receipt floor: %v", err)
	}
}

func swap(raw []byte, size int) {
	first := slices.Clone(raw[:size])
	copy(raw, raw[size:2*size])
	copy(raw[size:], first)
}

// withLedgers is the artifact of b with other ledgers, and the manifest for it.
func withLedgers(t *testing.T, b Baseline, m record.ClosureCheckpoint, ledgers []byte) ([]byte, record.ClosureCheckpoint) {
	t.Helper()
	raw, s, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	old, err := b.encodeRanged()
	if err != nil {
		t.Fatal(err)
	}
	files := raw[headerSize : len(raw)-len(old)]
	payload := 0
	for _, d := range b.Snapshot.Data {
		payload += len(d)
	}
	s.Ledgers = sha256.Sum256(ledgers)
	head, err := header(b, s, [3]uint64{uint64(len(files) - payload), uint64(payload), uint64(len(ledgers))})
	if err != nil {
		t.Fatal(err)
	}
	m.Ledgers = s.Ledgers
	return slices.Concat(head, files, ledgers), m
}

// The ranges must join from slot 1 to the cut, authority by authority.
func TestClaimRangesGap(t *testing.T) {
	b, _, _ := second(t, claimRetired)
	for name, edit := range map[string]func(r []Range) []Range{
		"the first missing": func(r []Range) []Range { return r[1:] },
		"one missing":       func(r []Range) []Range { return slices.Delete(r, 1, 2) },
		"the last missing":  func(r []Range) []Range { return r[:2] },
		"one twice":         func(r []Range) []Range { return slices.Insert(r, 1, r[0]) },
		"a slot twice":      func(r []Range) []Range { r[1].First--; return r },
		"backwards":         func(r []Range) []Range { r[1].First, r[1].Last = r[1].Last, r[1].First; return r },
		"past the cut":      func(r []Range) []Range { r[2].Last++; return r },
		"another authority": func(r []Range) []Range { r[2].Authority = record.Hash{8}; return r },
		"no authority":      func(r []Range) []Range { r[0].Authority = record.Hash{}; return r },
	} {
		if _, err := b.WithRanges(edit(slices.Clone(b.Ranges))); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Two authorities in one chain both start at slot 1 (D5). A gap in either is refused, and
// so is an authority that comes back.
func TestClaimRangesOfTwoAuthorities(t *testing.T) {
	b, _, _ := second(t, claimRetired)
	store, old := artifacts{}, record.Hash{0xee}
	first := testClaims(t, old, 4, b.Cut, nil)
	now := testClaims(t, b.Cut.Slot.Authority, 7, b.Cut, &first[3].Evidence.Selected)
	all := append(slices.Clone(first), now...)
	b, err := New(testAuthority(), known(t, claimLive, all...))
	if err != nil {
		t.Fatal(err)
	}
	both := append(store.ranges(t, first, 2, 4), store.ranges(t, now, 5, 7)...)
	if b, err = b.WithRanges(both); err != nil {
		t.Fatal(err)
	}
	raw, m := manifestOf(t, b)
	if b, err = Decode(m, raw); err != nil {
		t.Fatal(err)
	}
	if got, err := collect(t, b, store); err != nil || len(got) != 11 || got[4].Stage.Slot.Serial != 1 {
		t.Fatalf("%d claims: %v", len(got), err)
	}
	for name, ranges := range map[string][]Range{
		"a gap in the old one": both[1:],
		"a gap in the new one": {both[0], both[1], both[3]},
		"the old one last":     {both[2], both[3], both[0], both[1]},
		"the old one between":  {both[0], both[2], both[1], both[3]},
		"both of them again":   {both[0], both[1], both[2], both[3], both[0], both[1], both[2], both[3]},
	} {
		if _, err := b.WithRanges(ranges); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Whatever is wrong with an artifact, the reader refuses and names it.
func TestClaimArtifactsAreHeldToTheirRange(t *testing.T) {
	b, store, claims := second(t, claimRetired)
	middle := b.Ranges[1].Artifact.Name
	encode := func(edit func(c []logicalview.Claim)) []byte { // past every check of EncodeClaims
		some := slices.Clone(claims[3:6])
		edit(some)
		out := claimsHead(b.Cluster, b.Closure, b.Ranges[1])
		for _, c := range some {
			raw, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			out = append(binary.BigEndian.AppendUint32(out, uint32(len(raw))), raw...)
		}
		return out
	}
	stray := claims[4].Stage
	stray.Previous = &claims[2].Evidence.Selected
	foreign := claims[4].Stage
	foreign.Claim = id(99)
	whole := encode(func([]logicalview.Claim) {})
	version, closure := slices.Clone(whole), slices.Clone(whole)
	version[11], closure[16+16] = 2, closure[16+16]^1
	for name, data := range map[string][]byte{
		"a claim changed":     encode(func(c []logicalview.Claim) { c[1].Stage.Intent = []byte("other") }),
		"a claim in doubt":    encode(func(c []logicalview.Claim) { c[1].Evidence = nil }),
		"claims swapped":      encode(func(c []logicalview.Claim) { c[0], c[1] = c[1], c[0] }),
		"another predecessor": encode(func(c []logicalview.Claim) { c[1] = resolvedClaim(t, stray, c[1].Evidence.Selected) }),
		"an unknown ID":       encode(func(c []logicalview.Claim) { c[1] = resolvedClaim(t, foreign, c[1].Evidence.Selected) }),
		"one claim less":      whole[:len(whole)-4-int(lastLength(whole))],
		"cut off":             whole[:len(whole)-1],
		"another version":     version,
		"another closure":     closure,
		"another range":       store[b.Ranges[0].Artifact.Name],
		"empty":               {},
	} {
		bad, other := b, artifacts{}
		bad.Ranges = slices.Clone(b.Ranges)
		bad.Ranges[1].Artifact = other.put(data)
		for name, raw := range store {
			other[name] = raw
		}
		if _, err := collect(t, bad, other); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "slots 4 to 6") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another claim of the same length, whole in itself: only the hash tells.
	forged := claims[4].Stage
	var same []byte
	for n := byte(100); len(same) != len(whole); n++ {
		forged.Intent = []byte{n}
		same = encode(func(c []logicalview.Claim) { c[1] = resolvedClaim(t, forged, c[1].Evidence.Selected) })
	}
	other := artifacts{middle: same}
	for name, raw := range store {
		if name != middle {
			other[name] = raw
		}
	}
	if _, err := collect(t, b, other); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), middle) {
		t.Errorf("other bytes under the name: %v", err)
	}
	delete(other, middle)
	if _, err := collect(t, b, other); !errors.Is(err, fsapi.NotFound) || !strings.Contains(err.Error(), middle) {
		t.Errorf("missing: %v", err)
	}
}

// lastLength is the length of the last claim in an artifact.
func lastLength(data []byte) (n uint32) {
	for rest := data[claimsHeader:]; len(rest) > 0; rest = rest[4+n:] {
		n = binary.BigEndian.Uint32(rest)
	}
	return n
}

// The last claim must be the cut's own, not only of its slot.
func TestClaimsEndAtTheCut(t *testing.T) {
	b, _, claims := second(t, claimRetired)
	other := b.Cut
	other.Certificate.SHA256 = record.Hash{0x55}
	claims[6] = resolvedClaim(t, claims[6].Stage, other)
	store := artifacts{}
	b.Ranges = store.ranges(t, claims, 7)
	if _, err := collect(t, b, store); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "another cut") {
		t.Fatal(err)
	}
}

func TestEncodeClaimsRefuses(t *testing.T) {
	b, _, claims := second(t, claimRetired)
	doubt := slices.Clone(claims)
	doubt[2].Evidence = nil
	for name, some := range map[string][]logicalview.Claim{"none": nil, "a gap": {claims[0], claims[2]}, "twice": {claims[0], claims[0]}, "one in doubt": doubt} {
		if _, _, err := EncodeClaims(b.Cluster, b.Closure, some); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A view without a permanent ledger refuses version 2 by name, before it reads anything.
func TestRestoreV2NeedsTheLedger(t *testing.T) {
	b, _, _ := second(t, claimRetired)
	if _, err := b.Restore(t.Context(), logicalview.Config{}, nil); !errors.Is(err, ErrNeedsLedger) {
		t.Fatal(err)
	}
}

// The rule of D3: whatever floor the image has, a replay on it needs no receipts up to the
// cut, and the floor of an image that is written stays zero until 6c6.
func TestRestoreDropsReceiptsUpToK(t *testing.T) {
	b, _, _ := second(t, claimRetired)
	at := b // an image with a history, which is only looked at
	at.Snapshot.Image.Position.Sequence = 7
	for _, floor := range []uint64{0, 3, 7} {
		if at.ReceiptFloor = floor; at.ReplayFloor() != 7 {
			t.Errorf("with floor %d the replay keeps receipts from %d on", floor, at.ReplayFloor())
		}
		b.ReceiptFloor = floor
		if _, _, err := b.Encode(); (floor == 0) != (err == nil) || floor > 0 && !errors.Is(err, ErrReceiptFloor) {
			t.Errorf("floor %d: %v", floor, err)
		}
	}
}

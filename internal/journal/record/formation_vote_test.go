package record

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"testing"
)

// voteFixture is one valid PREPARED vote and its encoding under f.oa.
func voteFixture(t *testing.T) (controlFixture, FormationVote, []byte) {
	t.Helper()
	f := newControlFixture(t)
	var manifest Hash
	for i := range manifest {
		manifest[i] = 0x5a
	}
	vote := FormationVote{Formation: fixtureUUID(0xe0), Manifest: manifest, Phase: FormationPrepared}
	b, err := EncodeControl(NormalControl{f.oa, vote})
	if err != nil {
		t.Fatal(err)
	}
	return f, vote, b
}

// z45: FORMATION_VOTE is control kind 11. Its body after the ControlHeader
// is Formation:uuid || Manifest:Hash || Phase:u8, in declaration order; it
// round-trips, and both phases encode.
func TestFormationVoteControlKind(t *testing.T) {
	f, vote, b := voteFixture(t)
	manifest := vote.Manifest
	h := f.oa
	var want []byte
	want = append(want, h.Authority[:]...)
	want = append(want, h.Closure[:]...)
	for _, l := range []Launch{h.Sender, h.Receiver} {
		want = append(want, l.Node[:]...)
		want = append(want, l.Incarnation[:]...)
	}
	want = append(want, h.Session[:]...)
	want = append(want, vote.Formation[:]...)
	want = append(want, manifest[:]...)
	want = append(want, 1)
	env := make([]byte, 24)
	copy(env, "HFSNCTL\x00")
	binary.BigEndian.PutUint16(env[8:], NormalMajor)
	binary.BigEndian.PutUint16(env[12:], 11)
	binary.BigEndian.PutUint32(env[16:], uint32(28+len(want)))
	binary.BigEndian.PutUint32(env[20:], uint32(len(want)))
	env = append(env, want...)
	env = binary.BigEndian.AppendUint32(env, crc32.Checksum(env, crc32.MakeTable(crc32.Castagnoli)))
	if !bytes.Equal(b, env) {
		t.Fatalf("FORMATION_VOTE layout differs:\n got %x\nwant %x", b, env)
	}
	back, err := DecodeControl(b)
	if err != nil || back.Payload != vote || back.Header != f.oa {
		t.Fatalf("roundtrip: %+v %v", back, err)
	}
	if _, err := DecodeNormal(b); err == nil {
		t.Fatal("record reader accepted a formation vote")
	}
	commit := vote
	commit.Phase = FormationCommitted
	if _, err := EncodeControl(NormalControl{f.ao, commit}); err != nil {
		t.Fatalf("COMMITTED: %v", err)
	}
}

// z45: only phases 1 (PREPARED) and 2 (COMMITTED) with a formation UUID and
// a nonzero manifest hash encode or decode.
func TestFormationVoteControlKindRefusals(t *testing.T) {
	f, vote, b := voteFixture(t)
	manifest := vote.Manifest
	for name, bad := range map[string]FormationVote{
		"phase 0":           {Formation: vote.Formation, Manifest: manifest},
		"phase 3":           {Formation: vote.Formation, Manifest: manifest, Phase: 3},
		"no formation UUID": {Manifest: manifest, Phase: FormationPrepared},
		"no manifest hash":  {Formation: vote.Formation, Phase: FormationPrepared},
	} {
		if _, err := EncodeControl(NormalControl{f.oa, bad}); err == nil {
			t.Fatalf("%s encoded", name)
		}
		raw := bytes.Clone(b)
		body := raw[24 : len(raw)-4]
		copy(body[len(body)-49:], append(append(bad.Formation[:0:0], bad.Formation[:]...), append(bad.Manifest[:], bad.Phase)...))
		binary.BigEndian.PutUint32(raw[len(raw)-4:], crc32.Checksum(raw[:len(raw)-4], crc32.MakeTable(crc32.Castagnoli)))
		if _, err := DecodeControl(raw); err == nil {
			t.Fatalf("%s decoded", name)
		}
	}
}

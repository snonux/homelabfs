package recovery

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func sealReplyFixture(t *testing.T) (*Machine, record.OriginStream, record.LifetimeSeal) {
	t.Helper()
	m := orderMachine()
	s := m.scans[0].Stream
	tail := record.TornTail{Stream: s, Sequence: 1, Length: 7, SHA256: record.Hash{99}}
	m.scans[0].Inspection.Torn = &tail
	if err := m.buildReports(); err != nil {
		t.Fatal(err)
	}
	first := record.NormalVolume{Volume: s.Volume, Generation: s.Generation, Configuration: s.Configuration, Epoch: s.Epoch}
	second := first
	second.Volume = record.UUID{30}
	m.authority = record.NormalAuthority{Cluster: s.Cluster, Volumes: []record.NormalVolume{first, second},
		Sequencer: record.Launch{Node: record.UUID{21}, Incarnation: record.UUID{22}}}
	s.Origin, s.Journal = m.authority.Sequencer.Node, record.UUID{23}
	p := record.LifetimeSeal{Authority: m.hash, Old: m.cfg.Previous, Successor: m.cfg.Successor, Attempt: m.cfg.Attempt, Exclusion: m.exclusion,
		State: 1, Reports: []record.NormalRef{m.reports[m.cfg.Previous][0].Ref}, Torn: []record.TornTail{tail}}
	return m, s, p
}

func TestSealReplyLocationAndCoverage(t *testing.T) {
	m, stream, seal := sealReplyFixture(t)
	check := func(s record.OriginStream, p record.LifetimeSeal, want string) {
		t.Helper()
		raw, _, err := SealFrame(p, s, 2, m.authority.Sequencer, record.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if _, reason := m.checkSeal(raw, m.cfg.Previous); reason != want {
			t.Errorf("stream %+v, %d tails: got %q want %q", s, len(p.Torn), reason, want)
		}
	}
	check(stream, seal, "")
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Creator: m.authority.Sequencer, Operation: record.UUID{88}, Payload: seal})
	if err != nil {
		t.Fatal(err)
	}
	if _, reason := m.checkSeal(raw, m.cfg.Previous); reason != "seal-identity" {
		t.Errorf("different operation: %q", reason)
	}
	for _, change := range []func(*record.OriginStream){
		func(s *record.OriginStream) { s.Cluster[0]++ },
		func(s *record.OriginStream) { s.Volume = m.authority.Volumes[1].Volume },
		func(s *record.OriginStream) { s.Generation[0]++ },
		func(s *record.OriginStream) { s.Configuration[0]++ },
		func(s *record.OriginStream) { s.Epoch++ },
	} {
		other := stream
		change(&other)
		check(other, seal, "seal-stream")
	}
	seal.Torn = nil
	check(stream, seal, "seal-torn")
}

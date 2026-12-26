package csirecord

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
)

const (
	recordMagic    = "homelabfs.csi-records/1 "
	headerBytes    = len(recordMagic) + 2*sha256.Size + 1
	maxRecordBytes = 1 << 20
	maxClaimBytes  = 64 << 10
)

// document is the whole record file: one atomic unit, so a crash never shows
// part of a step. Stages ascend by volume, publications by generation.
type document struct {
	Format          uint64
	Cluster         ID
	Store           ID
	Worker          string
	LastStage       uint64
	LastPublication uint64
	Stages          []Stage
}

func (d document) clone() document {
	d.Stages = slices.Clone(d.Stages)
	for i := range d.Stages {
		d.Stages[i] = d.Stages[i].clone()
	}
	return d
}

func (s Stage) clone() Stage {
	s.Publications = slices.Clone(s.Publications)
	return s
}

func (d *document) find(volume ID) (int, bool) {
	return slices.BinarySearchFunc(d.Stages, volume, func(s Stage, v ID) int { return bytes.Compare(s.Volume[:], v[:]) })
}

func (d document) validate() error {
	if d.Format != recordFormat || !d.Cluster.Valid() || !d.Store.Valid() || !validName(d.Worker) || d.Stages == nil {
		return fmt.Errorf("%w: header", ErrCorrupt)
	}
	generations, targets := map[uint64]bool{}, map[string]bool{}
	for i, s := range d.Stages {
		if i > 0 && bytes.Compare(d.Stages[i-1].Volume[:], s.Volume[:]) >= 0 {
			return fmt.Errorf("%w: stages are not ascending", ErrCorrupt)
		}
		if err := s.validate(); err != nil {
			return err
		}
		if s.Generation > d.LastStage || generations[s.Generation] {
			return fmt.Errorf("%w: stage generation %d", ErrCorrupt, s.Generation)
		}
		generations[s.Generation] = true
	}
	generations = map[uint64]bool{}
	for _, s := range d.Stages {
		for _, p := range s.Publications {
			if p.Generation > d.LastPublication || generations[p.Generation] || targets[p.Target] {
				return fmt.Errorf("%w: publication generation %d", ErrCorrupt, p.Generation)
			}
			generations[p.Generation], targets[p.Target] = true, true
		}
	}
	return nil
}

func (s Stage) validate() error {
	bad := func(what string) error { return fmt.Errorf("%w: stage %s: %s", ErrCorrupt, s.Volume, what) }
	if !s.Volume.Valid() || !s.Boot.Valid() || !validName(s.View) || s.Generation == 0 || s.Publications == nil {
		return bad("identity")
	}
	if s.SharedReaders && !s.ReadOnly {
		return bad("shared writer")
	}
	if s.Authority.Check() != nil {
		return bad("authority")
	}
	switch s.State {
	case Claiming, Staged:
		if s.End != "" {
			return bad("end of a live stage")
		}
	case Closing, Releasing:
		if s.End != Unmounted && s.End != Rebooted && s.End != Abandoned {
			return bad("end")
		}
	default:
		return bad("state")
	}
	if s.Refused && !s.WasComplete() {
		return bad("mark on a stage that was never complete")
	}
	if s.State != Staged && len(s.Publications) != 0 {
		return bad("publications outside a staged state")
	}
	for i, p := range s.Publications {
		if p.Generation == 0 || i > 0 && s.Publications[i-1].Generation >= p.Generation || !validPod(p.Pod) || !validTarget(p.Target) || p.Mode.check() != nil || p.Mode.ReadOnly() != s.ReadOnly {
			return bad("publication")
		}
	}
	return nil
}

func encodeDocument(d document) ([]byte, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	if headerBytes+len(body) > maxRecordBytes {
		return nil, fmt.Errorf("%w: record file exceeds %d bytes", ErrExhausted, maxRecordBytes)
	}
	sum := sha256.Sum256(body)
	return append([]byte(recordMagic+hex.EncodeToString(sum[:])+"\n"), body...), nil
}

func decodeDocument(data []byte) (document, error) {
	if len(data) <= headerBytes || len(data) > maxRecordBytes {
		return document{}, fmt.Errorf("%w: record file length %d", ErrCorrupt, len(data))
	}
	var d document
	if err := json.Unmarshal(data[headerBytes:], &d); err != nil {
		return document{}, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	// Re-encoding checks the magic, the checksum and every spelling at once:
	// unknown, duplicate, missing or reordered fields cannot survive it.
	again, err := encodeDocument(d)
	if err != nil {
		return document{}, err
	}
	if !bytes.Equal(again, data) {
		return document{}, fmt.Errorf("%w: not canonical", ErrCorrupt)
	}
	return d, nil
}

func encodeClaim(c Claim) ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if len(data) > maxClaimBytes {
		return nil, fmt.Errorf("%w: claim exceeds %d bytes", ErrExhausted, maxClaimBytes)
	}
	return data, nil
}

func decodeClaim(data []byte, cluster, volume ID) (Claim, error) {
	if len(data) == 0 || len(data) > maxClaimBytes {
		return Claim{}, fmt.Errorf("%w: claim length %d", ErrCorrupt, len(data))
	}
	var c Claim
	if err := json.Unmarshal(data, &c); err != nil {
		return Claim{}, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	again, err := encodeClaim(c)
	if err != nil {
		return Claim{}, err
	}
	if !bytes.Equal(again, data) || c.Cluster != cluster || c.Volume != volume {
		return Claim{}, fmt.Errorf("%w: claim is not canonical or not this volume's", ErrCorrupt)
	}
	return c, nil
}

package setpack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Schemas of the files beside the archives, and what they may have.
const (
	SlipSchema   = "homelabfs.snapshot-slip/1"
	PapersSchema = "homelabfs.snapshot-papers/1"
	MaxPapers    = 64 << 20
	maxSlip      = 256 << 10
)

// Slip says what an archive holds. It is written behind the archive, so one without a slip is not whole.
type Slip struct {
	Schema string `json:"schema"`
	Entry  []byte `json:"entry"` // the storage entry of the hold tool, whose digest the hold-ack has
	SHA256 string `json:"sha256"`
	Length int64  `json:"length"`
}

// Papers are what a set needs beside its datasets, from A or B of the authority that made it.
type Papers struct {
	Schema       string   `json:"schema"`
	Set          string   `json:"set"`
	Allowlist    []byte   `json:"allowlist"`
	Authority    []byte   `json:"authority"`
	Records      [][]byte `json:"records"` // frames: CUT, RELEASED and the hold-acks that this one names
	Coordination []byte   `json:"coordination"`
	Format       string   `json:"coordination_format"`
	Revision     int64    `json:"coordination_revision"`
	SHA256       string   `json:"sha256"` // of all this without it: the papers have no slip
}

// Names of the files of one set in a folder.
func ArchiveName(set, node, role string) string { return set + "-" + node + "-" + role + ".tar" }
func SlipName(set, node, role string) string    { return set + "-" + node + "-" + role + ".slip.json" }
func PapersName(set string) string              { return set + ".papers.json" }

// Encode is the slip as a file.
func (s Slip) Encode() ([]byte, error) { return json.Marshal(s) }

// DecodeSlip takes a slip and the storage entry in it.
func DecodeSlip(raw []byte) (Slip, snapshot.StorageEntry, error) {
	var s Slip
	if err := strict(raw, maxSlip, &s); err != nil {
		return s, snapshot.StorageEntry{}, fmt.Errorf("the slip: %w", err)
	}
	if h, err := hex.DecodeString(s.SHA256); s.Schema != SlipSchema || err != nil || len(h) != 32 || s.Length <= 0 {
		return s, snapshot.StorageEntry{}, errors.New("the slip is none of this version")
	}
	e, err := snapshot.DecodeStorageEntry(s.Entry)
	return s, e, err
}

// Encode is the papers as a file, with their sum.
func (p Papers) Encode() ([]byte, error) {
	var err error
	if p.SHA256, err = p.sum(); err != nil {
		return nil, err
	}
	return json.Marshal(p)
}

func (p Papers) sum() (string, error) {
	p.SHA256 = ""
	raw, err := json.Marshal(p)
	d := sha256.Sum256(raw)
	return hex.EncodeToString(d[:]), err
}

// DecodePapers takes the papers of a set. What they say is checked by whoever lays the set out.
func DecodePapers(raw []byte) (p Papers, err error) {
	if err := strict(raw, MaxPapers, &p); err != nil {
		return p, fmt.Errorf("the papers: %w", err)
	}
	if p.Schema != PapersSchema || p.Set == "" || len(p.Allowlist) == 0 || len(p.Authority) == 0 || len(p.Records) == 0 || len(p.Coordination) == 0 || p.Format == "" || p.Revision <= 0 {
		return p, errors.New("the papers are none of this version, or not whole")
	}
	if sum, err := p.sum(); err != nil || sum != p.SHA256 {
		return p, errors.Join(errors.New("the papers changed since they were written"), err)
	}
	return p, nil
}

func strict(raw []byte, most int, to any) error {
	if len(raw) > most {
		return fmt.Errorf("%d bytes, and at most %d", len(raw), most)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(to); err != nil {
		return err
	}
	if d.More() {
		return errors.New("something is behind it")
	}
	return nil
}

// RecordsOf picks out of all frames of a pair's book what a captured set needs: its CUT, its RELEASED and the hold-acks that this one names. It gives
// what the CUT says too. A later pair can write the same end once more; the first one counts then.
func RecordsOf(frames [][]byte, set record.UUID) (out [][]byte, cut snapshot.Barrier, err error) {
	var cutFrame, released []byte
	var end snapshot.Barrier
	acks := map[record.NormalRef][]byte{}
	for _, raw := range frames {
		x, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, cut, err
		}
		switch p := x.Payload.(type) {
		case snapshot.Barrier:
			switch {
			case p.Set != set:
			case p.Phase == snapshot.PhaseCut && cutFrame == nil:
				cutFrame, cut = raw, p
			case p.Phase == snapshot.PhaseReleased && released == nil:
				released, end = raw, p
			case p.Phase == snapshot.PhaseReleased && reflect.DeepEqual(p, end):
			case p.Phase == snapshot.PhaseCut || p.Phase == snapshot.PhaseReleased:
				return nil, cut, fmt.Errorf("two records of phase %s of set %s", p.Phase, set)
			case p.Phase == snapshot.PhaseAborted:
				return nil, cut, fmt.Errorf("set %s was not captured: it ended as INCOMPLETE, %s", set, p.Reason)
			}
		case snapshot.HoldAck:
			if p.Set != set {
				continue
			}
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, cut, err
			}
			acks[ref] = raw
		}
	}
	if cutFrame == nil || released == nil {
		return nil, cut, fmt.Errorf("%w: this node has no record that set %s was captured. Is it A or B, and is the set RELEASED?", fs.ErrNotExist, set)
	}
	out = [][]byte{cutFrame, released}
	for _, ref := range end.Acks {
		raw := acks[ref]
		if raw == nil {
			return nil, cut, fmt.Errorf("%w: a hold-ack that the end of set %s names", fs.ErrNotExist, set)
		}
		out = append(out, raw)
	}
	return out, cut, nil
}

// whole reads the archive that s is the slip of.
func whole(name string, s Slip) error {
	f, err := os.Open(name)
	if err != nil {
		return fmt.Errorf("its slip is there, and the archive is not: %w. Remove the slip to pack it again", err)
	}
	sum := newSumming()
	_, err = io.Copy(sum, f)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if sum.sum() != (Sum{SHA256: s.SHA256, Length: s.Length}) {
		return fmt.Errorf("%s is not what its slip says. Remove both to pack it again", name)
	}
	return nil
}

// WriteArchive packs dir into the folder to, and its slip behind it. An archive without a slip is of a run that died, and is made again; one with the
// slip of the same entry stays, once it was read and is what the slip says. check is called once the archive is whole and before the slip: whether dir was the held snapshot all the time.
func WriteArchive(ctx context.Context, to, dir string, e snapshot.StorageEntry, set, role string, check func() error, write func(ctx context.Context, name string, raw []byte) error) (Slip, error) {
	entry, err := snapshot.EncodeStorageEntry(e)
	if err != nil {
		return Slip{}, err
	}
	name := filepath.Join(to, ArchiveName(set, e.Node, role))
	part := name + ".part"
	slip := filepath.Join(to, SlipName(set, e.Node, role))
	switch raw, err := os.ReadFile(slip); {
	case err == nil:
		s, _, err := DecodeSlip(raw)
		if err != nil || !bytes.Equal(s.Entry, entry) {
			return Slip{}, errors.Join(fmt.Errorf("%s is there already, and is not of this snapshot", slip), err)
		}
		return s, whole(name, s)
	case !errors.Is(err, fs.ErrNotExist):
		return Slip{}, err
	}
	if err := os.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) { // of a run that died
		return Slip{}, err
	}
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Slip{}, err
	}
	sum, err := PackTree(ctx, dir, f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return Slip{}, err
	}
	if err := check(); err != nil {
		return Slip{}, err
	}
	if err := errors.Join(os.Rename(part, name), syncPath(to)); err != nil {
		return Slip{}, err
	}
	s := Slip{Schema: SlipSchema, Entry: entry, SHA256: sum.SHA256, Length: sum.Length}
	raw, err := s.Encode()
	if err != nil {
		return Slip{}, err
	}
	return s, write(ctx, slip, raw)
}

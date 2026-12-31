package normalnode

// The seal of a node's report, beside the promise in the control directory (step S1, task ad5, T8). It is synced
// before the first frame of the report goes into the journal. So a launch that asks again writes the same bytes, and
// a later one can tell the beginning of a report frame, which a cut left at the end of a journal, from work that is
// lost: the first says nothing of the journal, the second makes all of the disk UNKNOWN.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	sealDirectory = "takeover-report-v1"
	sealSuffix    = ".seal"
	// maxSealed is the most that the seals of one attempt have together: each launch of the node makes one at most. It is
	// also the most that one look keeps in memory of the reports and seals of its attempt.
	maxSealed = record.MaxReportWhole
	// maxReport is the most that one report has: a node keeps its own twice, as the seal and in its journal, and that of
	// the other node.
	maxReport = maxSealed / 3
)

// sealRoot is the control directory.
type sealRoot interface {
	vfs.FS
	vfs.Discovery
}

// ReportSealDirectory is where a node keeps them, in its control directory.
const ReportSealDirectory = sealDirectory

// keptSeal is one seal. That of another attempt has no frames, and one record with what all of it names: a look holds
// every seal at once.
type keptSeal struct {
	attempt, launch record.UUID
	set             survey.Set
}

// sealed are the seals of every attempt against this authority at this node. An earlier attempt ends, and what its seal
// says of the disk stays true. One that is no report of its launch and its attempt is damage, and refused. d counts
// what is kept.
func (r *nodeReport) sealed(ctx context.Context, d *reportDisk) (out []keptSeal, err error) {
	attempts, err := namesIn(ctx, r.seals.root, sealDirectory)
	if err != nil {
		return nil, err
	}
	slices.Sort(attempts)
	for _, name := range attempts {
		attempt, err := fsapi.ParseUUID(name)
		if err != nil {
			return nil, fmt.Errorf("normalnode: %s/%s is no attempt", sealDirectory, name)
		}
		err = reportSeals{r.seals.root, attempt}.each(ctx, func(launch record.UUID, frames [][]byte) error {
			s, ours, err := r.sealOf(attempt, launch, frames)
			if err != nil || !ours {
				return err
			}
			if attempt == r.promise.Transition {
				out = append(out, keptSeal{attempt, launch, s})
				return d.takes(bytesOf(frames))
			}
			s = nameOnly(s)
			out = append(out, keptSeal{attempt, launch, s})
			return d.takesNames(nameRoom * (len(s.Refs) + len(s.Records[0].Frontiers) + len(s.Cuts())))
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func bytesOf(frames [][]byte) (n int) {
	for _, raw := range frames {
		n += len(raw)
	}
	return n
}

// sealOf is one seal, held against its name and the promise. ours is false if it names no journal of this authority.
func (r *nodeReport) sealOf(attempt, launch record.UUID, frames [][]byte) (s survey.Set, ours bool, err error) {
	p, err := checkSeal(attempt, launch, frames)
	if err == nil && p.PredecessorAuthority != r.promise.PredecessorAuthority {
		return s, false, nil
	}
	if err == nil {
		s, err = survey.ReadSet(r.authority, p, frames)
	}
	if err == nil && attempt == r.promise.Transition && !reflect.DeepEqual(p, r.promise) {
		err = errors.New("it is under another promise")
	}
	if err != nil {
		return s, false, sealDamage(attempt, launch, err)
	}
	return s, true, nil
}

// nameOnly is s without its frames, and with the ends that it names in one record, the cut ones too.
func nameOnly(s survey.Set) survey.Set {
	var ends []record.NormalFrontier
	for _, last := range endsOf(s) {
		ends = append(ends, record.NormalFrontier{Stream: last.Stream, Sources: []record.SourceCoverage{{Stream: last.Stream, Through: last.Sequence, Last: last}}})
	}
	s.Frames, s.Records = nil, []record.OriginCloseReport{{Frontiers: ends, State: s.Records[len(s.Records)-1].State, Cuts: s.Cuts()}}
	return s
}

func sealDamage(attempt, launch record.UUID, err error) error {
	return fmt.Errorf("%w: %s/%s/%s%s: put this file back from a copy that has it, and never take it away, as it tells a part of a report from work that is lost: %w",
		errSealDamaged, sealDirectory, attempt, launch, sealSuffix, err)
}

// checkSeal holds the frames of one seal against its name, and gives the promise that the report is under.
func checkSeal(attempt, launch record.UUID, frames [][]byte) (p record.TransitionPromise, err error) {
	for i, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return p, err
		}
		c, ok := r.Payload.(record.OriginCloseReport)
		if !ok || c.Promise.Transition != attempt || r.Creator.Incarnation != launch || i > 0 && !reflect.DeepEqual(c.Promise, p) {
			return p, errors.New("it is of another launch or attempt")
		}
		p = c.Promise
	}
	if len(frames) == 0 {
		return p, errors.New("it is empty")
	}
	return p, nil
}

// IsTakeoverEvidence says that a file beside the seals is what a successor with transactions begins from, whole or not. It is as large as
// the journals of both nodes and says no more of those here than the seals, which name their ends: its other frames are of
// authorities before, whose journals can have been removed.
func IsTakeoverEvidence(file string) bool { return strings.TrimSuffix(file, ".tmp") == evidenceFile }

// ReadReportSeal gives the frames of one file below ReportSealDirectory, for a reader without the authority. ok is false for a temporary
// file: it was never a seal, and nothing was written behind it. It is false too for what this node keeps of the other one's
// checkpoint, which is no frame, and for the evidence of a successor (IsTakeoverEvidence).
func ReadReportSeal(attempt, file string, raw []byte) (frames [][]byte, ok bool, err error) {
	if IsTakeoverEvidence(file) {
		_, err := fsapi.ParseUUID(attempt)
		return nil, false, err
	}
	name, kind := file, ""
	for _, suffix := range []string{sealSuffix, saidSuffix, saidSuffix + ".tmp", ".tmp"} {
		if of, ok := strings.CutSuffix(file, suffix); ok {
			name, kind = of, suffix
			break
		}
	}
	a, err := fsapi.ParseUUID(attempt)
	l, bad := fsapi.ParseUUID(name)
	switch err = errors.Join(err, bad); {
	case err != nil:
		return nil, false, err
	case kind == saidSuffix:
		_, err = checkSaid(a, raw)
		return nil, false, err
	case kind != sealSuffix:
		return nil, false, nil
	}
	if frames, err = splitSeal(raw); err == nil {
		_, err = checkSeal(a, l, frames)
	}
	if err != nil {
		return nil, false, sealDamage(a, l, err)
	}
	return frames, true, nil
}

// reportSeals are the seals of one attempt at this node.
type reportSeals struct {
	root    sealRoot
	attempt record.UUID
}

func (s reportSeals) dir() string { return sealDirectory + "/" + s.attempt.String() }

// keep makes the seal of launch durable.
func (s reportSeals) keep(ctx context.Context, launch record.UUID, set survey.Set) error {
	var raw []byte
	for _, f := range set.Frames {
		raw = append(binary.BigEndian.AppendUint32(raw, uint32(len(f))), f...)
	}
	if len(raw) > maxReport {
		return fmt.Errorf("%w: %d bytes in all", survey.ErrTooLarge, len(raw))
	}
	for _, dir := range []string{sealDirectory, s.dir()} {
		if err := s.root.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	if err := s.durable(ctx); err != nil {
		return err
	}
	name := s.dir() + "/" + launch.String()
	return vfs.PublishFile(ctx, s.root, name+".tmp", name+sealSuffix, raw, nil)
}

// durable syncs the names from the control directory down to the seals of the attempt, before one is written. If the sync of a
// new directory failed, and the next one says yes without having written, the power can still take all of it. Then the cut end
// of a report counts as lost work, and a person has to look.
func (s reportSeals) durable(ctx context.Context) error {
	for _, dir := range []string{".", sealDirectory, s.dir()} {
		if err := s.root.SyncDir(ctx, dir); err != nil {
			return err
		}
	}
	return nil
}

// each visits the frames of each seal of the attempt, with the launch that made it.
func (s reportSeals) each(ctx context.Context, visit func(launch record.UUID, frames [][]byte) error) error {
	names, err := namesIn(ctx, s.root, s.dir())
	if err != nil {
		return err
	}
	left := int64(maxSealed)
	for _, name := range names {
		text, ok := strings.CutSuffix(name, sealSuffix)
		if !ok {
			continue // a temporary name: it was never a seal
		}
		id, err := fsapi.ParseUUID(text)
		if err != nil {
			return fmt.Errorf("normalnode: %s/%s is no seal of a report", s.dir(), name)
		}
		raw, err := s.read(ctx, s.dir()+"/"+name, left)
		if err != nil {
			return err
		}
		left -= int64(len(raw))
		frames, err := splitSeal(raw)
		if err != nil {
			return sealDamage(s.attempt, id, err)
		}
		if err := visit(id, frames); err != nil {
			return err
		}
	}
	return nil
}

// namesIn are the names in dir, none if it is not there.
func namesIn(ctx context.Context, disk evidenceDisk, dir string) (out []string, retErr error) {
	d, err := disk.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			out = append(out, e.Name)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (s reportSeals) read(ctx context.Context, name string, most int64) (_ []byte, retErr error) {
	f, size, err := s.open(ctx, name, most)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	raw := make([]byte, size)
	if n, err := f.ReadAt(ctx, raw, 0); n != len(raw) {
		return nil, errors.Join(err, io.ErrUnexpectedEOF)
	}
	return raw, nil
}

func (s reportSeals) open(ctx context.Context, name string, most int64) (vfs.File, int64, error) {
	info, err := s.root.Stat(ctx, name)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode.IsRegular() || info.Size > most {
		return nil, 0, fmt.Errorf("normalnode: %s is no seal of a report, or there are too many: %w", name, survey.ErrTooLarge)
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	return f, info.Size, err
}

var errSealDamaged = errors.New("normalnode: the seal of a report is damaged")

func splitSeal(raw []byte) (frames [][]byte, err error) {
	for r := bytes.NewBuffer(raw); r.Len() > 0; {
		head := r.Next(4)
		if len(head) < 4 {
			return nil, errSealDamaged
		}
		n := int(binary.BigEndian.Uint32(head))
		if n == 0 || n > r.Len() {
			return nil, errSealDamaged
		}
		frames = append(frames, r.Next(n))
	}
	return frames, nil
}

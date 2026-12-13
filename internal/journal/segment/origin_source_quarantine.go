package segment

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrSuffixRefused reports a divergent-suffix quarantine that was not
// admitted: no explicit authorization, refs or torn evidence that differ from
// the files, a range that is not the stream's exact verified suffix, or a
// frame inside a sealed instance. Nothing was moved.
var ErrSuffixRefused = errors.New("origin divergent suffix quarantine refused")

// OriginLocal is the read-only view of one old local stream a returning
// former member classifies (Takeover.md "Returning former A or B"): every
// complete frame First..First+len(Frames)-1 in order, the torn final frame if
// any, and Sealed, the last sequence covered by an instance seal (0: none).
type OriginLocal struct {
	First  uint64
	Frames [][]byte
	Torn   *record.TornTail
	Sealed uint64
}

// ReadOriginLocal verifies a stream read-only, like InspectOriginSource, and
// returns its retained frames. It never syncs, renames or deletes.
func ReadOriginLocal(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits) (OriginLocal, error) {
	insp, err := InspectOriginSource(ctx, backend, stream, limit)
	if err != nil {
		return OriginLocal{}, err
	}
	s, p, err := planReadOnly(ctx, backend, stream, limit)
	if err != nil {
		return OriginLocal{}, err
	}
	out := OriginLocal{First: p.first, Torn: insp.Torn}
	if len(p.top) > 0 {
		out.Sealed = p.top[len(p.top)-1].last
	}
	for n := p.first; n <= insp.VerifiedThrough; n++ {
		data, err := s.readFrame(ctx, n)
		if err != nil {
			return OriginLocal{}, err
		}
		out.Frames = append(out.Frames, data)
	}
	return out, nil
}

// planReadOnly discovers and plans a stream's layout without syncing.
func planReadOnly(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits) (*OriginSource, originPlan, error) {
	s, err := newOriginSource(backend, stream, limit)
	if err != nil {
		return nil, originPlan{}, err
	}
	layout, err := s.discover(ctx)
	if err != nil {
		return nil, originPlan{}, err
	}
	p, err := s.plan(ctx, layout, false)
	return s, p, err
}

// SuffixQuarantine authorizes one divergent-suffix preservation, the RC15
// generalization of TornRelease: Frames are the exact refs of the complete
// frames From..From+len(Frames)-1 and Torn, when set, the partial frame right
// after them; together they must be the stream's whole verified suffix.
// Authorize is consulted after the files match and before any change; nil,
// or an error, refuses.
type SuffixQuarantine struct {
	Limits    OriginLimits
	From      uint64
	Frames    []record.NormalRef
	Torn      *record.TornTail
	Authorize func(context.Context, []record.NormalRef, *record.TornTail) error
}

// end is the last sequence the quarantine covers.
func (q SuffixQuarantine) end() uint64 {
	n := q.From + uint64(len(q.Frames)) - 1
	if q.Torn != nil {
		n++
	}
	return n
}

// QuarantineOriginSuffix renames a divergent suffix unchanged into the
// divergent-evidence tree, highest sequence first with both directories
// synced after each rename, so a crash at any point leaves the stream a
// contiguous verified prefix. A retry completes from whichever copies exist.
// It then reopens the stream, which continues at From. Bytes are never
// modified, truncated or deleted.
func QuarantineOriginSuffix(ctx context.Context, backend Backend, stream record.OriginStream, q SuffixQuarantine) (*OriginSource, error) {
	if err := q.check(stream); err != nil {
		return nil, err
	}
	present, tornPresent, err := locateSuffix(ctx, backend, stream, q)
	if err != nil {
		return nil, err
	}
	if err := q.Authorize(ctx, q.Frames, q.Torn); err != nil {
		return nil, fmt.Errorf("%w: authority/evidence: %w", ErrSuffixRefused, err)
	}
	if err := mkdirPrivate(ctx, backend, SuffixEvidenceDirectory(stream), ErrSuffixRefused); err != nil {
		return nil, err
	}
	if tornPresent {
		if err := moveEvidence(ctx, backend, stream, q.Torn.Sequence, SuffixTornEvidencePath(*q.Torn)); err != nil {
			return nil, err
		}
	}
	for i := present; i > 0; i-- {
		ref := q.Frames[i-1]
		if err := moveEvidence(ctx, backend, stream, ref.Sequence, SuffixEvidencePath(ref)); err != nil {
			return nil, err
		}
	}
	s, err := OpenRollingOriginSource(ctx, backend, stream, q.Limits)
	if err != nil {
		return nil, err
	}
	if s.next != q.From {
		return nil, fmt.Errorf("origin source continues at %d, not quarantined %d: %w", s.next, q.From, ErrCorrupt)
	}
	return s, nil
}

// check validates the request shape before any read.
func (q SuffixQuarantine) check(stream record.OriginStream) error {
	switch {
	case q.Authorize == nil:
		return fmt.Errorf("%w: no explicit authorization callback", ErrSuffixRefused)
	case q.From == 0 || len(q.Frames) == 0 && q.Torn == nil:
		return fmt.Errorf("%w: empty suffix", ErrSuffixRefused)
	}
	for i, ref := range q.Frames {
		if ref.Stream != stream || ref.Sequence != q.From+uint64(i) {
			return fmt.Errorf("%w: ref %d is not sequence %d of the stream", ErrSuffixRefused, i, q.From+uint64(i))
		}
	}
	if t := q.Torn; t != nil && (t.Stream != stream || t.Sequence != q.end()) {
		return fmt.Errorf("%w: torn evidence is not the frame after the suffix", ErrSuffixRefused)
	}
	return nil
}

// locateSuffix verifies the request against the files: present is how many
// of Frames are still in the stream directory (the rest must already be
// matching evidence), tornPresent whether the torn file still is.
func locateSuffix(ctx context.Context, backend Backend, stream record.OriginStream, q SuffixQuarantine) (present uint64, tornPresent bool, err error) {
	insp, err := InspectOriginSource(ctx, backend, stream, q.Limits)
	if err != nil {
		return 0, false, err
	}
	s, p, err := planReadOnly(ctx, backend, stream, q.Limits)
	if err != nil {
		return 0, false, err
	}
	last := q.From + uint64(len(q.Frames)) - 1
	switch {
	case q.From < p.first:
		return 0, false, fmt.Errorf("%w: suffix starts below the retained first frame %d", ErrSuffixRefused, p.first)
	case len(p.top) > 0 && p.top[len(p.top)-1].last >= q.From:
		return 0, false, fmt.Errorf("%w: suffix reaches into a sealed instance", ErrSuffixRefused)
	case insp.VerifiedThrough+1 < q.From || insp.VerifiedThrough > last:
		return 0, false, fmt.Errorf("%w: frames %d..%d are not the verified suffix through %d", ErrSuffixRefused, q.From, last, insp.VerifiedThrough)
	}
	if tornPresent, err = matchTorn(ctx, backend, q, insp); err != nil {
		return 0, false, err
	}
	present = insp.VerifiedThrough + 1 - q.From
	for i, ref := range q.Frames {
		if err := matchFrame(ctx, s, backend, ref, uint64(i) < present); err != nil {
			return 0, false, err
		}
	}
	return present, tornPresent, nil
}

// matchTorn checks the torn file, in the stream or already released.
func matchTorn(ctx context.Context, backend Backend, q SuffixQuarantine, insp OriginInspection) (bool, error) {
	switch {
	case insp.Torn != nil && (q.Torn == nil || *insp.Torn != *q.Torn):
		return false, fmt.Errorf("%w: partial frame differs from the torn evidence", ErrSuffixRefused)
	case insp.Torn != nil:
		if insp.VerifiedThrough != q.end()-1 {
			return false, fmt.Errorf("%w: torn frame present while frames moved", ErrSuffixRefused)
		}
		return true, nil
	case q.Torn != nil:
		if err := verifyEvidenceAt(ctx, backend, SuffixTornEvidencePath(*q.Torn), *q.Torn); err != nil {
			return false, errors.Join(fmt.Errorf("%w: no matching torn evidence", ErrSuffixRefused), err)
		}
	}
	return false, nil
}

// matchFrame checks one complete frame's exact ref in the stream (inStream)
// or as released evidence.
func matchFrame(ctx context.Context, s *OriginSource, backend Backend, ref record.NormalRef, inStream bool) error {
	var data []byte
	var err error
	if inStream {
		data, err = s.readFrame(ctx, ref.Sequence)
	} else {
		data, err = readEvidence(ctx, backend, SuffixEvidencePath(ref))
	}
	if err != nil {
		return errors.Join(fmt.Errorf("%w: frame %d unreadable", ErrSuffixRefused, ref.Sequence), err)
	}
	got, err := record.NormalReference(data)
	if err != nil || got != ref {
		return fmt.Errorf("%w: frame %d differs from its ref", ErrSuffixRefused, ref.Sequence)
	}
	return nil
}

// moveEvidence syncs one stream file, renames it to an absent target and
// syncs the evidence directory, then the stream directory.
func moveEvidence(ctx context.Context, backend Backend, stream record.OriginStream, n uint64, target string) error {
	source := OriginDirectory(stream) + "/" + originName(n)
	if err := syncExisting(ctx, backend, source, nil); err != nil {
		return err
	}
	if _, err := backend.Stat(ctx, target); err == nil {
		return fmt.Errorf("%w: evidence target exists while the stream file remains", ErrSuffixRefused)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := backend.Rename(ctx, source, target); err != nil {
		return err
	}
	if err := backend.SyncDir(ctx, SuffixEvidenceDirectory(stream)); err != nil {
		return err
	}
	return backend.SyncDir(ctx, OriginDirectory(stream))
}

// SuffixEvidenceDirectory mirrors OriginDirectory below
// origin-v3/divergent-evidence, a sibling of torn-evidence outside every
// stream directory on the same filesystem.
func SuffixEvidenceDirectory(s record.OriginStream) string {
	return "origin-v3/divergent-evidence/" + strings.TrimPrefix(OriginDirectory(s), "origin-v3/")
}

// SuffixEvidencePath names a preserved complete frame by sequence and exact
// SHA-256, so a later frame at the same sequence never collides.
func SuffixEvidencePath(ref record.NormalRef) string {
	return fmt.Sprintf("%s/s%020d.%x.frame", SuffixEvidenceDirectory(ref.Stream), ref.Sequence, ref.SHA256[:])
}

// SuffixTornEvidencePath names a preserved partial final frame.
func SuffixTornEvidencePath(t record.TornTail) string {
	return fmt.Sprintf("%s/s%020d.%x.partial", SuffixEvidenceDirectory(t.Stream), t.Sequence, t.SHA256[:])
}

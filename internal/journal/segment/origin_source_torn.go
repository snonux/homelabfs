package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrTornRefused reports a torn-tail release that was not admitted: no
// explicit authorization callback, evidence that differs from the sealed
// TornTail, or a final frame that is complete. Nothing was moved or changed;
// the closure belongs in QUARANTINED unless the caller retries with matching
// sealed evidence.
var ErrTornRefused = errors.New("origin torn tail release refused")

// ErrAnchoredInspection reports an anchored stream whose verified suffix is
// empty: its last verified ref (at the anchor's first-1) was released, so
// LOCAL_VERIFY cannot describe it. Nothing was changed.
var ErrAnchoredInspection = errors.New("origin inspection of an anchored stream with an empty verified suffix")

// OriginChoice values (record.OriginChoice.Choice).
const (
	originChoiceCommit  uint8 = 1
	originChoiceDecline uint8 = 2
)

// OriginInspection is the read-only LOCAL_VERIFY view of one origin stream
// (docs/spec/Takeover.md, R17 addendum): the verified prefix 1..VerifiedThrough
// and, when the final file is a provably partial frame, its torn evidence.
type OriginInspection struct {
	VerifiedThrough uint64
	// Last is the exact ref at VerifiedThrough; nil when it is 0.
	Last *record.NormalRef
	// Torn is the partial final frame at VerifiedThrough+1, left in place. It is
	// never a durable choice and never an absence proof.
	Torn *record.TornTail
	// FinalCommit is Last when that frame is an OriginChoice COMMIT. A complete
	// final frame counts as present even when its append reported an uncertain
	// sync (Replication-protocol.md:178): the COMMIT is adopted (boundary class
	// pending) and excludes any DECLINE of its grant.
	FinalCommit *record.NormalRef
}

// InspectOriginSource verifies an origin stream read-only and classifies its
// final file. It never syncs, renames, truncates or deletes. A partial frame
// is torn only as the last file beyond every instance seal; a partial interior
// or sealed frame, or a complete final frame that fails to decode, is
// ErrCorrupt.
func InspectOriginSource(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits) (OriginInspection, error) {
	limit, err := limit.normalize()
	if err != nil {
		return OriginInspection{}, err
	}
	return inspectFrom(ctx, backend, stream, limit, nil)
}

// inspectFrom goes on behind the frames of progress, and notes there how far it came.
func inspectFrom(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits, progress *originProgress) (OriginInspection, error) {
	s := &OriginSource{backend: backend, stream: stream, next: 1, first: 1, limit: limit.Instance, instances: limit.Instances, maxAnchors: limit.Anchors, progress: progress}
	return s.inspect(ctx, 0)
}

// InspectOriginAgain is InspectOriginSource for a caller that has verified the whole stream
// before, still knows the digest of each frame up to from, and compares the metadata of their
// files itself. It reads only the frames behind from, and holds no seal to its frames.
func InspectOriginAgain(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits, from uint64) (OriginInspection, error) {
	limit, err := limit.normalize()
	if err != nil {
		return OriginInspection{}, err
	}
	s := &OriginSource{backend: backend, stream: stream, next: 1, first: 1, limit: limit.Instance, instances: limit.Instances, maxAnchors: limit.Anchors}
	return s.inspect(ctx, from)
}

// inspect reads the frames behind from, or the whole stream if that is 0.
func (s *OriginSource) inspect(ctx context.Context, from uint64) (OriginInspection, error) {
	var out OriginInspection
	layout, err := s.discover(ctx)
	if err != nil {
		return out, err
	}
	p, err := s.plan(ctx, layout, false)
	if err != nil {
		return out, err
	}
	frames, verified := layout.highFrame, layout.highFrame
	if frames >= p.first {
		torn, err := s.classifyFinal(ctx, frames)
		if err != nil {
			return out, err
		}
		// A seal is written only after its frames are durable, so a partial
		// frame it covers is corruption, never a torn write.
		if torn != nil && len(p.top) > 0 && p.top[len(p.top)-1].last >= frames {
			return out, fmt.Errorf("origin source partial frame %d inside a sealed instance: %w", frames, ErrCorrupt)
		}
		if torn != nil {
			out.Torn, verified = torn, frames-1
		}
	}
	// The exact ref at first-1 of an anchored stream is gone, so an empty
	// verified suffix has no Last to report: fail closed rather than report a
	// prefix without its ref.
	if len(p.anchors) > 0 && verified < p.first {
		return OriginInspection{}, ErrAnchoredInspection
	}
	if from != 0 {
		if len(p.anchors) != 0 || verified <= from {
			return OriginInspection{}, fmt.Errorf("origin source has nothing behind frame %d: %w", from, ErrCorrupt)
		}
		for n := from + 1; n <= verified; n++ {
			if _, err := s.readFrame(ctx, n); err != nil {
				return out, err
			}
		}
	} else if err := s.adopt(ctx, p, verified, false); err != nil {
		return out, err
	}
	out.VerifiedThrough = verified
	if verified > 0 {
		return out, s.describeLast(ctx, verified, &out)
	}
	return out, nil
}

// classifyFinal returns torn evidence for a partial final frame n, nil for a
// complete decodable one, and ErrCorrupt for complete invalid bytes.
func (s *OriginSource) classifyFinal(ctx context.Context, n uint64) (*record.TornTail, error) {
	data, err := s.readFile(ctx, originName(n), 0, record.MaxFrame)
	if err != nil {
		return nil, err
	}
	if partialNormalFrame(data) {
		return &record.TornTail{Stream: s.stream, Sequence: n, Length: uint64(len(data)), SHA256: sha256.Sum256(data)}, nil
	}
	if _, err := record.DecodeNormal(data); err != nil {
		return nil, fmt.Errorf("origin source final frame %d: %v: %w", n, err, ErrCorrupt)
	}
	return nil, nil
}

// partialNormalFrame reports whether data is a provable strict prefix of a
// normal record frame: a prefix of the magic, or an envelope whose verified
// header declares more bytes than exist. Any other defect is corruption.
func partialNormalFrame(data []byte) bool {
	const magic = "HFSNREC\x00"
	if len(data) < 24 {
		k := min(len(data), len(magic))
		return string(data[:k]) == magic[:k]
	}
	_, err := record.DecodeNormal(data)
	var e *record.Error
	return errors.As(err, &e) && e.Kind == record.Torn
}

func (s *OriginSource) describeLast(ctx context.Context, n uint64, out *OriginInspection) error {
	data, err := s.readFile(ctx, originName(n), 200, record.MaxFrame)
	if err != nil {
		return err
	}
	r, err := record.DecodeNormal(data)
	if err != nil {
		return err
	}
	ref, err := record.NormalReference(data)
	if err != nil {
		return err
	}
	out.Last = &ref
	if c, ok := r.Payload.(record.OriginChoice); ok && c.Choice == originChoiceCommit {
		out.FinalCommit = &ref
	}
	return nil
}

// DurableAssertion is any durable-prefix assertion A holds from O for one
// stream: a retained acceptance's DurableThrough, a Durable.Through control
// body, NormalFrontier.Durable, NormalRecovery sources or SourceCoverage.
type DurableAssertion struct {
	Stream  record.OriginStream
	Through uint64
}

// AcceptanceAssertion is the durable prefix a retained acceptance carries. Its
// target sequence does not matter; PREPARED carries DurableThrough 0.
func AcceptanceAssertion(m record.MemoryAcceptance) DurableAssertion {
	return DurableAssertion{Stream: m.Origin, Through: m.DurableThrough}
}

// TornClass is the R17 classification of torn evidence against A's ledger.
type TornClass uint8

const (
	// TornReleasable: nothing at or past n was asserted durable; A may seal it.
	TornReleasable TornClass = iota + 1
	// TornQuarantine: asserted durable bytes are missing; this is corruption.
	TornQuarantine
)

// ClassifyTornTail quarantines when any assertion for the torn stream has
// Through >= n, and is releasable otherwise. Other streams are ignored.
func ClassifyTornTail(torn record.TornTail, asserted []DurableAssertion) TornClass {
	for _, a := range asserted {
		if a.Stream == torn.Stream && a.Through >= torn.Sequence {
			return TornQuarantine
		}
	}
	return TornReleasable
}

// TornRelease authorizes one sealed torn-tail release, mirroring the v1
// RecoveryOptions.Repair callback. Sealed is the exact Torn entry of a durable
// LifetimeSeal. Authorize is consulted only after the on-disk evidence matches
// Sealed and before any change; nil, or an error, refuses the release.
//
// Repeated allows the same bytes to be moved again: the copy of a stream can be cut at
// the same byte of the same frame twice. The file replaces its equal.
type TornRelease struct {
	Limits    OriginLimits
	Sealed    record.TornTail
	Authorize func(context.Context, record.TornTail) error
	Repeated  bool
}

// ReleaseOriginTornTail renames a sealed partial final frame unchanged into
// the torn-evidence tree, in the R17 order, and reopens the stream so it
// continues at the released sequence. A retry after a crash completes from
// whichever copy exists. Bytes are never modified, truncated or deleted, and a
// complete frame is never released.
func ReleaseOriginTornTail(ctx context.Context, backend Backend, stream record.OriginStream, release TornRelease) (*OriginSource, error) {
	if release.Authorize == nil {
		return nil, fmt.Errorf("%w: no explicit authorization callback", ErrTornRefused)
	}
	if release.Sealed.Stream != stream {
		return nil, fmt.Errorf("%w: sealed evidence names another stream", ErrTornRefused)
	}
	done, err := locateTorn(ctx, backend, stream, release)
	if err != nil {
		return nil, err
	}
	if err := release.Authorize(ctx, release.Sealed); err != nil {
		return nil, fmt.Errorf("torn tail authority/evidence: %w", err)
	}
	if !done {
		if err := moveAside(ctx, backend, stream, originName(release.Sealed.Sequence), TornEvidencePath(release.Sealed), release.Sealed, release.Repeated); err != nil {
			return nil, err
		}
	}
	return goOnAt(ctx, backend, stream, release.Limits, release.Sealed.Sequence)
}

// goOnAt makes a move into the evidence tree durable and opens the stream, which must
// continue at the frame next.
func goOnAt(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits, next uint64) (*OriginSource, error) {
	if err := backend.SyncDir(ctx, TornEvidenceDirectory(stream)); err != nil {
		return nil, err
	}
	if err := backend.SyncDir(ctx, OriginDirectory(stream)); err != nil {
		return nil, err
	}
	s, err := OpenRollingOriginSource(ctx, backend, stream, limits)
	if err != nil {
		return nil, err
	}
	if s.next != next {
		return nil, fmt.Errorf("origin source continues at %d, not released %d: %w", s.next, next, ErrCorrupt)
	}
	return s, nil
}

// locateTorn verifies the sealed evidence against whichever copy exists. done
// means a previous attempt already renamed it into the evidence tree.
func locateTorn(ctx context.Context, backend Backend, stream record.OriginStream, release TornRelease) (done bool, err error) {
	insp, err := InspectOriginSource(ctx, backend, stream, release.Limits)
	if err != nil {
		return false, err
	}
	if insp.Torn != nil {
		if *insp.Torn != release.Sealed {
			return false, fmt.Errorf("%w: partial frame differs from sealed evidence", ErrTornRefused)
		}
		return false, nil
	}
	if insp.VerifiedThrough+1 != release.Sealed.Sequence {
		return false, fmt.Errorf("%w: no partial frame at sealed sequence %d", ErrTornRefused, release.Sealed.Sequence)
	}
	if err := verifyEvidenceAt(ctx, backend, TornEvidencePath(release.Sealed), release.Sealed); err != nil {
		return false, errors.Join(fmt.Errorf("%w: no matching released evidence", ErrTornRefused), err)
	}
	return true, nil
}

// moveAside performs steps 2-5 for the partial file name of the stream: private evidence
// parents, fsync of the file, an absent target (or, with repeated, an equal one), and the
// atomic rename. torn has the length and the hash of its bytes.
func moveAside(ctx context.Context, backend Backend, stream record.OriginStream, name, target string, torn record.TornTail, repeated bool) error {
	if err := mkdirPrivate(ctx, backend, TornEvidenceDirectory(stream), ErrTornRefused); err != nil {
		return err
	}
	source := OriginDirectory(stream) + "/" + name
	if err := syncExisting(ctx, backend, source, nil); err != nil {
		return err
	}
	if _, err := backend.Stat(ctx, target); err == nil {
		if !repeated || verifyEvidenceAt(ctx, backend, target, torn) != nil {
			return fmt.Errorf("%w: evidence target exists while the stream file remains", ErrTornRefused)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return backend.Rename(ctx, source, target)
}

// mkdirPrivate requires private directories below origin-v3, creating missing
// ones with mode 0700. Stat does not follow symlinks. Sync every parent even
// on reuse, as an earlier mkdir may have succeeded without a durable name.
func mkdirPrivate(ctx context.Context, backend Backend, dir string, refusal error) error {
	parts := strings.Split(dir, "/")
	parent := parts[0]
	for _, part := range parts[1:] {
		next := parent + "/" + part
		st, err := backend.Stat(ctx, next)
		switch {
		case err == nil:
			if st.Mode.Type() != fs.ModeDir || st.Mode.Perm() != 0o700 {
				return fmt.Errorf("%w: evidence directory %s is not private", refusal, next)
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := backend.Mkdir(ctx, next, 0o700); err != nil {
				return err
			}
		default:
			return err
		}
		if err := backend.SyncDir(ctx, parent); err != nil {
			return err
		}
		parent = next
	}
	return nil
}

// verifyEvidenceAt checks that the released file at name is private and
// holds exactly the sealed length and SHA-256.
func verifyEvidenceAt(ctx context.Context, backend Backend, name string, torn record.TornTail) error {
	b, err := readEvidence(ctx, backend, name)
	if err != nil {
		return err
	}
	if uint64(len(b)) != torn.Length {
		return ErrCorrupt
	}
	if sum := sha256.Sum256(b); !bytes.Equal(sum[:], torn.SHA256[:]) {
		return ErrCorrupt
	}
	return nil
}

// readEvidence reads a released evidence file, which must be a private
// (mode 0600), single-link file of at most one frame.
func readEvidence(ctx context.Context, backend Backend, name string) (_ []byte, retErr error) {
	f, err := backend.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	statter, ok := f.(vfs.Statter)
	if !ok {
		return nil, fmt.Errorf("evidence requires descriptor metadata")
	}
	st, err := statter.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if st.Mode.Perm() != 0o600 || st.Links != 1 || st.Size < 0 || st.Size > record.MaxFrame {
		return nil, ErrCorrupt
	}
	b := make([]byte, int(st.Size))
	if n, err := f.ReadAt(ctx, b, 0); n != len(b) || (err != nil && !errors.Is(err, io.EOF)) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return b, nil
}

// TornEvidenceDirectory mirrors OriginDirectory below origin-v3/torn-evidence,
// a sibling tree outside every stream directory on the same filesystem.
func TornEvidenceDirectory(s record.OriginStream) string {
	return "origin-v3/torn-evidence/" + strings.TrimPrefix(OriginDirectory(s), "origin-v3/")
}

// AsidePlace is the sequence in the name of a cut frame that was set aside, or of the note beside it. A cut seal has the
// number of its instance there and no place among the frames: then it is behind all of them. ok is false for another name.
func AsidePlace(name string) (place uint64, ok bool) {
	number, _, _ := strings.Cut(name, ".")
	if _, seal := SealNumber(number + ".seal"); seal {
		return math.MaxUint64, true
	}
	return FrameNumber(number + ".hfsn")
}

// TornEvidencePath names released evidence by sequence and exact SHA-256, so a
// matching name and hash prove identity.
func TornEvidencePath(t record.TornTail) string {
	return fmt.Sprintf("%s/s%020d.%x.partial", TornEvidenceDirectory(t.Stream), t.Sequence, t.SHA256[:])
}

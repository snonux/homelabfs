package retention

// File-level helpers of the trim executor: the directory survey that finds a
// crashed trim's remnant, the release frame (reuse or append), and the
// reclaim intent. The frame, seal and anchor names and the seal's index,
// first and last offsets follow docs/spec/Normal-format.md (origin source
// files) and internal/journal/segment exactly.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

func segmentFrameName(seq uint64) string  { return fmt.Sprintf("s%020d.hfsn", seq) }
func segmentSealName(index uint64) string { return fmt.Sprintf("x%020d.seal", index) }

const sealSize = 80

var sealMagic = []byte("HFSNSEAL")

// listing is the present frame, seal and anchor files of one directory.
type listing struct {
	frames, seals, anchors map[uint64]bool
}

func listStream(ctx context.Context, b segment.Backend, dir string) (l listing, retErr error) {
	l = listing{frames: map[uint64]bool{}, seals: map[uint64]bool{}, anchors: map[uint64]bool{}}
	d, err := b.OpenDir(ctx, dir)
	if err != nil {
		return l, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if err := l.add(e.Name); err != nil {
				return l, err
			}
		}
		if errors.Is(err, io.EOF) {
			return l, nil
		}
		if err != nil {
			return l, err
		}
	}
}

func (l listing) add(name string) error {
	var set map[uint64]bool
	switch {
	case len(name) == 26 && name[0] == 's' && name[21:] == ".hfsn":
		set = l.frames
	case len(name) == 26 && name[0] == 'x' && name[21:] == ".seal":
		set = l.seals
	case len(name) == 28 && name[0] == 'a' && name[21:] == ".anchor":
		set = l.anchors
	default:
		return fmt.Errorf("%w: unknown file %q", ErrStale, name)
	}
	n, err := strconv.ParseUint(name[1:21], 10, 64)
	if err != nil {
		return fmt.Errorf("%w: file %q", ErrStale, name)
	}
	set[n] = true
	return nil
}

// survey reads Target's verified view and checks it against the directory:
// every reported instance must be wholly present and the anchors must match,
// else the view is stale. A present seal below the lowest reported instance
// is the one remnant the decided order allows.
func (t *trim) survey(ctx context.Context) error {
	t.dir = segment.OriginDirectory(t.cfg.TargetStream)
	t.anchors = t.cfg.Target.Anchors()
	reported := append(t.cfg.Target.LowerInstances(), t.cfg.Target.Instances()...)
	l, err := listStream(ctx, t.cfg.Backend, t.dir)
	if err != nil {
		return err
	}
	if len(l.anchors) != len(t.anchors) {
		return fmt.Errorf("%w: %d anchor files, %d verified", ErrStale, len(l.anchors), len(t.anchors))
	}
	for _, in := range reported {
		if err := l.present(in); err != nil {
			return err
		}
		if in.Sealed {
			t.sealed = append(t.sealed, in)
		}
	}
	slices.SortFunc(t.sealed, func(a, b segment.OriginInstance) int { return a.Index - b.Index })
	lowIndex, lowFirst := t.lowest(reported)
	return t.findRemnant(ctx, l, reported, lowIndex, lowFirst)
}

func (l listing) present(in segment.OriginInstance) error {
	ok := !in.Sealed || l.seals[uint64(in.Index)]
	for seq := in.First; ok && seq <= in.Last; seq++ {
		ok = l.frames[seq]
	}
	if !ok {
		return fmt.Errorf("%w: instance %d is no longer whole", ErrStale, in.Index)
	}
	return nil
}

// lowest returns the index and first sequence of the lowest retained
// instance, else the authoritative anchor's, else (0, 1).
func (t *trim) lowest(reported []segment.OriginInstance) (uint64, uint64) {
	if len(reported) > 0 {
		low := slices.MinFunc(reported, func(a, b segment.OriginInstance) int { return a.Index - b.Index })
		return uint64(low.Index), low.First
	}
	if a := t.authoritative(); a != nil {
		return a.Index, a.First
	}
	return 0, 1
}

// findRemnant accepts at most one unreported seal, below lowIndex, whose
// present frames all lie in its range; every other unreported file is stale.
func (t *trim) findRemnant(ctx context.Context, l listing, reported []segment.OriginInstance, lowIndex, lowFirst uint64) error {
	known := map[uint64]bool{}
	for _, in := range reported {
		known[uint64(in.Index)] = true
	}
	for index := range l.seals {
		switch {
		case known[index]:
		case index >= lowIndex || t.remnant != nil:
			return fmt.Errorf("%w: unexpected seal %d", ErrStale, index)
		default:
			r, err := t.readRemnant(ctx, index)
			if err != nil {
				return err
			}
			t.remnant = &r
		}
	}
	for seq := range l.frames {
		if seq >= lowFirst && len(reported) == 0 {
			return fmt.Errorf("%w: frame %d above an anchor with no retained instance", ErrStale, seq)
		}
		if seq >= lowFirst {
			continue
		}
		if t.remnant == nil || seq < t.remnant.first || seq > t.remnant.last {
			return fmt.Errorf("%w: unexpected frame %d", ErrStale, seq)
		}
		t.remnant.frames = append(t.remnant.frames, seq)
	}
	if t.remnant != nil {
		slices.Sort(t.remnant.frames)
	}
	return nil
}

func (t *trim) readRemnant(ctx context.Context, index uint64) (remnant, error) {
	b, err := readFile(ctx, t.cfg.Backend, t.dir+"/"+segmentSealName(index))
	if err != nil {
		return remnant{}, err
	}
	if len(b) != sealSize || !bytes.Equal(b[:8], sealMagic) || binary.BigEndian.Uint64(b[16:]) != index {
		return remnant{}, fmt.Errorf("%w: remnant seal %d", ErrStale, index)
	}
	r := remnant{index: index, first: binary.BigEndian.Uint64(b[24:]), last: binary.BigEndian.Uint64(b[32:])}
	if r.first == 0 || r.last < r.first {
		return remnant{}, fmt.Errorf("%w: remnant seal %d bounds", ErrStale, index)
	}
	return r, nil
}

// releaseFrame is the SourceRelease a trim acts on and the fields it binds.
type releaseFrame struct {
	ref, last record.NormalRef
	through   uint64
	index     uint64
	seal      [sha256.Size]byte
	reused    bool
}

// release reuses the newest durable SourceRelease for (stream, n,
// checkpoint) whose instance fields match, or appends a new one to Own. It
// appends none while the newest release of the stream is undischarged: a
// replica that misses that frame would miss a later one too, and a stream
// near its bound has room for few (segment.ReserveRelease). Nor does it while
// that release is discharged and still of use for a shorter prefix, which it
// then returns: where n moves on in every pass, a new release each time would
// never free anything, and each costs every replica a checkpoint.
func (t *trim) release(ctx context.Context, n uint64, sg StreamGrant, res *TrimResult) (releaseFrame, error) {
	want, haveLast, err := t.expected(ctx, n)
	if err != nil {
		return releaseFrame{}, err
	}
	found, newest, ok, err := t.findRelease(ctx, want)
	if err != nil || ok {
		return found, err
	}
	if !haveLast {
		return releaseFrame{}, fmt.Errorf("%w: frame %d is gone and no release under this checkpoint names it", ErrGrant, n)
	}
	if newest.ref != (record.NormalRef{}) {
		res.Undischarged, err = t.cfg.Discharge.Undischarged(ctx, newest.ref)
		if err != nil {
			return releaseFrame{}, err
		}
		if len(res.Undischarged) > 0 {
			res.Release, res.Reused = newest.ref, true
			return releaseFrame{}, ErrNotDischarged
		}
		if ok, err := t.usable(ctx, newest, n); err != nil || ok {
			return newest.releaseFrame, err
		}
	}
	return t.appendRelease(ctx, n, sg, want, res)
}

// foundRelease is a release frame in Own and the checkpoint it names.
type foundRelease struct {
	releaseFrame
	checkpoint record.Hash
}

// matches reports whether r releases exactly want's instance end.
func (r foundRelease) matches(want releaseFrame) bool {
	return r.through == want.through && r.index == want.index && r.seal == want.seal && r.last.SHA256 == want.last.SHA256
}

// usable reports whether r, of this grant's checkpoint, ends at a whole
// retained instance below n and above every anchor. The grant allows all
// through n, so it allows that too.
func (t *trim) usable(ctx context.Context, r foundRelease, n uint64) (bool, error) {
	if _, whole := t.instanceEnding(r.through); !whole || r.through >= n || r.checkpoint != t.grant.Checkpoint || !t.needsAnchor(r.through) {
		return false, nil
	}
	want, _, err := t.expected(ctx, r.through)
	return err == nil && r.matches(want), err
}

// expected derives the instance index, seal hash and ref at n: from a
// retained instance ending at n, or from the anchor that starts at n+1 (a
// retry after its run was partly unlinked).
func (t *trim) expected(ctx context.Context, n uint64) (releaseFrame, bool, error) {
	if in, ok := t.instanceEnding(n); ok {
		seal, err := readFile(ctx, t.cfg.Backend, t.dir+"/"+segmentSealName(uint64(in.Index)))
		if err != nil {
			return releaseFrame{}, false, err
		}
		frame, err := readFile(ctx, t.cfg.Backend, t.dir+"/"+segmentFrameName(n))
		if err != nil {
			return releaseFrame{}, false, err
		}
		last, err := record.NormalReference(frame)
		if err != nil {
			return releaseFrame{}, false, err
		}
		return releaseFrame{last: last, through: n, index: uint64(in.Index), seal: sha256.Sum256(seal)}, true, nil
	}
	a := t.authoritative()
	if a == nil || a.First != n+1 {
		return releaseFrame{}, false, fmt.Errorf("%w: nothing ends at %d", ErrStale, n)
	}
	want := releaseFrame{through: n, index: a.Index - 1, seal: a.PreviousSeal}
	want.last.SHA256 = a.LastHash
	read := t.cfg.Own.Read
	if a.Ref.Stream != t.cfg.OwnStream {
		if read = t.cfg.OtherRelease; read == nil {
			return want, false, nil
		}
	}
	b, err := read(ctx, a.Ref)
	if err != nil {
		return want, false, nil
	}
	if r, err := record.DecodeNormal(b); err == nil {
		p, ok := r.Payload.(record.SourceRelease)
		if ok && p.Stream == t.cfg.TargetStream && p.Through == n && p.Last.SHA256 == a.LastHash {
			want.last = p.Last
			return want, true, nil
		}
	}
	return want, false, nil
}

// findRelease scans Own's retained suffix for the newest matching release and
// the newest release of the target stream whatever it names.
func (t *trim) findRelease(ctx context.Context, want releaseFrame) (found releaseFrame, newest foundRelease, ok bool, err error) {
	cur, err := t.cfg.Own.Cursor(ctx, nil)
	if err != nil {
		return releaseFrame{}, newest, false, err
	}
	for {
		b, ref, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return found, newest, ok, nil
		}
		if err != nil {
			return releaseFrame{}, newest, false, err
		}
		if ref.Kind != record.NormalSourceReleaseKind {
			continue // the cursor decoded it already; a second time doubles the pause of whoever waits for this trim
		}
		r, err := record.DecodeNormal(b)
		if err != nil {
			continue
		}
		p, isRel := r.Payload.(record.SourceRelease)
		if !isRel || p.Stream != t.cfg.TargetStream {
			continue
		}
		newest = foundRelease{releaseFrame{ref: ref, last: p.Last, through: p.Through, index: p.Index, seal: p.Seal, reused: true}, p.Checkpoint}
		if p.Checkpoint == t.grant.Checkpoint && newest.matches(want) {
			found, ok = newest.releaseFrame, true
		}
	}
}

func (t *trim) appendRelease(ctx context.Context, n uint64, sg StreamGrant, want releaseFrame, res *TrimResult) (releaseFrame, error) {
	seq := nextSequence(t.cfg.Own)
	rec := record.NormalRecord{Stream: t.cfg.OwnStream, Sequence: seq, Operation: operationID(t.grant.Lease, t.cfg.OwnStream, seq), Creator: t.cfg.Self,
		Payload: record.SourceRelease{Authority: t.grant.Authority, Stream: t.cfg.TargetStream, Through: n, Last: want.last, Index: want.index,
			Seal: want.seal, Checkpoint: t.grant.Checkpoint, Lease: t.grant.Lease, Floors: sg.Floors}}
	b, err := record.EncodeNormal(rec)
	if err != nil {
		return releaseFrame{}, err
	}
	if err := ctx.Err(); err != nil {
		return releaseFrame{}, err
	}
	temp := spoolPrefix + t.grant.Lease.String() + releaseSuffix
	begun := false
	write := func() (err error) {
		begun = true
		want.ref, err = t.cfg.Own.AppendSpooled(context.WithoutCancel(ctx), b, temp)
		return err
	}
	if t.cfg.WriteRelease == nil {
		err = write()
	} else {
		err = t.cfg.WriteRelease(write)
	}
	if err != nil && !begun {
		return releaseFrame{}, err
	}
	if err != nil {
		t.dropSpooled(ctx, temp, err)
		// Neither writes anything; every other failure poisons Own.
		res.Changed = !errors.Is(err, segment.ErrNotPublished) && !errors.Is(err, segment.ErrLimit)
		return releaseFrame{}, err
	}
	if t.cfg.Wrote != nil {
		t.cfg.Wrote(want.ref, b)
	}
	return want, nil
}

// nextSequence is the next frame sequence of an open origin source.
func nextSequence(s *segment.OriginSource) uint64 {
	if ins := s.Instances(); len(ins) > 0 {
		return ins[len(ins)-1].Last + 1
	}
	if as := s.Anchors(); len(as) > 0 {
		return as[len(as)-1].First
	}
	return 1
}

// publishAnchor makes the anchor durable by rename, uncut by cancellation.
func (t *trim) publishAnchor(ctx context.Context, a segment.OriginAnchor, res *TrimResult) error {
	b, err := segment.EncodeOriginAnchor(a)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	temp := spoolPrefix + t.grant.Lease.String() + anchorSuffix
	err = segment.PublishOriginFile(context.WithoutCancel(ctx), t.cfg.Backend, t.cfg.TargetStream, segment.OriginAnchorName(a.Index), b, temp, nil)
	t.dropSpooled(ctx, temp, err)
	res.Changed = !errors.Is(err, segment.ErrNotPublished)
	return err
}

// dropSpooled removes the spool file of a failed publication, best effort, so
// that retries on a full disk do not pile up. A file it did not create stays.
func (t *trim) dropSpooled(ctx context.Context, temp string, err error) {
	if errors.Is(err, segment.ErrNotPublished) && !errors.Is(err, os.ErrExist) {
		_ = t.cfg.Backend.Unlink(context.WithoutCancel(ctx), segment.OriginSpool+"/"+temp)
	}
}

func (t *trim) writeIntent(ctx context.Context, in ReclaimIntent) error {
	b, err := EncodeReclaimIntent(in)
	if err != nil {
		return err
	}
	name := intentPrefix + in.Lease.String()
	err = writeExclusive(ctx, t.cfg.Intents, t.cfg.IntentDir, name, b)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: lease %s is not fresh: %v", ErrGrant, in.Lease, err)
	}
	if err != nil {
		// The trim stops here, before its anchor and first unlink, so this
		// intent is evidence of nothing. Best effort, as dropSpooled.
		_ = t.cfg.Intents.Unlink(context.WithoutCancel(ctx), t.cfg.IntentDir+"/"+name)
	}
	return err
}

// writeExclusive creates dir/name exclusively, writes and syncs it, then
// syncs dir, so the name exists durably only with its complete bytes.
func writeExclusive(ctx context.Context, fsys vfs.FS, dir, name string, data []byte) (retErr error) {
	f, err := fsys.Open(ctx, dir+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	if n, err := f.WriteAt(ctx, data, 0); err != nil || n != len(data) {
		return errors.Join(io.ErrShortWrite, err)
	}
	if err := f.Sync(ctx); err != nil {
		return err
	}
	return fsys.SyncDir(ctx, dir)
}

func readFile(ctx context.Context, fsys vfs.FS, name string) (_ []byte, retErr error) {
	f, err := fsys.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, errors.New("retention: file without descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size > record.MaxFrame {
		return nil, fmt.Errorf("retention: %s too large", name)
	}
	b := make([]byte, info.Size)
	if n, err := f.ReadAt(ctx, b, 0); n != len(b) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return b, nil
}

// IntentInstance is one instance a reclaim intent names (First and Last as
// sealed; a remnant keeps its seal's range).
type IntentInstance struct {
	Index, First, Last uint64
}

// ReclaimIntent is the durable evidence a trim writes before its anchor and
// unlinks: the lease, the ref at N in the target stream, the release frame,
// the anchor (absent when none is written) and the instances to reclaim.
type ReclaimIntent struct {
	Lease     record.UUID
	Last      record.NormalRef
	Release   record.NormalRef
	Anchor    *segment.OriginAnchor
	Instances []IntentInstance
}

const (
	intentRefSize    = 178
	intentAnchorSize = 346
	intentMaxCount   = 4096
)

var intentMagic = []byte("HFSNRCLM")

// EncodeReclaimIntent returns the intent bytes: magic, version 1, instance
// count, lease, the two refs, an anchor flag and slot, the instances, and a
// trailing SHA-256 of everything before it.
func EncodeReclaimIntent(in ReclaimIntent) ([]byte, error) {
	if len(in.Instances) > intentMaxCount {
		return nil, errors.New("retention: reclaim intent names too many instances")
	}
	b := append([]byte{}, intentMagic...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, uint32(len(in.Instances)))
	b = append(b, in.Lease[:]...)
	for _, ref := range []record.NormalRef{in.Last, in.Release} {
		r, err := record.EncodeNormalRef(ref)
		if err != nil || len(r) != intentRefSize {
			return nil, errors.Join(errors.New("retention: reclaim intent ref"), err)
		}
		b = append(b, r...)
	}
	anchor := make([]byte, intentAnchorSize)
	if in.Anchor != nil {
		a, err := segment.EncodeOriginAnchor(*in.Anchor)
		if err != nil {
			return nil, err
		}
		anchor = a
	}
	b = append(b, boolByte(in.Anchor != nil), 0, 0, 0, 0, 0, 0, 0)
	b = append(b, anchor...)
	for _, i := range in.Instances {
		b = binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(b, i.Index), i.First), i.Last)
	}
	sum := sha256.Sum256(b)
	return append(b, sum[:]...), nil
}

func boolByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// DecodeReclaimIntent checks every field and the digest of one intent.
func DecodeReclaimIntent(b []byte) (ReclaimIntent, error) {
	var in ReclaimIntent
	fixed := 16 + 16 + 2*intentRefSize + 8 + intentAnchorSize
	bad := errors.New("retention: malformed reclaim intent")
	if len(b) < fixed+sha256.Size || !bytes.Equal(b[:8], intentMagic) || binary.BigEndian.Uint32(b[8:]) != 1 {
		return in, bad
	}
	count := int(binary.BigEndian.Uint32(b[12:]))
	if count > intentMaxCount || len(b) != fixed+24*count+sha256.Size {
		return in, bad
	}
	if sum := sha256.Sum256(b[:len(b)-sha256.Size]); !bytes.Equal(sum[:], b[len(b)-sha256.Size:]) {
		return in, bad
	}
	copy(in.Lease[:], b[16:32])
	var err error
	if in.Last, err = record.DecodeNormalRef(b[32 : 32+intentRefSize]); err != nil {
		return in, errors.Join(bad, err)
	}
	off := 32 + intentRefSize
	if in.Release, err = record.DecodeNormalRef(b[off : off+intentRefSize]); err != nil {
		return in, errors.Join(bad, err)
	}
	off += intentRefSize
	if flag := b[off]; flag > 1 || !bytes.Equal(b[off+1:off+8], make([]byte, 7)) {
		return in, bad
	} else if flag == 1 {
		a, err := segment.DecodeOriginAnchor(b[off+8 : off+8+intentAnchorSize])
		if err != nil {
			return in, errors.Join(bad, err)
		}
		in.Anchor = &a
	}
	off = fixed
	for range count {
		in.Instances = append(in.Instances, IntentInstance{Index: binary.BigEndian.Uint64(b[off:]), First: binary.BigEndian.Uint64(b[off+8:]), Last: binary.BigEndian.Uint64(b[off+16:])})
		off += 24
	}
	return in, nil
}

package keepstore

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// What a node has to have to prove the starts of an authority, as one run of bytes for one that lacks it: one that was not there
// at the takeover, or that has a new disk or lost its store (docs/spec/Transactions/14-a-start-for-another-node.md). It is the
// evidence of the takeover, and one start, whole: the last one of this authority on which all nodes agreed, or else the
// one that the evidence names. Without them such a node proves no start, and then nobody trims.
//
// The bytes are the magic, the evidence, how many files of the start follow, and these: its frame first, then each other
// one once, as the store names them. Of the first authority there is no evidence, and none has that length. The evidence and each file begin with their length. The last 32 bytes are the SHA-256 of all
// before. The files are found by their hashes, so there is no other order to get wrong.
const handoverMagic = "HFSHAND\x01"

// fileCost is what a file takes in memory beside its bytes, about. The bound of the store has to be enough for that too.
const fileCost = 256

// ErrHandover refuses bytes that are not a start for this authority with its evidence.
var ErrHandover = errors.New("these are not the bytes of a start for this authority")

// Give writes the evidence and the start of authority for another node. Both have to be here whole. starts is nil at a node that keeps none.
func Give(ctx context.Context, w io.Writer, authority record.Hash, takeovers *Takeovers, starts *Starts) error {
	digest, size, ok, err := takeovers.givesOf(authority)
	if err != nil {
		return err
	}
	if starts != nil {
		if at, agreed := starts.Agreed(); agreed && at.Authority == authority {
			digest = at.Digest
		}
	}
	var parts []part
	if digest != (record.Hash{}) && starts == nil {
		return fmt.Errorf("keepstore: start %x, as this node keeps no starts: %w", digest[:4], ErrNotKept)
	} else if digest != (record.Hash{}) {
		k, all, err := starts.partsFor(ctx, digest)
		if err != nil {
			return err
		}
		if !ok && len(k.line) > 1 {
			return fmt.Errorf("keepstore: the evidence of the takeover by %x: %w", authority[:4], ErrNotKept)
		}
		parts = all
	} else if !ok {
		return fmt.Errorf("keepstore: a start or the evidence of a takeover by %x: %w", authority[:4], ErrNotKept)
	}
	sum := sha256.New()
	buf := bufio.NewWriter(w)
	out := io.MultiWriter(buf, sum)
	run := func(raw []byte) {
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			_, err = out.Write(binary.BigEndian.AppendUint64(nil, uint64(len(raw))))
		}
		if err == nil {
			_, err = out.Write(raw)
		}
	}
	_, err = io.WriteString(out, handoverMagic)
	if err == nil {
		_, err = out.Write(binary.BigEndian.AppendUint64(nil, uint64(size))) //nolint:gosec // not negative
	}
	if err == nil && ok {
		err = takeovers.copies(ctx, out, authority)
	}
	if err == nil {
		_, err = out.Write(binary.BigEndian.AppendUint64(nil, uint64(len(parts))))
	}
	for _, p := range parts {
		run(p.raw)
	}
	if err == nil {
		_, err = buf.Write(sum.Sum(nil))
	}
	if err == nil {
		err = buf.Flush()
	}
	if err != nil {
		return fmt.Errorf("keepstore: the start for authority %x is not written whole: %w", authority[:4], err)
	}
	return nil
}

// partsFor are the files of the start digest, each once and the frame first.
func (s *Starts) partsFor(ctx context.Context, digest record.Hash) (keptStart, []part, error) {
	start, images, ok, err := s.LoadDigest(ctx, digest)
	if err != nil {
		return keptStart{}, nil, err
	}
	if !ok {
		return keptStart{}, nil, fmt.Errorf("keepstore: start %x: %w", digest[:4], ErrNotKept)
	}
	k, all, err := s.partsOf(*start, images)
	if err != nil {
		return k, nil, fmt.Errorf("keepstore: %w", err)
	}
	slices.Reverse(all) // the frame is the last one there
	var once []part
	for _, p := range all {
		if !slices.ContainsFunc(once, func(x part) bool { return x.name == p.name }) {
			once = append(once, p)
		}
	}
	return k, once, nil
}

// Sums reads all of what Give wrote, and says ErrHandover if the sum at its end is another one. It writes nothing. So whoever has a file, and
// tries it again and again, need not have Take write what is damaged.
func Sums(ctx context.Context, f io.ReaderAt, size int64) error {
	var want record.Hash
	size -= int64(len(want))
	if size < 0 {
		return fmt.Errorf("%w: they end too early", ErrHandover)
	}
	sum, buf := sha256.New(), make([]byte, min(size, scanBuffer))
	for in := io.NewSectionReader(f, 0, size); ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := in.Read(buf)
		if _, _ = sum.Write(buf[:n]); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
	}
	if n, err := f.ReadAt(want[:], size); n != len(want) {
		return errors.Join(err, io.ErrUnexpectedEOF)
	}
	if record.Hash(sum.Sum(nil)) != want {
		return fmt.Errorf("%w: the sum at the end is another one", ErrHandover)
	}
	return nil
}

// Take makes durable what Give wrote for authority: the start and then the evidence, so who has that has both. What
// is there already is read and not written again. Neither store has anything of it before all was read and fits:
// the sum, the authority, and the authorities before. The evidence waits in a file of its own until then (arrival). A start inside authority is noted as agreed, since Give takes no other.
//
// A store without a start begins at this one, though it names one before it (adopt). One that has starts takes it only
// as Keep does. So a node that lacks more than the last one has to put its store aside first.
//
// It is no proof. The caller trusts whoever gave it as it trusts the A that led the takeover (Takeover). A start that
// is wrong here is found when this node proves the next one: that names this one, and has another digest than on the others.
// If it is one of authority, this node trims for it before that. A node that keeps no starts, with nil for them, takes evidence without one.
func Take(ctx context.Context, r io.Reader, authority record.Hash, takeovers *Takeovers, starts *Starts) (retErr error) {
	var came *arrival
	h, err := readHandover(ctx, r, authority, func(in io.Reader, size int64) (t origintxn.Takeover, err error) {
		if came, err = takeovers.receives(ctx, in, size, authority); err != nil {
			came = nil
			return t, err
		}
		return came.t, nil
	}, starts)
	if came != nil {
		defer func() { retErr = errors.Join(retErr, came.ends(ctx)) }()
	}
	if err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	if came != nil {
		if err := came.would(); err != nil {
			return err
		}
	}
	if h.start != nil {
		if err := starts.adopt(ctx, *h.start, h.images); err != nil {
			return err
		}
	}
	if came != nil {
		if err := came.keeps(ctx); err != nil {
			return err
		}
	}
	if h.start != nil && h.start.Checkpoint.Manifest.Authority == authority {
		return starts.Agree(ctx, h.start.Digest)
	}
	return nil
}

// handover is what Give wrote, checked.
type handover struct {
	takeover *origintxn.Takeover // without its frames, nil: of the first authority
	start    *origintxn.Start    // nil: the takeover began at the first baseline
	images   []storage.Snapshot
}

// readHandover gives the evidence to take, which reads all of it.
func readHandover(ctx context.Context, r io.Reader, authority record.Hash, take func(r io.Reader, size int64) (origintxn.Takeover, error), starts *Starts) (out handover, _ error) {
	in := &handoverReader{ctx: ctx, r: bufio.NewReader(r), sum: sha256.New()}
	if string(in.some(int64(len(handoverMagic)), int64(len(handoverMagic)))) != handoverMagic && in.err == nil {
		in.err = fmt.Errorf("%w: another form", ErrHandover)
	}
	in.evidence(in.number(), &out, take)
	count, room := uint64(in.number()), int64(0) //nolint:gosec // not negative
	if starts != nil {
		room = starts.limits.Bytes
	} else if in.err == nil && count > 0 {
		in.err = fmt.Errorf("%w: a start is among them, and this node keeps none", ErrHandover)
	}
	if in.err == nil && count > uint64(room/fileCost) { //nolint:gosec // not negative
		in.tooLong(int64(min(count, math.MaxInt64/8))*8, fmt.Errorf("%w: %d files, and there is room for %d", ErrFull, count, room/fileCost)) //nolint:gosec // it fits
	}
	var frame []byte
	files := map[string][]byte{}
	for i := uint64(0); i < count && in.err == nil; i++ {
		part := in.some(in.number(), room)
		room -= int64(len(part))
		if i == 0 {
			frame = part
			continue
		}
		files[hashName(digestBytes(part))], files[payloadName(storage.PayloadDigest(part))] = part, part
	}
	want := in.sum.Sum(nil)
	if got := in.some(sha256.Size, sha256.Size); in.err == nil && !bytes.Equal(got, want) {
		in.err = fmt.Errorf("%w: the sum at the end is another one", ErrHandover)
	}
	if in.err == nil {
		if _, err := in.r.ReadByte(); !errors.Is(err, io.EOF) {
			in.err = errors.Join(fmt.Errorf("%w: there is more behind the end", ErrHandover), err)
		}
	}
	if in.err != nil {
		return out, in.err
	}
	if count == 0 {
		return out, belongs(out.takeover, nil, record.Hash{}, authority)
	}
	used := map[string]bool{}
	start, images, err := starts.assemble(nil, frame, func(name string) ([]byte, error) {
		used[name] = true
		if raw, ok := files[name]; ok {
			return raw, nil
		}
		return nil, fmt.Errorf("the part %s is not there", name)
	})
	if err != nil {
		return handover{}, fmt.Errorf("%w: %w", ErrHandover, err)
	}
	if uint64(len(used))+1 != count {
		return handover{}, fmt.Errorf("%w: %d files, and the start has %d", ErrHandover, count, len(used)+1)
	}
	k, err := keptOf(*start)
	if err != nil {
		return handover{}, err
	}
	if err := belongs(out.takeover, &k, start.Digest, authority); err != nil {
		return handover{}, err
	}
	out.start, out.images = start, images
	return out, nil
}

// belongs is whether the evidence and the start, either of them nil if it is not there, are what Give writes for authority.
func belongs(t *origintxn.Takeover, k *keptStart, digest, authority record.Hash) error {
	line, named := []record.Hash{authority}, record.Hash{}
	if t != nil {
		before, of, err := t.Lineage()
		if err != nil {
			return err
		}
		if of != authority {
			return fmt.Errorf("%w: they are of authority %x, and this is %x", ErrHandover, of[:4], authority[:4])
		}
		line, named = append(before, of), t.Start
	}
	switch {
	case k == nil && (t == nil || named != record.Hash{}):
		return fmt.Errorf("%w: the start is missing", ErrHandover)
	case k == nil:
	case len(k.line) > len(line) || !slices.Equal(k.line, line[:len(k.line)]):
		return fmt.Errorf("%w: the start speaks of other authorities than the evidence", ErrHandover)
	case len(k.line) < len(line) && digest != named:
		return fmt.Errorf("%w: the evidence names another start", ErrHandover)
	}
	return nil
}

// Handed reads the evidence and the frame of the start in what Give wrote for authority, for whoever only asks what they name: nothing is kept,
// and of the files of the start no more is read than that the sum is right. t is nil without evidence, and start, whose
// operations stay out, without a start.
func Handed(ctx context.Context, raw []byte, authority record.Hash) (t *origintxn.Takeover, start *record.MixedClosureCheckpoint, _ error) {
	in := &handoverReader{ctx: ctx, r: bufio.NewReader(bytes.NewReader(raw)), sum: sha256.New()}
	size := int64(len(raw))
	if string(in.some(int64(len(handoverMagic)), size)) != handoverMagic && in.err == nil {
		in.err = fmt.Errorf("%w: another form", ErrHandover)
	}
	var out handover
	in.evidence(in.number(), &out, func(r io.Reader, n int64) (t origintxn.Takeover, err error) {
		if n > size {
			return t, fmt.Errorf("%w: a length of %d is more than there is", ErrHandover, n)
		}
		all := make([]byte, n)
		if _, err := io.ReadFull(r, all); err != nil {
			return t, fmt.Errorf("%w: they end too early", ErrHandover)
		}
		return decodeTakeover(all)
	})
	var frame []byte
	count := in.number()
	for i := int64(0); i < count && in.err == nil; i++ {
		if part := in.some(in.number(), size); i == 0 {
			frame = part
		}
	}
	want := in.sum.Sum(nil)
	if got := in.some(sha256.Size, sha256.Size); in.err == nil && (!bytes.Equal(got, want)) {
		in.err = fmt.Errorf("%w: the sum at the end is another one", ErrHandover)
	}
	if _, err := in.r.ReadByte(); in.err == nil && !errors.Is(err, io.EOF) {
		in.err = fmt.Errorf("%w: there is more behind the end", ErrHandover)
	}
	if in.err == nil {
		start, in.err = startOf(out.takeover, frame, count > 0, authority)
	}
	if in.err != nil {
		return nil, nil, fmt.Errorf("keepstore: %w", in.err)
	}
	return out.takeover, start, nil
}

func startOf(t *origintxn.Takeover, frame []byte, there bool, authority record.Hash) (*record.MixedClosureCheckpoint, error) {
	if !there {
		return nil, belongs(t, nil, record.Hash{}, authority)
	}
	m, err := record.DecodeMixedClosureCheckpoint(frame)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHandover, err)
	}
	digest, err := record.MixedClosureCheckpointDigest(m)
	if err != nil {
		return nil, err
	}
	k, err := keptOf(origintxn.Start{Checkpoint: m, Digest: digest})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHandover, err)
	}
	return &m, belongs(t, &k, digest, authority)
}

// IsHandover is whether raw begins as what Give writes.
func IsHandover(raw []byte) bool { return bytes.HasPrefix(raw, []byte(handoverMagic)) }

// handoverReader reads up to the first error. A length is no reason to ask for that much memory before the bytes came.
type handoverReader struct {
	ctx context.Context
	r   *bufio.Reader
	sum hash.Hash
	err error
}

func (h *handoverReader) number() int64 {
	raw := h.some(8, 8)
	if h.err != nil {
		return 0
	}
	n := binary.BigEndian.Uint64(raw)
	if n > math.MaxInt64 {
		h.err = fmt.Errorf("%w: a length of %d", ErrHandover, n)
		return 0
	}
	return int64(n)
}

// evidence hands the next n bytes to take.
func (h *handoverReader) evidence(n int64, out *handover, take func(io.Reader, int64) (origintxn.Takeover, error)) {
	if h.err != nil || n == 0 {
		return
	}
	in := &failsFirst{r: io.TeeReader(h.r, h.sum)}
	t, err := take(in, n)
	switch {
	case err == nil:
		out.takeover = &t
	case errors.Is(err, ErrFull):
		h.tooLong(n, err)
	case in.err != nil:
		h.err = in.err
	case errors.Is(err, errForm) || errors.Is(err, origintxn.ErrContradiction):
		h.err = fmt.Errorf("%w: %w", ErrHandover, err)
	default:
		h.err = err
	}
}

// tooLong is for a length above the room here: full if so many bytes are there, else the length itself is damaged.
func (h *handoverReader) tooLong(n int64, full error) {
	switch _, err := io.CopyN(io.Discard, h.r, n); {
	case err == nil:
		h.err = full
	case errors.Is(err, io.EOF):
		h.err = fmt.Errorf("%w: a length of %d is more than there is", ErrHandover, n)
	default:
		h.err = err
	}
}

func (h *handoverReader) some(n, limit int64) []byte {
	if h.err == nil {
		h.err = h.ctx.Err()
	}
	if h.err == nil && n > limit {
		h.tooLong(n, fmt.Errorf("%w: %d bytes, and there is room for %d", ErrFull, n, limit))
	}
	if h.err != nil {
		return nil
	}
	var out bytes.Buffer
	if _, err := io.CopyN(io.MultiWriter(&out, h.sum), h.r, n); errors.Is(err, io.EOF) {
		h.err = fmt.Errorf("%w: they end too early", ErrHandover)
	} else if err != nil {
		h.err = err
	}
	return out.Bytes()
}

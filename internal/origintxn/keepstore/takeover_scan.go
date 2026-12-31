package keepstore

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The evidence of a takeover can have hundreds of MiB, and a node that serves has not that much memory beside. So whoever only hands it on, or
// asks what it names, goes through it a frame at a time.

// scanBuffer is how much of the evidence is in memory at a time, beside one frame.
const scanBuffer = 1 << 20

// scanTakeover takes exactly the bytes that decodeTakeover takes, from the first size ones of r, and gives the successor, those before it and
// where they began, and their hash. All else is checked and dropped, as a damaged length can make any list as long as all that follows. each, if it is not nil, gets every frame of the journals and of the equivalents; it may not keep it. An error of r comes back
// as it is.
func scanTakeover(r io.Reader, size int64, each func(raw []byte) error) (t origintxn.Takeover, digest record.Hash, err error) {
	sum := sha256.New()
	in := &failsFirst{r: io.TeeReader(io.LimitReader(r, size), sum)}
	c := &takeoverCodec{in: bufio.NewReaderSize(in, int(min(size, scanBuffer))), left: size, reads: true, each: each}
	var head [len(takeoverMagic)]byte
	if c.fixed(head[:]); c.err == nil && string(head[:]) != takeoverMagic {
		c.fail(errForm)
	}
	c.takeover(&t)
	if c.err == nil && c.left != 0 {
		c.fail(errForm)
	}
	if in.err != nil {
		return origintxn.Takeover{}, digest, in.err
	}
	if c.err == nil {
		c.fail(t.Check())
	}
	if c.err != nil {
		return origintxn.Takeover{}, digest, c.err
	}
	return t, record.Hash(sum.Sum(nil)), nil
}

// failsFirst remembers the first error of r that is not its end.
type failsFirst struct {
	r   io.Reader
	err error
}

func (f *failsFirst) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && f.err == nil {
		f.err = err
	}
	return n, err
}

// drop holds one part of the takeover against t, which has what comes before all lists.
func (c *takeoverCodec) drop(t *origintxn.Takeover, part origintxn.Takeover) {
	if c.err == nil {
		part.Successor, part.Predecessors, part.Baseline, part.Start = t.Successor, t.Predecessors, t.Baseline, t.Start
		c.fail(part.Check())
	}
}

// scans is each for frames, none of which it keeps. own are those of the journals.
func (c *takeoverCodec) scans(own func([]byte) error) {
	for n := c.length(0); n > 0 && c.err == nil; n-- {
		if raw := c.dropped(uint64(c.length(0))); c.err == nil && own != nil { //nolint:gosec // a length
			c.fail(own(raw))
		}
	}
}

// dropped is a frame, which the next one takes the place of.
func (c *takeoverCodec) dropped(size uint64) []byte {
	if c.err == nil && (size == 0 || size > record.MaxFrame || size > uint64(c.left)) { //nolint:gosec // not negative
		c.fail(fmt.Errorf("%w: a frame of %d bytes", errForm, size))
	}
	if c.err != nil {
		return nil
	}
	if uint64(cap(c.frameAt)) < size {
		c.frameAt = make([]byte, size)
	}
	c.fixed(c.frameAt[:size])
	return c.frameAt[:size]
}

// scansEquivalent is with(c, e, encode, decode) without its frames.
func (c *takeoverCodec) scansEquivalent(e *origintxn.Equivalent) {
	whole := int64(c.length(0))
	behind := c.left - whole
	if c.err != nil {
		return
	}
	if whole < int64(fixed) {
		c.fail(errForm)
		return
	}
	var head [len(magic)]byte
	if c.fixed(head[:]); c.err == nil && string(head[:]) != magic {
		c.fail(errForm)
	}
	c.left -= behind // what follows may not reach behind the end of this one
	c.fixed(e.Authority[:])
	c.launch(&e.Holder)
	c.fixed(e.Missing[:])
	c.fixed(e.Fence[:])
	if c.there(false) {
		e.EndsAt = new(uint64)
		c.number(e.EndsAt)
	}
	n := c.short()
	for i := n; i > 0 && c.err == nil; i-- {
		if raw := c.dropped(uint64(c.short())); c.err == nil && c.each != nil {
			c.fail(c.each(raw))
		}
	}
	if c.err == nil && c.left != 0 {
		c.fail(errForm)
	}
	c.left += behind
	if n > 0 {
		e.Frames = [][]byte{} // valid asks whether there is one
	}
	if c.err == nil && e.EndsAt != nil && n > 0 {
		c.fail(fmt.Errorf("%w: a place with frames", errForm))
	}
	if c.err == nil {
		if err := valid(*e); err != nil {
			c.fail(fmt.Errorf("%w: %w", errForm, err))
		}
	}
	e.Frames = nil
}

func (c *takeoverCodec) short() uint32 {
	var b [4]byte
	c.fixed(b[:])
	return binary.BigEndian.Uint32(b[:])
}

func (c *takeoverCodec) scansWitness(w *origintxn.Witness) {
	c.fixed(w.Authority[:])
	c.disk(&w.Disk)
	c.scans(nil)
}

// Scan is Load of the successor, those before it and where they began, and of nothing else. each gets every frame of the journals and of the
// equivalents, if it is not nil, and may not keep them.
func (s *Takeovers) Scan(ctx context.Context, successor record.Hash, each func(raw []byte) error) (t origintxn.Takeover, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.of(successor)
	if s.err != nil || i < 0 {
		return t, false, s.err
	}
	if t, _, err = s.scanned(ctx, s.names[i], s.limits.Bytes, each); err != nil {
		return origintxn.Takeover{}, false, fmt.Errorf("keepstore: %w", err)
	}
	return t, true, nil
}

// scanned goes through the file name, which has at most room bytes, and holds it against its name.
func (s *Takeovers) scanned(ctx context.Context, name string, room int64, each func([]byte) error) (t origintxn.Takeover, size int64, err error) {
	err = s.reads(ctx, name, func(r io.Reader, bytes int64) error {
		if size = bytes; size > room {
			return fmt.Errorf("%w: %s does not fit into %d bytes", ErrFull, name, s.limits.Bytes)
		}
		var digest record.Hash
		var err error
		if t, digest, err = scanTakeover(r, size, each); err == nil && hex.EncodeToString(digest[:]) != digestOf(name) {
			err = fmt.Errorf("%w: %s has other bytes than its name says", ErrCorrupt, name)
		} else if errors.Is(err, errForm) || errors.Is(err, origintxn.ErrContradiction) {
			err = fmt.Errorf("%w: %s: %w", ErrCorrupt, name, err)
		}
		return err
	})
	return t, size, err
}

func (s *files) reads(ctx context.Context, name string, use func(r io.Reader, size int64) error) error {
	f, err := s.b.Open(ctx, path.Join(s.dir, name), os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	return readsOpen(ctx, f, use)
}

// readsOpen closes f.
func readsOpen(ctx context.Context, f vfs.File, use func(r io.Reader, size int64) error) (retErr error) {
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return errors.New("the backend has no descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return err
	}
	return use(vfs.NewFileReader(ctx, f, info.Size), info.Size)
}

// givesOf is the start that the evidence for successor names, and the size of that evidence, 0 if there is none.
func (s *Takeovers) givesOf(successor record.Hash) (start record.Hash, size int64, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.of(successor); i >= 0 && s.err == nil {
		return s.kept[i].start, s.sizes[i], true, nil
	}
	return start, 0, false, s.err
}

// copies writes the bytes of the evidence for successor to w, and holds them against its name. w has them all only without an error. The store
// goes on meanwhile, as w can be slow: the file is open, so neither DropOld nor Close takes it away.
func (s *Takeovers) copies(ctx context.Context, w io.Writer, successor record.Hash) error {
	f, name, bytes, err := s.opens(ctx, successor)
	if err != nil {
		return err
	}
	return readsOpen(ctx, f, func(r io.Reader, size int64) error {
		sum := sha256.New()
		if size != bytes {
			return fmt.Errorf("%w: %s has %d bytes and had %d", ErrCorrupt, name, size, bytes)
		}
		if _, err := io.CopyBuffer(onlyWriter{io.MultiWriter(w, sum)}, r, make([]byte, scanBuffer)); err != nil {
			return err
		}
		if hex.EncodeToString(sum.Sum(nil)) != digestOf(name) {
			return fmt.Errorf("%w: %s has other bytes than its name says", ErrCorrupt, name)
		}
		return nil
	})
}

func (s *Takeovers) opens(ctx context.Context, successor record.Hash) (f vfs.File, name string, size int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.of(successor)
	if s.err != nil || i < 0 {
		return nil, "", 0, errors.Join(s.err, ErrNotKept)
	}
	f, err = s.b.Open(ctx, path.Join(s.dir, s.names[i]), os.O_RDONLY, 0)
	return f, s.names[i], s.sizes[i], err
}

type onlyWriter struct{ io.Writer }

// arriving is the name of evidence of which not all was read yet. What a power cut leaves of it is no record, and goes at the next opening.
const arriving = "arriving.tmp"

// arrival is evidence that is on the disk of the store, and not in the store yet.
type arrival struct {
	s      *Takeovers
	t      origintxn.Takeover // as scanTakeover gives it
	digest record.Hash
	size   int64
	there  bool
}

// receives writes the first size bytes of r beside the store, if they are the evidence of a takeover. ends has to be called then, also behind
// keeps. An error of r comes back as it is, and one of the disk makes nothing uncertain: nothing that counts was touched. If the store has
// something for successor, nothing is written: it is the same, or takes refuses it.
func (s *Takeovers) receives(ctx context.Context, r io.Reader, size int64, successor record.Hash) (a *arrival, retErr error) {
	if size > s.limits.Bytes {
		return nil, fmt.Errorf("%w: %d bytes, and there is room for %d", ErrFull, size, s.limits.Bytes)
	}
	from := r
	r = readerFunc(func(p []byte) (int, error) { // Close waits for this one
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return from.Read(p)
	})
	s.arrives.Lock()
	a = &arrival{s: s, size: size}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, a.ends(ctx))
		}
	}()
	s.mu.Lock()
	has, err := s.of(successor) >= 0, s.err
	s.mu.Unlock()
	if err != nil { // Close waits for arrives, so nothing is touched behind it
		return a, err
	}
	if has {
		a.t, a.digest, err = scanTakeover(r, size, nil)
		return a, err
	}
	name := path.Join(s.dir, arriving)
	if err := s.b.Unlink(ctx, name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return a, err
	}
	f, err := s.b.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return a, err
	}
	a.there = true
	w := &fileWriter{ctx: ctx, f: f}
	if a.t, a.digest, err = scanTakeover(io.TeeReader(r, w), size, nil); err == nil {
		err = f.Sync(ctx)
	}
	return a, errors.Join(err, f.Close())
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type fileWriter struct {
	ctx context.Context
	f   vfs.File
	at  int64
}

func (w *fileWriter) Write(p []byte) (int, error) {
	n, err := w.f.WriteAt(w.ctx, p, w.at)
	if w.at += int64(n); err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	return n, err
}

// would is Takeovers.would for it.
func (a *arrival) would() error {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if a.s.err != nil {
		return a.s.err
	}
	_, err := a.s.takes(a.t, a.digest)
	return err
}

// keeps is Takeovers.Keep for it.
func (a *arrival) keeps(ctx context.Context) error {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	k, err := s.takes(a.t, a.digest)
	if err != nil {
		return err
	}
	digest := hex.EncodeToString(a.digest[:])
	if slices.ContainsFunc(s.names, func(name string) bool { return digestOf(name) == digest }) {
		return nil
	}
	if !a.there {
		return fmt.Errorf("keepstore: takeover by %x went while it came again: %w", k.successor[:4], ErrOver)
	}
	if s.bytes+a.size > s.limits.Bytes || len(s.names) >= s.limits.Records {
		return fmt.Errorf("keepstore: %w: %d records and %d bytes are the limit", ErrFull, s.limits.Records, s.limits.Bytes)
	}
	if err := s.publish(ctx, digest, a.size, func(ctx context.Context, name string) error {
		if err := s.b.Rename(ctx, path.Join(s.dir, arriving), name); err != nil {
			return err
		}
		a.there = false
		return s.b.SyncDir(ctx, s.dir)
	}); err != nil {
		return err
	}
	s.kept = append(s.kept, k)
	return nil
}

// ends removes what was not kept.
func (a *arrival) ends(ctx context.Context) error {
	defer a.s.arrives.Unlock()
	if !a.there {
		return nil
	}
	if err := a.s.b.Unlink(context.WithoutCancel(ctx), path.Join(a.s.dir, arriving)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// KeepFrom is Keep for the one encoding of a takeover by successor, which are the first size bytes of r and have the hash digest. It does not have all
// of it in memory. ErrNotEvidence says that the bytes are others.
func (s *Takeovers) KeepFrom(ctx context.Context, r io.Reader, size int64, successor, digest record.Hash) error {
	in := &failsFirst{r: r}
	a, err := s.receives(ctx, in, size, successor)
	if err != nil {
		if in.err == nil && (errors.Is(err, errForm) || errors.Is(err, origintxn.ErrContradiction)) {
			err = fmt.Errorf("%w: %w", ErrNotEvidence, err)
		}
		return fmt.Errorf("keepstore: %w", err)
	}
	_, of, err := a.t.Lineage()
	switch {
	case a.digest != digest:
		err = fmt.Errorf("keepstore: %w: their hash is another one", ErrNotEvidence)
	case err == nil && of != successor:
		err = fmt.Errorf("keepstore: it is of authority %x, and not of %x: %w", of[:4], successor[:4], ErrDiffer)
	case err == nil:
		err = a.keeps(ctx)
	}
	return errors.Join(err, a.ends(ctx))
}

// ErrNotEvidence refuses bytes that are not the evidence that they should be.
var ErrNotEvidence = errors.New("these are not the bytes of that evidence")

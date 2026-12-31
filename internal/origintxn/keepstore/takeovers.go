package keepstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Takeovers keeps the evidence of each takeover, one for each successor
// (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 11). The node that led it keeps it
// on its own disk and on that of the successor's partner before the successor serves; another
// node takes the same one over from either, any time later. Its digest is the same on each.
//
// A takeover has the whole history since the first baseline or since the start that it began at, so
// without starts each is larger than the one before. Bytes is 1 GiB by default here. ErrFull
// refuses more, and the takeover with it. DropOld removes those of authorities that are over.
//
// It is of one closure. It is the only user of its directory until Close, and that is not the
// directory of a Store.
type Takeovers struct {
	files
	kept    []keptTakeover // as names
	arrives sync.Mutex     // there is one arrival at a time
}

type keptTakeover struct {
	predecessors []record.Hash
	successor    record.Hash
	digest       record.Hash
	start        record.Hash // that it names, or zero
}

// OpenTakeovers opens or creates the store in dir and reads all of it once, one frame after the other.
func OpenTakeovers(ctx context.Context, b Backend, dir string, limits Limits) (*Takeovers, error) {
	if limits.Bytes == 0 {
		limits.Bytes = 1 << 30
	}
	s := &Takeovers{}
	s.drops = true
	s.look = func(ctx context.Context, name string, room int64) (int64, error) {
		t, size, err := s.scanned(ctx, name, room, nil)
		if err != nil {
			return 0, err
		}
		digest, _ := hex.DecodeString(digestOf(name)) // numberOf looked at it
		k, err := s.fits(t, record.Hash(digest))
		if err != nil {
			return 0, fmt.Errorf("%w: %s: %w", ErrCorrupt, name, err)
		}
		s.kept = append(s.kept, k)
		return size, nil
	}
	if err := s.open(ctx, b, dir, limits, nil); err != nil {
		return nil, err
	}
	if err := b.Unlink(ctx, path.Join(dir, arriving)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(fmt.Errorf("keepstore: %w", err), s.Close())
	}
	return s, nil
}

// Close is files.Close once nothing arrives any more: what does is beside the store, where the next one has its own. An arrival ends at the latest with
// its context, but for a read that hangs.
func (s *Takeovers) Close() error {
	s.arrives.Lock()
	defer s.arrives.Unlock()
	return s.files.Close()
}

// Keep makes t durable. The same one again writes nothing. ErrDiffer refuses another one for the
// same successor, and one that names other authorities than those that are kept say there were:
// a recovery whose list lacks an authority cannot see that from the journals alone.
func (s *Takeovers) Keep(ctx context.Context, t origintxn.Takeover) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	raw, err := encodeTakeover(t)
	if err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	k, err := s.takes(t, sha256.Sum256(raw))
	if err != nil {
		return err
	}
	before := len(s.names)
	if err := s.put(ctx, [][]byte{raw}); err != nil {
		return err
	}
	if len(s.names) > before {
		s.kept = append(s.kept, k)
	}
	return nil
}

// takes is fits, and what is over.
func (s *Takeovers) takes(t origintxn.Takeover, digest record.Hash) (keptTakeover, error) {
	k, err := s.fits(t, digest)
	if err != nil {
		return k, fmt.Errorf("keepstore: %w", err)
	}
	if s.first > 1 && s.of(k.successor) < 0 && slices.ContainsFunc(s.kept, func(x keptTakeover) bool { return x.behind(k) }) {
		return k, fmt.Errorf("keepstore: takeover by %x: %w", k.successor[:4], ErrOver)
	}
	return k, nil
}

// Load returns the evidence that successor began from, and false if none is kept.
func (s *Takeovers) Load(ctx context.Context, successor record.Hash) (origintxn.Takeover, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return origintxn.Takeover{}, false, s.err
	}
	i := s.of(successor)
	if i < 0 {
		return origintxn.Takeover{}, false, nil
	}
	raw, err := s.one(ctx, s.names[i], s.limits.Bytes)
	if err != nil {
		return origintxn.Takeover{}, false, fmt.Errorf("keepstore: %w", err)
	}
	t, err := decodeTakeover(raw)
	if err != nil {
		return origintxn.Takeover{}, false, fmt.Errorf("keepstore: %w: %s: %w", ErrCorrupt, s.names[i], err)
	}
	return t, true, nil
}

// Digest names the evidence that is kept for successor, the same on each node that has it.
func (s *Takeovers) Digest(successor record.Hash) (digest record.Hash, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.of(successor); i >= 0 && s.err == nil {
		return s.kept[i].digest, true
	}
	return record.Hash{}, false
}

// Check is how far one file was read, so that a look with little time goes on where the last one stopped. What was read counts as long as
// the name leads to the same file. The zero value is the start.
type Check struct {
	name string
	file vfs.Info
	at   int64
	sum  hash.Hash
	done bool
}

// Verify reads the evidence that is kept for successor as far as ctx lets it, and holds it against its digest. bytes is its size. ok is
// false if none is kept. Without an error c has all of it, and a repeat only looks
// whether the file is still that one.
func (s *Takeovers) Verify(ctx context.Context, successor record.Hash, c *Check) (bytes int64, ok bool, err error) {
	s.mu.Lock()
	i, bad := s.of(successor), s.err
	var name string
	if i >= 0 {
		name, bytes = s.names[i], s.sizes[i]
	}
	s.mu.Unlock()
	if bad != nil || i < 0 {
		return 0, false, bad
	}
	if err := s.goesOn(ctx, name, bytes, c); err != nil {
		if ctx.Err() == nil {
			*c = Check{}
		}
		return bytes, true, fmt.Errorf("keepstore: %w", err)
	}
	return bytes, true, nil
}

func (s *Takeovers) goesOn(ctx context.Context, name string, bytes int64, c *Check) (retErr error) {
	f, err := s.b.Open(ctx, path.Join(s.dir, name), os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return errors.New("the backend has no descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return err
	}
	if c.name != name || c.file != info || c.sum == nil {
		*c = Check{name: name, file: info, sum: sha256.New()}
	}
	if info.Size != bytes {
		return fmt.Errorf("%w: %s has %d bytes and had %d", ErrCorrupt, name, info.Size, bytes)
	}
	if c.done {
		return nil
	}
	for buf := make([]byte, 1<<20); c.at < bytes; {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := buf[:min(int64(len(buf)), bytes-c.at)]
		if n, err := f.ReadAt(ctx, part, c.at); n != len(part) {
			return fmt.Errorf("read %s: %w", c.name, errors.Join(err, io.ErrUnexpectedEOF))
		}
		_, _ = c.sum.Write(part) // a hash never fails
		c.at += int64(len(part))
	}
	if hex.EncodeToString(c.sum.Sum(nil)) != digestOf(c.name) {
		return fmt.Errorf("%w: %s has other bytes than its name says", ErrCorrupt, c.name)
	}
	c.done = true
	return nil
}

func (s *Takeovers) of(successor record.Hash) int {
	return slices.IndexFunc(s.kept, func(k keptTakeover) bool { return k.successor == successor })
}

// fits holds t against each one that is kept. Authorities of one closure follow each other in one
// line, so of two takeovers the successor of one is among the predecessors of the other, behind
// exactly its own ones.
func (s *Takeovers) fits(t origintxn.Takeover, digest record.Hash) (keptTakeover, error) {
	k := keptTakeover{digest: digest, start: t.Start}
	var err error
	if k.predecessors, k.successor, err = t.Lineage(); err != nil {
		return k, err
	}
	for _, x := range s.kept {
		switch {
		case x.digest == k.digest:
		case x.successor == k.successor:
			return k, fmt.Errorf("%w: authority %x began from the evidence %x and from %x", ErrDiffer, k.successor[:4], x.digest[:4], k.digest[:4])
		case !k.behind(x) && !x.behind(k):
			return k, fmt.Errorf("%w: the authorities before %x and before %x are not of one line", ErrDiffer, x.successor[:4], k.successor[:4])
		}
	}
	return k, nil
}

// behind reports whether k is a later takeover of the line that x is of.
func (k keptTakeover) behind(x keptTakeover) bool {
	n := len(x.predecessors)
	return len(k.predecessors) > n && k.predecessors[n] == x.successor && slices.Equal(k.predecessors[:n], x.predecessors)
}

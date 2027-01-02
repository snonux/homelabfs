package keepstore

import (
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The bytes of one takeover, version 2 (1 had no Lost, and no daemon ever wrote one), 3 if it has LostPartners, or 4 if it has LostThirds, and then both lists are
// there. A build of before refuses each later one by its form: the magic, and the fields in the order of
// takeoverCodec.takeover. A number has eight bytes in big endian, a list and a run of bytes begin
// with their length, a pointer with one byte 0 or 1, and the frames of an end are in the order of
// their numbers. So there is one encoding of a takeover, and its hash names it on every node.
const (
	takeoverMagic         = "HFSTAKE\x02"
	takeoverPartnersMagic = "HFSTAKE\x03"
	takeoverThirdsMagic   = "HFSTAKE\x04"
)

// begins sets the version of the takeover that the bytes begin with, and is false if that is none.
func (c *takeoverCodec) begins(head string) bool {
	c.partners, c.thirds = head == takeoverPartnersMagic, head == takeoverThirdsMagic
	return c.partners || c.thirds || head == takeoverMagic
}

// EncodeTakeover gives the one encoding of t, for a node that keeps it with its attempt before the authority is sure to come
// (Takeovers takes only authorities of one line). Its SHA-256 is what Takeovers.Digest gives.
func EncodeTakeover(t origintxn.Takeover) ([]byte, error) { return encodeTakeover(t) }

// DecodeTakeover takes exactly one.
func DecodeTakeover(raw []byte) (origintxn.Takeover, error) { return decodeTakeover(raw) }

func encodeTakeover(t origintxn.Takeover) ([]byte, error) {
	if err := t.Check(); err != nil {
		return nil, err
	}
	c := &takeoverCodec{raw: []byte(takeoverMagic)}
	switch {
	case len(t.LostThirds) > 0:
		c.raw, c.thirds = []byte(takeoverThirdsMagic), true
	case len(t.LostPartners) > 0:
		c.raw, c.partners = []byte(takeoverPartnersMagic), true
	}
	if c.takeover(&t); c.err != nil {
		return nil, c.err
	}
	return c.raw, nil
}

func decodeTakeover(raw []byte) (t origintxn.Takeover, err error) {
	c := &takeoverCodec{reads: true}
	if len(raw) < len(takeoverMagic) || !c.begins(string(raw[:len(takeoverMagic)])) {
		return t, errForm
	}
	c.raw = raw[len(takeoverMagic):]
	if c.takeover(&t); c.err != nil {
		return origintxn.Takeover{}, c.err
	}
	if len(c.raw) != 0 {
		return origintxn.Takeover{}, errForm
	}
	return t, t.Check()
}

// takeoverCodec writes or reads, by the same walk: each step appends the value to raw, or takes it
// from its front.
type takeoverCodec struct {
	raw   []byte
	reads bool
	err   error

	partners, thirds bool // the versions that have LostPartners, and that and LostThirds

	// in is what a scan reads instead of raw, of which left bytes are left. It keeps no text, and once drops is set nothing of a list; each
	// gets every frame (scanTakeover).
	in      io.Reader
	left    int64
	each    func([]byte) error
	drops   bool
	frameAt []byte
}

func (c *takeoverCodec) rest() int64 {
	if c.in != nil {
		return c.left
	}
	return int64(len(c.raw))
}

func (c *takeoverCodec) fail(err error) {
	if c.err == nil {
		c.err = err
	}
}

func (c *takeoverCodec) fixed(b []byte) {
	switch {
	case c.err != nil:
	case !c.reads:
		c.raw = append(c.raw, b...)
	case c.rest() < int64(len(b)):
		c.fail(errForm)
	case c.in != nil:
		n, err := io.ReadFull(c.in, b)
		if c.left -= int64(n); err != nil {
			c.fail(fmt.Errorf("%w: %w", errForm, err)) // of a disk scanTakeover says it itself
		}
	default:
		c.raw = c.raw[copy(b, c.raw):]
	}
}

func (c *takeoverCodec) number(n *uint64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], *n)
	if c.fixed(b[:]); c.reads {
		*n = binary.BigEndian.Uint64(b[:])
	}
}

// length is that of a list or a run of bytes, each of whose elements has at least one byte.
func (c *takeoverCodec) length(n int) int {
	x := uint64(n) //nolint:gosec // a length
	if c.number(&x); c.reads && x > uint64(c.rest()) {
		c.fail(errForm)
	}
	if c.err != nil {
		return 0
	}
	return int(x) //nolint:gosec // at most what is left
}

func (c *takeoverCodec) bytes(b *[]byte) {
	n := c.length(len(*b))
	if c.in != nil && n > record.MaxFrame { // no authority and no name of a frame has that much, so it is no reason to ask for the memory
		c.fail(fmt.Errorf("%w: a run of %d bytes", errForm, n))
		return
	}
	if c.reads {
		*b = make([]byte, n)
	}
	c.fixed(*b)
}

func (c *takeoverCodec) text(s *string) {
	if c.in != nil {
		n, err := io.CopyN(io.Discard, c.in, int64(c.length(0)))
		if c.left -= n; err != nil {
			c.fail(fmt.Errorf("%w: %w", errForm, err))
		}
		return
	}
	b := []byte(*s)
	if c.bytes(&b); c.reads {
		*s = string(b)
	}
}

// there is whether a pointer is set.
func (c *takeoverCodec) there(set bool) bool {
	b := [1]byte{}
	if set {
		b[0] = 1
	}
	if c.fixed(b[:]); b[0] > 1 {
		c.fail(errForm)
	}
	return c.err == nil && b[0] == 1
}

func each[T any](c *takeoverCodec, list *[]T, one func(*T)) {
	n := c.length(len(*list))
	if c.reads {
		*list = nil // it grows by what is really there
	}
	for i := 0; i < n && c.err == nil; i++ {
		if c.drops {
			one(new(T))
			continue
		}
		if c.reads {
			*list = append(*list, *new(T))
		}
		one(&(*list)[i])
	}
}

// with is a value that has its own encoding.
func with[T any](c *takeoverCodec, x *T, encode func(T) ([]byte, error), decode func([]byte) (T, error)) {
	var b []byte
	var err error
	if !c.reads {
		if b, err = encode(*x); err != nil {
			c.fail(err)
			return
		}
	}
	if c.bytes(&b); c.reads && c.err == nil {
		if *x, err = decode(b); err != nil {
			c.fail(fmt.Errorf("%w: %w", errForm, err))
		}
	}
}

func (c *takeoverCodec) takeover(t *origintxn.Takeover) {
	c.authority(&t.Successor)
	each(c, &t.Predecessors, c.authority)
	c.fixed(t.Baseline[:])
	c.fixed(t.Start[:])
	if c.in != nil {
		c.drops = true
		c.drop(t, origintxn.Takeover{})
	}
	each(c, &t.Journals, func(j *origintxn.Journal) {
		c.fixed(j.Node[:])
		if c.in != nil {
			check := t.FrameCheck()
			c.scans(func(raw []byte) error {
				if err := check(raw); err != nil || c.each == nil {
					return err
				}
				return c.each(raw)
			})
			return
		}
		each(c, &j.Frames, c.frame)
	})
	each(c, &t.Equivalents, func(e *origintxn.Equivalent) {
		if c.in != nil {
			c.scansEquivalent(e)
			c.drop(t, origintxn.Takeover{Equivalents: []origintxn.Equivalent{*e}})
			return
		}
		with(c, e, encode, decode)
	})
	each(c, &t.Gone, c.launch)
	each(c, &t.Witnesses, func(w *origintxn.Witness) {
		if c.in != nil {
			c.scansWitness(w)
			c.drop(t, origintxn.Takeover{Witnesses: []origintxn.Witness{*w}})
			return
		}
		c.fixed(w.Authority[:])
		c.disk(&w.Disk)
		each(c, &w.Ledger, c.frame)
	})
	each(c, &t.Lost, func(h *record.Hash) {
		if c.fixed(h[:]); c.in != nil {
			c.drop(t, origintxn.Takeover{Lost: []record.Hash{*h}})
		}
	})
	if !c.partners && !c.thirds {
		return
	}
	n := 0
	each(c, &t.LostPartners, func(h *record.Hash) {
		n++
		if c.fixed(h[:]); c.in != nil {
			c.drop(t, origintxn.Takeover{LostPartners: []record.Hash{*h}})
		}
	})
	if c.partners {
		if c.err == nil && n == 0 {
			c.fail(errForm) // version 2 is the one encoding of that
		}
		return
	}
	n = 0
	each(c, &t.LostThirds, func(h *record.Hash) {
		n++
		if c.fixed(h[:]); c.in != nil {
			c.drop(t, origintxn.Takeover{LostThirds: []record.Hash{*h}})
		}
	})
	if c.err == nil && n == 0 {
		c.fail(errForm) // the versions before are the one encoding of that
	}
}

func (c *takeoverCodec) authority(a *record.NormalAuthority) {
	with(c, a, record.EncodeNormalAuthority, record.DecodeNormalAuthority)
}

func (c *takeoverCodec) frame(raw *[]byte) {
	if c.bytes(raw); c.err == nil && (len(*raw) == 0 || len(*raw) > record.MaxFrame) {
		c.fail(fmt.Errorf("a frame of %d bytes", len(*raw)))
	}
}

func (c *takeoverCodec) launch(l *record.Launch) {
	c.fixed(l.Node[:])
	c.fixed(l.Incarnation[:])
}

func (c *takeoverCodec) stream(s *record.OriginStream) {
	c.fixed(s.Cluster[:])
	c.fixed(s.Volume[:])
	c.fixed(s.Generation[:])
	c.fixed(s.Configuration[:])
	c.number(&s.Epoch)
	c.fixed(s.Origin[:])
	c.fixed(s.Journal[:])
}

func (c *takeoverCodec) ref(r *record.NormalRef) {
	with(c, r, record.EncodeNormalRef, record.DecodeNormalRef)
}

func (c *takeoverCodec) disk(d *selection.Disk) {
	c.fixed(d.Node[:])
	c.text(&d.Unread)
	c.text(&d.Mark)
	each(c, &d.Ends, func(e *selection.End) {
		c.stream(&e.Stream)
		c.number(&e.First)
		c.number(&e.Through)
		c.frames(&e.Frames)
	})
	each(c, &d.Statements, func(s *selection.Statement) {
		c.stream(&s.Stream)
		c.number(&s.Through)
		if set := c.there(s.Frame != nil); set {
			if c.reads {
				s.Frame = &record.NormalRef{}
			}
			c.ref(s.Frame)
		}
	})
	c.number(&d.Selected)
}

func (c *takeoverCodec) frames(m *map[uint64]record.NormalRef) {
	numbers := slices.Sorted(maps.Keys(*m))
	from := *m
	if c.reads {
		*m = map[uint64]record.NormalRef{}
	}
	last, first := uint64(0), true
	each(c, &numbers, func(n *uint64) {
		c.number(n)
		ref := from[*n]
		c.ref(&ref)
		if !c.reads || c.err != nil {
			return
		}
		if !first && *n <= last {
			c.fail(errForm)
		}
		if last, first = *n, false; !c.drops {
			(*m)[*n] = ref
		}
	})
}

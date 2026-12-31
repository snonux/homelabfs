package keepstore

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNotKept says that a start which was named is not in the store.
var ErrNotKept = errors.New("this start is not kept here")

// agreedMagic begins the file that notes an agreed start, version 1. The start's digest follows.
const agreedMagic = "HFSAGRE\x01"

// KeptStart names a start that is kept.
type KeptStart struct {
	Authority   record.Hash
	Serial      uint64
	Predecessor record.Hash // zero: the first baseline
	Digest      record.Hash
	sources     []record.SourceCut
}

// At is the last frame of stream that the start covers, or nil.
func (k KeptStart) At(stream record.OriginStream) *record.NormalRef {
	for _, c := range k.sources {
		if c.Stream == stream {
			return c.Last
		}
	}
	return nil
}

// Sources are the source cuts of the start.
func (k KeptStart) Sources() []record.SourceCut { return slices.Clone(k.sources) }

func (k keptStart) named() KeptStart {
	out := KeptStart{Authority: k.line[len(k.line)-1], Serial: k.serial, Digest: k.digest, sources: k.sources}
	if k.predecessor != nil {
		out.Predecessor = *k.predecessor
	}
	return out
}

// Agree notes durably that every node which may lead a recovery keeps the start digest, each from its
// own proof. Only the A of an authority finds that out, by the answers of all; every other node
// takes it from A. The start has to be kept here (ErrNotKept). One that lies before the last agreed one changes
// nothing: a new A may know less than this node.
//
// A start that is kept and not agreed is one node's word. Nothing may be trimmed for it.
func (s *Starts) Agree(ctx context.Context, digest record.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	i := s.at(digest)
	if i < 0 {
		return fmt.Errorf("keepstore: start %x: %w", digest[:4], ErrNotKept)
	}
	if i <= s.last {
		return nil
	}
	s.agreed.mu.Lock()
	defer s.agreed.mu.Unlock()
	if s.agreed.err != nil {
		return s.agreed.err
	}
	if err := s.agreed.put(ctx, [][]byte{slices.Concat([]byte(agreedMagic), digest[:])}); err != nil {
		return err
	}
	s.last, s.noted = i, append(s.noted, digest)
	return nil
}

// Agreed is the last start that was noted by Agree, and false if there is none.
func (s *Starts) Agreed() (KeptStart, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil || s.last < 0 {
		return KeptStart{}, false
	}
	return s.kept[s.last].named(), true
}

// AgreedOf is Agreed for one authority. A store that cannot be used is no empty one here.
func (s *Starts) AgreedOf(authority record.Hash) (KeptStart, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil || s.last < 0 {
		return KeptStart{}, false, s.err
	}
	at := s.kept[s.last].named()
	return at, at.Authority == authority, nil
}

// Last is the last start that is kept, agreed or not, and false if there is none.
func (s *Starts) Last() (KeptStart, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil || len(s.kept) == 0 {
		return KeptStart{}, false
	}
	return s.kept[len(s.kept)-1].named(), true
}

// Kept is the start with this digest, whether this node knows that all agree on it or not.
func (s *Starts) Kept(digest record.Hash) (KeptStart, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.at(digest)
	if i < 0 || s.err != nil {
		return KeptStart{}, false, s.err
	}
	return s.kept[i].named(), true, nil
}

// KeptIn are the starts inside authority that are kept, agreed or not, oldest first. A store that cannot be used is no empty one here.
func (s *Starts) KeptIn(authority record.Hash) ([]KeptStart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	var out []KeptStart
	for _, k := range s.kept {
		if k.line[len(k.line)-1] == authority {
			out = append(out, k.named())
		}
	}
	return out, nil
}

// HalfFull is whether the store has half of the starts or bytes that it takes, or cannot be used.
func (s *Starts) HalfFull() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err != nil || len(s.names) >= s.limits.Records/2 || s.bytes >= s.limits.Bytes/2
}

func (s *Starts) at(digest record.Hash) int {
	return slices.IndexFunc(s.kept, func(k keptStart) bool { return k.digest == digest })
}

// reagree takes one note at the opening. A start that all nodes agreed on and that is not there any more is a loss,
// and never an earlier state: it was durable before its note.
func (s *Starts) reagree(raw []byte) error {
	var digest record.Hash
	if len(raw) != len(agreedMagic)+len(digest) || string(raw[:len(agreedMagic)]) != agreedMagic {
		return errForm
	}
	copy(digest[:], raw[len(agreedMagic):])
	i := s.at(digest)
	if i < 0 {
		return fmt.Errorf("every node agreed on start %x: %w", digest[:4], ErrNotKept)
	}
	if i <= s.last {
		return fmt.Errorf("the note of start %x comes behind that of a later one", digest[:4])
	}
	s.last, s.noted = i, append(s.noted, digest)
	return nil
}

// Close gives the directories back. Every other call fails from then on.
func (s *Starts) Close() error {
	return errors.Join(s.agreed.Close(), s.files.Close())
}

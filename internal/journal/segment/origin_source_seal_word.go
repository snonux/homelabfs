package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// What a seal in a copy says of the frame behind it (task ad5, finding 14 of docs/reviews/REVIEW-ad5-t15.md). No node sends a
// seal. The receiver writes its own, and only with the next frame in its hand (rollIfFull), or in the install of a checkpoint that
// covers that frame (InstallResync). So the origin had that frame. The seal does not say of what kind it is.
//
// In the journal of its own node a seal says nothing: it is synced before the frame behind it, and a crash can come between them.

// Where a seal has its number and its last frame (originSeal.encode).
const (
	sealIndexAt = 16
	sealLastAt  = 32
	sealLastTo  = 40
)

// SealedFor is the frame for which the last instance of a copy was sealed, if the copy ends there. It waits for a running append no
// longer than ctx.
func (s *OriginSource) SealedFor(ctx context.Context) (next uint64, ok bool, err error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return 0, false, err
	}
	defer s.mu.Unlock()
	return s.next, len(s.sealed) > 0 && s.next == s.openFirst, nil
}

// SealAside is the same for the beginning of a seal that an open of the copy set aside: name is its file, and begins are its bytes.
// ok is false for a file of another kind, for a frame that the copy has since, and if nobody can tell which frame it is. That is
// so for a seal too short to name its last frame unless the copy still ends where it was due. copied is nil if there is no copy, and
// renumbered says that the copy was begun anew once, so that the number of the seal may be of another instance by now.
func SealAside(ctx context.Context, name string, begins []byte, copied *OriginSource, renumbered bool) (next uint64, ok bool, err error) {
	number, rest, _ := strings.Cut(name, ".")
	index, seal := SealNumber(number + ".seal")
	sum, partial := strings.CutSuffix(rest, ".partial")
	if !seal || !partial {
		return 0, false, nil
	}
	if sum != fmt.Sprintf("%x", sha256.Sum256(begins)) || !beginsSeal(begins, index) {
		return 0, false, fmt.Errorf("the beginning of a seal in %s is not what was set aside: %w", name, ErrCorrupt)
	}
	if len(begins) < sealLastTo {
		if copied == nil || renumbered {
			return 0, false, nil
		}
		return copied.dueSeal(ctx, index, begins)
	}
	next = binary.BigEndian.Uint64(begins[sealLastAt:]) + 1
	if copied == nil {
		return next, true, nil
	}
	end, err := copied.NextWithin(ctx)
	return next, err == nil && end <= next, err
}

// beginsSeal checks what is known of every seal with that number.
func beginsSeal(data []byte, index uint64) bool {
	head := originSeal{index: index}.encode()[:sealIndexAt+8]
	n := min(len(data), len(head))
	return len(data) < originSealSize && bytes.Equal(data[:n], head[:n]) &&
		(len(data) < sealLastTo || binary.BigEndian.Uint64(data[sealLastAt:]) < math.MaxInt64)
}

// dueSeal says whether s ends at a full instance with that number whose seal has these first bytes, and what the next frame is.
func (s *OriginSource) dueSeal(ctx context.Context, index uint64, begins []byte) (next uint64, ok bool, err error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return 0, false, err
	}
	defer s.mu.Unlock()
	seal := s.openSeal()
	due := s.next != s.openFirst && !s.fitsOpen(record.MaxFrame)
	return s.next, due && seal.index == index && bytes.HasPrefix(seal.encode(), begins), nil
}

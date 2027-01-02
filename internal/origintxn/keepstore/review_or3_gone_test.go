package keepstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Evidence that names a start, whole and with its sum, but without that start. Take refuses it. Does Handed?
func TestRvHandedWithoutTheStart(t *testing.T) {
	all, two := longChain(t), hashOf(t, authority(2))
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	a.keeps(t, from(t, 2, all[2]))
	raw := a.give(t, 2)
	n := int(binary.BigEndian.Uint64(raw[len(handoverMagic):]))
	bad := append(bytes.Clone(raw[:len(handoverMagic)+8+n]), make([]byte, 8)...)
	sum := sha256.Sum256(bad)
	bad = append(bad, sum[:]...)
	b := newKeeper(t, disk(t, 2, vfs.Lose))
	if err := Take(t.Context(), bytes.NewReader(bad), two, b.takeovers, b.starts); !errors.Is(err, ErrHandover) {
		t.Fatalf("Take: %v", err)
	}
	if _, _, err := Handed(t.Context(), bad, two); !errors.Is(err, ErrHandover) {
		t.Errorf("Handed: %v", err)
	}
}

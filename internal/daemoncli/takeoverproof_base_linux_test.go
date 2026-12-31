//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// B and C have what the successor begins with on their disks before they serve it, and one that lost it since I3 and cannot write it does not serve.
func TestProofBaseBeforeANodeServes(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	base := func(m int) string {
		return p.configs[m].AllOriginAuthority + ".base-" + hex.EncodeToString(x.asks[m].Hash[:])
	}
	if err := errors.Join(os.Remove(base(2)), os.MkdirAll(filepath.Join(base(2), "in the way"), 0o700)); err != nil { // it is there since I3
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), proofPatience)
	defer cancel()
	_, err := x.server(2).ServeSuccessor(ctx, x.asks[2])
	for errors.Is(err, normalnode.ErrServeWaits) {
		time.Sleep(20 * time.Millisecond)
		_, err = x.server(2).ServeSuccessor(ctx, x.asks[2])
	}
	if _, hash, ok := p.serves[2].node.Replication().InstalledAuthority(); err == nil || ctx.Err() != nil || ok && hash == x.asks[2].Hash {
		t.Fatalf("C without a base on its disk: %v, serves %t", err, ok)
	}
	t.Log(err)
	if err := os.RemoveAll(base(2)); err != nil {
		t.Fatal(err)
	}
	x.serves(2)
	x.serves(1)
	b, errB := os.ReadFile(base(1))
	c, errC := os.ReadFile(base(2))
	if errB != nil || errC != nil || len(b) == 0 || !bytes.Equal(b, c) {
		t.Errorf("B has %d bytes (%v), C %d (%v)", len(b), errB, len(c), errC)
	}
	x.awaitsPair()
	x.goesOn()
}

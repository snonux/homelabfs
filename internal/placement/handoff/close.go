package handoff

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/recovery/fence"
)

var (
	// ErrNotClosed reports a close set with an unclosed domain.
	ErrNotClosed = errors.New("handoff: close set incomplete")
	// ErrFenced reports a domain closed by a fence attestation: a handoff
	// stops no VM and revokes no healthy origin.
	ErrFenced = errors.New("handoff: domain closed by a fence, not cooperatively")
)

// NoFence is the handoff's fence.Verifier: it refuses every attestation, so
// in phase 2 only a cooperative CLOSED(P) closes a domain.
type NoFence struct{}

// Verify implements fence.Verifier.
func (NoFence) Verify(fence.Attestation) error {
	return errors.New("handoff: a cooperative handoff accepts no fence attestation")
}

// CooperativeClose returns phase 2's close evidence from the RC08 close
// machine: the FENCE_COMPLETED records in ordinal order (domain, promise
// digest, issued frontier), once every inventory domain of the predecessor
// closed cooperatively. An incomplete set is ErrNotClosed, a fenced domain
// ErrFenced. Mounted view domains cannot close cooperatively until G-08
// (fence.ErrG08), so a closure with one cannot hand off yet.
func CooperativeClose(c *fence.Closer) ([]byte, error) {
	st := c.Status()
	if !st.Complete {
		return nil, fmt.Errorf("%w: %d waiting", ErrNotClosed, len(st.Waiting))
	}
	var b []byte
	for _, r := range c.Completions() {
		if r.Method != fence.Cooperative {
			return nil, fmt.Errorf("%w: %s", ErrFenced, r.Domain)
		}
		p := sha256.Sum256(r.Promise)
		b = append(b, byte(r.Domain.Kind))
		b = appendLaunch(b, r.Domain.Launch)
		b = append(b, r.Domain.View[:]...)
		b = append(b, r.Domain.Predecessor[:]...)
		b = append(b, p[:]...)
		b = binary.BigEndian.AppendUint64(b, r.Frontier)
		b = binary.BigEndian.AppendUint64(b, r.Ordinal)
	}
	return b, nil
}

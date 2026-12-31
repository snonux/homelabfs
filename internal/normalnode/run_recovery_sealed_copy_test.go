package normalnode

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// sealOf is the seal of the instance index of a journal, which has these frames from first on.
func sealOf(index, first int, frames [][]byte) []byte {
	all := slices.Concat(frames...)
	out := append([]byte("HFSNSEAL"), 0, 0, 0, 1, 0, 0, 0, 0)
	for _, n := range []int{index, first, first + len(frames) - 1, len(all)} {
		out = binary.BigEndian.AppendUint64(out, uint64(n)) //nolint:gosec // a length
	}
	sum := sha256.Sum256(all)
	return append(out, sum[:]...)
}

// A copy that ends in a seal, or in the beginning of one, or behind one that was set aside, says that its origin had the next frame: the receiver
// seals only with that in its hand. A recovery wants it on the disk of the origin. If that is in an older state, the recovery waits, and does
// not give the history without that frame.
func TestASealInACopyShowsWhatItsOriginHad(t *testing.T) {
	w := newCutWorld(t, 697, vfs.Lose)
	w.serve()
	w.more()
	w.rounds()
	of := w.svc[roleA].current().own.Stream()
	last := w.svc[roleC].current().receiver.Status(of).Through
	w.aside(roleC)
	w.more() // C has nothing of it
	w.stop2()
	w.cut(true)
	_, whole := w.recovered()
	var frames [][]byte
	index := (last - 1) / 4 // an instance has four frames here
	for n := index*4 + 1; n <= last; n++ {
		frames = append(frames, w.was[roleC][copyFrame(of, n)])
	}
	seal, dir := sealOf(int(index), int(index*4+1), frames), copyDirectory(of)
	name := fmt.Sprintf("x%020d", index)
	aside := func(n int) func(*vfs.Simulator) {
		return func(d *vfs.Simulator) {
			putFile(t, d, fmt.Sprintf("%s%s/%s.%x.partial", replicaAside, strings.TrimPrefix(dir, "replica-v3/"), name, sha256.Sum256(seal[:n])), seal[:n])
		}
	}
	for _, x := range []struct {
		what string
		do   func(*vfs.Simulator)
		says bool
	}{
		{"no seal", func(*vfs.Simulator) {}, false},
		{"a seal", func(d *vfs.Simulator) { putFile(t, d, dir+"/"+name+".seal", seal) }, true},
		{"half a seal", func(d *vfs.Simulator) { putFile(t, d, dir+"/"+name+".seal", seal[:len(seal)/2]) }, true},
		{"half a seal, set aside", aside(len(seal) / 2), true},
	} {
		for _, older := range []bool{false, true} {
			o := w.left(x.what, 1, vfs.Keep)
			x.do(o.disks[roleC])
			if older {
				w.older(o.disks[roleA], of, last)
				w.olderIn(o.disks[roleB], dir, last)
			}
			got, err := w.recoveredFrom(o)
			waits := err != nil && strings.Contains(err.Error(), fmt.Sprintf("the beginning of frame %d of journal", last+1))
			if waits != (x.says && older) || !older && err != nil {
				t.Errorf("%s, A in an older state %v: %v", x.what, older, err)
			}
			if !older && err == nil {
				sameHistory(t, x.what, got, whole)
			}
		}
	}
	// A seal that does not fit its frames is damage.
	o := w.left("another seal", 1, vfs.Keep)
	seal[len(seal)-1] ^= 1
	putFile(t, o.disks[roleC], dir+"/"+name+".seal", seal)
	if _, err := w.recoveredFrom(o); err == nil || !strings.Contains(err.Error(), "whether it ends in a seal is not known") {
		t.Errorf("a damaged seal: %v", err)
	}
}

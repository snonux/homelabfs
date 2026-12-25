package participant

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of T6 slice 6a. One answer, damaged in every bit, cut at every length, with a byte more,
// under the name of every other step, of another node and another attempt: an authority that it did
// not name is held as well, by a look and by the store, and a look never says "stopped" for sure.
func TestReviewT66aEveryDamage(t *testing.T) {
	mine, never := hashOf(t, authority(0x20)), record.Hash{7}
	good := newDisk(t, 1, vfs.Lose)
	raw, err := openStore(t, good).put(t.Context(), gateAnswer(t, 9))
	if err != nil {
		t.Fatal(err)
	}
	dir := answerDir()
	name := fileName(StepGate)
	n := 0
	check := func(what, file string, b []byte) {
		t.Helper()
		n++
		disk := newDisk(t, 1, vfs.Lose)
		plant(t, disk, dir+"/"+file, b)
		for _, a := range []record.Hash{mine, never} {
			if err := look(t, disk, a); err == nil || errors.Is(err, ErrGatesStopped) {
				t.Fatalf("%s: a look says %v", what, err)
			}
		}
		if n%97 != 0 {
			return
		}
		s, err := OpenStore(t.Context(), disk, cluster, id(nodeC))
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if s.Held(mine) == nil || s.Held(never) == nil {
			t.Fatalf("%s: the store holds nothing", what)
		}
		_ = s.Close()
	}
	for i := range raw {
		for bit := range 8 {
			b := append([]byte(nil), raw...)
			b[i] ^= 1 << bit
			check("a changed bit", name, b)
		}
		check("cut", name, raw[:i])
	}
	check("a byte more", name, append(append([]byte(nil), raw...), 0))
	for _, step := range []uint16{StepPreserve, StepPromise, StepRights, 1, 18, 21, 49, 97, 65535} {
		check("under another step", fileName(step), raw)
	}
	t.Logf("%d damaged answers of %d bytes", n, len(raw))

	disk := newDisk(t, 1, vfs.Lose)
	plant(t, disk, dir+"/"+name, raw)
	if g, err := Look(t.Context(), disk, cluster, id(nodeA)); err != nil || g.Held(never) == nil {
		t.Fatalf("the answer of another node: %v", err)
	}
	if err := look(t, disk, mine); !errors.Is(err, ErrGatesStopped) {
		t.Fatalf("the control: %v", err)
	}
}

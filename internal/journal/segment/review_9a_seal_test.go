package segment

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// roll9a are the limits of a daemon with transactions, with a Roll that a test reaches: the instance has the hard maximum, and is left after
// two frames.
func roll9a(t *testing.T) OriginLimits {
	return OriginLimits{Roll: 2*int64(len(originFrame(t, 2))) + 10}
}

// A kill or a power cut within the write of the seal of an instance that was left early. Before, each seal was of a full instance, and its
// beginning was set aside. The journal and the copy have every whole frame here too.
func TestReview9aACutWithinAnEarlySeal(t *testing.T) {
	for _, size := range []int{0, 1, 16, 40, 60, originSealSize - 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			sim := keepAll(t)
			stream := originFixture().Stream
			mkdirOrigin(t, sim, stream)
			s, err := OpenRollingOriginSource(t.Context(), sim, stream, roll9a(t))
			if err != nil {
				t.Fatal(err)
			}
			appendOrigin(t, s, 1, 4) // two instances of two frames; the next frame seals the second
			if in := s.Instances(); len(in) != 2 || in[1].First != 3 || in[1].Sealed {
				t.Fatalf("%+v", in)
			}
			writeRaw(t, sim, OriginDirectory(stream)+"/"+originSealName(1), s.openSeal().encode()[:size])
			if end, err := FindOwnCutEnd(t.Context(), sim, stream, roll9a(t)); err != nil || end == nil {
				t.Errorf("the own journal: %+v, %v", end, err)
			}
			if again, end, err := OpenCutCopy(t.Context(), sim, stream, roll9a(t), nil); err != nil || end == nil || again.Next() != 5 {
				t.Errorf("the copy: %+v, %v", end, err)
			}
		})
	}
}

// The same by a power cut that tears what was not synced, with the limits of before and with Roll.
func TestReview9aAPowerCutAtAnEarlySeal(t *testing.T) {
	two := int64(2*len(originFrame(t, 2)) + 10)
	for name, limits := range map[string]OriginLimits{"full": {Instance: Limits{Bytes: two}}, "early": {Roll: two}} {
		opened, refused := 0, 0
		var why error
		for seed := range uint64(40) {
			sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep})
			if err != nil {
				t.Fatal(err)
			}
			stream := originFixture().Stream
			mkdirOrigin(t, sim, stream)
			s, err := OpenRollingOriginSource(t.Context(), sim, stream, limits)
			if err != nil {
				t.Fatal(err)
			}
			appendOrigin(t, s, 1, 4)
			f, err := sim.Open(t.Context(), OriginDirectory(stream)+"/"+originSealName(1), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(t.Context(), s.openSeal().encode(), 0); err != nil {
				t.Fatal(err)
			}
			sim.Crash()
			if _, _, err := OpenCutCopy(t.Context(), sim, stream, limits, nil); err != nil {
				refused, why = refused+1, err
			} else {
				opened++
			}
		}
		t.Logf("%s: %d open, %d do not: %v", name, opened, refused, why)
		if name == "full" && opened == 0 {
			t.Error("the control does not open either")
		}
		if name == "early" && opened == 0 {
			t.Error("no copy opens again")
		}
	}
}

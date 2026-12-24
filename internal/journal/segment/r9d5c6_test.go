package segment

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of 9d5-6c5b-6: two words about a copy that was resynced at 10 after its frame 4. A
// cut end is set aside only if each word is in the copy, before the cut. A resync keeps the
// frames below its base, so a word about one of them holds; one about a frame that the resync
// passed over does not. A refusal changes nothing: the copy opens with a word that holds.
func TestR9d5C6TwoWordsAroundTheBase(t *testing.T) {
	const cutFrame, cutSeal = 12, 13
	for _, end := range []uint64{cutFrame, cutSeal} {
		for name, c := range map[string]struct {
			words []uint64
			good  bool
		}{
			"none":                              {nil, true},
			"both in the copy":                  {[]uint64{10, 11}, true},
			"the same twice":                    {[]uint64{11, 11}, true},
			"one is kept below the base":        {[]uint64{11, 4}, true},
			"the first was never there":         {[]uint64{7, 11}, false},
			"the second was never there":        {[]uint64{11, 7}, false},
			"the first is the cut or behind it": {[]uint64{end, 10}, false},
			"the second is behind the cut":      {[]uint64{10, end + 1}, false},
		} {
			f := newAnchorFixture(t)
			s := f.mustOpen(t)
			f.append(t, s, 1, 4)
			if _, err := s.InstallResync(f.ctx, f.install(9, nil)); err != nil {
				t.Fatal(err)
			}
			s = f.mustOpen(t)
			f.append(t, s, 10, end-1)
			f.frames[7], f.frames[end], f.frames[end+1] = originFrame(t, 7), originFrame(t, end), originFrame(t, end+1)
			if end == cutFrame {
				f.write(t, originName(end), f.frames[end][:180])
			} else { // the seal of frames 10 to 12
				f.write(t, originSealName(2), s.openSeal().encode()[:30])
			}
			open := func(words []uint64) (*OriginSource, *CutEnd, error) {
				return OpenCutCopy(f.ctx, f.sim, f.stream, f.limit, func(context.Context) (refs []record.NormalRef, err error) {
					for _, n := range words {
						refs = append(refs, f.ref(t, n))
					}
					return refs, nil
				})
			}
			got, cut, err := open(c.words)
			if !c.good {
				if err == nil {
					t.Errorf("cut at %d, %s: set aside %+v", end, name, cut)
					continue
				}
				t.Logf("cut at %d, %s: %v", end, name, err)
				if got, cut, err = open([]uint64{10}); err != nil {
					t.Errorf("cut at %d, %s, then a word that holds: %v", end, name, err)
					continue
				}
			}
			if err != nil || cut == nil || cut.Seal != (end == cutSeal) {
				t.Errorf("cut at %d, %s: %+v %v", end, name, cut, err)
				continue
			}
			f.append(t, got, end, end+1)
			f.sim.Crash()
			f.mustOpen(t)
		}
	}
}

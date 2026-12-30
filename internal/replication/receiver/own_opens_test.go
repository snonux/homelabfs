package receiver

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Config.Opens: a flush writes the first frame of the own journal, once in the life of a launch, though no copy is there. Without it, or
// without room or permission, it writes nothing.
func TestAFlushOpensTheOwnJournal(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"opens":          func(c *Config) { c.Opens = true },
		"":               func(*Config) {},
		"no room":        func(c *Config) { c.Opens, c.OwnRoom = true, func(bool) bool { return false } },
		"not permitted!": func(c *Config) { c.Opens, c.Permitted = true, func() bool { return false } },
	} {
		l := newLab(t, segment.OriginLimits{})
		cfg := l.rcv.cfg
		set(&cfg)
		r, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		l.rcv = r
		for range 2 {
			if err := r.Flush(t.Context()); (err != nil) != (name == "not permitted!") {
				t.Errorf("%q: %v", name, err)
			}
		}
		kinds := slices.Collect(func(yield func(bool) bool) {
			for _, f := range l.ownFrames() {
				_, open := f.Payload.(record.OriginOpen)
				if !yield(open) {
					return
				}
			}
		})
		if want := name == "opens"; len(kinds) > 1 || (len(kinds) == 1 && kinds[0]) != want {
			t.Errorf("%q: the frames are the open of a journal: %v", name, kinds)
		}
	}
}

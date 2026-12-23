package powercut

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
)

// Op is one command of the script. Only its mutating part changes a name or a
// byte; the lookups, opens and releases around it do not.
type Op struct {
	Kind string // create, write, truncate, rename, unlink, reap
	Name string
	To   string // rename
	Off  int64  // write
	Data []byte // write
	Size int64  // truncate
}

// applyTo changes the model as an acknowledged o does.
func (o Op) applyTo(m map[string][]byte) {
	b := m[o.Name]
	grow := func(end int64) {
		if end > int64(len(b)) {
			b = append(b, make([]byte, end-int64(len(b)))...)
		}
	}
	switch o.Kind {
	case "create":
		m[o.Name] = []byte{}
	case "write":
		grow(o.Off + int64(len(o.Data)))
		copy(b[o.Off:], o.Data)
		m[o.Name] = b
	case "truncate":
		grow(o.Size)
		m[o.Name] = b[:o.Size:o.Size]
	case "unlink", "reap":
		delete(m, o.Name)
	case "rename":
		m[o.To] = b
		delete(m, o.Name)
	}
}

// Script is an endless seeded sequence of commands that all succeed on a fresh
// volume. The same seed gives the same commands, so the state after k of them
// is known without any record of what was written.
type Script struct {
	rng   *rand.Rand
	model map[string][]byte
	next  int
	fills bool
}

// NewFill starts the script that fills a dataset: one file, then 64 KiB
// writes to random blocks of its 4 MiB. Each is one long journal frame.
func NewFill(seed uint64) *Script {
	s := NewScript(seed)
	s.fills = true
	return s
}

func (s *Script) nextFill() Op {
	const name, block, blocks = "full", 64 << 10, 64
	if len(s.model) == 0 {
		return Op{Kind: "create", Name: name}
	}
	// The next block at the end, or one that exists: no write leaves a gap.
	at := s.rng.IntN(min(len(s.model[name])/block+1, blocks))
	o := Op{Kind: "write", Name: name, Off: int64(at) * block, Data: make([]byte, block)}
	fill(s.rng, o.Data)
	return o
}

// NewScript starts the script of a seed.
func NewScript(seed uint64) *Script {
	return &Script{rng: rand.New(rand.NewPCG(seed, 0xc55)), model: map[string][]byte{}}
}

// Model is the state after the commands so far. The caller must not change it.
func (s *Script) Model() map[string][]byte { return s.model }

// maxFile keeps files, and so the state that is read back, small: a write
// starts below it.
const maxFile = 64 << 10

// Next returns the next command and applies it to the model. Writes straddle
// block and group borders; renames and unlinks keep at most eight files; a
// reap unlinks a file that is held open.
func (s *Script) Next() Op {
	o := s.choose()
	o.applyTo(s.model)
	return o
}

func (s *Script) choose() Op {
	if s.fills {
		return s.nextFill()
	}
	live := slices.Sorted(maps.Keys(s.model))
	fresh := func() string { s.next++; return fmt.Sprintf("f%06d", s.next) }
	pick := func() string { return live[s.rng.IntN(len(live))] }
	var o Op
	switch k := s.rng.IntN(100); {
	case len(live) < 2 || k < 15 && len(live) < 8:
		o = Op{Kind: "create", Name: fresh()}
	case k < 60:
		o = Op{Kind: "write", Name: pick(), Data: make([]byte, 1+s.rng.IntN(6000))}
		o.Off = int64(s.rng.IntN(min(len(s.model[o.Name]), maxFile) + 1))
		fill(s.rng, o.Data)
	case k < 75:
		o = Op{Kind: "truncate", Name: pick()}
		o.Size = int64(s.rng.IntN(min(len(s.model[o.Name]), maxFile) + 300))
	case k < 85:
		o = Op{Kind: "rename", Name: pick(), To: fresh()}
	case k < 93:
		o = Op{Kind: "unlink", Name: pick()}
	default:
		o = Op{Kind: "reap", Name: pick()}
	}
	return o
}

func fill(rng *rand.Rand, b []byte) {
	for i := 0; i < len(b); i += 8 {
		v := rng.Uint64()
		for k := i; k < min(i+8, len(b)); k++ {
			b[k] = byte(v)
			v >>= 8
		}
	}
}

// diff describes how got differs from want ("" when equal).
func diff(got, want map[string][]byte) string {
	var out []string
	for name, w := range want {
		switch g, ok := got[name]; {
		case !ok:
			out = append(out, name+" is missing")
		case !bytes.Equal(g, w):
			at := 0
			for at < min(len(g), len(w)) && g[at] == w[at] {
				at++
			}
			out = append(out, fmt.Sprintf("%s differs from byte %d (%d bytes, want %d)", name, at, len(g), len(w)))
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			out = append(out, name+" is there and should not be")
		}
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// FindState says after how many commands the new script s has the state got.
// logged commands were acknowledged, up to Window more may have run. An
// earlier state is a loss, no state at all is wrong (at -1).
func FindState(s *Script, logged int, got map[string][]byte) (at int, outcome, why string) {
	earlier := -1
	for n := 0; ; n++ {
		if n == logged {
			why = diff(got, s.model)
		}
		if n <= logged+Window && diff(got, s.model) == "" {
			if n >= logged {
				return n, OutcomeOK, ""
			}
			earlier = n
		}
		if n == logged+Window {
			break
		}
		s.Next()
	}
	if earlier >= 0 {
		return earlier, OutcomeLost, why
	}
	return -1, OutcomeWrong, why
}

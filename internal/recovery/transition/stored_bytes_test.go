package transition

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const promiseCode uint16 = 33 // C1

// sender is a Closer whose C1 and C2 send bytes that are stored first.
type sender struct {
	*fake
	stored []record.Hash
	err    error
}

func (s *sender) StoredBytes(_ context.Context, r Request) ([]record.Hash, error) {
	if r.Step.ID != "C1" && r.Step.ID != "C2" {
		return nil, nil
	}
	return s.stored, s.err
}

func (w *world) sender(c *Controller, stored ...record.Hash) *sender {
	s := &sender{fake: w.fake, stored: stored}
	c.cfg.Closer = s
	return s
}

// The INTENT of each instance has the digests of the bytes, and no other record has them.
func TestTheIntentNamesTheStoredBytes(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerSequencer)
	w.sender(c, record.Hash{1}, record.Hash{2})
	if _, err := c.Run(t.Context()); err != nil || c.Result() != Finished {
		t.Fatalf("%v %v", c.Result(), err)
	}
	want := []Evidence{{Class: ClassBytes, Digest: record.Hash{1}}, {Class: ClassBytes, Digest: record.Hash{2}}}
	n := 0
	for _, r := range w.log(t).Records() {
		sends := r.Type == TypeIntent && (r.Step == promiseCode || r.Step == promiseCode+1)
		has := slices.ContainsFunc(r.Evidence, func(e Evidence) bool { return e.Class == ClassBytes })
		if sends != has || sends && !slices.EqualFunc(r.Evidence, want, func(a, b Evidence) bool { return a.Class == b.Class && a.Digest == b.Digest }) {
			t.Fatalf("%+v", r)
		}
		if sends {
			n++
		}
	}
	if n != 4 {
		t.Fatalf("%d intents with bytes", n)
	}
}

func (w *world) log(t *testing.T) *Log {
	t.Helper()
	l, err := w.store.Load(t.Context(), testAttempt, launch1)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Bytes that are missing or other ones than the INTENT names are never sent: before the first
// INTENT, for a repeat, and for the next step that sends them. A restart does not change that.
func TestOtherBytesAreQuarantined(t *testing.T) {
	for name, x := range map[string]struct {
		crash string
		then  func(*sender)
		hold  string
		sends int
	}{
		"missing before the first":  {"C1.before-intent", func(s *sender) { s.err = ErrBytes }, "bytes:C1", 0},
		"missing for a repeat":      {"C1.after-intent", func(s *sender) { s.err = ErrBytes }, "bytes:C1", 0},
		"gone for a repeat":         {"C1.after-effect", func(s *sender) { s.stored = nil }, "bytes:C1", 1},
		"other for a repeat":        {"C1.after-effect", func(s *sender) { s.stored = []record.Hash{{9}} }, "bytes:C1", 1},
		"more for a repeat":         {"C1.after-effect", func(s *sender) { s.stored = []record.Hash{{1}, {2}} }, "bytes:C1", 1},
		"the same for a repeat":     {"C1.after-effect", func(*sender) {}, "", 3},
		"other for the next intent": {"C2.after-intent", func(s *sender) { s.stored = []record.Hash{{9}} }, "bytes:C2", 2},
	} {
		w := newWorld(t)
		c := w.begin(TriggerSequencer)
		w.sender(c, record.Hash{1})
		w.fail = x.crash
		if _, err := c.Run(t.Context()); !errors.Is(err, errCrash) {
			t.Fatal(name, err)
		}
		for range 2 {
			c = w.crash()
			x.then(w.sender(c, record.Hash{1}))
			st, err := c.Run(t.Context())
			if x.hold == "" && (err != nil || c.Result() != Finished) || x.hold != "" && st.WaitReason != "quarantined:"+x.hold {
				t.Fatalf("%s: %v %+v %v", name, c.Result(), st, err)
			}
			if x.hold == "" {
				break
			}
		}
		n := 0
		for _, id := range w.fake.order {
			if id == "C1" {
				n++
			}
		}
		if n != x.sends {
			t.Errorf("%s: C1 was sent %d times", name, n)
		}
	}
}

// An error that is none of the bytes writes nothing, and it is asked again.
func TestStoredBytesAreAskedAgain(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerSequencer)
	s := w.sender(c, record.Hash{1})
	s.err = errors.New("the disk")
	for range 40 {
		if _, err := c.Step(t.Context()); err != nil {
			break
		}
	}
	if n := countType(c.cfg.Log, TypeIntent, promiseCode); n != 0 || c.Result() != Active {
		t.Fatalf("%d intents", n)
	}
	s.err = nil
	if _, err := c.Run(t.Context()); err != nil || c.Result() != Finished {
		t.Fatalf("%v %v", c.Result(), err)
	}
}

// Digests of bytes belong to an INTENT of a step, and nothing else does.
func TestTheCodecKeepsBytesToTheIntent(t *testing.T) {
	_, c := goldenRecords()
	one := []Evidence{{Class: ClassBytes, Digest: record.Hash{1}}}
	for name, x := range map[string]struct {
		kind uint8
		step uint16
		ev   []Evidence
		ok   bool
	}{
		"an intent":               {TypeIntent, promiseCode, one, true},
		"with a locator":          {TypeIntent, promiseCode, []Evidence{{Class: ClassBytes, Locator: []byte{1}}}, false},
		"twice":                   {TypeIntent, promiseCode, append(one, one...), false},
		"another class":           {TypeIntent, promiseCode, []Evidence{{Class: ClassAuthority}}, false},
		"a completion":            {TypeComplete, promiseCode, one, false},
		"the intent for a volume": {TypeIntent, 0, one, false},
	} {
		r := c
		r.Type, r.Step, r.Evidence = x.kind, x.step, x.ev
		if x.step == 0 {
			r.Instance = nil
		}
		if _, err := Encode(r); (err == nil) != x.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

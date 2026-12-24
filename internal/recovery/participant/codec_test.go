package participant

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// raw assembles a body by hand, apart from the encoder under test.
type raw []byte

func (r raw) u8(v byte) raw    { return append(r, v) }
func (r raw) u16(v uint16) raw { return append(r, byte(v>>8), byte(v)) }
func (r raw) u32(v uint32) raw { return binary.BigEndian.AppendUint32(r, v) }
func (r raw) u64(v uint64) raw { return binary.BigEndian.AppendUint64(r, v) }
func (r raw) add(v []byte) raw { return append(r, v...) }
func (r raw) str(v []byte) raw { return r.u32(uint32(len(v))).add(v) }
func (r raw) id(v ...record.UUID) raw {
	for _, u := range v {
		r = append(r, u[:]...)
	}
	return r
}

func (r raw) frame(magic string) []byte {
	b := raw(magic).u16(1).u16(0).u32(0).u32(uint32(len(r)) + 28).u32(uint32(len(r))).add(r)
	return b.u32(crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli)))
}

// strict: the exact bytes decode to the value, and no other bytes decode to
// anything but a value of their own. Each byte is changed, with and without a
// CRC that fits again; every beginning and one byte more are refused.
func strict[T any](t *testing.T, value T, want []byte, enc func(T) ([]byte, error), dec func([]byte) (T, error)) {
	t.Helper()
	got, err := enc(value)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("encoded %v\n%x\nwant\n%x", err, got, want)
	}
	if v, err := dec(want); err != nil || !reflect.DeepEqual(v, value) {
		t.Fatalf("decoded %+v %v, want %+v", v, err, value)
	}
	for n := range want {
		if _, err := dec(want[:n]); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("cut to %d bytes: %v", n, err)
		}
	}
	if _, err := dec(append(bytes.Clone(want), 0)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("one byte more: %v", err)
	}
	for i := range want {
		for _, bit := range []byte{1, 0x80} {
			b := bytes.Clone(want)
			b[i] ^= bit
			if _, err := dec(b); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("byte %d changed: %v", i, err)
			}
			end := len(b) - 4
			binary.BigEndian.PutUint32(b[end:], crc32.Checksum(b[:end], castagnoli))
			if v, err := dec(b); err == nil && i < end && reflect.DeepEqual(v, value) {
				t.Fatalf("byte %d changed and the value is the same", i)
			}
		}
	}
}

func TestAnswerBytes(t *testing.T) {
	a := rightsAnswer(t)
	res := a.Results[0]
	last, _ := record.EncodeNormalRef(*res.Last)
	want := raw(nil).id(cluster, id(9)).u16(34).id(id(nodeC), id(nodeC), id(life1)).add(a.Request[:]).u32(1).
		add(res.Predecessor[:]).str(res.Promise).u8(1).u64(0).u64(0).u32(0).u8(0).u32(0).
		u32(1).u8(2).u64(41).u8(1).u32(1).add(last).frame("HFSNTPA\x00")
	strict(t, a, want, EncodeAnswer, DecodeAnswer)

	a.Key.Code = StepPreserve
	a.Results = []Result{{Predecessor: res.Predecessor, Outcome: Done, RAM: RAMLost, Frames: []record.NormalRef{ref(nodeC, 5), ref(nodeC, 6)}}}
	r5, _ := record.EncodeNormalRef(ref(nodeC, 5))
	r6, _ := record.EncodeNormalRef(ref(nodeC, 6))
	want = raw(nil).id(cluster, id(9)).u16(20).id(id(nodeC), id(nodeC), id(life1)).add(a.Request[:]).u32(1).
		add(res.Predecessor[:]).u32(0).u8(1).u64(0).u64(0).u32(0).u8(3).u32(2).add(r5).add(r6).u32(0).u8(0).u32(0).frame("HFSNTPA\x00")
	strict(t, a, want, EncodeAnswer, DecodeAnswer)
}

func TestAnswerRules(t *testing.T) {
	for name, change := range map[string]func(*Answer){
		"no attempt":          func(a *Answer) { a.Key.Attempt = record.UUID{} },
		"instance not node":   func(a *Answer) { a.Key.Instance = id(nodeB) },
		"other step":          func(a *Answer) { a.Key.Code = 35 },
		"no request":          func(a *Answer) { a.Request = record.Hash{} },
		"no result":           func(a *Answer) { a.Results = nil },
		"twice one":           func(a *Answer) { a.Results = append(a.Results, a.Results[0]) },
		"promise of another":  func(a *Answer) { a.Results[0].Predecessor[0] ^= 1 },
		"other attempt":       func(a *Answer) { a.Key.Attempt = id(8) },
		"no outcome":          func(a *Answer) { a.Results[0].Outcome = 0 },
		"done with a floor":   func(a *Answer) { a.Results[0].Epoch = 3 },
		"refused with rights": func(a *Answer) { a.Results[0].Outcome = Superseded },
		"conflict without any": func(a *Answer) {
			a.Results[0] = Result{Predecessor: a.Results[0].Predecessor, Promise: a.Results[0].Promise, Outcome: Conflict}
		},
		"closed no right":         func(a *Answer) { a.Results[0].Rights = nil },
		"a view":                  func(a *Answer) { a.Results[0].Rights[0].Kind = fence.View },
		"right twice":             func(a *Answer) { a.Results[0].Rights = append(a.Results[0].Rights, a.Results[0].Rights[0]) },
		"lost RAM at C2":          func(a *Answer) { a.Results[0].RAM = RAMLost },
		"no word on a last frame": func(a *Answer) { a.Results[0].LastState, a.Results[0].Last = 0, nil },
		"last frame missing":      func(a *Answer) { a.Results[0].Last = nil },
		"last frame with none":    func(a *Answer) { a.Results[0].LastState = NoLast },
		"unknown last state":      func(a *Answer) { a.Results[0].LastState = 3 },
		"last state at C1": func(a *Answer) {
			a.Key.Code = StepPromise
			a.Results[0].Rights, a.Results[0].Last, a.Results[0].LastState = nil, nil, NoLast
		},
		"frame of another": func(a *Answer) { r := ref(nodeB, 7); a.Results[0].Last = &r },
		"rights at C1":     func(a *Answer) { a.Key.Code = StepPromise },
		"promise at D3": func(a *Answer) {
			a.Key.Code = StepGate
			a.Results[0].Rights, a.Results[0].Last, a.Results[0].LastState = nil, nil, 0
		},
	} {
		a := rightsAnswer(t)
		change(&a)
		if _, err := EncodeAnswer(a); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// D4 and C2 always say what they found; what the asker reads is no guess from
// an empty list.
func TestAnswerSaysNothingThere(t *testing.T) {
	a := rightsAnswer(t)
	a.Results[0].Last, a.Results[0].LastState = nil, NoLast
	none, err := EncodeAnswer(a)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeAnswer(none); err != nil || got.Results[0].LastState != NoLast {
		t.Fatalf("C2 without a last frame: %+v, %v", got.Results, err)
	}
	f5, f6 := ref(nodeC, 5), ref(nodeC, 6)
	contradiction := f5
	contradiction.SHA256[0] ^= 1
	for _, c := range []struct {
		ram    RAM
		frames []record.NormalRef
		ok     bool
	}{{RAMFlushed, []record.NormalRef{f5, f6}, true}, {RAMEmpty, nil, true}, {RAMLost, nil, true}, {RAMLost, []record.NormalRef{f5}, true},
		{0, nil, false}, {0, []record.NormalRef{f5}, false}, {RAMFlushed, nil, false}, {RAMEmpty, []record.NormalRef{f5}, false}, {4, nil, false},
		{RAMFlushed, []record.NormalRef{f6, f5}, false}, {RAMFlushed, []record.NormalRef{f5, f5}, false}, {RAMLost, []record.NormalRef{f5, contradiction}, false}} {
		a := rightsAnswer(t)
		a.Key.Code = StepPreserve
		a.Results = []Result{{Predecessor: a.Results[0].Predecessor, Outcome: Done, RAM: c.ram, Frames: c.frames}}
		raw, err := EncodeAnswer(a)
		if c.ok != (err == nil) || err != nil && !errors.Is(err, ErrCorrupt) {
			t.Errorf("D4, RAM %d with %d frames: %v", c.ram, len(c.frames), err)
			continue
		}
		if got, err := DecodeAnswer(raw); c.ok && (err != nil || got.Results[0].RAM != c.ram) {
			t.Errorf("D4, RAM %d: %+v, %v", c.ram, got, err)
		}
	}
}

// The decoder holds the rules itself, with bytes that no encoder here makes:
// each is an answer whose field was changed and whose CRC fits again.
func TestDecoderHoldsTheRules(t *testing.T) {
	r := rightsRequest(t)
	r.Closes = r.Closes[:1]
	asked := r.Closes[0]
	body := func(code uint16, outcome uint8, epoch, term uint64, existing []byte, ram uint8, frames ...record.NormalRef) []byte {
		req, prom := r.digest(), asked.Promise
		if code == StepPreserve {
			prom = nil
		}
		b := raw(nil).id(cluster, id(9)).u16(code).id(id(nodeC), id(nodeC), id(life1)).add(req[:]).u32(1).
			add(asked.Predecessor[:]).str(prom).u8(outcome).u64(epoch).u64(term).str(existing).u8(ram).u32(uint32(len(frames)))
		for _, f := range frames {
			e, err := record.EncodeNormalRef(f)
			if err != nil {
				t.Fatal(err)
			}
			b = b.add(e)
		}
		return b.u32(0).u8(0).u32(0).frame(answerMagic)
	}
	other := promiseBytes(t, asked.Predecessor, 8, 2)
	for name, c := range map[string]struct {
		raw []byte
		ok  bool
	}{
		"conflict":                {body(34, 3, 0, 0, other, 0), true},
		"conflict: garbage":       {body(34, 3, 0, 0, []byte("x"), 0), false},
		"conflict: the same":      {body(34, 3, 0, 0, asked.Promise, 0), false},
		"conflict: other numbers": {body(34, 3, 0, 0, promiseBytes(t, asked.Predecessor, 8, 7), 0), false},
		"conflict: other term":    {body(34, 3, 0, 0, promiseAt(t, asked.Predecessor, 8, 2, 7), 0), false},
		"conflict: other epoch":   {body(34, 3, 0, 0, promiseAt(t, asked.Predecessor, 8, 7, 2), 0), false},
		"superseded":              {body(33, 2, 3, 3, nil, 0), true},
		"superseded by its equal": {body(33, 2, 2, 2, nil, 0), true}, // a counter floor and no grant that matches
		"superseded by one":       {body(33, 2, 2, 1, nil, 0), true},
		"superseded by less":      {body(33, 2, 1, 1, nil, 0), false},
		"superseded by nothing":   {body(33, 2, 0, 0, nil, 0), false},
		"frames":                  {body(20, 1, 0, 0, nil, 1, ref(nodeC, 5), ref(nodeC, 6)), true},
		"frames unsorted":         {body(20, 1, 0, 0, nil, 1, ref(nodeC, 6), ref(nodeC, 5)), false},
		"frame twice":             {body(20, 1, 0, 0, nil, 1, ref(nodeC, 5), ref(nodeC, 5)), false},
		"frames, no word on RAM":  {body(20, 1, 0, 0, nil, 0), false},
	} {
		if _, err := DecodeAnswer(c.raw); c.ok != (err == nil) || err != nil && !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRecordBytes(t *testing.T) {
	auth := record.Hash(sha256.Sum256([]byte("authority")))
	r := fence.Record{Kind: fence.Detected, Ordinal: 4, Closure: id(7), Authority: auth, Launch: launch(nodeC, life1), Cause: "read: timed out", Time: -5}
	strict(t, r, raw(nil).u8(1).u64(4).id(id(7)).add(auth[:]).id(id(nodeC), id(life1)).str([]byte("read: timed out")).u64(0).u64(^uint64(4)).frame("HFSNFRQ\x00"),
		EncodeRecord, DecodeRecord)
	w := fence.Record{Kind: fence.Withdrawn, Ordinal: 6, Closure: id(7), Authority: auth, Launch: launch(nodeC, life1), Ref: 5}
	strict(t, w, raw(nil).u8(3).u64(6).id(id(7)).add(auth[:]).id(id(nodeC), id(life1)).u32(0).u64(5).u64(0).frame("HFSNFRQ\x00"),
		EncodeRecord, DecodeRecord)
	for name, change := range map[string]func(*fence.Record){
		"kind":                  func(r *fence.Record) { r.Kind = 4 },
		"withdrawal of itself":  func(r *fence.Record) { r.Ref = 6 },
		"withdrawal of nothing": func(r *fence.Record) { r.Ref = 0 },
		"cause of a withdrawal": func(r *fence.Record) { r.Cause = "x" },
		"detection with a ref":  func(r *fence.Record) { r.Kind = fence.Detected },
		"long cause":            func(r *fence.Record) { r.Kind, r.Ref, r.Cause = fence.Detected, 0, strings.Repeat("x", MaxCause+1) },
		"no launch":             func(r *fence.Record) { r.Launch.Incarnation = record.UUID{} },
	} {
		bad := w
		change(&bad)
		if _, err := EncodeRecord(bad); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCompletionBytes(t *testing.T) {
	pred := hashOf(t, authority(0x20))
	p, att := promiseBytes(t, pred, 9, 2), record.Hash(sha256.Sum256([]byte("attestation")))
	c := fence.Completion{Domain: fence.Key{Kind: fence.OriginChoice, Launch: launch(nodeC, life1), Predecessor: pred}, Promise: p, Method: fence.Cooperative, Frontier: 41, Ordinal: 2}
	strict(t, c, raw(nil).u8(2).id(id(nodeC), id(life1), record.UUID{}).add(pred[:]).str(p).u8(1).add(make([]byte, 32)).u64(41).u64(2).frame("HFSNFCL\x00"),
		EncodeCompletion, DecodeCompletion)
	f := fence.Completion{Domain: fence.Key{Kind: fence.View, Launch: launch(nodeA, life1), View: id(0x40), Predecessor: pred}, Promise: p, Method: fence.Fenced, Ref: att, Ordinal: 3}
	strict(t, f, raw(nil).u8(4).id(id(nodeA), id(life1), id(0x40)).add(pred[:]).str(p).u8(2).add(att[:]).u64(0).u64(3).frame("HFSNFCL\x00"),
		EncodeCompletion, DecodeCompletion)
	for name, change := range map[string]func(*fence.Completion){
		"fenced with a frontier":     func(c *fence.Completion) { c.Frontier = 1 },
		"fenced without attestation": func(c *fence.Completion) { c.Ref = record.Hash{} },
		"cooperative with one":       func(c *fence.Completion) { c.Method = fence.Cooperative },
		"promise of another":         func(c *fence.Completion) { c.Domain.Predecessor[0] ^= 1 },
		"no promise":                 func(c *fence.Completion) { c.Promise = nil },
		"view without a name":        func(c *fence.Completion) { c.Domain.View = record.UUID{} },
		"no ordinal":                 func(c *fence.Completion) { c.Ordinal = 0 },
	} {
		bad := f
		change(&bad)
		if _, err := EncodeCompletion(bad); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The step codes are those of the step list.
func TestStepCodes(t *testing.T) {
	for code, name := range map[uint16]string{StepGate: "D3", StepPreserve: "D4", StepPromise: "C1", StepRights: "C2"} {
		if s, ok := transition.StepByCode(code); !ok || s.ID != name || !s.Participant {
			t.Errorf("%d is %+v, want %s", code, s, name)
		}
	}
}

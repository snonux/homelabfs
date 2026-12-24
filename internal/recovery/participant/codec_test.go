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
		u32(1).u8(2).u64(41).u32(1).add(last).frame("HFSNTPA\x00")
	strict(t, a, want, EncodeAnswer, DecodeAnswer)

	a.Key.Code = StepPreserve
	a.Results = []Result{{Predecessor: res.Predecessor, Outcome: Done, LostRAM: true, Frames: []record.NormalRef{ref(nodeC, 5), ref(nodeC, 6)}}}
	r5, _ := record.EncodeNormalRef(ref(nodeC, 5))
	r6, _ := record.EncodeNormalRef(ref(nodeC, 6))
	want = raw(nil).id(cluster, id(9)).u16(20).id(id(nodeC), id(nodeC), id(life1)).add(a.Request[:]).u32(1).
		add(res.Predecessor[:]).u32(0).u8(1).u64(0).u64(0).u32(0).u8(1).u32(2).add(r5).add(r6).u32(0).u32(0).frame("HFSNTPA\x00")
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
		"closed no right":  func(a *Answer) { a.Results[0].Rights = nil },
		"a view":           func(a *Answer) { a.Results[0].Rights[0].Kind = fence.View },
		"right twice":      func(a *Answer) { a.Results[0].Rights = append(a.Results[0].Rights, a.Results[0].Rights[0]) },
		"lost RAM at C2":   func(a *Answer) { a.Results[0].LostRAM = true },
		"frame of another": func(a *Answer) { r := ref(nodeB, 7); a.Results[0].Last = &r },
		"rights at C1":     func(a *Answer) { a.Key.Code = StepPromise },
		"promise at D3":    func(a *Answer) { a.Key.Code = StepGate; a.Results[0].Rights, a.Results[0].Last = nil, nil },
	} {
		a := rightsAnswer(t)
		change(&a)
		if _, err := EncodeAnswer(a); !errors.Is(err, ErrCorrupt) {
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

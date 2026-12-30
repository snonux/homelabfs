package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// stepHash is a hash of one repeated byte.
func stepHash(b byte) (h Hash) {
	for i := range h {
		h[i] = b
	}
	return h
}

// stepHeader is the header of an ask whose first predecessor is all 0xa1; back is that of its reply.
func stepHeader() (there, back ControlHeader) {
	there = ControlHeader{Authority: stepHash(0xa1), Closure: fixtureUUID(11), Sender: Launch{fixtureUUID(5), fixtureUUID(8)}, Receiver: Launch{fixtureUUID(9), fixtureUUID(10)}, Session: fixtureUUID(12)}
	back = there
	back.Sender, back.Receiver = there.Receiver, there.Sender
	return there, back
}

func stepPromiseOf(t testing.TB, predecessor Hash, exclusions int) []byte {
	t.Helper()
	p := TransitionPromise{Transition: fixtureUUID(0xe0), PredecessorAuthority: predecessor, RegistryRevision: 2, Epoch: 8, Term: 3}
	for i := range exclusions {
		p.Exclusions = append(p.Exclusions, NormalRef{Sequence: uint64(i + 1), Kind: NormalGrantKind, SHA256: stepHash(0xf1), Creator: Launch{fixtureUUID(9), fixtureUUID(10)},
			Stream: OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(2), Generation: fixtureUUID(3), Configuration: fixtureUUID(4), Epoch: 7, Origin: fixtureUUID(9), Journal: fixtureUUID(6)}})
	}
	b, err := EncodeTransitionPromise(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func stepAsk(step uint16, closes ...StepClose) StepAsk {
	return StepAsk{Ask: fixtureUUID(0xe7), Attempt: fixtureUUID(0xe0), Step: step, To: Launch{fixtureUUID(9), fixtureUUID(0x77)}, Trigger: 1, Closes: closes}
}

func stepRefusal(verdict uint8, reason uint16) StepRefusal {
	return StepRefusal{Ask: fixtureUUID(0xe7), Attempt: fixtureUUID(0xe0), Step: 33, Verdict: verdict, Reason: reason}
}

// fullRefusal is stepRefusal with the number that its reason must have (C23).
func fullRefusal(verdict uint8, reason uint16) StepRefusal {
	r := stepRefusal(verdict, reason)
	switch {
	case verdict == StepNever && reason == StepNeverRevision:
		r.Kept = 9
	case verdict == StepPerson && reason == StepPersonRevisionAhead:
		r.Own = 9
	}
	return r
}

func stepAnswerBytes(n int) []byte { return append([]byte("HFSNTPA\x00"), make([]byte, n-8)...) }

// steps is one body of every shape of the three kinds.
func steps(t testing.TB) []NormalControl {
	there, back := stepHeader()
	full := func(r StepRefusal, edit func(*StepRefusal)) NormalControl { edit(&r); return NormalControl{back, r} }
	return []NormalControl{
		{there, stepAsk(19, StepClose{Predecessor: stepHash(0xa1), Promise: []byte{}})},
		{there, stepAsk(20, StepClose{Predecessor: stepHash(0xa1), Promise: []byte{}}, StepClose{Predecessor: stepHash(0xa2), Promise: []byte{}})},
		{there, stepAsk(33, StepClose{stepHash(0xa1), stepPromiseOf(t, stepHash(0xa1), 1)})},
		{there, stepAsk(34, StepClose{stepHash(0xa1), stepPromiseOf(t, stepHash(0xa1), 1)}, StepClose{stepHash(0xa2), stepPromiseOf(t, stepHash(0xa2), 2)})},
		{back, StepAnswer{Ask: fixtureUUID(0xe7), Answer: stepAnswerBytes(40)}},
		full(stepRefusal(StepBusy, 0), func(r *StepRefusal) { r.Waiting, r.Detail = 5, "e0e0 step 19" }),
		full(stepRefusal(StepNotYet, StepWaitsFloor), func(r *StepRefusal) { r.Waiting, r.Detail = 5, "etcd: größer" }),
		full(stepRefusal(StepNever, StepNeverRevision), func(r *StepRefusal) { r.Predecessor, r.Epoch, r.Term, r.Kept = stepHash(0xa1), 8, 3, 9 }),
		full(stepRefusal(StepNever, StepNeverExhausted), func(r *StepRefusal) { r.Predecessor, r.Epoch, r.Term = stepHash(0xa1), 1<<64-1, 3 }),
		full(stepRefusal(StepNever, StepNeverController), func(*StepRefusal) {}),
		full(stepRefusal(StepPerson, StepPersonOther), func(r *StepRefusal) { r.Detail = strings.Repeat("d", MaxStepDetail) }),
		full(stepRefusal(StepPerson, StepPersonRevisionAhead), func(r *StepRefusal) { r.Own = 1 }),
		full(stepRefusal(StepOtherLaunch, 0), func(*StepRefusal) {}),
		full(stepRefusal(StepNever, 11), func(r *StepRefusal) { r.Own = 1 }),              // a reason of a later version
		full(stepRefusal(255, 0), func(r *StepRefusal) { r.Kept, r.Detail = 1, "later" }), // a verdict of one
	}
}

func TestStepControlRoundTrip(t *testing.T) {
	seen := map[uint16]bool{}
	for i, c := range steps(t) {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		kind := binary.BigEndian.Uint16(b[12:])
		seen[kind] = true
		if !StepControl(c.Payload) || OrderControl(c.Payload) || TransactionControl(c.Payload) || kind != stepControlKind(c.Payload) {
			t.Fatalf("%d: envelope %x", i, b[:16])
		}
		back, err := DecodeControl(b)
		if err != nil || !reflect.DeepEqual(back, c) {
			t.Fatalf("%d: %+v, %v", i, back, err)
		}
		if _, err := DecodeNormal(b); err == nil {
			t.Fatalf("%d: a record reader accepted it", i)
		}
		for n := 24 + controlHeaderBytes; n < len(b)-4; n++ { // valid lengths and checksum
			short := bytes.Clone(b[:n+4])
			binary.BigEndian.PutUint32(short[16:], uint32(n+4))
			binary.BigEndian.PutUint32(short[20:], uint32(n+4-28))
			fixCRC(short)
			if _, err := DecodeControl(short); err == nil || !strings.Contains(err.Error(), reflect.TypeOf(c.Payload).Name()+".") {
				t.Fatalf("%d: truncated to %d: %v", i, n, err)
			}
		}
	}
	if len(seen) != 3 {
		t.Fatalf("kinds %v", seen)
	}
	for _, c := range controlsBefore(t) {
		if StepControl(c.Payload) {
			t.Fatalf("%T counted as a step kind", c.Payload)
		}
	}
	there, _ := stepHeader()
	for kind := uint16(60); kind <= 61; kind++ { // 52 to 57: the tests of the facts, the reports and the fence; 58 and 59: of the order
		if _, err := DecodeControl(orderEnvelope(byte(kind), there, make([]byte, 64))); err == nil || !strings.Contains(err.Error(), "kind") {
			t.Fatalf("reserved kind %d: %v", kind, err)
		}
	}
}

// The vectors of the three kinds, built from the text of part 12 and not by the codec.
func TestStepControlVectors(t *testing.T) {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	h := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	u32 := func(v int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(v)) }
	join := func(b ...[]byte) []byte { return bytes.Join(b, nil) }
	ref := join(u(1), u(2), u(3), u(4), u64(7), u(9), u(6), u64(1), u(9), u(10), []byte{0, byte(NormalGrantKind)}, h(0xf1))
	promise := join(u(0xe0), h(0xa1), u64(2), u64(8), u64(3), u32(1), ref)
	there, back := stepHeader()
	all := steps(t)
	refused := func(step, verdict, reason byte, pred []byte, epoch, term, kept, own, waiting uint64, detail string) []byte {
		return orderEnvelope(51, back, u(0xe7), u(0xe0), []byte{0, step, verdict, 0, reason}, pred, u64(epoch), u64(term), u64(kept), u64(own), u64(waiting), u32(len(detail)), []byte(detail))
	}
	for _, c := range []struct {
		name    string
		control NormalControl
		wire    []byte
		sum     string
	}{
		{"D3", all[0], orderEnvelope(49, there, u(0xe7), u(0xe0), []byte{0, 19}, u(9), u(0x77), []byte{1}, u32(1), h(0xa1), u32(0)), "4840473ba7f67ef1ffc9b88af10bd9069c3136f0736e9a97d4893353033ccdc5"},
		{"C1", all[2], orderEnvelope(49, there, u(0xe7), u(0xe0), []byte{0, 33}, u(9), u(0x77), []byte{1}, u32(1), h(0xa1), u32(len(promise)), promise), "67126caa10211848bdd6f2d317340a94aaae6020ba6cfb2d47da0abef9ef0c72"},
		{"answer", all[4], orderEnvelope(50, back, u(0xe7), u32(40), []byte("HFSNTPA\x00"), make([]byte, 32)), "e403c137e7398b30979d5f77a14d027fe3d8304276ed9ac6429b0e059d8c443a"},
		{"busy", all[5], refused(33, 1, 0, h(0), 0, 0, 0, 0, 5, "e0e0 step 19"), "9d1d96a9e9cd2496f04290f3b01902a27477053c4f37efb500ff9a8e0f1ad0f0"},
		{"never", all[7], refused(33, 3, 1, h(0xa1), 8, 3, 9, 0, 0, ""), "d49177d2c84ea23cd60833db728be6501a0c8734efc900a079f11d52b51f0ec6"},
		{"person", all[11], refused(33, 4, 10, h(0), 0, 0, 0, 1, 0, ""), "9da87ee30edbefb2a619d3be19d3793b7a656549b9d925706de2dd03f3bee292"},
	} {
		sum := sha256.Sum256(c.wire)
		if got := hex.EncodeToString(sum[:]); got != c.sum {
			t.Errorf("%s: the vector changed: %d bytes, %s", c.name, len(c.wire), got)
		}
		if got, err := EncodeControl(c.control); err != nil || !bytes.Equal(got, c.wire) {
			t.Errorf("%s: the encoder disagrees: %v\n%x\n%x", c.name, err, got, c.wire)
		}
		if got, err := DecodeControl(c.wire); err != nil || !reflect.DeepEqual(got, c.control) {
			t.Errorf("%s: the decoder disagrees: %v\n%+v", c.name, err, got)
		}
	}
}

// plain writes v without any check, so that wrong values reach the decoder.
func plain(b []byte, v reflect.Value) []byte {
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			return append(b, 1)
		}
		return append(b, 0)
	case reflect.Pointer:
		if v.IsNil() {
			return append(b, 0)
		}
		return plain(append(b, 1), v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).Tag.Get("wire") == "tail" && v.Field(i).IsZero() {
				continue
			}
			b = plain(b, v.Field(i))
		}
	case reflect.Array, reflect.Slice, reflect.String:
		if v.Kind() != reflect.Array {
			b = binary.BigEndian.AppendUint32(b, uint32(v.Len()))
		}
		for i := range v.Len() {
			b = plain(b, v.Index(i))
		}
	default:
		full := binary.BigEndian.AppendUint64(nil, v.Uint())
		b = append(b, full[8-v.Type().Size():]...)
	}
	return b
}

// Each field's wrong value is refused with the name of the field, on the way out and in.
func TestStepControlRefusalsNameTheField(t *testing.T) {
	there, back := stepHeader()
	promise := stepPromiseOf(t, stepHash(0xa1), 1)
	gate := func(edit func(*StepAsk)) NormalControl {
		a := stepAsk(19, StepClose{Predecessor: stepHash(0xa1)}, StepClose{Predecessor: stepHash(0xa2)})
		edit(&a)
		return NormalControl{there, a}
	}
	c1 := func(b []byte) NormalControl {
		return NormalControl{there, stepAsk(33, StepClose{stepHash(0xa1), b})}
	}
	refuse := func(verdict uint8, reason uint16, edit func(*StepRefusal)) NormalControl {
		r := fullRefusal(verdict, reason)
		edit(&r)
		return NormalControl{back, r}
	}
	none := func(*StepRefusal) {}
	type row struct {
		name  string
		c     NormalControl
		field string
	}
	rows := []row{
		{"no ask", gate(func(a *StepAsk) { a.Ask = UUID{} }), "StepAsk.Ask"},
		{"no attempt", gate(func(a *StepAsk) { a.Attempt = UUID{} }), "StepAsk.Attempt"},
		{"no node", gate(func(a *StepAsk) { a.To.Node = UUID{} }), "StepAsk.To"},
		{"no incarnation", gate(func(a *StepAsk) { a.To.Incarnation = UUID{} }), "StepAsk.To"},
		{"another node's launch", gate(func(a *StepAsk) { a.To.Node = fixtureUUID(5) }), "StepAsk.To"},
		{"no predecessor", gate(func(a *StepAsk) { a.Closes = nil }), "StepAsk.Closes"},
		{"33 predecessors", gate(func(a *StepAsk) {
			for i := range 31 {
				a.Closes = append(a.Closes, StepClose{Predecessor: stepHash(0xb0 + byte(i))})
			}
		}), "StepAsk.Closes"},
		{"falling", gate(func(a *StepAsk) { a.Closes[1].Predecessor = stepHash(0xa0) }), "StepAsk.Closes"},
		{"one twice", gate(func(a *StepAsk) { a.Closes[1] = a.Closes[0] }), "StepAsk.Closes"},
		{"predecessor zero", gate(func(a *StepAsk) { a.Closes[0].Predecessor = Hash{} }), "StepClose.Predecessor"},
		{"promise at D3", gate(func(a *StepAsk) { a.Closes[1].Promise = promise }), "StepClose.Promise"},
		{"promise at D4", gate(func(a *StepAsk) { a.Step, a.Closes[0].Promise = 20, promise }), "StepClose.Promise"},
		{"no promise at C1", c1(nil), "StepClose.Promise"},
		{"a byte behind the promise", c1(append(bytes.Clone(promise), 0)), "StepClose.Promise"},
		{"a promise cut off", c1(promise[:len(promise)-1]), "StepClose.Promise"},
		{"no promise at all", c1([]byte("promise")), "StepClose.Promise"},
		{"another authority", NormalControl{ControlHeader{stepHash(0xa2), there.Closure, there.Sender, there.Receiver, there.Session}, stepAsk(19, StepClose{Predecessor: stepHash(0xa1)})}, "ControlHeader.Authority"},
		{"answer without authority", NormalControl{ControlHeader{Hash{}, back.Closure, back.Sender, back.Receiver, back.Session}, StepAnswer{fixtureUUID(1), stepAnswerBytes(28)}}, "ControlHeader.Authority"},
		{"answer to no ask", NormalControl{back, StepAnswer{UUID{}, stepAnswerBytes(28)}}, "StepAnswer.Ask"},
		{"no answer", NormalControl{back, StepAnswer{Ask: fixtureUUID(1)}}, "StepAnswer.Answer"},
		{"a short answer", NormalControl{back, StepAnswer{fixtureUUID(1), stepAnswerBytes(27)}}, "StepAnswer.Answer"},
		{"an answer over the limit", NormalControl{back, StepAnswer{fixtureUUID(1), stepAnswerBytes(MaxStepAnswer + 1)}}, "StepAnswer.Answer"},
		{"another record", NormalControl{back, StepAnswer{fixtureUUID(1), append([]byte("HFSNREC\x00"), make([]byte, 40)...)}}, "StepAnswer.Answer"},
		{"refusal of no ask", refuse(1, 0, func(r *StepRefusal) { r.Ask = UUID{} }), "StepRefusal.Ask"},
		{"refusal of no attempt", refuse(1, 0, func(r *StepRefusal) { r.Attempt = UUID{} }), "StepRefusal.Attempt"},
		{"no verdict", refuse(0, 0, none), "StepRefusal.Verdict"},
		{"not yet without a reason", refuse(2, 0, none), "StepRefusal.Reason"},
		{"never without a reason", refuse(3, 0, none), "StepRefusal.Reason"},
		{"person without a reason", refuse(4, 0, none), "StepRefusal.Reason"},
		{"no kept revision", refuse(3, 1, func(r *StepRefusal) { r.Kept = 0 }), "StepRefusal.Kept"},
		{"no own revision", refuse(4, 10, func(r *StepRefusal) { r.Own = 0 }), "StepRefusal.Own"},
		{"busy with a reason", refuse(1, 1, none), "StepRefusal.Reason"},
		{"other launch with a reason", refuse(5, 1, none), "StepRefusal.Reason"},
		{"detail too long", refuse(1, 0, func(r *StepRefusal) { r.Detail = strings.Repeat("d", 1025) }), "StepRefusal.Detail"},
		{"detail with a line end", refuse(1, 0, func(r *StepRefusal) { r.Detail = "a\nb" }), "StepRefusal.Detail"},
		{"detail with NUL", refuse(1, 0, func(r *StepRefusal) { r.Detail = "a\x00" }), "StepRefusal.Detail"},
		{"detail with C1", refuse(1, 0, func(r *StepRefusal) { r.Detail = "a\u009b" }), "StepRefusal.Detail"},
		{"detail with DEL", refuse(255, 0, func(r *StepRefusal) { r.Detail = "\x7f" }), "StepRefusal.Detail"},
		{"detail not UTF-8", refuse(1, 0, func(r *StepRefusal) { r.Detail = "a\xff" }), "StepRefusal.Detail"},
	}
	for _, step := range []uint16{0, 18, 21, 32, 35, 49, 1 << 8 * 19} {
		rows = append(rows, row{"ask for a step", gate(func(a *StepAsk) { a.Step = step }), "StepAsk.Step"},
			row{"refusal of a step", refuse(1, 0, func(r *StepRefusal) { r.Step = step }), "StepRefusal.Step"})
	}
	for _, trigger := range []uint8{0, 2, 4, 5, 255} {
		rows = append(rows, row{"trigger", gate(func(a *StepAsk) { a.Trigger = trigger }), "StepAsk.Trigger"})
	}
	// Every field that part 12 does not name for a verdict and reason is zero.
	named := func(verdict uint8, reason uint16) []string {
		switch {
		case verdict == 1:
			return []string{"Waiting", "Detail"}
		case verdict == 2 && reason != 5:
			return []string{"Waiting", "Detail"}
		case verdict == 3 && reason == 1:
			return []string{"Predecessor", "Epoch", "Term", "Kept"}
		case verdict == 3 && reason == 2:
			return []string{"Predecessor", "Epoch", "Term"}
		case verdict == 3:
			return []string{"Predecessor"}
		case verdict == 4 && reason == 10:
			return []string{"Detail", "Own"}
		case verdict == 4 && reason != 14:
			return []string{"Detail"}
		}
		return nil
	}
	last := map[uint8]uint16{1: 0, 2: 5, 3: 10, 4: 15, 5: 0}
	for verdict, reasons := range last {
		for reason := min(reasons, 1); reason <= reasons; reason++ {
			for _, field := range []string{"Predecessor", "Epoch", "Term", "Kept", "Own", "Waiting", "Detail"} {
				c := refuse(verdict, reason, func(r *StepRefusal) {
					switch f := reflect.ValueOf(r).Elem().FieldByName(field); f.Kind() {
					case reflect.String:
						f.SetString("why")
					case reflect.Array:
						r.Predecessor = stepHash(0xa1)
					default:
						f.SetUint(1)
					}
				})
				if !slices.Contains(named(verdict, reason), field) {
					rows = append(rows, row{"a field of another verdict", c, "StepRefusal." + field})
				} else if _, err := EncodeControl(c); err != nil {
					t.Errorf("verdict %d, reason %d with %s: %v", verdict, reason, field, err)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.field] = true
		if _, err := EncodeControl(r.c); err == nil || !strings.Contains(err.Error(), r.field+": ") {
			t.Errorf("%s: out: %v, want %s", r.name, err, r.field)
		}
		wire := orderEnvelope(byte(stepControlKind(r.c.Payload)), r.c.Header, plain(nil, reflect.ValueOf(r.c.Payload)))
		if got, err := DecodeControl(wire); err == nil || !strings.Contains(err.Error(), r.field+": ") || got.Payload != nil {
			t.Errorf("%s: in: %v, want %s", r.name, err, r.field)
		}
	}
	for _, body := range []any{StepAsk{}, StepClose{}, StepAnswer{}, StepRefusal{}} {
		for i := range reflect.TypeOf(body).NumField() {
			if name := reflect.TypeOf(body).Name() + "." + reflect.TypeOf(body).Field(i).Name; !seen[name] {
				t.Errorf("no wrong value of %s was tried", name)
			}
		}
	}
	// The plain writer is no reason of its own for a refusal.
	for i, c := range steps(t) {
		if got, err := DecodeControl(orderEnvelope(byte(stepControlKind(c.Payload)), c.Header, plain(nil, reflect.ValueOf(c.Payload)))); err != nil || !reflect.DeepEqual(got, c) {
			t.Errorf("%d: %v", i, err)
		}
	}
}

// decodeCost is what one refused decode of b allocates, and its error.
func decodeCost(t testing.TB, b []byte) (cost uint64, err error) {
	t.Helper()
	cost = 1 << 62
	for range 3 { // the least of three: something else may allocate meanwhile
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err = DecodeControl(b)
		runtime.ReadMemStats(&after)
		cost = min(cost, after.TotalAlloc-before.TotalAlloc)
	}
	return cost, err
}

// The limits hold on both sides, and a length that lies gets no memory.
func TestStepControlLimits(t *testing.T) {
	there, back := stepHeader()
	if MaxStepControl != 1044480 || MaxStepAnswer != 1040384 || MaxStepCloses != 1040384 || MaxStepDetail != 1024 {
		t.Fatal("not the numbers of part 12")
	}
	full := NormalControl{back, StepAnswer{fixtureUUID(1), stepAnswerBytes(MaxStepAnswer)}}
	b, err := EncodeControl(full)
	if err != nil {
		t.Fatalf("the largest answer: %v", err)
	}
	if got, err := DecodeControl(b); err != nil || !reflect.DeepEqual(got, full) {
		t.Fatalf("the largest answer back: %v", err)
	}
	// The largest request: two promises whose exclusions fill Closes.
	fixed := 4 + 2*(32+4+16+32+3*8+4)
	most := (MaxStepCloses - fixed) / NormalRefSize
	for _, n := range []int{most, most + 1} {
		ask := NormalControl{there, stepAsk(33, StepClose{stepHash(0xa1), stepPromiseOf(t, stepHash(0xa1), 4096)}, StepClose{stepHash(0xa2), stepPromiseOf(t, stepHash(0xa2), n-4096)})}
		b, err := EncodeControl(ask)
		if n > most {
			if err == nil || !strings.Contains(err.Error(), "StepAsk.Closes: size") {
				t.Fatalf("%d exclusions: %v", n, err)
			}
			b = orderEnvelope(49, there, plain(nil, reflect.ValueOf(ask.Payload)))
			if cost, err := decodeCost(t, b); err == nil || !strings.Contains(err.Error(), "StepAsk.Closes: size") || cost > 4096 {
				t.Fatalf("%d exclusions in: %d bytes allocated, %v", n, cost, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%d exclusions: %v", n, err)
		}
		if got, err := DecodeControl(b); err != nil || !reflect.DeepEqual(got, ask) {
			t.Fatalf("%d exclusions back: %v", n, err)
		}
	}
	// To the byte, and before any field: these bodies are nothing but zeros.
	for _, c := range []struct {
		kind byte
		size int
		want string
	}{
		{49, stepAskFixed + MaxStepCloses, "StepAsk.Ask"}, {49, stepAskFixed + MaxStepCloses + 1, "StepAsk.Closes: size"}, {49, MaxStepControl, "StepAsk.Closes: size"}, {49, MaxStepControl + 1, "step control size"},
		{50, MaxStepControl, "StepAnswer.Ask"}, {50, MaxStepControl + 1, "step control size"}, {51, MaxStepControl, "StepRefusal.Ask"}, {51, MaxStepControl + 1, "step control size"},
	} {
		cost, err := decodeCost(t, orderEnvelope(c.kind, there, make([]byte, c.size)))
		if err == nil || !strings.Contains(err.Error(), c.want) || cost > 4096 {
			t.Errorf("kind %d, %d bytes: %d allocated, %v", c.kind, c.size, cost, err)
		}
	}
	// A length or count is compared with its limit and with the bytes that are left.
	ask := plain(nil, reflect.ValueOf(stepAsk(33, StepClose{stepHash(0xa1), stepPromiseOf(t, stepHash(0xa1), 1)})))
	refusal := plain(nil, reflect.ValueOf(stepRefusal(1, 0)))
	const count = 16 + 32 + 3*8 // of the exclusions in a promise
	for _, c := range []struct {
		name string
		kind byte
		body []byte
		at   int
		want string
	}{
		{"closes", 49, ask, stepAskFixed, "StepAsk.Closes"},
		{"promise", 49, ask, stepAskFixed + 4 + 32, "StepClose.Promise"},
		{"exclusions", 49, ask, stepAskFixed + 4 + 32 + 4 + count, "StepClose.Promise"},
		{"answer", 50, plain(nil, reflect.ValueOf(StepAnswer{fixtureUUID(1), stepAnswerBytes(40)})), 16, "StepAnswer.Answer"},
		{"detail", 51, refusal, len(refusal) - 4, "StepRefusal.Detail"},
	} {
		true32 := binary.BigEndian.Uint32(c.body[c.at:])
		for _, lie := range []uint32{true32 + 1, 32, 1024, 4096, MaxStepAnswer, MaxStepAnswer + 1, 1 << 31, 1<<32 - 1} {
			if lie <= true32 {
				continue // bytes would be left over
			}
			body := bytes.Clone(c.body)
			binary.BigEndian.PutUint32(body[c.at:], lie)
			cost, err := decodeCost(t, orderEnvelope(c.kind, there, body))
			if err == nil || !strings.Contains(err.Error(), c.want+": ") || cost > 4096 {
				t.Errorf("%s says %d: %d bytes allocated, %v", c.name, lie, cost, err)
			}
		}
	}
}

func TestCheckStepReply(t *testing.T) {
	there, back := stepHeader()
	ask := NormalControl{there, stepAsk(33, StepClose{stepHash(0xa1), nil}, StepClose{stepHash(0xa2), nil})}
	answer := StepAnswer{fixtureUUID(0xe7), stepAnswerBytes(40)}
	never := stepRefusal(StepNever, StepNeverRetired)
	never.Predecessor = stepHash(0xa2)
	for _, good := range []any{answer, never, stepRefusal(StepBusy, 0), stepRefusal(200, 7)} {
		if err := CheckStepReply(ask, NormalControl{back, good}); err != nil {
			t.Errorf("%+v: %v", good, err)
		}
	}
	refusal := func(edit func(*StepRefusal)) NormalControl {
		r := never
		edit(&r)
		return NormalControl{back, r}
	}
	header := func(edit func(*ControlHeader)) NormalControl {
		h := back
		edit(&h)
		return NormalControl{h, answer}
	}
	other := answer
	other.Ask[0]++
	for want, c := range map[string]NormalControl{
		"ControlHeader.Authority": header(func(h *ControlHeader) { h.Authority = stepHash(0xa2) }),
		"ControlHeader.Closure":   header(func(h *ControlHeader) { h.Closure[0]++ }),
		"ControlHeader.Sender":    header(func(h *ControlHeader) { h.Sender.Incarnation[0]++ }),
		"ControlHeader.Receiver":  header(func(h *ControlHeader) { h.Receiver.Incarnation[0]++ }),
		"ControlHeader.Session":   header(func(h *ControlHeader) { h.Session[0]++ }),
		"StepAnswer.Ask":          {back, other},
		"StepRefusal.Ask":         refusal(func(r *StepRefusal) { r.Ask[0]++ }),
		"StepRefusal.Attempt":     refusal(func(r *StepRefusal) { r.Attempt[0]++ }),
		"StepRefusal.Step":        refusal(func(r *StepRefusal) { r.Step = 34 }),
		"StepRefusal.Predecessor": refusal(func(r *StepRefusal) { r.Predecessor = stepHash(0xa3) }),
		"neither":                 {back, SessionReady{}},
	} {
		if err := CheckStepReply(ask, c); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	if err := CheckStepReply(ask, NormalControl{there, answer}); err == nil {
		t.Error("a reply in the direction of the ask")
	}
	if err := CheckStepReply(NormalControl{there, answer}, NormalControl{back, answer}); err == nil || !strings.Contains(err.Error(), "not to a StepAsk") {
		t.Errorf("a reply to a reply: %v", err)
	}
}

// A verdict or a reason of a later version is a refusal that needs a person, whatever its number,
// never an answer and never a wait. Only NEVER stays NEVER, with the number of its reason.
func TestStepRefusalOfALaterVersion(t *testing.T) {
	reasons := map[uint8]uint16{StepBusy: 0, StepNotYet: 5, StepNever: 10, StepPerson: 15, StepOtherLaunch: 0}
	for verdict := range 256 {
		for reason := range uint16(20) {
			r := StepRefusal{Verdict: uint8(verdict), Reason: reason}
			most, own := reasons[r.Verdict]
			wantVerdict, wantReason, wantKnown := r.Verdict, reason, own && reason <= most && (reason > 0) == (most > 0)
			if !wantKnown && r.Verdict != StepNever {
				wantVerdict, wantReason = StepPerson, 0
			}
			if v, n, known := r.Read(); v != wantVerdict || n != wantReason || known != wantKnown {
				t.Fatalf("(%d,%d) is read as %d, %d, %v", verdict, reason, v, n, known)
			}
			if name := r.Name(); strings.Contains(name, "unknown ") == wantKnown || !strings.HasPrefix(name, stepVerdicts[wantVerdict]) {
				t.Fatalf("(%d,%d) is shown as %s", verdict, reason, name)
			}
		}
	}
}

// Whatever an error says, its detail encodes and tells its beginning.
func TestStepDetailAlwaysEncodes(t *testing.T) {
	_, back := stepHeader()
	long := strings.Repeat("ä", MaxStepDetail)
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"none":           {nil, ""},
		"plain":          {errors.New("disk: no such file"), "disk: no such file"},
		"joined":         {errors.Join(errors.New("a"), errors.New("b")), "a; b"},
		"line ends":      {errors.New("\r\na\r\n\n\nb\n"), "a; b"},
		"control":        {errors.New("a\tb\x00c\x7fd\u0085e"), "a b c d e"},
		"no UTF-8":       {errors.New("a\xffb"), "a\ufffdb"},
		"full":           {errors.New(long[:MaxStepDetail]), long[:MaxStepDetail]},
		"one too long":   {errors.New("x" + long[:MaxStepDetail]), "x" + long[:1020] + "..."},
		"far too long":   {errors.New(long), long[:1020] + "..."},
		"end at the cut": {errors.New(strings.Repeat("x", MaxStepDetail-1) + "\ny"), strings.Repeat("x", MaxStepDetail-3) + "..."},
	} {
		got := StepDetail(c.err)
		if got != c.want {
			t.Errorf("%s: %d bytes %.60q, want %d bytes %.60q", name, len(got), got, len(c.want), c.want)
		}
		r := stepRefusal(StepPerson, StepPersonOther)
		r.Detail = got
		if _, err := EncodeControl(NormalControl{back, r}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	random := rand.New(rand.NewPCG(6, 3))
	for range 20000 {
		b := make([]byte, random.IntN(2*MaxStepDetail))
		for i := range b {
			b[i] = "\n\r\x00a \xc3\xa4\xf0\xe2\x80\xa8\xff"[random.IntN(12)]
		}
		if got := StepDetail(errors.New(string(b))); len(got) > MaxStepDetail || !utf8.ValidString(got) || strings.ContainsFunc(got, unicode.IsControl) {
			t.Fatalf("%q of %q", got, b)
		}
	}
}

// fuzzStep gives the bytes after the header to the decoder of one kind. The header of an ask
// takes what the body wants of it, so that the body decides.
func fuzzStep(f *testing.F, kind uint16) {
	for _, c := range steps(f) {
		if stepControlKind(c.Payload) == kind {
			f.Add(plain(nil, reflect.ValueOf(c.Payload)))
		}
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		header, back := stepHeader()
		if kind != ControlStepAskKind {
			header = back
		} else if len(body) >= stepAskFixed+4+32 {
			copy(header.Authority[:], body[stepAskFixed+4:])
			if node := UUID(body[34:50]); node.Valid() && node != header.Sender.Node {
				header.Receiver.Node = node
			}
		}
		data := orderEnvelope(byte(kind), header, body)
		c, err := DecodeControl(data)
		if err != nil {
			if c.Payload != nil {
				t.Fatal("a refused body was handed out")
			}
			return
		}
		if len(body) > MaxStepControl || stepControlKind(c.Payload) != kind {
			t.Fatalf("%d bytes as %T", len(body), c.Payload)
		}
		if again, err := EncodeControl(c); err != nil || !bytes.Equal(again, data) || !bytes.Equal(plain(nil, reflect.ValueOf(c.Payload)), body) {
			t.Fatalf("not canonical: %v", err)
		}
	})
}

func FuzzStepAsk(f *testing.F)     { fuzzStep(f, ControlStepAskKind) }
func FuzzStepAnswer(f *testing.F)  { fuzzStep(f, ControlStepAnswerKind) }
func FuzzStepRefusal(f *testing.F) { fuzzStep(f, ControlStepRefusalKind) }

// The names are those of part 12, by number.
func TestStepRefusalNames(t *testing.T) {
	for verdict, want := range map[uint8]string{
		1: "BUSY", 5: "OTHER_LAUNCH", 2: "NOT_YET coordination startup-floor work no-room not-shown",
		3: "NEVER registry-revision counters-exhausted retired invalid-promise answer-too-large conflict-too-large two-predecessors-of-one-volume " +
			"not-the-controller attempt-differs not-reserved",
		4: "PERSON damage newer-format store-full store-failed promise-gone other-request unknown-predecessor coordination-denied " +
			"coordination-unreadable revision-ahead attempt-unknown other emergency refused",
	} {
		names := strings.Fields(want)
		if len(names) == 1 {
			if got := (StepRefusal{Verdict: verdict}).Name(); got != want {
				t.Errorf("%s, want %s", got, want)
			}
		}
		for reason, name := range names[1:] {
			r := StepRefusal{Verdict: verdict, Reason: uint16(reason + 1)}
			if got := r.Name(); got != names[0]+"("+name+")" {
				t.Errorf("%d.%d is %s, want %s", verdict, reason+1, got, name)
			}
		}
	}
	for want, r := range map[string]StepRefusal{"PERSON(unknown 2.6)": {Verdict: 2, Reason: 6}, "NEVER(unknown 3.11)": {Verdict: 3, Reason: 11}, "PERSON(unknown 9.1)": {Verdict: 9, Reason: 1}} {
		if got := r.Name(); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

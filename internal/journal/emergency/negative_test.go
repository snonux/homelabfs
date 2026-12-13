package emergency

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

// reseal recomputes the CRC so a test reaches the field check it targets.
func reseal(b []byte) []byte {
	out := append([]byte(nil), b...)
	binary.BigEndian.PutUint32(out[len(out)-4:], crc32c(out[:len(out)-4]))
	return out
}

func TestObjectNegatives(t *testing.T) {
	good, err := EncodeObject(KindPlan, []byte{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(off int, v ...byte) []byte {
		b := append([]byte(nil), good...)
		copy(b[off:], v)
		return reseal(b)
	}
	badCRC := append([]byte(nil), good...)
	badCRC[len(badCRC)-1] ^= 1
	cases := []struct {
		name string
		in   []byte
		want error
	}{
		{"length 23", good[:23], ErrLength},
		{"length 4MiB+1", make([]byte, ObjectMaxLength+1), ErrLength},
		{"bad magic", mutate(0, 'X'), ErrMagic},
		{"major 3", mutate(8, 0, 3), ErrVersion},
		{"minor 1", mutate(10, 0, 1), ErrVersion},
		{"kind 0", mutate(12, 0, 0), ErrUnknownKind},
		{"kind 22", mutate(12, 0, 22), ErrUnknownKind},
		{"nonzero reserved", mutate(14, 0, 1), ErrReserved},
		{"payload length short", mutate(16, 0, 0, 0, 2), ErrLength},
		{"payload length long", mutate(16, 0, 0, 0, 4), ErrLength},
		{"trailing byte", reseal(append(append([]byte(nil), good...), 0)), ErrLength},
		{"bad CRC", badCRC, ErrCRC},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := append([]byte(nil), c.in...)
			if _, err := DecodeObject(c.in); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if !bytes.Equal(before, c.in) {
				t.Fatal("decoder modified its input")
			}
		})
	}
}

func TestEncodeObjectBounds(t *testing.T) {
	if _, err := EncodeObject(Kind(22), nil); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := EncodeObject(KindPlan, make([]byte, ObjectMaxLength-ObjectOverhead+1)); !errors.Is(err, ErrLength) {
		t.Fatalf("oversize payload: %v", err)
	}
	max, err := EncodeObject(KindPlan, make([]byte, ObjectMaxLength-ObjectOverhead))
	if err != nil || len(max) != ObjectMaxLength {
		t.Fatalf("exact 4 MiB object: %v", err)
	}
	if _, err = DecodeObject(max); err != nil {
		t.Fatalf("decode exact 4 MiB object: %v", err)
	}
	empty, err := EncodeObject(KindPlan, nil)
	if err != nil || len(empty) != ObjectOverhead {
		t.Fatalf("empty payload object: %v", err)
	}
}

func TestObjectRefNegatives(t *testing.T) {
	ok := ObjectRef{Kind: KindControl, Length: 24}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]ObjectRef{
		"kind 0":       {Kind: 0, Length: 24},
		"kind 22":      {Kind: 22, Length: 24},
		"length 23":    {Kind: KindControl, Length: 23},
		"length 4MiB+": {Kind: KindControl, Length: ObjectMaxLength + 1},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
		if _, err := DecodeObjectRef(r.Encode()); err == nil {
			t.Errorf("%s decoded", name)
		}
	}
	if _, err := DecodeObjectRef(ok.Encode()[:37]); !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated ref: %v", err)
	}
	if _, err := DecodeObjectRef(append(ok.Encode(), 0)); !errors.Is(err, ErrTrailing) {
		t.Fatalf("trailing ref: %v", err)
	}
	if err := ok.Expect(KindPlan); !errors.Is(err, ErrKindMismatch) {
		t.Fatalf("typed ref mismatch: %v", err)
	}
	obj, _ := EncodeObject(KindControl, []byte{9})
	r, _ := RefOf(obj)
	if err := r.Matches(obj); err != nil {
		t.Fatal(err)
	}
	other, _ := EncodeObject(KindControl, []byte{8})
	if err := r.Matches(other); !errors.Is(err, ErrRefMismatch) {
		t.Fatalf("other object matched: %v", err)
	}
}

func TestObjectRefSet(t *testing.T) {
	a := ObjectRef{Kind: KindPlan, Length: 24}
	b := ObjectRef{Kind: KindPlan, Length: 30}
	b.SHA256[0] = 1
	c := ObjectRef{Kind: KindControl, Length: 24}
	if err := CheckObjectRefSet([]ObjectRef{a, b, c}); err != nil {
		t.Fatal(err)
	}
	if err := CheckObjectRefSet([]ObjectRef{c, a}); !errors.Is(err, ErrUnsorted) {
		t.Fatalf("unsorted: %v", err)
	}
	if err := CheckObjectRefSet([]ObjectRef{a, a}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	conflict := a
	conflict.Length = 25
	if err := CheckObjectRefSet([]ObjectRef{a, conflict}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unequal bytes at one key: %v", err)
	}
}

func goodClosure(id byte, vols ...byte) ClosureKey {
	k := ClosureKey{Closure: fill(id), Version: 1}
	for _, v := range vols {
		k.Volumes = append(k.Volumes, fill(v))
	}
	return k
}

func TestPrimitiveNegatives(t *testing.T) {
	cases := map[string]struct {
		err  error
		want error
	}{
		"closure zero uuid":       {goodClosure(0, 1).Validate(), ErrZeroUUID},
		"closure zero volume":     {goodClosure(9, 0).Validate(), ErrZeroUUID},
		"closure no volumes":      {goodClosure(9).Validate(), ErrBound},
		"closure unsorted":        {goodClosure(9, 2, 1).Validate(), ErrUnsorted},
		"closure duplicate":       {goodClosure(9, 1, 1).Validate(), ErrDuplicate},
		"launch zero node":        {NodeLaunch{Incarnation: fill(1), Launch: fill(1)}.Validate(), ErrZeroUUID},
		"launch zero incarnation": {NodeLaunch{Node: fill(1), Launch: fill(1)}.Validate(), ErrZeroUUID},
		"principal empty":         {Principal{Realm: fill(1)}.Validate(), ErrBound},
		"principal 1025":          {Principal{Realm: fill(1), Subject: make([]byte, 1025)}.Validate(), ErrBound},
		"principal zero realm":    {Principal{Subject: []byte("u")}.Validate(), ErrZeroUUID},
		"time nanos":              {Time{Nanoseconds: 1e9}.Validate(), ErrValue},
		"file role 0":             {File{Role: 0, Home: fill(1), ID: fill(1)}.Validate(), ErrValue},
		"file role 7":             {File{Role: 7, Home: fill(1), ID: fill(1)}.Validate(), ErrValue},
		"file zero home":          {File{Role: FileCatalog, ID: fill(1)}.Validate(), ErrZeroUUID},
		"file over 1GiB":          {File{Role: FileCatalog, Home: fill(1), ID: fill(1), Length: MaxFileLength + 1}.Validate(), ErrBound},
	}
	for name, c := range cases {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: got %v, want %v", name, c.err, c.want)
		}
	}
	volumes := make([]byte, MaxClosureVolumes+1)
	for i := range volumes {
		volumes[i] = byte(i + 1)
	}
	if err := goodClosure(9, volumes...).Validate(); !errors.Is(err, ErrBound) {
		t.Errorf("65 volumes: %v", err)
	}
}

func TestFileSet(t *testing.T) {
	f := func(role uint8, home, id byte) File {
		return File{Role: role, Home: fill(home), ID: fill(id), Length: 1}
	}
	if err := CheckFileSet([]File{f(1, 1, 1), f(1, 1, 2), f(2, 1, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := CheckFileSet([]File{f(2, 1, 1), f(1, 1, 1)}); !errors.Is(err, ErrUnsorted) {
		t.Fatalf("unsorted: %v", err)
	}
	if err := CheckFileSet([]File{f(1, 1, 1), f(1, 1, 1)}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	conflict := f(1, 1, 1)
	conflict.Length = 2
	if err := CheckFileSet([]File{f(1, 1, 1), conflict}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unequal bytes at one key: %v", err)
	}
}

func TestScopeNegatives(t *testing.T) {
	ok := Scope{Closures: []ClosureKey{goodClosure(8, 1, 2), goodClosure(9, 3)}, Unavailable: []UUID{fill(4)}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]Scope{
		"unsorted closures":    {Closures: []ClosureKey{goodClosure(9, 3), goodClosure(8, 1)}},
		"duplicate closure":    {Closures: []ClosureKey{goodClosure(8, 1), goodClosure(8, 1)}},
		"closure two versions": {Closures: []ClosureKey{goodClosure(8, 1), {Closure: fill(8), Version: 2, Volumes: []UUID{fill(2)}}}},
		"shared volume":        {Closures: []ClosureKey{goodClosure(8, 1), goodClosure(9, 1)}},
		"unavailable overlap":  {Closures: []ClosureKey{goodClosure(8, 1)}, Unavailable: []UUID{fill(1)}},
		"unavailable unsorted": {Unavailable: []UUID{fill(5), fill(4)}},
		"unavailable zero":     {Unavailable: []UUID{{}}},
	}
	for name, s := range cases {
		if err := s.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func goodBudget() Budget {
	return Budget{
		TotalBytes: 1000,
		PerVolume: []VolumeBudget{
			{Volume: fill(1), Ceiling: 300, StopAt: 250, Reserve: 50},
			{Volume: fill(2), Ceiling: 200, StopAt: 100, Reserve: 10},
		},
		ReserveBytes: 100, QueueBytes: 100, GraphBytes: 100, ArchiveBytes: 100, StagingBytes: 100,
		Deadline: Time{Seconds: 1700000000},
	}
}

func TestBudgetNegatives(t *testing.T) {
	if err := goodBudget().Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		edit func(*Budget)
		want error
	}{
		"stop_at+reserve > ceiling": {func(b *Budget) { b.PerVolume[0].StopAt = 251 }, ErrBudget},
		"stop_at+reserve overflow": {func(b *Budget) {
			b.PerVolume[0].StopAt, b.PerVolume[0].Reserve = math.MaxUint64, 1
		}, ErrOverflow},
		"charges exceed total":   {func(b *Budget) { b.TotalBytes = 999 }, ErrBudget},
		"charges overflow":       {func(b *Budget) { b.TotalBytes, b.QueueBytes = math.MaxUint64, math.MaxUint64 }, ErrOverflow},
		"ceiling sum overflow":   {func(b *Budget) { b.PerVolume[1] = VolumeBudget{Volume: fill(2), Ceiling: math.MaxUint64} }, ErrOverflow},
		"unsorted volumes":       {func(b *Budget) { b.PerVolume[0], b.PerVolume[1] = b.PerVolume[1], b.PerVolume[0] }, ErrUnsorted},
		"duplicate volume":       {func(b *Budget) { b.PerVolume[1].Volume = fill(1) }, ErrDuplicate},
		"zero volume":            {func(b *Budget) { b.PerVolume[0].Volume = UUID{} }, ErrZeroUUID},
		"graph over 64MiB":       {func(b *Budget) { b.TotalBytes, b.GraphBytes = math.MaxUint32*4, MaxGraphBytes+1 }, ErrBound},
		"deadline nanos":         {func(b *Budget) { b.Deadline.Nanoseconds = 1e9 }, ErrValue},
		"no per-volume ceilings": {func(b *Budget) { b.PerVolume = nil }, ErrBound},
	}
	for name, c := range cases {
		b := goodBudget()
		b.PerVolume = append([]VolumeBudget(nil), b.PerVolume...)
		c.edit(&b)
		if err := b.Validate(); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

func TestBudgetCoversScope(t *testing.T) {
	withEntry := func(v VolumeBudget) Budget {
		b := goodBudget()
		b.PerVolume = append(append([]VolumeBudget(nil), b.PerVolume...), v)
		return b
	}
	closures := []ClosureKey{goodClosure(8, 1, 2)}
	cases := []struct {
		name  string
		b     Budget
		scope Scope
		ok    bool
	}{
		{"closure volumes", goodBudget(), Scope{Closures: closures}, true},
		{"unavailable with zero entry", withEntry(VolumeBudget{Volume: fill(3)}),
			Scope{Closures: closures, Unavailable: []UUID{fill(3)}}, true},
		{"unavailable without entry", goodBudget(),
			Scope{Closures: closures, Unavailable: []UUID{fill(3)}}, false},
		{"unavailable with nonzero ceiling", goodBudget(),
			Scope{Closures: []ClosureKey{goodClosure(8, 1)}, Unavailable: []UUID{fill(2)}}, false},
		{"missing closure volume", goodBudget(),
			Scope{Closures: []ClosureKey{goodClosure(8, 1, 2, 5)}}, false},
		// Same entry count, wrong volume: scope {1,5}, budget {1,2}.
		{"wrong volume same count", goodBudget(),
			Scope{Closures: []ClosureKey{goodClosure(8, 1, 5)}}, false},
	}
	for _, c := range cases {
		err := c.b.CheckScope(c.scope)
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrBudget) {
			t.Errorf("%s: got %v, want ErrBudget", c.name, err)
		}
	}
}

func TestVolumeBudgetCharge(t *testing.T) {
	v := VolumeBudget{Volume: fill(1), Ceiling: 300, StopAt: 250, Reserve: 50}
	used, err := v.Charge(200, 50)
	if err != nil || used != 250 {
		t.Fatalf("charge to stop_at: %d %v", used, err)
	}
	if _, err = v.Charge(250, 1); !errors.Is(err, ErrStopWrites) {
		t.Fatalf("charge past stop_at: %v", err)
	}
	if _, err = v.Charge(1, math.MaxUint64); !errors.Is(err, ErrOverflow) {
		t.Fatalf("charge overflow: %v", err)
	}
	if _, err = v.Charge(0, 0); !errors.Is(err, ErrValue) {
		t.Fatalf("zero charge: %v", err)
	}
	zero := VolumeBudget{Volume: fill(1)}
	if _, err = zero.Charge(0, 1); !errors.Is(err, ErrStopWrites) {
		t.Fatalf("zero ceiling must mean zero, not unlimited: %v", err)
	}
}

func TestPrimitiveRoundTrip(t *testing.T) {
	scope := Scope{Closures: []ClosureKey{goodClosure(8, 1, 2)}, Unavailable: []UUID{fill(3)}}
	files := []File{{Role: FileCatalog, Home: fill(1), ID: fill(2), Length: 7}}
	launch := NodeLaunch{Node: fill(1), Incarnation: fill(2), Launch: fill(3)}
	w := &writer{}
	w.scope(scope)
	w.budget(goodBudget())
	w.files(files)
	w.nodeLaunch(launch)
	r := &reader{b: w.b}
	gotScope, gotBudget, gotFiles, gotLaunch := r.scope(), r.budget(), r.files(), r.nodeLaunch()
	if err := r.finish(); err != nil {
		t.Fatal(err)
	}
	w2 := &writer{}
	w2.scope(gotScope)
	w2.budget(gotBudget)
	w2.files(gotFiles)
	w2.nodeLaunch(gotLaunch)
	if !bytes.Equal(w.b, w2.b) {
		t.Fatal("primitive round trip changed bytes")
	}
	// A count that cannot fit the remaining bytes fails as truncated.
	huge := []byte{0x00, 0x00, 0x00, MaxClosures}
	r = &reader{b: huge}
	r.scope()
	if !errors.Is(r.err, ErrTruncated) {
		t.Fatalf("oversized count: %v", r.err)
	}
	r = &reader{b: []byte{0xff, 0xff, 0xff, 0xff}}
	r.files()
	if !errors.Is(r.err, ErrBound) {
		t.Fatalf("count over cap: %v", r.err)
	}
}

// TestCountRefusesBeforeAllocation pins that an in-cap count larger than
// the remaining input fails without allocating the element slice.
func TestCountRefusesBeforeAllocation(t *testing.T) {
	short := []byte{0x00, 0x00, 0x10, 0x00} // 4096 files, no element bytes
	allocs := testing.AllocsPerRun(20, func() {
		r := reader{b: short}
		if r.files() != nil || !errors.Is(r.err, ErrTruncated) {
			panic("short file array accepted")
		}
	})
	if allocs != 0 {
		t.Fatalf("%v allocations before refusing a short array", allocs)
	}
}

func TestApprovalNegatives(t *testing.T) {
	cases := map[string]func(*Approval){
		"action 0":            func(a *Approval) { a.Action = 0 },
		"action 8":            func(a *Approval) { a.Action = 8 },
		"plan kind":           func(a *Approval) { a.Plan.Kind = KindControl },
		"plan length 23":      func(a *Approval) { a.Plan.Length = 23 },
		"zero registry":       func(a *Approval) { a.Registry = UUID{} },
		"zero cluster":        func(a *Approval) { a.Cluster = UUID{} },
		"zero transition":     func(a *Approval) { a.Transition = UUID{} },
		"zero admin host":     func(a *Approval) { a.AdminHost = UUID{} },
		"zero admin boot":     func(a *Approval) { a.AdminBoot = UUID{} },
		"zero connection":     func(a *Approval) { a.Connection = UUID{} },
		"zero nonce":          func(a *Approval) { a.Nonce = UUID{} },
		"zero key":            func(a *Approval) { a.KeyID = UUID{} },
		"empty subject":       func(a *Approval) { a.Approver.Subject = nil },
		"empty window":        func(a *Approval) { a.NotAfter = a.NotBefore },
		"reversed window":     func(a *Approval) { a.NotBefore, a.NotAfter = a.NotAfter, a.NotBefore },
		"not_after nanos":     func(a *Approval) { a.NotAfter.Nanoseconds = 1e9 },
		"zero audit ordinal":  func(a *Approval) { a.AuditOrdinal = 0 },
		"principal too large": func(a *Approval) { a.Approver.Subject = make([]byte, 1025) },
	}
	for name, edit := range cases {
		a := fixtureApproval()
		edit(&a)
		if _, err := EncodeApproval(a); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	payload, _ := EncodeApproval(fixtureApproval())
	if _, err := DecodeApproval(payload[:len(payload)-1]); !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated: %v", err)
	}
	if _, err := DecodeApproval(append(append([]byte(nil), payload...), 0)); !errors.Is(err, ErrTrailing) {
		t.Fatalf("trailing: %v", err)
	}
	bad := append([]byte(nil), payload...)
	bad[48+38] = 9 // action byte follows registry, cluster, transition, plan
	if _, err := DecodeApproval(bad); !errors.Is(err, ErrValue) {
		t.Fatalf("decoded action 9: %v", err)
	}
	// A valid envelope of another kind is not an Approval.
	plan, _ := EncodeObject(KindPlan, payload)
	if _, err := DecodeApprovalObject(plan); !errors.Is(err, ErrKindMismatch) {
		t.Fatalf("kind 2 object as approval: %v", err)
	}
}

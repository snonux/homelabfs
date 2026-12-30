package normalnode

// What a choice costs for a volume of many slots (task ad5, review of T11, H1). By hand, in the numbers of part 13, "What a
// report takes": HOMELABFS_CHOICE_SLOTS and HOMELABFS_CHOICE_BYTES are the writes, and what each of them has.

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// overwrites makes n slots: B and C each write their own file again and again.
func (w *lastWorld) overwrites(n, size int) {
	w.t.Helper()
	files := [2]fsapi.ObjectID{w.file(roleB, "b"), w.file(roleC, "c")}
	for k := range n - 2 {
		data := bytes.Repeat([]byte{byte(k)}, size)
		copy(data, fmt.Sprint(k))
		if r := w.done([]int{roleB, roleC}[k%2], fsapi.Command{Operation: fsapi.Write, Object: files[k%2], Data: data}); r.Code != fsapi.OK {
			w.t.Fatalf("write %d: %v", k, r.Code)
		}
	}
	w.net.settle()
}

// volume makes more slots out of the last two that were written, one of B and one of C: the same frames, each with the names,
// slots and revisions that it would have behind those before it. A keeps 64 claims at most, so a real world would need a
// checkpoint for each few slots, and 16,000 of them would take an hour.
type volume struct {
	t       *testing.T
	pattern []pattern // the frames of the two slots, each behind those that it names
	names   map[record.NormalRef]record.NormalRef
	next    map[record.OriginStream]uint64
	made    map[record.OriginStream][][]byte
	serial  uint64 // of the first slot of the pattern
	certs   [2]record.NormalRef
}

type pattern struct {
	raw []byte
	ref record.NormalRef
}

// volumeOf reads the whole journals of A, B and C.
func volumeOf(t *testing.T, all [][]byte, last uint64) *volume {
	t.Helper()
	v := &volume{t: t, names: map[record.NormalRef]record.NormalRef{}, next: map[record.OriginStream]uint64{}, made: map[record.OriginStream][][]byte{}, serial: last - 1}
	order := func(f record.NormalRecord) int { // by slot and then by what names what
		phase := map[string]int{"record.NormalGrant": 0, "record.OriginFragment": 1, "record.OriginChoice": 3, "record.SlotSelection": 5, "record.NormalResult": 6}[fmt.Sprintf("%T", f.Payload)]
		if a, ok := f.Payload.(record.MemoryAcceptance); ok {
			phase = map[uint8]int{1: 2, 2: 4, 3: 7}[a.Phase]
		}
		return int(slotOfFrame(t, f))*8 + phase
	}
	at := map[*byte]int{}
	for _, raw := range all {
		f, ref := v.decoded(raw)
		v.next[ref.Stream] = max(v.next[ref.Stream], ref.Sequence+1)
		serial := slotOfFrame(t, f)
		if serial == last-2 || serial == last {
			if _, ok := f.Payload.(record.SlotSelection); ok {
				v.certs[(serial-last+2)/2] = ref
			}
		}
		if serial >= last-1 {
			v.pattern, at[&raw[0]] = append(v.pattern, pattern{raw, ref}), order(f)
		}
	}
	slices.SortStableFunc(v.pattern, func(x, y pattern) int { return at[&x.raw[0]] - at[&y.raw[0]] })
	if len(v.pattern) != 16 {
		t.Fatalf("two slots have %d frames", len(v.pattern))
	}
	return v
}

func (v *volume) decoded(raw []byte) (record.NormalRecord, record.NormalRef) {
	f, err := record.DecodeNormal(raw)
	ref, also := record.NormalReference(raw)
	if err = errors.Join(err, also); err != nil {
		v.t.Fatal(err)
	}
	return f, ref
}

// slotOfFrame is the slot that f is about, 0 for none.
func slotOfFrame(t *testing.T, f record.NormalRecord) uint64 {
	switch p := f.Payload.(type) {
	case record.NormalGrant:
		return p.Slot.Serial
	case record.OriginFragment:
		g, err := record.DecodeNormal(p.GrantBytes)
		if err != nil {
			t.Fatal(err)
		}
		return slotOfFrame(t, g)
	case record.OriginChoice:
		return p.Slot.Serial
	case record.MemoryAcceptance:
		return p.Slot.Serial
	case record.SlotSelection:
		return p.Slot.Serial
	case record.NormalResult:
		return p.Selected.Slot.Serial
	}
	return 0
}

// moved puts what a frame says k patterns further.
func (v *volume) moved(x reflect.Value, k uint64) {
	switch p := x.Addr().Interface().(type) {
	case *record.NormalRef:
		if to, ok := v.names[*p]; ok {
			*p = to
		}
		return
	case *record.OrderedSlot:
		p.Serial += 2 * k
		return
	case *record.ObjectEdit:
		p.ExpectedRevision, p.After.Revision = p.ExpectedRevision+k, p.After.Revision+k
		return
	case *record.Authorization:
		p.ObjectRevision += k
		return
	}
	switch x.Kind() {
	case reflect.Struct:
		for i := range x.NumField() {
			v.moved(x.Field(i), k)
		}
	case reflect.Slice:
		for i := range x.Len() {
			if x.Type().Elem().Kind() == reflect.Uint8 {
				return
			}
			v.moved(x.Index(i), k)
		}
	case reflect.Pointer:
		if !x.IsNil() {
			v.moved(x.Elem(), k)
		}
	}
}

// grows makes the k-th pair of slots.
func (v *volume) grows(k uint64) {
	next := v.certs[1]
	if k > 1 {
		next = v.names[v.certs[1]]
	}
	v.names[v.certs[0]] = next
	grants := map[record.NormalRef][]byte{}
	for _, p := range v.pattern {
		f, _ := v.decoded(p.raw)
		if g, ok := f.Payload.(record.OriginFragment); ok {
			_, ref := v.decoded(g.GrantBytes)
			f.Payload = record.OriginFragment{GrantBytes: grants[v.names[ref]]}
		} else {
			payload := reflect.New(reflect.TypeOf(f.Payload)).Elem()
			payload.Set(reflect.ValueOf(f.Payload))
			v.moved(payload, k)
			f.Payload = payload.Interface()
		}
		f.Operation = v.operation(f.Operation, k)
		switch p := f.Payload.(type) {
		case record.NormalGrant:
			p.Operation = f.Operation
			f.Payload = p
		case record.MemoryAcceptance:
			if p.Phase > 1 {
				p.DurableThrough = p.Target.Sequence
			}
			f.Payload = p
		}
		f.Sequence = v.next[f.Stream]
		v.next[f.Stream]++
		raw, err := record.EncodeNormal(f)
		if err != nil {
			v.t.Fatalf("%T: %v", f.Payload, err)
		}
		_, ref := v.decoded(raw)
		if _, ok := f.Payload.(record.NormalGrant); ok {
			grants[ref] = raw
		}
		v.names[p.ref], v.made[f.Stream] = ref, append(v.made[f.Stream], raw)
	}
}

func (v *volume) operation(id record.UUID, k uint64) record.UUID {
	binary.BigEndian.PutUint32(id[:4], binary.BigEndian.Uint32(id[:4])+uint32(k))
	return id
}

// grow makes the volume of w one of n slots.
func (w *lastWorld) grow(n int) {
	w.t.Helper()
	const most = 40
	if n <= most {
		return
	}
	var all [][]byte
	for role, node := range w.nodes {
		w.journals[role].Crash()
		all = append(all, newReported(w.t, w.authority, w.journals[role], node.launch).frames()...)
	}
	v := volumeOf(w.t, all, most)
	for k := range uint64(n-most) / 2 {
		v.grows(k + 1)
	}
	for role, node := range w.nodes {
		for stream, frames := range v.made {
			if stream.Origin != node.launch.Node {
				continue
			}
			j, err := NewSharedJournals(w.journals[role], segment.OriginLimits{}).Journal(w.t.Context(), stream)
			for i := 0; err == nil && i < len(frames); i++ {
				_, err = j.Append(w.t.Context(), frames[i])
			}
			if err != nil {
				w.t.Fatal(err)
			}
		}
	}
}

// live is the heap that the last collection left.
func live() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// costs runs f, and gives how long it took and how much more of the heap was in use at once than before. The collector works
// more often meanwhile, so that no garbage is counted.
func costs(f func()) (time.Duration, uint64) {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	before, most, end, over := live(), live(), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		for tick := time.NewTicker(5 * time.Millisecond); ; {
			select {
			case <-end:
				tick.Stop()
				return
			case <-tick.C:
				most = max(most, live())
			}
		}
	}()
	begin := time.Now()
	f()
	took := time.Since(begin)
	close(end)
	<-over
	return took, most - before
}

func TestAChoiceOfManySlots(t *testing.T) {
	number := func(name string, otherwise int) int {
		n, _ := strconv.Atoi(os.Getenv(name))
		return cmp.Or(n, otherwise)
	}
	slots, size := number("HOMELABFS_CHOICE_SLOTS", 300), number("HOMELABFS_CHOICE_BYTES", 12)
	w := newLastWorld(t, 971, func(rc *RoleConfig) {
		rc.Limits = ledgerLimits(1024)
	})
	w.whole = true
	w.overwrites(min(slots, 40), size)
	_ = w.p.closeStore()
	w.grow(slots)
	b, c := w.reported()
	x, ok := w.chooses(b, c, 1)
	if !ok {
		t.Fatal("nothing was selected")
	}
	r := x.at(0)
	r.settings.limits = ledgerLimits(32768) // as of a daemon
	took, heap := costs(func() {
		if _, err := r.pair(t.Context(), x.q.Survey); err != nil {
			t.Fatal(err)
		}
	})
	d, err := r.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d slots of %d bytes, %d MiB of work", slots, size, (r.mostWork()-d.left)>>20)
	t.Logf("the disk read and compared: %v, %d MiB", took, heap>>20)
	d = nil
	var says record.ReportChosen
	for _, what := range []string{"the first ask", "the same again"} {
		took, heap = costs(func() { says, err = x.says(record.ReportSelect, 0) })
		if err != nil || says.Through != uint64(slots) {
			t.Fatalf("%+v %v", says, err)
		}
		t.Logf("%s: %v, %d MiB", what, took, heap>>20)
	}
}

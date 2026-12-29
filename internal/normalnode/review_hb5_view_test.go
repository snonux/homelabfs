package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// flushed writes the receiver checkpoints of every node.
func (v *viewWorld) flushed() {
	v.t.Helper()
	for i := range v.svc {
		if err := v.svc[i].current().receiver.Flush(v.t.Context()); err != nil {
			v.t.Fatal(err)
		}
	}
}

// mixedViews is a volume to which B and C wrote, whose journals also have the receiver
// checkpoints of each node between the slots, as in the daemon.
func mixedViews(t *testing.T, seed uint64) (v *viewWorld, last uint64) {
	t.Helper()
	v = newViewWorld(t, seed)
	for i, c := range v.svc { // checkpoints without a pause between them
		c.o.Interval = time.Nanosecond
		if err := c.end(); err != nil {
			t.Fatal(err)
		}
		v.begins(i)
	}
	for i, who := range []int{roleC, roleB, roleC, roleB} {
		v.writes(who, fmt.Sprint("file ", i))
		last = v.seen()
		for n := range v.nodes {
			v.fed(n)
		}
		v.flushed()
	}
	for n := range v.nodes {
		v.fed(n)
	}
	v.flushed()
	return v, last
}

type heldFrame struct {
	name string
	ref  record.NormalRef
}

// framesOnDisk are all frames in the copies and the own journal of node i.
func (v *viewWorld) framesOnDisk(i int) (out []heldFrame) {
	v.t.Helper()
	for name, raw := range diskFiles(v.t, v.hook[i].Simulator) {
		if !strings.HasSuffix(name, ".hfsn") || !strings.HasPrefix(name, "replica-v3/") && !strings.HasPrefix(name, "origin-v3/") {
			continue
		}
		ref, err := record.NormalReference([]byte(raw))
		if err != nil {
			v.t.Fatal(name, err)
		}
		out = append(out, heldFrame{name, ref})
	}
	slices.SortFunc(out, func(x, y heldFrame) int { return strings.Compare(x.name, y.name) })
	return out
}

func (v *viewWorld) nameOf(launch record.UUID) string {
	for i, n := range v.nodes {
		if n.launch.Node == launch {
			return string("ABC"[i])
		}
	}
	return "?"
}

// Every frame of the prefix that the answer speaks of is lost once. Either the inspection
// says so, or it states positions that the disk does not have.
//
// An answer says that this disk has A's journal "without a gap up to the slot's certificate,
// which is read now" (docs/design/Lab-mount.md), and that the node confirmed that "with a
// synced receiver checkpoint in its own journal".
func TestReviewInspectionWithAHoleInTheJournals(t *testing.T) {
	v, last := mixedViews(t, 9101)
	for _, i := range []int{roleB, roleC, roleA} {
		good, err := v.svc[i].InspectReplica(t.Context(), v.volume(), last)
		if err != nil || good.Digest != v.want[last] {
			t.Fatal(i, good, err)
		}
		ck, err := v.svc[i].current().receiver.Checkpoints()
		if err != nil {
			t.Fatal(err)
		}
		inA, confirms := 0, 0
		for _, f := range v.framesOnDisk(i) {
			disk := v.hook[i].Simulator
			if err := disk.Rename(t.Context(), f.name, f.name+".gone"); err != nil {
				t.Fatal(err)
			}
			got, err := v.svc[i].InspectReplica(t.Context(), v.volume(), last)
			if back := disk.Rename(t.Context(), f.name+".gone", f.name); back != nil {
				t.Fatal(back)
			}
			if err != nil {
				if got != (ReplicaInspection{}) {
					t.Error("an error beside an answer")
				}
				continue
			}
			if got.Digest != good.Digest {
				t.Errorf("node %d: another digest without %s", i, f.name)
			}
			what := fmt.Sprintf("node %s without frame %d (kind %v) of %s's journal", v.nameOf(v.nodes[i].launch.Node), f.ref.Sequence, f.ref.Kind, v.nameOf(f.ref.Stream.Origin))
			if f.ref.Stream == good.Certificate.Stream && f.ref.Sequence < good.Certificate.Sequence {
				inA++
				t.Logf("%s: received %d, durable %d, journal %d", what, got.Received, got.Durable, got.JournalReceived)
			}
			for _, k := range ck {
				if k.Stream == good.Certificate.Stream && k.Ref == f.ref {
					confirms++
					t.Logf("%s, the checkpoint that confirms A's: durable %d", what, got.Durable)
				}
			}
		}
		if inA != 0 {
			t.Errorf("node %d: %d answers say that A's journal is here without a gap, and a frame below the certificate was gone", i, inA)
		}
		if confirms != 0 {
			t.Errorf("node %d: an answer says durable, and the receiver checkpoint that says so was gone from the disk", i)
		}
	}
}

// One byte in the middle of every frame of B's disk, once each: an error or A's digest.
func TestReviewInspectionWithOneWrongByte(t *testing.T) {
	v, last := mixedViews(t, 9102)
	disk := v.hook[roleB].Simulator
	flip := func(name string, at int, b byte) {
		f, err := disk.Open(t.Context(), name, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteAt(t.Context(), []byte{b}, int64(at))
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	files := diskFiles(t, disk)
	missed := map[string]int{}
	slots := []uint16{record.NormalGrantKind, record.NormalFragmentKind, record.NormalChoiceKind, record.NormalAcceptanceKind, record.NormalSelectionKind, record.NormalResultKind}
	caught := 0
	for _, f := range v.framesOnDisk(roleB) {
		raw := files[f.name]
		at := len(raw) / 2
		flip(f.name, at, raw[at]^0x40)
		s, cut, err := v.svc[roleB].replicaView(t.Context(), last)
		if err == nil {
			missed[fmt.Sprintf("%s kind %v", v.nameOf(f.ref.Stream.Origin), f.ref.Kind)]++
			if slices.Contains(slots, f.ref.Kind) {
				t.Errorf("not noticed: %s", f.name)
			}
			if cut.Slot.Serial != last {
				t.Error("another cut")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		} else {
			caught++
		}
		got, err := v.svc[roleB].InspectReplica(t.Context(), v.volume(), last)
		if err == nil && got.Digest != v.want[last] || err != nil && got != (ReplicaInspection{}) {
			t.Errorf("%s: %+v, %v", f.name, got, err)
		}
		flip(f.name, at, raw[at])
		v.unused(roleB)
	}
	t.Logf("%d caught; not read at all: %v", caught, missed)
	v.shows(roleB, last)
}

// changedFields changes one leaf of x after the other, by a copy. x has no pointer that is shared.
func changedFields(x reflect.Value, path string, visit func(path string)) {
	switch x.Kind() {
	case reflect.Struct:
		for i := range x.NumField() {
			if x.Type().Field(i).IsExported() {
				changedFields(x.Field(i), path+"."+x.Type().Field(i).Name, visit)
			}
		}
	case reflect.Array:
		if x.Type().Elem().Kind() == reflect.Uint8 {
			old := x.Index(0).Uint()
			x.Index(0).SetUint(old ^ 0x10)
			visit(path)
			x.Index(0).SetUint(old)
		}
	case reflect.Slice:
		if x.Type().Elem().Kind() == reflect.Uint8 {
			old := reflect.ValueOf(slices.Clone(x.Bytes()))
			x.Set(reflect.ValueOf(append(slices.Clone(x.Bytes()), 'x')).Convert(x.Type()))
			visit(path + "+x")
			x.Set(old.Convert(x.Type()))
			return
		}
		for i := range x.Len() {
			changedFields(x.Index(i), fmt.Sprintf("%s[%d]", path, i), visit)
		}
		if x.Len() > 0 {
			old := reflect.MakeSlice(x.Type(), x.Len(), x.Len())
			reflect.Copy(old, x)
			x.Set(old.Slice(0, x.Len()-1))
			visit(path + " shorter")
			x.Set(reflect.Append(old.Slice(0, old.Len()), old.Index(0)))
			visit(path + " longer")
			x.Set(old)
		}
	case reflect.Pointer:
		if !x.IsNil() {
			old := x.Elem().Interface()
			fresh := reflect.New(x.Type().Elem())
			fresh.Elem().Set(reflect.ValueOf(old))
			before := x.Interface()
			x.Set(fresh)
			changedFields(x.Elem(), path+"*", visit)
			x.SetZero()
			visit(path + "=nil")
			x.Set(reflect.ValueOf(before))
		}
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uint:
		old := x.Uint()
		x.SetUint(old + 1)
		visit(path)
		x.SetUint(old)
	case reflect.Int, reflect.Int32, reflect.Int64:
		old := x.Int()
		x.SetInt(old + 1)
		visit(path)
		x.SetInt(old)
	case reflect.Bool:
		x.SetBool(!x.Bool())
		visit(path)
		x.SetBool(!x.Bool())
	case reflect.String:
		old := x.String()
		x.SetString(old + "x")
		visit(path)
		x.SetString(old)
	}
}

// looseHistory puts another frame in place of one that no other frame names by its hash until
// it is found: the result, with a receipt for it, or the receipt.
type looseHistory struct {
	*replicaHistory
	from  record.NormalRef
	frame []byte
	ref   record.NormalRef
	then  *looseHistory
}

func (h *looseHistory) swap(raw []byte) []byte {
	for x := h; x != nil; x = x.then {
		if ref, err := record.NormalReference(raw); err == nil && ref == x.from {
			return x.frame
		}
	}
	return raw
}

func (h *looseHistory) Frame(ref record.NormalRef) ([]byte, bool) {
	for x := h; x != nil; x = x.then {
		if ref == x.ref {
			return x.frame, true
		}
	}
	return h.replicaHistory.Frame(ref)
}

func (h *looseHistory) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	raw, ok := h.replicaHistory.After(ref, func(f record.NormalRecord) bool {
		raw, err := record.EncodeNormal(f)
		if err != nil {
			return false
		}
		f, err = record.DecodeNormal(h.swap(raw))
		return err == nil && match(f)
	})
	if !ok {
		return nil, false
	}
	return h.swap(raw), true
}

// The chain from A's word binds every frame by its hash but two: the origin's result, which
// only its receipt names, and that receipt. Every field of the two is changed, one at a time,
// in slot 1 and in a later one.
func TestReviewEveryFieldOfTheLooseFrames(t *testing.T) {
	v, last := mixedViews(t, 9103)
	r, err := v.svc[roleB].newViewRun(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	baseline, hash, err := r.baseline(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	claims := v.everyClaim()
	cut := claims[last-1].Evidence.Selected
	base := func() *replicaHistory {
		h, err := newReplicaHistory(t.Context(), r.wholeCopy, r.round.own, nil)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	replay := func(h *looseHistory) error {
		s, err := r.replay(t.Context(), cut, baseline, hash, h)
		if err == nil {
			got, err := viewdigest.Inspect(t.Context(), s, v.volume(), cut)
			if err != nil || got.Digest != v.want[last] {
				t.Errorf("another digest: %+v, %v", got, err)
			}
			closeReplicaView(t, s)
		} else if s != nil {
			t.Error("a view beside an error")
		}
		v.unused(roleB)
		return err
	}
	encoded := func(f record.NormalRecord) ([]byte, record.NormalRef, bool) {
		raw, err := record.EncodeNormal(f)
		if err != nil {
			return nil, record.NormalRef{}, false
		}
		ref, err := record.NormalReference(raw)
		return raw, ref, err == nil
	}
	if err := replay(&looseHistory{replicaHistory: base()}); err != nil {
		t.Fatal(err)
	}
	tried, invalid := 0, 0
	var accepted []string
	for _, slot := range []int{0, 1, 2} {
		e := claims[slot].Evidence
		resultRef, receiptRef := e.Sources[0].Last, e.Acceptances[1]
		read := func(ref record.NormalRef) record.NormalRecord {
			raw, ok := base().Frame(ref)
			if !ok {
				t.Fatal("no frame")
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		for _, which := range []string{"receipt", "result"} {
			from := map[string]record.NormalRef{"receipt": receiptRef, "result": resultRef}[which]
			f := read(from)
			x := reflect.New(reflect.TypeOf(f)).Elem()
			x.Set(reflect.ValueOf(f))
			try := func(path string) {
				raw, ref, ok := encoded(x.Interface().(record.NormalRecord))
				if !ok {
					invalid++
					return
				}
				h := &looseHistory{replicaHistory: base(), from: from, frame: raw, ref: ref}
				if which == "result" { // with a receipt that names the changed one
					rc := read(receiptRef)
					p := rc.Payload.(record.MemoryAcceptance)
					p.Dependencies = slices.Clone(p.Dependencies)
					for i, d := range p.Dependencies {
						if d == p.Target {
							p.Dependencies[i] = ref
						}
					}
					p.Target = ref
					rc.Payload = p
					raw, ref, ok := encoded(rc)
					if !ok {
						invalid++
						return
					}
					h.then = &looseHistory{from: receiptRef, frame: raw, ref: ref}
				}
				tried++
				if err := replay(h); err == nil {
					accepted = append(accepted, fmt.Sprintf("slot %d, %s%s", slot+1, which, path))
				}
			}
			for i := range x.NumField() {
				name := x.Type().Field(i).Name
				if name != "Payload" {
					changedFields(x.Field(i), "."+name, try)
					continue
				}
				p := reflect.New(x.Field(i).Elem().Type()).Elem()
				p.Set(x.Field(i).Elem())
				changedFields(p, ".Payload", func(path string) {
					old := x.Field(i).Elem()
					x.Field(i).Set(p)
					try(path)
					x.Field(i).Set(old)
				})
			}
		}
	}
	t.Logf("%d changed frames, %d that do not encode; accepted: %s", tried, invalid, strings.Join(accepted, "; "))
	if tried < 40 {
		t.Error("too few")
	}
	for _, a := range accepted { // each with the right digest, see replay
		// The time of writing and A's durable end say nothing of the write. A frame whose sequence
		// is not that of its file ends the search in a real journal (OriginCursor.Next).
		if !strings.Contains(a, ".Observed.") && !strings.HasSuffix(a, ".DurableThrough") && !strings.HasSuffix(a, "receipt.Sequence") {
			t.Errorf("taken with a changed field: %s", a)
		}
	}
}

// The origin of a slot that A selected and does not show has the certificate, all frames, and
// even its own part in the slot. It has no more word than B.
func TestReviewOriginOfWhatIsOnlySelected(t *testing.T) {
	v := newViewWorld(t, 9104)
	v.writes(roleC, "one")
	v.seen()
	cl := v.closureOfA()
	read, err := cl.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, err := v.create(roleC, "two")
	if err != nil {
		t.Fatal(err)
	}
	ac := v.ac
	v.until("the publication fails", func() bool { return !v.nodes[roleA].r.SessionReady(ac) })
	v.fed(roleC)
	v.net.open(roleA, roleC) // a new session, whose manifest is A's word again
	v.fed(roleC)
	v.clients[roleC].timeout = 100 * time.Millisecond
	s, _, err := v.svc[roleC].replicaView(t.Context(), 2)
	if s != nil || err == nil {
		t.Fatal("rebuilt a slot that A does not show")
	}
	t.Log(err)
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	if sc, ok := v.nodes[roleC].r.SessionWith(v.authority.Sequencer.Node); ok {
		v.nodes[roleC].r.CloseSession(sc)
	}
	_ = v.code(r)
}

// Two words of A that contradict each other within the chain, not at its end: the one that the
// last rebuild remembers names another certificate for slot 2 than the chain of the new one.
func TestReviewRememberedWordAgainstTheChain(t *testing.T) {
	v, last := mixedViews(t, 9105)
	c := v.svc[roleB]
	v.shows(roleB, last)
	bad := v.everyClaim()[1].Evidence.Selected
	bad.Certificate = v.everyClaim()[0].Evidence.Selected.Certificate // a real frame of A, of another slot
	c.views.told = &bad
	if s, _, err := c.replicaView(t.Context(), 2); s != nil || err == nil {
		t.Error("a remembered word that A's chain contradicts was taken")
	} else {
		t.Log(err)
	}
	bad.Slot.Authority[0] ^= 1 // of another authority: dropped
	c.views.told = &bad
	v.shows(roleB, 2)
}

// The round ends while the inspection reads the certificate, behind the rebuild. views.stop
// does not wait for that part. No answer, and no wait.
func TestReviewRoundEndsBehindTheRebuild(t *testing.T) {
	v, last := mixedViews(t, 9106)
	c := v.svc[roleB]
	view := c.replicaView
	var once sync.Once
	c.viewer = func(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, error) {
		s, cut, err := view(ctx, slot)
		once.Do(func() {
			ended := make(chan error, 1)
			go func() { ended <- c.end() }()
			select {
			case err := <-ended:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Error("the end of the round waits for an inspection that is behind its rebuild")
			}
			v.begins(roleB)
		})
		return s, cut, err
	}
	got, err := c.InspectReplica(t.Context(), v.volume(), last)
	if err == nil || got != (ReplicaInspection{}) {
		t.Fatal(got, err)
	}
	t.Log(err)
	v.unused(roleB)
	v.flushed()
	if got, err = c.InspectReplica(t.Context(), v.volume(), last); err != nil {
		// The new lifetime of the round has no checkpoint of its own yet, or has: both are fine.
		if !errors.Is(err, ErrNotReady) {
			t.Fatal(err)
		}
	} else if got.Digest != v.want[last] {
		t.Fatal(got)
	}
}

// Many inspections at once, with installs and ends of rounds between them: nothing hangs and
// the budget comes back.
func TestReviewInspectionsAcrossRounds(t *testing.T) {
	v, last := mixedViews(t, 9107)
	c := v.svc[roleB]
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var right, wrong atomic.Int64
	for range 3 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				ctx, end := context.WithTimeout(context.Background(), 2*time.Second)
				got, err := c.InspectReplica(ctx, v.volume(), last)
				end()
				switch {
				case err == nil && got.Digest == v.want[last]:
					right.Add(1)
				case err == nil || got != (ReplicaInspection{}):
					t.Error(got, err)
				default:
					wrong.Add(1)
				}
			}
		})
	}
	for n := range 30 {
		time.Sleep(time.Duration(n) * 4 * time.Millisecond)
		if err := c.end(); err != nil {
			t.Error(err)
		}
		v.begins(roleB)
		if err := c.current().receiver.Flush(t.Context()); err != nil {
			t.Error(err)
		}
	}
	v.until("an inspection gets through", func() bool { return right.Load() > 0 })
	close(stop)
	wg.Wait()
	t.Log(right.Load(), "right,", wrong.Load(), "refused")
	v.unused(roleB)
	v.shows(roleB, last)
}

// Every method of a replayed view that changes it. It serves nobody, so the point is only that
// nothing makes it another view than the one that was rebuilt, and that Close gives all back.
func TestReviewReplayedViewTakesNothing(t *testing.T) {
	v, last := mixedViews(t, 9109)
	s, cut, err := v.svc[roleB].replicaView(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	ctx, a := t.Context(), v.closureOfA().view
	before, err := viewdigest.Inspect(ctx, s, v.volume(), cut)
	if err != nil {
		t.Fatal(err)
	}
	v.writes(roleC, "later")
	v.net.settle()
	claims := a.Claims()
	next, old := claims[len(claims)-1], s.Claims()[0]
	var ids []fsapi.UUID
	for _, c := range s.Claims() {
		ids = append(ids, c.Stage.Claim)
	}
	_, staged := s.Stage(ctx, next.Stage)
	_, reserved := s.ReserveTransaction(ctx, fsapi.UUID{9})
	for name, err := range map[string]error{
		"stage the next write of A": staged,
		"reserve a transaction":     reserved,
		"unstage":                   s.Unstage(old.Stage.Claim, old.Digest),
		"select the next":           s.Select(ctx, *next.Evidence),
		"publish the next":          s.Publish(ctx, *next.Evidence),
		"mark backing":              s.MarkBacking(ctx, cut, false, []byte("x")),
		"mark durable":              s.MarkBacking(ctx, cut, true, []byte("x")),
		"retire":                    s.Retire(ctx, cut, ids, []byte("x")),
	} {
		t.Logf("%s: %v", name, err)
		if err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if err := s.ReserveIdentity(ctx, fsapi.UUID{7}, fsapi.ObjectID{}); err == nil {
		t.Error("an identity was reserved")
	}
	after, err := viewdigest.Inspect(ctx, s, v.volume(), cut)
	if err != nil || after != before {
		t.Fatal(after, err)
	}
	o, err := s.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); !errors.Is(err, fsapi.Busy) {
		t.Error("closed beside a reader", err)
	}
	if err := errors.Join(o.Close(), s.Close()); err != nil {
		t.Fatal(err)
	}
	v.unused(roleB)
	if err := a.Close(); !errors.Is(err, fsapi.Busy) {
		t.Error("a serving view with claims closes", err)
	}
	if s, err := logicalview.ReplayGenesis(ctx, logicalview.Config{}, logicalview.GenesisReplay{}); s != nil || err == nil {
		t.Error("a replay without checks")
	}
}

// The start of the chain: a certificate of slot 2 without one before it, one of slot 1 with
// one, and a replay whose suffix begins with slot 2.
func TestReviewStartOfTheChain(t *testing.T) {
	v, _ := mixedViews(t, 9110)
	r, err := v.svc[roleB].newViewRun(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	baseline, hash, err := r.baseline(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h, err := newReplicaHistory(t.Context(), r.wholeCopy, r.round.own, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims := v.everyClaim()
	forge := func(i int, change func(*record.SlotSelection)) (*looseHistory, record.SelectedRef) {
		cut := claims[i].Evidence.Selected
		f, err := record.DecodeNormal(claims[i].Evidence.Proof)
		if err != nil {
			t.Fatal(err)
		}
		p := f.Payload.(record.SlotSelection)
		change(&p)
		f.Payload = p
		raw, err := record.EncodeNormal(f)
		if err != nil {
			t.Log("does not encode:", err)
			return nil, cut
		}
		if cut.Certificate, err = record.NormalReference(raw); err != nil {
			t.Fatal(err)
		}
		return &looseHistory{replicaHistory: h, frame: raw, ref: cut.Certificate}, cut
	}
	for name, x := range map[string]struct {
		slot   int
		change func(*record.SlotSelection)
	}{
		"slot 2 without a slot before it": {1, func(p *record.SlotSelection) { p.Predecessor = nil }},
		"slot 3 after slot 1":             {2, func(p *record.SlotSelection) { c := claims[0].Evidence.Selected; p.Predecessor = &c }},
		"slot 1 after slot 2":             {0, func(p *record.SlotSelection) { c := claims[1].Evidence.Selected; p.Predecessor = &c }},
		"slot 1 after slot 0":             {0, func(p *record.SlotSelection) { c := claims[1].Evidence.Selected; c.Slot.Serial = 0; p.Predecessor = &c }},
	} {
		forged, cut := forge(x.slot, x.change)
		if forged == nil {
			continue
		}
		s, err := r.replay(t.Context(), cut, baseline, hash, forged)
		if s != nil || err == nil {
			t.Errorf("%s: rebuilt", name)
		}
		t.Log(name, err)
		v.unused(roleB)
	}

	// A suffix from slot 2 on, to the store itself, with a check that takes everything.
	suffix, err := fsservice.GenesisSuffix(hash, claims[2].Evidence.Selected, 8, h)
	if err != nil {
		t.Fatal(err)
	}
	inner := suffix.Next
	for name, next := range map[string]func(context.Context, int, storage.Image) (logicalview.Claim, error){
		"from slot 2 on": func(ctx context.Context, i int, b storage.Image) (logicalview.Claim, error) {
			return inner(ctx, min(i+1, 2), b)
		},
		"slot 1 twice": func(ctx context.Context, i int, b storage.Image) (logicalview.Claim, error) {
			return inner(ctx, max(i-1, 0), b)
		},
	} {
		budget, err := viewBudgetFor(r.cfg.Limits.WithDefaults())
		if err != nil {
			t.Fatal(err)
		}
		verifier, err := verify.New(verify.Config{Authority: r.a, Frames: h, Delegate: viewTrust{}})
		if err != nil {
			t.Fatal(err)
		}
		bad := suffix
		bad.Next = next
		s, err := logicalview.ReplayGenesis(t.Context(), logicalview.Config{Authority: r.a, Generation: fsapi.UUID{5}, Baseline: []storage.Snapshot{baseline}, Budget: budget, Verifier: verifier, Limits: r.cfg.Limits.WithDefaults()},
			logicalview.GenesisReplay{Suffix: bad, Check: func(context.Context, storage.Image, logicalview.Claim) error { return nil }, Confirm: func(context.Context) error { return nil }})
		if s != nil || err == nil {
			t.Errorf("%s: rebuilt", name)
		}
		t.Log(name, err)
		if budget.Usage() != (admission.Usage{}) {
			t.Errorf("%s: a failed replay keeps %+v", name, budget.Usage())
		}
	}
}

// A copy that is in conflict with what its creator sent, though no asked slot needs it.
func TestReviewInspectionBesideAConflict(t *testing.T) {
	v := newViewWorld(t, 9108)
	for _, name := range []string{"one", "two"} {
		v.writes(roleB, name)
	}
	v.seen()
	v.writes(roleC, "three")
	last := v.seen()
	v.fed(roleB)
	v.flushed()
	var c record.NormalRef
	for _, f := range v.framesOnDisk(roleB) {
		if f.ref.Stream.Origin == v.nodes[roleC].launch.Node {
			c = f.ref
		}
	}
	src, err := v.svc[roleB].current().receiver.Copy(c.Stream)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := src.Read(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	f.Operation[3] ^= 1
	other, err := record.EncodeNormal(f)
	if err != nil {
		t.Skip("no such frame", err)
	}
	if _, err := v.svc[roleB].ingest(t.Context(), v.nodes[roleC].launch.Node, other); err != nil {
		t.Log("the conflict:", err)
	}
	if got, err := v.svc[roleB].InspectReplica(t.Context(), v.volume(), last); err == nil {
		t.Error("slot 3 needs the copy in conflict", got)
	}
	got, err := v.svc[roleB].InspectReplica(t.Context(), v.volume(), 2)
	if err == nil { // F3 of the review; before the fix it was answered
		t.Error("slot 2 needs nothing of C, but the answer hides the conflict", got)
	}
}

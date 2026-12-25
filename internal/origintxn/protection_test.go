package origintxn

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// forged is A's chain with some records edited and every later record encoded
// again over the new references. All its hashes and codec rules hold, so only
// a graph rule can refuse it.
type forged struct {
	t        testing.TB
	from     *Sequencer
	edit     func(*record.NormalRecord)
	refs     map[record.NormalRef]record.NormalRef
	frames   map[record.NormalRef][]byte
	accepted map[record.NormalRef]record.NormalRef
}

func forge(t testing.TB, s *Sequencer, edit func(*record.NormalRecord)) *forged {
	t.Helper()
	f := &forged{t: t, from: s, edit: edit, refs: map[record.NormalRef]record.NormalRef{}, frames: map[record.NormalRef][]byte{}, accepted: map[record.NormalRef]record.NormalRef{}}
	for _, grant := range s.Issued() {
		accept, ok := s.ResultAcceptance(grant)
		if !ok {
			t.Fatalf("no result acceptance for %v", grant)
		}
		f.accepted[f.ref(grant)] = f.ref(accept)
	}
	return f
}

func (f *forged) Frame(ref record.NormalRef) ([]byte, bool) { b, ok := f.frames[ref]; return b, ok }

func (f *forged) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	ref, ok := f.accepted[grant]
	return ref, ok
}

// ref encodes the frame old names, after everything it depends on.
func (f *forged) ref(old record.NormalRef) record.NormalRef {
	if ref, ok := f.refs[old]; ok {
		return ref
	}
	raw, ok := f.from.Frame(old)
	if !ok {
		f.t.Fatalf("no frame %v", old)
	}
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	payload := reflect.New(reflect.TypeOf(rec.Payload)).Elem()
	payload.Set(reflect.ValueOf(rec.Payload))
	f.replace(payload)
	rec.Payload = payload.Interface()
	if part, ok := rec.Payload.(record.OriginFragment); ok {
		grant, err := record.NormalReference(part.GrantBytes)
		if err != nil {
			f.t.Fatal(err)
		}
		rec.Payload = record.OriginFragment{GrantBytes: f.frames[f.ref(grant)]}
	}
	if f.edit != nil {
		f.edit(&rec)
	}
	if raw, err = record.EncodeNormal(rec); err != nil {
		f.t.Fatalf("encode forged %T: %v", rec.Payload, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	f.refs[old], f.frames[ref] = ref, raw
	return ref
}

func (f *forged) replace(v reflect.Value) {
	switch {
	case v.Type() == reflect.TypeFor[record.NormalRef]():
		v.Set(reflect.ValueOf(f.ref(v.Interface().(record.NormalRef))))
	case v.Kind() == reflect.Pointer && !v.IsNil():
		f.replace(v.Elem())
	case v.Kind() == reflect.Struct:
		for i := range v.NumField() {
			f.replace(v.Field(i))
		}
	case v.Kind() == reflect.Slice && v.Type().Elem().Kind() != reflect.Uint8:
		for i := range v.Len() {
			f.replace(v.Index(i))
		}
	}
}

// cut is the selected cut of the n-th grant of a kind (n from 1).
func (f *forged) cut(kind uint16, n int) record.SelectedRef {
	f.t.Helper()
	for _, old := range f.from.Issued() {
		if old.Kind != kind {
			continue
		}
		if n--; n > 0 {
			continue
		}
		grant := f.ref(old)
		for ref, raw := range f.frames {
			rec, err := record.DecodeNormal(raw)
			if err != nil {
				f.t.Fatal(err)
			}
			if s, ok := rec.Payload.(record.SlotSelection); ok && s.Grant == grant {
				return record.SelectedRef{Slot: s.Slot, Certificate: ref}
			}
		}
	}
	f.t.Fatalf("no selected grant of kind %d", kind)
	return record.SelectedRef{}
}

func (f *forged) check(cut record.SelectedRef, previous *record.SelectedRef) (record.CommittedTxn, error) {
	return record.VerifyTxnCommitted(f.from.hash, f.from.cfg.Authority.Sequencer, cut, previous, f)
}

func committedRig(t *testing.T, origin func(*rig) record.Launch, moves int) *rig {
	t.Helper()
	r := newRig(t, BugNone)
	o := origin(r)
	r.setup(o)
	for n := range moves {
		r.execute(o, uint64(n+1), "b")
		r.run()
	}
	r.clean()
	return r
}

func outsideOrigin(r *rig) record.Launch { return r.lw }

func TestCommittedTransactionIsProvenFromItsOwnSlots(t *testing.T) {
	for name, origin := range map[string]func(*rig) record.Launch{"outside": outsideOrigin, "owner": func(r *rig) record.Launch { return r.la }} {
		t.Run(name, func(t *testing.T) {
			r := committedRig(t, origin, 2)
			f := forge(t, r.seq, nil)
			first, second := f.cut(record.TxnCompleteKind, 1), f.cut(record.TxnCompleteKind, 2)
			if _, err := f.check(first, nil); err != nil {
				t.Fatalf("first: %v", err)
			}
			got, err := f.check(second, &first)
			if err != nil {
				t.Fatalf("second: %v", err)
			}
			plan, _ := r.planner.Plan(record.TxnID{}, record.OriginalRequest{}, record.Credentials{})
			if got.ID.Request.Number != 2 || got.Generation != 3+12+10 || got.Source != plan.Source || len(got.Domains) != len(r.domains) || got.Complete.Kind != record.TxnCompleteKind ||
				!reflect.DeepEqual(got.Intent.Arguments, plan.Intent.Arguments) || len(got.Redo) != len(r.v) {
				t.Fatalf("proven %+v", got)
			}
			for v, redo := range plan.Redo {
				if !reflect.DeepEqual(got.Redo[v].Entries, redo.Entries) {
					t.Fatalf("redo of %v: %+v", v, got.Redo[v])
				}
			}
		})
	}
}

// It needs no frame from before the transaction but its session, its affinity
// and the certificate it follows.
func TestCommittedTransactionNeedsNoOlderHistory(t *testing.T) {
	r := committedRig(t, outsideOrigin, 3)
	f := forge(t, r.seq, nil)
	previous, last := f.cut(record.TxnCompleteKind, 2), f.cut(record.TxnCompleteKind, 3)
	for ref, raw := range f.frames {
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if id, ok := requestOf(rec.Payload); ok && id.Number < 3 {
			delete(f.frames, ref)
		}
	}
	if _, err := f.check(last, &previous); err != nil {
		t.Fatal(err)
	}
}

func requestOf(p any) (record.RequestID, bool) {
	v := reflect.ValueOf(p).FieldByName("ID")
	if !v.IsValid() {
		return record.RequestID{}, false
	}
	id, ok := v.Interface().(record.TxnID)
	return id.Request, ok
}

// A declined phase uses a slot and is issued again: any phase may be.
func TestCommittedTransactionWithDeclinedPhases(t *testing.T) {
	for kind := record.TxnClaimKind; kind <= record.TxnCompleteKind; kind++ {
		if kind >= record.TxnResultKind && kind <= record.TxnLifetimeKind {
			continue
		}
		r := newRig(t, BugNone)
		r.setup(r.lw)
		done := false
		r.hold = func(m Message) bool {
			if m.Kind == MsgGrant && !m.Memory && m.Grant.Kind == kind && !done {
				done, r.org[r.lw].Decline = true, 1
			}
			return false
		}
		r.execute(r.lw, 1, "b")
		r.run()
		r.clean()
		if !done {
			t.Fatalf("kind %d was never issued", kind)
		}
		n := 1
		if kind == record.TxnCompleteKind {
			n = 2
		}
		f := forge(t, r.seq, nil)
		if _, err := f.check(f.cut(record.TxnCompleteKind, n), nil); err != nil {
			t.Errorf("kind %d: %v", kind, err)
		}
		if n == 2 {
			if _, err := f.check(f.cut(record.TxnCompleteKind, 1), nil); err == nil {
				t.Error("a declined COMPLETE was accepted")
			}
		}
	}
}

func TestAbortedTransactionIsNotCommitted(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.hold = func(m Message) bool { return m.Kind == MsgGrant && m.Grant.Kind == record.TxnPreparedKind }
	rid := r.execute(r.lw, 1, "b")
	r.run()
	if !r.seq.Cancel(rid) {
		t.Fatal("not cancelled")
	}
	r.release()
	r.run()
	r.clean()
	f := forge(t, r.seq, nil)
	if _, err := f.check(f.cut(record.TxnCompleteKind, 1), nil); err == nil || !strings.Contains(err.Error(), "not COMMITTED") {
		t.Fatalf("aborted: %v", err)
	}
}

// Every missing frame of the run, and every missing RESULT_ACCEPT, is refused
// as unknown evidence.
func TestCommittedTransactionRefusesEveryMissingFrame(t *testing.T) {
	r := committedRig(t, outsideOrigin, 1)
	f := forge(t, r.seq, nil)
	cut := f.cut(record.TxnCompleteKind, 1)
	used := &recorder{forged: f, frames: map[record.NormalRef]bool{}, grants: map[record.NormalRef]bool{}}
	if _, err := record.VerifyTxnCommitted(r.seq.hash, r.la, cut, nil, used); err != nil {
		t.Fatal(err)
	}
	// Claim, bind, 2 begins, 2 prepares, decision, 2 installs, barrier and
	// COMPLETE, and the session and affinity: 13 exchanges of 8 frames.
	if len(used.grants) != 13 || len(used.frames) < 13*8 {
		t.Fatalf("read %d frames of %d grants", len(used.frames), len(used.grants))
	}
	for ref := range used.frames {
		raw := f.frames[ref]
		delete(f.frames, ref)
		if _, err := f.check(cut, nil); !errors.Is(err, record.ErrTxnEvidence) {
			t.Errorf("without a frame of kind %d: %v", ref.Kind, err)
		}
		f.frames[ref] = f.frames[cut.Certificate]
		if ref != cut.Certificate {
			if _, err := f.check(cut, nil); err == nil {
				t.Errorf("other bytes for a frame of kind %d were accepted", ref.Kind)
			}
		}
		// The same record at another position: only its hash tells it apart.
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		rec.Sequence += 1000
		if f.frames[ref], err = record.EncodeNormal(rec); err != nil {
			t.Fatal(err)
		}
		if _, err := f.check(cut, nil); err == nil || !strings.Contains(err.Error(), "creator bytes differ") {
			t.Errorf("a moved frame of kind %d: %v", ref.Kind, err)
		}
		f.frames[ref] = raw
	}
	for grant := range used.grants {
		accept := f.accepted[grant]
		delete(f.accepted, grant)
		if _, err := f.check(cut, nil); !errors.Is(err, record.ErrTxnEvidence) {
			t.Errorf("kind %d without its RESULT_ACCEPT: %v", grant.Kind, err)
		}
		for other, ref := range f.accepted {
			if other != grant {
				f.accepted[grant] = ref
				break
			}
		}
		if _, err := f.check(cut, nil); err == nil {
			t.Errorf("kind %d with the RESULT_ACCEPT of another grant was accepted", grant.Kind)
		}
		f.accepted[grant] = accept
	}
}

type recorder struct {
	*forged
	frames, grants map[record.NormalRef]bool
}

func (r *recorder) Frame(ref record.NormalRef) ([]byte, bool) {
	r.frames[ref] = true
	return r.forged.Frame(ref)
}

func (r *recorder) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	r.grants[grant] = true
	return r.forged.ResultAcceptance(grant)
}

func TestCommittedTransactionRefusesAnotherCut(t *testing.T) {
	r := committedRig(t, outsideOrigin, 2)
	f := forge(t, r.seq, nil)
	first, second := f.cut(record.TxnCompleteKind, 1), f.cut(record.TxnCompleteKind, 2)
	claim, install, barrier := f.cut(record.TxnClaimKind, 2), f.cut(record.TxnInstallKind, 3), f.cut(record.TxnViewBarrierKind, 2)
	slot := second
	slot.Slot.Serial--
	otherSlot := f.cut(record.TxnResultKind, 1) // directly before the claim
	otherSlot.Certificate = first.Certificate
	foreign := first
	foreign.Slot.Authority[0]++
	for name, c := range map[string]struct {
		cut      record.SelectedRef
		previous *record.SelectedRef
	}{
		"a barrier's cut":               {barrier, &first},
		"an install's cut":              {install, &first},
		"another slot":                  {slot, &first},
		"behind the claim":              {second, &claim},
		"inside the run":                {second, &install},
		"the visible cut itself":        {second, &second},
		"another certificate before it": {second, &otherSlot},
		"a cut of another authority":    {second, &foreign},
		"an older one than visible":     {first, &second},
	} {
		if _, err := f.check(c.cut, c.previous); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	other := r.seq.hash
	other[0]++
	if _, err := record.VerifyTxnCommitted(other, r.la, second, nil, f); err == nil {
		t.Error("another authority was accepted")
	}
	if _, err := record.VerifyTxnCommitted(r.seq.hash, r.lb, second, &first, f); err == nil {
		t.Error("another sequencer was accepted")
	}
}

// Each forged chain has one wrong fact.
func TestCommittedTransactionRefusesForgedChains(t *testing.T) {
	r := committedRig(t, outsideOrigin, 1)
	last := r.v[1]
	flip := func(h *record.UUID) { h[15] ^= 1 }
	for _, c := range []struct {
		name, want string
		edit       func(*record.NormalRecord)
	}{
		{"result by another launch", "result creator", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.NormalResult); ok && p.Grant.Kind == record.TxnInstallKind {
				flip(&rec.Creator.Incarnation)
			}
		}},
		{"choice by another launch", "choice origin", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.OriginChoice); ok && p.Grant.Kind == record.TxnPreparedKind {
				flip(&rec.Creator.Incarnation)
			}
		}},
		{"an install of another request", "another request", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnInstall); ok {
				p.ID.Digest[0]++
				rec.Payload = p
			}
		}},
		{"an exchange of another operation", "operation", func(rec *record.NormalRecord) {
			if grantKindOf(t, rec.Payload) == record.TxnViewBarrierKind {
				flip(&rec.Operation)
			}
		}},
		{"a CLOSED or foreign session", "foreign session", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnSession); ok {
				flip(&p.Nonce)
				rec.Payload = p
			}
		}},
		{"a record before its own reference", "earlier in its stream", func(rec *record.NormalRecord) {
			if _, ok := rec.Payload.(record.TxnComplete); ok {
				rec.Sequence = 1
			}
		}},
		{"a member cut in another slot", "certificate slot", func(rec *record.NormalRecord) {
			shift := func(cuts []record.NormalCut) { cuts[0].Selected.Slot.Serial-- }
			switch p := rec.Payload.(type) {
			case record.TxnViewBarrier:
				shift(p.Cuts)
			case record.TxnComplete:
				shift(p.Outcome.Committed)
			}
		}},
		{"a COMPLETE that replaced another object", "another object", func(rec *record.NormalRecord) {
			switch p := rec.Payload.(type) {
			case record.TxnBind:
				a := p.Intent.Arguments.(record.Rename)
				replaced := a.Source
				flip(&replaced.Allocation)
				a.Noop, a.Replaced = false, &replaced
				p.Intent.Arguments = a
				after := record.Metadata{Revision: 2, Type: 1, Nlink: 1}
				p.Intent.SelectedMetadata = []record.ObjectEdit{{Object: replaced, ExpectedRevision: 1, After: after}, {Object: a.Source, ExpectedRevision: 1, After: after}}
				rec.Payload = p
			case record.TxnComplete:
				p.Outcome.Replacement = p.Outcome.Source
				rec.Payload = p
			}
		}},
		{"a bind with another coordinator", "lowest affinity member", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnBind); ok {
				p.Coordinator = last
				rec.Payload = p
			}
		}},
		{"a participant's begin of another term", "coordinator begin", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnBegin); ok && p.Role == record.TxnRoleParticipant {
				p.Term = 2
				rec.Payload = p
			}
		}},
		{"a prepare of another term", "begin coordinator or term", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnPrepared); ok {
				p.Term = 2
				rec.Payload = p
			}
		}},
		{"a COMMIT without a participant", "every participant's prepare", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnDecision); ok {
				p.Prepares = p.Prepares[:1]
				rec.Payload = p
			}
		}},
		{"an install of ABORT", "differs from its decision", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnInstall); ok && rec.Stream.Volume == last {
				p.Outcome = record.TxnAbort
				rec.Payload = p
			}
		}},
		{"a barrier without an install", "misses a protected install", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnViewBarrier); ok {
				p.Installs = p.Installs[:1]
				rec.Payload = p
			}
		}},
		{"a COMPLETE of another generation", "differs from its barrier", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnComplete); ok {
				p.Outcome.Generation++
				rec.Payload = p
			}
		}},
		{"a COMPLETE of another object", "another object", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnComplete); ok {
				source := *p.Outcome.Source
				flip(&source.Allocation)
				p.Outcome.Source = &source
				rec.Payload = p
			}
		}},
		{"a COMPLETE that replaced something", "another object", func(rec *record.NormalRecord) {
			if p, ok := rec.Payload.(record.TxnComplete); ok {
				p.Outcome.Replacement = p.Outcome.Source
				rec.Payload = p
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := forge(t, r.seq, c.edit)
			_, err := f.check(f.cut(record.TxnCompleteKind, 1), nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v, want %q", err, c.want)
			}
		})
	}
}

// A phase may not name a phase of an earlier transaction.
func TestCommittedTransactionRefusesAForeignPhase(t *testing.T) {
	r := committedRig(t, outsideOrigin, 2)
	var claim record.NormalRef
	f := forge(t, r.seq, func(rec *record.NormalRecord) {
		switch p := rec.Payload.(type) {
		case record.TxnClaim:
			if p.ID.Request.Number == 1 {
				raw, err := record.EncodeNormal(*rec)
				if err != nil {
					t.Fatal(err)
				}
				if claim, err = record.NormalReference(raw); err != nil {
					t.Fatal(err)
				}
			}
		case record.TxnViewBarrier:
			if p.ID.Request.Number == 2 {
				p.Header.Dependencies = []record.NormalRef{claim}
				rec.Payload = p
			}
		}
	})
	first := f.cut(record.TxnCompleteKind, 1)
	if _, err := f.check(f.cut(record.TxnCompleteKind, 2), &first); err == nil || !strings.Contains(err.Error(), "outside its run") {
		t.Fatal(err)
	}
}

// A claim under a session grant that was declined has no session.
func TestCommittedTransactionRefusesADeclinedSession(t *testing.T) {
	r := newRig(t, BugNone)
	r.org[r.lw].Decline = 1
	r.setup(r.lw)
	r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	issued := r.seq.Issued()
	if issued[0].Kind != record.TxnSessionKind || issued[1].Kind != record.TxnSessionKind {
		t.Fatalf("issued %v", issued[:2])
	}
	f := forge(t, r.seq, func(rec *record.NormalRecord) {
		if p, ok := rec.Payload.(record.TxnClaim); ok {
			p.Session = issued[0] // nothing before it changed, so its reference stays
			rec.Payload = p
		}
	})
	if _, err := f.check(f.cut(record.TxnCompleteKind, 1), nil); err == nil || !strings.Contains(err.Error(), "not protected before the claim") {
		t.Fatal(err)
	}
}

// Two COMMIT-selected installs of one participant: the declined one is forged
// into a second protected install.
func TestCommittedTransactionRefusesADoubledPhase(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	done := false
	r.hold = func(m Message) bool {
		if m.Kind == MsgGrant && !m.Memory && m.Grant.Kind == record.TxnInstallKind && !done {
			done, r.org[r.lw].Decline = true, 1
		}
		return false
	}
	r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	f := forge(t, r.seq, nil)
	prepared := map[record.NormalRef]record.NormalRef{} // choice frame's grant to PREPARED_ACCEPT
	for ref, raw := range r.seq.frames {
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := rec.Payload.(record.MemoryAcceptance); ok && p.Phase == 1 {
			prepared[f.ref(p.Grant)] = f.ref(ref)
		}
	}
	// Nothing before the declined grant changes, so its references stay.
	forgedChain := forge(t, r.seq, func(rec *record.NormalRecord) {
		switch p := rec.Payload.(type) {
		case record.OriginChoice:
			if p.Choice == 2 {
				accept := prepared[p.Grant]
				p.Choice, p.Prepared = 1, &accept
				rec.Payload = p
			}
		case record.SlotSelection:
			p.Outcome = 1
			rec.Payload = p
		case record.NormalResult:
			p.Value = record.GrantResult{}
			rec.Payload = p
		}
	})
	for ref, raw := range f.frames {
		if _, ok := forgedChain.frames[ref]; !ok && ref.Kind == record.NormalAcceptanceKind {
			forgedChain.frames[ref] = raw
		}
	}
	_, err := forgedChain.check(forgedChain.cut(record.TxnCompleteKind, 1), nil)
	if err == nil || !strings.Contains(err.Error(), "duplicate protected phase") {
		t.Fatal(err)
	}
}

// grantKindOf is the kind of the grant whose exchange the payload belongs to.
func grantKindOf(t testing.TB, p any) uint16 {
	t.Helper()
	switch p := p.(type) {
	case record.TxnViewBarrier:
		return record.TxnViewBarrierKind
	case record.OriginFragment:
		ref, err := record.NormalReference(p.GrantBytes)
		if err != nil {
			t.Fatal(err)
		}
		return ref.Kind
	case record.OriginChoice:
		return p.Grant.Kind
	case record.MemoryAcceptance:
		return p.Grant.Kind
	case record.SlotSelection:
		return p.Grant.Kind
	case record.NormalResult:
		return p.Grant.Kind
	}
	return 0
}

// The result acceptance of COMPLETE is there when the planner publishes, and
// for no grant before its exchange ends.
func TestResultAcceptanceEndsWithTheExchange(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.hold = func(m Message) bool { return m.Kind == MsgResultAccept && m.Grant.Kind == record.TxnCompleteKind }
	r.execute(r.lw, 1, "b")
	r.run()
	issued := r.seq.Issued()
	complete := issued[len(issued)-1]
	if _, ok := r.seq.ResultAcceptance(complete); ok || complete.Kind != record.TxnCompleteKind {
		t.Fatalf("COMPLETE %v is accepted before its RESULT_ACCEPT", complete)
	}
	seen := errors.New("not published")
	r.seq.cfg.Planner = &publishProbe{fakePlanner: r.planner, check: func() {
		cut := *r.seq.Cut()
		_, seen = record.VerifyTxnCommitted(r.seq.hash, r.la, cut, nil, r.seq)
	}}
	r.release()
	r.run()
	r.clean()
	if seen != nil {
		t.Fatalf("inside Publish: %v", seen)
	}
}

type publishProbe struct {
	*fakePlanner
	check func()
}

func (p *publishProbe) Publish(id record.TxnID, generation uint64) {
	p.check()
	p.fakePlanner.Publish(id, generation)
}

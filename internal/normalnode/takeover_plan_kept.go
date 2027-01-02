package normalnode

// What a look for a takeover plan learned of the frames that it read, for the next look (task ad5, T3; docs/spec/Takeover/15-the-status-of-a-takeover.md,
// "A look goes on"). A journal can be too long for the time of one look, and grows while clients write. The frames of a
// verified journal never change, so the next look reads only those that nobody read yet. What is kept are facts, never
// a frame, in the RAM of this launch alone. Each of these makes them false, and drops them:
//
//   - another authority, or another install: slots count for one authority only;
//   - another source of the same journal, by its identity: every open, cut, repair and resync makes a new one, and an open
//     source only ever gets frames at its end, or loses the first ones by a trim. A journal that nobody opened has the source of its look (segment.OriginLooks);
//   - an end that is lower than before, and a first frame that is higher: a release took what was below;
//   - the highest frame that is kept, if the disk has it no more or has another one there. Each look reads that one again
//     (stands), as an open source does not hear of it when somebody sets the disk back under it;
//   - a frame that cannot be read: nothing below it counts, as a look from the end would not have come there;
//   - their age (keptFor).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"
	"weak"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

const (
	// keptFor is the most that what was read of a frame may be old, so also the most that D5 rests on right before C1. A
	// frame can rot on the disk behind the read, and only a new read finds that; the report behind C1 reads all again, and is
	// UNKNOWN then. No age excludes it, as a frame can rot between D5 and the report too. An hour gives a disk that needs
	// some milliseconds for each frame the time for the largest volume that a takeover takes (about 260,000 frames), with a
	// look of 12 s in each 42 s, as the controller asks at the least: 4 ms for each, or 2 at a node that opened no journal, which
	// reads each frame twice.
	keptFor = time.Hour
	// keptSpan is how many frames have their facts together, so how many are read again if a release or their age takes one.
	keptSpan = 1024
	// keptMost bounds what one span may name beside its numbers. One with more is read again at each look.
	keptMost = 256
)

// planKept is what the looks before learned. One look at a time has it (planLooks).
type planKept struct {
	authority record.Hash
	installs  uint64
	still     stillness            // of the looks at journals that nobody opened
	looks     segment.OriginLooks  // and how far they are verified
	check     closurestore.Checks  // how far the baseline of the checkpoint is
	began     beganCheck           // and what an authority with transactions began from
	starts    keepstore.PartsCheck // which files of the starts are sound
	// startsSince is when that began.
	startsSince time.Time
	cuts        []record.TornTail // each frame was asked about these (planDisk.deniesCuts)
	streams     map[record.OriginStream]*keptStream
	now         func() time.Time // nil is time.Now
	span        uint64           // zero is keptSpan
	// most is how many bytes of frames the looks keep beside the facts: those of work that the report of this node reads (reportKept).
	// Zero, as for every plan, keeps none. took is what they have.
	most, took int64
}

// keptStream has spans of frames, the last ones first. No two have a frame in common.
type keptStream struct {
	src   weak.Pointer[segment.OriginSource]
	own   bool   // planStream.own: only then the words are among the facts
	span  uint64 // planKept.span
	spans []keptFacts
	// frames are those of work that were kept beside the facts (planKept.most). Only what a span covers counts (frame).
	frames map[uint64][]byte
	// sums are for the frames that were read and are not kept with their bytes.
	sums map[uint64]record.Hash
}

type keptFacts struct {
	first, last uint64
	read        time.Time // when the look began that read the oldest of it
	frameFacts
}

// frameFacts is what some frames without a gap say. Each at is the frame that says it.
type frameFacts struct {
	slot, selected uint64             // the highest of the authority
	slotAt         uint64             // the last frame that names a slot of it; 0 for none
	transaction    uint64             // the last frame of one
	keptWhole      bool               // see planDisk
	chose          []record.UUID      // the attempts of which this node has the recovery, so that a successor can rest on what it read
	said           []record.NormalRef // of record.SequencerJournals, the ends that go furthest
	acted          uint64             // the last frame that serving a client needs, or that this does not know (idleKind)
	dependencies   []factDependency
	words          []factWord         // of an own journal (planDisk.words)
	choices        []record.NormalRef // of each journal the highest frame that a certificate names as the choice of its origin
	launches       []record.UUID
	creators       []record.Launch // of the frames of whichever node (Node.TakeoverCreators)
	work           uint64
	workEnd        *record.NormalRef
	disk           uint64
	sum            record.Hash // of the bytes of the last of them
	denials        []factDenial
}

type factDependency struct {
	at uint64
	transition.Dependency
}

type factWord struct {
	at     uint64
	stream record.OriginStream
	last   record.NormalRef
}

// then adds older, the frames right before these, as a reader that comes from the end would.
func (f *frameFacts) then(older frameFacts) {
	f.slot, f.selected, f.work = max(f.slot, older.slot), max(f.selected, older.selected), f.work+older.work
	f.disk += older.disk
	f.keptWhole = f.keptWhole || older.keptWhole
	if survey.EndsCover(older.said, f.said) {
		f.said = older.said
	}
	f.chose = append(f.chose, older.chose...)
	if f.slotAt == 0 {
		f.slotAt = older.slotAt
	}
	if f.transaction == 0 {
		f.transaction = older.transaction
	}
	if f.acted == 0 {
		f.acted = older.acted
	}
	if f.workEnd == nil {
		f.workEnd = older.workEnd
	}
	for _, d := range older.dependencies {
		if !slices.ContainsFunc(f.dependencies, func(x factDependency) bool { return sameDependency(x.Dependency, d.Dependency) }) {
			f.dependencies = append(f.dependencies, d)
		}
	}
	for _, w := range older.words {
		f.hears(w)
	}
	for _, c := range older.choices {
		f.chosen(c)
	}
	for _, x := range older.denials {
		if !slices.ContainsFunc(f.denials, func(y factDenial) bool { return x.cut == y.cut }) {
			f.denials = append(f.denials, x)
		}
	}
	for _, l := range older.launches {
		if !slices.Contains(f.launches, l) {
			f.launches = append(f.launches, l)
		}
	}
	for _, l := range older.creators {
		if !slices.Contains(f.creators, l) {
			f.creators = append(f.creators, l)
		}
	}
}

func sameDependency(a, b transition.Dependency) bool {
	return a.Kind == b.Kind && slices.Equal(a.Volumes, b.Volumes)
}

// hears keeps of each stream the words about its highest frame alone.
func (f *frameFacts) hears(w factWord) {
	for _, x := range f.words {
		if x.stream == w.stream && (x.last.Sequence > w.last.Sequence || x.last == w.last) {
			return
		}
	}
	f.words = slices.DeleteFunc(f.words, func(x factWord) bool { return x.stream == w.stream && x.last.Sequence < w.last.Sequence })
	f.words = append(f.words, w)
}

// chosen keeps the highest one of each journal.
func (f *frameFacts) chosen(c record.NormalRef) {
	i := slices.IndexFunc(f.choices, func(x record.NormalRef) bool { return x.Stream == c.Stream })
	if i < 0 {
		f.choices = append(f.choices, c)
	} else if c.Sequence > f.choices[i].Sequence {
		f.choices[i] = c
	}
}

// begins drops what an earlier authority or install left, and what is too old.
func (k *planKept) begins(authority record.Hash, installs uint64) {
	if k.streams == nil || k.authority != authority || k.installs != installs {
		*k = planKept{authority: authority, installs: installs, streams: map[record.OriginStream]*keptStream{}, now: k.now, span: k.span, most: k.most}
	}
	k.looks.Age, k.looks.Now, k.looks.Hold = keptFor, k.clock, k.most
	for stream, s := range k.streams {
		s.forgetOld(k.clock())
		if len(s.spans) == 0 {
			k.drops(stream)
		}
	}
}

// current is closurestore.CheckCurrent that goes on where the last look stopped. The rules are those for a frame: another
// baseline or another file is read anew, and so is each after an hour, an install or another authority.
func (k *planKept) current() checkCurrent {
	k.check.Age, k.check.Now = keptFor, k.clock
	return k.check.Current
}

func (k *planKept) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

// unopened is for a look at a node that is still. What was verified before somebody could write says nothing.
func (k *planKept) unopened(now stillness) *segment.OriginLooks {
	if k.still != now {
		k.still, k.looks = now, segment.OriginLooks{Age: keptFor, Now: k.clock, Hold: k.most}
	}
	return &k.looks
}

func (k *keptStream) isOf(src *segment.OriginSource) bool { return k.src == weak.Make(src) }

// of is what is kept of s, nothing if its source is another one.
func (k *planKept) of(s *planStream) *keptStream {
	src := weak.Make(s.src)
	had := k.streams[s.stream]
	if had == nil || had.src != src || had.own != s.own {
		k.drops(s.stream)
		had = &keptStream{src: src, own: s.own, span: cmp.Or(k.span, keptSpan)}
		k.streams[s.stream] = had
	}
	return had
}

// drops forgets all of a stream.
func (k *planKept) drops(stream record.OriginStream) {
	if had := k.streams[stream]; had != nil {
		for _, raw := range had.frames {
			k.took -= int64(len(raw))
		}
		delete(k.streams, stream)
	}
}

// keeps takes the bytes of a frame of work that a look read, as long as there is room, and of any other one the sum.
func (k *planKept) keeps(s *keptStream, ref record.NormalRef, raw []byte) {
	n := ref.Sequence
	if s.sums == nil {
		s.sums = map[uint64]record.Hash{}
	}
	s.sums[n] = ref.SHA256
	if segment.RecoveryKind(ref.Kind) {
		return
	}
	if more := int64(len(raw)) - int64(len(s.frames[n])); k.took+more <= k.most {
		if s.frames == nil {
			s.frames = map[uint64][]byte{}
		}
		s.frames[n], k.took = raw, k.took+more
		delete(s.sums, n)
	} else if had := s.frames[n]; had != nil { // another frame is there now
		k.took -= int64(len(had))
		delete(s.frames, n)
	}
}

// frame is a frame that is kept with its bytes and still counts, nil for any other one.
func (k *keptStream) frame(n uint64) []byte {
	if k == nil {
		return nil
	}
	raw := k.frames[n]
	if raw == nil {
		return nil
	}
	if f, _ := k.at(n); f == nil {
		return nil
	}
	return raw
}

func (k *keptStream) forgetOld(now time.Time) {
	k.spans = slices.DeleteFunc(k.spans, func(f keptFacts) bool { return now.Sub(f.read) >= keptFor })
}

// within drops what is not of the frames first to before next. A stream that ends sooner than it did is another one.
func (k *keptStream) within(first, next uint64) {
	if len(k.spans) > 0 && k.spans[0].last >= next {
		k.spans = nil
	}
	k.spans = slices.DeleteFunc(k.spans, func(f keptFacts) bool { return f.first < first })
}

// stands reads the highest frame that is kept once more, one time in each look, and drops everything if it is not there or has
// other bytes: then this look reads as one that begins anew. A disk that is set back loses every frame that is younger than
// some moment, and the frames of a journal come in their order, so it loses the highest one if it loses any. The last frame of
// the journal would not do: a source that goes on behind its lost end puts a new one there.
func (k *keptStream) stands(ctx context.Context, s *planStream) error {
	if len(k.spans) == 0 {
		s.stands = true
	}
	if s.stands {
		return nil
	}
	top, same := k.spans[0], false
	_, err := s.src.EachBackIn(ctx, top.last, top.last, func(_ []byte, ref record.NormalRef) (bool, error) {
		same = ref.SHA256 == top.sum
		return false, nil
	})
	if err != nil && onlyTheEnd(err) {
		return err
	}
	if s.stands = true; err != nil || !same {
		k.spans = nil
	}
	return nil
}

// read goes from the end of s to its first frame, over those that are kept, with slotOnly as far as the last frame that
// names a slot. says is what one frame says. It leaves in k all that is known of s.
func (k *keptStream) read(ctx context.Context, s *planStream, slotOnly bool, now time.Time, says func([]byte, record.NamedFrame) (frameFacts, error)) error {
	first, next, err := s.src.BoundsWithin(ctx)
	if err != nil {
		return err
	}
	for {
		s.first, s.end = first, next-1
		k.within(first, next)
		at, err := k.readDown(ctx, s, slotOnly, now, says)
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// A trim can have taken that frame since the bounds were asked, and then it is no frame of s any more. Without one it is lost.
		var late error
		if first, next, late = s.src.BoundsWithin(ctx); late != nil {
			return late // the time was over before the source could say which it is
		}
		if at >= first {
			return err
		}
	}
}

// readDown is read between s.first and s.end. With an error, at is the frame that could not be read.
func (k *keptStream) readDown(ctx context.Context, s *planStream, slotOnly bool, now time.Time, says func([]byte, record.NamedFrame) (frameFacts, error)) (at uint64, err error) {
	if err := k.stands(ctx, s); err != nil {
		return s.end, err
	}
	for n := s.end; n >= s.first; {
		f, below := k.at(n)
		if f != nil {
			if slotOnly && f.slotAt > 0 {
				return 0, nil
			}
			n = f.first - 1
			continue
		}
		named := false
		at, err := s.src.EachDecodedBackIn(ctx, max(s.first, below+1), n, func(raw []byte, f record.NamedFrame) (bool, error) {
			one, err := says(raw, f)
			if err != nil {
				return false, err
			}
			ref := f.Ref
			one.sum = ref.SHA256
			k.add(ref.Sequence, one, now)
			n, named = ref.Sequence-1, slotOnly && one.slotAt > 0
			return !named, nil
		})
		if err != nil {
			if !onlyTheEnd(err) {
				k.spans = slices.DeleteFunc(k.spans, func(f keptFacts) bool { return f.first < at })
			}
			return at, err
		}
		if named {
			return 0, nil
		}
	}
	return 0, nil
}

// at is the span that has frame n, or nil and the last frame below n that is kept.
func (k *keptStream) at(n uint64) (f *keptFacts, below uint64) {
	for i := range k.spans {
		if k.spans[i].first <= n {
			if k.spans[i].last >= n {
				return &k.spans[i], 0
			}
			return nil, k.spans[i].last
		}
	}
	return nil, 0
}

// add takes frame n, which is not there yet.
func (k *keptStream) add(n uint64, one frameFacts, now time.Time) {
	i := slices.IndexFunc(k.spans, func(f keptFacts) bool { return f.first < n })
	if i < 0 {
		i = len(k.spans)
	}
	if i > 0 && k.follows(n, k.spans[i-1]) {
		k.spans[i-1].then(one)
		k.spans[i-1].first = n
		return
	}
	k.spans = slices.Insert(k.spans, i, keptFacts{first: n, last: n, read: now, frameFacts: one})
}

// follows is whether n is right before f and in the same part of the journal.
func (k *keptStream) follows(n uint64, f keptFacts) bool {
	return f.first == n+1 && (n-1)/k.span == n/k.span
}

// settle joins what came together, and drops what would take too much memory.
func (k *keptStream) settle() {
	out := k.spans[:0]
	for _, f := range k.spans {
		if n := len(out); n > 0 && k.follows(f.last, out[n-1]) {
			out[n-1].then(f.frameFacts)
			out[n-1].first = f.first
			if f.read.Before(out[n-1].read) {
				out[n-1].read = f.read
			}
			continue
		}
		out = append(out, f)
	}
	k.spans = slices.DeleteFunc(out, func(f keptFacts) bool {
		return len(f.dependencies)+len(f.words)+len(f.launches)+len(f.creators)+len(f.denials)+len(f.choices) > keptMost
	})
}

// tell gives s what is known of its frames, and how many are left to read.
func (k *keptStream) tell(s *planStream) {
	var all frameFacts
	known := uint64(0)
	for _, f := range k.spans {
		all.then(f.frameFacts)
		known += f.last - f.first + 1
	}
	if len(k.spans) > 0 {
		s.through = k.spans[0].last
	}
	s.facts, s.slot, s.work, s.workEnd, s.disk = all, all.slot, all.work, all.workEnd, all.disk
	switch s.unread = s.end + 1 - s.first - known; {
	case s.first == 0:
		s.unread = 1 // or more: nobody could ask how far it goes
	case !s.stands:
		s.unread++ // the one that stands asks for
	}
}

// factsOf is what one frame of s says.
func (d *planDisk) factsOf(s *planStream, raw []byte, n record.NamedFrame, hash record.Hash) (f frameFacts, err error) {
	ref := n.Ref
	if ref.Kind >= record.TxnSessionKind && ref.Kind <= record.TxnCompleteKind {
		f.transaction = ref.Sequence
	}
	if !idleKind(ref.Kind) {
		f.acted = ref.Sequence
	}
	if !segment.RecoveryKind(ref.Kind) {
		f.work, f.workEnd = uint64(record.WorkOf(raw)), &ref
	}
	f.disk, f.creators = record.DiskOf(raw), []record.Launch{ref.Creator}
	if ref.Stream.Origin == d.self {
		f.launches = []record.UUID{ref.Creator.Incarnation}
	}
	switch p := n.Payload.(type) {
	case record.NormalRecovery:
		if ref.Stream.Origin == d.self {
			f.chose = []record.UUID{n.Operation}
		}
	case record.PartnerKept:
		f.keptWhole = p.Closes() && p.Authority == hash
	case record.SequencerJournals:
		if p.Authority == hash {
			f.said = p.Ends
		}
	}
	if f.denials, err = d.deniesCuts(raw); err != nil {
		return f, err
	}
	if s.own && ref.Kind == record.NormalFrontierKind {
		c, err := receiver.ValidateCheckpoint(n.NormalRecord)
		if err != nil {
			return f, err
		}
		if c.Durable > 0 {
			f.words = []factWord{{at: ref.Sequence, stream: c.Stream, last: c.Sources[0].Last}}
		}
	}
	for _, dep := range transition.TransactionDependencies([]any{n.Payload}) {
		f.then(frameFacts{dependencies: []factDependency{{at: ref.Sequence, Dependency: dep}}})
	}
	payload := n.Payload
	if n.Grant != nil {
		payload = n.Grant.Payload // it is decoded, and a fragment has the slot of its grant
	}
	slot, named := phaseSlot(payload) // of a transaction, which the copies of A's journal have as fragments
	if named {
		f.transaction = ref.Sequence
	} else if g, ok := payload.(record.NormalGrant); ok {
		slot, named = g.Slot, true
	} else if slot, named, err = slotOf(n.Payload); err != nil {
		return f, err
	}
	certificate, selected := n.Payload.(record.SlotSelection)
	if selected {
		f.choices = []record.NormalRef{certificate.Choice}
	}
	if p, ok := n.Payload.(record.NormalResult); ok {
		slot, named, selected = p.Selected.Slot, true, true
	}
	if !named || slot.Authority != hash {
		return f, nil
	}
	if f.slot, f.slotAt = slot.Serial, ref.Sequence; selected {
		f.selected = slot.Serial
	}
	return f, nil
}

// gather puts together what all streams say, in the order of a look that has nothing kept: first each as far as its last
// frame that names a slot, then each whole.
func (d *planDisk) gather() {
	for i := range d.streams {
		s := &d.streams[i]
		d.slot, d.selected, d.work = max(d.slot, s.facts.slot), max(d.selected, s.facts.selected), d.work+int64(s.work) //nolint:gosec // bytes of one disk
		d.keptWhole = d.keptWhole || s.facts.keptWhole
		d.chose = append(d.chose, s.facts.chose...)
		if survey.EndsCover(s.facts.said, d.said) {
			d.said = s.facts.said
		}
		for _, l := range s.facts.launches {
			if d.wrote == nil {
				d.wrote = map[record.UUID]bool{}
			}
			d.wrote[l] = true
		}
	}
	for _, whole := range []bool{false, true} {
		for i := range d.streams {
			s := &d.streams[i]
			from := s.facts.slotAt
			if whole {
				from = 0
			}
			d.hears(s, from)
		}
	}
}

// hears takes what the frames of s from there on name.
func (d *planDisk) hears(s *planStream, from uint64) {
	if at := s.facts.transaction; at > 0 && at >= from && d.transaction == "" {
		d.transaction = fmt.Sprintf("frame %d of origin %s, journal %s", at, s.stream.Origin, s.stream.Journal)
	}
	for _, dep := range s.facts.dependencies {
		if dep.at >= from && !slices.ContainsFunc(d.dependencies, func(x transition.Dependency) bool { return sameDependency(x, dep.Dependency) }) {
			d.dependencies = append(d.dependencies, dep.Dependency)
		}
	}
	for _, w := range s.facts.words {
		if w.at >= from {
			d.word(w)
		}
	}
}

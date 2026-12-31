package codec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The recorded stop: the broker's signed answer that a guest's launch ended and that its
// revocation still stood when a node asked (docs/spec/Fence-store.md, "Recorded
// stop"). It is no attestation, and no attestation verifier accepts it.

const (
	recordedForm   uint8 = 0
	hostBootForm   uint8 = 1   // the answer to a question with HostBoot
	laterStartForm uint8 = 2   // the answer to a question with LaterStart, with or without HostBoot
	maxAnswerNames int   = 256 // bytes of RecordedStop.Evidence
)

var (
	recordedContext = []byte("HFS native-vm-stop-v1 recorded stop\x00")
	guardContext    = []byte("HFS native-vm-stop-v1 guard\x00")
	historyContext  = []byte("HFS native-vm-stop-v1 history\x00")
)

// GuardID is the guard UUID of a VM: the first 16 bytes of SHA-256 of a context and the
// VM's UUID.
func GuardID(vm record.UUID) (u record.UUID) {
	h := sha256.Sum256(append(slices.Clone(guardContext), vm[:]...))
	copy(u[:], h[:16])
	return u
}

// History names a store's audit records 1 to Length: SHA256 chains their digests, so
// that a store that lost one of them and wrote others has another history, however long.
type History struct {
	Length uint64
	SHA256 record.Hash
}

// Next is the history with one more record, given by its bytes.
func (h History) Next(raw []byte) History {
	w := &writer{b: slices.Clone(historyContext)}
	w.hash(h.SHA256)
	w.hash(sha256.Sum256(raw))
	return History{Length: h.Length + 1, SHA256: sha256.Sum256(w.b)}
}

func (h History) zeroOrWhole() bool { return (h.Length == 0) == (h.SHA256 == record.Hash{}) }

// Floor is the one last thing that a node accepted about one VM, as a whole: an answer, with
// its guard and history, or the first check of an attestation, with its guard and no history. Only
// their Floor methods make one, because the guard of one with the history of the other
// would hide that the attested stop was lost. It is zero only if no node ever accepted either. The guard alone is zero after
// an answer by a Succession about a guest that was never fenced: it has no tombstone.
type Floor struct {
	guard   GuardBinding
	history History
}

// Floor is that of a node that accepted this answer.
func (s RecordedStop) Floor() Floor { return Floor{guard: s.Guard, history: s.History} }

// Floor is that of a node that accepted this attestation in its first check.
func (a SignedAttestation) Floor() Floor { return Floor{guard: a.Body.Guard} }

// Guard is the guard of what was accepted.
func (f Floor) Guard() GuardBinding { return f.guard }

// History is that of the answer, and zero for an attestation.
func (f Floor) History() History { return f.history }

func (f Floor) valid() bool {
	return (f.guard == GuardBinding{} || f.guard.whole()) && f.history.zeroOrWhole()
}

func (g GuardBinding) whole() bool {
	return g.Guard != record.UUID{} && g.Revision >= 1 && g.SHA256 != record.Hash{}
}

// StopQuestion is what one attempt asks. Promise is SHA-256 of the attempt's promise.
// Nonce is new and random for each question. Views are all views that the node means to
// close with this launch, sorted. HostBoot says that a restart of the host since the launch is taken for its end too, if no stop
// is recorded: only a cold start may say so. LaterStart says the same of a later start of the guest in another launch.
type StopQuestion struct {
	Run, Attempt record.UUID
	Promise      record.Hash
	Nonce        record.Hash
	Target       Target
	Views        []record.UUID
	Floor        Floor
	HostBoot     bool
	LaterStart   bool
}

// What a question takes for an end beside a recorded stop, as one byte of its forms since HFSFSQ3.
const (
	takesHostBoot   uint8 = 1
	takesLaterStart uint8 = 2
)

// Takes is what q takes beside a recorded stop: bit 0 is HostBoot, bit 1 is LaterStart.
func (q StopQuestion) Takes() (b uint8) {
	if q.HostBoot {
		b |= takesHostBoot
	}
	if q.LaterStart {
		b |= takesLaterStart
	}
	return b
}

// take sets what b says. A question without LaterStart has a form of its own, so it is not written in this way.
func (q *StopQuestion) take(b uint8) bool {
	q.HostBoot, q.LaterStart = b&takesHostBoot != 0, b&takesLaterStart != 0
	return q.LaterStart && q.Takes() == b
}

// Valid reports whether no part of the question is missing.
func (q StopQuestion) Valid() bool {
	var id record.UUID
	var h record.Hash
	return q.Run != id && q.Attempt != id && q.Promise != h && q.Nonce != h && q.Target.VM != id &&
		validLaunch(q.Target.Launch) && sortedUUIDs(q.Views, 0, maxSet) && q.Floor.valid()
}

// form is that of the answer to q. It holds what q takes, which write leaves out.
func (q StopQuestion) form() uint8 {
	switch {
	case q.LaterStart:
		return laterStartForm
	case q.HostBoot:
		return hostBootForm
	}
	return recordedForm
}

func (q StopQuestion) write(w *writer) {
	w.uuid(q.Run)
	w.uuid(q.Attempt)
	w.hash(q.Promise)
	w.hash(q.Nonce)
	writeTarget(w, q.Target)
	w.uuids(q.Views)
	writeGuard(w, q.Floor.guard)
	w.u64(q.Floor.history.Length)
	w.hash(q.Floor.history.SHA256)
}

func readQuestion(r *reader) StopQuestion {
	return StopQuestion{Run: r.uuid(), Attempt: r.uuid(), Promise: r.hash(), Nonce: r.hash(), Target: readTarget(r),
		Views: r.uuids(maxSet), Floor: Floor{guard: readGuard(r), history: History{Length: r.u64(), SHA256: r.hash()}}}
}

func (q StopQuestion) equal(o StopQuestion) bool {
	a, b := &writer{}, &writer{}
	q.write(a)
	o.write(b)
	return q.Takes() == o.Takes() && bytes.Equal(a.b, b.b)
}

func writeGuard(w *writer, g GuardBinding) {
	w.uuid(g.Guard)
	w.u64(g.Revision)
	w.hash(g.SHA256)
}

func readGuard(r *reader) GuardBinding {
	return GuardBinding{Guard: r.uuid(), Revision: r.u64(), SHA256: r.hash()}
}

// GuestViews are the views that the present inventory places in one guest, and the
// launch in which that guest was looked at.
type GuestViews struct {
	Target Target
	Views  []record.UUID // sorted
}

// RecordedStop is the body of the answer. Guard and History are the present ones, Proof
// names the first attestation, Requested are the views of its request, Present is every
// enrolled guest of the present inventory in the order of the allowlist, and Evidence
// names that inventory. With a Succession there was no stop, so Proof and Requested are empty.
type RecordedStop struct {
	Question        StopQuestion
	AllowlistSHA256 record.Hash
	Guard           GuardBinding
	History         History
	Proof           record.Hash
	Requested       []record.UUID
	Present         []GuestViews
	Evidence        string
	Succession      Succession
}

// Succession is the proof by what came after the launch. The launch guard recorded, in the audit record Started, that it starts
// the launch in the boot Ran of the machine Host, and that machine is in the boot Now. If that is another boot, the launch is over
// (host-boot-succession). In the same one it is over because the guard recorded later, in the audit record Next, that it starts the guest in
// the launch By (guard-later-start): it does so only once the guest is down, and never starts the one before again.
type Succession struct {
	Host     record.Hash
	Ran, Now record.UUID
	Started  uint64
	Next     uint64
	By       NodeLaunch
}

func (s RecordedStop) validEnd() bool {
	c := s.Succession
	if c == (Succession{}) {
		return s.Guard.whole() && s.Proof != record.Hash{}
	}
	if s.Proof != (record.Hash{}) || len(s.Requested) != 0 || s.Guard != (GuardBinding{}) && !s.Guard.whole() ||
		c.Host == (record.Hash{}) || !c.Ran.Valid() || !c.Now.Valid() || c.Started < 1 || c.Started > s.History.Length {
		return false
	}
	if c.Next == 0 {
		return s.Question.HostBoot && c.Ran != c.Now && c.By == NodeLaunch{}
	}
	return s.Question.LaterStart && c.Ran == c.Now && s.validNext()
}

// validNext: the later start is behind the launch and of another one, and nobody looked at the guest in the launch that is over.
func (s RecordedStop) validNext() bool {
	c, t := s.Succession, s.Question.Target
	return c.Next > c.Started && c.Next <= s.History.Length && validLaunch(c.By) && c.By.Node == t.Launch.Node &&
		c.By.Launch != t.Launch.Launch && c.By.Incarnation != t.Launch.Incarnation &&
		!slices.ContainsFunc(s.Present, func(g GuestViews) bool { return g.Target == t })
}

func (s RecordedStop) valid() bool {
	if !s.Question.Valid() || s.AllowlistSHA256 == (record.Hash{}) || s.History.Length == 0 || !s.History.zeroOrWhole() || !s.validEnd() ||
		!sortedUUIDs(s.Requested, 0, maxSet) || len(s.Present) < 1 || len(s.Present) > maxTargets ||
		s.Evidence == "" || len(s.Evidence) > maxAnswerNames {
		return false
	}
	return !slices.ContainsFunc(s.Present, func(g GuestViews) bool {
		return g.Target.VM == record.UUID{} || !validLaunch(g.Target.Launch) || !sortedUUIDs(g.Views, 0, maxSet)
	})
}

// CheckViews compares the views that the node means to close with those of the stop's
// request and with the present inventory, and names the first one that differs. A view that
// is in another guest now, or in a later launch of this one, has not ended. An inventory
// that still describes the launch has to describe the same views. A later start, of the host or the guest, had no request.
func (s RecordedStop) CheckViews() error {
	mine := s.Question.Views
	if s.Succession == (Succession{}) {
		if v, ok := missing(mine, s.Requested); ok {
			return fmt.Errorf("%w: view %v is asked for, but the request of the stop does not name it", ErrViews, v)
		}
		if v, ok := missing(s.Requested, mine); ok {
			return fmt.Errorf("%w: view %v is in the request of the stop, but not asked for", ErrViews, v)
		}
	}
	for _, g := range s.Present {
		if g.Target == s.Question.Target {
			if v, ok := missing(mine, g.Views); ok {
				return fmt.Errorf("%w: view %v is not in this launch any more by the present inventory", ErrViews, v)
			}
			if v, ok := missing(g.Views, mine); ok {
				return fmt.Errorf("%w: view %v is in this launch by the present inventory, but not asked for", ErrViews, v)
			}
			continue
		}
		for _, v := range g.Views {
			if slices.Contains(mine, v) {
				return fmt.Errorf("%w: view %v is now in VM %v, launch %v", ErrViews, v, g.Target.VM, g.Target.Launch.Launch)
			}
		}
	}
	return nil
}

// missing returns the first of a that is not in b.
func missing(a, b []record.UUID) (record.UUID, bool) {
	i := slices.IndexFunc(a, func(v record.UUID) bool { return !slices.Contains(b, v) })
	if i < 0 {
		return record.UUID{}, false
	}
	return a[i], true
}

// SignRecordedStop returns body || key_id || Ed25519 signature. Only
// fencebroker.Broker.RecordedStop calls it, after its checks.
func SignRecordedStop(s RecordedStop, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize || !s.valid() {
		return nil, fmt.Errorf("%w: recorded stop or key", ErrMalformed)
	}
	w := &writer{}
	s.Question.write(w)
	w.hash(s.AllowlistSHA256)
	writeGuard(w, s.Guard)
	w.u64(s.History.Length)
	w.hash(s.History.SHA256)
	w.hash(s.Proof)
	w.uuids(s.Requested)
	w.count(len(s.Present))
	for _, g := range s.Present {
		writeTarget(w, g.Target)
		w.uuids(g.Views)
	}
	w.blob([]byte(s.Evidence))
	form := s.Question.form()
	if form == laterStartForm {
		w.u8(s.Question.Takes())
	}
	if form != recordedForm {
		s.Succession.write(w, form)
	}
	body := appendEnvelope(nil, KindRecordedStop, form, w.b)
	id := sha256.Sum256(key.Public().(ed25519.PublicKey))
	sig := ed25519.Sign(key, recordedMessage(body))
	return append(append(body, id[:]...), sig...), nil
}

func (c Succession) write(w *writer, form uint8) {
	w.hash(c.Host)
	w.uuid(c.Ran)
	w.uuid(c.Now)
	w.u64(c.Started)
	if form == laterStartForm {
		w.u64(c.Next)
		w.uuid(c.By.Node)
		w.uuid(c.By.Incarnation)
		w.uuid(c.By.Launch)
	}
}

func readSuccession(r *reader, form uint8) Succession {
	c := Succession{Host: r.hash(), Ran: r.uuid(), Now: r.uuid(), Started: r.u64()}
	if form == laterStartForm {
		c.Next, c.By = r.u64(), NodeLaunch{Node: r.uuid(), Incarnation: r.uuid(), Launch: r.uuid()}
	}
	return c
}

func recordedMessage(body []byte) []byte {
	return append(slices.Clone(recordedContext), body...)
}

// OpenRecordedStop checks envelope, key, signature and payload under pub.
func OpenRecordedStop(data []byte, pub ed25519.PublicKey) (RecordedStop, error) {
	if len(pub) != ed25519.PublicKeySize {
		return RecordedStop{}, ErrWrongKey
	}
	form := recordedForm
	if len(data) > 13 && data[13] <= laterStartForm {
		form = data[13]
	}
	payload, n, err := parseEnvelope(data, KindRecordedStop, form)
	if err != nil {
		return RecordedStop{}, err
	}
	if len(data)-n != signedTrailer {
		return RecordedStop{}, fmt.Errorf("%w: signature trailer", ErrMalformed)
	}
	if record.Hash(data[n:n+32]) != sha256.Sum256(pub) {
		return RecordedStop{}, ErrWrongKey
	}
	if !ed25519.Verify(pub, recordedMessage(data[:n]), data[n+32:]) {
		return RecordedStop{}, ErrSignature
	}
	r := &reader{b: payload}
	s := RecordedStop{Question: readQuestion(r), AllowlistSHA256: r.hash(), Guard: readGuard(r),
		History: History{Length: r.u64(), SHA256: r.hash()}, Proof: r.hash(), Requested: r.uuids(maxSet)}
	for range r.count(maxTargets, 16*4+4) {
		s.Present = append(s.Present, GuestViews{Target: readTarget(r), Views: r.uuids(maxSet)})
	}
	s.Evidence = string(r.blob(maxAnswerNames))
	switch form {
	case hostBootForm:
		s.Question.HostBoot = true
	case laterStartForm:
		r.bad = !s.Question.take(r.u8()) || r.bad
	}
	if form != recordedForm {
		s.Succession = readSuccession(r, form)
	}
	if !r.done() || !s.valid() {
		return RecordedStop{}, fmt.Errorf("%w: recorded stop payload", ErrMalformed)
	}
	return s, nil
}

// OpenAttestation decodes an attestation of either form and checks its key and
// signature, and nothing about its run, plan or guard: use Verifier for a proof of
// the own attempt. The broker reads its own stored attestations with it.
func OpenAttestation(data []byte, pub ed25519.PublicKey) (SignedAttestation, error) {
	if len(pub) != ed25519.PublicKeySize {
		return SignedAttestation{}, ErrWrongKey
	}
	form := Form1
	if len(data) > 13 && data[13] == Form2 {
		form = Form2
	}
	s, err := DecodeAttestation(data, form)
	if err != nil {
		return SignedAttestation{}, err
	}
	if s.KeyID != sha256.Sum256(pub) {
		return SignedAttestation{}, ErrWrongKey
	}
	if !ed25519.Verify(pub, signedMessage(s.BodyBytes), s.Signature[:]) {
		return SignedAttestation{}, ErrSignature
	}
	return s, nil
}

// StopPins are what the asking node knows by itself.
type StopPins struct {
	Question        StopQuestion
	AllowlistSHA256 record.Hash
	Allowlist       []byte
}

// VerifyRecordedStop checks the broker's answer to p.Question. The Guard and History of
// the returned answer are the node's next floor. It takes no attestation of an earlier
// attempt. The caller must have drawn the nonce for this question and accepts one
// answer to it.
func VerifyRecordedStop(p StopPins, answer []byte) (RecordedStop, error) {
	fail := func(err error, what string) (RecordedStop, error) {
		return RecordedStop{}, fmt.Errorf("recorded stop: %s: %w", what, err)
	}
	if !p.Question.Valid() || sha256.Sum256(p.Allowlist) != p.AllowlistSHA256 {
		return fail(ErrMalformed, "pins")
	}
	allow, err := DecodeAllowlist(p.Allowlist)
	if err != nil {
		return fail(err, "allowlist")
	}
	if !allow.enrolled(p.Question.Target) {
		return fail(ErrTarget, "question")
	}
	s, err := OpenRecordedStop(answer, allow.AttestationKey[:])
	if err != nil {
		return fail(err, "answer")
	}
	if !s.Question.equal(p.Question) {
		return fail(ErrBinding, "the answer is to another question")
	}
	if s.AllowlistSHA256 != p.AllowlistSHA256 {
		return fail(ErrTarget, "answer")
	}
	if !allow.guests(s.Present) {
		return fail(ErrTarget, "the present inventory is not of the enrolled guests")
	}
	if s.Guard != (GuardBinding{}) && s.Guard.Guard != GuardID(p.Question.Target.VM) || !s.follows(p.Question.Floor) {
		return fail(ErrGuard, "the guard was put back")
	}
	if err := s.CheckViews(); err != nil {
		return fail(err, "answer")
	}
	return s, nil
}

// guests reports whether g names every enrolled guest once, in order and on its node.
func (a Allowlist) guests(g []GuestViews) bool {
	return slices.EqualFunc(a.Targets, g, func(t EnrolledTarget, v GuestViews) bool {
		return t.VM == v.Target.VM && t.Node == v.Target.Launch.Node
	})
}

// follows reports whether the answer can be later than f, or as late. That the records of
// f are part of the present ones is the broker's word: the question carries f.
func (s RecordedStop) follows(f Floor) bool {
	if f == (Floor{}) {
		return true
	}
	guard := s.Guard == f.guard || f.guard == GuardBinding{} || s.Guard.Guard == f.guard.Guard && s.Guard.Revision > f.guard.Revision
	return guard && (s.History == f.history || s.History.Length > f.history.Length)
}

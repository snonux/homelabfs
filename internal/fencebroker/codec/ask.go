package codec

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The unsigned messages between a node and the broker. They prove nothing: an answer is signed or, like the word about a
// guard, taken from whoever carries it.
const (
	magicQuestion = "HFSFSQ1\n"
	magicHostBoot = "HFSFSQ2\n" // the same, with StopQuestion.HostBoot
	magicLater    = "HFSFSQ3\n" // with LaterStart: a byte more in front, StopQuestion.Takes
	magicGuard    = "HFSFGA1\n"
)

// EncodeStopQuestion is q on its way to the broker.
func EncodeStopQuestion(q StopQuestion) ([]byte, error) {
	if !q.Valid() {
		return nil, fmt.Errorf("%w: a question about a stop lacks a part", ErrMalformed)
	}
	w := &writer{}
	switch q.form() {
	case laterStartForm:
		w.raw([]byte(magicLater))
		w.u8(q.Takes())
	case hostBootForm:
		w.raw([]byte(magicHostBoot))
	default:
		w.raw([]byte(magicQuestion))
	}
	q.write(w)
	return w.b, nil
}

// DecodeStopQuestion is strict.
func DecodeStopQuestion(data []byte) (StopQuestion, error) {
	r := &reader{b: data}
	magic := string(r.take(len(magicQuestion)))
	takes, ok := StopQuestion{HostBoot: magic == magicHostBoot}, magic == magicQuestion || magic == magicHostBoot
	if magic == magicLater {
		ok = takes.take(r.u8())
	}
	q := readQuestion(r)
	q.HostBoot, q.LaterStart = takes.HostBoot, takes.LaterStart
	if !r.done() || !ok || !q.Valid() {
		return StopQuestion{}, fmt.Errorf("%w: question about a stop", ErrMalformed)
	}
	return q, nil
}

// GuardAsk asks whether a guard still stands as an attestation has it (GuardState).
type GuardAsk struct {
	VM     record.UUID
	Launch NodeLaunch
	Guard  GuardBinding
}

func (g GuardAsk) valid() bool {
	return g.VM != record.UUID{} && validLaunch(g.Launch) && g.Guard.whole()
}

// EncodeGuardAsk is g on its way to the broker.
func EncodeGuardAsk(g GuardAsk) ([]byte, error) {
	if !g.valid() {
		return nil, fmt.Errorf("%w: a question about a guard lacks a part", ErrMalformed)
	}
	w := &writer{b: []byte(magicGuard)}
	writeTarget(w, Target{VM: g.VM, Launch: g.Launch})
	writeGuard(w, g.Guard)
	return w.b, nil
}

// DecodeGuardAsk is strict.
func DecodeGuardAsk(data []byte) (GuardAsk, error) {
	r := &reader{b: data}
	magic := string(r.take(len(magicGuard)))
	t := readTarget(r)
	g := GuardAsk{VM: t.VM, Launch: t.Launch, Guard: readGuard(r)}
	if r.bad || len(r.b) != 0 || magic != magicGuard || !g.valid() {
		return GuardAsk{}, fmt.Errorf("%w: question about a guard", ErrMalformed)
	}
	return g, nil
}

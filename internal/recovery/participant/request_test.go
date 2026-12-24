package participant

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// rightsRequest is a C2 over two predecessors, as a join of two closures has.
func rightsRequest(t testing.TB) Request {
	r := Request{Cluster: cluster, Key: key(9, StepRights, nodeC), To: launch(nodeC, life1), Trigger: transition.TriggerSequencer}
	for _, v := range []byte{0x20, 0x30} {
		h := hashOf(t, authority(v))
		r.Closes = append(r.Closes, Close{Predecessor: h, Promise: promiseBytes(t, h, 9, 2)})
	}
	slices.SortFunc(r.Closes, func(a, b Close) int { return bytes.Compare(a.Predecessor[:], b.Predecessor[:]) })
	return r
}

func answerTo(t testing.TB, r Request) []byte {
	t.Helper()
	a := Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: r.digest()}
	for i, c := range r.Closes {
		a.Results = append(a.Results, Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Done, Rights: []Right{{fence.OriginChoice, uint64(i)}, {fence.PartnerMemory, 5}}, LastState: NoLast})
	}
	b, err := EncodeAnswer(a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An answer counts only for the identical request and the launch it was for.
func TestReadAnswerBindsTheRequest(t *testing.T) {
	r := rightsRequest(t)
	raw := answerTo(t, r)
	a, err := readAnswerTo(r, raw)
	if err != nil {
		t.Fatal(err)
	}
	replies := a.Replies()
	if len(replies) != 4 {
		t.Fatalf("%d replies, want one for each right under each predecessor", len(replies))
	}
	for i, reply := range replies {
		c := r.Closes[i/2]
		if reply.Answer != fence.AnswerClosed || !bytes.Equal(reply.Promise, c.Promise) || reply.Domain.Predecessor != c.Predecessor || reply.Domain.Launch != r.To || !reply.Domain.Valid() {
			t.Fatalf("reply %d: %+v", i, reply)
		}
	}
	for name, change := range map[string]func(*Request){
		"another launch of the node": func(r *Request) { r.To = launch(nodeC, life2) },
		"another trigger":            func(r *Request) { r.Trigger = transition.TriggerCold },
		"one predecessor less":       func(r *Request) { r.Closes = r.Closes[:1] },
		"other counters": func(r *Request) {
			for i := range r.Closes {
				r.Closes[i].Promise = promiseBytes(t, r.Closes[i].Predecessor, 9, 3)
			}
		},
		"another step": func(r *Request) { r.Key.Code = StepPromise },
	} {
		other := rightsRequest(t)
		change(&other)
		if err := other.check(); err != nil {
			t.Fatalf("%s: the request itself: %v", name, err)
		}
		if other.digest() == r.digest() {
			t.Errorf("%s: the same digest", name)
		}
		if _, err := readAnswerTo(other, raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRequestRules(t *testing.T) {
	for name, change := range map[string]func(*Request){
		"no cluster":                 func(r *Request) { r.Cluster = record.UUID{} },
		"node of another":            func(r *Request) { r.Key.Instance = id(nodeB) },
		"C3":                         func(r *Request) { r.Key.Code = 35 },
		"PARTNER":                    func(r *Request) { r.Trigger = transition.TriggerPartner },
		"no predecessor":             func(r *Request) { r.Closes = nil },
		"not in order":               func(r *Request) { slices.Reverse(r.Closes) },
		"predecessor twice":          func(r *Request) { r.Closes[1] = r.Closes[0] },
		"promise at D3":              func(r *Request) { r.Key.Code = StepGate },
		"no promise at C2":           func(r *Request) { r.Closes[1].Promise = nil },
		"promise for the other":      func(r *Request) { r.Closes[1].Promise = r.Closes[0].Promise },
		"promise of another attempt": func(r *Request) { r.Closes[1].Promise = promiseBytes(t, r.Closes[1].Predecessor, 8, 2) },
		"no common counters":         func(r *Request) { r.Closes[1].Promise = promiseBytes(t, r.Closes[1].Predecessor, 9, 3) },
		"bytes behind the promise":   func(r *Request) { r.Closes[0].Promise = append(bytes.Clone(r.Closes[0].Promise), 0) },
	} {
		r := rightsRequest(t)
		change(&r)
		if err := r.check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

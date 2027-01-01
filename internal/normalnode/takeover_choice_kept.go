package normalnode

// What a node keeps of a choice that took longer than its controller waited (task ad5, review of T11, H1;
// docs/spec/Takeover/19-the-successor.md, "The choice at both nodes").

import (
	"context"
	"crypto/sha256"
	"reflect"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// keptChoice is what this node made for one question. A controller that comes back after BUSY asks the same one under another
// name (Look). Without this the node would begin again each time, and no choice that takes longer than one try would ever end.
// It is one for each launch, as the door lets one ask work at a time, and it goes with its attempt.
//
// It is no answer from memory about the disk: whoever takes it has just read the whole disk again and held it against the
// digest of S5 (makes), which names every byte that a choice is made of.
type keptChoice struct {
	promise  record.TransitionPromise
	asker    record.Launch
	question record.Hash
	made     madeChoice // without the disk
	end      error      // an end that no repeat changes, nil if there is a choice
}

// questionOf names q, with the digest of S5 in it, but not by its Look.
func questionOf(what uint8, q record.ReportChoice) (record.Hash, error) {
	q.Look = q.Successor.Closure // it has to be some ID
	raw, err := record.EncodeReportChoice(q)
	return sha256.Sum256(append(raw, what)), err
}

// makes gives what this node chooses. It reads the whole disk again, so every frame that the recovery names was there with its
// bytes a moment ago.
func (r *nodeReport) makes(ctx context.Context, what uint8, q record.ReportChoice) (m madeChoice, err error) {
	question, err := questionOf(what, q)
	if err != nil {
		return m, err
	}
	b, err := r.readsAgain(ctx, q)
	if err != nil {
		return m, err
	}
	k := r.memory().choice
	if k == nil || k.question != question || k.asker != r.asker || !reflect.DeepEqual(k.promise, r.promise) {
		r.memory().choice = nil // not both in memory
		k = &keptChoice{promise: r.promise, asker: r.asker, question: question}
		k.made, k.end = r.makesOf(ctx, b, q)
		if k.end == nil || r.endOf(k.end) != nil && ctx.Err() == nil {
			r.memory().choice = k
		}
	}
	m = k.made
	m.both = b
	return m, k.end
}

// forgetsOther drops what was made for another attempt.
func (r *nodeReport) forgetsOther() {
	m := r.memory()
	if m.choice != nil && m.choice.promise.Transition != r.promise.Transition {
		m.choice = nil
	}
	if m.disk != nil && m.disk.of.Transition != r.promise.Transition {
		m.disk = nil
	}
	if m.parts.of != r.promise.Transition {
		m.parts = transfers{of: r.promise.Transition}
	}
}

// over drops what only the steps before V1 ask for, once this node answered V1: a report alone can be 64 MiB. What I5 and V1 left stays.
func (m *reportMemory) over() {
	m.choice, m.parts.out, m.parts.holds, m.disk = nil, nil, nil, nil
}

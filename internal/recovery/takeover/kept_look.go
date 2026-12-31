package takeover

// The name of a question from S5 to V1 (its Look), and when it stays (task ad5, finding 3 of docs/reviews/REVIEW-ad5-long-look.md;
// docs/spec/Takeover/13-building-the-messages.md, "The messages of S1 and S2").

import (
	"context"
	"crypto/sha256"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Looks are the names of the questions of one step that have no answer yet but BUSY. A node keeps what it left under the name, so work that
// is longer than a whole try of the controller ends only if the next try asks by the same one. That is so too if the last ask had no answer
// at all, as a new session between the two nodes ends the older one.
//
// The answer to a kept name is never one that somebody had before: any other answer than BUSY that came here ends the name. It is of the
// same question at the same launch, and of the step that still runs, as steps only go forward (Attempt.once). It can be as old as the
// first ask by the name; only the word that a node serves is of now each time. Meanwhile nobody but that launch writes to its disk, and
// only at an ask of this attempt, while each ask, also one that is answered from what was left, is held against the launch, the promise and
// an emergency first.
//
// A name that no answer came to for staleLook ends too: behind an hour without a session nobody would hear at I4, before the commit, of a
// frame that the disk of the old A's partner took late.
type Looks map[oneQuestion]keptLook

type keptLook struct {
	name record.UUID
	last time.Time // when BUSY came last, or when it was asked first
}

// staleLook is longer than the work of a node between two answers and the pauses of the controller together.
const staleLook = 5 * time.Minute

// oneQuestion is what is asked of a launch, without the name.
type oneQuestion struct {
	what uint8
	at   record.Launch
	is   record.Hash
}

// question brings a question to a node, and gives what it left. encode puts the name into it.
func (c Courier) question(ctx context.Context, what uint8, at record.Launch, encode func(look record.UUID) ([]byte, error)) ([]byte, error) {
	plain, err := encode(record.UUID{6: 0x40, 8: 0x80, 15: 1}) // the same for each: it has to be some ID
	if err != nil {
		return nil, err
	}
	q := oneQuestion{what, at, sha256.Sum256(plain)}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	look, kept := c.Looks[q]
	if !kept || now().Sub(look.last) > staleLook {
		look.last = now()
		if look.name, err = c.NewID(); err != nil {
			return nil, err
		}
	}
	raw, err := encode(look.name)
	if err != nil {
		return nil, err
	}
	heard, ask := false, c.Ask
	c.Ask = func(ctx context.Context, q ReportCall) (record.ReportPart, error) {
		part, err := ask(ctx, q)
		heard = heard || err == nil && (part.By != at || part.State != record.ReportBusy && part.State != record.ReportMore) // MORE is of the way there
		if err == nil {
			look.last = now()
		}
		return part, err
	}
	left, err := c.push(ctx, at, record.ReportAsk{What: what}, raw)
	delete(c.Looks, q)
	if c.Looks != nil && !heard {
		c.Looks[q] = look
	}
	return left, err
}

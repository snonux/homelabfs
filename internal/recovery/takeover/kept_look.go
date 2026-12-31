package takeover

// The name of a question from S5 to V1 (its Look), and when it stays (task ad5, finding 3 of docs/reviews/REVIEW-ad5-long-look.md;
// docs/spec/Takeover/13-building-the-messages.md, "The messages of S1 and S2").

import (
	"context"
	"crypto/sha256"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Looks are the names of the questions of one step whose last answer was BUSY. A node keeps what it left under the name, so work that
// is longer than a whole try of the controller ends only if the next try asks by the same one.
//
// The answer to a kept name is never one that somebody had before: any other answer than BUSY, also none, ends the name. It is of the
// same question at the same launch, and of the step that still runs, as steps only go forward (Attempt.once). It can be as old as the
// first BUSY. Meanwhile nobody but that launch writes to its disk, and only at an ask of this attempt, while each ask, also one that is
// answered from what was left, is held against the launch, the promise and an emergency first.
type Looks map[oneQuestion]record.UUID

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
	look, kept := c.Looks[q]
	if !kept {
		if look, err = c.NewID(); err != nil {
			return nil, err
		}
	}
	raw, err := encode(look)
	if err != nil {
		return nil, err
	}
	left, err := c.push(ctx, at, record.ReportAsk{What: what}, raw)
	delete(c.Looks, q)
	if c.Looks != nil && isBusy(err) {
		c.Looks[q] = look
	}
	return left, err
}

func isBusy(err error) bool {
	says := new(reportSays)
	return errors.As(err, &says) && says.part.State == record.ReportBusy
}

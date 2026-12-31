package takeover

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// WithoutSequencer is S4 for an old sequencer whose disk never comes (SurveyConfig.Equivalents). noOwnWrites says that it
// never had a client of its own nor ran a transaction under the old authority (survey.Attempt.NoOwnWrites). A partner that lives
// and knows better ends the attempt. Without that, and without a partner
// that kept its RAM, the attempt waits by the name of these clients. kept, if there is one, reads the set of a partner that kept
// its RAM in the journals of this node, which has those of both since S2 (survey.KeptWordOf); nil: nobody wrote one.
func WithoutSequencer(noOwnWrites bool, kept func(context.Context, record.NormalAuthority) (survey.KeptWord, error)) func(context.Context, Survey) ([]selection.Equivalent, error) {
	return func(ctx context.Context, s Survey) ([]selection.Equivalent, error) {
		var said []record.OriginCloseReport
		for _, set := range s.Sets {
			said = append(said, set.Records...)
		}
		a := survey.Attempt{Authority: s.Authority, Promise: s.Promise, Excluded: s.Excluded, NoOwnWrites: noOwnWrites}
		if kept != nil {
			word, err := kept(ctx, s.Authority)
			if err != nil {
				return nil, err
			}
			a.Kept = word
		}
		proven, err := survey.LostSequencer(a, s.Missing, said)
		name := "own-writes:" + s.Authority.Sequencer.Incarnation.String()
		switch {
		case errors.Is(err, survey.ErrOwnWrites):
			err = &passing{name, err}
		case errors.Is(err, survey.ErrOwnDenied):
			err = &surveyEnd{participant.AskQuarantined, name, err}
		}
		return proven, err
	}
}

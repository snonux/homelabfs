package takeover

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// WithoutSequencer is S4 for an old sequencer whose disk never comes (SurveyConfig.Equivalents). noOwnWrites says that it
// never had clients of its own under the old authority (survey.Attempt.NoOwnWrites). Without that, and without a partner
// that kept its RAM, the attempt waits by the name of these clients.
func WithoutSequencer(noOwnWrites bool) func(context.Context, Survey) ([]selection.Equivalent, error) {
	return func(_ context.Context, s Survey) ([]selection.Equivalent, error) {
		var said []record.OriginCloseReport
		for _, set := range s.Sets {
			said = append(said, set.Records...)
		}
		a := survey.Attempt{Authority: s.Authority, Promise: s.Promise, Excluded: s.Excluded, NoOwnWrites: noOwnWrites}
		proven, err := survey.LostSequencer(a, s.Missing, said)
		if errors.Is(err, survey.ErrOwnWrites) {
			err = &passing{"own-writes:" + s.Authority.Sequencer.Incarnation.String(), err}
		}
		return proven, err
	}
}

package exclusion

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// Once the questions of an attempt about a launch are used up no answer ends its wait, so that one has the name of a wait that
// only a new command ends.
func TestTheLastQuestionNeedsANewCommand(t *testing.T) {
	g := guest{}
	g.Launch.Node = record.UUID{4}
	if got := takeover.WaitReason((&Excluder{}).pause(record.UUID{1}, g, maxQuestions)); got != takeover.NewCommand+g.node().String() {
		t.Fatal(got)
	}
}

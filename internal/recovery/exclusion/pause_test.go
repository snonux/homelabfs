package exclusion

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// Once the questions of an attempt about a launch are used up no answer ends its wait, so that one has the name of a wait that
// only a new command ends.
func TestTheLastQuestionNeedsANewCommand(t *testing.T) {
	g := guest{}
	g.Launch.Node = record.UUID{4}
	if got := takeover.WaitReason((&Excluder{}).pause(record.UUID{1}, g, maxQuestions)); got != takeover.NewCommand+g.node().String() {
		t.Fatal(got)
	}
	e := &Excluder{cfg: Config{Clock: transport.WallClock()}, next: map[of]time.Time{}}
	if g.again = true; e.pause(record.UUID{1}, g, maxQuestions) != nil { // at I5 a new command goes on with the same attempt
		t.Fatal("I5 has a last question")
	}
}

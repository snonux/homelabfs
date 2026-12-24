package daemoncli

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Independent review of task 9d5, slice 6c0. See REVIEW-9d5-6c.md.

// F3. The log takes four failures of an operation in an hour, and the producer's
// texts name slots, so four damaged checkpoints use them up. A pass that hangs
// after that is reported once and never again: is it ever in the log?
func TestR9d56c0HangAfterFourFailures(t *testing.T) {
	now := time.Unix(1, 0)
	var lines []string
	l := newFaultLog(func() time.Time { return now }, func(_ string, _ fsapi.UUID, err error, _ int) { lines = append(lines, fmt.Sprint(err)) })
	for slot := range 4 {
		l.report("checkpoint producer", fsapi.UUID{}, fmt.Errorf("the current checkpoint cannot be read back, at slot %d", slot))
		now = now.Add(time.Minute)
	}
	const late = "the checkpoint pass still runs"
	l.report("checkpoint producer", fsapi.UUID{}, errors.New(late)) // the only report of the hang
	t.Logf("%d lines, the last: %s", len(lines), lines[len(lines)-1])
	if lines[len(lines)-1] != late {
		t.Error("the hang is not in the log, and nothing reports it again")
	}
}

package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// C40: another process declares an emergency while this node runs, with the boot gate and without it. It comes
// before each of the three looks of an ask. Until then the node answers; from then on it answers nothing, gives
// no stored answer either, and an ask that it met before its first effect has stopped nothing.
func TestAnEmergencyThatBeginsWhileTheNodeRuns(t *testing.T) {
	for _, gated := range []bool{true, false} {
		for _, step := range everyStep {
			for look := 1; look <= 3; look++ {
				overtaken(t, gated, step, look)
			}
		}
	}
}

// overtaken is one ask that the emergency meets at that look, and all steps after it.
func overtaken(t *testing.T, gated bool, step uint16, look int) {
	t.Helper()
	h, f := gatedNode(t)
	still, asked, turn := openRegistry(t, f).StillNormal(time.Minute), 0, 0
	h.cfg.Replication.Takeover.Barred = func() error {
		if asked++; asked == turn {
			f.Intent()
		}
		return still()
	}
	if gated {
		h.cfg.Emergency = realBoot(t, f)
	}
	n := h.start()
	door := h.steps(n)
	rights, err := n.rightsUnder(h.auth, h.hash())
	if err != nil {
		t.Fatal(err)
	}
	turn = asked + look
	r, err := askDoor(t.Context(), door, h.ask(n, step))
	if !errors.Is(err, participant.ErrEmergency) || !errors.Is(err, hostreg.ErrEmergency) || r.Answer != nil {
		t.Fatalf("gate %v, step %#x, look %d: %+v, %v", gated, step, look, r, err)
	}
	stored := 0
	if look == 3 { // the step was through, and an answer is kept
		stored = answersWithout(t, step)
	}
	if h.answers() != stored || stopped(rights) != (look == 3) {
		t.Fatalf("gate %v, step %#x, look %d: %d answers, stopped %v", gated, step, look, h.answers(), stopped(rights))
	}
	for _, s := range everyStep {
		if r, err := askDoor(t.Context(), door, h.ask(n, s)); !errors.Is(err, hostreg.ErrEmergency) || r.Answer != nil || h.answers() != stored {
			t.Fatalf("gate %v, step %#x in the emergency: %+v, %v", gated, s, r, err)
		}
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
}

func stopped(rights []*fence.Participant) bool {
	for _, r := range rights {
		select {
		case <-r.Stopped():
			return true
		default:
		}
	}
	return false
}

// answersWithout is how many answers such a node stores for step when there is no emergency.
func answersWithout(t *testing.T, step uint16) int {
	t.Helper()
	h, _ := gatedNode(t)
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, step)); step == participant.StepGate && err != nil {
		t.Fatal(err)
	}
	return h.answers()
}

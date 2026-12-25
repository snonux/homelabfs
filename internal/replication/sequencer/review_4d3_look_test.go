package sequencer_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review of r15 slice 4d-3 (crashes and restarts in a run, and the joining of the one
// order). My own attacks over the author's joined harness: the real Machine, view,
// verifier and service of A.

// lookRefuseNext lets the gate refuse exactly the next run that asks, and then moves on.
func (j *joined) lookRefuseNext() {
	j.t.Helper()
	asked := len(j.gate.asked)
	j.gate.refuse = fsapi.Busy
	j.until(func() bool { return len(j.gate.asked) > asked })
	j.gate.refuse = nil
}

// Attack 3: missingAffinity and a request that comes before the affinity is protected.
// A session is open and the affinity was left out (its run was refused together with
// another session's). The service publishes it by itself once it is at rest, and from the
// moment it has submitted that run it takes requests. One comes at once and is queued
// behind the affinity's run. The order refuses that run, as it may refuse any run that was
// granted nothing. The request gets its turn all the same. It must not get a claim and a
// terminal answer that only says that the affinity was not there yet.
//
// RED on purpose (finding X1 of REVIEW-r15-4d3-look.md).
func TestLook4d3ARequestBehindARefusedAffinity(t *testing.T) {
	j := newJoined(t)
	other := j.session
	other.Nonce = uid(77)
	first, err := fsapi.NewSessionRequest(other, owner)
	if err != nil {
		t.Fatal(err)
	}
	// Two sessions: the run of the first one brings the affinity, and is refused.
	one, two := j.service.RegisterSession(first), j.service.RegisterSession(j.client)
	j.lookRefuseNext()
	if out := answerOf(j, one); out.State != fsapi.SessionRejected {
		t.Fatalf("the first session: %+v", out)
	}
	if out := answerOf(j, two); out.State != fsapi.SessionReady {
		t.Fatalf("the second session: %+v", out)
	}
	// The service has submitted the missing affinity by now, or does so with this request.
	request := j.move(1, here, there)
	j.lookRefuseNext() // the run of the affinity
	out := answerOf(j, request)
	t.Logf("the request behind the refused affinity: %+v", out)
	if out.State == fsapi.Rejected && out.Claimed {
		t.Errorf("the request was claimed and rejected for good with code %v, only because the affinity's run was refused before it", out.Code)
	}
	// Whatever it was told, the same request again must tell the same, or go through.
	again := answerOf(j, j.move(1, here, there))
	t.Logf("the same again: %+v", again)
	if out.State == fsapi.Rejected && !out.Claimed && again.State != fsapi.Committed {
		t.Errorf("it was as if never asked for, but again it gets %+v", again)
	}
}

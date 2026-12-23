package csihost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Tests from the review of task cc5, round 1, and of what it asked for.

// slowProof is a proof during which the test does something.
type slowProof struct {
	*fakeLaunches
	in func()
}

func (s *slowProof) Client(ctx context.Context, l string) error {
	if s.in != nil {
		s.in()
	}
	return s.fakeLaunches.Client(ctx, l)
}

// TestReviewEndDuringTheProof: the VM ends while it is proved and before the tie. Nothing
// is tied or recorded.
func TestReviewEndDuringTheProof(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.c.Launches = &slowProof{h.launches, h.launches.reboot}
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "ended meanwhile", err, csirecord.ErrOtherBoot)
	if cur, ok := h.current(); ok || len(h.c.Boots.known) != 0 {
		t.Fatalf("stage %+v, boots %v", cur, h.c.Boots.known)
	}
	h.c.Launches = h.launches
	h.mustSettle()
	h.want("ended meanwhile", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
}

// TestReviewNobodyWaitsForTheProof: while a proof runs, the settle loop ends the stage of a
// guest that is gone, a lost claim takes the export away, and an Unstage works. The Stage
// then finds what they did. Only another Stage is refused.
func TestReviewNobodyWaitsForTheProof(t *testing.T) {
	for what, c := range map[string]struct {
		in   func(*testing.T, *host, uint64)
		want error
	}{
		"end": {func(t *testing.T, h *host, _ uint64) {
			h.launches.over["vm1"] = true
			h.mustSettle()
			if c := h.claim(); c.Stage != 0 || len(c.Unproven) != 1 {
				t.Errorf("claim %+v", c)
			}
		}, csirecord.ErrOtherBoot},
		"unstage": {func(t *testing.T, h *host, s uint64) {
			if err := h.unstage(boot1, s); err != nil {
				t.Error("Unstage:", err)
			}
		}, csirecord.ErrStaleAuthority},
		"claim": {func(t *testing.T, h *host, _ uint64) {
			h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
			_, err := h.Claim(t.Context(), volA)
			wantErr(t, "Claim", err, csirecord.ErrNoClaim)
			h.want("claim lost", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
		}, nil},
	} {
		h := newHost(t)
		h.mustSettle()
		s := h.mustStage(boot1)
		q := h.request(boot1)
		ran := false
		h.c.Launches = &slowProof{h.launches, func() {
			ran = true
			_, err := h.Stage(t.Context(), h.request(boot2))
			wantErr(t, what+": a second Stage", err, csirecord.ErrBusy)
			c.in(t, h, s)
		}}
		_, err := h.Stage(t.Context(), q)
		if err == nil || c.want != nil && !errors.Is(err, c.want) || !ran {
			t.Errorf("%s: %v, want %v", what, err, c.want)
		}
		if _, serving := h.auth.Serving(); serving {
			t.Error("serves after:", what)
		}
	}
}

// TestRefusedGuestIsLogged: once for each new reason and once when the proof is back, and
// GuestRefused says so meanwhile. An answer that nobody waits for says nothing.
func TestRefusedGuestIsLogged(t *testing.T) {
	var log bytes.Buffer
	h := newHost(t)
	h.log = slog.New(slog.NewTextHandler(&log, nil))
	h.start()
	h.mustSettle()
	log.Reset()
	lines := func(what string, refused bool, want ...string) {
		t.Helper()
		if got := strings.Count(log.String(), "\n"); got != len(want) || h.GuestRefused() != refused {
			t.Errorf("%s: %d lines, refused %v:\n%s", what, got, h.GuestRefused(), log.String())
		}
		for _, text := range want {
			if !strings.Contains(log.String(), text) {
				t.Errorf("%s: %q is not in\n%s", what, text, log.String())
			}
		}
		log.Reset()
	}
	try := func(boot csirecord.ID) {
		for range 3 {
			if _, err := h.Stage(t.Context(), h.request(boot)); err == nil {
				t.Fatal("staged")
			}
		}
	}
	h.launches.notClient = errOtherVM
	try(boot1)
	lines("no proof", true, errOtherVM.Error())
	try(boot2)
	lines("the same reason", true)
	h.launches.notClient = errors.New("no ARP entry")
	try(boot1)
	lines("another reason", true, "no ARP entry")
	h.launches.err = errors.New("cannot look")
	try(boot1)
	lines("no launch", true, "cannot look")
	h.launches.err, h.launches.notClient = nil, nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _ = h.Stage(ctx, h.request(boot1))
	lines("the caller left", true)
	h.mustStage(boot1)
	h.mustStage(boot1)
	lines("proved", false, "proved again")
}

// TestReviewAbandonedWhileTheGuestRuns: the settle loop ends an abandoned stage of a guest
// that runs, in every state of the claim. Nothing is served, freed for another worker while
// the claim names it, or blocks the guest's next Stage.
func TestReviewAbandonedWhileTheGuestRuns(t *testing.T) {
	h := abandoned(t) // the claim names the stage: its swap was committed
	cur, _ := h.current()
	if c := h.claim(); c.Stage != cur.Generation {
		t.Fatalf("claim %+v", c)
	}
	h.memory.SetAvailable(false)
	wantErr(t, "no claim store", h.settleNow(), coord.ErrUnavailable)
	h.want("no claim store", "", csihostapi.AnswerRefusing)
	h.disk.Crash()
	h.start()
	h.memory.SetAvailable(true)
	h.mustSettle()
	if _, ok := h.current(); ok {
		t.Fatal("not finished")
	}
	if c := h.claim(); c.Worker != "" || c.Highest != cur.Generation {
		t.Fatalf("claim %+v", c)
	}
	if err := h.unstage(boot1, cur.Generation); err != nil { // the guest's repetition
		t.Fatal(err)
	}
	if next := h.mustStage(boot1); next <= cur.Generation {
		t.Fatal(next)
	}
	h.want("again", "", csihostapi.AnswerServing)
}

// TestReviewServedIsNeverClaiming: whatever was returned to a guest is "staged" on disk,
// also after a power loss, so its end can never be "abandoned".
func TestReviewServedIsNeverClaiming(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.disk.Crash()
	h.start()
	h.mustSettle()
	if cur, ok := h.current(); !ok || cur.State != csirecord.Staged || cur.Generation != s {
		t.Fatalf("%+v", cur)
	}
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.unstage(boot1, s) == nil {
		t.Fatal("no error")
	}
	if cur, _ := h.current(); cur.End != csirecord.Unmounted {
		t.Fatalf("%+v", cur)
	}
	h.launches.err = errors.New("cannot look")
	if h.settleNow() == nil {
		t.Error("an unmounted end was finished without a look")
	}
}

// TestReviewDiskFaults cuts the first Stage at each disk step. A stage that is then
// "claiming" was not answered; one that was answered is "staged".
func TestReviewDiskFaults(t *testing.T) {
	for step := 1; step < 40; step++ {
		h := newHost(t)
		h.mustSettle()
		q := h.request(boot1)
		h.kill.left = step
		_, err := h.Stage(t.Context(), q)
		_, serving := h.auth.Serving()
		if err != nil && serving {
			t.Fatal(step, "serves after", err)
		}
		h.disk.Crash()
		h.start()
		cur, ok := h.current()
		if err == nil && (!ok || cur.State != csirecord.Staged) {
			t.Fatalf("%d: answered, but %+v", step, cur)
		}
		if err == nil {
			return
		}
	}
	t.Fatal("never complete")
}

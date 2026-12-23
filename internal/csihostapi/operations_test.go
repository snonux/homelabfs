package csihostapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
)

// TestStagePublishUnstage runs the whole life of a mount against real records.
func TestStagePublishUnstage(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	var st StatusResult
	c.want(c.call(OpStatus, viewA(), &st), "", "")
	if !st.Ready || st.Stage != nil || st.Authority != h.backend.auth {
		t.Fatalf("status %+v", st)
	}
	var staged, again StageResult
	c.want(c.call(OpStage, h.stageA(), &staged), "", "")
	c.want(c.call(OpStage, h.stageA(), &again), "", "")
	if staged != again || staged != (StageResult{1, testExport, testFileID}) {
		t.Fatalf("stage %+v, then %+v", staged, again)
	}
	var claim ClaimResult
	c.want(c.call(OpClaimStatus, viewA(), &claim), "", "")
	if claim != (ClaimResult{Worker: "r0", Stage: 1}) {
		t.Fatalf("claim %+v", claim)
	}
	p := h.publishA(staged.Stage)
	var published PublishResult
	c.want(c.call(OpPublish, p, &published), "", "")
	c.want(c.call(OpUnstage, UnstageRequest{refA(1), h.backend.auth}, nil), CodeRefused, "live-publications")
	c.want(c.call(OpStatus, viewA(), &st), "", "")
	if st.Stage == nil || len(st.Stage.Publications) != 1 || st.Stage.Publications[0].Target != p.Target {
		t.Fatalf("status %+v", st)
	}
	old := h.backend.auth
	old.Epoch++
	c.want(c.call(OpUnpublish, UnpublishRequest{csirecord.PublishRequest{StageRef: p.StageRef, Pod: p.Pod, Target: p.Target, Mode: p.Mode, Authority: old}, published.Publication}, nil), CodeUnavailable, "stale-authority")
	c.want(c.call(OpUnpublish, UnpublishRequest{p, published.Publication}, nil), "", "")
	c.want(c.call(OpUnstage, UnstageRequest{refA(1), h.backend.auth}, nil), "", "")
	c.want(c.call(OpUnstage, UnstageRequest{refA(1), h.backend.auth}, nil), "", "") // stale: a no-op
	if len(h.backend.store.Stages()) != 0 {
		t.Fatal("a stage is left")
	}
	if got := h.events.take(); len(got) != 0 {
		t.Fatalf("normal answers made security events: %v", got)
	}
}

// TestStageNeedsTheInstalledAuthority: an authority that differs from the
// installed one in any field stages nothing and takes no claim.
func TestStageNeedsTheInstalledAuthority(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	for name, change := range map[string]func(*csirecord.Authority){
		"incarnation":  func(a *csirecord.Authority) { a.Incarnation = tid(99) },
		"later epoch":  func(a *csirecord.Authority) { a.Epoch = 1<<64 - 1 },
		"next epoch":   func(a *csirecord.Authority) { a.Epoch++ },
		"closure":      func(a *csirecord.Authority) { a.Closure = strings.Repeat("cd", 32) },
		"closure byte": func(a *csirecord.Authority) { a.Closure = "ac" + a.Closure[2:] },
	} {
		r := h.stageA()
		change(&r.Authority)
		if e := c.call(OpStage, r, nil); e == nil || *e != (Error{CodeUnavailable, "stale-authority"}) {
			t.Errorf("%s: got %v", name, e)
		}
		if n := len(h.backend.store.Stages()); n != 0 {
			t.Errorf("%s: %d stages", name, n)
		}
		claim, err := csirecord.ReadClaim(t.Context(), h.backend.claims, volA)
		if err != nil || claim.Claim.Worker != "" || claim.Claim.Highest != 0 {
			t.Errorf("%s: claim %+v, %v", name, claim.Claim, err)
		}
	}
	c.want(c.call(OpStage, h.stageA(), nil), "", "")
}

// TestRebootIsNotAnUnmount is K01: after a guest reboot the node service cannot
// end the old boot's stage or its publications. Only the host does, and then
// the stage keeps blocking other workers.
func TestRebootIsNotAnUnmount(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	ctx, a := t.Context(), authorityOf(5)
	r1 := newStore(t, h.backend.claims, "r1", 4)
	blocked := func(when string) {
		t.Helper()
		r := h.stageA()
		r.Authority = a
		if s, err := r1.Stage(ctx, r, a); !errors.Is(err, csirecord.ErrClaimHeld) {
			t.Fatalf("%s: r1 staged %d, %v", when, s, err)
		}
	}
	// 1. The old boot stages and publishes.
	c.want(c.call(OpStage, h.stageA(), nil), "", "")
	c.want(c.call(OpPublish, h.publishA(1), nil), "", "")
	// 2. The new boot cannot stage.
	next := h.stageA()
	next.Boot = boot2
	c.want(c.call(OpStage, next, nil), CodeUnavailable, "other-stage")
	// 3. It reads the generation and the authority, and tries to clean up.
	var st StatusResult
	c.want(c.call(OpStatus, viewA(), &st), "", "")
	old := inBoot(boot2, refA(st.Stage.Generation))
	claim, err := csirecord.ReadClaim(ctx, h.backend.claims, volA)
	if err != nil {
		t.Fatal(err)
	}
	p := h.publishA(1)
	p.StageRef = old
	unpublish, unstage := UnpublishRequest{p, 1}, UnstageRequest{old, st.Authority}
	for _, r := range []struct {
		o Operation
		r any
	}{{OpUnpublish, unpublish}, {OpPublish, p}, {OpUnstage, unstage}} {
		if e := c.call(r.o, r.r, nil); e == nil || *e != (Error{CodeUnavailable, "other-boot"}) {
			t.Errorf("%s from the new boot: got %v", r.o, e)
		}
	}
	if cur, _ := h.backend.store.Current(volA); !reflect.DeepEqual(cur, *st.Stage) {
		t.Errorf("record changed from %+v to %+v", *st.Stage, cur)
	}
	if again, err := csirecord.ReadClaim(ctx, h.backend.claims, volA); err != nil || !reflect.DeepEqual(claim, again) {
		t.Errorf("claim changed from %+v to %+v, %v", claim, again, err)
	}
	// 4. The other worker stays out.
	blocked("before the host saw the end")
	if err := h.backend.store.EndBoot(ctx, refA(1), h.backend.auth, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	blocked("after the host saw the end")
	// Now the generations are over, and the same requests are no-ops.
	c.want(c.call(OpUnpublish, unpublish, nil), "", "")
	c.want(c.call(OpUnstage, unstage, nil), "", "")
	var staged StageResult
	c.want(c.call(OpStage, next, &staged), "", "")
	c.want(c.call(OpUnstage, unstage, nil), "", "")
	c.want(c.call(OpUnstage, UnstageRequest{inBoot(boot2, refA(staged.Stage)), st.Authority}, nil), "", "")
	blocked("after the new stage ended")
	var got ClaimResult
	c.want(c.call(OpClaimStatus, viewA(), &got), "", "")
	if got != (ClaimResult{Worker: "r0", Unproven: 1}) {
		t.Fatalf("claim %+v", got)
	}
}

// TestTransitionDuringStage: a stage recorded under an authority that was
// replaced meanwhile does not get stuck, even if the claim store is down when
// it should be readopted.
func TestTransitionDuringStage(t *testing.T) {
	for name, down := range map[string]bool{"claim store up": false, "claim store down": true} {
		t.Run(name, func(t *testing.T) {
			h := start(t, nil)
			b := h.backend
			var transition error
			b.during = func() { transition = b.transition(context.Background(), volA) }
			if down {
				b.recorded = func() { b.claims.SetAvailable(false) }
			}
			h.run()
			c := h.connect()
			c.want(c.call(OpStage, h.stageA(), nil), CodeUnavailable, "stale-authority")
			b.during, b.recorded = nil, nil
			if !errors.Is(transition, csirecord.ErrNotStaged) {
				t.Fatalf("the transition should find no stage: %v", transition)
			}
			var st StatusResult
			if down {
				c.want(c.call(OpStatus, viewA(), &st), "", "")
				if st.Ready || st.Reason != ReasonUnverified {
					t.Fatalf("status %+v", st)
				}
				b.claims.SetAvailable(true)
			}
			c.want(c.call(OpStatus, viewA(), &st), "", "")
			if !st.Ready || st.Authority.Epoch != 2 || st.Stage == nil || st.Stage.Authority != st.Authority {
				t.Fatalf("status %+v", st)
			}
			r := h.stageA()
			r.Authority = st.Authority
			var staged StageResult
			c.want(c.call(OpStage, r, &staged), "", "")
			if staged.Stage != 1 {
				t.Fatalf("stage %d", staged.Stage)
			}
			c.want(c.call(OpUnstage, UnstageRequest{refA(1), st.Authority}, nil), "", "")
		})
	}
}

// TestAnotherWorkersClaim: r0 sees exactly who holds or blocks the volume, and
// nothing it sends changes that.
func TestAnotherWorkersClaim(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	ctx, a := t.Context(), authorityOf(5)
	r1 := newStore(t, h.backend.claims, "r1", 4)
	hold := func() uint64 {
		t.Helper()
		r := h.stageA()
		r.Authority = a
		s, err := r1.Stage(ctx, r, a)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	check := func(want ClaimResult) {
		t.Helper()
		before, err := csirecord.ReadClaim(ctx, h.backend.claims, volA)
		if err != nil {
			t.Fatal(err)
		}
		c.want(c.call(OpStage, h.stageA(), nil), CodeUnavailable, "claim-held")
		for _, o := range operations {
			if o != OpStage {
				_ = c.call(o, h.requests(volA, "music-writer")[o], nil)
			}
		}
		var got ClaimResult
		c.want(c.call(OpClaimStatus, viewA(), &got), "", "")
		if got != want {
			t.Fatalf("claim %+v, want %+v", got, want)
		}
		if after, err := csirecord.ReadClaim(ctx, h.backend.claims, volA); err != nil || !reflect.DeepEqual(before, after) {
			t.Fatalf("claim changed from %+v to %+v, %v", before, after, err)
		}
	}
	s := hold()
	check(ClaimResult{Worker: "r1", Stage: s})
	revoke := func(context.Context) error { return nil }
	// r1's guest rebooted: nothing is staged there, but nothing was proved.
	if err := r1.EndBoot(ctx, refA(s), a, revoke); err != nil {
		t.Fatal(err)
	}
	check(ClaimResult{Worker: "r1", Unproven: 1})
	s = hold()
	check(ClaimResult{Worker: "r1", Stage: s, Unproven: 1})
}

// TestUnpublishNamesItsGeneration: the caller's generation counts, and a stale
// repeat never retires a newer publication.
func TestUnpublishNamesItsGeneration(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	c.want(c.call(OpStage, h.stageA(), nil), "", "")
	publish := func(p csirecord.PublishRequest, want uint64) {
		t.Helper()
		var r PublishResult
		c.want(c.call(OpPublish, p, &r), "", "")
		if r.Publication != want {
			t.Fatalf("publication %d, want %d", r.Publication, want)
		}
	}
	live := func(want ...uint64) {
		t.Helper()
		cur, _ := h.backend.store.Current(volA)
		var got []uint64
		for _, p := range cur.Publications {
			got = append(got, p.Generation)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("live publications %v, want %v", got, want)
		}
	}
	first, second := h.publishA(1), h.publishA(1)
	second.Pod, second.Target = "pod-2", "/pods/2/mount"
	publish(first, 1)
	publish(second, 2)
	c.want(c.call(OpUnpublish, UnpublishRequest{second, 1}, nil), CodeRefused, "generation-mismatch")
	c.want(c.call(OpUnpublish, UnpublishRequest{second, 3}, nil), CodeRefused, "unknown-generation")
	live(1, 2)
	c.want(c.call(OpUnpublish, UnpublishRequest{second, 2}, nil), "", "")
	live(1)
	publish(second, 3)
	c.want(c.call(OpUnpublish, UnpublishRequest{second, 2}, nil), "", "") // stale
	live(1, 3)
}

// TestSECHostAPIOperationSet is SEC06: only the eight operations exist.
func TestSECHostAPIOperationSet(t *testing.T) {
	want := []Operation{"Status", "Stage", "Unstage", "Publish", "Unpublish", "ClaimStatus", "RequestExclusion", "ExclusionStatus"}
	if !slices.Equal(operations, want) {
		t.Fatalf("operations %v", operations)
	}
	var methods []string
	for b, i := reflect.TypeFor[Backend](), 0; i < b.NumMethod(); i++ {
		methods = append(methods, b.Method(i).Name)
	}
	if !slices.Equal(methods, []string{"Claim", "Publish", "Stage", "Status", "Unpublish", "Unstage"}) {
		t.Fatalf("backend methods %v", methods)
	}
	h := running(t, nil)
	c := h.connect()
	for _, o := range []Operation{"", "status", "Stage ", "Fence", "EndBoot", "ProvisionClaim", "Readopt", "Promote", "AcceptLoss", "EmergencyActivate", "AddMember", "Snapshot", "Rollback", "Recover", "Replicate", "Shutdown"} {
		c.want(c.call(o, viewA(), nil), CodeDenied, "unknown-operation")
		if e := h.wantEvent(secevent.HostAPIOperationRefused); e.Kind != 0 {
			t.Fatalf("event %v", e)
		}
	}
	h.wantNoCall()
	// Every listed one is reachable, on the same connection.
	for i, o := range operations {
		if e := c.call(o, h.requests(volA, "music-writer")[o], nil); e != nil && e.Reason == "unknown-operation" {
			t.Fatalf("%s: %v", o, e)
		}
		if int(o.number()) != i+1 {
			t.Fatalf("%s has number %d", o, o.number())
		}
	}
}

// TestSECHostAPIExclusionRefused is D5a and D6.
func TestSECHostAPIExclusionRefused(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	x := ExclusionRequest{Volume: volA, View: "music-writer", Worker: "r1", Stage: 4}
	for range 2 {
		c.want(c.call(OpRequestExclusion, x, nil), CodeRefused, "exclusion-unavailable")
		if e := h.wantEvent(secevent.HostAPIOperationRefused); e.Volume != fsapi.UUID(volA) || e.Kind != OpRequestExclusion.number() {
			t.Fatalf("event %v", e)
		}
		var state ExclusionResult
		c.want(c.call(OpExclusionStatus, x, &state), "", "")
		if state.State != ExclusionNone {
			t.Fatalf("state %q", state.State)
		}
	}
	x.Stage = 0
	c.want(c.call(OpExclusionStatus, x, nil), CodeInvalid, "invalid-request")
	h.wantEvent(secevent.HostAPIRequestMalformed)
	h.wantNoCall()
}

// TestSECHostAPIViewAllowlist is SEC06: a foreign volume or view is refused the
// same way whether or not it exists, for every operation.
func TestSECHostAPIViewAllowlist(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	for _, v := range []struct {
		volume csirecord.ID
		view   string
	}{{volForeign, "music-writer"}, {csirecord.ID{}, "music-writer"}, {volA, "nosuch"}, {volA, "sync-data"}, {volB, "music-writer"}, {volA, ""}, {volA, "../music-writer"}} {
		for o, r := range h.requests(v.volume, v.view) {
			c.want(c.call(o, r, nil), CodeDenied, "view-not-allowed")
			if e := h.wantEvent(secevent.HostAPIViewRefused); e.Volume != fsapi.UUID(v.volume) || e.Kind != o.number() {
				t.Fatalf("event %v", e)
			}
		}
	}
	h.wantNoCall()
}

// TestUnenforcedViewsAndModes is D1 and D8.
func TestUnenforcedViewsAndModes(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	const rw, ro = csirecord.SingleNodeWriter, csirecord.MultiNodeReaderOnly
	for _, x := range []struct {
		volume csirecord.ID
		view   string
		mode   csirecord.Mode
		reason string
	}{
		{volRO, "part", rw, "view-enforcement-missing"},
		{volRO, "part", ro, "view-enforcement-missing"},
		{volRO, "ro-part", ro, "view-enforcement-missing"},
		{volA, "music-writer", ro, "view-enforcement-missing"}, // nothing enforces RO there
		{volRO, "reader", rw, "access-mode-refused"},
		{volRO, "reader", csirecord.SingleNodeMultiWriter, "access-mode-refused"},
	} {
		s, p := h.stageA(), h.publishA(1)
		s.Volume, s.View, s.Mode, p.Volume, p.View, p.Mode = x.volume, x.view, x.mode, x.volume, x.view, x.mode
		c.want(c.call(OpStage, s, nil), CodeRefused, x.reason)
		h.wantEvent(secevent.HostAPIOperationRefused)
		c.want(c.call(OpPublish, p, nil), CodeRefused, x.reason)
		h.wantEvent(secevent.HostAPIOperationRefused)
	}
	for mode, reason := range map[csirecord.Mode]string{csirecord.MultiNodeMultiWriter: "access-mode-refused", "": "invalid-request", "RWO": "invalid-request"} {
		s, p := h.stageA(), h.publishA(1)
		s.Mode, p.Mode = mode, mode
		c.want(c.call(OpStage, s, nil), CodeInvalid, reason)
		h.wantEvent(secevent.HostAPIRequestMalformed)
		c.want(c.call(OpPublish, p, nil), CodeInvalid, reason)
		h.wantEvent(secevent.HostAPIRequestMalformed)
	}
	h.wantNoCall()
}

// TestReadOnlyViewIsServed: the read-only view of the allowlist passes as such, from Status
// to Unstage.
func TestReadOnlyViewIsServed(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	all := h.requests(volRO, "reader")
	s := all[OpStage].(csirecord.StageRequest)
	s.Mode = csirecord.MultiNodeReaderOnly
	var staged StageResult
	c.want(c.call(OpStage, s, &staged), "", "")
	p := all[OpPublish].(csirecord.PublishRequest)
	p.Mode, p.Stage = s.Mode, staged.Stage
	var published PublishResult
	c.want(c.call(OpPublish, p, &published), "", "")
	var st StatusResult
	c.want(c.call(OpStatus, all[OpStatus], &st), "", "")
	if !st.ReadOnly || st.Stage == nil || !st.Stage.ReadOnly || len(st.Stage.Publications) != 1 {
		t.Fatalf("status %+v", st)
	}
	c.want(c.call(OpUnpublish, UnpublishRequest{p, published.Publication}, nil), "", "")
	c.want(c.call(OpUnstage, UnstageRequest{p.StageRef, p.Authority}, nil), "", "")
}

// TestStatusBytesOfAWriter: a driver from before read-only views reads the report of every
// view it could use, because the new fields are written only for a read-only one.
func TestStatusBytesOfAWriter(t *testing.T) {
	st := StatusResult{Ready: true, Answer: AnswerServing, Stop: StopClean, Stage: &csirecord.Stage{Publications: []csirecord.Publication{}}}
	raw, err := json.Marshal(st)
	if err != nil || strings.Contains(string(raw), "ReadOnly") {
		t.Fatalf("%v: %s", err, raw)
	}
	st.ReadOnly, st.Stage.ReadOnly = true, true
	if raw, err = json.Marshal(st); err != nil || strings.Count(string(raw), `"ReadOnly":true`) != 2 {
		t.Fatalf("%v: %s", err, raw)
	}
}

func TestBackendErrors(t *testing.T) {
	var fail error
	var log strings.Builder
	h := running(t, func(h *host, c *Config) {
		h.backend.before = func(context.Context) error { return fail }
		c.Log = slog.New(slog.NewTextHandler(&log, nil))
	})
	c := h.connect()
	seen := map[string]bool{}
	for _, m := range backendErrors {
		fail = fmt.Errorf("secret detail: %w", m.err)
		c.want(c.call(OpStatus, viewA(), nil), m.code, m.reason)
		if seen[m.reason] {
			t.Fatalf("reason %s twice", m.reason)
		}
		seen[m.reason] = true
	}
	for _, m := range []struct {
		err  error
		want Error
	}{
		{errors.New("secret detail"), Error{CodeInternal, "internal"}},
		{&Error{CodeUnavailable, "recovering"}, Error{CodeUnavailable, "recovering"}},
		{&Error{CodeUnavailable, "secret detail"}, Error{CodeInternal, "internal"}},
		{&Error{CodeDenied, "recovering"}, Error{CodeInternal, "internal"}},
		{errors.Join(csirecord.ErrClaimHeld, csirecord.ErrFailed), Error{CodeInternal, "records-failed"}},
		{fmt.Errorf("%w: %w", coord.ErrUnavailable, context.DeadlineExceeded), Error{CodeUnavailable, "claim-store-unavailable"}},
	} {
		fail = m.err
		c.want(c.call(OpStatus, viewA(), nil), m.want.Code, m.want.Reason)
	}
	if got := h.events.take(); len(got) != 0 {
		t.Fatalf("backend answers made security events: %v", got)
	}
	if !strings.Contains(log.String(), "secret detail") || strings.Contains(log.String(), csirecord.ErrClaimHeld.Error()+"\"") {
		t.Fatalf("log: %s", log.String())
	}
}

// TestBackendResultsAreChecked: nothing the caller did not ask for, and no
// export of another server, gets out.
func TestBackendResultsAreChecked(t *testing.T) {
	h := running(t, nil)
	c := h.connect()
	c.want(c.call(OpStage, h.stageA(), nil), "", "")
	for _, change := range []func(*csirecord.Stage){
		func(s *csirecord.Stage) { s.View = "other" },
		func(s *csirecord.Stage) { s.Volume = volB },
	} {
		h.backend.status = func(s *StatusResult) { change(s.Stage) }
		var st StatusResult
		c.want(c.call(OpStatus, viewA(), &st), "", "")
		if st.Stage != nil {
			t.Fatalf("status %+v", st)
		}
	}
	for name, change := range map[string]func(*StatusResult){
		"authority":          func(s *StatusResult) { s.Authority.Epoch = 0 },
		"answer":             func(s *StatusResult) { s.Answer = "open /secret: x" },
		"answer label":       func(s *StatusResult) { s.Answer = "secret" },
		"stop":               func(s *StatusResult) { s.Stop = "open /secret: x" },
		"no stop":            func(s *StatusResult) { s.Stop = "" },
		"reason while ready": func(s *StatusResult) { s.Reason = "recovering" },
		"reason":             func(s *StatusResult) { s.Ready, s.Reason = false, "open /secret: x" },
		"reason label":       func(s *StatusResult) { s.Ready, s.Reason = false, "secret" },
		"no reason":          func(s *StatusResult) { s.Ready = false },
		// The export or its stage is not of the allowlist's kind.
		"read-only view":  func(s *StatusResult) { s.ReadOnly = true },
		"read-only stage": func(s *StatusResult) { s.Stage.ReadOnly = true },
	} {
		h.backend.status = change
		if e := c.call(OpStatus, viewA(), nil); e == nil || *e != (Error{CodeInternal, "internal"}) {
			t.Errorf("%s: got %v", name, e)
		}
	}
	for _, reason := range []Reason{"recovering", "stage-unverified", "volume-blocked", "view-enforcement-missing", "not-ready"} {
		h.backend.status = func(s *StatusResult) { s.Ready, s.Reason, s.Answer, s.Stop = false, reason, "", "unknown" }
		var st StatusResult
		c.want(c.call(OpStatus, viewA(), &st), "", "")
		if st.Reason != reason {
			t.Fatalf("status %+v", st)
		}
	}
	for _, change := range []func(*StageResult){
		func(s *StageResult) { s.Stage = 0 },
		func(s *StageResult) { s.RootFileID = 0 },
		func(s *StageResult) { s.Export = netip.AddrPort{} },
		func(s *StageResult) { s.Export = netip.MustParseAddrPort("10.0.0.9:20490") },
		func(s *StageResult) { s.Export = netip.AddrPortFrom(loopback, 0) },
		func(s *StageResult) { s.Export = h.server.c.Listen },
	} {
		h.backend.staged = change
		c.want(c.call(OpStage, h.stageA(), nil), CodeInternal, "internal")
	}
	h.backend.claim = func(c *csirecord.Claim) { c.Volume = volB }
	c.want(c.call(OpClaimStatus, viewA(), nil), CodeInternal, "internal")
	h.backend.status = func(s *StatusResult) {
		s.Stage.Publications = []csirecord.Publication{{Target: strings.Repeat("x", MaxResponse)}}
	}
	c.want(c.call(OpStatus, viewA(), nil), CodeInternal, "internal")
}

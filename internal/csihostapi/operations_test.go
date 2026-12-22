package csihostapi

import (
	"context"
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
	for _, view := range []string{"reader", "part"} {
		all := h.requests(volRO, view)
		for _, o := range []Operation{OpStage, OpPublish} {
			c.want(c.call(o, all[o], nil), CodeRefused, "view-enforcement-missing")
			h.wantEvent(secevent.HostAPIOperationRefused)
		}
	}
	for mode, reason := range map[csirecord.Mode]string{csirecord.MultiNodeReaderOnly: "access-mode-refused", csirecord.MultiNodeMultiWriter: "access-mode-refused", "": "invalid-request", "RWO": "invalid-request"} {
		s, p := h.stageA(), h.publishA(1)
		s.Mode, p.Mode = mode, mode
		c.want(c.call(OpStage, s, nil), CodeInvalid, reason)
		h.wantEvent(secevent.HostAPIRequestMalformed)
		c.want(c.call(OpPublish, p, nil), CodeInvalid, reason)
		h.wantEvent(secevent.HostAPIRequestMalformed)
	}
	h.wantNoCall()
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
	h.backend.status = func(s *StatusResult) { s.Ready, s.Reason, s.Stage.View = false, "a secret", "other" }
	var st StatusResult
	c.want(c.call(OpStatus, viewA(), &st), "", "")
	if st.Stage != nil || st.Reason != "not-ready" {
		t.Fatalf("status %+v", st)
	}
	h.backend.status = func(s *StatusResult) { s.Authority.Epoch = 0 }
	c.want(c.call(OpStatus, viewA(), nil), CodeInternal, "internal")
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
	h.backend.status = func(s *StatusResult) { s.Answer = strings.Repeat("x", MaxResponse) }
	c.want(c.call(OpStatus, viewA(), nil), CodeInternal, "internal")
}

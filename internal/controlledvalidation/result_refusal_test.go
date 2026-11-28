package controlledvalidation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/snonux/homelabfs/internal/fsapi"
	"github.com/snonux/homelabfs/internal/guestbridge"
)

// attrlessReaddir is the provider behind a bridge whose protect callback
// sees every READDIR planned outcome without the listed directory's
// attributes: the page readdirEntries refuses since zp4 (R26-1). Every other
// opcode, and every non-READDIR protect call, passes through unchanged.
type attrlessReaddir struct{ *Provider }

func (a attrlessReaddir) ExecuteValidation(ctx context.Context, b guestbridge.Binding, prepare prepareFunc, protect protectFunc) (guestbridge.Outcome, error) {
	return a.Provider.ExecuteValidation(ctx, b, prepare, dropReaddirAttr(b, protect))
}

func (a attrlessReaddir) ResumeValidation(ctx context.Context, b guestbridge.Binding, prepare prepareFunc, protect protectFunc) (guestbridge.Outcome, error) {
	return a.Provider.ResumeValidation(ctx, b, prepare, dropReaddirAttr(b, protect))
}

func dropReaddirAttr(b guestbridge.Binding, protect protectFunc) protectFunc {
	if b.Call.Intent.Opcode != "READDIR" {
		return protect
	}
	return func(out guestbridge.Outcome) (json.RawMessage, json.RawMessage, error) {
		out.Result.Attr = nil
		return protect(out)
	}
}

// readdir builds a READDIR of the rig's root directory.
func (r *refusalRig) readdir() guestbridge.Binding {
	return r.f.newBinding("READDIR", map[string]any{"object": r.root, "after": "", "revision": 0, "limit": 256}, false)
}

// queryTerminal sends QUERY for b and requires a TERMINAL answer with code,
// returning the raw payload.
func (r *refusalRig) queryTerminal(b guestbridge.Binding, code string) json.RawMessage {
	r.t.Helper()
	raw := r.request("QUERY", map[string]any{"claim": b.Call.Claim})
	var query struct {
		Status string
		Result wireResult
	}
	r.decode(raw, &query)
	if query.Status != "TERMINAL" || query.Result.Code != code {
		r.t.Fatalf("QUERY answered %s/%s, want TERMINAL/%s: %s", query.Status, query.Result.Code, code, raw)
	}
	return raw
}

// requireNoOpenClaims fails when OBSERVE's claim summary still counts an
// open claim (the guest would wait on it for the rest of the run).
func (r *refusalRig) requireNoOpenClaims() {
	r.t.Helper()
	evidence, err := r.f.provider.LedgerEvidence(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	if evidence.Claims.Open != 0 {
		r.t.Fatalf("claim summary Open=%d Pending=%+v", evidence.Claims.Open, evidence.Claims.Pending)
	}
}

// TestRefusedReaddirResultIsTerminal is 1q4: readdirEntries refuses a READDIR
// planned outcome without the listed directory's attributes (zp4) after the
// claim reached PREPARING. Before 1q4 that IO left the claim PREPARING with no
// plan: QUERY answered INDETERMINATE, the guest blocked the session after its
// 30 s deadline (-110) and OBSERVE counted the claim Open for the rest of the
// run. The refusal is now protected as a TERMINAL failed IO result, which
// QUERY returns, replays byte-identically and RecoverOutcome recovers.
func TestRefusedReaddirResultIsTerminal(t *testing.T) {
	r := newRefusalRigExecution(t, func(p *Provider) guestbridge.Execution { return attrlessReaddir{p} })
	b := r.readdir()
	r.requireAdmitted(b)
	first := r.queryTerminal(b, "IO")
	e := r.entry(b)
	if e.Status != "TERMINAL" || e.Outcome == nil || e.Outcome.Result.Code != fsapi.IO || e.Plan == nil || e.Plan.Result.Code != fsapi.IO || e.ReaddirClosure != nil {
		t.Fatalf("refused READDIR left %s/%s", e.Status, e.PreparationStage)
	}
	r.requireNoOpenClaims()
	r.requireNoReserved()
	r.requireAdmitted(b)
	if again := r.request("QUERY", map[string]any{"claim": b.Call.Claim}); !bytes.Equal(again, first) {
		t.Fatalf("replayed QUERY changed:\n%s\n%s", first, again)
	}
	if out, ready, err := r.f.provider.RecoverOutcome(t.Context(), e.Binding); err != nil || !ready || out.Result.Code != fsapi.IO {
		t.Fatalf("recovered %+v ready=%v %v", out.Result, ready, err)
	}
	// The session keeps working: a later CREATE is unaffected.
	c := r.create("after-refusal")
	r.requireAdmitted(c)
	r.queryTerminal(c, "OK")
	r.requireNoOpenClaims()
}

// TestReaddirWithDirectoryAttributesUnaffected is 1q4's negative case: a
// READDIR whose outcome carries the directory's attributes, and a CREATE,
// still end TERMINAL/OK through the plain provider.
func TestReaddirWithDirectoryAttributesUnaffected(t *testing.T) {
	r := newRefusalRig(t)
	c := r.create("plain")
	r.requireAdmitted(c)
	r.queryTerminal(c, "OK")
	b := r.readdir()
	r.requireAdmitted(b)
	r.queryTerminal(b, "OK")
	if e := r.entry(b); e.Outcome == nil || e.Outcome.Result.Code != fsapi.OK || len(e.Outcome.Result.Entries) != 1 {
		t.Fatalf("READDIR outcome %+v", e.Outcome)
	}
	r.requireNoOpenClaims()
}

// TestResultRefusalClassification pins that only a typed
// guestbridge.ResultRefusal with a failing code is definite; a bare IO (or
// any other protect error) stays uncertain, as before 1q4.
func TestResultRefusalClassification(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&guestbridge.ResultRefusal{Code: fsapi.IO}, true},
		{&guestbridge.ResultRefusal{Code: fsapi.OK}, false},
		{fsapi.IO, false},
		{fsapi.Stale, false},
		{fsapi.NoSpace, false},
	} {
		if _, ok := guestbridge.DefiniteResultRefusal(c.err); ok != c.want {
			t.Errorf("%v: definite=%v", c.err, ok)
		}
	}
	if err := error(&guestbridge.ResultRefusal{Code: fsapi.IO}); !errors.Is(err, fsapi.IO) {
		t.Error("ResultRefusal does not unwrap to its code")
	}
}

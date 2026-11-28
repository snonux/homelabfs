package controlledvalidation

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/snonux/homelabfs/internal/fsapi"
	"github.com/snonux/homelabfs/internal/guestbridge"
)

// mutatedReaddir is the provider behind a bridge whose protect callback sees
// every READDIR planned outcome rewritten by mutate (7q4). A page without
// entries (the failed plan projectPlan swaps in after a definite refusal) is
// passed through unchanged, as is every other opcode.
type mutatedReaddir struct {
	*Provider
	mutate func(*guestbridge.Outcome)
}

func (m mutatedReaddir) ExecuteValidation(ctx context.Context, b guestbridge.Binding, prepare prepareFunc, protect protectFunc) (guestbridge.Outcome, error) {
	return m.Provider.ExecuteValidation(ctx, b, prepare, m.wrap(b, protect))
}

func (m mutatedReaddir) ResumeValidation(ctx context.Context, b guestbridge.Binding, prepare prepareFunc, protect protectFunc) (guestbridge.Outcome, error) {
	return m.Provider.ResumeValidation(ctx, b, prepare, m.wrap(b, protect))
}

func (m mutatedReaddir) wrap(b guestbridge.Binding, protect protectFunc) protectFunc {
	if b.Call.Intent.Opcode != "READDIR" {
		return protect
	}
	return func(out guestbridge.Outcome) (json.RawMessage, json.RawMessage, error) {
		if len(out.Result.Entries) > 0 {
			// Clone first: the caller's planned outcome shares these slices.
			out.Result.Entries = slices.Clone(out.Result.Entries)
			out.EntryAttributes = slices.Clone(out.EntryAttributes)
			m.mutate(&out)
		}
		return protect(out)
	}
}

// requireRefusedReaddirTerminal creates two files, then lists the root
// through a bridge whose READDIR outcome is rewritten by mutate. The
// rewritten page is one readdirEntries refuses as IO; since 7q4 the refusal
// is definite, so the claim ends TERMINAL/IO with no closure and Open returns
// to 0, instead of staying PREPARING until the guest's 30 s deadline.
func requireRefusedReaddirTerminal(t *testing.T, mutate func(*guestbridge.Outcome)) {
	t.Helper()
	r := newRefusalRigExecution(t, func(p *Provider) guestbridge.Execution { return mutatedReaddir{p, mutate} })
	for _, name := range []string{"a", "b"} {
		c := r.create(name)
		r.requireAdmitted(c)
		r.queryTerminal(c, "OK")
	}
	b := r.readdir()
	r.requireAdmitted(b)
	r.queryTerminal(b, "IO")
	e := r.entry(b)
	if e.Status != "TERMINAL" || e.Outcome == nil || e.Outcome.Result.Code != fsapi.IO || e.Plan == nil || e.Plan.Result.Code != fsapi.IO || e.ReaddirClosure != nil {
		t.Fatalf("refused READDIR left %s/%s", e.Status, e.PreparationStage)
	}
	r.requireNoOpenClaims()
	r.requireNoReserved()
	// The session keeps working after the refusal.
	c := r.create("after-refusal")
	r.requireAdmitted(c)
	r.queryTerminal(c, "OK")
	r.requireNoOpenClaims()
}

// TestReaddirEntryCountMismatchIsTerminal: one entry attribute too many.
func TestReaddirEntryCountMismatchIsTerminal(t *testing.T) {
	requireRefusedReaddirTerminal(t, func(out *guestbridge.Outcome) {
		out.EntryAttributes = append(out.EntryAttributes, out.EntryAttributes[0])
	})
}

// TestReaddirEntryOrderIsTerminal: the two entries (and their attributes)
// swapped, so the second name is not after the first. The first entry passes
// its checks, so before 7q4 its grant was issued on the staged session copy
// before the refusal fired.
func TestReaddirEntryOrderIsTerminal(t *testing.T) {
	requireRefusedReaddirTerminal(t, func(out *guestbridge.Outcome) {
		if len(out.Result.Entries) < 2 {
			t.Fatalf("READDIR page has %d entries, want 2", len(out.Result.Entries))
		}
		e, a := out.Result.Entries, out.EntryAttributes
		e[0], e[1] = e[1], e[0]
		a[0], a[1] = a[1], a[0]
	})
}

// TestReaddirControlNameIsTerminal: an entry named like the control file.
func TestReaddirControlNameIsTerminal(t *testing.T) {
	requireRefusedReaddirTerminal(t, func(out *guestbridge.Outcome) {
		out.Result.Entries[0].Name = guestbridge.ControlName
	})
}

// TestReaddirEntryObjectMismatchIsTerminal: an entry names another object
// than its attributes describe.
func TestReaddirEntryObjectMismatchIsTerminal(t *testing.T) {
	requireRefusedReaddirTerminal(t, func(out *guestbridge.Outcome) {
		out.Result.Entries[0].Object = out.EntryAttributes[1].Object
	})
}

// TestReaddirEntryAttributeMismatchIsTerminal: an entry's attributes fail
// fsapi.Attr.Validate (revision 0).
func TestReaddirEntryAttributeMismatchIsTerminal(t *testing.T) {
	requireRefusedReaddirTerminal(t, func(out *guestbridge.Outcome) {
		out.EntryAttributes[1].Revision = 0
	})
}

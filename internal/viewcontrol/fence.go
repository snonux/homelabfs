package viewcontrol

// LedgerSchema is the layout version of the protected controller ledger
// (viewcontrol-v1.db) inside the unchanged EnrollmentVersion bucket. Schema 2
// replaced the single controller-wide Fence with one fence per domain
// (Fences). Schema 4 (task c45) moved the retained source cuts out of the
// ledger value into their own bucket (cut_store.go): the value names them in
// Cuts and no longer holds Sources. A ledger with another schema, including
// every schema-1, schema-2 and schema-3 ledger, is refused on reopen with
// fsapi.Permission and never migrated: a controller-wide fence cannot be
// split into per-domain fences without each guest mount's REOPENED history,
// and a pre-c45 ledger is refused rather than rewritten, because lab volumes
// enroll fresh (the safest default, recorded in
// docs/lab/C45-retained-cut-store.md). A binary before c45 accepts only
// schemas 2 and 3, so it refuses a schema-4 or schema-5 ledger in turn
// instead of reading a value without Sources. The one other schema accepted
// is LedgerSchemaFenced (5), schema 4 with a fenced session
// (ValidLedgerSchema).
const LedgerSchema = 4

// LedgerSchemaFenced (5) is schema 4 plus at least one fenced session
// (participant_fence.go, task 0a4; it was 3, schema 2 plus a fence, before
// task c45). The first fence moves the ledger to it, so a binary that
// ignores Fenced refuses the ledger instead of serving a fenced session
// again. A ledger without a fence stays at schema 4 byte for byte. An
// operator retirement of a fenced session (fenced_retirement.go, task fh4)
// keeps its row as a tombstone, so a ledger never returns from schema 5 to
// schema 4.
const LedgerSchemaFenced = 5

// ValidLedgerSchema reports whether schema fits a ledger with the given
// number of fenced sessions: LedgerSchema without a fence, LedgerSchemaFenced with
// one. The runtime Facts apply the same rule.
func ValidLedgerSchema(schema, fenced int) bool {
	return (schema == LedgerSchema && fenced == 0) || (schema == LedgerSchemaFenced && fenced > 0)
}

// DomainFence returns the physical cache-lifetime fence of one domain
// (session) in a ledger's Fences map (schema 2 and later).
//
// The guest kernel keeps a fence per mount: it starts at 1 and advances only
// when that mount's own REOPENED acknowledgement is accepted. The controller
// mirrors exactly that: a domain that never completed a recall has no Fences
// entry and is at fence 1, and every completed recall advances only the
// domains that received its events. A controller-wide fence instead stamped a
// later domain's first lease with another domain's recall count, which the
// guest refused (zq3-r6 R6-1, mount-1 EKEYREJECTED).
func DomainFence(fences map[string]uint64, session string) uint64 {
	if fence := fences[session]; fence != 0 {
		return fence
	}
	return 1
}

// fence is the current fence of one domain in the live ledger.
func (c *Controller) fence(session string) uint64 {
	return DomainFence(c.state.Fences, session)
}

// fenceExhausted reports whether a new recall would have to advance a domain
// fence that is already at its maximum. The recall's participants are exactly
// the live (unsealed, unfenced) inventoried domains that events() issues to:
// all of them, or only scope for a domain-scoped recall (scope != "").
// A fenced domain keeps its fence for good (participant_fence.go).
func (c *Controller) fenceExhausted(scope string) bool {
	for session := range c.state.Domains {
		if _, sealed := c.state.Terminal[session]; sealed || c.isFenced(session) || (scope != "" && session != scope) {
			continue
		}
		if c.fence(session) == ^uint64(0) {
			return true
		}
	}
	return false
}

// advanceFences completes a recall: every domain that received its events
// (and therefore acknowledged REOPENED, see allAcked) moves to its next fence.
// Domains outside the recall keep theirs, as their guest mounts do.
func (c *Controller) advanceFences(r *recallState) {
	for session := range r.Events {
		c.state.Fences[session] = c.fence(session) + 1
	}
}

// validFences checks the per-domain fences of a reopened ledger. Only a
// domain that completed a recall has an entry, so every entry belongs to a
// registered domain and is at least 2 (an absent entry is fence 1).
func (s ledger) validFences() bool {
	if !ValidLedgerSchema(s.Schema, len(s.Fenced)) || s.Fences == nil || len(s.Fences) > len(s.Domains) {
		return false
	}
	for session, fence := range s.Fences {
		if _, ok := s.Domains[session]; !ok || fence < 2 {
			return false
		}
	}
	return true
}

package controlledruntime

import (
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// TestRealFactsRefuseReopenAfterReleaseCrash (task fr4): the host crashes
// in the recall save-to-answer gap of a VIEW_RELEASE, after the recall and
// its EVENT are durable and before the release's answer is published, either
// right after the recall's write or right after the PENDING answer's write.
// Both writes are durable but reported as failed (an uncertain save). With
// the real runtime Facts the restarted host does not reopen that ledger:
// CheckRecovery admits a crash reopen only for an empty initial controller
// (the barriered restart path, which this is not, refuses a recall in
// progress too), so the host answers nothing for the session, never EMPTY
// for its EVENT.
// The crashed host's bridge also refuses the guest's poll with an error.
// internal/viewcontrol's release_crash_test.go covers the reopen itself,
// when recovery facts are granted.
func TestRealFactsRefuseReopenAfterReleaseCrash(t *testing.T) {
	for name, write := range map[string]int32{"recall-saved": 1, "answer-saved": 2} {
		t.Run(name, func(t *testing.T) {
			crash := errors.New("injected host crash")
			var left atomic.Int32
			r := newSourceRigDomainsBootstrapFailpoint(t, guestbridge.ControlledProtocol(), 1, hashBytes([]byte("map")), true, func(owner int, stage string) error {
				if owner != -1 || stage != "state-protected" || left.Load() <= 0 {
					return nil
				}
				if left.Add(-1) == 0 {
					return crash
				}
				return nil
			})
			var root struct{ Capabilities []guestbridge.Capability }
			require(t, json.Unmarshal(r.call("ROOT", map[string]any{}), &root))
			domain := root.Capabilities[1]
			ticket := guestbridge.Ticket{Anchor: testUUID(110).String(), Nonce: testUUID(111).String(), Number: 1, Credentials: r.credentials}
			payload, _, err := r.execute("VIEW_ACQUIRE", map[string]any{"request": ticket, "domain": domain, "access": guestbridge.ViewAccess{Kind: "DOMAIN"}, "mode": "READ", "target": nil})
			require(t, err)
			var acquisition struct{ Lease guestbridge.ViewLease }
			require(t, json.Unmarshal(payload, &acquisition))
			control := guestbridge.Ticket{Anchor: ticket.Anchor, Nonce: testUUID(112).String(), Number: 1, Credentials: r.credentials}
			left.Store(write)
			if reply, _, err := r.execute("VIEW_RELEASE", map[string]any{"request": control, "lease": acquisition.Lease}); err == nil {
				t.Fatalf("crashed release answered %s", reply)
			}
			if left.Load() != 0 {
				t.Fatalf("the release never reached protected write %d", write)
			}
			poll := map[string]any{"domain": domain, "after_sequence": 0}
			if reply, _, err := r.execute("VIEW_POLL", poll); err == nil {
				t.Fatalf("the crashed host answered a poll %s", reply)
			}
			require(t, r.controller.Close()) // writes nothing: the process dies here
			// A plain reopen cannot reverify the retained sources, whose live
			// seals died with the process (Stale). Recapturing the current
			// source, as the barriered restart does, gets past that, and
			// CheckRecovery then refuses it (Unavailable): without a
			// barriered restart it admits only an empty initial ledger,
			// and this one holds the recall, its lease and its tickets.
			for restore, want := range map[bool]error{false: fsapi.Stale, true: fsapi.Unavailable} {
				config := r.controllerConfig
				config.Initialize = false
				config.RestoreCurrentSources = restore
				reopened, err := viewcontrol.New(t.Context(), config)
				if !errors.Is(err, want) {
					if reopened != nil {
						_ = reopened.Close()
					}
					t.Fatalf("reopen of the crashed ledger with the real Facts (restore sources %v): %v, want %v", restore, err, want)
				}
			}
			if reply, _, err := r.execute("VIEW_POLL", poll); err == nil {
				t.Fatalf("the crashed host's bridge answered a poll %s", reply)
			}
		})
	}
}

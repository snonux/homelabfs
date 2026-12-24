package fsservice

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// ordinaryStage plans a chmod of file as the ordinary sequencer does, in the
// slot behind the visible cut (replication/sequencer Machine.plan).
func (f *txFixture) ordinaryStage(file fsapi.ObjectID) logicalview.Stage {
	f.t.Helper()
	permissions, err := NewUnixPermissions(uid(419))
	if err != nil {
		f.t.Fatal(err)
	}
	planner, err := NewLogicalPlanner(LogicalConfig{View: f.view, Permissions: permissions, Clock: fixedClock{}})
	if err != nil {
		f.t.Fatal(err)
	}
	o, err := f.view.Begin(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	mode := uint16(0o600)
	p, err := planner.Plan(f.t.Context(), o, txconformance.User, fsapi.Command{Mount: file.Home, Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: &mode}}, uid(900), fsapi.ObjectID{})
	if err != nil {
		f.t.Fatal(err)
	}
	a := f.TransactionService.config.Authority
	serial := uint64(1)
	if p.Cut != nil {
		serial = p.Cut.Slot.Serial + 1
	}
	return logicalview.Stage{Slot: record.OrderedSlot{Authority: f.view.AuthorityHash(), Sequencer: a.Sequencer, Serial: serial}, Previous: p.Cut, Origin: f.TransactionService.config.Journals(a.Sequencer.Node, file.Home), OriginLaunch: a.Sequencer, Recipient: a.OwnerPartner,
		Claim: p.Claim, Intent: p.Intent, Operations: []storage.Operation{p.Operation}}
}

// The chain uses the closure's slots from its first session on. The view must
// not give one of them to an ordinary write, before the first publication or
// after any (review finding C).
func TestTransactionViewRefusesOrdinaryStages(t *testing.T) {
	for _, when := range []string{"before the first session", "before the first request", "published, result not protected", "result protected"} {
		t.Run(when, func(t *testing.T) { ordinaryStageAt(t, when) })
	}
}

// ordinaryStageAt runs two requests and tries one ordinary write at one point:
// an accepted one would hide the later points.
func ordinaryStageAt(t *testing.T, at string) {
	f, w := openLoose(t)
	before := f.before()
	file := before.Entries[one("d/f")]
	refused := func(when string) {
		t.Helper()
		if when != at {
			return
		}
		if _, err := f.view.Stage(t.Context(), f.ordinaryStage(file)); !errors.Is(err, fsapi.Unsupported) {
			t.Fatalf("an ordinary write in a slot of the chain: %v", err)
		}
	}
	refused("before the first session")
	w.register()
	refused("before the first request")

	// Stop with COMPLETE published and TxnResult not protected.
	c := f.Execute(f.move())
	var after []origintxn.Message
	w.drain(func(m origintxn.Message) bool {
		if f.verifier.published == 0 {
			return false
		}
		after = append(after, m)
		return true
	})
	if done, shut := f.effect(before); !done || shut || finished(c) || len(after) != 1 {
		t.Fatalf("done %v, shut %v, answered %v, %d messages", done, shut, finished(c), len(after))
	}
	refused("published, result not protected")
	if err := f.view.WriteRecovery(t.Context(), &bytes.Buffer{}); !errors.Is(err, fsapi.Busy) {
		t.Errorf("export before the result is protected: %v", err)
	}
	if err := f.view.Close(); !errors.Is(err, fsapi.Busy) {
		t.Errorf("close before the result is protected: %v", err)
	}

	w.deliver(after[0])
	w.drain(nil)
	if out := wait(t, c); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	refused("result protected")
	var exported bytes.Buffer
	if err := f.view.WriteRecovery(t.Context(), &exported); err != nil {
		t.Errorf("export after the result is protected: %v", err)
	}
	// The next request gets the reservation.
	c = f.Execute(f.request(2, fsapi.Rename, two("t/existing"), one("d/f"), txconformance.User, nil))
	w.drain(nil)
	if out := wait(t, c); out.State != fsapi.Committed || f.Err() != nil {
		t.Fatalf("%+v %v", out, f.Err())
	}
}

// After a restart the reservation is held again until the successor has
// protected the result, wherever behind the decision A stopped.
func TestTransactionSuccessorHoldsTheReservation(t *testing.T) {
	for _, kind := range []uint16{record.TxnInstallKind, record.TxnViewBarrierKind, record.TxnCompleteKind, record.TxnResultKind} {
		for _, abort := range []bool{false, true} {
			t.Run(fmt.Sprintf("kind %d, abort %v", kind, abort), func(t *testing.T) {
				f, w := openLoose(t)
				w.register()
				before := f.before()
				w.stopAt(kind, abort)
				if err := f.reopen(uid(6), uid(8)); err != nil {
					t.Fatal(err)
				}
				terminal := func() bool {
					s := f.TransactionService
					s.mu.Lock()
					defer s.mu.Unlock()
					return s.requests[f.identity(1).ID()].terminal != nil
				}
				held := 0
				var ordinary logicalview.Stage
				if abort { // a COMMIT admits no planner yet
					ordinary = f.ordinaryStage(before.Entries[one("d/f")])
				}
				check := func() {
					if terminal() {
						return
					}
					held++
					if err := f.view.WriteRecovery(t.Context(), &bytes.Buffer{}); !errors.Is(err, fsapi.Busy) {
						t.Fatalf("message %d: exported before the result is protected again: %v", held, err)
					}
					if abort {
						if _, err := f.view.Stage(t.Context(), ordinary); !errors.Is(err, fsapi.Unsupported) {
							t.Fatalf("message %d: an ordinary write: %v", held, err)
						}
					}
				}
				check()
				w.drain(func(origintxn.Message) bool { check(); return false })
				if !terminal() || held < 10 {
					t.Fatalf("terminal %v after %d messages, %v", terminal(), held, f.Err())
				}
				if done, shut := f.effect(before); done == abort || shut {
					t.Fatalf("done %v, shut %v", done, shut)
				}
				if err := f.view.WriteRecovery(t.Context(), &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				if !abort {
					ordinary = f.ordinaryStage(before.Entries[one("d/f")])
				}
				if _, err := f.view.Stage(t.Context(), ordinary); !errors.Is(err, fsapi.Unsupported) {
					t.Fatalf("an ordinary write: %v", err)
				}
				// The next request gets the view.
				c := f.Execute(f.request(2, fsapi.Rename, one("d/s"), two("t/s"), txconformance.User, nil))
				w.drain(nil)
				if out := wait(t, c); out.State != fsapi.Committed || f.Err() != nil {
					t.Fatalf("%+v, %v", out, f.Err())
				}
			})
		}
	}
}

// A rejected and an aborted request keep the reservation until their own
// result is protected, too.
func TestTransactionReservationOutlastsARefusal(t *testing.T) {
	for name, c := range map[string]struct {
		request func(*txFixture) fsapi.ExecuteRequest
		cancel  bool
		result  fsapi.OutcomeState
	}{
		"rejected": {func(f *txFixture) fsapi.ExecuteRequest {
			return f.request(1, fsapi.Rename, one("d/nope"), two("t/n"), txconformance.User, nil)
		}, false, fsapi.Rejected},
		"aborted": {(*txFixture).move, true, fsapi.Aborted},
	} {
		t.Run(name, func(t *testing.T) {
			f, w := openLoose(t)
			w.register()
			before := f.before()
			reply := f.Execute(c.request(f))
			if c.cancel {
				f.TransactionService.Cancel(f.identity(1))
			}
			held := 0
			w.drain(func(m origintxn.Message) bool {
				// Nothing changes for a reader at any point: no gate shuts.
				if done, shut := f.effect(before); done || shut {
					t.Errorf("visible %v, shut %v", done, shut)
				}
				if m.Grant.Kind != record.TxnResultKind || finished(reply) {
					return false
				}
				held++
				if err := f.view.WriteRecovery(t.Context(), &bytes.Buffer{}); !errors.Is(err, fsapi.Busy) {
					t.Errorf("message %d of the result: %v", held, err)
				}
				return false
			})
			if out := wait(t, reply); out.State != c.result || held == 0 {
				t.Fatalf("%+v after %d messages", out, held)
			}
			if err := f.view.WriteRecovery(t.Context(), &bytes.Buffer{}); err != nil {
				t.Errorf("after the result: %v", err)
			}
		})
	}
}

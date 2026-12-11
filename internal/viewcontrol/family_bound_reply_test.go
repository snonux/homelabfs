package viewcontrol

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task 6y4: what the guest gets at the host's family bound. Before 6y4,
// ErrFamilyBound was a plain NoSpace, which the bridge's lane worker takes
// for a transient refusal (guestbridge: the retry ring in worker.go, retryableExecuteError in endpoint.go): it
// kept the cell and ran it again every 10 ms, so the guest got no reply,
// waited out its 30 s deadline, took that for a lost host
// (transport_failed) and blocked its session. A retry cannot succeed for
// the guest that reaches the bound (design 3.7: only one that ignores its
// own count), so the refusal is now final for its cell and the guest reads
// it at once. Every other NoSpace of the controller stays transient.

// familyBoundRigs are the two modes at their bound, each with the request
// the bound refuses: legacy at MaxSessionFamilies rows, live at
// LiveFamilies + 1 rows present. over returns that request's credentials.
func familyBoundRigs(t *testing.T) map[string]func() (*rig, guestbridge.Capability, guestbridge.Credentials) {
	return map[string]func() (*rig, guestbridge.Capability, guestbridge.Credentials){
		"legacy": func() (*rig, guestbridge.Capability, guestbridge.Credentials) {
			r := newRig(t)
			_, description := r.create(0, "bound", false)
			r.fillFamilies(0, MaxSessionFamilies)
			return r, description, r.process(0, 200)
		},
		"live": func() (*rig, guestbridge.Capability, guestbridge.Credentials) {
			r := newLiveRig(t, liveL)
			_, description := r.create(0, "bound", false)
			r.fillLiveFamilies(0, liveL+1)
			return r, description, r.process(0, 190)
		},
	}
}

// TestFamilyBoundIsFinal: in both modes the bridge's Execute of a new
// family at the bound returns ErrFamilyBound, still a NoSpace for errno
// mapping and diagnostics, wrapped as guestbridge.FinalError so the lane
// worker does not retry it.
func TestFamilyBoundIsFinal(t *testing.T) {
	for mode, setup := range familyBoundRigs(t) {
		t.Run(mode, func(t *testing.T) {
			r, description, over := setup()
			before := r.ledgerShape()
			_, err := r.acquireAs(0, over, page(description, 0))
			var final guestbridge.FinalError
			if !errors.Is(err, ErrFamilyBound) || !errors.Is(err, fsapi.NoSpace) || !errors.As(err, &final) {
				t.Fatalf("new family at the %s bound: %v, want ErrFamilyBound, a NoSpace wrapped as final", mode, err)
			}
			if after := r.ledgerShape(); after != before {
				t.Fatalf("refusal changed the ledger: %s, was %s", after, before)
			}
		})
	}
}

// TestFamilyBoundAnsweredThroughTransport: through the real durable
// transport and lane worker, the cell of a new family at the bound reads as a
// definitive error (fsapi.IO, which the exporter answers as an ERROR and the
// guest as -EPROTO) well within the 30 s guest deadline, and keeps reading
// so: it is blocked, not pending. Before 6y4 it read WouldBlock until the
// deadline. IO alone is what Read answers for any blocked cell, so the test
// also inspects transport.db (task 8y4): the cell is "blocked" with class
// NO_SPACE, the family bound's, not blocked for some other reason.
func TestFamilyBoundAnsweredThroughTransport(t *testing.T) {
	for mode, setup := range familyBoundRigs(t) {
		t.Run(mode, func(t *testing.T) {
			r, description, over := setup()
			roots := r.useDurableTransport()
			command := r.acquireCommand(0, over, page(description, 0))
			r.transportWrite(0, command)
			if took, err := r.transportOutcome(0, command, 5*time.Second); !errors.Is(err, fsapi.IO) {
				t.Fatalf("new family at the %s bound read %v after %s, want IO (a blocked cell) at once", mode, err, took)
			}
			if _, err := r.transportOutcome(0, command, time.Second); !errors.Is(err, fsapi.IO) {
				t.Fatalf("second read of the refused cell: %v, want IO again", err)
			}
			r.transport[0].Close()
			if phase, class := protectedCell(t, roots[0], command.Cell); phase != "blocked" || class != "NO_SPACE" {
				t.Fatalf("refused cell in transport.db: phase %q class %q, want blocked NO_SPACE", phase, class)
			}
		})
	}
}

// protectedCell returns the job phase and blocked error class that the
// closed durable transport ledger at root records for cell.
func protectedCell(t *testing.T, root string, cell uint64) (phase, class string) {
	t.Helper()
	found := false
	_, err := guestbridge.InspectTransport(root, func(c guestbridge.ProtectedTransportCell) error {
		if c.Header.Cell == cell {
			found, phase, class = true, c.JobPhase, c.BlockedError
		}
		return nil
	})
	must(t, err)
	if !found {
		t.Fatalf("cell %d not in transport.db", cell)
	}
	return phase, class
}

// TestCapacityNoSpaceStaysTransient (negative): a NoSpace of the
// controller's capacity check (ticketCapacity, here the identity bound) is
// still transient, not final, and the transport keeps the cell pending: it
// reads WouldBlock, never an error. WouldBlock alone would also be what a
// cell not yet dispatched (or dispatched once and never again) reads, so the
// test also counts how often the bridge verified the cell's credentials
// (processRegistry.checks) and wants at least two Executes' worth: the cell
// ran and the lane worker ran it again (task 8y4). One Execute verifies a
// fixed number of times (3 today); the test measures it on the direct
// acquireAs of process 190 instead of assuming it.
func TestCapacityNoSpaceStaysTransient(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "capacity", false)
	r.controller.mu.Lock()
	r.controller.state.Identities = r.controller.config.Authorization.Enrollment.Bounds.Identities
	r.controller.mu.Unlock()
	direct := r.process(0, 190)
	_, err := r.acquireAs(0, direct, page(description, 0))
	perExecute := r.processes.verifications(r.scopes[0].Session, direct)
	var final guestbridge.FinalError
	if !errors.Is(err, fsapi.NoSpace) || errors.Is(err, ErrFamilyBound) || errors.As(err, &final) {
		t.Fatalf("new family without an identity: %v, want a plain, retryable NoSpace", err)
	}
	r.useTransport()
	credentials := r.process(0, 191)
	command := r.acquireCommand(0, credentials, page(description, 0))
	r.transportWrite(0, command)
	if took, err := r.transportOutcome(0, command, 300*time.Millisecond); !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("capacity-refused cell read %v after %s, want WouldBlock (pending, retried)", err, took)
	}
	if perExecute == 0 {
		t.Fatal("one Execute verified no credentials; the execution count below would mean nothing")
	}
	if n := r.awaitVerifications(0, credentials, 2*perExecute, 5*time.Second); n < 2*perExecute {
		t.Fatalf("capacity-refused cell verified %d times (%d per Execute), want at least two Executes (dispatched and retried)", n, perExecute)
	}
	if _, err := r.transportOutcome(0, command, 0); !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("retried cell read %v, want WouldBlock still", err)
	}
}

// awaitVerifications waits until the bridge has verified credentials c of
// domain i at least n times or wait has passed, and returns the count.
func (r *rig) awaitVerifications(i int, c guestbridge.Credentials, n int, wait time.Duration) int {
	deadline := time.Now().Add(wait)
	for {
		got := r.processes.verifications(r.scopes[i].Session, c)
		if got >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// acquireCommand is acquireAs's VIEW_ACQUIRE as a numbered bridge command
// of domain i, for a test that writes and reads it on the transport itself.
func (r *rig) acquireCommand(i int, c guestbridge.Credentials, access guestbridge.ViewAccess) guestbridge.Command {
	r.t.Helper()
	ticket := guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(111).String(), Number: 1, Credentials: c}
	raw, err := canonical(map[string]any{"request": ticket, "domain": r.domains[i], "access": access, "mode": "READ", "target": nil})
	must(r.t, err)
	r.cells[i]++
	protocol := guestbridge.ViewProtocol()
	return guestbridge.Command{Cell: r.cells[i], Context: r.scopes[i], Protocol: &protocol, Op: "VIEW_ACQUIRE", Payload: raw}
}

// transportOutcome reads command's result node until it answers anything
// but WouldBlock or wait has passed, and returns how long it took and that
// answer (WouldBlock at the end of wait).
func (r *rig) transportOutcome(i int, command guestbridge.Command, wait time.Duration) (time.Duration, error) {
	r.t.Helper()
	start := time.Now()
	for {
		_, err := r.transport[i].Read(r.t.Context(), r.natives[i], r.natives[i].Endpoint.ResultNode, command.Cell*guestbridge.CellStride, 32768)
		if !errors.Is(err, fsapi.WouldBlock) || time.Since(start) > wait {
			if err == nil {
				err = fmt.Errorf("cell %d answered", command.Cell)
			}
			return time.Since(start), err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

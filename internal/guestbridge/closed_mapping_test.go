package guestbridge

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 8y4 (6y4 finding A): Close can land between beginJob and the mapped
// admission of a cell already executing. admitMapping refused that with
// Permission, which recordExecuteFailure stored as the cell's blocked class:
// transport.db then read PERMISSION for a cell nothing had refused. Restore
// accepts only responded cells, so the class never changed a restart; it only
// misled analysis. A closing transport now answers Unavailable.

// closingMappingRig is a transport with one cell executing a mapped command
// under a live invocation, and the worker context admitMapping expects.
func closingMappingRig() (*Transport, context.Context, Command) {
	controller := fsapi.UUID{1}
	command := Command{Cell: 7, Context: Context{Session: fsapi.UUID{2}.String()}, Op: "CALL"}
	raw := []byte(`{"cell":7}`)
	invocation := &workerInvocation{live: true}
	t := &Transport{service: &Service{controller: controller}, cells: map[uint64]*cell{
		7: {jobPhase: "executing", invocation: invocation, command: &command, mapping: &ProtectedMapping{CommandHash: digest(raw)}},
	}}
	ctx := context.WithValue(context.Background(), mappingWorkerKey{}, mappingWorker{transport: t, cell: 7, invocation: invocation})
	return t, observeCommand(ctx, Native{}, controller, command, raw), command
}

// TestClosedTransportMappingAnswersUnavailable: the admission of an
// executing cell on a closed transport answers Unavailable, and the cell's
// blocked class is UNAVAILABLE, not PERMISSION.
func TestClosedTransportMappingAnswersUnavailable(t *testing.T) {
	open, openCtx, openCommand := closingMappingRig()
	if err := open.admitMapping(openCtx, openCommand); err != nil || !open.cells[7].mapping.Admitted {
		t.Fatalf("control: the same cell on an open transport: %v, want admitted", err)
	}
	tr, ctx, command := closingMappingRig()
	tr.closed = true
	err := tr.admitMapping(ctx, command)
	if !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("admission on a closed transport: %v, want Unavailable", err)
	}
	if tr.cells[7].mapping.Admitted {
		t.Fatal("a closed transport's refused cell was marked admitted")
	}
	if tr.recordExecuteFailure(command.Cell, err) {
		t.Fatal("closing transport's refusal was retried")
	}
	if c := tr.cells[command.Cell]; c.jobPhase != "blocked" || c.blockedError != "UNAVAILABLE" {
		t.Fatalf("cell phase %q class %q, want blocked UNAVAILABLE", c.jobPhase, c.blockedError)
	}
}

// TestClosedTransportMappingStillRefusesForeignWorker (negative): a context
// that is not this cell's worker is still Permission on a closed transport;
// closing does not mask an authorization failure.
func TestClosedTransportMappingStillRefusesForeignWorker(t *testing.T) {
	tr, ctx, command := closingMappingRig()
	tr.closed = true
	foreign := context.WithValue(ctx, mappingWorkerKey{}, mappingWorker{transport: tr, cell: 7, invocation: &workerInvocation{live: true}})
	if err := tr.admitMapping(foreign, command); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("foreign invocation on a closed transport: %v, want Permission", err)
	}
	command.Cell = 8
	if err := tr.admitMapping(ctx, command); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("other cell on a closed transport: %v, want Permission", err)
	}
}

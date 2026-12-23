package csihost

import (
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// lateListener hands an accepted connection over only once let go, like a connection
// that waits in the kernel's queue while the accept loop does not run.
type lateListener struct {
	net.Listener
	got, let chan struct{}
}

func (l lateListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.got <- struct{}{}
		<-l.let
	}
	return c, err
}

// TestReviewDeadGuestsRequestUnderNewStage: a request that the old guest sent before
// its end, on a connection that never carried an admitted call.
func TestReviewDeadGuestsRequestUnderNewStage(t *testing.T) {
	h := newHost(t)
	root := fsapi.ObjectID{Home: fsapi.UUID(volA), Allocation: fsapi.UUID(tid(30))}
	service := heldService{make(chan struct{}, 1), make(chan struct{})}
	server, err := nfsfront.New(nfsfront.Config{Enabled: true, Service: service, FinalRefusal: service, Volume: root.Home, Root: root, IOBytes: 1 << 16,
		Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: h.auth, Claim: h.gate})
	if err != nil {
		t.Fatal(err)
	}
	h.drop = server.DropReferences
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := lateListener{inner, make(chan struct{}, 1), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	h.mustSettle()
	h.mustStage(boot1)
	conn, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
	<-l.got
	h.launches.reboot() // the old guest's process is gone; nothing more is sent
	h.mustSettle()
	h.want("ended", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
	close(l.let)
	select {
	case <-service.entered:
		t.Error("FAULT: the dead guest's request reached the service under the new boot's stage")
	case <-time.After(3 * time.Second):
	}
	close(service.leave)
	_ = conn.Close()
	if err := errors.Join(server.Close(), <-done); err != nil {
		t.Error(err)
	}
}

// TestReviewEndWaitsForAdmittedCall: a call of the old guest in the service.
func TestReviewEndWaitsForAdmittedCall(t *testing.T) {
	h, s, release := heldCall(t)
	h.launches.reboot()
	wantReason(t, "end with a call in the service", h.settleNow(), "export-not-closed")
	if h.claim().Stage != s {
		t.Fatal("released under a running call")
	}
	if _, err := h.Stage(t.Context(), h.request(boot2)); err == nil {
		t.Fatal("new boot staged over a running call")
	}
	release()
	h.mustSettle()
	h.mustStage(boot2)
}

// TestReviewCorrectedVMName: the operator had named another VM, then corrects it.
func TestReviewCorrectedVMName(t *testing.T) {
	h := newHost(t)
	h.launches.now = "run of the other VM"
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.now = "run of rocky" // guest_vm corrected, the daemon restarted
	h.start()
	h.mustSettle()
	h.mustStage(boot1) // the guest's own boot asks again: not tied again
	t.Log("tied to:", h.c.Boots.known[boot1])
	h.launches.over["run of the other VM"] = true
	h.mustSettle()
	if _, ok := h.current(); !ok {
		t.Error("FAULT: the stage was freed; rocky, now named correctly, still runs")
	}
	h.want("running guest", "", csihostapi.AnswerRefusing)
	_, err := h.Stage(t.Context(), h.request(boot1))
	t.Log("the running guest stages again:", err)
}

// TestReviewUnprovenLimit: what is left after 128 reboots with a stage.
func TestReviewUnprovenLimit(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	for i := range csirecord.MaxUnproven {
		h.mustStage(csirecord.ID{1, byte(i), 9})
		h.launches.reboot()
		h.mustSettle()
	}
	for i := range 2 {
		_, err := h.Stage(t.Context(), h.request(tid(byte(200+i))))
		wantErr(t, "129th", err, csirecord.ErrExhausted)
		h.launches.reboot()
		h.start()
		h.mustSettle()
	}
	c := h.claim()
	t.Log("worker", c.Worker, "stage", c.Stage, "unproven", len(c.Unproven), "provision:", csirecord.ProvisionClaim(t.Context(), h.memory, volA))
}

// TestReviewServesUntilTheNextLook: between the process's end and the next look.
func TestReviewServesUntilTheNextLook(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.reboot()
	h.want("before the look", "", csihostapi.AnswerServing)
	h.launches.err = errors.New("cannot look")
	for range 5 {
		if h.settleNow() == nil {
			t.Fatal("no error")
		}
		h.want("cannot look", "", csihostapi.AnswerServing)
	}
	if cur, ok := h.current(); !ok || cur.State != csirecord.Staged {
		t.Fatal("freed in doubt")
	}
}

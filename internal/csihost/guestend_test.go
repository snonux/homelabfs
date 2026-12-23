package csihost

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// What the end of a guest's VM process frees, and what it must not (review 1 of xb5).

// lateListener hands an accepted connection over only once let go, like one that waits
// in the kernel's queue while the accept loop does not run.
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

// TestDeadGuestsRequestIsNeverServed (N2): a request that the old guest sent before its
// end, on a connection that never carried an admitted call, does not reach the service
// under the new boot's stage.
func TestDeadGuestsRequestIsNeverServed(t *testing.T) {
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
		t.Error("the dead guest's request reached the service under the new boot's stage")
	case <-time.After(3 * time.Second):
	}
	// The export still listens at its address, and serves the new boot.
	fresh, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-service.entered:
	case <-time.After(30 * time.Second):
		t.Error("the new boot is not served")
	}
	close(service.leave)
	_ = conn.Close()
	_ = fresh.Close()
	if err := errors.Join(server.Close(), <-done); err != nil {
		t.Error(err)
	}
}

// TestEndWaitsForAdmittedCall: a call of the old guest in the service.
func TestEndWaitsForAdmittedCall(t *testing.T) {
	t.Parallel()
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

// TestCorrectedVMName (B1): guest_vm named another VM, and the operator corrects it.
// The end of that other VM frees nothing, also before the guest asks again; its own
// next Stage ties it to the right process, whose end then counts.
func TestCorrectedVMName(t *testing.T) {
	const wrong, right = "run of the other VM", "run of rocky"
	for _, again := range []bool{true, false} {
		h := newHost(t)
		h.launches.now = wrong
		h.mustSettle()
		h.mustStage(boot1)
		h.launches.now, h.launches.foreign = right, map[string]bool{wrong: true}
		h.start()
		h.mustSettle()
		h.want("corrected", "", csihostapi.AnswerServing)
		if again {
			h.mustStage(boot1)
		}
		h.launches.over[wrong] = true
		h.mustSettle()
		h.want("the other VM ended", "", csihostapi.AnswerServing)
		if cur, ok := h.current(); !ok || cur.State != csirecord.Staged {
			t.Fatal("freed under the running guest:", cur)
		}
		if !again {
			_, err := h.Stage(t.Context(), h.request(boot2))
			wantErr(t, "not tied yet", err, csirecord.ErrStaged)
			h.mustStage(boot1)
		}
		h.launches.reboot()
		h.mustSettle()
		h.want("rocky ended", "", csihostapi.AnswerRefusing)
		h.mustStage(tid(22))
	}
}

// TestSpoiledVMName (B1, the other way): the right name is changed to another VM's and
// back. Under the wrong name the entry is unknown; under the right one it counts again.
func TestSpoiledVMName(t *testing.T) {
	const right, other = "run of rocky", "run of the other VM"
	h := newHost(t)
	h.launches.now = right
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.now, h.launches.foreign = other, map[string]bool{right: true}
	h.start()
	h.mustSettle()
	h.launches.over[other] = true
	h.launches.over[right] = true // also this one: the name is not rocky's now
	h.mustSettle()
	h.want("wrong name", "", csihostapi.AnswerServing)
	h.launches.now, h.launches.foreign = right+"+", map[string]bool{other: true}
	h.start()
	h.mustSettle()
	h.want("right name again", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
}

// TestUnprovenLimit (N3): each reboot with a stage leaves an entry that nothing
// removes. The log warns from 96 on; at 128 the worker is out, for good.
func TestUnprovenLimit(t *testing.T) {
	var log bytes.Buffer
	h := newHost(t)
	h.log = slog.New(slog.NewTextHandler(&log, nil))
	h.start()
	h.mustSettle()
	const text = "stages without a proven end"
	for i := range csirecord.MaxUnproven {
		h.mustStage(csirecord.ID{1, byte(i), 9})
		h.launches.reboot()
		log.Reset()
		h.mustSettle()
		if warned := strings.Contains(log.String(), text); warned != (i+1 >= warnUnproven) {
			t.Fatalf("%d entries: %q", i+1, log.String())
		}
	}
	for i := range 2 {
		_, err := h.Stage(t.Context(), h.request(tid(byte(200+i))))
		wantErr(t, "129th", err, csirecord.ErrExhausted)
		h.launches.reboot()
		h.start()
		h.mustSettle()
	}
}

// TestServesUntilTheNextLook: between the process's end and the next look, and while
// nobody can look.
func TestServesUntilTheNextLook(t *testing.T) {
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

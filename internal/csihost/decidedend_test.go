package csihost

import (
	"bytes"
	"context"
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

// An end that was decided and could not be completed at once (review 2 of xb5).

// stolenListener loses its port to another process in the moment of its close.
type stolenListener struct {
	net.Listener
	thief chan net.Listener
}

func (l stolenListener) Close() error {
	err := l.Listener.Close()
	other, lerr := net.Listen("tcp", l.Addr().String())
	if lerr == nil {
		l.thief <- other
	}
	return errors.Join(err, lerr)
}

// stolenPort is a host with a real front end that serves boot1. When its listener is
// replaced, a thief has the port. stop ends the server.
func stolenPort(t *testing.T, log *bytes.Buffer) (h *host, l stolenListener, service heldService, root fsapi.ObjectID, stop func()) {
	t.Helper()
	h = newHost(t)
	h.log = slog.New(slog.NewTextHandler(log, nil))
	h.start()
	root = fsapi.ObjectID{Home: fsapi.UUID(volA), Allocation: fsapi.UUID(tid(30))}
	service = heldService{make(chan struct{}, 1), make(chan struct{})}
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
	l = stolenListener{inner, make(chan net.Listener, 1)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	h.mustSettle()
	h.mustStage(boot1)
	call(t, l, root) // one used connection proves that Serve has the listener
	<-service.entered
	close(service.leave)
	return h, l, service, root, func() {
		if err := errors.Join(server.Close(), <-done); err != nil {
			t.Error(err)
		}
	}
}

// call sends one GETATTR on a new connection.
func call(t *testing.T, l net.Listener, root fsapi.ObjectID) {
	t.Helper()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
}

// TestPortTaken: another process takes the port between close and reopen. The end
// waits, the status is not ready, the log says it once, and it heals by itself.
func TestPortTaken(t *testing.T) {
	var log bytes.Buffer
	h, l, service, root, stop := stolenPort(t, &log)
	s := h.claim().Stage
	h.launches.reboot()
	log.Reset()
	for range 5 {
		wantReason(t, "port taken", h.settleNow(), "export-not-closed")
	}
	thief := <-l.thief
	if h.claim().Stage != s {
		t.Error("claim released")
	}
	h.want("port taken", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing)
	if n := strings.Count(log.String(), "the export is not closed"); n != 1 {
		t.Errorf("%d log lines for 5 tries: %s", n, log.String())
	}
	if _, err := h.Stage(t.Context(), h.request(boot2)); err == nil {
		t.Error("staged without a listener")
	}
	_ = thief.Close()
	h.mustSettle()
	h.want("port back", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
	call(t, l, root)
	select {
	case <-service.entered:
	case <-time.After(30 * time.Second):
		t.Error("the new boot is not served after the port came back")
	}
	stop()
}

// TestLostListenerWithoutStage: the old guest's own Unstage arrives late and ends the
// stage while the port is taken. The listener is still opened again.
func TestLostListenerWithoutStage(t *testing.T) {
	var log bytes.Buffer
	h, l, _, _, stop := stolenPort(t, &log)
	stage, _ := h.current()
	ref := csirecord.StageRef{Volume: stage.Volume, View: stage.View, Boot: stage.Boot, Stage: stage.Generation}
	installed := h.status().Authority
	drop := h.drop
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.Unstage(t.Context(), ref, installed) == nil {
		t.Fatal("no error")
	}
	h.drop = drop
	h.launches.reboot()
	wantReason(t, "port taken", h.settleNow(), "export-not-closed")
	thief := <-l.thief
	if err := h.Unstage(t.Context(), ref, installed); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.current(); ok {
		t.Fatal("still a stage")
	}
	wantReason(t, "port still taken", h.settleNow(), "export-not-closed")
	h.want("port still taken", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing)
	_ = thief.Close()
	h.mustSettle()
	h.want("port back", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
	stop()
}

// interrupted is a host whose end of boot1 was decided and recorded, and then cut off.
func interrupted(t *testing.T) *host {
	t.Helper()
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.reboot()
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.settleNow() == nil {
		t.Fatal("no error")
	}
	if cur, ok := h.current(); !ok || cur.State != csirecord.Closing || cur.End != csirecord.Rebooted {
		t.Fatalf("%+v", cur)
	}
	h.drop = nil
	return h
}

// TestRestartDuringTheEnd: the daemon stops in the middle of the end.
func TestRestartDuringTheEnd(t *testing.T) {
	h := interrupted(t)
	h.disk.Crash()
	h.start()
	h.mustSettle()
	h.want("finished", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)

	h = newHost(t) // a stop in the moment of the end
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.reboot()
	ctx, cancel := context.WithCancel(t.Context())
	h.launches.looked = cancel
	_ = h.step(func() error { return h.settle(ctx) }) // it may have finished or not
	h.launches.looked = nil
	h.start()
	h.mustSettle()
	h.mustStage(boot2)
}

// TestDecidedEndThenBootUnknown: the end "rebooted" is recorded, but the boot is not
// known any more, or nobody can look. The look was made before that was written, so the
// end is finished without another one.
func TestDecidedEndThenBootUnknown(t *testing.T) {
	for what, change := range map[string]func(*host){
		"file lost":        func(h *host) { h.setBoots(nil) },
		"guest_vm changed": func(h *host) { h.launches.foreign = map[string]bool{"vm1": true} },
	} {
		h := interrupted(t)
		change(h)
		h.start()
		h.mustSettle()
		h.want(what, "", csihostapi.AnswerRefusing)
		if _, err := h.Stage(t.Context(), h.request(boot2)); err != nil {
			t.Error("stuck:", what, err)
		}
	}
	h := interrupted(t)
	h.launches.err = errors.New("cannot look")
	h.start()
	h.mustSettle()
	if cur, ok := h.current(); ok {
		t.Errorf("cannot look: %+v", cur)
	}
}

// TestDecidedUnmountThenBootUnknown: for an umount that the guest proved, only the look
// tells that the guest is gone. It stays, and the guest's own Unstage finishes it.
func TestDecidedUnmountThenBootUnknown(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	stage, _ := h.current()
	ref := csirecord.StageRef{Volume: stage.Volume, View: stage.View, Boot: stage.Boot, Stage: stage.Generation}
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.Unstage(t.Context(), ref, h.status().Authority) == nil {
		t.Fatal("no error")
	}
	h.drop = nil
	h.launches.reboot()
	h.setBoots(nil)
	h.start()
	for range 3 {
		h.mustSettle()
	}
	if cur, ok := h.current(); !ok || cur.End != csirecord.Unmounted {
		t.Fatalf("%+v", cur)
	}
	if err := h.Unstage(t.Context(), ref, h.status().Authority); err != nil {
		t.Fatal(err)
	}
}

// TestVMNameChangedAndBack: right, wrong with a Stage under it, right again.
func TestVMNameChangedAndBack(t *testing.T) {
	const right, other = "run of rocky", "run of the other VM"
	h := newHost(t)
	h.launches.now = right
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.now, h.launches.foreign = other, map[string]bool{right: true}
	h.start()
	h.mustSettle()
	h.mustStage(boot1) // tied to the other VM now
	h.launches.now, h.launches.foreign = right, map[string]bool{other: true}
	h.start()
	h.mustSettle()
	h.launches.over[other] = true
	h.mustSettle()
	h.want("the other VM ended", "", csihostapi.AnswerServing)
	h.mustStage(boot1)
	if h.c.Boots.known[boot1] != right {
		t.Fatal(h.c.Boots.known[boot1])
	}
	h.launches.reboot()
	h.mustSettle()
	h.want("rocky ended", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
}

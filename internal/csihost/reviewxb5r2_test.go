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

// TestReview2PortTaken: another process takes the port between close and reopen.
func TestReview2PortTaken(t *testing.T) {
	var log bytes.Buffer
	h := newHost(t)
	h.log = slog.New(slog.NewTextHandler(&log, nil))
	h.start()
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
	l := stolenListener{inner, make(chan net.Listener, 1)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	h.mustSettle()
	s := h.mustStage(boot1)
	// One used connection proves that Serve has the listener.
	first, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
	<-service.entered
	close(service.leave)
	h.launches.reboot()
	log.Reset()
	for range 5 {
		wantReason(t, "port taken", h.settleNow(), "export-not-closed")
	}
	thief := <-l.thief
	if h.claim().Stage != s {
		t.Error("claim released")
	}
	_, err = h.Stage(t.Context(), h.request(boot2))
	t.Log("new boot while the port is taken:", err)
	if err == nil {
		t.Error("staged without a listener")
	}
	t.Log("ready:", h.status().Ready, "log lines of 5 tries:", strings.Count(log.String(), "the export is not closed"))
	_ = thief.Close()
	h.mustSettle()
	h.mustStage(boot2)
	c, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-service.entered:
	case <-time.After(10 * time.Second):
		t.Error("the new boot is not served after the port came back")
	}
	_ = first.Close()
	_ = c.Close()
	if err := errors.Join(server.Close(), <-done); err != nil {
		t.Error(err)
	}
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

// TestReview2RestartDuringTheEnd: the daemon stops in the middle of the end.
func TestReview2RestartDuringTheEnd(t *testing.T) {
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
	t.Log("cancelled:", h.step(func() error { return h.settle(ctx) }))
	h.launches.looked = nil
	h.start()
	h.mustSettle()
	h.mustStage(boot2)
}

// TestReview2DecidedEndThenBootUnknown: the end is durable, but the boot is not known
// any more: file lost, or guest_vm changed. Does it ever finish?
func TestReview2DecidedEndThenBootUnknown(t *testing.T) {
	for what, change := range map[string]func(*host){
		"file lost":        func(h *host) { h.setBoots(nil) },
		"guest_vm changed": func(h *host) { h.launches.foreign = map[string]bool{"vm1": true} },
	} {
		h := interrupted(t)
		change(h)
		h.start()
		for range 3 {
			h.mustSettle()
		}
		_, err := h.Stage(t.Context(), h.request(boot2))
		h.mustSettle()
		cur, ok := h.current()
		t.Log(what, "- new boot:", err, "- left:", ok, cur.State, cur.End)
		if err != nil {
			t.Error("STUCK:", what)
		}
	}
}

// TestReview2ChangedAndBack: right, wrong with a Stage under it, right again.
func TestReview2ChangedAndBack(t *testing.T) {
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

package csihost

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// heldService keeps every command inside the service until it is let go.
type heldService struct{ entered, leave chan struct{} }

func (s heldService) Dispatch(context.Context, *fsapi.Request, fsapi.Command) error {
	s.entered <- struct{}{}
	<-s.leave
	return fsapi.IO
}
func (heldService) FinalRefusal() (fsapi.Errno, bool) { return fsapi.OK, false }

// getattr is one GETATTR of the volume's root, with AUTH_SYS.
func getattr(root fsapi.ObjectID) []byte {
	u := binary.BigEndian.AppendUint32
	b := []byte(nil)
	for _, v := range []uint32{1, 0, 2, 100003, 3, 1, 1, 20, 0, 0, 0, 0, 0, 0, 0, 36} {
		b = u(b, v)
	}
	b = append(b, 'H', 'F', 'S', 1)
	b = append(append(b, root.Home[:]...), root.Allocation[:]...)
	return append(u(nil, 0x80000000|uint32(len(b))), b...)
}

// heldCall is a host whose stage is served and has one admitted NFS call that
// stays in the service. release lets it go, and checks that no reply leaves.
func heldCall(t *testing.T) (h *host, stage uint64, release func()) {
	t.Helper()
	h = newHost(t)
	root := fsapi.ObjectID{Home: fsapi.UUID(volA), Allocation: fsapi.UUID(tid(30))}
	service := heldService{make(chan struct{}, 1), make(chan struct{})}
	server, err := nfsfront.New(nfsfront.Config{Enabled: true, Service: service, FinalRefusal: service, Volume: root.Home, Root: root, IOBytes: 1 << 16,
		Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: h.auth, Claim: h.gate})
	if err != nil {
		t.Fatal(err)
	}
	h.drop = server.DropReferences
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	h.mustSettle()
	stage = h.mustStage(boot1)
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	let := sync.OnceFunc(func() { close(service.leave) })
	t.Cleanup(func() {
		let()
		_ = conn.Close()
		if err := errors.Join(server.Close(), <-done); err != nil {
			t.Error(err)
		}
	})
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err := conn.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-service.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the call never reached the service")
	}
	return h, stage, func() {
		t.Helper()
		let()
		if n, err := conn.Read(make([]byte, 1)); err == nil {
			t.Fatal("a reply left after the revocation:", n)
		}
	}
}

// TestClaimHeldWhileACallRuns: an admitted NFS call that is still inside the
// service keeps the claim, through a failed Unstage, until it has left. The
// context lives on, so nothing but the open domain stops the release; hence each
// try takes the front end's drain limit of 5 s.
func TestClaimHeldWhileACallRuns(t *testing.T) {
	t.Parallel()
	h, s, release := heldCall(t)
	a := h.status().Authority
	wantReason(t, "Unstage with a call in the service", h.Unstage(t.Context(), ref(boot1, s), a), "export-not-closed")
	if h.claim().Stage != s {
		t.Fatal("the claim was released under a running call")
	}
	h.want("ending", "", csihostapi.AnswerRefusing)
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage while ending", err, csirecord.ErrEnding)
	release()
	if err := h.Unstage(t.Context(), ref(boot1, s), a); err != nil {
		t.Fatal(err)
	}
	if h.claim().Worker != "" {
		t.Fatal("claim kept")
	}
}

// TestMoveWaitsForARunningCall: a repeated Stage does not grant the next epoch
// over a call of the old one. The export waits meanwhile, and settle ends it.
func TestMoveWaitsForARunningCall(t *testing.T) {
	t.Parallel()
	h, s, release := heldCall(t)
	before := h.status().Authority
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "Stage with a call in the service", err, "export-not-closed")
	h.want("moving", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	release()
	h.mustSettle()
	if st := h.want("moved", "", csihostapi.AnswerServing); st.Authority.Epoch <= before.Epoch || st.Stage.Generation != s {
		t.Fatalf("status %+v", st)
	}
}

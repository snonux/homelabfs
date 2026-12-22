package csihost

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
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

// TestClaimHeldWhileACallRuns: an admitted NFS call that is still inside the
// service keeps the claim, through a failed Unstage, until it has left.
func TestClaimHeldWhileACallRuns(t *testing.T) {
	h := newHost(t)
	root := fsapi.ObjectID{Home: fsapi.UUID(volA), Allocation: fsapi.UUID(tid(30))}
	service := heldService{make(chan struct{}, 1), make(chan struct{})}
	loopback := netip.MustParseAddr("127.0.0.1")
	server, err := nfsfront.New(nfsfront.Config{Enabled: true, Service: service, FinalRefusal: service, Volume: root.Home, Root: root, IOBytes: 1 << 16,
		Clients: []netip.Addr{loopback}, AllowUnreservedPorts: true, Authority: h.auth, Claim: h.gate})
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
	s := h.mustStage(boot1)
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := conn.Write(getattr(root)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-service.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the call never reached the service")
	}
	a := h.status().Authority
	over, cancel := context.WithCancel(t.Context())
	cancel() // so that Revoke does not wait
	for range 2 {
		wantReason(t, "Unstage with a call in the service", h.Unstage(over, ref(boot1, s), a), "export-not-closed")
		if h.claim().Stage != s {
			t.Fatal("the claim was released under a running call")
		}
		h.want("ending", "", csihostapi.AnswerRefusing)
		_, err := h.Stage(t.Context(), h.request(boot1))
		wantErr(t, "Stage while ending", err, csirecord.ErrEnding)
	}
	close(service.leave)
	if n, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("a reply left after the revocation:", n)
	}
	if err := h.Unstage(t.Context(), ref(boot1, s), a); err != nil {
		t.Fatal(err)
	}
	if h.claim().Worker != "" {
		t.Fatal("claim kept")
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

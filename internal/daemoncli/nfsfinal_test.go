package daemoncli

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// NFSv3 status codes this test reads.
const (
	nfs3StatusIO      = 5
	nfs3StatusJukebox = 10008
)

// Review 855 round 1 (d), after task 565: the front end nfs-serve builds
// finds the service's FinalRefusal, so a volume blocked for good answers a
// final NFS3ERR_IO and not NFS3ERR_JUKEBOX forever. Since task 765 the
// reporter is the explicit Config.FinalRefusal, the volume's
// *fsservice.Service. Checked through the configuration nfs-serve uses
// (nfsFrontConfig) and over RPC like a retrying client.
func TestNFSServeFrontEndSeesFinalRefusal(t *testing.T) {
	withTestLoopback(t)
	_, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	loaded, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	n, err := nfsSettingsOf(loaded)
	if err != nil || n == nil {
		t.Fatalf("settings %+v %v", n, err)
	}
	local, err := openLocalWith(t.Context(), loaded, func(v volumeIdentity) (fsservice.Config, error) { return nfsServiceConfig(v, n.budget) })
	if err != nil {
		t.Fatal(err)
	}
	auth := nfsfront.NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	cfg := nfsFrontConfig(local, n, auth)
	if fr, ok := cfg.FinalRefusal.(*fsservice.Service); !ok || fr != local.service {
		t.Fatalf("nfs-serve's front end reports final refusals with %T, want the volume's *fsservice.Service", cfg.FinalRefusal)
	}
	server, err := nfsfront.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", n.listen.String())
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	client := dialRPC(t, n.listen.String())
	root := client.mountRoot(t)

	local.service.BlockAdmission("review-855-final-refusal")
	got := uint32(nfs3StatusJukebox)
	for deadline := time.Now().Add(2 * time.Second); got == nfs3StatusJukebox && time.Now().Before(deadline); {
		body, err := client.call(100003, 3, 18, opaque(nil, root)) // FSSTAT
		if err != nil || len(body) < 4 {
			t.Fatalf("FSSTAT: %v %x", err, body)
		}
		if got = binary.BigEndian.Uint32(body); got == nfs3StatusJukebox {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if got != nfs3StatusIO {
		t.Fatalf("FSSTAT on a blocked volume answers %d, want NFS3ERR_IO (%d); %d is JUKEBOX, which a kernel client retries without end", got, nfs3StatusIO, nfs3StatusJukebox)
	}

	go func() { _, _ = client.r.ReadByte(); _ = client.conn.Close() }()
	cerr := errors.Join(server.Close(), <-served)
	if errors.Is(cerr, net.ErrClosed) {
		cerr = nil
	}
	if err := errors.Join(cerr, auth.Revoke(context.Background()), local.close()); err != nil {
		t.Fatal(err)
	}
}

// TestNewNFSFrontRefusesMissingFinalRefusal: newNFSFront refuses a
// configuration without FinalRefusal in a test binary too, where
// nfsfront.New does not check (finalRefusalOptional). Without this guard
// the refuse-all front end ran without a reporter unseen by tests until the
// NFS7 rehearsal of 2026-12-18 (review rfa, mutant M3).
func TestNewNFSFrontRefusesMissingFinalRefusal(t *testing.T) {
	t.Parallel()
	if _, err := newNFSFront(nfsfront.Config{Enabled: true, Service: refusedVolume{}}); !errors.Is(err, errNoFinalRefusal) {
		t.Fatalf("newNFSFront without FinalRefusal: %v, want errNoFinalRefusal", err)
	}
}

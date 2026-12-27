package daemoncli

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
)

// claim runs nfs-csi-claim as an operator does.
func (r *csiRig) claim(extra ...string) (c admin.CSIClaim, err error) {
	r.t.Helper()
	var out strings.Builder
	if err := Run(r.t.Context(), append([]string{"nfs-csi-claim", "--config", r.config}, extra...), &out, io.Discard); err != nil {
		if out.Len() != 0 {
			r.t.Fatal("output with an error:", out.String())
		}
		return c, err
	}
	if err := json.Unmarshal([]byte(out.String()), &c); err != nil {
		r.t.Fatal(err, out.String())
	}
	return c, nil
}

func (r *csiRig) confirmed() []string {
	return []string{"--confirm", admin.CSIClaimConfirmation(r.c.VolumeID)}
}

// audited counts the audit's lines of the operation by outcome.
func (r *csiRig) audited() map[string]int { return r.auditedAs(admin.OpCSIClaimProvision) }

func (r *csiRig) auditedAs(operation string) map[string]int {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.c.ControlDir, "admin-"+r.c.VolumeID+".audit.jsonl"))
	if err != nil {
		r.t.Fatal(err)
	}
	n := map[string]int{}
	for line := range strings.Lines(string(raw)) {
		var e admin.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			r.t.Fatal(err)
		}
		if e.Operation == operation {
			n[e.Outcome]++
		}
	}
	return n
}

func (r *csiRig) wantAudit(want map[string]int) {
	r.t.Helper()
	got := r.audited()
	for _, k := range []string{"denied", "requested", "applied", "unchanged", "rejected", "uncertain"} {
		if got[k] != want[k] {
			r.t.Fatalf("audit %v, want %v", got, want)
		}
	}
}

// TestCSIClaimCommand: over the real admin socket the command writes nothing
// without the confirmation, makes the first claim once, and leaves a held one.
func TestCSIClaimCommand(t *testing.T) {
	r := newCSIRig(t)
	r.claims = csirecord.NewMemoryClaims(csiTestCluster) // nobody provisioned this one
	r.init()
	if _, err := r.claim(r.confirmed()...); err == nil {
		t.Fatal("a claim without a daemon")
	}
	_, stop := startNFSServe(t, r.config)
	none := func(what string) {
		t.Helper()
		if _, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume); !errors.Is(err, csirecord.ErrNoClaim) {
			t.Fatal(what, "wrote a claim:", err)
		}
	}
	for _, args := range [][]string{nil, {"--confirm", "yes"}, {"--confirm", admin.CSIClaimConfirmation(uuidN(9).String())}} {
		if _, err := r.claim(args...); err == nil || !strings.Contains(err.Error(), admin.CSIClaimConfirmation(r.c.VolumeID)) {
			t.Fatal(args, err)
		}
	}
	none("the command without its confirmation")
	r.wantAudit(nil) // it never asked the daemon

	r.claims.SetAvailable(false)
	if _, err := r.claim(r.confirmed()...); err == nil {
		t.Fatal("made without the claim store")
	}
	r.claims.SetAvailable(true)
	none("an unreachable store")

	c, err := r.claim(r.confirmed()...)
	if err != nil || c != (admin.CSIClaim{State: admin.CSIClaimCreated}) {
		t.Fatalf("%+v %v", c, err)
	}
	first, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := r.claim(r.confirmed()...); err != nil || c.State != admin.CSIClaimExists || c.Worker != "" {
		t.Fatalf("again %+v %v", c, err)
	}
	if again, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume); err != nil || again.Revision != first.Revision {
		t.Fatalf("again wrote the claim: %+v %v", again, err)
	}

	staged := r.stage()
	held, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := r.claim(r.confirmed()...); err != nil || c.State != admin.CSIClaimExists || c.Worker != "r0" || c.Stage != staged.Stage {
		t.Fatalf("held %+v %v", c, err)
	}
	if after, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume); err != nil || after.Revision != held.Revision {
		t.Fatalf("the held claim was written: %+v %v", after, err)
	}
	r.wantNFS("staged", 0)
	r.wantAudit(map[string]int{"requested": 4, "rejected": 1, "applied": 1, "unchanged": 2})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// restartWithLostClaim waits for Backend.Run to report the missing claim.
// At that point step has released the volume. Hold the reporter until the
// command finishes so even a tick already due cannot start another step.
func (r *csiRig) restartWithLostClaim() (stop func() error, resume func()) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), 30*time.Second)
	defer cancel()
	ready, reported, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	// The ready announcement uses the same logger. Let it finish before
	// readoption can reach the blocking write.
	r.claims.AfterRead(func() {
		select {
		case <-ready:
		case <-ctx.Done():
		}
	})
	defer r.claims.AfterRead(nil)
	log := writerFunc(func(p []byte) (int, error) {
		var e struct{ Level, Volume, View, Error string }
		if json.Unmarshal(p, &e) == nil && e.Level == "WARN" && e.Volume == r.volume.String() &&
			e.View == r.file.View && e.Error == csirecord.ErrNoClaim.Error() {
			select {
			case reported <- struct{}{}:
				<-release
			case <-ctx.Done():
			}
		}
		return len(p), nil
	})
	_, stop = startNFSServeLogged(r.t, r.config, log)
	resume = sync.OnceFunc(func() { close(release) })
	r.t.Cleanup(resume) // release the logger before stopping even on a failed assertion
	close(ready)
	select {
	case <-reported:
	case <-ctx.Done():
		r.t.Fatal("no missing-claim report after restart")
	}
	return stop, resume
}

// TestCSIClaimCommandLost: records that show a stage say that there was a claim.
// The command does not make a free one in its place, and the export waits.
func TestCSIClaimCommandLost(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	r.stage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	r.claims = csirecord.NewMemoryClaims(csiTestCluster)
	stop, resume := r.restartWithLostClaim()
	if _, err := r.claim(r.confirmed()...); err == nil || !strings.Contains(err.Error(), "claim is lost") {
		t.Fatal(err)
	}
	resume()
	if _, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume); !errors.Is(err, csirecord.ErrNoClaim) {
		t.Fatal(err)
	}
	r.wantNFS("claim lost", nfs3StatusJukebox)
	r.wantAudit(map[string]int{"requested": 1, "rejected": 1})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIClaimNeedsTheKey: without nfs_csi the command refuses by itself, and the
// daemon does not know the operation: denied and audited.
func TestCSIClaimNeedsTheKey(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	r := &csiRig{t: t, c: c, config: file}
	_, stop := startNFSServe(t, file)
	if _, err := r.claim(r.confirmed()...); err == nil || !strings.Contains(err.Error(), "requires nfs_csi") {
		t.Fatal(err)
	}
	if _, err := admin.CallCSIClaim(t.Context(), socketPath(c), admin.CSIClaimRequest{}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatal(err)
	}
	r.wantAudit(map[string]int{"denied": 1})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIHeldObjectIsNotRetired: under nfs_csi too, the volume's reclamation asks the
// front end, so a file that a client may still name is not retired (sa5 review 2, M4).
func TestCSIHeldObjectIsNotRetired(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	var policy *fsservice.LocalReclamation
	old := csiServiceConfig
	t.Cleanup(func() { csiServiceConfig = old })
	csiServiceConfig = func(v volumeIdentity, b nfsbudget.Budget) (fsservice.Config, error) {
		c, err := old(v, b)
		policy, _ = c.Reclamation.(*fsservice.LocalReclamation)
		return c, err
	}
	_, stop := startNFSServe(t, r.config)
	r.stage()
	client := dialRPC(t, r.c.NFSListen)
	create := be32(opaque(opaque(nil, client.mountRoot(t)), []byte("data")), 0) // UNCHECKED
	for range 6 {                                                               // no attribute is set
		create = be32(create, 0)
	}
	body, err := client.call(100003, 3, 8, create)
	if err != nil || len(body) < 12+36 || binary.BigEndian.Uint32(body) != 0 || binary.BigEndian.Uint32(body[4:]) != 1 {
		t.Fatalf("CREATE: %v %x", err, body)
	}
	handle := body[12 : 12+binary.BigEndian.Uint32(body[8:])]
	var id fsapi.ObjectID // the handle is a mark, the home and the allocation
	copy(id.Home[:], handle[4:20])
	copy(id.Allocation[:], handle[20:])
	through := record.FrameRef{Position: fsapi.Position{Volume: uuidN(1), Generation: uuidN(2), Configuration: uuidN(3), Epoch: 1}, StreamKind: 1, SHA256: [32]byte{1}}
	ask := func(id fsapi.ObjectID) error {
		_, err := policy.AuthorizeRetirement(t.Context(), fsservice.RetirementRequest{Through: through, Object: storage.Object{Attr: fsapi.Attr{Object: id}}})
		return err
	}
	if err := ask(id); !errors.Is(err, fsapi.Busy) {
		t.Fatal("a held file may be retired:", err)
	}
	if err := ask(fsapi.ObjectID{Home: id.Home, Allocation: uuidN(99)}); err != nil {
		t.Fatal("a file nobody holds:", err)
	}
	_ = client.conn.Close()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIStopWaitsForTheBackend: nfs-serve ends only after the backend's step, which
// here hangs in the claim store. Until then it gives nothing up (sa5 review 2, M4).
func TestCSIStopWaitsForTheBackend(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	r.stage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	reading, release := make(chan struct{}), make(chan struct{})
	var first, once sync.Once
	r.claims.AfterRead(func() {
		first.Do(func() { close(reading) })
		<-release
	})
	_, stop = startNFSServe(t, r.config)
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // before the daemon's own cleanup
	<-reading
	done := make(chan error, 1)
	go func() { done <- stop() }()
	select {
	case err := <-done:
		t.Fatal("ended before the backend:", err)
	case <-time.After(time.Second):
	}
	if _, err := os.Lstat(socketPath(r.c)); err != nil {
		t.Fatal("gave up the volume before the backend ended:", err)
	}
	if _, err := openCSI(t.Context(), r.c); err == nil || !strings.Contains(err.Error(), "another daemon") {
		t.Fatal("gave up the records before the backend ended:", err)
	}
	if s := readStop(r.file.Dir); s != csihostapi.StopKilled {
		t.Fatal("recorded as", s)
	}
	free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s := readStop(r.file.Dir); s != csihostapi.StopClean {
		t.Fatal("recorded as", s)
	}
}

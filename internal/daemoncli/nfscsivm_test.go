package daemoncli

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/vmproc"
)

// vmLaunches is a VM whose process the test exchanges.
type vmLaunches struct {
	mu   sync.Mutex
	now  string
	over []string
	err  error
	// notClient is why the VM is not proved to be the NFS client.
	notClient error
}

func (l *vmLaunches) Client(context.Context, string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.notClient
}

func (l *vmLaunches) proof(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notClient = err
}

func (l *vmLaunches) set(now string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now != now {
		l.over = append(l.over, l.now)
	}
	l.now, l.err = now, err
}

func (l *vmLaunches) Current(context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now, l.err
}

func (l *vmLaunches) Mine(string) bool { return true }

func (l *vmLaunches) Ended(_ context.Context, launch string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.over, launch), l.err
}

// stageBoot is one Stage of boot, repeated while the backend is in its own step.
func (r *csiRig) stageBoot(boot csirecord.ID) *csihostapi.Error {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		e := r.call(csihostapi.OpStage, csirecord.StageRequest{Volume: r.volume, View: r.file.View, Boot: boot, Mode: csirecord.SingleNodeWriter, Authority: r.ready().Authority}, &csihostapi.StageResult{})
		if e == nil || e.Reason != "busy" || time.Now().After(deadline) {
			return e
		}
	}
}

// TestCSIGuestReboot: a guest reboots while the daemon is down. The next lifetime
// knows the old boot's process, waits while it cannot look at it, ends the old stage
// once it is gone, and stages the new boot. Without guest_vm the old stage blocks.
func TestCSIGuestReboot(t *testing.T) {
	allowGuestVM(t)
	// other claims to be a boot while the first process runs, so it ends with it.
	other, boot2 := csirecord.ID(uuidN(44)), csirecord.ID(uuidN(43))
	for _, observed := range []bool{true, false} {
		r := newCSIRig(t)
		vm := &vmLaunches{now: "run 1"}
		old := openLaunches
		t.Cleanup(func() { openLaunches = old })
		openLaunches = func(name string, client netip.Addr) (csihost.Launches, error) {
			if name != "rocky" || !observed || client.String() != r.c.NFSClient {
				t.Errorf("observer of %q at %s", name, client)
			}
			return vm, nil
		}
		if observed {
			r.file.GuestVM = "rocky"
			r.save()
		}
		r.init()
		_, stop := startNFSServe(t, r.config)
		staged := r.stage()
		if e := r.stageBoot(other); e == nil {
			t.Fatal("two boots at once")
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		_, err := os.Lstat(filepath.Join(r.file.Dir, "records", "boots"))
		if (err == nil) != observed {
			t.Fatal("file of guest boots:", err)
		}

		vm.set("run 2", errors.New("cannot look"))
		_, stop = startNFSServe(t, r.config)
		if !observed {
			r.ready()
			if e := r.stageBoot(boot2); e == nil {
				t.Fatal("the old stage was freed without an observer")
			}
			r.wantNFS("not observed", 0)
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if st := r.status(); st.Ready || st.Answer != csihostapi.AnswerWaiting || st.Stage == nil || st.Stage.Generation != staged.Stage {
			t.Fatalf("in doubt %+v", st)
		}
		r.wantNFS("in doubt", nfs3StatusJukebox)
		vm.set("run 2", nil)
		if e := r.stageBoot(other); e == nil || e.Reason != "other-boot" {
			t.Fatal("a boot of the process that is gone:", e)
		}
		// Another VM is the NFS client: the new boot is refused, and nothing is served.
		vm.proof(errors.New("another VM"))
		if e := r.stageBoot(boot2); e == nil || e.Reason != "guest-not-client" {
			t.Fatal("not the client:", e)
		}
		r.wantNFS("not the client", nfs3StatusIO)
		vm.proof(nil)
		if e := r.stageBoot(boot2); e != nil {
			t.Fatal(e)
		}
		r.wantNFS("new boot", 0)
		claim, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume)
		if err != nil || claim.Claim.Worker != "r0" || claim.Claim.Boot != boot2 || len(claim.Claim.Unproven) != 1 || claim.Claim.Unproven[0].Stage != staged.Stage {
			t.Fatalf("claim %+v %v", claim, err)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
}

// takenPort is a listener whose port another process takes in the moment of its close.
type takenPort struct {
	net.Listener
	accepting chan struct{} // gets one value for each Accept
	thief     chan net.Listener
}

func (l takenPort) Accept() (net.Conn, error) {
	l.accepting <- struct{}{}
	return l.Listener.Accept()
}

func (l takenPort) Close() error {
	err := l.Listener.Close()
	other, lerr := net.Listen("tcp", l.Addr().String())
	if lerr == nil {
		l.thief <- other
	}
	return errors.Join(err, lerr)
}

// TestNFSLifetimeLostListener: the ready metric does not call a front end serving that
// nobody can connect to, although Serve runs and the authority serves.
func TestNFSLifetimeLostListener(t *testing.T) {
	l := &nfsLifetime{local: &localService{}, auth: nfsfront.NewAuthority()}
	volume := fsapi.UUID(uuidN(1))
	server, err := nfsfront.New(nfsfront.Config{Enabled: true, Service: struct{ fsapi.Filesystem }{}, Volume: volume, Root: fsapi.ObjectID{Home: volume, Allocation: fsapi.UUID(uuidN(2))},
		IOBytes: 1 << 16, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: l.auth})
	if err != nil {
		t.Fatal(err)
	}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := takenPort{inner, make(chan struct{}, 8), make(chan net.Listener, 1)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(port) }()
	<-port.accepting
	l.listening.Store(true)
	if err := l.auth.RevokeAll(t.Context()); err == nil {
		t.Fatal("reopened a taken port")
	}
	if err := l.auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	if l.serving() {
		t.Error("serving without a listener")
	}
	if err := errors.Join((<-port.thief).Close(), l.auth.RevokeAll(t.Context()), l.auth.Grant(2)); err != nil {
		t.Fatal(err)
	}
	if !l.serving() {
		t.Error("not serving after the port came back")
	}
	if err := errors.Join(server.Close(), <-done); err != nil {
		t.Error(err)
	}
}

// allowGuestVM turns guest_vm on, which the daemon refuses (guestVMReleased).
func allowGuestVM(t *testing.T) {
	old := guestVMAllowed
	t.Cleanup(func() { guestVMAllowed = old })
	guestVMAllowed = true
}

// TestCSIGuestVMRefusedUntilReleased: on every system, also with a good name, before the
// observer is made and before anything is locked, served or written. The message says why.
func TestCSIGuestVMRefusedUntilReleased(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	old := openLaunches
	t.Cleanup(func() { openLaunches = old })
	openLaunches = func(string, netip.Addr) (csihost.Launches, error) {
		t.Error("the observer was made")
		return nil, errors.New("no")
	}
	r.file.GuestVM = "rocky"
	r.save()
	_, err := runCLI(t, "nfs-serve", "--config", r.config, "--disposable-validation")
	if err == nil {
		t.Fatal("started")
	}
	for _, text := range []string{"guest_vm", "cc5", "NFS client", "remove the key"} {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("%q is not in %q", text, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(r.file.Dir, "stop")); !errors.Is(err, os.ErrNotExist) {
		t.Error("stop file:", err)
	}
}

// TestCSIGuestVMRefusesToStart: once allowed, the key needs a system with an observer
// and a name that bhyve can have, and nfs-serve then answers nothing at all.
func TestCSIGuestVMRefusesToStart(t *testing.T) {
	allowGuestVM(t)
	r := newCSIRig(t)
	r.init()
	for _, vm := range []string{"rocky", "two words"} {
		r.file.GuestVM = vm
		r.save()
		h, err := openCSI(t.Context(), r.c)
		if vm == "rocky" && runtime.GOOS == "freebsd" && runtime.GOARCH == "amd64" {
			if err != nil || h.close() != nil {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "guest_vm") || vm == "rocky" && !errors.Is(err, vmproc.ErrUnsupported) {
			t.Fatal(vm, err)
		}
	}
	r.file.GuestVM = ""
	r.save()
	h, err := openCSI(t.Context(), r.c) // the lock was given up
	if err != nil || h.launches != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
}

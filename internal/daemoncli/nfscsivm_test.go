package daemoncli

import (
	"context"
	"errors"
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
	"git.buetow.org/homelabfs/internal/vmproc"
)

// vmLaunches is a VM whose process the test exchanges.
type vmLaunches struct {
	mu   sync.Mutex
	now  string
	over []string
	err  error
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
	// other claims to be a boot while the first process runs, so it ends with it.
	other, boot2 := csirecord.ID(uuidN(44)), csirecord.ID(uuidN(43))
	for _, observed := range []bool{true, false} {
		r := newCSIRig(t)
		vm := &vmLaunches{now: "run 1"}
		old := openLaunches
		t.Cleanup(func() { openLaunches = old })
		openLaunches = func(name string) (csihost.Launches, error) {
			if name != "rocky" || !observed {
				t.Errorf("observer of %q", name)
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

// TestCSIGuestVMRefusesToStart: the key needs a system with an observer and a name
// that bhyve can have, and nfs-serve then answers nothing at all.
func TestCSIGuestVMRefusesToStart(t *testing.T) {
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

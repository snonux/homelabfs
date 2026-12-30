package sshexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// fenced is a guest whose launch was armed, stopped and proven gone.
func fenced(t *testing.T) (*host, Guest) {
	t.Helper()
	h := newHost(t)
	g := h.armed()
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Fatalf("no proof to begin with: %+v %v", o, err)
	}
	return h, g
}

// The guard takes the permit away once it sees a PID. bhyve shows one only under
// its title, which it takes after it has read the permit. Before that it has its
// plain command line, and for a guest with loader=bhyveload a vmm context exists
// already: neither may count as visible.
func TestABhyveThatMayNotHaveReadThePermitIsNotVisible(t *testing.T) {
	const bhyve = " 5000 bhyve -s 0,hostbridge -s 4:0,virtio-blk,/zroot/bhyve/homelabfs-lab/hfs-test0/disk0.img -c 2 -m 2G -AHPw -k /var/db/homelabfs-fence/permits/permit-hfs-test0 hfs-test0\n"
	for name, row := range map[string]string{
		"vm list says Stopped":    stoppedRow,
		"vm list says Bootloader": "hfslab bhyveload 2 2G - No Bootloader (5000)",
		"vm list says Locked":     "hfslab bhyveload 2 2G - No Locked (f3)",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			h.put("exit", "1")
			h.put("vms/hfs-test0", row)
			h.put("processes", bhyve)
			f, err := h.local().Look("hfs-test0")
			if err != nil || f.PID != "" || !f.Context || len(f.Others) != 1 {
				t.Errorf("%+v %v", f, err)
			}
		})
	}
}

// N1 of REVIEW-mb5-2.md. With the old configuration put back anyone can start the
// guest, so there is no proof, nor after any other change of the file. The
// enrolled bytes bring it back.
func TestAnOpenedConfigurationIsNotProven(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	const conf = "lab/hfs-test0/hfs-test0.conf"
	enrolled := h.get(conf)
	h.put(conf, strings.Replace(enrolled, h.closing(), "", 1))
	if f, err := h.local().Look("hfs-test0"); err != nil || f.Closed {
		t.Fatalf("the configuration is not open: %+v %v", f, err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.NoReplacement || !o.Exited {
		t.Errorf("opened: %+v %v", o, err)
	}
	h.put(conf, enrolled+"# still closed\n")
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.NoReplacement {
		t.Errorf("changed: %+v %v", o, err)
	}
	h.remove(conf)
	if o, err := h.client.observe(t.Context(), rpc, g); err == nil {
		t.Errorf("no file: %+v", o)
	}
	h.put(conf, enrolled)
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || !o.positive() {
		t.Errorf("put back: %+v %v", o, err)
	}
}

// The digest alone would do for an enrolment that this build made. One that
// claims a guard for an open configuration gets no proof either; one without a
// guard, as the exercise has today, still sees its guest end.
func TestOnlyAnEnrolmentWithoutAGuardMayBeOpen(t *testing.T) {
	for guard, want := range map[string]bool{noGuard: true, testGuard: false} {
		t.Run(guard, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			h.install(guard)
			const conf = "lab/hfs-test0/hfs-test0.conf"
			h.put(conf, strings.Replace(h.get(conf), h.closing(), "", 1))
			g := h.enrol().Guests[0]
			g.LaunchGuard = guard
			if err := h.client.arm(t.Context(), rpc, g); err != nil {
				t.Fatal(err)
			}
			if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
				t.Fatal(err)
			}
			if o, err := h.settled(g); err != nil || !o.Exited || o.NoReplacement != want {
				t.Errorf("%+v %v, want no replacement %v", o, err, want)
			}
		})
	}
}

// N2 of REVIEW-mb5-2.md. With a permit left, in any form, neither arm nor stop
// goes through, so the guest runs on and its attempt is not used.
func TestAForgottenPermitIsRefusedBeforeTheStop(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.enrol().Guests[0]
	permit := filepath.Join(h.dir, "root/permits/permit-hfs-test0")
	left := map[string]func() error{
		"file":      func() error { return os.WriteFile(permit, nil, 0) },
		"link":      func() error { return os.Symlink("nowhere", permit) },
		"directory": func() error { return os.Mkdir(permit, 0) },
	}
	refused := func(when string, call func() error) {
		t.Helper()
		for what, leave := range left {
			if err := leave(); err != nil {
				t.Fatal(err)
			}
			if err := call(); err == nil || !strings.Contains(err.Error(), "a permit file of this guest exists") {
				t.Errorf("%s, %s: %v", when, what, err)
			}
			h.remove("root/permits/permit-hfs-test0")
		}
	}
	arm := func() error { return h.client.arm(t.Context(), rpc, g) }
	stop := func() error { return h.client.stop(t.Context(), rpc, g, request, 1) }
	refused("arm", arm)
	h.put("root/permits/permit-hfs-test1", "") // another guest's does not matter
	if err := arm(); err != nil {
		t.Fatal(err)
	}
	refused("arm again", arm)
	refused("stop", stop)
	h.wantNoStop()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Errorf("%+v %v", o, err)
	}
}

// N3 of REVIEW-mb5-2.md. A start between two looks of one observation, whose
// permit is removed, or whose open configuration is closed again, at once. observe
// reads both before the processes, so it denies.
func TestAStartWithinTheObservationIsSeen(t *testing.T) {
	const conf = "lab/hfs-test0/hfs-test0.conf"
	for name, c := range map[string]struct {
		open  func(*host)
		close string
	}{
		"permit":        {func(h *host) { h.put("root/permits/permit-hfs-test0", "") }, `rm -f "$FAKE/root/permits/permit-hfs-test0"`},
		"configuration": {func(h *host) { h.put("closed", h.get(conf)); h.put(conf, "uuid=\""+vmUUID+"\"\n") }, `cp "$FAKE/closed" "$FAKE/` + conf + `"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, g := fenced(t)
			c.open(h)
			// vm list is read after the processes.
			h.put("bin/vm", strings.Replace(h.get("bin/vm"), "#!/bin/sh\n", `#!/bin/sh
if [ "$1" = list ]; then
	`+c.close+`
	echo ' 5000 bhyve -k permit hfs-test0' >"$FAKE/processes"
fi
`, 1))
			if err := os.Chmod(filepath.Join(h.dir, "bin/vm"), 0o755); err != nil { //nolint:gosec // a program
				t.Fatal(err)
			}
			if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.NoReplacement {
				t.Errorf("%+v %v", o, err)
			}
			if h.get("processes") == "" {
				t.Error("the start did not happen")
			}
			if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.positive() {
				t.Errorf("the start is not seen a moment later: %+v %v", o, err)
			}
		})
	}
}

// Every other permit-like thing in the store's root denies the proof or does not
// matter: a directory, or a file with text in it.
func TestThePermitCountsInEveryForm(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	p := filepath.Join(h.dir, "root/permits/permit-hfs-test0")
	if err := os.Mkdir(p, 0); err != nil {
		t.Fatal(err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
		t.Errorf("a directory: %+v", o)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("name=other\n"), 0); err != nil {
		t.Fatal(err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
		t.Errorf("a file with text: %+v", o)
	}
}

// A context that a refused start left behind (bhyveload made it, bhyve ended for
// want of the permit, nobody destroyed it) misleads nobody: the guard's look
// shows it beside Stopped, and there is no proof.
func TestALeftoverContextIsNoGuestAndNoProof(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	h.put("vmm/hfs-test0", "")
	if f, err := h.local().Look("hfs-test0"); err != nil || !f.Stopped || !f.Context || f.PID != "" {
		t.Errorf("%+v %v", f, err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
		t.Errorf("positive: %+v", o)
	}
	h.remove("vmm/hfs-test0")
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || !o.positive() {
		t.Errorf("after it is gone: %+v %v", o, err)
	}
}

// Behind a power cut the enrolled launch is gone, and the broker asks how the guest stands: what lets anybody start it, and whether it is there.
// The enrolment is of the boot before; the answer is of the present one.
func TestHowAGuestStandsBehindAPowerCut(t *testing.T) {
	h := newHost(t)
	h.install(testGuard)
	c := &clock{now: time.Unix(1_800_000_000, 0)}
	x, err := newExecutor(h.client, c, h.enrol())
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := x.enrolment.Guests[0].codec()
	if err != nil {
		t.Fatal(err)
	}
	const conf = "lab/hfs-test0/hfs-test0.conf"
	enrolled := h.get(conf)
	dark := func() {
		h.put("exit", "1")
		h.put("boot", "fedcba9876543210")
		h.put("vms/hfs-test0", stoppedRow)
		h.put("processes", "")
		h.put(conf, enrolled)
		_ = os.RemoveAll(filepath.Join(h.dir, "vmm/hfs-test0"))
		_ = os.RemoveAll(filepath.Join(h.dir, "root/permits/permit-hfs-test0"))
	}
	gone := fencebroker.Standing{NoPermit: true, Closed: true, NoProcess: true, NoContext: true}
	copy(gone.HostBoot[:], "fedcba9876543210")
	is := func(f func(*fencebroker.Standing)) fencebroker.Standing { s := gone; f(&s); return s }
	for name, c := range map[string]struct {
		do   func()
		want fencebroker.Standing
	}{
		"nothing":  {func() {}, gone},
		"a permit": {func() { h.put("root/permits/permit-hfs-test0", "") }, is(func(s *fencebroker.Standing) { s.NoPermit = false })},
		"a dead link": {func() {
			if err := os.Symlink("nowhere", filepath.Join(h.dir, "root/permits/permit-hfs-test0")); err != nil {
				t.Fatal(err)
			}
		}, is(func(s *fencebroker.Standing) { s.NoPermit = false })},
		"another one's permit": {func() { h.put("root/permits/permit-hfs-test1", "") }, gone},
		"a guest by a permit":  {func() { h.put("processes", " 5000 bhyve: hfs-test0 (bhyve)\n") }, is(func(s *fencebroker.Standing) { s.NoProcess = false })},
		"in the boot loader":   {func() { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Bootloader (5000)") }, is(func(s *fencebroker.Standing) { s.NoProcess = false })},
		"a context":            {func() { h.put("vmm/hfs-test0", "") }, is(func(s *fencebroker.Standing) { s.NoContext = false })},
	} {
		dark()
		c.do()
		if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err != nil || s != c.want {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
	for name, do := range map[string]func(){
		"opened again":   func() { h.put(conf, strings.Replace(enrolled, h.closing(), "", 1)) },
		"no vm list":     func() { h.remove("vms/hfs-test0") },
		"Rocky runs":     func() { h.put("vms/rocky", "default uefi 4 12G - No Running (99)") },
		"another disk":   func() { h.put("lab/hfs-test0/disk2.img", "") },
		"no processes":   func() { h.put("ps-fails", "") },
		"another helper": func() { h.client.helper = HelperSHA256() },
	} {
		dark()
		do()
		if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err == nil || s != (fencebroker.Standing{}) {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
		h.put("vms/rocky", "default uefi 4 12G - No Stopped")
	}
	if _, err := x.Look(t.Context(), target, x.clock.Now()); err == nil {
		t.Error("with no time left")
	}
	target.Name = "hfs-test1"
	if _, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err == nil {
		t.Error("a guest that is not enrolled")
	}
}

// A guest that is open to everybody but has the enrolled bytes, as one that was enrolled open, or under a guard that is not the enrolled one.
func TestAGuestWithoutItsGuardStandsOpen(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.install(testGuard)
	e := h.enrol()
	h.install(strings.Repeat("8", 64)) // another guard than the enrolled one
	x, err := newExecutor(h.client, &clock{now: time.Unix(1_800_000_000, 0)}, e)
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := e.Guests[0].codec()
	if err != nil {
		t.Fatal(err)
	}
	if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err != nil || s.Closed || !s.NoPermit {
		t.Errorf("%+v, %v", s, err)
	}
}

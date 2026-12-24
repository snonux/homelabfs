package sshexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	const bhyve = " 5000 bhyve -s 0,hostbridge -s 4:0,virtio-blk,/zroot/bhyve/homelabfs-lab/hfs-test0/disk0.img -c 2 -m 2G -AHPw -k /var/db/homelabfs-fence/permit-hfs-test0 hfs-test0\n"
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

// KNOWN GAP (REVIEW-mb5-2.md, N1). An observation does not look at the guest's
// configuration. With the old file put back anyone can start the guest, and
// observe still denies a replacement. Once it checks the enrolled digest, this
// test has to want no proof.
func TestKnownGapAnOpenedConfigurationIsStillProven(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	const conf = "lab/hfs-test0/hfs-test0.conf"
	h.put(conf, strings.Replace(h.get(conf), h.closing(), "", 1))
	if f, err := h.local().Look("hfs-test0"); err != nil || f.Closed {
		t.Fatalf("the configuration is not open: %+v %v", f, err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || !o.positive() {
		t.Errorf("the gap is closed: %+v %v", o, err)
	}
}

// KNOWN GAP (REVIEW-mb5-2.md, N2). A permit that was forgotten is noticed only by
// observe, after the guest was stopped. arm could refuse it while the guest runs.
func TestKnownGapAForgottenPermitIsNoticedAfterTheStop(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.put("root/permit-hfs-test0", "")
	g := h.armed()
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatalf("the gap is closed: %v", err)
	}
	if o, err := h.settled(g); err != nil || o.positive() || !o.Exited {
		t.Errorf("%+v %v", o, err)
	}
}

// KNOWN GAP (REVIEW-mb5-2.md, N3). observe reads the processes first and the
// permit last. A start that comes in between, with a permit that is removed at
// once, is in neither answer. The other order cannot miss it: no permit at first
// means that no later start succeeds.
func TestKnownGapAStartBetweenProcessesAndPermit(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	h.put("root/permit-hfs-test0", "")
	old := h.get("bin/vm")
	h.put("bin/vm", strings.Replace(old, "#!/bin/sh\n", `#!/bin/sh
if [ "$1" = list ]; then
	rm -f "$FAKE/root/permit-hfs-test0"
	echo ' 5000 bhyve -k permit hfs-test0' >"$FAKE/processes"
fi
`, 1))
	if err := os.Chmod(filepath.Join(h.dir, "bin/vm"), 0o755); err != nil { //nolint:gosec // a program
		t.Fatal(err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || !o.positive() {
		t.Errorf("the gap is closed: %+v %v", o, err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.positive() {
		t.Errorf("the start is not seen a moment later: %+v %v", o, err)
	}
}

// Every other permit-like thing in the store's root denies the proof or does not
// matter: a directory, or a file with text in it.
func TestThePermitCountsInEveryForm(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	p := filepath.Join(h.dir, "root/permit-hfs-test0")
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

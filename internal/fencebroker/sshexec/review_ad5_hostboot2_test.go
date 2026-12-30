package sshexec

// Second review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md, "Part 2"): the look at a guest behind a power cut.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// cutHost is one whose power failed: nothing runs, and the enrolment is of the boot before.
func cutHost(t *testing.T) (*host, *Executor, codec.EnrolledTarget) {
	t.Helper()
	h := newHost(t)
	h.install(testGuard)
	x, err := newExecutor(h.client, &clock{now: time.Unix(1_800_000_000, 0)}, h.enrol())
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := x.enrolment.Guests[0].codec()
	if err != nil {
		t.Fatal(err)
	}
	h.put("exit", "1")
	h.put("boot", "fedcba9876543210")
	h.put("vms/hfs-test0", stoppedRow)
	h.remove("vmm/hfs-test0")
	return h, x, target
}

func allClear(s fencebroker.Standing) bool {
	return s.NoPermit && s.Closed && s.NoProcess && s.NoContext
}

// wrap puts code before what the program of that name does.
func (h *host) wrap(name, code string) {
	h.t.Helper()
	path := filepath.Join(h.dir, "bin", name)
	body := "#!/bin/sh\n" + code + "\nexec /usr/bin/" + name + " \"$@\"\n"
	if old, err := os.ReadFile(path); err == nil {
		body = strings.Replace(string(old), "#!/bin/sh\n", "#!/bin/sh\n"+code+"\n", 1)
	}
	writeProgram(h.t, path, body, 0o755)
	if err := os.Chmod(path, 0o755); err != nil { //nolint:gosec // a program
		h.t.Fatal(err)
	}
}

// Every program that the helper calls fails, at each of its calls in turn, while a guest is there that nobody recorded. The look is an error or
// shows the guest, and never says that all is clear.
func TestReviewHostBoot2NoToolThatFailsHidesAGuest(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"vm", "ps", "awk", "grep", "ls", "stat", "sha256", "sysrc", "sysctl", "od", "tr", "zfs"} {
		for at := 1; ; at++ {
			h, x, target := cutHost(t)
			h.put("processes", " 5000 bhyve: hfs-test0 (bhyve)\n")
			h.put("vmm/hfs-test0", "")
			h.put("count", "")
			h.wrap(tool, fmt.Sprintf(`echo x >>"$FAKE/count"
if [ "$(/usr/bin/wc -l <"$FAKE/count")" -eq %d ]; then echo x >"$FAKE/failed"; exit 1; fi`, at))
			s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc))
			if err == nil && allClear(s) || err == nil && s.NoProcess && s.NoContext {
				t.Errorf("%s fails at call %d: %+v", tool, at, s)
			}
			if _, err := os.Stat(filepath.Join(h.dir, "failed")); err != nil {
				if at == 1 {
					t.Errorf("%s is never called", tool)
				}
				break
			}
		}
	}
}

// A start past the guard that is under way during the look: its permit, or its open configuration, is gone again before the processes are read.
func TestReviewHostBoot2AStartWithinTheLook(t *testing.T) {
	const conf = "lab/hfs-test0/hfs-test0.conf"
	for name, c := range map[string]struct {
		open  func(*host)
		close string
	}{
		"permit":        {func(h *host) { h.put("root/permits/permit-hfs-test0", "") }, `rm -f "$FAKE/root/permits/permit-hfs-test0"`},
		"configuration": {func(h *host) { h.put(conf, "uuid=\""+vmUUID+"\"\nmemory=\"2G\"\n") }, `cp "$FAKE/closed" "$FAKE/` + conf + `"`},
	} {
		for _, tool := range []string{"vm", "ps", "ls"} {
			t.Run(name+" at "+tool, func(t *testing.T) {
				t.Parallel()
				h, x, target := cutHost(t)
				h.put("closed", h.get(conf))
				c.open(h)
				if tool == "ls" {
					h.put("vmm/hfs-test1", "") // so that the directory is listed
				}
				h.wrap(tool, c.close+"\necho ' 5000 bhyve -k permit hfs-test0' >\"$FAKE/processes\"")
				if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err == nil && allClear(s) {
					t.Errorf("%+v", s)
				}
				if h.get("processes") == "" {
					t.Error("the start did not happen")
				}
				if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err != nil || s.NoProcess {
					t.Errorf("a moment later: %+v %v", s, err)
				}
			})
		}
	}
}

// The other states of vm-bhyve and forms of a command line, none of them Stopped with nothing.
func TestReviewHostBoot2EveryFormOfAGuestIsThere(t *testing.T) {
	t.Parallel()
	for name, do := range map[string]func(*host){
		"locked":    func(h *host) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Locked (f3)") },
		"suspended": func(h *host) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Suspended") },
		"running":   func(h *host) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Running (5000)") },
		"its loop":  func(h *host) { h.put("processes", " 5000 /bin/sh /usr/local/sbin/vm _run hfs-test0\n") },
		"the boot code": func(h *host) {
			h.put("processes", " 5000 bhyveload -m 2G -e autoboot_delay=3 -d /x/disk0.img hfs-test0\n")
		},
		"a descriptor":   func(h *host) { h.put("processes", " 5000 9: hfs-test0 (9)\n") },
		"only a context": func(h *host) { h.put("vmm/hfs-test0", "") },
	} {
		h, x, target := cutHost(t)
		if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err != nil || !allClear(s) {
			t.Fatalf("a healthy host: %+v %v", s, err)
		}
		do(h)
		if s, err := x.Look(t.Context(), target, x.clock.Now().Add(rpc)); err == nil && allClear(s) {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

//go:build linux

package nodemount

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/guestmount"
)

// As shown by Linux 6.8 for a mount and a bind of the NFS front end; nosuid and
// nodev were added later, by hand.
const recorded = `29 27 0:26 / /var/tmp/m rw,nosuid,nodev,relatime shared:5 - nfs 127.0.0.1:/ rw,vers=3,rsize=65536,wsize=65536,namlen=255,acregmin=1,acregmax=1,acdirmin=1,acdirmax=1,hard,nolock,proto=tcp,port=20490,timeo=600,retrans=2,sec=sys,mountaddr=127.0.0.1,mountvers=3,mountport=20490,mountproto=tcp,lookupcache=pos,local_lock=all,addr=127.0.0.1
31 27 0:26 / /var/tmp/a\040b ro,relatime - nfs 127.0.0.1:/ rw,vers=3,hard,port=20490
`

func TestParseMountinfo(t *testing.T) {
	got, err := parseMountinfo(recorded)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	r := Record{Source: "127.0.0.1:/", Port: 20490}
	m := Manager{opts: guestmount.FixedOptions}
	if err := m.checkOptions(r, got[0]); err != nil {
		t.Fatal(err)
	}
	// Each cache option of the profile is checked in the form the kernel shows
	// (recorded in the NFS6 run, docs/NFS6-result.md).
	for _, o := range []string{"acregmin=1", "acregmax=1", "acdirmin=1", "acdirmax=1", "lookupcache=pos"} {
		name, _, _ := strings.Cut(o, "=")
		for _, other := range []string{"", name + "=60"} {
			bad := got[0]
			bad.SBOptions = slices.DeleteFunc(slices.Clone(bad.SBOptions), func(s string) bool { return s == o })
			if other != "" {
				bad.SBOptions = append(bad.SBOptions, other)
			}
			if m.checkOptions(r, bad) == nil {
				t.Errorf("accepted with %q instead of %s", other, o)
			}
		}
	}
	if got[1].Target != "/var/tmp/a b" || got[1].ID != 31 || got[1].Options[0] != "ro" {
		t.Fatalf("%+v", got[1])
	}
	if !ofExport(got[0], "127.0.0.1:/", 20490) || ofExport(got[0], "127.0.0.1:/", 2049) || ofExport(got[0], "127.0.0.2:/", 20490) {
		t.Fatal("ofExport")
	}
	for _, bad := range []string{"x", "1 2 0:1 / /a rw nfs s rw", "a 2 0:1 / /a rw - nfs s rw"} {
		if _, err := parseMountinfo(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestParseSuperblocks(t *testing.T) {
	got, err := parseSuperblocks(`NV SERVER   PORT DEV          FSID                              FSC
v3 7f000001 500a 0:26         6d6a59f896434833:0                no
v3 fd000000000000000000000000000001   50 0:27         1:0                no
`)
	want := []superblock{{netip.MustParseAddr("127.0.0.1"), 20490}, {netip.MustParseAddr("fd00::1"), 80}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, %v", got, err)
	}
	for _, bad := range []string{"", "other header\n", "NV SERVER PORT DEV FSID FSC\nv3 zz 1 0:1 1:0 no\n", "NV SERVER PORT DEV FSID FSC\nv3\n"} {
		if _, err := parseSuperblocks(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func fakeTask(t *testing.T, proc, pid, tid, ns, root, mountinfo string) {
	t.Helper()
	dir := filepath.Join(proc, pid, "task", tid)
	if err := os.MkdirAll(filepath.Join(dir, "ns"), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"ns/mnt": ns, "root": root} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if mountinfo == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "mountinfo"), []byte(mountinfo), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Threads and chroots can see mounts that the process's first thread does not.
func TestAllMountsReadsEveryTask(t *testing.T) {
	proc := t.TempDir()
	line := func(target string) string { return "1 0 0:1 / " + target + " rw - tmpfs t rw\n" }
	fakeTask(t, proc, "1", "1", "mnt:[1]", "/", line("/one"))
	fakeTask(t, proc, "1", "2", "mnt:[2]", "/", line("/thread"))
	fakeTask(t, proc, "3", "3", "mnt:[1]", "/chroot", line("/chrooted"))
	fakeTask(t, proc, "4", "4", "mnt:[1]", "/", line("/one-again"))
	fakeTask(t, proc, "5", "5", "mnt:[5]", "/", "") // vanished
	if err := os.Mkdir(filepath.Join(proc, "self"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := allMounts(proc)
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, e := range got {
		targets = append(targets, e.Target)
	}
	if want := []string{"/one", "/thread", "/chrooted"}; !reflect.DeepEqual(targets, want) {
		t.Fatalf("%v, want %v", targets, want)
	}
	// A table that cannot be read is not proof of absence.
	fakeTask(t, proc, "6", "6", "mnt:[6]", "/", "garbage\n")
	if _, err := allMounts(proc); err == nil {
		t.Fatal("unreadable namespace ignored")
	}
	if _, err := allMounts(t.TempDir()); err == nil {
		t.Fatal("empty proc accepted")
	}
}

func TestPrepareTarget(t *testing.T) {
	uid := uint32(os.Geteuid())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(dir, "a")
	for range 2 { // made, then found
		if err := prepareTarget(a, uid); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := os.Stat(a); err != nil || st.Mode().Perm() != 0o555 {
		t.Fatalf("%v, %v", st, err)
	}
	if err := prepareTarget(a, uid+1); err == nil {
		t.Fatal("another owner accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(a, link); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, "full")
	if err := os.MkdirAll(filepath.Join(full, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, filepath.Join(link, "x"), full, filepath.Join(dir, "no", "parent")} {
		if err := prepareTarget(bad, uid); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
}

func testProcesses(t *testing.T) processes {
	return processes{dir: t.TempDir(), boottime: boottime}
}

func ends(t *testing.T, c *child) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(20 * time.Second):
		t.Fatal("child did not end")
	}
}

func TestChildResult(t *testing.T) {
	p := testProcesses(t)
	c, err := p.start("k", []string{"/bin/sh", "-c", "echo target is busy >&2; echo $LC_ALL; exit 32"})
	if err != nil {
		t.Fatal(err)
	}
	ends(t, c)
	if c.code != 32 || !c.busy() || !strings.HasSuffix(c.output, "C") || c.finished == 0 {
		t.Fatalf("%+v", c)
	}
	if _, err := p.start("k", []string{"/nonexistent"}); err == nil {
		t.Fatal("no error")
	}
	if c, err := p.adopt("k"); c != nil || err != nil {
		t.Fatalf("adopted %v, %v", c, err)
	}
}

// 6d5, N9 of batch review 8: both texts of umount for EBUSY count, that of a child
// from before "-i" too, whose exit status the driver that adopted it never learns.
func TestBusyTexts(t *testing.T) {
	for _, output := range []string{busyText, "umount.nfs: /x: device is busy"} {
		if !(&child{output: output}).busy() || !(&child{known: true, code: 32, output: output}).busy() {
			t.Errorf("%q is not busy", output)
		}
		if (&child{known: true, output: output}).busy() {
			t.Errorf("%q after exit status 0 is busy", output)
		}
	}
	if (&child{known: true, code: 32, output: "umount: /x: not mounted."}).busy() || (&child{}).busy() {
		t.Error("another failure is busy")
	}
}

const (
	childHelper = "HFS_NODEMOUNT_CHILD_HELPER"
	helperGate  = "gate"
)

// TestChildSurvivesTheDriver ends a real driver process with SIGKILL to its
// whole process group while its child runs: the child goes on, a new process
// finds it by the lock, cannot double it, and learns when it ends.
func TestChildSurvivesTheDriver(t *testing.T) {
	if dir := os.Getenv(childHelper); dir != "" {
		p := processes{dir: dir, boottime: boottime}
		// The child ends when the gate appears; a grandchild must count too.
		if _, err := p.start("k", []string{"/bin/sh", "-c",
			"echo started; (while [ ! -e " + dir + "/" + helperGate + " ]; do sleep 0.05; done; echo ended)"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	p := testProcesses(t)
	open := func() { _ = os.WriteFile(filepath.Join(p.dir, helperGate), nil, 0o600) }
	t.Cleanup(open)
	driver := exec.Command(os.Args[0], "-test.run=^TestChildSurvivesTheDriver$")
	driver.Env = append(os.Environ(), childHelper+"="+p.dir)
	driver.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := driver.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(p.dir, "ready")); err == nil {
			break
		}
		if i == 1000 {
			t.Fatal("the driver did not start its child")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(-driver.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = driver.Wait()
	c, err := p.adopt("k")
	if err != nil || c == nil {
		t.Fatalf("adopt: %v, %v", c, err)
	}
	if _, err := p.start("k", []string{"/bin/true"}); !errors.Is(err, errRunning) {
		t.Fatalf("doubled: %v", err)
	}
	if c.ended() {
		t.Fatal("ended early")
	}
	open()
	ends(t, c)
	if c.known || c.output != "started\nended" {
		t.Fatalf("%+v", c)
	}
}

// A caller that gives up leaves the child alone.
func TestDeadlineDoesNotKillTheChild(t *testing.T) {
	k := newKernel(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	script := filepath.Join(dir, "umount")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 1\necho \"$#:$*\" >> "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{fakeKernel: k, dir: filepath.Join(dir, "state")}
	if err := os.Mkdir(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.open()
	r.stage(1)
	r.m.c.Umount, r.m.run = script, processes{dir: r.dir, boottime: r.m.sys.boottime}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := r.m.Unmount(ctx, stagePath, stageID(1))
	wantReason(t, err, CodeDeadline, "umount-running")
	ends(t, r.m.entries[stagePath].child)
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != "2:-i "+stagePath+"\n" {
		t.Fatalf("%q, %v", raw, err)
	}
}

func TestPlacement(t *testing.T) {
	err := checkPlacement()
	if os.Getenv(childHelper) != "" {
		if err == nil || !strings.HasPrefix(err.Error(), "not in the guest's") {
			t.Fatalf("a private namespace: %v", err)
		}
		return
	}
	if err != nil {
		t.Skipf("needs root in the root namespaces: %v", err)
	}
	for _, flag := range []uintptr{syscall.CLONE_NEWNS, syscall.CLONE_NEWNET, syscall.CLONE_NEWPID | syscall.CLONE_NEWNS} {
		c := exec.Command(os.Args[0], "-test.run=^TestPlacement$")
		c.Env = append(os.Environ(), childHelper+"=1")
		c.SysProcAttr = &syscall.SysProcAttr{Cloneflags: flag}
		out, err := c.CombinedOutput()
		if errors.Is(err, syscall.EPERM) {
			t.Skip("no right to make namespaces")
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
}

// CheckGuestOptions is the Manager's own rule for a writable stage.
func TestCheckGuestOptionsAgreesWithTheManager(t *testing.T) {
	all, err := parseMountinfo(recorded)
	if err != nil {
		t.Fatal(err)
	}
	here, m := all[0], Manager{opts: guestmount.FixedOptions}
	agree := func(port uint16, e mountEntry, want bool) {
		t.Helper()
		manager := m.checkOptions(Record{Source: "127.0.0.1:/", Port: port}, e) == nil
		if guest := guestmount.CheckGuestOptions(port, e.Options, e.SBOptions) == nil; guest != want || manager != want {
			t.Errorf("accepted: manager %v, CheckGuestOptions %v, want %v: %v", manager, guest, want, e)
		}
	}
	agree(20490, here, true)
	agree(20491, here, false)
	for i := range here.SBOptions {
		o := here.SBOptions[i]
		bad := here
		bad.SBOptions = slices.Delete(slices.Clone(here.SBOptions), i, i+1)
		name, _, _ := strings.Cut(o, "=")
		judged := !slices.Contains([]string{"rsize", "wsize", "namlen", "sec", "mountaddr", "mountvers", "local_lock", "addr"}, name)
		agree(20490, bad, !judged)
	}
	for _, o := range guestmount.Unwanted {
		bad := here
		bad.SBOptions = append(slices.Clone(here.SBOptions), o)
		agree(20490, bad, false)
	}
}

package smokeadapter

// Attacks of the review of slice A2 (REVIEW-cw3-a2.md). A name that ends in Today holds
// a finding as it is now and is to be turned round with its fix.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// ask runs the lab like lab.run, but no other test can start a program while the fake
// ssh is open for writing ("text file busy").
func (l *lab) ask(t *testing.T) (labrunner.SmokeReceipt, error) {
	t.Helper()
	syscall.ForkLock.RLock()
	l.write(t)
	syscall.ForkLock.RUnlock()
	return l.adapter.handle(within(t, time.Minute), l.req)
}

// twoVolumes adds a second volume on machines of its own. The fake ssh takes every
// machine but r0 for a host, so the second guest r1 is seen as FreeBSD and refused.
func twoVolumes(t *testing.T) *lab {
	t.Helper()
	l := newLab(t, "preflight")
	p := &l.req.Plan
	v := p.Live.Volumes[0]
	v.ID, v.Guest, v.Owner = "hfs-smoke-run-f1", "r1", "f1"
	v.GuestSSH.Address, v.GuestSSH.HostKeyAlias = "192.0.2.11", "r1"
	v.HostSSH.Address, v.HostSSH.HostKeyAlias = "192.0.2.21", "f1"
	p.Live.Volumes = append(p.Live.Volumes, v)
	p.Targets = append(p.Targets, p.Targets[0])
	l.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(1)+"\nr1 "+hostKey(2)+"\nf1 "+hostKey(3)+"\n")
	l.pin(t, "deployment", fmt.Sprintf(`{"schema":"hfs-smoke-authorization-v1","run_id":"run","candidate_sha256":%q,"machines":[
		{"guest":"r0","guest_address":"192.0.2.10","owner":"f0","owner_address":"192.0.2.20"},
		{"guest":"r1","guest_address":"192.0.2.11","owner":"f1","owner_address":"192.0.2.21"}]}`, digest("the binary")))
	return l
}

// C1: the second volume's machines were never asked for versions or headroom, but the
// receipt calls both proven, because the first volume's were seen.
func TestUnseenVolumeCountsAsProvenToday(t *testing.T) {
	l := twoVolumes(t)
	r, err := l.ask(t)
	if err != nil || r.Success {
		t.Fatalf("%+v, %v", r, err)
	}
	if !strings.Contains(r.Message, "pinned-ssh (r1:") {
		t.Fatalf("the second guest was not refused: %q", r.Message)
	}
	for _, check := range []string{"versions", "headroom"} {
		if strings.Contains(string(r.Evidence[check]), `"f1"`) {
			t.Fatalf("%s was seen on f1: %s", check, r.Evidence[check])
		}
		if !slices.Contains(r.Checks, check) {
			t.Errorf("fixed: %s is no longer proven by one volume of two; turn this test round", check)
		}
	}
}

// C2: only preflight reads the authorization. L01 contacts both machines and starts the
// daemon's binary without one.
func TestL01NeedsNoAuthorizationToday(t *testing.T) {
	l := newLab(t, "L01")
	l.pin(t, "deployment", "no")
	l.adapter.stage1 = func(labrunner.Plan) error { return errors.New("not passed") }
	if _, err := l.ask(t); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(l.calls(t), func(c string) bool { return strings.HasPrefix(c, "host "+daemonBinary) }) {
		t.Error("fixed: L01 did not reach the owner; turn this test round")
	}
}

// N1: the record names a machine by name and address only. With another port, user or
// host key it is still "the same machine".
func TestAuthorizationIgnoresTheRestOfTheEndpointToday(t *testing.T) {
	for name, change := range map[string]func(*lab){
		"port":     func(l *lab) { l.req.Plan.Live.Volumes[0].HostSSH.Port = 2022 },
		"user":     func(l *lab) { l.req.Plan.Live.Volumes[0].HostSSH.User = "root" },
		"host key": func(l *lab) { l.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(9)+"\n") },
	} {
		l := newLab(t, "preflight")
		change(l)
		if r, err := l.ask(t); err != nil || !slices.Contains(r.Checks, "deployment-authorized") {
			t.Errorf("fixed: another %s is refused (%q, %v); turn this test round", name, r.Message, err)
		}
	}
}

// N2: names inside "machines" are not held to be exact: the last spelling wins, so a
// reader sees another machine than the adapter.
func TestAuthorizationNamesAMachineTwiceToday(t *testing.T) {
	l := newLab(t, "preflight")
	raw, err := l.req.Plan.ReadArtifact("deployment", 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	l.pin(t, "deployment", strings.Replace(string(raw), `{"guest":"r0"`, `{"guest":"r9","Guest":"r0"`, 1))
	if r, err := l.ask(t); err != nil || !slices.Contains(r.Checks, "deployment-authorized") {
		t.Errorf("fixed: refused (%q, %v); turn this test round", r.Message, err)
	}
}

func TestAuthorizationOddRecords(t *testing.T) {
	good := newLab(t, "preflight")
	raw, err := good.req.Plan.ReadArtifact("deployment", 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for name, record := range map[string]string{
		"empty": "", "null": "null", "list": "[" + s + "]", "two": s + s, "trailing word": s + " x", "bom": "\ufeff" + s,
		"no machines":      s[:strings.Index(s, `"machines"`)] + `"machines":[]}`,
		"null machines":    s[:strings.Index(s, `"machines"`)] + `"machines":null}`,
		"upper-case hash":  strings.Replace(s, digest("the binary"), strings.ToUpper(digest("the binary")), 1),
		"swapped machines": strings.NewReplacer("192.0.2.10", "192.0.2.20", "192.0.2.20", "192.0.2.10").Replace(s),
		"field in machine": strings.Replace(s, `{"guest":`, `{"port":22,"guest":`, 1),
		"too long":         s + strings.Repeat(" ", 64<<10),
	} {
		l := newLab(t, "preflight")
		l.pin(t, "deployment", record)
		r, err := l.ask(t)
		if err != nil || slices.Contains(r.Checks, "deployment-authorized") || len(l.calls(t)) != 0 {
			t.Errorf("%s: %q, %q, %v", name, r.Checks, l.calls(t), err)
		}
	}
}

// Whatever single answer is odd, its check is not proven and there is a receipt.
func TestOddOutputProvesNothing(t *testing.T) {
	const memory, disk = "host sysctl -n hw.pagesize vm.stats.vm.v_free_count", "host df -Pk /var/run"
	const mounts, packages = "guest cat /proc/self/mountinfo", "guest " + packageQuery
	const head = "Filesystem 1024-blocks Used Available Capacity Mounted on\n"
	for name, tc := range map[string]struct {
		operation, command, out, check string
	}{
		"memory in hex":          {"preflight", memory, "0x1000\n1048576\n", "headroom"},
		"memory with names":      {"preflight", memory, "hw.pagesize: 4096\nvm.stats.vm.v_free_count: 1048576\n", "headroom"},
		"memory values swapped":  {"preflight", memory, "1048577\n4096\n", "headroom"},
		"memory with a plus":     {"preflight", memory, "4096\n+1048576\n", "headroom"},
		"memory with separators": {"preflight", memory, "4_096\n1_048_576\n", "headroom"},
		"memory CRLF":            {"preflight", memory, "4096\r\n1048576\r\n", "headroom"},
		"memory and a banner":    {"preflight", memory, "Welcome\n4096\n1048576\n", "headroom"},
		"memory full width":      {"preflight", memory, "４０９６\n1048576\n", "headroom"},
		"disk wrapped":           {"preflight", disk, head + "a/very/long/dataset/name\n 9999999 1 1048576 1% /var\n", "headroom"},
		"disk with a space":      {"preflight", disk, head + "z a 9999999 1 1048576 1% /var\n", "headroom"},
		"disk mounted on spaces": {"preflight", disk, head + "z 9999999 1 1048576 1% /a b\n", "headroom"},
		"disk human":             {"preflight", disk, head + "z 9G 1G 8G 1% /var\n", "headroom"},
		"disk with inodes":       {"preflight", disk, head + "z 9999999 1 1048576 1% 5 9 1% /var\n", "headroom"},
		"disk without header":    {"preflight", disk, "z 9999999 1 1048576 1% /var\n", "headroom"},
		"disk only header":       {"preflight", disk, head, "headroom"},
		"disk empty":             {"preflight", disk, "", "headroom"},
		"disk a dash":            {"preflight", disk, head + "z - - - - /var\n", "headroom"},
		"packages with a banner": {"preflight", packages, "Welcome\nb-0:1-1.x\na-0:1-1.x\n", "versions"},
		"packages CRLF":          {"preflight", packages, "b-0:1-1.x\r\na-0:1-1.x\r\n", "versions"},
		"packages one twice":     {"preflight", packages, "b-0:1-1.x\na-0:1-1.x\na-0:1-1.x\n", "versions"},
		"packages one missing":   {"preflight", packages, "b-0:1-1.x\n", "versions"},
		"packages empty line":    {"preflight", packages, "b-0:1-1.x\na-0:1-1.x\n\n", "versions"},
		"packages only a break":  {"preflight", packages, "\n", "versions"},
		"kernel with a space":    {"preflight", "guest uname -r", "5.14.0-test \n", "versions"},
		"kernel with a NUL":      {"preflight", "guest uname -r", "5.14.0-test\x00\n", "versions"},
		"system with a banner":   {"preflight", "guest uname -s", "Welcome\nLinux\n", "pinned-ssh"},
		"mounts cut":             {"preflight", mounts, strings.TrimSuffix(otherLine, "\n"), "health-before"},
		"mount at an escape":     {"L01", mounts, otherLine + strings.Replace(nfsLine(t), labMount, labMount+`\040`, 1), "nfs-mount-options"},
		"mount below":            {"L01", mounts, otherLine + strings.Replace(nfsLine(t), labMount, labMount+"/x", 1), "nfs-mount-options"},
		"mount deleted":          {"L01", mounts, otherLine + strings.Replace(nfsLine(t), labMount, labMount+"//deleted", 1), "nfs-mount-options"},
		"mount without source":   {"L01", mounts, otherLine + "40 22 0:52 / " + labMount + " rw - nfs\n", "nfs-mount-options"},
		"mount table CRLF":       {"L01", mounts, strings.ReplaceAll(otherLine+nfsLine(t), "\n", "\r\n"), "nfs-mount-options"},
		"mount odd line behind":  {"L01", mounts, otherLine + nfsLine(t) + "x\n", "nfs-mount-options"},
	} {
		l := newLab(t, tc.operation)
		if _, ok := l.answers[tc.command]; !ok {
			t.Fatalf("%s: no such command", name)
		}
		l.answers[tc.command] = answer{out: tc.out}
		r, err := l.ask(t)
		if err != nil || !r.Terminal || r.Success || slices.Contains(r.Checks, tc.check) {
			t.Errorf("%s: checks %q, message %q, %v", name, r.Checks, r.Message, err)
		}
	}
}

// N3: the table has the one good mount, but a later mount on its parent directory hides
// it: the guest path leads elsewhere. Only the probe would notice.
func TestHiddenMountPassesTheTableCheckToday(t *testing.T) {
	l := newLab(t, "L01")
	l.answers["guest cat /proc/self/mountinfo"] = answer{out: otherLine + nfsLine(t) + "41 22 0:60 / " + filepath.Dir(labMount) + " rw - tmpfs tmpfs rw\n"}
	if r, err := l.ask(t); err != nil || !slices.Contains(r.Checks, "nfs-mount-options") {
		t.Errorf("fixed: a hidden mount is refused (%q, %v); turn this test round", r.Message, err)
	}
}

// N4: a field that the daemon did not name counts as a good one.
func TestSilentDaemonIsReadyToday(t *testing.T) {
	l := newLab(t, "L01")
	l.answers["host "+daemonBinary+" nfs-status --config "+labConfig] = answer{out: `{"enabled":true,"listen":"172.31.254.1:32049","epoch":1,"serving":true}` + "\n"}
	l.answers["host "+daemonBinary+" status --config "+labConfig] = answer{out: `{"node_id":"n","volumes":[{"volume_id":"v","generation":"g","state":"BLOCKED","State":"SERVING"}]}` + "\n"}
	if r, err := l.ask(t); err != nil || !slices.Contains(r.Checks, "owner-ready") {
		t.Errorf("fixed: %q, %v; turn this test round", r.Message, err)
	}
}

// N5: a line of any length from a machine goes into the receipt, which must fit the
// driver's evidence limit: beyond it a known failure becomes an uncertain one.
func TestReceiptGrowsWithTheOutputToday(t *testing.T) {
	l := newLab(t, "L01")
	l.answers["guest cat /proc/self/mountinfo"] = answer{out: strings.Repeat("\x01", 200<<10) + "\n"}
	r, err := l.ask(t)
	if err != nil || r.Success {
		t.Fatalf("%+v, %v", r, err)
	}
	if len(r.Message) < 512<<10 {
		t.Errorf("fixed: the message has only %d bytes; turn this test round", len(r.Message))
	}
}

// An uncertain end behind a known failure in one joined error must not be lost.
func TestUncertainBehindARefusalToday(t *testing.T) {
	if isUncertain(errors.Join(refused("known"), uncertain("unknown"))) {
		t.Error("fixed: turn this test round")
	}
	if !isUncertain(errors.Join(uncertain("unknown"), refused("known"))) {
		t.Error("the first of two errors is lost")
	}
}

// Every read, whatever status it has: 0, 1, 2 and 127 give a receipt, all others none,
// and only 0 can prove the check.
func TestEveryStatusOfARead(t *testing.T) {
	l := newLab(t, "preflight")
	const command = "guest uname -r"
	for _, exit := range []int{0, 1, 2, 3, 64, 97, 125, 126, 127, 129, 137, 141, 143, 254} {
		l.answers[command] = answer{out: "5.14.0-test\n", exit: exit}
		r, err := l.ask(t)
		known := slices.Contains([]int{0, 1, 2, 127}, exit)
		if known != (err == nil) || !known && !isUncertain(err) || slices.Contains(r.Checks, "versions") != (exit == 0) {
			t.Errorf("status %d: %q, %v", exit, r.Checks, err)
		}
	}
}

// Nothing of a request reaches a shell but the checked volume ID.
func TestReadsCarryNoPlanText(t *testing.T) {
	for _, operation := range []string{"preflight", "L01"} {
		l := newLab(t, operation)
		p := &l.req.Plan
		p.Targets[0].Kernel, p.Targets[0].Packages = "$(MARK)", "`MARK`"
		p.Live.Volumes[0].NFSServer, p.Live.Volumes[0].GuestMount = "MARK;", "/MARK'"
		for i := range p.Artifacts {
			if p.Artifacts[i].ID == "candidate" {
				p.Artifacts[i].Version = "MARK"
			}
		}
		if _, err := l.ask(t); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(l.log)
		if err != nil || strings.Contains(string(raw), "MARK") {
			t.Errorf("%s: %q, %v", operation, raw, err)
		}
	}
}

// C3: what the daemon itself prints, shortened from a run of the built binary. The
// generation in "volumes" is new at every start; the volume's own, which inspect names,
// is the one in "source_position". So a daemon that is in order is refused.
func TestRealDaemonIsNeverReadyToday(t *testing.T) {
	const node, volume = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	const history, serving = "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
	l := newLab(t, "L01")
	l.answers["host "+daemonBinary+" status --config "+labConfig] = answer{out: fmt.Sprintf(`{"node_id":%q,"volumes":[{"volume_id":%q,"generation":%q,"state":"SERVING","wait_reason":"","normal_publication":false,"source_position":{"volume":%q,"generation":%q,"configuration":"c","epoch":1,"sequence":2},"backing_slots":0,"sync_position":null,"async_position":null}],"enabled_faults":[],"test_hooks_enabled":false}`,
		node, volume, serving, volume, history) + "\n"}
	l.answers["host "+daemonBinary+" inspect --config "+labConfig] = answer{out: fmt.Sprintf(`{"format_version":1,"profile":"p","node_id":%q,"volume_id":%q,"generation":%q}`, node, volume, history) + "\n"}
	r, err := l.ask(t)
	if err != nil || slices.Contains(r.Checks, "owner-ready") || !strings.Contains(r.Message, "name different volumes") {
		t.Errorf("fixed: %q, %q, %v; turn this test round", r.Checks, r.Message, err)
	}
}

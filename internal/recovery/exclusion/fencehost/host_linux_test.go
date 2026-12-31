package fencehost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fencebroker/handin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

// TestMain is a QEMU that only pretends, if the script of the tests starts it.
func TestMain(m *testing.M) {
	if dir := os.Getenv("FENCEHOST_PRETEND"); dir != "" {
		pretend(dir)
		return
	}
	os.Exit(m.Run())
}

// pretend answers on the socket of its arguments. What it does at the power button stands in the file "mode" of dir.
func pretend(dir string) {
	var socket string
	for _, a := range os.Args {
		if s, ok := strings.CutPrefix(a, "unix:"); ok {
			socket, _, _ = strings.Cut(s, ",")
		}
	}
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(dir+"/up", nil, 0o600); err != nil {
		panic(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			panic(err)
		}
		mode, _ := os.ReadFile(dir + "/mode")
		if string(mode) == "silent" {
			continue
		}
		_, _ = fmt.Fprintln(c, `{"QMP": {"version": {}, "capabilities": []}}`)
		for s := bufio.NewScanner(c); s.Scan(); {
			_, _ = fmt.Fprintln(c, `{"timestamp": {}, "event": "RTC_CHANGE"}`)
			_, _ = fmt.Fprintln(c, `{"return": {}}`)
			if strings.Contains(s.Text(), "system_powerdown") {
				f, _ := os.OpenFile(dir+"/pressed", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
				_, _ = f.WriteString("x")
				_ = f.Close()
				if string(mode) != "deaf" {
					os.Exit(0)
				}
			}
		}
		_ = c.Close()
	}
}

// ahead is the clock of this machine, but a wait is short and counts in full.
type ahead struct {
	mu sync.Mutex
	by time.Duration
}

func (c *ahead) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return time.Now().Add(c.by) }

func (c *ahead) Sleep(ctx context.Context, d time.Duration) error {
	time.Sleep(10 * time.Millisecond)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.by += d
	return ctx.Err()
}

func id(n byte) record.UUID { return record.UUID{0xf0, n, 6: 0x40, 8: 0x80, 15: n} }

type rig struct {
	*Host
	t     *testing.T
	vms   string
	nodes []record.UUID
	stops byte
}

var volume = id(9)

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, vms: t.TempDir(), nodes: []record.UUID{id(1), id(2), id(3)}}
	script := filepath.Join(t.TempDir(), "vm.sh")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	text := `#!/bin/sh
d=$HFS_VMS/$2
rm -f $d/up
[ ! -e $d/other ] || HFS_VM_ARGS=$(cat $d/other)
FENCEHOST_PRETEND=$d setsid ` + self + ` -drive file=$d/root.qcow2,if=virtio $HFS_VM_ARGS </dev/null >/dev/null 2>&1 &
echo $! >$d/vm.pid
until [ -e $d/up ]; do sleep 0.01; done
`
	if err := os.WriteFile(script, []byte(text), 0o700); err != nil { //nolint:gosec // it is run
		t.Fatal(err)
	}
	var members []Member
	var names []string
	for i, n := range r.nodes {
		vm := fmt.Sprintf("n%d", i)
		if err := errors.Join(os.Mkdir(filepath.Join(r.vms, vm), 0o700), os.WriteFile(filepath.Join(r.vms, vm, "seeded"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		names = append(names, vm)
		members = append(members, Member{Node: n, Roles: []fencebroker.Role{{Kind: fencebroker.RoleReplica, Subject: volume}}})
	}
	r.Host, err = New(Config{Dir: t.TempDir(), VMs: r.vms, Script: script, Names: names, Clock: &ahead{}, Call: 300 * time.Millisecond, Say: t.Logf, Open: filestore.OpenCopiedUnprivileged})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, g := range r.guests {
			pids, _ := g.processes()
			for _, p := range pids {
				_ = unix.Kill(p, unix.SIGKILL)
			}
		}
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	for m := range r.nodes {
		r.start(m)
	}
	if err := errors.Join(r.Enrol(id(8), members...), r.Plan(id(20), id(21), record.Hash{0x99})); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) start(node int) codec.Target {
	r.t.Helper()
	g, err := r.Start(r.t.Context(), r.guests[node].name)
	if err != nil {
		r.t.Fatal(err)
	}
	return g
}

func (r *rig) target(node int) codec.Target {
	r.t.Helper()
	g, err := r.Target(r.guests[node].name)
	if err != nil {
		r.t.Fatal(err)
	}
	return g
}

func (r *rig) file(node int, name, text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.vms, fmt.Sprintf("n%d", node), name), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// pressed counts the presses of the power button.
func (r *rig) pressed(node int) int {
	raw, _ := os.ReadFile(filepath.Join(r.vms, fmt.Sprintf("n%d", node), "pressed"))
	return len(raw)
}

// request is a stop of a launch, each with a nonce and a paper of its own.
func (r *rig) request(t codec.Target, approved bool) codec.Request {
	r.stops++
	paper := []byte{r.stops}
	if approved {
		r.Approve(paper, Approval{Run: id(20), Attempt: id(21), Target: t})
	}
	old := record.Authority{Volume: volume, Generation: id(40), Configuration: id(41), Epoch: 1, CoordinatorTerm: 1, Owner: id(1), Partner: id(2), Members: r.nodes, OwnerIncarnation: id(30), PartnerIncarnation: id(31)}
	next := old
	next.Epoch, next.CoordinatorTerm, next.Generation, next.Owner, next.OwnerIncarnation = 2, 2, id(42), id(3), id(32)
	return codec.Request{Form: codec.Form1, Run: id(20), PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(r.Allowlist()), Recovery: id(21), Target: t,
		Form1:              codec.Form1Binding{PlanSHA256: record.Hash{0x99}, Predecessors: []record.Authority{old}, Successors: []record.Authority{next}},
		ServingGenerations: []record.UUID{id(7)}, Nonce: record.Hash{5, r.stops}, Authorization: record.Artifact{Kind: 6, ID: id(100 + r.stops), Length: 1, SHA256: sha256.Sum256(paper)}}
}

func (r *rig) submit(q codec.Request) (exclusion.Result, error) {
	r.t.Helper()
	raw, err := codec.EncodeRequest(q)
	if err != nil {
		r.t.Fatal(err)
	}
	return r.Client().Submit(r.t.Context(), raw)
}

// proven requires that q is proven, and gives the signed proof.
func (r *rig) proven(q codec.Request) codec.SignedAttestation {
	r.t.Helper()
	res, err := r.submit(q)
	if err != nil || res.Unknown {
		r.t.Fatalf("no proof: %+v %v", res, err)
	}
	allow, err := codec.DecodeAllowlist(r.Allowlist())
	if err != nil {
		r.t.Fatal(err)
	}
	a, err := codec.OpenAttestation(res.Attestation, ed25519.PublicKey(allow.AttestationKey[:]))
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.Client().Current(r.t.Context(), q.Target.VM, q.Target.Launch, a.Body.Guard); err != nil {
		r.t.Error(err)
	}
	return a
}

func (r *rig) recorded(t codec.Target) error {
	r.stops++
	_, err := r.Client().RecordedStop(r.t.Context(), codec.StopQuestion{Run: id(20), Attempt: id(21), Promise: record.Hash{8}, Target: t, Nonce: record.Hash{6, r.stops}})
	return err
}

func (r *rig) kill(node int) {
	r.t.Helper()
	g := r.guests[node]
	if err := unix.Kill(g.pid, unix.SIGKILL); err != nil {
		r.t.Fatal(err)
	}
	<-g.over
}

func TestStopOfALivingVM(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.target(0)
	if err := r.recorded(a); !errors.Is(err, exclusion.ErrNotStopped) {
		t.Fatal("before the stop:", err)
	}
	p := r.proven(r.request(a, true))
	if pids, err := r.guests[0].processes(); err != nil || len(pids) != 0 {
		t.Error("it runs on:", pids, err)
	}
	if p.Body.Observation != (codec.Observation{Exit: 1, NoDomain: 1, NoReplacement: 1}) || r.pressed(0) != 1 || r.pressed(1)+r.pressed(2) != 0 {
		t.Error(p.Body.Observation, r.pressed(0), r.pressed(1), r.pressed(2))
	}
	if err := r.Restart(); err != nil {
		t.Fatal(err)
	}
	if err := r.recorded(a); err != nil {
		t.Error("after the broker started again:", err)
	}
	next := r.start(0) // under a grant
	if next.Launch.Launch == a.Launch.Launch || next.Launch.Incarnation == a.Launch.Incarnation || next.VM != a.VM {
		t.Error("the next launch is", next, "after", a)
	}
	if err := r.recorded(a); err != nil {
		t.Error("the old launch, while the next one runs:", err)
	}
	if err := r.recorded(next); !errors.Is(err, exclusion.ErrNotStopped) {
		t.Error("the next launch:", err)
	}
}

func TestStopOfAVMThatDied(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.kill(0)
	died := r.cfg.Clock.Now()
	p := r.proven(r.request(r.target(0), true))
	if s := time.Unix(p.Body.Stopped.Seconds, int64(p.Body.Stopped.Nanoseconds)); s.After(died) || s.Before(died.Add(-time.Minute)) {
		t.Error("it died before", died, "and the proof says", s)
	}
	if r.pressed(0) != 0 {
		t.Error("a dead VM got a stop")
	}
}

func TestNoProofOnceALaterLaunchRan(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.target(0)
	r.kill(0)
	r.start(0)
	if res, err := r.submit(r.request(a, true)); err == nil {
		t.Error("a launch before the present one:", res)
	}
	if err := r.recorded(a); !errors.Is(err, exclusion.ErrNotStopped) {
		t.Error(err)
	}
	if r.pressed(0) != 0 {
		t.Error("the later launch got the stop")
	}
}

func TestAVMThatDoesNotFollow(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"deaf", "silent"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.file(0, "mode", mode)
			q := r.request(r.target(0), true)
			res, err := r.submit(q)
			if err != nil || !res.Unknown || len(res.Attestation) != 0 {
				t.Fatal(res, err)
			}
			if pids, _ := r.guests[0].processes(); len(pids) != 1 {
				t.Error("it was ended by force:", pids)
			}
			if err := r.recorded(q.Target); !errors.Is(err, exclusion.ErrNotStopped) {
				t.Error(err)
			}
			r.kill(0) // as a person does; then another request can prove it
			r.proven(r.request(q.Target, true))
		})
	}
}

// byBoot asks the broker for the end of a launch and takes a restart of the host for one too.
func (r *rig) byBoot(t codec.Target) (codec.RecordedStop, error) {
	r.t.Helper()
	r.stops++
	raw, err := r.Client().RecordedStop(r.t.Context(), codec.StopQuestion{Run: id(20), Attempt: id(21), Promise: record.Hash{8}, Target: t, Nonce: record.Hash{6, r.stops}, HostBoot: true})
	if err != nil {
		return codec.RecordedStop{}, err
	}
	allow, err := codec.DecodeAllowlist(r.Allowlist())
	if err != nil {
		r.t.Fatal(err)
	}
	return codec.OpenRecordedStop(raw, ed25519.PublicKey(allow.AttestationKey[:]))
}

// The host loses its power under three VMs. No stop of them can be proven any more, but the restart of the host proves their end. What was
// started behind it runs. A second cut proves the end of that too.
func TestPowerCutOfTheHost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := []codec.Target{r.target(0), r.target(1), r.target(2)}
	for _, a := range first {
		if s, err := r.byBoot(a); !errors.Is(err, exclusion.ErrNotStopped) {
			t.Fatal("a VM that runs is over:", s, err)
		}
	}
	if err := r.PowerCut(); err != nil {
		t.Fatal(err)
	}
	for m, g := range r.guests {
		if pids, err := g.processes(); err != nil || len(pids) != 0 || r.pressed(m) != 0 {
			t.Fatal(g.name, pids, err, r.pressed(m))
		}
	}
	if res, err := r.submit(r.request(first[0], true)); err == nil && !res.Unknown {
		t.Error("a stop that nobody saw is proven:", res)
	}
	next := r.start(1) // without a grant, as nothing was fenced
	for _, a := range first[1:] {
		if err := r.recorded(a); !errors.Is(err, exclusion.ErrNotStopped) {
			t.Error("without the word of the host's boot:", err)
		}
		if s, err := r.byBoot(a); err != nil || s.Succession == (codec.Succession{}) {
			t.Error(s, err)
		}
	}
	if s, err := r.byBoot(next); !errors.Is(err, exclusion.ErrNotStopped) {
		t.Error("a VM that runs behind the cut is over:", s, err)
	}
	if err := r.PowerCut(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.byBoot(next); err != nil {
		t.Error("behind the second cut:", err)
	}
}

// Somebody starts the disk of the stopped VM again, round the guard.
func TestNoProofBesideAnotherProcess(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.kill(0)
	c := exec.CommandContext(t.Context(), "sh", "-c", "sleep 1000; :", "file="+r.guests[0].disk()+",if=virtio") //nolint:gosec // a name of this test
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	res, err := r.submit(r.request(r.target(0), true))
	if err != nil || !res.Unknown {
		t.Fatal(res, err)
	}
	if _, err := r.Start(t.Context(), r.guests[0].name); err == nil {
		t.Error("started beside it")
	}
}

func TestOnlyAnApprovedStop(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.target(0)
	if _, err := r.submit(r.request(a, false)); err == nil {
		t.Error("without a paper")
	}
	q := r.request(a, true)
	for what, change := range map[string]func(*codec.Request){
		"another VM":     func(q *codec.Request) { q.Target = r.target(1) },
		"another launch": func(q *codec.Request) { q.Target.Launch.Launch = id(77) },
	} {
		other := q
		change(&other)
		if _, err := r.submit(other); err == nil {
			t.Error("the paper of A's launch for", what)
		}
	}
	r.file(0, "mode", "deaf")
	if res, err := r.submit(q); err != nil || !res.Unknown {
		t.Fatal(res, err)
	}
	pressed := r.pressed(0)
	again := q
	again.Nonce = record.Hash{7}
	if _, err := r.submit(again); err == nil {
		t.Error("one paper for two requests")
	}
	if pressed != fencebroker.Attempts && pressed != 1 || r.pressed(0) != pressed || r.pressed(1) != 0 {
		t.Error("pressed", pressed, r.pressed(0), r.pressed(1))
	}
}

// The process has to carry the very launch that was drawn for it.
func TestStartOfAnotherLaunchIsNotTaken(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.kill(1)
	r.file(1, "other", strings.Replace(r.guests[1].arguments(), ",serial=", ",serial=0", 1))
	if g, err := r.Start(t.Context(), r.guests[1].name); err == nil {
		t.Error("taken for", g)
	}
	if res, err := r.submit(r.request(r.target(1), true)); err == nil && !res.Unknown {
		t.Error("a launch that nobody watched was proven")
	}
}

// TestRealVM is the same with a FreeBSD VM of tools/cloud/vm.sh, which must be off: HFS_FENCE_VM names it. About 5 minutes without KVM.
// The guest that was fenced learns its next launch by itself, at its boot.
func TestRealVM(t *testing.T) {
	name := os.Getenv("HFS_FENCE_VM")
	if name == "" {
		t.Skip("HFS_FENCE_VM names no VM")
	}
	vms := os.Getenv("HFS_VMS")
	if vms == "" {
		vms = filepath.Join(os.Getenv("HOME"), "hfs-vms")
	}
	h, err := New(Config{Dir: t.TempDir(), VMs: vms, Script: "../../../../tools/cloud/vm.sh", Names: []string{name}, Say: t.Logf, Open: filestore.OpenCopiedUnprivileged})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{Host: h, t: t, vms: vms, nodes: []record.UUID{id(1), id(2), id(3)}}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	r.start(0) // before anybody lives there
	member := Member{Node: id(1), Roles: []fencebroker.Role{{Kind: fencebroker.RoleReplica, Subject: volume}}}
	if err := errors.Join(r.Enrol(id(8), member), r.Plan(id(20), id(21), record.Hash{0x99})); err != nil {
		t.Fatal(err)
	}
	on := func(stdin []byte, script string) string {
		t.Helper()
		c := exec.CommandContext(t.Context(), h.cfg.Script, "ssh", name, script) //nolint:gosec // the VM of who runs the test
		c.Stdin = bytes.NewReader(stdin)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		return string(out)
	}
	installsLaunchService(t, on)
	// This first launch began before anybody knew the node. So the guest does not know it, and the service says so.
	t.Log(on(nil, "! service homelabfs_launch start 2>&1 && ! ls /var/db/homelabfs-guest/launch 2>&1"))
	for _, end := range []string{"button", "cut"} {
		if end == "cut" {
			r.start(0)
		}
		g := r.target(0)
		if is := strings.Fields(on(nil, "kenv smbios.system.serial; kenv smbios.system.uuid")); !slices.Equal(is, []string{r.guests[0].serial(), g.VM.String()}) {
			t.Fatalf("the machine says %q for %+v", is, g)
		}
		if end == "cut" {
			want, err := exclusion.EncodeGuest(g)
			if said := on(nil, "cat /var/db/homelabfs-guest/launch"); err != nil || said != string(want) {
				t.Errorf("the guest knows its launch as %q, want %q: %v", said, want, err)
			}
			r.kill(0)
		}
		begun := time.Now()
		p := r.proven(r.request(g, true))
		t.Logf("%s: proven after %v: %+v", end, time.Since(begun), p.Body.Observation)
	}
}

// installsLaunchService puts the command and its rc service where the package has them, and turns the service on. FreeBSD's bhyve is there too, so it
// says what it makes of the file that the launch guard writes.
func installsLaunchService(t *testing.T, on func([]byte, string) string) {
	t.Helper()
	program := filepath.Join(t.TempDir(), "homelabfs")
	c := exec.CommandContext(t.Context(), "go", "build", "-o", program, "git.buetow.org/homelabfs/cmd/homelabfs") //nolint:gosec // a folder of this test
	c.Env = append(os.Environ(), "GOOS=freebsd", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for name, local := range map[string]string{"bin/homelabfs": program, "etc/rc.d/homelabfs_launch": "../../../../deploy/freebsd/homelabfs_launch"} {
		raw, err := os.ReadFile(local) //nolint:gosec // of this repository
		if err != nil {
			t.Fatal(err)
		}
		on(raw, "mkdir -p /usr/local/bin /usr/local/etc/rc.d && cat >/usr/local/"+name+".new && chmod 555 /usr/local/"+name+".new && mv /usr/local/"+name+".new /usr/local/"+name)
	}
	on(nil, "sysrc homelabfs_launch_enable=YES")
	is := codec.Target{VM: id(31), Launch: codec.NodeLaunch{Node: id(32), Incarnation: id(33), Launch: id(34)}}
	said := on(handin.Bhyve(is), "cat >/tmp/permit && { bhyve -k /tmp/permit -o config.dump=1 -m 64M nobody; true; }")
	for line := range strings.Lines(string(handin.Bhyve(is))) {
		if !strings.Contains(said, line) {
			t.Errorf("bhyve reads %q, without %q", said, line)
		}
	}
}

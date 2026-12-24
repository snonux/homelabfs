package sshexec

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// scripted answers with a function of the command line and counts calls.
type scripted struct {
	calls  int
	answer func(ctx context.Context, verb, token string) ([]byte, error)
}

func (s *scripted) Run(ctx context.Context, command string) ([]byte, error) {
	s.calls++
	f := strings.Fields(command)
	return s.answer(ctx, f[0], f[1])
}

const testHelper = "helper"

var testGuard = strings.Repeat("9", 64)

var testBoot = strings.Repeat("0a", 16)

func positiveReply(verb, token string) string {
	return "hfs-fence/1 " + verb + " " + token + " " + testHelper + "\nboot=" + testBoot + "\nname=hfs-test0\n" +
		"exited=yes\ncontinuous=yes\nstatus=1\nstopped=1800000000\nno_domain=yes\nno_replacement=yes\nend " + token + "\n"
}

func testGuest() Guest {
	return Guest{Name: "hfs-test0", VM: vmUUID, Node: nodeUUID, Cluster: clusterUUID, ConfigPath: configPath("hfs-test0"),
		ConfigSHA256: strings.Repeat("c0", 32), Datasets: []uint64{8001}, Disks: []string{strings.Repeat("d0", 32)},
		Boot: testBoot, PID: "4242", Start: "Tue_Dec_22_10:11:12_2026", Incarnation: incarnation, Launch: launchUUID,
		LaunchGuard: testGuard}
}

func testEnrolment() Enrolment {
	return Enrolment{Schema: EnrolmentSchema, HostKeySHA256: hostKey, HelperSHA256: HelperSHA256(),
		Guests: []Guest{testGuest()}}
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }
func (c *clock) Sleep(ctx context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return ctx.Err()
}

func rig(t *testing.T, answer func(context.Context, string, string) ([]byte, error)) (*Executor, *scripted, fencebroker.Call) {
	t.Helper()
	s := &scripted{answer: answer}
	c := &clock{now: time.Unix(1_800_000_000, 0)}
	x, err := newExecutor(&Client{run: s, helper: testHelper}, c, testEnrolment())
	if err != nil {
		t.Fatal(err)
	}
	target, launch, err := testGuest().codec()
	if err != nil {
		t.Fatal(err)
	}
	return x, s, fencebroker.Call{Target: target, Launch: launch, Request: request, Attempt: 1, Deadline: c.now.Add(rpc)}
}

func isPositive(o fencebroker.Observation, err error) bool {
	return err == nil && o.Exited && o.NoDomain && o.NoReplacement && o.Continuous
}

// A clock that went back after the call was made does not lengthen it.
func TestACallIsBoundedWhateverTheClockSays(t *testing.T) {
	var left time.Duration
	x, _, c := rig(t, func(ctx context.Context, _, _ string) ([]byte, error) {
		d, ok := ctx.Deadline()
		if left = time.Until(d); !ok {
			t.Error("a call without a bound")
		}
		return nil, context.DeadlineExceeded
	})
	x.clock.(*clock).now = x.clock.Now().Add(-24 * time.Hour)
	if _, err := x.Observe(t.Context(), c); err == nil || left > fencebroker.RPCBudget {
		t.Errorf("observe: %v, bound %v", err, left)
	}
	if err := x.Stop(t.Context(), c); err == nil || left > fencebroker.RPCBudget {
		t.Errorf("stop: %v, bound %v", err, left)
	}
}

// Only a complete, current, well-formed answer about this launch counts.
func TestObserveAcceptsOnlyACompleteReply(t *testing.T) {
	x, _, c := rig(t, func(_ context.Context, v, tok string) ([]byte, error) { return []byte(positiveReply(v, tok)), nil })
	if o, err := x.Observe(t.Context(), c); !isPositive(o, err) || o.Launch != c.Launch || !o.HostBoot.Valid() {
		t.Fatalf("control: %+v %v", o, err)
	}
	edit := func(from, to string) func(string) string {
		return func(s string) string { return strings.Replace(s, from, to, 1) }
	}
	for name, mutate := range map[string]func(string) string{
		"empty":             func(string) string { return "" },
		"truncated":         func(s string) string { return s[:strings.LastIndex(s, "end ")] },
		"cut after facts":   func(s string) string { return s[:strings.LastIndex(s, "\nend ")] },
		"half end line":     func(s string) string { return s[:len(s)-2] },
		"stale token":       func(string) string { return positiveReply("observe", strings.Repeat("0", 32)) },
		"other verb":        edit("hfs-fence/1 observe", "hfs-fence/1 inspect"),
		"other version":     edit("hfs-fence/1", "hfs-fence/2"),
		"other helper":      edit(testHelper, "tampered"),
		"other guest":       edit("name=hfs-test0", "name=hfs-test1"),
		"other boot":        edit("boot="+testBoot, "boot="+strings.Repeat("0b", 16)),
		"missing fact":      edit("no_domain=yes\n", ""),
		"contradicted fact": edit("no_domain=yes\n", "no_domain=yes\nno_domain=no\n"),
		"unknown fact":      edit("no_domain=yes", "no_domain=unknown"),
		"empty fact":        edit("no_domain=yes", "no_domain="),
		"domain remains":    edit("no_domain=yes", "no_domain=no"),
		"replacement":       edit("no_replacement=yes", "no_replacement=no"),
		"not continuous":    edit("continuous=yes", "continuous=no"),
		"not exited":        edit("exited=yes", "exited=no"),
		"reboot":            edit("status=1", "status=0"),
		"crash":             edit("status=1", "status=4"),
		"no status":         edit("status=1", "status=-"),
		"no stop time":      edit("stopped=1800000000", "stopped=0"),
		"noise":             edit("exited=yes", "exited=yes\nwarning"),
	} {
		t.Run(name, func(t *testing.T) {
			x, _, c := rig(t, func(_ context.Context, v, tok string) ([]byte, error) {
				return []byte(mutate(positiveReply(v, tok))), nil
			})
			if o, err := x.Observe(t.Context(), c); isPositive(o, err) {
				t.Fatalf("positive: %+v", o)
			}
		})
	}
}

// A lost connection or a timeout is no answer even when complete positive
// output arrived with it.
func TestTransportFailureIsNeverProof(t *testing.T) {
	x, _, c := rig(t, func(_ context.Context, v, tok string) ([]byte, error) {
		return []byte(positiveReply(v, tok)), errors.New("exit status 255")
	})
	if o, err := x.Observe(t.Context(), c); !errors.Is(err, ErrNoAnswer) || isPositive(o, err) {
		t.Fatalf("lost connection: %+v %v", o, err)
	}
	if err := x.Stop(t.Context(), c); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("lost stop reply: %v", err)
	}
	x, _, c = rig(t, func(ctx context.Context, v, tok string) ([]byte, error) {
		<-ctx.Done()
		return []byte(positiveReply(v, tok)), nil
	})
	c.Deadline = c.Deadline.Add(-rpc + 400*time.Millisecond)
	began := time.Now()
	if o, err := x.Observe(t.Context(), c); !errors.Is(err, ErrNoAnswer) || isPositive(o, err) {
		t.Fatalf("timeout: %+v %v", o, err)
	}
	if d := time.Since(began); d > 400*time.Millisecond {
		t.Fatalf("returned after its deadline: %v", d)
	}
}

func TestExecutorRefusesOtherTargetsWithoutACall(t *testing.T) {
	other := record.UUID{1}
	for name, change := range map[string]func(*fencebroker.Call){
		"rocky":         func(c *fencebroker.Call) { c.Target.Name = "rocky" },
		"host":          func(c *fencebroker.Call) { c.Target.Name = "f3" },
		"not enrolled":  func(c *fencebroker.Call) { c.Target.Name = "hfs-test1" },
		"VM":            func(c *fencebroker.Call) { c.Target.VM = other },
		"node":          func(c *fencebroker.Call) { c.Target.Node = other },
		"config path":   func(c *fencebroker.Call) { c.Target.ConfigPath = "/zroot/bhyve/rocky/rocky.conf" },
		"config digest": func(c *fencebroker.Call) { c.Target.ConfigSHA256[0]++ },
		"dataset":       func(c *fencebroker.Call) { c.Target.Datasets = []uint64{1} },
		"disk":          func(c *fencebroker.Call) { c.Target.Disks = nil },
		"incarnation":   func(c *fencebroker.Call) { c.Launch.Incarnation = other },
		"launch":        func(c *fencebroker.Call) { c.Launch.Launch = other },
		"deadline past": func(c *fencebroker.Call) { c.Deadline = c.Deadline.Add(-rpc) },
	} {
		t.Run(name, func(t *testing.T) {
			x, s, c := rig(t, func(_ context.Context, v, tok string) ([]byte, error) { return []byte(positiveReply(v, tok)), nil })
			change(&c)
			o, err := x.Observe(t.Context(), c)
			if stop := x.Stop(t.Context(), c); stop == nil || err == nil || isPositive(o, err) || s.calls != 0 {
				t.Fatalf("stop %v, observe %v, %d calls", stop, err, s.calls)
			}
		})
	}
}

func TestExecutorNeedsAProvenLaunchGuard(t *testing.T) {
	e := testEnrolment()
	e.Guests[0].LaunchGuard = noGuard
	if _, err := newExecutor(&Client{}, &clock{}, e); !errors.Is(err, ErrUnguarded) {
		t.Fatalf("err %v", err)
	}
}

func TestEnrolmentValidation(t *testing.T) {
	for name, change := range map[string]func(*Enrolment){
		"schema":        func(e *Enrolment) { e.Schema = "x" },
		"helper":        func(e *Enrolment) { e.HelperSHA256 = hostKey },
		"guard":         func(e *Enrolment) { e.Guests[0].LaunchGuard = "yes" },
		"host key":      func(e *Enrolment) { e.HostKeySHA256 = "" },
		"no guests":     func(e *Enrolment) { e.Guests = nil },
		"rocky":         func(e *Enrolment) { e.Guests[0].Name = "rocky" },
		"rocky UUID":    func(e *Enrolment) { e.Guests[0].VM = rockyVM },
		"config path":   func(e *Enrolment) { e.Guests[0].ConfigPath = "/zroot/bhyve/rocky/rocky.conf" },
		"pid 1":         func(e *Enrolment) { e.Guests[0].PID = "1" },
		"pid injection": func(e *Enrolment) { e.Guests[0].PID = "4242 x" },
		"start":         func(e *Enrolment) { e.Guests[0].Start = "" },
		"boot":          func(e *Enrolment) { e.Guests[0].Boot = strings.Repeat("0", 32) },
		"launch":        func(e *Enrolment) { e.Guests[0].Launch = "" },
		"datasets":      func(e *Enrolment) { e.Guests[0].Datasets = nil },
		"disks":         func(e *Enrolment) { e.Guests[0].Disks = nil },
	} {
		e := testEnrolment()
		change(&e)
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := testEnrolment().Validate(); err != nil {
		t.Fatal(err)
	}
}

// fakeSSH writes an executable that stands in for /usr/bin/ssh.
func fakeSSH(t *testing.T, body string) SSH {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "ssh")
	writeProgram(t, path, "#!/bin/sh\n"+body+"\n", 0o700)
	return SSH{Address: "10.20.0.133", User: "fence", IdentityFile: "/k/id", KnownHosts: "/k/hosts", path: path}
}

func TestSSHRunner(t *testing.T) {
	s := fakeSSH(t, `for a; do printf '%s\n' "$a"; done`)
	out, err := s.Run(t.Context(), "inspect x hfs-test0")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(out)), "\n")
	// The complete list: a dropped or changed option is a reviewed change.
	want := []string{"-F", "none", "-T", "-i", "/k/id"}
	for _, o := range []string{"BatchMode=yes", "StrictHostKeyChecking=yes", "UserKnownHostsFile=/k/hosts",
		"GlobalKnownHostsFile=none", "HostKeyAlias=f3", "HostKeyAlgorithms=ssh-ed25519", "UpdateHostKeys=no",
		"IdentitiesOnly=yes", "IdentityAgent=none", "PreferredAuthentications=publickey", "ControlMaster=no",
		"ControlPath=none", "ClearAllForwardings=yes", "ForwardAgent=no", "ConnectionAttempts=1", "ConnectTimeout=5",
		"ServerAliveInterval=2", "ServerAliveCountMax=2"} {
		want = append(want, "-o", o)
	}
	want = append(want, "-l", "fence", "--", "10.20.0.133", "inspect x hfs-test0")
	if !slices.Equal(args, want) {
		t.Fatalf("args %q\nwant %q", args, want)
	}
	for name, body := range map[string]string{
		"connection lost after output": "echo complete; exit 255",
		"oversized":                    "head -c 20000 /dev/zero",
		"hangs with a child":           "echo complete; sleep 5 & sleep 5",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		began := time.Now()
		out, err := fakeSSH(t, body).Run(ctx, "observe")
		cancel()
		if err == nil || out != nil || time.Since(began) > 2*time.Second {
			t.Errorf("%s: %q %v after %v", name, out, err, time.Since(began))
		}
	}
	for _, bad := range []SSH{{}, {Address: "-oProxyCommand=x", User: "fence", IdentityFile: "/k/id", KnownHosts: "/k/h"},
		{Address: "f3", User: "-l", IdentityFile: "/k/id", KnownHosts: "/k/h"}, {Address: "f3", User: "fence", IdentityFile: "id", KnownHosts: "/k/h"}} {
		if err := bad.validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestHostKeyPin(t *testing.T) {
	s := SSH{KnownHosts: "../../../docs/lab/f3-host-known_hosts"}
	if _, err := s.HostKeySHA256(); err != nil {
		t.Fatalf("committed f3 pin: %v", err)
	}
	for _, text := range []string{"", "f0 ssh-ed25519 AAAA\n", "f3 ssh-rsa AAAA\n", "f3 ssh-ed25519 AAAA\nf3 ssh-ed25519 AAAB\n", "* ssh-ed25519 AAAA\n"} {
		s.KnownHosts = filepath.Join(t.TempDir(), "hosts")
		if err := os.WriteFile(s.KnownHosts, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.HostKeySHA256(); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestNewComparesTheHostKey(t *testing.T) {
	known, err := filepath.Abs("../../../docs/lab/f3-host-known_hosts")
	if err != nil {
		t.Fatal(err)
	}
	s := SSH{Address: "f3", User: "fence", IdentityFile: "/k/id", KnownHosts: known}
	e := testEnrolment()
	if _, err := New(s, &clock{}, e); !errors.Is(err, ErrConfig) {
		t.Fatalf("enrolled under another host key: %v", err)
	}
	if e.HostKeySHA256, err = s.HostKeySHA256(); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s, &clock{}, e); err != nil {
		t.Fatal(err)
	}
}

// An enrolment file that merely claims a guard gets nowhere on a host that
// has none or another one: not armed, not stopped, not observed.
func TestClaimedLaunchGuardMustBeTheHostsOwn(t *testing.T) {
	for name, live := range map[string]string{"none": "none", "another": strings.Repeat("8", 64)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			h.install(live)
			e := h.enrol()
			e.Guests[0].LaunchGuard = testGuard
			c := &clock{now: time.Now()}
			x, err := newExecutor(h.client, c, e)
			if err != nil {
				t.Fatal(err)
			}
			target, launch, err := e.Guests[0].codec()
			if err != nil {
				t.Fatal(err)
			}
			call := fencebroker.Call{Target: target, Launch: launch, Request: request, Attempt: 1, Deadline: c.now.Add(rpc)}
			_, observed := x.Observe(t.Context(), call)
			for step, err := range map[string]error{"arm": x.Arm(t.Context()), "stop": x.Stop(t.Context(), call), "observe": observed} {
				if err == nil || !strings.Contains(err.Error(), "launch guard differs") {
					t.Errorf("%s: %v", step, err)
				}
			}
			h.wantNoStop()
		})
	}
}

type allow struct{}

func (allow) Authorize(context.Context, codec.Request) (string, error) { return "authorization", nil }
func (allow) Roles(context.Context, codec.Allowlist, codec.EnrolledTarget, codec.Request) (fencebroker.Found, error) {
	return fencebroker.Found{Roles: []fencebroker.Role{{Kind: fencebroker.RoleSequencer, Subject: record.UUID{1}}}, Evidence: "inventory"}, nil
}

// brokerRun submits one request to the real broker machine over the real
// executor, client and host helper on the simulated host.
func brokerRun(t *testing.T, h *host, c fencebroker.Clock) fencebroker.Result {
	t.Helper()
	b, request := brokerOver(t, h, c, allow{})
	res, err := b.Submit(t.Context(), request(8))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// refuseAt is an Authorizer whose answers from number at to number to are no.
type refuseAt struct {
	allow
	at, to, asked int
}

func (r *refuseAt) Authorize(ctx context.Context, q codec.Request) (string, error) {
	if r.asked++; r.asked >= r.at && r.asked <= r.to {
		return "", errors.New("not now")
	}
	return r.allow.Authorize(ctx, q)
}

// The look before the proof refuses until the 120 s are over, and the guest is down for good. A new request
// about the same launch still gets its proof: the helper refuses the stop, but shows the
// exit that its supervisor saw.
func TestANewRequestForAGuestThatIsDown(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	c := &fastClock{}
	b, request := brokerOver(t, h, c, &refuseAt{at: 4, to: 5})
	if res, err := b.Submit(t.Context(), request(8)); !errors.Is(err, fencebroker.ErrBinding) || res.Outcome != 0 {
		t.Fatalf("an early refusal: %+v %v", res, err)
	}
	c.skew += fencebroker.TotalBudget
	res, err := b.Submit(t.Context(), request(8))
	if err != nil || res.Outcome != fencebroker.Unknown || res.Attestation != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if res, err = b.Submit(t.Context(), request(9)); err != nil || res.Outcome != fencebroker.Completed {
		t.Fatalf("%+v %v", res, err)
	}
	if got := h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Fatalf("calls %q", got)
	}
}

// brokerOver is a broker over the enrolled guests of h, and its requests by their nonce.
func brokerOver(t *testing.T, h *host, c fencebroker.Clock, authorizer fencebroker.Authorizer) (*fencebroker.Broker, func(byte) []byte) {
	t.Helper()
	h.install(testGuard) // the guard itself is later work
	e := h.enrol()
	x, err := newExecutor(h.client, c, e)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Arm(t.Context()); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	list, err := e.Allowlist([32]byte(key.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	store := fencebroker.NewMemStore()
	if err := store.Put(fencebroker.AllowlistPath, list); err != nil {
		t.Fatal(err)
	}
	target, launch, err := e.Guests[0].codec()
	if err != nil {
		t.Fatal(err)
	}
	boot, err := hexUUID(e.Guests[0].Boot)
	if err != nil {
		t.Fatal(err)
	}
	id := func(b byte) record.UUID { return record.UUID{b} }
	plan := record.Hash{9}
	found, _ := allow{}.Roles(t.Context(), codec.Allowlist{}, target, codec.Request{})
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: store, Executor: x, Collateral: allow{},
		Authorizer: authorizer, Clock: c, Key: key, HostBoot: boot, Boot: id(7),
		Plans: []fencebroker.Plan{{Run: id(2), Recovery: id(3), Form: codec.Form1, PlanSHA256: plan,
			Targets: []fencebroker.PlanTarget{{VM: target.VM, Collateral: found.Roles}}}}})
	if err != nil {
		t.Fatal(err)
	}
	auth := func(epoch uint64) []record.Authority {
		return []record.Authority{{Volume: id(1), Generation: id(4), Configuration: id(5), Epoch: epoch, Owner: id(0x20), Partner: id(0x21),
			Members: []record.UUID{id(0x20), id(0x21), id(0x22)}, CoordinatorTerm: 7, OwnerIncarnation: id(0x60), PartnerIncarnation: id(0x61)}}
	}
	return b, func(nonce byte) []byte {
		raw, err := codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: id(2), PolicySHA256: codec.PolicyDigest(),
			AllowlistSHA256: sha256.Sum256(list), Recovery: id(3), Target: codec.Target{VM: target.VM, Launch: launch},
			Form1:              codec.Form1Binding{PlanSHA256: plan, Predecessors: auth(4), Successors: auth(5)},
			ServingGenerations: []record.UUID{id(6)}, Nonce: record.Hash{nonce},
			Authorization: record.Artifact{Kind: 6, ID: id(8), Length: 1, SHA256: record.Hash{1}}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
}

func TestBrokerCompletesOverTheExecutor(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	res := brokerRun(t, h, SystemClock{})
	if res.Outcome != fencebroker.Completed || len(res.Attestation) == 0 {
		t.Fatalf("result %+v", res)
	}
}

// A hung guest ends UNKNOWN: no attestation and no escalation.
func TestBrokerEndsUnknownWhenTheGuestHangs(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.put("hang", "")
	res := brokerRun(t, h, &fastClock{})
	if res.Outcome != fencebroker.Unknown || len(res.Attestation) != 0 {
		t.Fatalf("result %+v", res)
	}
	if got := h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Fatalf("calls %q", got)
	}
}

// fastClock is the wall clock whose sleeps jump 40 s ahead.
type fastClock struct{ skew time.Duration }

func (c *fastClock) Now() time.Time { return time.Now().Add(c.skew) }
func (c *fastClock) Sleep(ctx context.Context, _ time.Duration) error {
	c.skew += 40 * time.Second
	return ctx.Err()
}

func (allow) Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) ([]codec.GuestViews, string, error) {
	return nil, "", errors.New("no inventory of views here")
}

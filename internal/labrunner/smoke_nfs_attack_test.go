package labrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// judge reads mounts as JSON lines and answers with the guest probe's verdict on
// each. The mount goes through a mountinfo line, as in the guest.
const judge = `
import importlib.util, json, sys
spec = importlib.util.spec_from_file_location("probe", sys.argv[1])
p = importlib.util.module_from_spec(spec)
spec.loader.exec_module(p)
for raw in sys.stdin:
    c = json.loads(raw)
    m = c["mount"]
    line = "23 1 %s %s /t %s shared:1 - %s %s %s\n" % (m["device"], m["root"], ",".join(m["options"]),
        m["type"], m["source"], ",".join(m["super_options"]))
    found, = p.mounts_at("/t", [line])
    found.update({k: m[k] for k in ("root_device", "parent_device", "root_inode", "root_file_id")})
    fault = p.export_fault(found, c["server"], c["port"]) or p.root_fault(found)
    print(json.dumps(fault or ""))
`

type judged struct {
	Server string         `json:"server"`
	Port   int            `json:"port"`
	Mount  *SmokeNFSMount `json:"mount"`
}

// probeVerdicts returns the probe's fault for each case, "" if it accepts.
func probeVerdicts(t *testing.T, cases []judged) []string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("needs python3")
	}
	var in bytes.Buffer
	for _, c := range cases {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		in.Write(append(raw, '\n'))
	}
	cmd := exec.Command(python, "-B", "-c", judge, "../../tools/lab/smoke-probe.py")
	cmd.Stdin = &in
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	var faults []string
	for line := range strings.Lines(string(out)) {
		var fault string
		if err := json.Unmarshal([]byte(line), &fault); err != nil {
			t.Fatal(err)
		}
		faults = append(faults, fault)
	}
	if len(faults) != len(cases) {
		t.Fatalf("%d verdicts for %d mounts", len(faults), len(cases))
	}
	return faults
}

// driverFault is the driver's answer in the same form.
func driverFault(c judged) string {
	if err := CheckSmokeMount(SmokeVolume{NFSServer: c.Server, NFSPort: c.Port}, c.Mount); err != nil {
		return err.Error()
	}
	return ""
}

func without(list []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(o string) bool { k, _, _ := strings.Cut(o, "="); return k == name })
}

// Mounts that the shared file of cases does not hold.
func TestSmokeMountAttacks(t *testing.T) {
	fixture := readSmokeMounts(t)
	super := func(drop string, add ...string) func(*SmokeNFSMount) {
		return func(m *SmokeNFSMount) { m.SuperOptions = append(without(m.SuperOptions, drop), add...) }
	}
	var names []string
	var cases []judged
	for name, change := range map[string]func(*SmokeNFSMount){
		"address prefix":                  super("addr", "addr=172.31.254.10"),
		"address with a zero":             super("addr", "addr=172.31.254.01"),
		"address mapped to IPv6":          super("addr", "addr=::ffff:172.31.254.1"),
		"only mountaddr":                  super("addr"),
		"only addr":                       super("mountaddr"),
		"both addresses of another":       func(m *SmokeNFSMount) { super("addr", "addr=10.0.0.9")(m); super("mountaddr", "mountaddr=10.0.0.9")(m) },
		"same address twice":              super("", "addr=172.31.254.1"),
		"same port twice":                 super("", "port=32049"),
		"second port":                     super("", "port=2049"),
		"wrong port first":                func(m *SmokeNFSMount) { m.SuperOptions = append([]string{"port=2049"}, m.SuperOptions...) },
		"no port":                         super("port"),
		"no MOUNT port":                   super("mountport"),
		"port with a zero":                super("port", "port=032049"),
		"port of 32 bits":                 super("port", "port=97585"),
		"hard twice":                      super("", "hard"),
		"hard with a value":               super("hard", "hard=0"),
		"soft with a value":               super("", "soft=1"),
		"soft for hard in the wrong list": func(m *SmokeNFSMount) { super("hard")(m); m.Options = append(m.Options, "hard") },
		"port only in the mount's list":   func(m *SmokeNFSMount) { super("port")(m); m.Options = append(m.Options, "port=32049") },
		"second version":                  super("", "vers=4.2"),
		"version 3.0":                     super("vers", "vers=3.0"),
		"tcp and udp":                     super("", "proto=udp"),
		"rdma":                            super("proto", "proto=rdma"),
		"unshared superblock":             super("", "nosharecache"),
		"second lookup cache":             super("", "lookupcache=none"),
		"second attribute time":           super("", "acregmax=60"),
		"rw and ro superblock":            func(m *SmokeNFSMount) { super("rw", "ro")(m) },
		"escaped space in the source":     func(m *SmokeNFSMount) { m.Source = `172.31.254.1:/\040` },
		"escaped slash in the source":     func(m *SmokeNFSMount) { m.Source = `172.31.254.1:\057` },
		"double slash in the source":      func(m *SmokeNFSMount) { m.Source = "172.31.254.1://" },
		"source without a path":           func(m *SmokeNFSMount) { m.Source = "172.31.254.1:" },
		"bracketed IPv4":                  func(m *SmokeNFSMount) { m.Source = "[172.31.254.1]:/" },
		"deleted root":                    func(m *SmokeNFSMount) { m.Root = "//deleted" },
		"type with a subtype":             func(m *SmokeNFSMount) { m.Type = "nfs.x" },
		"upper-case type":                 func(m *SmokeNFSMount) { m.Type = "NFS" },
		"root file of zero":               func(m *SmokeNFSMount) { m.RootFileID = 0 },
		"inode cut to 32 bits":            func(m *SmokeNFSMount) { m.RootInode = uint64(uint32(m.RootInode)) },
		"inode rounded as a float":        func(m *SmokeNFSMount) { m.RootInode = uint64(float64(m.RootInode)) },
	} {
		m := smokeMount(t, fixture, nil)
		change(m)
		names, cases = append(names, name), append(cases, judged{fixture.Server, fixture.Port, m})
	}
	for i, fault := range probeVerdicts(t, cases) {
		if fault == "" {
			t.Errorf("%s: the probe accepts it", names[i])
		}
		if driverFault(cases[i]) == "" {
			t.Errorf("%s: the driver accepts it", names[i])
		}
	}
}

// The driver and the probe hold two copies of one rule. Random changes must
// never divide them.
func TestSmokeDriverAndProbeAgree(t *testing.T) {
	fixture := readSmokeMounts(t)
	rng := rand.New(rand.NewPCG(3, 2))
	noise := []string{"ro", "rw", "soft", "softerr", "softreval", "hard", "noac", "nocto", "fsc", "nosharecache", "noresvport", "nosuid",
		"nodev", "nolock", "lock", "acregmin=3", "acregmin=1", "acregmax=60", "acdirmin=30", "acdirmax=60", "acdirmax", "lookupcache=none",
		"lookupcache=pos", "lookupcache", "port=32050", "port=32049", "mountport=2049", "vers=4.2", "vers=3", "proto=udp", "proto=tcp6",
		"mountproto=udp", "timeo=6", "retrans=3", "addr=10.0.0.9", "mountaddr=10.0.0.9", "sec=none", "nconnect=4", "=", "", "rsize=1"}
	var cases []judged
	for range 20000 {
		m := smokeMount(t, fixture, nil)
		for range rng.IntN(3) {
			list := &m.SuperOptions
			if rng.IntN(5) == 0 {
				list = &m.Options
			}
			at, o := rng.IntN(len(*list)), noise[rng.IntN(len(noise))]
			switch rng.IntN(3) {
			case 0:
				*list = slices.Insert(*list, at, o)
			case 1:
				(*list)[at] = o
			default:
				*list = slices.Delete(*list, at, at+1)
			}
		}
		switch rng.IntN(30) {
		case 0:
			m.RootDevice = "0:53"
		case 1:
			m.ParentDevice = m.Device
		case 2:
			m.RootInode++
		case 3:
			m.Source = "172.31.254.9:/"
		}
		cases = append(cases, judged{fixture.Server, fixture.Port, m})
	}
	accepted := 0
	for i, fault := range probeVerdicts(t, cases) {
		driver := driverFault(cases[i])
		if (fault == "") != (driver == "") {
			t.Fatalf("probe %q, driver %q: %+v", fault, driver, cases[i].Mount)
		}
		if fault == "" {
			accepted++
		}
	}
	if accepted < 1000 || accepted > 19000 {
		t.Fatalf("%d of 20000 accepted: the changes test nothing", accepted)
	}
}

// Review 1 of cw3, finding "IPv6", cured: the kernel lists a mount of an IPv6 server
// with proto=tcp6 and mountproto=tcp6 (and refuses proto=tcp for it), which neither
// copy of the rule accepts. So a plan refuses such a server. Change this test when
// the rule learns tcp6.
func TestSmokeIPv6IsRefusedInThePlanAndAsAMount(t *testing.T) {
	p, _, _ := liveFixture(t)
	p.Live.Volumes[0].NFSServer = "fd00::1"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "IPv6") {
		t.Fatalf("the plan does not refuse IPv6 by name: %v", err)
	}
	fixture := readSmokeMounts(t)
	m := smokeMount(t, fixture, nil)
	m.Source, m.DaemonListen = "[fd00::1]:/", "[fd00::1]:32049"
	for _, name := range []string{"addr", "mountaddr"} {
		m.SuperOptions = append(without(m.SuperOptions, name), name+"=fd00::1")
	}
	spelled := *m
	for _, name := range []string{"proto", "mountproto"} {
		m.SuperOptions = append(without(m.SuperOptions, name), name+"=tcp6")
	}
	cases := []judged{{"fd00::1", fixture.Port, m}, {"fd00::1", fixture.Port, &spelled}}
	faults := probeVerdicts(t, cases)
	if faults[0] == "" || driverFault(cases[0]) == "" {
		t.Error("a mount as the kernel lists it over IPv6 is accepted now")
	}
	if faults[1] != "" || driverFault(cases[1]) != "" {
		t.Error("the form that no kernel lists is refused now")
	}
}

// REVIEW cw3, finding "other options": the rule names what it refuses, so an
// option in neither list passes, in the driver, the probe and the CSI node
// service alike. Change this test when the rule becomes stricter.
func TestSmokeUnlistedOptionsPassToday(t *testing.T) {
	fixture := readSmokeMounts(t)
	var cases []judged
	for _, o := range []string{"nconnect=16", "noacl", "nordirplus", "xprtsec=tls", "fatal_neterrors=ENETDOWN:ENETUNREACH", "sec=none", "mountvers=1"} {
		m := smokeMount(t, fixture, nil)
		name, _, _ := strings.Cut(o, "=")
		m.SuperOptions = append(without(m.SuperOptions, name), o)
		cases = append(cases, judged{fixture.Server, fixture.Port, m})
	}
	for i, fault := range probeVerdicts(t, cases) {
		if fault != "" || driverFault(cases[i]) != "" {
			t.Errorf("refused now: %v", cases[i].Mount.SuperOptions)
		}
	}
}

// twoVolumes is the fixture's plan with a second guest on the same host.
func twoVolumes(t *testing.T) Plan {
	t.Helper()
	p, _, _ := liveFixture(t)
	v, target, resource := p.Live.Volumes[0], p.Targets[0], p.Resources[0]
	v.ID, v.Guest = "hfs-smoke-live1-f0b", "r1"
	v.GuestMount, v.HostDir = "/mnt/hfs-smoke/"+v.ID, SmokeHostDir(p.RunID, v.ID)
	target.Name, target.Address = v.Guest, "192.0.2.11"
	v.GuestSSH.Address, v.GuestSSH.HostKeyAlias = target.Address, v.Guest
	resource.Name, resource.Target, resource.Location = v.ID, v.Guest, v.GuestMount
	p.Live.Volumes = append(p.Live.Volumes, v)
	p.Targets, p.Resources = append(p.Targets, target), append(p.Resources, resource)
	p.Live.MaxOperations = 2000
	p.Budget.RuntimeSeconds, p.Budget.CleanupSeconds = 1000, 100
	p.Steps = SmokeSteps(p, 5)
	return p
}

// The host directory must survive a boot and belong to the run, and a package list is
// named as everywhere in this repository; both are refused before any contact.
func TestSmokePlanRefusesHostDirAndPackages(t *testing.T) {
	for name, change := range map[string]func(*Plan){
		"emptied at boot": func(p *Plan) { p.Live.Volumes[0].HostDir = "/var/run/homelabfs/smoke/" + p.Live.Volumes[0].ID },
		"another run":     func(p *Plan) { p.Live.Volumes[0].HostDir = SmokeHostDir("live2", p.Live.Volumes[0].ID) },
		"no run":          func(p *Plan) { p.Live.Volumes[0].HostDir = SmokeHostRoot + "/" + p.Live.Volumes[0].ID },
		"bare digest":     func(p *Plan) { p.Targets[0].Packages = strings.TrimPrefix(p.Targets[0].Packages, "sha256:") },
		"upper case":      func(p *Plan) { p.Targets[0].Packages = strings.ToUpper(p.Targets[0].Packages) },
		"short digest":    func(p *Plan) { p.Targets[0].Packages = "sha256:0a" },
		"two lines":       func(p *Plan) { p.Targets[0].Packages += "\n" },
	} {
		p, _, _ := liveFixture(t)
		change(&p)
		if p.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Review 1 of cw3, finding "shared endpoint", cured: server and port tell volumes
// apart, so no two volumes may name the same, also not on two hosts.
func TestSmokePlanRefusesOneEndpointForTwoVolumes(t *testing.T) {
	p := twoVolumes(t)
	a, b := p.Live.Volumes[0], p.Live.Volumes[1]
	if a.ID == b.ID || a.Owner != b.Owner || a.NFSServer != b.NFSServer || a.NFSPort != b.NFSPort {
		t.Fatal("the plan does not show the case")
	}
	refused := func(name string) {
		t.Helper()
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "named twice") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	refused("one owner")
	p.Live.Volumes[1].Owner, p.Targets[1].Host = "f1", "f1"
	p.Live.Volumes[1].HostSSH.Address, p.Live.Volumes[1].HostSSH.HostKeyAlias = "192.0.2.21", "f1"
	refused("two owners")
	p.Live.Volumes[1].NFSServer = "172.31.254.2"
	if err := p.Validate(); err != nil {
		t.Fatalf("two servers are refused: %v", err)
	}
	p.Live.Volumes[1].NFSServer = a.NFSServer
	p.Live.Volumes[1].NFSPort++
	if err := p.Validate(); err != nil {
		t.Fatalf("two ports are refused: %v", err)
	}
}

// What L10 accepts after a failed run, and that it never turns the run green.
func TestSmokeFailedRunStaysFailedWhateverCleanupSaw(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*SmokeReceipt)
		status string
	}{
		// The driver sees it only afterwards: that the adapter unmounts nothing that it
		// did not make is a rule for the adapter (docs/Live-smoke-runner.md).
		"another server's mount": {func(r *SmokeReceipt) { r.NFS.Source = "10.0.0.9:/data/nfs" }, "passed"},
		// Review 1 of cw3, finding "L10 evidence", cured: the report says which mount
		// was removed, does not contradict itself, and may honestly name a wrong type.
		"no observed mount":     {func(r *SmokeReceipt) { r.NFS = nil }, "failed"},
		"mount without a type":  {func(r *SmokeReceipt) { r.Filesystem, r.NFS.Type = "", "" }, "failed"},
		"nfs outside, 9p in it": {func(r *SmokeReceipt) { r.NFS.Type = "9p" }, "failed"},
		"NFSv4 mount, said so":  {func(r *SmokeReceipt) { r.Filesystem, r.NFS.Type = "nfs4", "nfs4" }, "passed"},
		// Identity and inventory still count.
		"another mount point": {func(r *SmokeReceipt) { r.Mount = "/data/nfs" }, "failed"},
		"another guest":       {func(r *SmokeReceipt) { r.Guest = "r9" }, "failed"},
		"another owner":       {func(r *SmokeReceipt) { r.Owner = "f1" }, "failed"},
		"another host dir":    {func(r *SmokeReceipt) { r.HostDir = "/data" }, "failed"},
		"another export":      {func(r *SmokeReceipt) { r.Export = "/data" }, "failed"},
		"another epoch":       {func(r *SmokeReceipt) { r.Epoch++ }, "failed"},
		"deleted":             {func(r *SmokeReceipt) { r.VolumeDeleted = true }, "failed"},
		"still published":     {func(r *SmokeReceipt) { r.RetainedVolumes[0].Published = true }, "failed"},
		"foreign inventory":   {func(r *SmokeReceipt) { r.RetainedVolumes[0].ID = "other" }, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			p, a, now := liveFixture(t)
			r := preservedReceipt(t, p)
			tc.change(&r)
			f := &liveCleanupExecutor{adapter: &fakeSmokeAdapter{receipt: r}, forward: fakeExecutor{
				fail: map[string]error{"L02-0": &Error{Category: "assertion", Err: errors.New("wrong mount")}}}}
			report, err := (Runner{Executor: f, Now: func() time.Time { return now }}).Run(context.Background(), p, a, false, nil)
			if last := report.Results[len(report.Results)-1]; last.Status != tc.status {
				t.Errorf("cleanup %s: %s", last.Status, last.Message)
			}
			if err == nil || report.Success || len(report.RemainingResources) != 1 {
				t.Errorf("the failed run became green: %+v %v", report, err)
			}
		})
	}
}

// changingAdapter answers each cleanup request in the mode that it asks for.
type changingAdapter struct {
	clean, preserved SmokeReceipt
	modes            []bool
}

func (c *changingAdapter) Invoke(_ context.Context, r SmokeRequest) (SmokeReceipt, error) {
	c.modes = append(c.modes, r.PreserveFailedData)
	if r.PreserveFailedData {
		return c.preserved, nil
	}
	return c.clean, nil
}

// All tests passed, but the mount was wrong at cleanup. A second attempt runs in
// the mode that does not judge the mount; the first refusal must stay on record.
func TestSmokeCleanupRetryKeepsTheRefusedMount(t *testing.T) {
	p, a, now := liveFixture(t)
	p.Steps[len(p.Steps)-1].MaxAttempts = 2
	h, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}
	a.PlanHash = h
	c := &changingAdapter{clean: liveReceipt(t, p, "L10-0"), preserved: preservedReceipt(t, p)}
	c.clean.NFS.SuperOptions = append(c.clean.NFS.SuperOptions, "soft")
	c.preserved.NFS.SuperOptions = append(c.preserved.NFS.SuperOptions, "soft")
	run := Runner{Executor: &liveCleanupExecutor{adapter: c}, Now: func() time.Time { return now }}
	first, _ := run.Run(context.Background(), p, a, false, nil)
	second, err := run.Run(context.Background(), p, a, true, nil)
	if fmt.Sprint(c.modes) != "[false true]" {
		t.Fatalf("modes %v", c.modes)
	}
	if first.Success || second.Success || err == nil {
		t.Fatalf("a wrong mount became a pass: %v, %+v", err, second)
	}
	if !slices.ContainsFunc(second.History, func(r Result) bool {
		return r.ID == "L10-0" && r.Status == "failed" && strings.Contains(r.Message, "soft")
	}) {
		t.Fatalf("the refused mount is not on record: %+v", second.History)
	}
}

// A run without replica evidence never passes: neither a missing L07 or L08, nor
// receipts that say less than every configured replica.
func TestSmokeMissingReplicasAreNoPass(t *testing.T) {
	for name, change := range map[string]func(*SmokeReceipt){
		"none":           func(r *SmokeReceipt) { r.Replicas = nil },
		"only the owner": func(r *SmokeReceipt) { r.Replicas = r.Replicas[:1] },
		"owner thrice":   func(r *SmokeReceipt) { r.Replicas[1], r.Replicas[2] = r.Replicas[0], r.Replicas[0] },
		"behind":         func(r *SmokeReceipt) { r.Replicas[2].Durable-- },
		"no checkpoint":  func(r *SmokeReceipt) { r.Checkpoint = 0 },
		"no oracle":      func(r *SmokeReceipt) { r.OracleDigest = "" },
	} {
		if err := runWithReceipt(t, "L07-0", change); err == nil {
			t.Errorf("%s: L07 passed", name)
		}
	}
	for name, change := range map[string]func(*Plan){
		"single node": func(p *Plan) { p.Live.Volumes[0].Replicas = []string{"f0"} },
		"no L07":      func(p *Plan) { p.Tests = slices.Delete(p.Tests, 6, 7) },
		"no L08 step": func(p *Plan) { p.Steps = slices.DeleteFunc(p.Steps, func(s Step) bool { return s.ID == "L08-0" }) },
		"no L07 step": func(p *Plan) { p.Steps = slices.DeleteFunc(p.Steps, func(s Step) bool { return s.ID == "L07-0" }) },
	} {
		p, _, _ := liveFixture(t)
		change(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: plan accepted", name)
		}
	}
}

// The schedule as it is generated: after a clean L10 that failed or refused, one more attempt,
// which asks for preservation, and no third. A plan whose L10 can remove or preserve something
// real must leave that attempt.
func TestScheduleLeavesPreservationOneAttempt(t *testing.T) {
	p, a, now := liveFixture(t)
	refused := RefusedSmokeReceipt(SmokeRequest{Protocol: smokeProtocol, PlanHash: mustHash(p), Plan: p, Step: p.Steps[len(p.Steps)-1], Operation: "L10", Volume: p.Live.Volumes[0].ID}, "the runner had a step as failed")
	c := &changingAdapter{clean: refused, preserved: refused}
	run := Runner{Executor: &liveCleanupExecutor{adapter: c}, Now: func() time.Time { return now }}
	if _, err := run.Run(context.Background(), p, a, false, nil); err == nil {
		t.Fatal("a refused L10 passed")
	}
	for range 2 {
		if _, err := run.Run(context.Background(), p, a, true, nil); err == nil {
			t.Fatal("a refused L10 passed")
		}
	}
	if fmt.Sprint(c.modes) != "[false true]" {
		t.Errorf("preservation was asked for in %v", c.modes)
	}

	for name, set := range map[string]func(*LivePlan){"neither": func(*LivePlan) {}, "both": func(l *LivePlan) { l.DaemonFacts, l.FailedRun = true, true }, "failed_run": func(l *LivePlan) { l.FailedRun = true }} {
		live := *p.Live
		set(&live)
		q := p
		q.Live, q.Steps = &live, slices.Clone(p.Steps)
		if err := q.Validate(); err != nil {
			t.Errorf("%s with two attempts: %v", name, err)
		}
		q.Steps[len(q.Steps)-1].MaxAttempts = 1
		if err := q.Validate(); (err == nil) != (name == "neither") || err != nil && !strings.Contains(err.Error(), "needs max_attempts 2") {
			t.Errorf("%s with one attempt: %v", name, err)
		}
	}
}

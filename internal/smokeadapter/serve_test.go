package smokeadapter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// answer is what one remote command prints and returns.
type answer struct {
	out  string
	exit int
}

// lab is a request with its artifacts and a fake ssh that answers for both machines.
type lab struct {
	adapter adapter
	req     labrunner.SmokeRequest
	log     string
	answers map[string]answer // by the remote command without its time limit
}

const (
	labConfig = "/var/db/homelabfs-smoke/run/hfs-smoke-run-f0/config.json"
	labMount  = "/mnt/hfs-smoke/hfs-smoke-run-f0"
	// Shortened from what the built daemon prints. "at-start" is new at every start.
	labStatus = `{"node_id":"n","volumes":[{"volume_id":"v","generation":"at-start","state":"SERVING","wait_reason":"","normal_publication":false,` +
		`"source_position":{"volume":"v","generation":"g","configuration":"c","epoch":1,"sequence":2},"backing_slots":0,"sync_position":null,"async_position":null}],` +
		`"enabled_faults":[],"test_hooks_enabled":false}`
	labBoot   = " 01 02 03 04 05 06 07 08 09 0a 0b 0c 0d 0e 0f 10\n"
	otherLine = "22 1 8:1 / / rw - xfs /dev/a rw\n"
)

// labProbe is the command that runs the lab's pinned probe, whose bytes are "pass".
var labProbe = fmt.Sprintf("guest python3 -I -c '%s' %s 4", loader, digest("pass"))

// probeReport is what the guest probe prints for the mount that the shared fixture accepts.
func probeReport(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(acceptedMount(t))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"checks":["nfs-mount-options"],"child_cleanup":[],"history":[],"io_bytes":0,"nfs":%s,"operations":0,"probe":%q,"uncertain_children":[]}`, raw, labrunner.SmokeProbe) + "\n"
}

// nfsLine is the guest's line for the mount that the shared fixture accepts.
func nfsLine(t *testing.T) string {
	t.Helper()
	m := acceptedMount(t)
	return fmt.Sprintf("40 22 %s %s %s %s - %s %s %s\n", m.Device, m.Root, labMount, strings.Join(m.Options, ","), m.Type, m.Source, strings.Join(m.SuperOptions, ","))
}

func acceptedMount(t *testing.T) labrunner.SmokeNFSMount {
	t.Helper()
	raw, err := os.ReadFile("../../tools/lab/testdata/smoke-nfs-mounts.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Accepted labrunner.SmokeNFSMount `json:"accepted"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f.Accepted
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// newLab is labWithAgent with an agent of its own.
func newLab(t *testing.T, operation string) *lab {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	return labWithAgent(t, operation)
}

// labWithAgent is a deployment in which everything that can be read is as the plan says.
func labWithAgent(t *testing.T, operation string) *lab {
	t.Helper()
	dir, m := t.TempDir(), testMachines()
	l := &lab{log: filepath.Join(dir, "calls"), req: testRequest(t, operation)}
	l.adapter = adapter{ssh: filepath.Join(dir, "ssh"), stage1: func(labrunner.Plan) error { return nil }}
	p := &l.req.Plan
	p.Created, p.Expires = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	p.RunID, p.Budget = "run", labrunner.Budget{HostHeadroomBytes: 4 << 30, DiskBytes: 1 << 30}
	p.Targets = []labrunner.Target{{Name: "r0", Host: "f0", Kernel: "5.14.0-test", Packages: "sha256:" + digest("a-0:1-1.x\nb-0:1-1.x\n")}}
	p.Live = &labrunner.LivePlan{KnownHosts: "keys", Probe: "probe", Candidate: "candidate", DeploymentEvidence: "deployment", Volumes: []labrunner.SmokeVolume{{
		ID: "hfs-smoke-run-f0", Guest: "r0", Owner: "f0", Epoch: 1, GuestMount: labMount, HostDir: filepath.Dir(labConfig), Export: "/",
		NFSServer: "172.31.254.1", NFSPort: 32049, GuestSSH: m[Guest], HostSSH: m[Host]}}}
	l.req.Volume = "hfs-smoke-run-f0"
	if operation == "preflight" {
		l.req.Volume = "all"
	}
	l.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(1)+"\n")
	l.pin(t, "probe", "pass")
	l.pin(t, "candidate", "the binary")
	l.authorize(t)
	table := otherLine
	if operation == "L01" {
		table += nfsLine(t)
	}
	l.answers = map[string]answer{
		"guest uname -s": {out: "Linux\n"}, "host uname -s": {out: "FreeBSD\n"},
		"guest uname -r": {out: "5.14.0-test\n"}, "host uname -r": {out: "15.0-TEST\n"},
		"guest " + packageQuery:                                      {out: "b-0:1-1.x\na-0:1-1.x\n"},
		"guest cat /proc/self/mountinfo":                             {out: table},
		"host sha256 -q /usr/local/bin/homelabfs":                    {out: digest("the binary") + "\n"},
		"host /usr/local/bin/homelabfs -version":                     {out: "v1\n"},
		"host df -Pk /var/db/homelabfs-smoke":                        {out: "Filesystem 1024-blocks Used Available Capacity Mounted on\nzroot/var 9999999 1 1048576 1% /var\n"},
		"host " + daemonBinary + " inspect --config " + labConfig:    {out: `{"format_version":1,"profile":"p","node_id":"n","volume_id":"v","generation":"g"}` + "\n"},
		"host " + daemonBinary + " status --config " + labConfig:     {out: labStatus + "\n"},
		"host " + daemonBinary + " nfs-status --config " + labConfig: {out: fmt.Sprintf(`{"enabled":true,"listen":"172.31.254.1:32049","epoch":1,"serving":true,"domain_closed":false,"root_file_id":%d,"binary_sha256":%q}`, acceptedMount(t).RootFileID, digest("the binary")) + "\n"},
		labProbe: {out: probeReport(t)},
		"host sysctl -n hw.pagesize vm.stats.vm.v_free_count": {out: "4096\n1048576\n"},
		"host " + bootQuery:                            {out: labBoot},
		"host " + placeQuery + labrunner.SmokeHostRoot: {out: "Filesystem Type 1024-blocks Used Avail Capacity Mounted on\nzroot/var zfs 9999999 1 1048576 1% /var\n"},
		"host " + poolQuery + "zroot":                  {out: "zroot\tONLINE\npool 'zroot' is healthy\n"},
	}
	return l
}

// authorize writes the record for the plan as it is now.
func (l *lab) authorize(t *testing.T) {
	t.Helper()
	machines, err := authorizedMachines(l.req.Plan)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(authorization{authorizationSchema, l.req.Plan.RunID, candidate(l.req.Plan).SHA256, machines})
	if err != nil {
		t.Fatal(err)
	}
	l.pin(t, "deployment", string(raw))
}

// pin writes an artifact, or replaces it together with its digest.
func (l *lab) pin(t *testing.T, id, data string) {
	t.Helper()
	path := filepath.Join(filepath.Dir(l.adapter.ssh), id)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &l.req.Plan
	p.Artifacts = slices.DeleteFunc(p.Artifacts, func(a labrunner.Artifact) bool { return a.ID == id })
	p.Artifacts = append(p.Artifacts, labrunner.Artifact{ID: id, Path: path, Version: "v1", SHA256: digest(data)})
}

func (l *lab) run(t *testing.T) (labrunner.SmokeReceipt, error) {
	t.Helper()
	l.write(t)
	return l.adapter.handle(within(t, time.Minute), l.req)
}

// write makes the fake ssh from the answers.
func (l *lab) write(t *testing.T) {
	t.Helper()
	dir := filepath.Dir(l.adapter.ssh)
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\nfor remote; do :; done\ncase \"$*\" in *HostKeyAlias=r0*) m=guest;; *) m=host;; esac\nasked=\"$m ${remote#timeout -k 5 * }\"\nprintf '%%s\\n' \"$asked\" >> '%s'\n", l.log)
	n := 0
	for command, a := range l.answers {
		n++
		out := filepath.Join(dir, fmt.Sprintf("answer%d", n))
		if err := os.WriteFile(out, []byte(a.out), 0o600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "if [ \"$asked\" = '%s' ]; then cat '%s'; exit %d; fi\n", strings.ReplaceAll(command, "'", `'\''`), out, a.exit)
	}
	b.WriteString("echo \"no answer to $asked\" >&2; exit 127\n")
	if err := writeProgram(l.adapter.ssh, b.String()); err != nil {
		t.Fatal(err)
	}
}

func (l *lab) calls(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(l.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return slices.Collect(strings.Lines(string(raw)))
}

func wantChecks(t *testing.T, r labrunner.SmokeReceipt, message string, checks ...string) {
	t.Helper()
	if !r.Terminal || r.Success || !slices.Equal(r.Checks, checks) || !strings.Contains(r.Message, message) {
		t.Errorf("checks %q, message %q, want %q and %q", r.Checks, r.Message, checks, message)
	}
	for _, c := range r.Checks {
		if len(r.Evidence[c]) < 3 {
			t.Errorf("%s has no evidence: %s", c, r.Evidence[c])
		}
	}
}

func TestPreflightPasses(t *testing.T) {
	l := newLab(t, "preflight")
	r, err := l.run(t)
	if err != nil || !r.Success || !slices.Equal(r.Checks, labrunner.SmokeChecks(l.req)) || r.Message != "" {
		t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
	}
	for _, want := range []string{`"r0":{"mounts":0}`, `"boot_id":"0102030405060708090a0b0c0d0e0f10"`, `"pools":{"zroot":"ONLINE"}`, `"mounted_on":"/var"`, `"not_known":["other services`} {
		if !strings.Contains(string(r.Evidence["health-before"]), want) {
			t.Errorf("no %s in %s", want, r.Evidence["health-before"])
		}
	}
	entries, err := os.ReadDir(l.req.Plan.StateDir)
	if err != nil || len(entries) != 0 {
		t.Errorf("a read left a record: %v, %v", entries, err)
	}
	for _, call := range l.calls(t) {
		if strings.Contains(call, "--config") {
			t.Errorf("preflight asked a daemon: %s", call)
		}
	}
}

// Without a passed candidate, the authorization for exactly this deployment and a plan
// that is valid now, no operation contacts a machine.
func TestNobodyIsContactedWithoutAuthorization(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	raw, err := labWithAgent(t, "preflight").req.Plan.ReadArtifact("deployment", 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	swap := func(from, to string) func(*lab) {
		if !strings.Contains(string(raw), from) {
			t.Fatalf("%s is not in %s", from, raw)
		}
		return func(l *lab) { l.pin(t, "deployment", strings.Replace(string(raw), from, to, 1)) }
	}
	for name, change := range map[string]func(*lab){
		"stage 1":           func(l *lab) { l.adapter.stage1 = func(labrunner.Plan) error { return errors.New("not passed") } },
		"not a record":      func(l *lab) { l.pin(t, "deployment", "yes") },
		"another schema":    swap("-v1", "-v2"),
		"another run":       swap(`"run_id":"run"`, `"run_id":"old"`),
		"another candidate": func(l *lab) { l.pin(t, "candidate", "another binary") },
		"another address":   swap("192.0.2.20", "192.0.2.21"),
		"another guest":     swap(`"r0"`, `"r1"`),
		"another port":      func(l *lab) { l.req.Plan.Live.Volumes[0].HostSSH.Port = 2022 },
		"another user":      func(l *lab) { l.req.Plan.Live.Volumes[0].GuestSSH.User = "root" },
		"another host key":  func(l *lab) { l.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(9)+"\n") },
		"no port":           swap(`"owner_port":2222,`, ``),
		"one machine more":  swap(`"machines":[`, `"machines":[{"guest":"r9"},`),
		"unknown field":     swap(`{"schema"`, `{"note":"","schema"`),
		"named twice":       swap(`{"schema"`, `{"Run_ID":"run","schema"`),
		"machine twice":     swap(`{"guest":"r0"`, `{"guest":"r9","Guest":"r0"`),
		"port twice":        swap(`"owner_port":2222`, `"owner_port":2022,"owner_port":2222`),
		"expired":           func(l *lab) { l.req.Plan.Expires = time.Now().Add(-time.Second) },
		"not begun":         func(l *lab) { l.req.Plan.Created = time.Now().Add(time.Minute) },
		"changed file": func(l *lab) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(l.adapter.ssh), "deployment"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for _, operation := range []string{"preflight", "L01"} {
			l := labWithAgent(t, operation)
			change(l)
			r, err := l.run(t)
			if err != nil || r.Success || !r.Terminal || len(l.calls(t)) != 0 || strings.Contains(strings.Join(r.Checks, " "), "pinned-ssh") ||
				!strings.Contains(r.Message, "stage1-candidate-pass (") && !strings.Contains(r.Message, "deployment-authorized (") {
				t.Errorf("%s, %s: %+v, %v, %q", operation, name, r, err, l.calls(t))
			}
		}
	}
}

// Cleanup is not stranded by an expired plan, but needs the authorization too.
func TestCleanupMayFollowExpiry(t *testing.T) {
	l := newLab(t, "L01")
	l.req.Plan.Expires = time.Now().Add(-time.Second)
	for phase, want := range map[string]bool{"test": false, "cleanup": true} {
		l.req.Step.Phase = phase
		if got := l.adapter.authorize(l.req, findings{observed: map[string]map[string]any{}, missing: map[string][]string{}}); got != want {
			t.Errorf("%s: %v", phase, got)
		}
	}
	l.pin(t, "deployment", "no")
	if l.adapter.authorize(l.req, findings{observed: map[string]map[string]any{}, missing: map[string][]string{}}) {
		t.Error("cleanup without an authorization")
	}
}

func TestPreflightRefusals(t *testing.T) {
	const binary, version = "host sha256 -q /usr/local/bin/homelabfs", "host /usr/local/bin/homelabfs -version"
	const memory, disk = "host sysctl -n hw.pagesize vm.stats.vm.v_free_count", "host df -Pk /var/db/homelabfs-smoke"
	const mounts = "guest cat /proc/self/mountinfo"
	const boot, place, pool = "host " + bootQuery, "host " + placeQuery + labrunner.SmokeHostRoot, "host " + poolQuery + "zroot"
	for name, tc := range map[string]struct {
		command     string
		answer      answer
		check, want string
	}{
		"guest is FreeBSD":  {"guest uname -s", answer{out: "FreeBSD\n"}, "pinned-ssh", "says that it is"},
		"host is Linux":     {"host uname -s", answer{out: "Linux\n"}, "pinned-ssh", "says that it is"},
		"another kernel":    {"guest uname -r", answer{out: "5.14.0-other\n"}, "versions", "5.14.0-other"},
		"two lines":         {"guest uname -r", answer{out: "5.14.0-test\nx\n"}, "versions", "one line"},
		"another package":   {"guest " + packageQuery, answer{out: "a-0:1-1.x\nb-0:2-1.x\n"}, "versions", "with packages"},
		"no rpm":            {"guest " + packageQuery, answer{exit: 127}, "versions", "status 127"},
		"cut package list":  {"guest " + packageQuery, answer{out: "a-0:1-1.x\nb-0"}, "versions", "cut"},
		"another binary":    {binary, answer{out: digest("other") + "\n"}, "versions", "the candidate has"},
		"no binary":         {binary, answer{exit: 1}, "versions", "status 1"},
		"another version":   {version, answer{out: "v2\n"}, "versions", "the candidate is"},
		"little memory":     {memory, answer{out: "4096\n1048575\n"}, "headroom", "the plan needs"},
		"negative memory":   {memory, answer{out: "4096\n-1\n"}, "headroom", "plausible"},
		"one memory value":  {memory, answer{out: "4096\n"}, "headroom", "want 2"},
		"huge memory":       {memory, answer{out: "4096\n9223372036854775807\n"}, "headroom", "plausible"},
		"little disk":       {disk, answer{out: "h\nz 1 1 1048575 1% /\n"}, "headroom", "the plan needs"},
		"negative disk":     {disk, answer{out: "h\nz 1 1 -5 1% /\n"}, "headroom", "plausible"},
		"memory disk":       {disk, answer{out: "h\n/dev/md0 1 1 1048576 1% /\n"}, "headroom", "memory disk"},
		"tmpfs":             {disk, answer{out: "h\ntmpfs 1 1 1048576 1% /\n"}, "headroom", "memory disk"},
		"no directory":      {disk, answer{exit: 1}, "headroom", "status 1"},
		"two disks":         {disk, answer{out: "h\nz 1 1 1048576 1% /\nz 1 1 1048576 1% /\n"}, "headroom", "disk"},
		"mounted already":   {mounts, answer{out: otherLine + "40 22 0:52 / " + labMount + " rw - nfs x rw\n"}, "health-before", "1 mounts"},
		"empty mount table": {mounts, answer{}, "health-before", "empty or cut"},
		"no boot ID":        {boot, answer{}, "health-before", "does not say which boot"},
		"half a boot ID":    {boot, answer{out: " 01 02 03 04 05 06 07 08\n"}, "health-before", "does not say which boot"},
		"boot ID of zeros":  {boot, answer{out: strings.Repeat(" 00", 16) + "\n"}, "health-before", "does not say which boot"},
		"UFS":               {place, answer{out: "h\n/dev/ada0p2 ufs 1 1 1 1% /\n"}, "health-before", "not on a ZFS pool"},
		"no pool's name":    {place, answer{out: "h\n/var/x zfs 1 1 1 1% /\n"}, "health-before", "not on a ZFS pool"},
		"no place":          {place, answer{exit: 1}, "health-before", "status 1"},
		"two places":        {place, answer{out: "h\nz zfs 1 1 1 1% /\nz zfs 1 1 1 1% /\n"}, "health-before", "file system of"},
		"degraded pool":     {pool, answer{out: "zroot\tDEGRADED\n  pool: zroot\n state: DEGRADED\n"}, "health-before", "f0: pool zroot is not healthy"},
		"data errors":       {pool, answer{out: "zroot\tONLINE\n  pool: zroot\n state: ONLINE\nerrors: 2 data errors, use '-v' for a list\n"}, "health-before", "2 data errors"},
		"another pool":      {pool, answer{out: "tank\tONLINE\npool 'tank' is healthy\n"}, "health-before", "pool zroot is not healthy"},
		"no answer of ZFS":  {pool, answer{exit: 1}, "health-before", "status 1"},
	} {
		l := newLab(t, "preflight")
		if _, ok := l.answers[tc.command]; !ok {
			t.Fatalf("%s: no such command", name)
		}
		l.answers[tc.command] = tc.answer
		r, err := l.run(t)
		_, why, _ := strings.Cut(r.Message, tc.check+" (")
		if err != nil || !r.Terminal || r.Success || slices.Contains(r.Checks, tc.check) || !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q, %q, %v", name, r.Checks, r.Message, err)
		}
		if name == "another binary" && slices.Contains(l.calls(t), version+"\n") {
			t.Error("a binary that is not the candidate was started")
		}
		if tc.check == "pinned-ssh" && len(l.calls(t)) > 2 {
			t.Errorf("%s: a wrong machine was asked more: %q", name, l.calls(t))
		}
	}
}

func TestInventoryProvesWhatTheDaemonAnswers(t *testing.T) {
	l := newLab(t, "L01")
	r, err := l.run(t)
	if err != nil {
		t.Fatal(err)
	}
	wantChecks(t, r, "not proven: replicas-ready ("+noReplicas+")", "live-mount-chain", "nfs-mount-options", "owner-ready", "versions")
	if r.Epoch != 1 || r.Filesystem != "nfs" || r.HostFilesystem != "homelabfs-nfs" || r.NFS == nil || r.NFS.DaemonListen != "172.31.254.1:32049" || labrunner.CheckSmokeMount(l.req.Plan.Live.Volumes[0], r.NFS) != nil {
		t.Errorf("%+v, %+v", r, r.NFS)
	}
	if calls := l.calls(t); calls[len(calls)-1] != labProbe+"\n" {
		t.Errorf("the probe is not the last command: %q", calls)
	}
}

// Without a daemon and a mount that are in order the probe, which opens the mount, does
// not run; and what it reports is judged, not believed.
func TestInventoryProbe(t *testing.T) {
	const nfs, mounts = "host " + daemonBinary + " nfs-status --config " + labConfig, "guest cat /proc/self/mountinfo"
	good := acceptedMount(t)
	inode, device := fmt.Sprintf(`"root_inode":%d`, good.RootInode), fmt.Sprintf(`"device":%q`, good.Device)
	for name, tc := range map[string]struct {
		command, from, to string
		exit              int
		runs              bool
		want              string
	}{
		"daemon in doubt":    {nfs, `"serving":true`, `"serving":false`, 0, false, "mounted root: not looked at"},
		"mount in doubt":     {mounts, ",hard,", ",soft,", 0, false, "mounted root: not looked at"},
		"no inode said":      {nfs, `"root_file_id"`, `"other"`, 0, false, "does not say root_file_id"},
		"inode of an old":    {nfs, fmt.Sprintf(`"root_file_id":%d`, good.RootFileID), `"root_file_id":0`, 0, false, "root inode 0"},
		"another inode":      {labProbe, inode, `"root_inode":7`, 0, true, "mounted root is inode 7"},
		"daemon's own inode": {nfs, fmt.Sprintf(`"root_file_id":%d`, good.RootFileID), `"root_file_id":7`, 0, true, "the daemon exports 7"},
		"another device":     {labProbe, device, `"device":"0:99"`, 0, true, "is now on"},
		"soft now":           {labProbe, `"hard"`, `"soft"`, 0, true, "guest NFS mount"},
		"failed":             {labProbe, `{"checks"`, `{"error":"mount changed","checks"`, 10, true, "status 10: mount changed"},
		"error and status 0": {labProbe, `{"checks"`, `{"error":"x","checks"`, 0, true, "status 0: x"},
		"no mount in it":     {labProbe, `"nfs":`, `"nfs2":`, 0, true, "is now on"},
	} {
		l := newLab(t, "L01")
		a := l.answers[tc.command]
		if !strings.Contains(a.out, tc.from) {
			t.Fatalf("%s: %q is not in %q", name, tc.from, a.out)
		}
		l.answers[tc.command] = answer{out: strings.Replace(a.out, tc.from, tc.to, 1), exit: tc.exit}
		r, err := l.run(t)
		if err != nil || !r.Terminal || r.Success || slices.Contains(r.Checks, "live-mount-chain") || !strings.Contains(r.Message, tc.want) || slices.Contains(l.calls(t), labProbe+"\n") != tc.runs {
			t.Errorf("%s: %q, %q, %v", name, r.Checks, r.Message, err)
		}
	}
}

func TestInventoryRefusals(t *testing.T) {
	nfs, status, inspect := "host "+daemonBinary+" nfs-status --config "+labConfig, "host "+daemonBinary+" status --config "+labConfig, "host "+daemonBinary+" inspect --config "+labConfig
	const mounts = "guest cat /proc/self/mountinfo"
	for name, tc := range map[string]struct {
		command, from, to string
		check, want       string
	}{
		"not serving":       {nfs, `"serving":true`, `"serving":false`, "owner-ready", "does not serve"},
		"closed":            {nfs, `"domain_closed":false`, `"domain_closed":true`, "owner-ready", "does not serve"},
		"another address":   {nfs, `254.1:32049`, `254.9:32049`, "owner-ready", "listens on"},
		"another build":     {nfs, `"binary_sha256":"`, `"binary_sha256":"0`, "versions", "running daemon runs a binary"},
		"no build":          {nfs, `,"binary_sha256":"` + digest("the binary") + `"`, "", "versions", "not proven yet"},
		"an empty build":    {nfs, digest("the binary"), "", "versions", "not proven yet"},
		"another epoch":     {nfs, `"epoch":1`, `"epoch":2`, "owner-ready", "epoch 2"},
		"said twice":        {nfs, `{`, `{"Serving":false,`, "owner-ready", "there twice"},
		"two answers":       {nfs, `{`, `{}{`, "owner-ready", "more than one"},
		"recovering":        {status, "SERVING", "RECOVERING", "owner-ready", "RECOVERING"},
		"writes refused":    {status, `"state"`, `"writes_refused":"dataset-full","state"`, "owner-ready", "dataset-full"},
		"faults":            {status, `"enabled_faults":[]`, `"enabled_faults":["x"]`, "owner-ready", "faults"},
		"two volumes":       {status, `"volumes":[`, `"volumes":[{"volume_id":"u","state":"SERVING","wait_reason":"","source_position":{"volume":"u","generation":"g"}},`, "owner-ready", "2 volumes"},
		"another history":   {inspect, `"generation":"g"`, `"generation":"h"`, "owner-ready", "different volumes"},
		"history of status": {inspect, `"generation":"g"`, `"generation":"at-start"`, "owner-ready", "different volumes"},
		"another source":    {status, `"volume":"v"`, `"volume":"w"`, "owner-ready", "different volumes"},
		"no position":       {status, `"source_position":{"volume":"v","generation":"g","configuration":"c","epoch":1,"sequence":2}`, `"source_position":null`, "owner-ready", "does not say source_position"},
		"name in a volume":  {status, `"state"`, `"State":"BLOCKED","state"`, "owner-ready", "there twice"},
		"another volume":    {inspect, `"volume_id":"v"`, `"volume_id":"w"`, "owner-ready", "different volumes"},
		"another node":      {inspect, `"node_id":"n"`, `"node_id":"m"`, "owner-ready", "different volumes"},
		"no mount":          {mounts, labMount, "/elsewhere", "nfs-mount-options", "0 mounts"},
		"stacked mounts":    {mounts, otherLine, otherLine + "41 40 0:9 / " + labMount + " rw - tmpfs x rw\n", "nfs-mount-options", "2 mounts"},
		"soft mount":        {mounts, ",hard,", ",soft,", "nfs-mount-options", "guest NFS mount"},
		"another server":    {mounts, " 172.31.254.1:/", " 172.31.254.9:/", "nfs-mount-options", "not the approved"},
		"wrong kernel, too": {"guest uname -r", "test", "other", "versions", "5.14.0-other"},
	} {
		l := newLab(t, "L01")
		a := l.answers[tc.command]
		if !strings.Contains(a.out, tc.from) {
			t.Fatalf("%s: %q is not in %q", name, tc.from, a.out)
		}
		a.out = strings.Replace(a.out, tc.from, tc.to, 1)
		l.answers[tc.command] = a
		r, err := l.run(t)
		_, why, _ := strings.Cut(r.Message, tc.check+" (")
		if err != nil || !r.Terminal || r.Success || slices.Contains(r.Checks, tc.check) || !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q, %q, %v", name, r.Checks, r.Message, err)
		}
	}
}

// A binary that is not the candidate is asked nothing, and a daemon that is not there
// is a known failure.
func TestInventoryWithoutTheDaemon(t *testing.T) {
	l := newLab(t, "L01")
	l.answers["host sha256 -q "+daemonBinary] = answer{out: digest("other") + "\n"}
	r, err := l.run(t)
	if err != nil || len(r.Checks) != 0 || r.Success {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, call := range l.calls(t) {
		if strings.HasPrefix(call, "host "+daemonBinary) {
			t.Errorf("asked %s", call)
		}
	}
	l = newLab(t, "L01")
	l.answers["host "+daemonBinary+" nfs-status --config "+labConfig] = answer{exit: 1}
	r, err = l.run(t)
	if err != nil {
		t.Fatal(err)
	}
	wantChecks(t, r, "owner-ready (f0: nfs-status on the host: status 1", "nfs-mount-options")
	if r.Epoch != 0 || r.HostFilesystem != "" {
		t.Errorf("the receipt names a daemon that did not answer: %+v", r)
	}
}

// If the end of any command is unknown there is no receipt, and nothing more is asked.
func TestReadWithUnknownEndGivesNoReceipt(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, operation := range []string{"preflight", "L01"} {
		for command := range labWithAgent(t, operation).answers {
			for _, exit := range []int{124, 255} {
				l := labWithAgent(t, operation)
				a := l.answers[command]
				a.exit = exit
				l.answers[command] = a
				l.write(t)
				ctx := within(t, time.Minute)
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					r, err := l.adapter.handle(ctx, l.req)
					raw, _ := os.ReadFile(l.log)
					calls := slices.Collect(strings.Lines(string(raw)))
					i := slices.Index(calls, command+"\n")
					if len(calls) == 0 || i >= 0 && (!isUncertain(err) || r.Terminal || i != len(calls)-1) || i < 0 && err != nil {
						t.Errorf("%s, %s, status %d: %+v, %v, %q", operation, command, exit, r, err, calls)
					}
				})
			}
		}
	}
}

func TestNoTimeAndNoAgentAreKnownFailures(t *testing.T) {
	l := newLab(t, "L01")
	if _, err := l.run(t); err != nil { // writes the fake
		t.Fatal(err)
	}
	before := len(l.calls(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := l.adapter.handle(ctx, l.req)
	if err != nil || r.Success || !strings.Contains(r.Message, "leaves no time") {
		t.Errorf("%+v, %v", r, err)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	r, err = l.adapter.handle(within(t, time.Minute), l.req)
	if err != nil || r.Success || !strings.Contains(r.Message, "no SSH agent") || len(l.calls(t)) != before {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestOtherOperationsAreNotBuilt(t *testing.T) {
	for _, operation := range []string{"L02", "L03", "L07", "L08", "L09", "L11", "L10"} {
		l := newLab(t, operation)
		l.req.PreserveFailedData = true // only for L10
		r, err := l.run(t)
		want := "is not built"
		if slices.Contains(probeOperations, operation) { // built, and off unless the plan says so
			want = "is off: the plan does not set live.guest_writes"
		} else if operation == "L10" {
			want = "is off: the plan does not set live.failed_run"
		} else if operation == "L07" || operation == "L08" {
			want = "is off: the plan does not set live.replica_inspect"
		}
		if err != nil || !r.Terminal || r.Success || len(r.Checks) != 0 || !strings.Contains(r.Message, want) || len(l.calls(t)) != 0 {
			t.Errorf("%s: %+v, %v", operation, r, err)
		}
	}
}

// The remote shell hands rpm the format as it is written here.
func TestPackageQueryPassesAShell(t *testing.T) {
	bin := t.TempDir()
	if err := writeProgram(filepath.Join(bin, "rpm"), "#!/bin/sh\nprintf '%s\\n' \"$@\"\n"); err != nil {
		t.Fatal(err)
	}
	f := newFake(t, "L01", "PATH='"+bin+"':$PATH exec sh -c \"$remote\"")
	out, err := f.read(within(t, time.Minute), Guest, "packages", packageQuery)
	if want := "-qa\n--qf\n%{NAME}-%{EPOCHNUM}:%{VERSION}-%{RELEASE}.%{ARCH}\\n\n"; err != nil || out != want {
		t.Fatalf("rpm got %q, want %q, %v", out, want, err)
	}
}

func TestDaemonPathComesOnlyFromASmokeVolume(t *testing.T) {
	f := newFake(t, "L01", "exit 0")
	for _, v := range []labrunner.SmokeVolume{{ID: "a;b", HostDir: labrunner.SmokeHostDir("run", "a;b")}, {ID: "a", HostDir: "/etc"},
		{ID: "a", HostDir: "/var/run/homelabfs/smoke/a"}, {ID: "a", HostDir: labrunner.SmokeHostDir("old", "a")}, {}} {
		f.req.Plan.RunID = "run"
		_, err := f.daemon(within(t, time.Minute), v)
		wantRefused(t, err, "not a smoke volume")
	}
	if len(f.calls(t)) != 0 {
		t.Error("ssh ran")
	}
}

// Preflight says it before anything is made: the whole budget and the floor beyond it must be
// free, and a plan that wants the daemon's facts must have a floor.
func TestPreflightKnowsTheFloor(t *testing.T) {
	const disk = 1 << 30 // of the plan
	for name, tc := range map[string]struct {
		free, floor int64
		facts       bool
		want        string
	}{
		"no floor":            {disk, 0, false, ""},
		"just enough":         {disk + 1<<20, 1 << 20, true, ""},
		"a KiB too few":       {disk + 1<<20 - 1024, 1 << 20, true, "could not keep live.min_free_bytes, 1048576"},
		"only the floor":      {disk, disk, true, "could not keep live.min_free_bytes"},
		"without the facts":   {disk, 1, false, "could not keep live.min_free_bytes"},
		"the highest":         {disk * 5, 1<<63 - 1, true, "could not keep live.min_free_bytes"},
		"facts and no floor":  {disk, 0, true, noFloor},
		"not even the budget": {disk - 1024, 1, true, "the plan needs"},
	} {
		l := newLab(t, "preflight")
		l.req.Plan.Live.MinFreeBytes, l.req.Plan.Live.DaemonFacts = tc.floor, tc.facts
		l.answers["host df -Pk /var/db/homelabfs-smoke"] = answer{out: fmt.Sprintf("Filesystem 1024-blocks Used Available Capacity Mounted on\nzroot/var 9999999 1 %d 1%% /var\n", tc.free>>10)}
		r, err := l.run(t)
		if err != nil || slices.Contains(r.Checks, "headroom") != (tc.want == "") || !strings.Contains(r.Message, tc.want) {
			t.Errorf("%s: %q, %q, %v", name, r.Checks, r.Message, err)
		}
	}
}

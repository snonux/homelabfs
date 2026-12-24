package labrunner

import (
	"context"
	"encoding/json"
	"errors"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"os"
	"strings"
	"testing"
	"time"
)

// smokeMounts is tools/lab/testdata/smoke-nfs-mounts.json, which the guest
// probe's tests read as well.
type smokeMounts struct {
	Server   string
	Port     int
	Accepted json.RawMessage
	Refused  []struct {
		Name string
		Set  json.RawMessage
	}
}

func readSmokeMounts(t *testing.T) smokeMounts {
	t.Helper()
	raw, err := os.ReadFile("../../tools/lab/testdata/smoke-nfs-mounts.json")
	if err != nil {
		t.Fatal(err)
	}
	var m smokeMounts
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Refused) < 30 {
		t.Fatalf("only %d refused mounts", len(m.Refused))
	}
	return m
}

// smokeMount is the accepted mount of the fixture with set applied to it.
func smokeMount(t *testing.T, m smokeMounts, set json.RawMessage) *SmokeNFSMount {
	t.Helper()
	mount := &SmokeNFSMount{DaemonListen: "172.31.254.1:32049"}
	for _, raw := range []json.RawMessage{m.Accepted, set} {
		if raw == nil {
			continue
		}
		if err := json.Unmarshal(raw, mount); err != nil {
			t.Fatal(err)
		}
	}
	return mount
}

// runWithReceipt gives one step's receipt, changed, to the driver.
func runWithReceipt(t *testing.T, step string, change func(*SmokeReceipt)) error {
	t.Helper()
	p, _, _ := liveFixture(t)
	r := liveReceipt(t, p, step)
	change(&r)
	_, err := RunSmokeStep(context.Background(), p, step, &fakeSmokeAdapter{receipt: r})
	return err
}

func TestSmokeMountRefusals(t *testing.T) {
	m := readSmokeMounts(t)
	v := SmokeVolume{NFSServer: m.Server, NFSPort: m.Port}
	if err := CheckSmokeMount(v, smokeMount(t, m, nil)); err != nil {
		t.Fatalf("the deployed mount is refused: %v", err)
	}
	for _, tc := range m.Refused {
		t.Run(tc.Name, func(t *testing.T) {
			if err := CheckSmokeMount(v, smokeMount(t, m, tc.Set)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	// What only the host can say.
	for _, listen := range []string{"", "172.31.254.1:32050", "172.31.254.9:32049", "0.0.0.0:32049"} {
		bad := smokeMount(t, m, nil)
		bad.DaemonListen = listen
		if err := CheckSmokeMount(v, bad); err == nil {
			t.Errorf("accepted a daemon that listens on %q", listen)
		}
	}
}

// A plan names no IPv6 server, because the mount that a kernel then lists
// (proto=tcp6, mountproto=tcp6) is refused.
func TestSmokeMountOverIPv6(t *testing.T) {
	p, _, _ := liveFixture(t)
	p.Live.Volumes[0].NFSServer = "fd00::1"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "must be IPv4") {
		t.Errorf("plan with an IPv6 server: %v", err)
	}
	m := readSmokeMounts(t)
	raw := strings.NewReplacer("172.31.254.1:/", "[fd00::1]:/", "172.31.254.1", "fd00::1", "proto=tcp", "proto=tcp6").Replace(string(m.Accepted))
	m.Accepted = json.RawMessage(raw)
	mount := smokeMount(t, m, nil)
	mount.DaemonListen = "[fd00::1]:32049"
	if shown := strings.Join(mount.SuperOptions, ","); !strings.Contains(shown, ",proto=tcp6,") || !strings.Contains(shown, ",mountproto=tcp6,") {
		t.Fatalf("not the kernel's form: %s", shown)
	}
	if err := CheckSmokeMount(SmokeVolume{NFSServer: "fd00::1", NFSPort: m.Port}, mount); err == nil || !strings.Contains(err.Error(), "proto=tcp") {
		t.Errorf("mount over IPv6: %v", err)
	}
}

func TestLivePlanRefusesUnsafeNFSEndpoint(t *testing.T) {
	for name, change := range map[string]func(*SmokeVolume){
		"no server":           func(v *SmokeVolume) { v.NFSServer = "" },
		"name":                func(v *SmokeVolume) { v.NFSServer = "f0" },
		"public":              func(v *SmokeVolume) { v.NFSServer = "192.0.2.1" },
		"loopback":            func(v *SmokeVolume) { v.NFSServer = "127.0.0.1" },
		"wildcard":            func(v *SmokeVolume) { v.NFSServer = "0.0.0.0" },
		"IPv4 in IPv6":        func(v *SmokeVolume) { v.NFSServer = "::ffff:172.31.254.1" },
		"zone":                func(v *SmokeVolume) { v.NFSServer = "fd00::1%em0" },
		"other spelling":      func(v *SmokeVolume) { v.NFSServer = "FD00::1" },
		"no port":             func(v *SmokeVolume) { v.NFSPort = 0 },
		"host NFS port":       func(v *SmokeVolume) { v.NFSPort = 2049 },
		"privileged port":     func(v *SmokeVolume) { v.NFSPort = 111 },
		"port out of range":   func(v *SmokeVolume) { v.NFSPort = 32049 + 65536 },
		"export of 9p's time": func(v *SmokeVolume) { v.Export = v.ID },
	} {
		t.Run(name, func(t *testing.T) {
			p, _, _ := liveFixture(t)
			change(&p.Live.Volumes[0])
			if err := p.Validate(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

// The driver judges the mount in the receipt of every step on a mounted volume,
// not only in L01's, and takes nothing of the 9p protocol.
func TestSmokeReceiptNeedsTheNFSMount(t *testing.T) {
	for name, change := range map[string]func(*SmokeReceipt){
		"no mount":        func(r *SmokeReceipt) { r.NFS = nil },
		"soft":            func(r *SmokeReceipt) { r.NFS.SuperOptions = append(r.NFS.SuperOptions, "soft") },
		"9p":              func(r *SmokeReceipt) { r.Filesystem = "9p" },
		"NFSv4":           func(r *SmokeReceipt) { r.Filesystem = "nfs4" },
		"NFSv4, said so":  func(r *SmokeReceipt) { r.Filesystem, r.NFS.Type = "nfs4", "nfs4" },
		"9p, said so":     func(r *SmokeReceipt) { r.Filesystem, r.NFS.Type = "9p", "9p" },
		"host FUSE mount": func(r *SmokeReceipt) { r.HostFilesystem = "homelabfs-fuse" },
		"host NFS server": func(r *SmokeReceipt) { r.HostFilesystem = "nfsd" },
		"old protocol":    func(r *SmokeReceipt) { r.Protocol = "hfs-live-v1" },
	} {
		for _, step := range []string{"create-0", "L01-0", "L02-0", "L07-0"} {
			t.Run(name+"/"+step, func(t *testing.T) {
				if err := runWithReceipt(t, step, func(*SmokeReceipt) {}); err != nil {
					t.Fatalf("unchanged receipt: %v", err)
				}
				if err := runWithReceipt(t, step, change); err == nil {
					t.Fatal("accepted")
				}
			})
		}
	}
	if err := runWithReceipt(t, "L01-0", func(r *SmokeReceipt) {
		r.Checks[1] = "9p-capabilities"
		r.Evidence["9p-capabilities"] = json.RawMessage(`{"version":"9p2000.L"}`)
	}); err == nil {
		t.Fatal("a 9p check passed L01")
	}
}

// After a failed run a wrong mount does not block its own normal unpublication;
// a clean run's cleanup still has to show the approved one.
func TestSmokeCleanupJudgesTheMountOnlyAfterACleanRun(t *testing.T) {
	soft := func(r *SmokeReceipt) { r.NFS.SuperOptions = append(r.NFS.SuperOptions, "soft") }
	run := func(fail error, receipt func(*testing.T, Plan) SmokeReceipt, change func(*SmokeReceipt)) string {
		p, a, now := liveFixture(t)
		r := receipt(t, p)
		change(&r)
		f := &liveCleanupExecutor{adapter: &fakeSmokeAdapter{receipt: r}}
		if fail != nil {
			f.forward = fakeExecutor{fail: map[string]error{"L01-0": fail}}
		}
		report, _ := (Runner{Executor: f, Now: func() time.Time { return now }}).Run(context.Background(), p, a, false, nil)
		return report.Results[len(report.Results)-1].Status
	}
	clean := func(t *testing.T, p Plan) SmokeReceipt { return liveReceipt(t, p, "L10-0") }
	failed := &Error{Category: "assertion", Err: errors.New("mounted soft")}
	if got := run(failed, preservedReceipt, soft); got != "passed" {
		t.Errorf("failed run: cleanup %s", got)
	}
	if got := run(nil, clean, soft); got != "failed" {
		t.Errorf("clean run: cleanup %s", got)
	}
	absent := func(r *SmokeReceipt) {
		r.RetainedVolumes[0].Exists, r.RetainedVolumes[0].UsedBytes = false, 0
		r.Epoch, r.Filesystem, r.HostFilesystem = 0, "", ""
	}
	if got := run(failed, preservedReceipt, absent); got != "failed" {
		t.Errorf("an absent volume with a mount: cleanup %s", got)
	}
}

// The adapter writes both into the daemon's configuration, so a plan must not name what the
// daemon refuses.
func TestLivePlanHoldsClientAndQuotaToTheDaemon(t *testing.T) {
	for _, client := range []string{"", "r0", "192.0.2.10", "127.0.0.1", "fd00::2", "::ffff:172.31.254.100", "172.31.254.1", "0.0.0.0"} {
		p, _, _ := liveFixture(t)
		p.Live.Volumes[0].NFSClient = client
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "live NFS client") {
			t.Errorf("client %q: %v", client, err)
		}
	}
	p, _, _ := liveFixture(t)
	v := p.Live.Volumes[0]
	for _, bytes := range []int64{1, 1 << 20, 4<<20 - 1, 4 << 20, 4<<20 + 1, 5 << 20, 64 << 20, 128 << 20, 129 << 20} {
		v.MaxBytes = bytes
		_, want := nfsbudget.New(bytes)
		if err := checkSmokeServer(v); (err == nil) != (want == nil) {
			t.Errorf("%d bytes: %v, the daemon says %v", bytes, err, want)
		}
	}
}

// The admin socket's name must fit (FreeBSD: 103 bytes), whatever the run is called.
func TestSmokeControlDir(t *testing.T) {
	dir := SmokeControlDir("live1", "hfs-smoke-live1-f0")
	if want := "/var/run/homelabfs-smoke/281126dc7a8f"; dir != want {
		t.Errorf("%s, want %s", dir, want)
	}
	if socket := dir + "/admin-" + strings.Repeat("x", 36) + ".sock"; len(socket) > 103 {
		t.Errorf("%d bytes", len(socket))
	}
	if dir == SmokeControlDir("live1", "hfs-smoke-live1-f1") || dir == SmokeControlDir("live2", "hfs-smoke-live1-f0") {
		t.Error("two volumes share a directory")
	}
}

package nativesuite

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The test binary is hfs-native for Start: it runs a supervisor.
func TestMain(m *testing.M) {
	if len(os.Args) > 8 && os.Args[1] == "supervise" {
		g := Guest{Root: os.Args[3]}
		if err := g.Supervise(os.Args[5], os.Args[7], os.Args[9:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// nodeInit stands for `homelabfs node-init --control DIR`.
const nodeInit = `#!/bin/sh
mkdir "$3" || exit 1
read -r id </proc/sys/kernel/random/uuid
echo "{\"node_id\":\"$id\"}" | tee "$3/node.json"
`

// guests makes a run and unpacks it into three roots, as the driver does.
func guests(t *testing.T) [Nodes]Guest {
	t.Helper()
	if _, err := os.Stat("/proc/sys/kernel/random/uuid"); err != nil {
		t.Skip("no random UUID from the kernel here")
	}
	// A short path: a socket's has at most 107 bytes.
	dir, err := os.MkdirTemp("", "ns")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	homelabfs := filepath.Join(dir, "homelabfs")
	if err := os.WriteFile(homelabfs, []byte(nodeInit), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Make(filepath.Join(dir, "conf"), "native-suite-20270102-r1", homelabfs); err != nil {
		t.Fatal(err)
	}
	var out [Nodes]Guest
	for n := range out {
		root := filepath.Join(dir, "g"+string(rune('0'+n)))
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(nodeFolder(filepath.Join(dir, "conf"), n), filepath.Join(root, "conf")); err != nil {
			t.Fatal(err)
		}
		if out[n], err = OpenGuest(root); err != nil {
			t.Fatal(err)
		}
		if out[n].Self != n || out[n].Check() != nil {
			t.Fatalf("guest %d is %d: %v", n, out[n].Self, out[n].Check())
		}
	}
	return out
}

func TestMakeCertificatesAndNoCAKey(t *testing.T) {
	g := guests(t)
	ca, err := os.ReadFile(g[0].conf("ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("no CA certificate")
	}
	for n := range g {
		for name, usage := range map[string]x509.ExtKeyUsage{"etcd": x509.ExtKeyUsageServerAuth, "daemon": x509.ExtKeyUsageClientAuth} {
			pair, err := tls.LoadX509KeyPair(g[n].conf(name+".crt"), g[n].conf(name+".key"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pair.Leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
				t.Errorf("node %d, %s: %v", n, name, err)
			}
		}
		keys, err := filepath.Glob(g[n].conf("*.key"))
		if err != nil || len(keys) != 2 {
			t.Errorf("node %d has the keys %v, want its etcd's and its daemon's", n, keys)
		}
	}
}

func TestAuthorityEncodes(t *testing.T) {
	g := guests(t)[0]
	a, b := derived("a").String(), derived("b").String()
	auth, err := g.Authority(0, 1, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := record.EncodeNormalAuthority(auth); err != nil {
		t.Error(err)
	}
	for _, bad := range []struct{ a, b string }{{"", b}, {a, "none"}} {
		if _, err := g.Authority(0, 1, bad.a, bad.b); err == nil {
			t.Errorf("incarnations %q and %q are accepted", bad.a, bad.b)
		}
	}
	if _, err := g.Authority(0, 3, a, b); err == nil {
		t.Error("node 3 is accepted")
	}
}

func TestSeedAndInspectAgree(t *testing.T) {
	g := guests(t)[1]
	if err := g.Prepare("delivery"); err != nil {
		t.Fatal(err)
	}
	if err := g.Prepare("delivery"); err == nil {
		t.Error("a part's state is prepared twice")
	}
	seed, err := g.Seed(t.Context(), "delivery", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Seed(t.Context(), "delivery", 1, 7); err == nil {
		t.Error("a journal is seeded twice")
	}
	held, err := g.Inspect(t.Context(), "delivery")
	if err != nil {
		t.Fatal(err)
	}
	want := OnDisk{Origin: 1, Journal: seed.Journal, Frames: 7, SHA256: seed.SHA256}
	if len(held) != 1 || held[0] != want {
		t.Errorf("on disk %v, want %v", held, want)
	}
}

// A node keeps the streams of others in a tree of its own beside its stream's. The copy
// here is the seed of node 1, moved the way the receiver lays it out.
func TestInspectListsTheCopies(t *testing.T) {
	g := guests(t)
	var seeds [2]Seed
	for n := range seeds {
		if err := g[n].Prepare("delivery"); err != nil {
			t.Fatal(err)
		}
		var err error
		if seeds[n], err = g[n].Seed(t.Context(), "delivery", 1, uint64(3+n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(filepath.Join(g[1].journals("delivery"), "origin-v3"), filepath.Join(g[0].journals("delivery"), "replica-v3")); err != nil {
		t.Fatal(err)
	}
	held, err := g[0].Inspect(t.Context(), "delivery")
	if err != nil {
		t.Fatal(err)
	}
	want := []OnDisk{{Origin: 0, Journal: seeds[0].Journal, Frames: 3, SHA256: seeds[0].SHA256}, {Origin: 1, Journal: seeds[1].Journal, Frames: 4, SHA256: seeds[1].SHA256}}
	if !slices.Equal(held, want) {
		t.Errorf("on disk %v, want %v", held, want)
	}
	if err := (copies{}).Unlink(t.Context(), "origin-v3/x"); err == nil {
		t.Error("the copies can be written")
	}
	if _, err := (copies{}).Open(t.Context(), "origin-v3/x", os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		t.Error("the copies can be written")
	}
}

// The driver goes on right after the look that satisfied a wait, so the judge has to find
// that look in the record.
func TestWaitLeavesItsLooks(t *testing.T) {
	g := guests(t)[0]
	t.Cleanup(func() { _ = g.EndAll() })
	if err := g.Prepare("sessions"); err != nil {
		t.Fatal(err)
	}
	if err := g.Start("sessions", "daemon", []string{"/bin/sleep", "60"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := g.Wait(ctx, "sessions", "delivered"); !errors.Is(err, errNotSeen) {
		t.Fatalf("wait: %v", err)
	}
	looks, err := readLines[Sample](filepath.Join(g.partDir("sessions"), "observe.jsonl"))
	if err != nil || len(looks) == 0 || looks[0].Err == "" {
		t.Errorf("the record has %v (%v), want the look at a daemon that does not answer", looks, err)
	}
}

func events(t *testing.T, g Guest, part string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(g.partDir(part), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func lastEvent(t *testing.T, g Guest, part string) Event {
	t.Helper()
	all, err := readLines[Event](filepath.Join(g.partDir(part), "events.jsonl"))
	if err != nil || len(all) == 0 {
		t.Fatalf("%v %v", all, err)
	}
	return all[len(all)-1]
}

// A root too long for a socket is refused by name before anything is made there.
func TestARootTooLongForASocketIsRefused(t *testing.T) {
	g := Guest{Root: filepath.Join(t.TempDir(), strings.Repeat("r", 120))}
	for what, err := range map[string]error{
		"supervisor": g.Start("p", "echo", []string{"/nonexistent"}),
		"admin":      g.StartDaemon("p", ""),
	} {
		if err == nil || !strings.Contains(err.Error(), "socket") || !strings.Contains(err.Error(), g.Root) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := os.Lstat(g.Root); !os.IsNotExist(err) {
		t.Errorf("something was made: %v", err)
	}
}

func TestSupervisorKillAndEnd(t *testing.T) {
	g := Guest{Root: guests(t)[0].Root}
	t.Cleanup(func() { _ = g.EndAll() })
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip(err)
	}
	for range 5 { // the answer to a KILL must not get lost with the supervisor
		if err := g.Start("p", "echo", []string{sleep, "60"}); err != nil {
			t.Fatal(err)
		}
		if err := g.Start("p", "echo", []string{sleep, "60"}); err == nil {
			t.Fatal("a second one starts")
		}
		if err := g.Signal("echo", "KILL"); err != nil {
			t.Fatal(err)
		}
		if e := lastEvent(t, g, "p"); e.What != "exit" || e.Signal != "killed" || !e.Asked {
			t.Fatalf("last event %+v", e)
		}
	}
	if err := g.Start("p", "echo", []string{sleep, "60"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"STOP", "END"} {
		if _, err := g.ask("echo", s); err != nil { // END continues a stopped one first
			t.Fatalf("%s: %v", s, err)
		}
	}
	if e := lastEvent(t, g, "p"); e.What != "exit" || e.Signal != "terminated" || !e.Asked {
		t.Errorf("last event %+v", e)
	}
	if err := g.End("echo"); err != nil {
		t.Errorf("the end of one that ended: %v", err)
	}
}

func TestSupervisorSeesADeathNobodyAskedFor(t *testing.T) {
	g := Guest{Root: guests(t)[0].Root}
	if err := g.Start("p", "daemon", []string{"/bin/sh", "-c", "echo panic; exit 3"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(events(t, g, "p"), `"exit"`) {
		if time.Now().After(deadline) {
			t.Fatal("no exit event")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e := lastEvent(t, g, "p"); e.Code != 3 || e.Asked {
		t.Errorf("event %+v", e)
	}
	if err := g.Start("p", "daemon", []string{"/nonexistent"}); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Errorf("a missing program: %v", err)
	}
}

func TestWaitEndsWithTheDaemon(t *testing.T) {
	g := guests(t)[0]
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	begun := time.Now()
	if _, err := g.Wait(ctx, "sessions", "ready"); err == nil || time.Since(begun) > 20*time.Second {
		t.Errorf("a wait for a daemon that does not run: %v after %v", err, time.Since(begun))
	}
}

func TestReadyIsOfTheRunningLifetime(t *testing.T) {
	starts := []Event{{T: at(1), What: "start", Name: "daemon"}, {T: at(5), What: "start", Name: "etcd"}, {T: at(10), What: "start", Name: "daemon"}}
	lines := []daemonLine{{Time: at(2), Ready: true}, {Time: at(12), Ready: true}, {Time: at(20)}}
	for sec, want := range map[int]bool{1: false, 3: true, 9: true, 11: false, 13: true, 21: false} {
		if got := readyAt(starts, lines, at(sec)); got != want {
			t.Errorf("second %d: %v, want %v", sec, got, want)
		}
	}
}

func TestReadLinesDropsATornLine(t *testing.T) {
	name := filepath.Join(t.TempDir(), "x.jsonl")
	if err := os.WriteFile(name, []byte("{\"what\":\"stage\"}\n{\"wh"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readLines[Event](name); err != nil || len(got) != 1 {
		t.Errorf("%v %v", got, err)
	}
}

// A disk that was full for a moment leaves half a line in between. The rest still counts, and
// the judge hears of it.
func TestADamagedLineSpoilsOnlyItsNode(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, goodDelivery().p)
	name := filepath.Join(dir, "parts", "delivery", "node1", "observe.jsonl")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, append([]byte("{\"t\n"), raw...), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPart(dir, "delivery")
	if err != nil || !strings.Contains(p.Nodes[1].Damaged, "observe.jsonl: line 1") || len(p.Nodes[1].Samples) != 2 || p.Nodes[0].Damaged != "" {
		t.Errorf("%v: %q, %d samples, node 0 %q", err, p.Nodes[1].Damaged, len(p.Nodes[1].Samples), p.Nodes[0].Damaged)
	}
	if v := Judge(partNamed(t, "delivery"), p, goodServices()); v.Word != Inconclusive {
		t.Errorf("%s %q", v.Word, v.Why)
	}
}

// Nobody can write down that a process began: then it must not run on unseen.
func TestAStartThatCannotBeRecordedLeavesNoProcess(t *testing.T) {
	g := Guest{Root: guests(t)[0].Root}
	if err := os.MkdirAll(filepath.Join(g.partDir("p"), "events.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	pid := filepath.Join(g.Root, "pid")
	if err := g.Start("p", "daemon", []string{"/bin/sh", "-c", "echo $$ >" + pid + "; exec sleep 60"}); err == nil {
		_ = g.EndAll()
		t.Fatal("no error")
	}
	raw, err := os.ReadFile(pid)
	if err != nil {
		return // it was killed before its first step
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err == nil && syscall.Kill(n, 0) == nil {
		t.Errorf("process %d runs", n)
	}
}

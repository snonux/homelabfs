package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/testport"
)

// labProcesses are milestone M1 as an operator has it: three daemons of their
// own, started from configuration files, with a real etcd, and the test client
// as a fourth program. Nothing of the daemons runs in this process.
type labProcesses struct {
	leads int // the node that is A: 0, but behind a takeover
	*catchUpCluster
	bin     string
	daemons [4]*exec.Cmd // the last one is of a fourth node
	exits   [4]chan error
}

func labBuild(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "go", "build", "-o", dir+"/", "./cmd/homelabfs", "./cmd/hfs-m1-client")
	c.Dir = "../.."
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return dir
}

// reservedPorts are two free ports below 1024, which the client must use.
func reservedPorts(t *testing.T) (ports [2]string) {
	t.Helper()
	found := 0
	for p := 1023; p > 600 && found < 2; p-- {
		l, err := net.Listen("tcp4", "127.0.0.1:"+itoa(p))
		if errors.Is(err, os.ErrPermission) {
			t.Skip("no reserved ports: this test needs root, or root of a network namespace")
		}
		if err != nil {
			continue
		}
		_ = l.Close()
		ports[found] = l.Addr().String()
		found++
	}
	if found < 2 {
		t.Fatal("no two free reserved ports")
	}
	return ports
}

func startLabProcesses(t *testing.T) *labProcesses {
	t.Helper()
	e := startEtcdMembers(t, 1)
	p := &labProcesses{catchUpCluster: &catchUpCluster{serveCluster: newServeCluster(t)}, bin: labBuild(t)}
	ca, cert, key := e.pki.client(t)
	for m := range p.configs {
		c := &p.configs[m]
		withLabNFS(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = e.endpoints, ca, cert, key
		writeAllOrigin(t, configName(*c), *c)
	}
	livePolicy(t, e.client(coord.Operator), p.serveCluster)
	for m := range p.configs {
		p.launch(m)
	}
	t.Cleanup(func() {
		for m := range p.configs {
			_ = p.daemons[m].Process.Kill() // of a test that failed
			if t.Failed() {
				t.Logf("daemon %d:\n%s", m, p.logs[m].String())
			}
		}
	})
	return p
}

func (p *labProcesses) launch(m int) {
	p.t.Helper()
	p.track(m, exec.Command(filepath.Join(p.bin, "homelabfs"), "replication-serve", "--config", configName(p.configs[m]))) //nolint:gosec // built above
}

// track starts c as daemon m and keeps its log and its end.
func (p *labProcesses) track(m int, c *exec.Cmd) {
	p.t.Helper()
	p.logs[m] = &syncBuffer{}
	c.Stdout, c.Stderr = p.logs[m], p.logs[m]
	if err := c.Start(); err != nil {
		p.t.Fatal(err)
	}
	p.daemons[m], p.exits[m] = c, make(chan error, 1)
	go func() { p.exits[m] <- c.Wait() }()
}

func (p *labProcesses) command(args ...string) {
	p.t.Helper()
	if out, err := exec.Command(filepath.Join(p.bin, "homelabfs"), args...).CombinedOutput(); err != nil { //nolint:gosec // built above
		p.t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

// form makes the one authority of the three live daemons and installs it.
func (p *labProcesses) form() record.NormalAuthority {
	p.t.Helper()
	source := filepath.Join(p.t.TempDir(), "private", "source")
	if err := os.Mkdir(filepath.Dir(source), 0o700); err != nil {
		p.t.Fatal(err)
	}
	for m := range p.configs {
		p.await("the admin socket", func() bool {
			_, err := os.Stat(filepath.Join(p.configs[m].ControlDir, serveAdminSocket))
			return err == nil
		})
	}
	p.command("authority-first", "--disposable-validation", "--a", configName(p.configs[0]), "--b", configName(p.configs[1]), "--c", configName(p.configs[2]), "--output", source)
	for _, c := range p.configs {
		p.command(install(configName(c), source)...)
	}
	a, err := readAuthority(source)
	if err != nil {
		p.t.Fatal(err)
	}
	return a
}

// term stops daemon m as an operator does and waits until its process is gone.
func (p *labProcesses) term(m int) {
	p.t.Helper()
	if err := p.daemons[m].Process.Signal(syscall.SIGTERM); err != nil {
		p.t.Fatal(err)
	}
	p.ended(m, 30*time.Second)
}

// ended waits for the end of daemon m, which was told to stop. A that published
// ends with "busy" (serveCluster.published), and so does the node that leads behind a
// takeover (p.leads); no other error may be there.
func (p *labProcesses) ended(m int, limit time.Duration) {
	p.t.Helper()
	select {
	case err := <-p.exits[m]:
		lines := strings.Split(strings.TrimSpace(p.logs[m].String()), "\n")
		if last := lines[len(lines)-1]; err != nil && (m != p.leads || !strings.HasPrefix(last, "homelabfs:") || !strings.HasSuffix(last, ": BUSY") || strings.Contains(last, "lab NFS")) {
			p.t.Errorf("daemon %d: %v: %s", m, err, last)
		}
	case <-time.After(limit):
		p.t.Fatalf("daemon %d does not stop", m)
	}
}

// client runs the test client against the exports of A and C.
func (p *labProcesses) client() {
	p.t.Helper()
	from := reservedPorts(p.t)
	ctx, cancel := context.WithTimeout(p.t.Context(), 90*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, filepath.Join(p.bin, "hfs-m1-client"), "--disposable-validation", "--volume", p.configs[0].VolumeID, //nolint:gosec // built above
		"--a", p.configs[0].AllOriginNFSLabListen, "--c", p.configs[2].AllOriginNFSLabListen, "--a-source", from[0], "--c-source", from[1])
	exchange(p.t, c, func() { p.term(1) })
}

// exchange runs the test client c; at WAIT_B_STOP it calls stopB and says so. It
// requires the four transfers in their order, B's stop in the middle.
func exchange(t *testing.T, c *exec.Cmd, stopB func()) {
	t.Helper()
	stdin, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out := &waitingWriter{line: "WAIT_B_STOP", reached: make(chan struct{})}
	c.Stdout, c.Stderr = out, out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-out.reached:
		stopB()
		if _, err := io.WriteString(stdin, "B_STOPPED\n"); err != nil {
			t.Error(err)
		}
		err = <-done
	case err = <-done:
	}
	if err != nil {
		t.Fatalf("client: %v\n%s", err, out.String())
	}
	said := out.String()
	if strings.Count(said, "verified=") != 4 || !strings.HasSuffix(said, "PASS\n") ||
		strings.Count(said, "from=C to=A") != 2 || strings.Count(said, "from=A to=C") != 2 || strings.Index(said, "WAIT_B_STOP") < strings.Index(said, "verified=2") {
		t.Fatalf("client:\n%s", said)
	}
	t.Logf("client:\n%s", said)
}

// notOver refuses a daemon that calls a good run over.
func (p *labProcesses) notOver(m int) {
	p.t.Helper()
	if strings.Contains(p.logs[m].String(), labOver) {
		p.t.Errorf("daemon %d calls a good run over", m)
	}
}

type waitingWriter struct {
	syncBuffer
	line    string
	reached chan struct{}
	told    bool // the writes come one after the other
}

func (w *waitingWriter) Write(b []byte) (int, error) {
	n, err := w.syncBuffer.Write(b)
	if !w.told && strings.Contains(w.String(), w.line) {
		w.told = true
		close(w.reached)
	}
	return n, err
}

// Milestone M1 on one machine: three programs, one volume, one client. What it
// writes at C it reads at A and the other way round, also after B has stopped.
// C's journal has every change, and a node that starts again stays out.
func TestLabNFSThreeProcesses(t *testing.T) {
	reservedPorts(t) // or skip, before anything is built
	p := startLabProcesses(t)
	a := p.form()
	for _, m := range []int{0, 2} {
		p.await("an export", func() bool { return strings.Contains(p.logs[m].String(), labReady) })
	}
	p.await("B's word", func() bool { return strings.Contains(p.logs[1].String(), labIsB) })
	p.client()
	p.notOver(2) // before A stops: that ends the session, and C may say so
	p.term(0)
	p.notOver(0)
	p.term(2)
	p.journals(a)
	p.launch(2)
	if err := <-p.exits[2]; err == nil || !strings.Contains(p.logs[2].String(), "stays out") {
		t.Fatalf("C started again: %v", err)
	}
}

// journals requires C's own stream to hold the five changes (one CREATE, four
// WRITEs), each with a barrier at its cut. A holds them in memory; its copy on
// disk comes later (all_origin_retention), so this run does not ask for one.
func (p *labProcesses) journals(a record.NormalAuthority) {
	p.t.Helper()
	c := nodeOf(p.t, p.configs[2])
	for m := range 2 { // no client's change goes through A's or B's own origin
		if n, _ := p.changes(m, a, nodeOf(p.t, p.configs[m])); n != 0 {
			p.t.Errorf("daemon %d made %d changes", m, n)
		}
	}
	results, frames := p.changes(2, a, c)
	if results != 5 {
		p.t.Errorf("C has %d results", results)
	}
	var cuts []uint64
	for _, raw := range frames {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			p.t.Fatal(err)
		}
		if b, ok := f.Payload.(record.NormalBarrier); ok {
			cuts = append(cuts, b.Cuts[0].Selected.Slot.Serial)
		}
	}
	if raw, _ := json.Marshal(cuts); string(raw) != "[1,2,3,4,5]" {
		p.t.Errorf("barriers at %s", raw)
	}
}

func (p *labProcesses) changes(m int, a record.NormalAuthority, node record.UUID) (results int, frames [][]byte) {
	p.t.Helper()
	for _, s := range p.streams(m, a, node) {
		frames = append(frames, p.framesOf(m, s)...)
	}
	for _, raw := range frames {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			p.t.Fatal(err)
		}
		if _, ok := f.Payload.(record.NormalResult); ok {
			results++
		}
	}
	return results, frames
}

func (p *labProcesses) streams(m int, a record.NormalAuthority, node record.UUID) []record.OriginStream {
	p.t.Helper()
	disk, err := openJournalRoot(p.t.Context(), filepath.Join(p.configs[m].ControlDir, "normal-journal"))
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	s, err := segment.OriginStreams(p.t.Context(), disk, a.Cluster, a.Volumes[0].Volume, node)
	if err != nil || node == nodeOf(p.t, p.configs[2]) && len(s) != 1 {
		p.t.Fatalf("daemon %d has streams %v, %v", m, s, err)
	}
	return s
}

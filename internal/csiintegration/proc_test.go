//go:build linux

package csiintegration

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"go.etcd.io/etcd/client/pkg/v3/transport"
	"go.etcd.io/etcd/server/v3/embed"
)

// proc is one process of a case. It leads a session of its own, as a service does.
type proc struct {
	l    *lab
	name string
	cmd  *exec.Cmd
	done chan struct{}
	err  error // after done

	mu    sync.Mutex
	lines []string // of standard output
}

// start runs argv in ns, or this test binary in a role. Both outputs are kept in
// the run directory.
func (l *lab) start(ns netns, name, role string, argv ...string) *proc {
	l.t.Helper()
	p := &proc{l: l, name: name, done: make(chan struct{})}
	if role == "" {
		p.cmd = exec.Command(argv[0], argv[1:]...)
	} else {
		self, err := os.Executable()
		must(l.t, err)
		p.cmd = exec.Command(self, argv...)
	}
	p.cmd.Env = append(os.Environ(), envRole+"="+role)
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	log, err := os.OpenFile(l.path(name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	must(l.t, err)
	p.cmd.Stderr = log
	out, err := p.cmd.StdoutPipe()
	must(l.t, err)
	must(l.t, ns.do(p.cmd.Start))
	l.mu.Lock()
	l.procs = append(l.procs, p)
	l.mu.Unlock()
	go func() {
		for s := bufio.NewScanner(out); s.Scan(); {
			_, _ = fmt.Fprintln(log, s.Text())
			p.mu.Lock()
			p.lines = append(p.lines, s.Text())
			p.mu.Unlock()
		}
		p.err = p.cmd.Wait()
		_ = log.Close()
		close(p.done)
	}()
	return p
}

func (p *proc) output() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lines[:len(p.lines):len(p.lines)]
}

func (p *proc) signal(s syscall.Signal) {
	p.l.t.Helper()
	must(p.l.t, p.cmd.Process.Signal(s))
}

// wait waits for the end of a process that was asked to end.
func (p *proc) wait() error {
	select {
	case <-p.done:
		return p.err
	case <-time.After(stopGrace):
		return fmt.Errorf("%s does not end", p.name)
	}
}

func (p *proc) ended() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// killAll ends the process and its session, a supervisor's daemon included.
func (p *proc) killAll() {
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	_ = p.cmd.Process.Kill()
}

const etcdEndpoint = "https://127.0.0.1:2379" // of the hosts' network namespace

func (l *lab) startEtcd() {
	l.t.Helper()
	cert, key := l.pki.issue("etcd", serverFor("127.0.0.1"))
	client, clientKey := l.pki.issue("etcd-client", clientOf(""))
	p := l.start(l.hosts, "etcd", "etcd", l.path("etcd"), cert, key, l.pki.ca)
	l.until("etcd", func() error {
		if p.ended() {
			l.t.Fatal("etcd ended: ", p.err)
		}
		if len(p.output()) == 0 {
			return errors.New("not ready")
		}
		return nil
	})
	l.pki.etcdCert, l.pki.etcdKey = client, clientKey
}

// runEtcd is the role of a claim store: one member that wants client certificates.
func runEtcd(ctx context.Context, args []string) error {
	if len(args) != 4 {
		return errors.New("DIR CERT KEY CA")
	}
	c := embed.NewConfig()
	c.Dir, c.LogLevel, c.Logger, c.LogOutputs = args[0], "error", "zap", []string{"stderr"}
	c.UnsafeNoFsync = true // no case has a power cut
	client, peer := url.URL{Scheme: "https", Host: "127.0.0.1:2379"}, url.URL{Scheme: "http", Host: "127.0.0.1:2380"}
	c.ListenClientUrls, c.AdvertiseClientUrls = []url.URL{client}, []url.URL{client}
	c.ListenPeerUrls, c.AdvertisePeerUrls = []url.URL{peer}, []url.URL{peer}
	c.InitialCluster = c.InitialClusterFromName(c.Name)
	c.ClientTLSInfo = transport.TLSInfo{CertFile: args[1], KeyFile: args[2], TrustedCAFile: args[3], ClientCertAuth: true, MinVersion: tls.VersionTLS13}
	server, err := embed.StartEtcd(c)
	if err != nil {
		return err
	}
	defer server.Close()
	select {
	case <-server.Server.ReadyNotify():
	case err := <-server.Err():
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
	fmt.Println("ready")
	<-ctx.Done()
	return nil
}

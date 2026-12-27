// Command hfs-m1-client exercises two disposable M1 exports, on
// this host (loopback) or on two others (private addresses).
// One process, one outstanding RPC, no kernel mount, reconnect or retry.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/m1client"
)

type endpoint struct {
	server, source netip.AddrPort
}

type options struct {
	volume fsapi.UUID
	a, c   endpoint
}

func parse(args []string, stderr io.Writer) (options, error) {
	var o options
	f := flag.NewFlagSet("hfs-m1-client", flag.ContinueOnError)
	f.SetOutput(stderr)
	lab := f.Bool("disposable-validation", false, "use only a fresh disposable M1 volume")
	volume := f.String("volume", "", "disposable volume UUID")
	for key, dst := range map[string]*netip.AddrPort{"a": &o.a.server, "c": &o.c.server, "a-source": &o.a.source, "c-source": &o.c.source} {
		f.Func(key, "IPv4 address:port, all four loopback or all four private (sources use reserved ports)", func(s string) error {
			ap, err := netip.ParseAddrPort(s)
			if err != nil || !ap.Addr().Is4() || !ap.Addr().IsLoopback() && !ap.Addr().IsPrivate() || ap.Port() == 0 || dst.IsValid() {
				return errors.New("need one IPv4 loopback or private (RFC 1918) address with explicit port")
			}
			*dst = ap
			return nil
		})
	}
	if err := f.Parse(args); err != nil {
		return o, err
	}
	id, err := fsapi.ParseUUID(*volume)
	if !*lab || f.NArg() != 0 || err != nil || !o.a.server.IsValid() || !o.c.server.IsValid() || !o.a.source.IsValid() || !o.c.source.IsValid() {
		return o, errors.New("require --disposable-validation --volume UUID --a ADDR:PORT --c ADDR:PORT --a-source ADDR:PORT --c-source ADDR:PORT")
	}
	if o.a.source.Port() >= 1024 || o.c.source.Port() >= 1024 || o.a.source.Addr() != o.c.source.Addr() {
		return o, errors.New("both sources must use reserved ports on the same address")
	}
	if err := sameKind(o); err != nil {
		return o, err
	}
	if len(map[netip.AddrPort]bool{o.a.server: true, o.c.server: true, o.a.source: true, o.c.source: true}) != 4 {
		return o, errors.New("four distinct sockets required")
	}
	o.volume = id
	return o, nil
}

// sameKind refuses a mix of loopback and private addresses, and one host for
// both servers of a run over several: A and C must have disks of their own.
func sameKind(o options) error {
	loopback := o.a.server.Addr().IsLoopback()
	if o.c.server.Addr().IsLoopback() != loopback || o.a.source.Addr().IsLoopback() != loopback { // the sources have one address
		return errors.New("all four addresses must be loopback, or all four private")
	}
	if !loopback && o.a.server.Addr() == o.c.server.Addr() {
		return errors.New("two servers with private addresses must be two hosts")
	}
	return nil
}

func (e endpoint) connect() (net.Conn, error) {
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(e.source), Timeout: 5 * time.Second}
	return d.Dial("tcp4", e.server.String())
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "hfs-m1-client:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	o, err := parse(args, os.Stderr)
	if err != nil {
		return err
	}
	a, err := o.a.connect()
	if err != nil {
		return fmt.Errorf("connect A: %w", err)
	}
	c, err := o.c.connect()
	if err != nil {
		return errors.Join(fmt.Errorf("connect C: %w", err), a.Close())
	}
	err = m1client.Exercise(a, c, o.volume, os.Stdout, waitForStop)
	if err = errors.Join(err, a.Close(), c.Close()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, "PASS")
	return err
}

// The harness owns B. Timeout ends the process, including any blocked
// stdin read. Neither a disconnect nor a delay means B has stopped.
func waitForStop() error {
	done := make(chan error, 1)
	go func() { done <- stopped(os.Stdin) }()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		return errors.New("timed out waiting for B_STOPPED")
	}
}

func stopped(r io.Reader) error {
	const line = "B_STOPPED\n"
	var b [len(line)]byte
	if _, err := io.ReadFull(r, b[:]); err != nil || string(b[:]) != line {
		return errors.New("expected B_STOPPED on stdin after the clean stop")
	}
	return nil
}

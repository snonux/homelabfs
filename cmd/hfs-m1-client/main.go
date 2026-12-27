// Command hfs-m1-client exercises two disposable M1 loopback exports.
// One process, one outstanding RPC, no kernel mount, reconnect or retry.
package main

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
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
		f.Func(key, "IPv4 loopback address:port (sources use reserved ports)", func(s string) error {
			ap, err := netip.ParseAddrPort(s)
			if err != nil || !ap.Addr().Is4() || !ap.Addr().IsLoopback() || ap.Port() == 0 || dst.IsValid() {
				return errors.New("need one IPv4 loopback address with explicit port")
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
		return o, errors.New("both sources must use reserved ports on the same loopback address")
	}
	if len(map[netip.AddrPort]bool{o.a.server: true, o.c.server: true, o.a.source: true, o.c.source: true}) != 4 {
		return o, errors.New("four distinct sockets required")
	}
	o.volume = id
	return o, nil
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
	err = exercise(a, c, o.volume, os.Stdout, waitForStop)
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

func exercise(a, c stream, volume fsapi.UUID, out io.Writer, pause func() error) error {
	var ids counters
	first := &peer{name: "C", conn: c, ids: &ids}
	second := &peer{name: "A", conn: a, ids: &ids}
	for _, p := range []*peer{first, second} {
		if err := p.start(volume); err != nil {
			return fmt.Errorf("start %s: %w", p.name, err)
		}
	}
	if first.root != second.root {
		return errors.New("A and C mounted different roots")
	}
	// No observation of an empty baseline. The first NFS operation
	// publishes the file. Keep its identity solely to check fresh LOOKUPs.
	file, err := first.create()
	if err != nil {
		return fmt.Errorf("guarded CREATE at C: %w", err)
	}
	for n := 1; n <= 4; n++ {
		if n == 3 {
			if _, err := fmt.Fprintln(out, "WAIT_B_STOP"); err != nil {
				return err
			}
			if err := pause(); err != nil {
				return err
			}
		}
		if err := transfer(first, second, n, file, out); err != nil {
			return fmt.Errorf("transfer %d %s to %s: %w", n, first.name, second.name, err)
		}
		first, second = second, first
	}
	return nil
}

func transfer(src, dst *peer, n int, file handle, out io.Writer) error {
	// Equal lengths make EOF and an exact byte comparison meaningful even
	// after overwriting the same object from the other endpoint.
	want := fmt.Appendf(nil, "HFS M1 %d %s to %s\n", n, src.name, dst.name)
	target := file
	var err error
	if n > 1 {
		if target, err = src.lookup(file, len(want)); err != nil {
			return fmt.Errorf("writer LOOKUP: %w", err)
		}
	}
	if err := src.write(target, want); err != nil {
		return fmt.Errorf("WRITE: %w", err)
	}
	h, err := dst.lookup(file, len(want))
	if err != nil {
		return fmt.Errorf("reader LOOKUP: %w", err)
	}
	if err := dst.read(h, want); err != nil {
		return fmt.Errorf("READ: %w", err)
	}
	_, err = fmt.Fprintf(out, "verified=%d from=%s to=%s bytes=%d sha256=%x xid=%d\n", n, src.name, dst.name, len(want), sha256.Sum256(want), src.ids.data)
	return err
}

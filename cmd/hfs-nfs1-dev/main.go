// Command hfs-nfs1-dev is the NFS1 test and dev entry point (task 455). It
// creates a disposable local volume and serves it over NFSv3 on a loopback
// address. It is not the daemon and has no daemon configuration key (NFS5).
//
//	hfs-nfs1-dev init --dir DIR [--root-mode 0755]
//	hfs-nfs1-dev serve --dir DIR --listen 127.0.0.1:PORT --disposable-validation [--logical-bytes N] [--trace FILE] [--authority-signals]
//
// Without --logical-bytes serve keeps the 4 MiB dev budget. With it, the
// volume is served with that explicit, reviewed NFS volume budget (task e55,
// internal/nfsbudget: 4-128 MiB in whole MiB, 64 MiB is the default budget).
//
// serve prints one JSON ready line on stdout once it listens and stops
// cleanly on SIGINT or SIGTERM. --trace appends one JSON line per
// connection, call and reply to FILE (debugging NFS1-F1; off by default).
// With --authority-signals (NFS4, task 755) SIGUSR1 revokes the serving
// authority and SIGUSR2 grants the next epoch; each prints one JSON line
// (see authorityLoop).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "hfs-nfs1-dev:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hfs-nfs1-dev init --dir DIR [--root-mode 0755] | serve --dir DIR --listen 127.0.0.1:PORT --disposable-validation")
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("dir", "", "absolute disposable volume directory")
	switch args[0] {
	case "init":
		mode := f.String("root-mode", "0755", "octal mode of the volume root directory")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		m, err := strconv.ParseUint(*mode, 8, 16)
		if err != nil || *dir == "" || f.NArg() != 0 {
			return errors.New("init requires --dir DIR and an octal --root-mode")
		}
		return nfsdev.Init(ctx, *dir, uint16(m))
	case "serve":
		listen := f.String("listen", "", "loopback address and port, for example 127.0.0.1:20490")
		disposable := f.Bool("disposable-validation", false, "explicit disposable local validation")
		logical := f.Int64("logical-bytes", 0, "explicit NFS volume budget in bytes (0: the 4 MiB dev budget)")
		trace := f.String("trace", "", "append a JSON line per connection, call and reply to this file")
		signals := f.Bool("authority-signals", false, "SIGUSR1 revokes and SIGUSR2 grants the serving authority (NFS4 tests)")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" || *listen == "" || !*disposable || f.NArg() != 0 {
			return errors.New("serve requires --dir DIR --listen ADDR:PORT --disposable-validation")
		}
		var budget *nfsbudget.Budget
		if *logical != 0 {
			b, err := nfsbudget.New(*logical)
			if err != nil {
				return err
			}
			budget = &b
		}
		return serve(ctx, *dir, *listen, *trace, *signals, budget, stdout)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func serve(ctx context.Context, dir, listen, trace string, signals bool, budget *nfsbudget.Budget, stdout io.Writer) (retErr error) {
	ap, err := netip.ParseAddrPort(listen)
	if err != nil {
		return err
	}
	// The dev entry point serves loopback only: the only client is this host.
	if !ap.Addr().IsLoopback() || ap.Port() < 1024 {
		return errors.New("serve listens only on a loopback address and a port of 1024 or above")
	}
	traceOut, closeTrace, err := openTrace(trace)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, closeTrace()) }()
	open := nfsdev.Open
	if budget != nil {
		open = func(ctx context.Context, dir string) (*nfsdev.Volume, error) {
			return nfsdev.OpenWithBudget(ctx, dir, *budget)
		}
	}
	v, err := open(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, v.Close()) }()
	auth, sigs, stopSignals, err := optionalSignals(signals)
	if err != nil {
		return err
	}
	defer stopSignals()
	s, err := nfsfront.New(nfsfront.Config{Enabled: true, Service: v.Service, FinalRefusal: v.Service, Volume: v.Info.Volume, Root: v.Info.Root, IOBytes: v.Info.IOBytes, Clients: []netip.Addr{ap.Addr()}, Authority: auth, Trace: traceOut})
	if err != nil {
		return err
	}
	if v.Reclamation != nil {
		v.Reclamation.SetReferences(s.Holds) // task 265
	}
	l, err := net.Listen("tcp", ap.String())
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	logical, err := logicalBytes(ctx, v)
	if err != nil {
		return errors.Join(err, s.Close(), <-done)
	}
	if err := json.NewEncoder(stdout).Encode(map[string]any{"listen": l.Addr().String(), "volume": v.Info.Volume.String(), "generation": v.Info.Generation.String(), "logical_bytes": logical}); err != nil {
		return errors.Join(err, s.Close(), <-done)
	}
	if auth != nil {
		go authorityLoop(ctx, auth, sigs, stdout)
	}
	select {
	case <-ctx.Done():
		return errors.Join(s.Close(), <-done)
	case err := <-done:
		return errors.Join(err, s.Close())
	}
}

// openTrace opens the --trace file for appending; an empty path traces
// nothing (nil writer).
func openTrace(path string) (io.Writer, func() error, error) {
	if path == "" {
		return nil, func() error { return nil }, nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return f, f.Close, nil
}

// logicalBytes asks the opened service for its logical budget (Statfs
// capacity), so the ready line reports what the volume actually enforces.
func logicalBytes(ctx context.Context, v *nfsdev.Volume) (uint64, error) {
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := v.Service.Dispatch(ctx, r, fsapi.Command{Operation: fsapi.Statfs, Mount: v.Info.Volume, Object: v.Info.Root}); err != nil {
		return 0, err
	}
	res, err := r.Completion().Wait(context.WithoutCancel(ctx))
	if err != nil {
		return 0, err
	}
	if res.Code != fsapi.OK || res.Capacity == nil {
		return 0, fmt.Errorf("statfs: %v", res.Code)
	}
	return res.Capacity.Bytes, nil
}

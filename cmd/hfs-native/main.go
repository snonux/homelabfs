// Command hfs-native is the tool of the native suite on the three lab guests
// (task 205). It is a lab tool: it works below one run-owned directory, writes
// synthetic data and is part of no daemon. docs/lab/Native-suite.md says how
// tools/lab/native-suite-window.sh drives it.
//
//	workstation: make, parts, judge
//	             with -tunnel for tools/cloud/security-suite.sh
//	guest:       prepare, seed, start, incarnation, install, wait, stage, reach,
//	             signal, end, end-all, inspect, etcd-check, refuse, probe
//	             knock, fact (docs/lab/Security-suite.md)
//	             and, under start's supervisor: supervise, observe, etcd, echo, stream
//
// Exit status: judge 0 every part held, 1 one failed, 4 one is inconclusive or
// did not run. wait, reach and etcd-check 1: there was an answer, and it is not
// the wanted one. Every other error is 2.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/nativesuite"
)

type options struct {
	root, part, name, build, run, out, homelabfs, want, incarnationA, incarnationB, lifetime string
	from, to, iface                                                                          string
	a, b, peer, number                                                                       int
	frames                                                                                   uint64
	within                                                                                   time.Duration
	no, tunnel                                                                               bool
	args                                                                                     []string
}

type command func(context.Context, nativesuite.Guest, options) error

// errAnswered marks an answer that is not the wanted one: status 1, not 2.
var errAnswered = errors.New("not the wanted answer")

func answered(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errAnswered, err)
}

var guestCommands = map[string]command{
	"prepare": func(_ context.Context, g nativesuite.Guest, o options) error {
		g.Interface = o.iface
		return g.Prepare(o.part)
	},
	"seed":        seed,
	"start":       start,
	"incarnation": incarnation,
	"install": func(_ context.Context, g nativesuite.Guest, o options) error {
		return answered(g.Install(o.part, o.build, o.a, o.b, o.incarnationA, o.incarnationB))
	},
	"wait":  wait,
	"stage": func(_ context.Context, g nativesuite.Guest, o options) error { return g.Stage(o.part, o.name) },
	"reach": func(ctx context.Context, g nativesuite.Guest, o options) error {
		return answered(g.Reach(ctx, o.part, o.peer, !o.no))
	},
	"signal": func(_ context.Context, g nativesuite.Guest, o options) error {
		return answered(g.Signal(o.name, o.want))
	},
	"end":        func(_ context.Context, g nativesuite.Guest, o options) error { return answered(g.End(o.name)) },
	"end-all":    func(_ context.Context, g nativesuite.Guest, _ options) error { return answered(g.EndAll()) },
	"inspect":    inspect,
	"etcd-check": etcdCheck,
	"refuse":     refuse,
	"probe": func(ctx context.Context, g nativesuite.Guest, o options) error {
		return answered(g.Probe(ctx, o.part, o.peer, o.incarnationA))
	},
	"knock": knock,
	"fact": func(_ context.Context, g nativesuite.Guest, o options) error {
		return g.Fact(o.part, o.name, o.want, o.number)
	},
	"supervise": func(_ context.Context, g nativesuite.Guest, o options) error {
		return g.Supervise(o.part, o.name, o.args)
	},
	"observe": func(ctx context.Context, g nativesuite.Guest, o options) error { return g.Observe(ctx, o.part) },
	"etcd":    func(ctx context.Context, g nativesuite.Guest, _ options) error { return g.Etcd(ctx) },
	"echo":    func(ctx context.Context, g nativesuite.Guest, _ options) error { return g.Echo(ctx) },
	"stream": func(ctx context.Context, g nativesuite.Guest, o options) error {
		return g.StreamTo(ctx, o.part, o.peer)
	},
}

func main() {
	if len(os.Args) < 2 {
		fail(2, errors.New("usage: hfs-native COMMAND [flags]; see docs/lab/Native-suite.md"))
	}
	name := os.Args[1]
	o, err := parse(name, os.Args[2:])
	if err != nil {
		fail(2, err)
	}
	switch name {
	case "make":
		if o.tunnel {
			_, err = nativesuite.MakeTunnel(o.out, o.run, o.homelabfs)
		} else {
			_, err = nativesuite.Make(o.out, o.run, o.homelabfs)
		}
	case "parts":
		parts := nativesuite.Parts
		if o.tunnel {
			parts = nativesuite.SecurityParts
		}
		for _, p := range parts {
			fmt.Println(p.Name)
		}
	case "judge":
		judge(o)
	default:
		err = guest(name, o)
	}
	if errors.Is(err, errAnswered) {
		fail(1, err)
	}
	if err != nil {
		fail(2, err)
	}
}

func fail(status int, err error) {
	fmt.Fprintln(os.Stderr, "hfs-native:", err)
	os.Exit(status)
}

func parse(name string, args []string) (options, error) {
	var o options
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.StringVar(&o.root, "root", "", "the run's directory in the guest")
	f.StringVar(&o.part, "part", "", "part of the suite")
	f.StringVar(&o.name, "name", "", "process or stage")
	f.StringVar(&o.build, "build", "", "old or new, in the part upgrade only")
	f.StringVar(&o.run, "run", "", "run name")
	f.StringVar(&o.out, "out", "", "new private folder")
	f.StringVar(&o.homelabfs, "homelabfs", "", "the daemon for this machine")
	f.StringVar(&o.want, "want", "", "what to wait for, or the signal to send")
	f.StringVar(&o.incarnationA, "incarnation-a", "", "of the daemon that is A")
	f.StringVar(&o.lifetime, "incarnation", "", "that a knock claims, one of its own if empty")
	f.StringVar(&o.incarnationB, "incarnation-b", "", "of the daemon that is B")
	f.StringVar(&o.from, "from", "", "source address of a knock")
	f.StringVar(&o.to, "to", "", "address that a knock asks")
	f.StringVar(&o.iface, "interface", "", "prepare: that the daemon's replication keeps to")
	f.IntVar(&o.a, "a", 0, "the node that is A")
	f.IntVar(&o.b, "b", 1, "the node that is B")
	f.IntVar(&o.peer, "peer", -1, "the other node, or the one that a knock claims to be")
	f.IntVar(&o.number, "number", 1, "number of the seeded journal, or of a fact")
	f.Uint64Var(&o.frames, "frames", 0, "frames to write")
	f.DurationVar(&o.within, "within", time.Minute, "how long to wait")
	f.BoolVar(&o.no, "no", false, "expect no answer; try once. start: leave the authority as it is")
	f.BoolVar(&o.tunnel, "tunnel", false, "of the security suite")
	err := f.Parse(args)
	o.args = f.Args()
	return o, err
}

func guest(name string, o options) error {
	run := guestCommands[name]
	if run == nil {
		return fmt.Errorf("unknown command %q", name)
	}
	g, err := nativesuite.OpenGuest(o.root)
	if err != nil {
		return err
	}
	if err := g.Check(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return run(ctx, g, o)
}

func show(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }

func judge(o options) {
	if len(o.args) != 1 {
		fail(2, errors.New("judge needs one folder of evidence"))
	}
	var only []string
	if o.part != "" {
		only = []string{o.part}
	}
	report := nativesuite.Report
	if o.tunnel {
		report = nativesuite.ReportSecurity
	}
	status, err := report(os.Stdout, o.args[0], only)
	if err != nil {
		fail(2, err)
	}
	os.Exit(status)
}

func seed(ctx context.Context, g nativesuite.Guest, o options) error {
	s, err := g.Seed(ctx, o.part, o.number, o.frames)
	if err != nil {
		return err
	}
	return show(s)
}

// start: the daemon, or one of this tool's own services.
func start(_ context.Context, g nativesuite.Guest, o options) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	switch o.name {
	case "daemon":
		if o.no {
			return answered(g.StartAsIs(o.part, o.build))
		}
		return answered(g.StartDaemon(o.part, o.build))
	case nativesuite.Keyless:
		return answered(g.StartKeyless(o.part))
	case "etcd", "echo":
		return answered(g.Start(nativesuite.Services, o.name, []string{self, o.name, "-root", g.Root}))
	case "stream":
		return answered(g.Start(o.part, o.name, []string{self, "stream", "-root", g.Root, "-part", o.part, "-peer", fmt.Sprint(o.peer)}))
	}
	return fmt.Errorf("start: unknown process %q", o.name)
}

func knock(ctx context.Context, g nativesuite.Guest, o options) error {
	from, err := netip.ParseAddr(o.from)
	if err != nil {
		return err
	}
	to, err := netip.ParseAddr(o.to)
	if err != nil {
		return err
	}
	e, err := g.Knock(ctx, o.part, o.name, from, to, o.peer, o.lifetime)
	if err != nil {
		return err
	}
	return show(e)
}

func incarnation(ctx context.Context, g nativesuite.Guest, o options) error {
	ctx, cancel := context.WithTimeout(ctx, o.within)
	defer cancel()
	id, err := g.Incarnation(ctx, o.part)
	if err == nil {
		fmt.Println(id)
	}
	return answered(err)
}

func wait(ctx context.Context, g nativesuite.Guest, o options) error {
	ctx, cancel := context.WithTimeout(ctx, o.within)
	defer cancel()
	seen, err := g.Wait(ctx, o.part, o.want)
	if err == nil {
		fmt.Println(seen)
	}
	return answered(err)
}

func inspect(ctx context.Context, g nativesuite.Guest, o options) error {
	held, err := g.Inspect(ctx, o.part)
	if err != nil {
		return err
	}
	return show(held)
}

func refuse(ctx context.Context, g nativesuite.Guest, o options) error {
	r, err := g.Refuse(ctx, o.part)
	if err != nil {
		return err
	}
	return show(r)
}

func etcdCheck(ctx context.Context, g nativesuite.Guest, o options) error {
	ctx, cancel := context.WithTimeout(ctx, o.within)
	defer cancel()
	l, err := g.EtcdCheck(ctx, o.part, o.name, o.no)
	if err != nil {
		return err
	}
	if err := show(l); err != nil {
		return err
	}
	if l.OK == o.no {
		return answered(fmt.Errorf("write and read succeed: %v", l.OK))
	}
	return nil
}

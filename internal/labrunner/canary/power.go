package canary

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

// Manifest writes what "hfs-lab power-off" and "power-on" need for this volume. What a daemon and a client are asked comes from here, how a guest
// and the etcd are seen and started from the site. It touches no machine.
func (r *Runner) Manifest() (m powercycle.Manifest, err error) {
	s := r.Site
	if err := s.Validate(); err != nil {
		return m, err
	}
	if s.Power == nil {
		return m, errors.New("the site has no power: nobody says how a guest is started")
	}
	if err := r.open(false); err != nil {
		return m, err
	}
	defer func() { err = errors.Join(err, r.lock.Close()) }()
	if err := r.fits(Join, 1); err != nil {
		return m, err
	}
	if _, gone := r.state.Values["moved"]; gone {
		return m, fmt.Errorf("%w: the owner has moved", errOrder)
	}
	i := slices.IndexFunc(r.state.Records, func(x *Record) bool { return x.Exercise == Load && x.Result == Pass })
	if i < 0 {
		return m, fmt.Errorf("%w: no client is at work, so nobody could say whether its writes are there afterwards: do %s first", errOrder, Load)
	}
	if m, err = s.manifest(r.state.Records[i].Attempt, r.state.Values); err != nil {
		return m, err
	}
	// The report takes the power-off of this manifest for one of this run, and no other.
	if r.state.Values["power_manifest"], err = m.Hash(); err != nil {
		return m, err
	}
	return m, r.save()
}

// manifest is the same with any values, so that a mistake in the site shows before there is a volume that cannot have another one.
func (s Site) manifest(attempt int, values map[string]string) (m powercycle.Manifest, err error) {
	p, b := s.Power, builder{Site: s, attempt: attempt}
	on := func(login []string, script string) ([]string, error) {
		text, err := fill(script, values)
		return append(slices.Clone(login), "exec sh -c "+quoted("set -eu; "+text)), err
	}
	m = powercycle.Manifest{Version: 1, Disposable: true, Run: s.derived("power"), Volume: s.Volume, StateDir: p.StateDir, Seconds: p.Seconds, Limits: p.Limits, Files: s.Files}
	var errs []error
	target := func(name string, kind powercycle.Kind, login []string, scripts map[string]string) powercycle.Target {
		t := powercycle.Target{Name: name, Kind: kind, Commands: map[string][]string{}}
		for op, script := range scripts {
			argv, err := on(login, script)
			t.Commands[op] = argv
			errs = append(errs, err)
		}
		return t
	}
	dir := s.Client.Dir
	at, said := dir+"/c", dir+"/writer"+b.nth()+".said"
	m.Targets = append(m.Targets, target(s.Client.Name, powercycle.Client, s.Client.Login, map[string]string{
		powercycle.Observe: "if " + mounted(at) + "; then echo up mounted; else echo down; fi",
		powercycle.Stop:    "touch " + dir + "/stop; for i in $(seq 120); do ! grep -q '^ALL ' " + said + " || break; sleep 2; done; grep -q '^ALL ' " + said + "; sync -f " + at + "/written" + b.nth() + "/log; umount " + at,
		powercycle.Start:   "mount -t nfs -o " + b.mountOptions() + " " + b.server(b.c()) + " " + at,
		powercycle.Verify:  b.python("writer-check.py") + " " + at + "/written" + b.nth() + " " + said,
	}))
	m.Targets = append(m.Targets, p.Coordination...)
	for i, role := range []string{powercycle.Sequencer, powercycle.Partner, powercycle.Leader} {
		n := s.Nodes[i]
		scripts := map[string]string{
			// Its guest answers, or this is an error. The number of the process and the time of its file are another pair after each start.
			powercycle.Observe: "if " + b.runs(n) + "; then echo up $(cat " + n.Dir + "/pid)-$(stat -f %m " + n.Dir + "/pid); else echo down; fi",
			powercycle.Status:  b.status(n),
			powercycle.Stop:    b.runs(n) + " && kill -TERM $(cat " + n.Dir + "/pid)",
			powercycle.Start:   "[ -s " + n.Launch + " ]; ! " + b.runs(n) + " || exit 0; " + b.starts(n, "log.power", ""),
		}
		if role == powercycle.Leader {
			scripts[powercycle.Takeover] = b.Program + " takeover-start" + b.named(n) + " --cold"
			scripts[powercycle.Plan] = b.Program + " takeover-plan" + b.named(n)
		}
		d := target("daemon-"+n.Name, powercycle.Daemon, n.Login, scripts)
		d.Node, d.Role = n.ID, role
		if role == powercycle.Sequencer {
			d.Commands[powercycle.Join] = []string{p.Harness, "canary-join", "-site", p.Site}
		}
		stop, err := on(n.Login, "shutdown -p now")
		errs = append(errs, err)
		guest := powercycle.Target{Name: n.Name, Kind: powercycle.Guest, Node: n.ID, Commands: map[string][]string{powercycle.Stop: stop}}
		for _, op := range []string{powercycle.Observe, powercycle.Start} {
			guest.Commands[op] = p.Guests[n.Name][op]
		}
		m.Targets = append(m.Targets, d, guest)
	}
	return m, errors.Join(append(errs, m.Validate())...)
}

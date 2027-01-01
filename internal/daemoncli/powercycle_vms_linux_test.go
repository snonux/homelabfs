package daemoncli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

// vmPower gives the harness of a power-off these VMs. What is a command on a VM comes from the manifest, as on a real host. The rest is in this
// process: the etcd, the host that starts guests, and the daemon, whose log it keeps.
type vmPower struct {
	*takeoverVMs
	commands powercycle.Commands
	did      []string
	person   sync.WaitGroup
	behind   func(op string) // each effect
}

// powerManifest names all that this test stops and starts. c is the mount of the Linux client.
func (x *takeoverVMs) powerManifest(c, state string) powercycle.Manifest {
	x.t.Helper()
	script, err := filepath.Abs("../../tools/cloud/vm.sh")
	if err != nil {
		x.t.Fatal(err)
	}
	raw, err := os.ReadFile(script) //nolint:gosec // of this repository
	if err != nil {
		x.t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	on := func(m int, text string) []string { return []string{script, "ssh", x.names[m], text} }
	here := []string{"/usr/bin/false"} // this process does it
	m := powercycle.Manifest{Version: 1, Disposable: true, Run: uuidN(201).String(), Volume: x.volume.String(), StateDir: state, Seconds: 3 * 60 * 60,
		Files:  []powercycle.File{{Path: script, SHA256: hex.EncodeToString(sum[:])}},
		Limits: powercycle.Limits{Observe: 60, Client: 300, Drain: 300, Daemon: 300, Coordination: 60, Guest: 120, GuestStart: 900, Recover: 3600, Copies: 900}}
	m.Targets = append(m.Targets, powercycle.Target{Name: "client", Kind: powercycle.Client, Commands: map[string][]string{
		powercycle.Observe: on(3, "if mountpoint -q "+c+"; then echo up mounted; else echo down; fi"),
		powercycle.Stop: on(3, "touch "+x.dir+"/stop && for i in $(seq 120); do ! grep -q ^ALL "+x.dir+"/rounds || break; sleep 2; done && grep ^ALL "+x.dir+
			"/rounds && sync -f "+c+"/work/log && umount "+c),
		powercycle.Start: on(3, "mount -t nfs -o "+labMountOptions+" "+x.addresses[2]+":/ "+c),
		powercycle.Verify: on(3, `n=$(sed -n 's/^ALL //p' `+x.dir+`/rounds) && [ "$n" -gt 0 ] && [ "$(cat `+c+`/through-a/file)" = "of A" ] && seq 0 $((n-1)) | cmp - `+c+
			`/work/log && python3 -c 'import sys; n = int(sys.argv[2]) - 1; assert open(sys.argv[1], "rb").read() == (b"round %d " % n) * 400' `+c+`/work/saved "$n"`),
	}}, powercycle.Target{Name: "etcd", Kind: powercycle.Coordination, Commands: map[string][]string{powercycle.Observe: here, powercycle.Stop: here, powercycle.Start: here}})
	runs := "p=$(cat " + x.dir + "/pid) && ps -p $p -o comm= | grep -q ^daemon-with"
	for n, role := range []string{powercycle.Sequencer, powercycle.Partner, powercycle.Leader} {
		node := nodeOf(x.t, x.configs[n]).String()
		daemon := map[string][]string{
			powercycle.Observe: on(n, "if "+runs+"; then echo up $p-$(stat -f %m "+x.dir+"/pid); else echo down; fi"),
			powercycle.Status:  on(n, `echo '{"version":1,"operation":"replication-lag"}' | nc -N -U `+x.dir+"/control/"+serveAdminSocket),
			powercycle.Stop:    on(n, runs+" && kill -TERM $p"),
			powercycle.Start:   here,
		}
		switch role {
		case powercycle.Sequencer:
			daemon[powercycle.Join] = here
		case powercycle.Leader:
			daemon[powercycle.Takeover] = on(n, x.program()+"takeover-start"+x.named()+" --cold")
			daemon[powercycle.Plan] = on(n, x.program()+"takeover-plan"+x.named())
		}
		m.Targets = append(m.Targets, powercycle.Target{Name: "daemon-" + x.names[n], Kind: powercycle.Daemon, Node: node, Role: role, Commands: daemon},
			powercycle.Target{Name: x.names[n], Kind: powercycle.Guest, Node: node, Commands: map[string][]string{
				powercycle.Observe: here, powercycle.Stop: on(n, "shutdown -p now"), powercycle.Start: here}})
	}
	return m
}

func (p *vmPower) Run(ctx context.Context, t powercycle.Target, op string) (out []byte, err error) {
	if op != powercycle.Observe && op != powercycle.Status && op != powercycle.Plan {
		p.did = append(p.did, op+" "+t.Name)
		if p.behind != nil {
			defer func() { p.behind(op + " " + t.Name) }()
		}
	}
	m := 2
	if t.Role == powercycle.Sequencer || t.Name == p.names[0] {
		m = 0
	} else if t.Role == powercycle.Partner || t.Name == p.names[1] {
		m = 1
	}
	switch string(t.Kind) + " " + op {
	case "coordination observe":
		if p.etcd.servers[0] == nil {
			return []byte("down"), nil
		}
		return []byte("up etcd"), nil
	case "coordination stop":
		p.etcd.stop(0)
		return nil, nil
	case "coordination start":
		p.etcd.start(0)
		return nil, nil
	case "guest observe":
		list, err := p.vm(ctx, "list").Output()
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(strings.TrimSpace(lineOf(string(list), t.Name)), " off") {
			return []byte("down"), nil
		}
		is, err := p.fences.Target(t.Name)
		return []byte("up " + is.Launch.Launch.String()), err
	case "guest start":
		return nil, p.startsGuest(m)
	case "daemon start":
		p.relaunches(m)
		p.until("a status of "+t.Name, func() error { _, err := p.lag(m); return err })
		return nil, nil
	case "daemon stop":
		p.gone[m] = true
	case "daemon join":
		return nil, p.newFiles(m)
	case "daemon takeover":
		if out, err = p.commands.Run(ctx, t, op); err == nil {
			var r admin.TakeoverReply
			if err := json.Unmarshal(out, &r); err != nil {
				return out, err
			}
			p.person.Go(func() {
				if stops := p.approvesAll(r.Attempt); stops != 1 {
					p.t.Errorf("%d stops were approved", stops)
				}
			})
		}
		return out, err
	}
	return p.commands.Run(ctx, t, op)
}

// newFiles brings the node of the former sequencer the authority and the base of the successor.
func (p *vmPower) newFiles(m int) error {
	var r admin.TakeoverReply
	out, err := p.try(p.at, nil, p.program()+"takeover-base --config "+p.dir+"/config.json --volume "+p.volume.String())
	if err := errors.Join(err, json.Unmarshal(out, &r)); err != nil || len(r.Files) != 2 {
		return fmt.Errorf("%+v: %w", r, err)
	}
	for _, name := range r.Files {
		file, err := p.try(p.at, nil, "cat "+name)
		if err != nil {
			return err
		}
		if _, err := p.try(m, bytes.NewReader(file), "umask 077; cat >"+name); err != nil {
			return err
		}
	}
	return nil
}

// approvesAll is the carrier between the leader and the fence broker, and the person who approves what the attempt asks for. It counts the stops. The
// one that there is to be is that of the guest of the former sequencer, in the launch that the harness gave it a moment ago.
func (p *vmPower) approvesAll(attempt string) (stops int) {
	ctx, cancel := context.WithCancel(p.t.Context())
	defer cancel()
	p.person.Go(func() { p.carries(ctx, p.at, p.fence()) })
	did := map[string]bool{}
	p.comesTo(attempt, "the end", func(c *admin.TakeoverController) bool {
		if a := c.Approval; a != nil && !did[a.File] {
			did[a.File] = true
			if a.Stop {
				stops++
			}
			p.approves(*a, attempt)
		}
		return c.Over
	})
	return stops
}

// A Linux client writes through a mount, and the whole cluster is powered off and on again in order by the harness of hfs-lab: the client ends
// and unmounts, every write is on all three disks, then the daemons, etcd and the guests end, none by force. All start again in order, the
// volume serves behind the one cold start, and the client mounts and finds each round. The harness itself is ended once behind the first
// stop of a daemon, and once behind the start of the takeover, and goes on where it was.
func TestLabPowerCycleThreeVMs(t *testing.T) {
	x, c := roundsAtC(t, "")
	m := x.powerManifest(c, filepath.Join(t.TempDir(), "power"))
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	p := &vmPower{takeoverVMs: x, commands: powercycle.Commands{Manifest: m}}
	runner := func() *powercycle.Runner {
		return &powercycle.Runner{Manifest: m, Executor: p, Clock: powercycle.Wall{}, Say: func(s string) { t.Log(time.Now().Format(time.TimeOnly), s) }}
	}
	// ends ends the harness behind this effect, and then has another one end the work.
	ends := func(at string, do func(*powercycle.Runner, context.Context) (powercycle.Report, error)) powercycle.Report {
		t.Helper()
		began := time.Now()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p.behind = func(did string) {
			if did == at {
				t.Logf("the harness ends behind %q", did)
				cancel()
			}
		}
		if rep, err := do(runner(), ctx); err == nil || rep.Complete {
			t.Fatalf("it was not ended: %+v", rep)
		}
		p.behind = nil
		rep, err := do(runner(), t.Context())
		if err != nil || !rep.Complete || !rep.Drained {
			t.Fatalf("%+v, %v", rep, err)
		}
		t.Logf("%s after %v: %+v", rep.Phase, time.Since(began).Round(time.Second), rep)
		return rep
	}
	first := "daemon-" + x.names[0]
	ends("stop "+first, (*powercycle.Runner).Off)
	rep := ends("takeover daemon-"+x.names[2], (*powercycle.Runner).On)
	p.person.Wait()
	if len(rep.Verified) != 1 {
		t.Errorf("nobody compared what the client wrote: %+v", rep)
	}
	want := []string{"stop client", "stop " + first, "stop daemon-" + x.names[1], "stop daemon-" + x.names[2], "stop etcd", "stop " + x.names[0], "stop " + x.names[1], "stop " + x.names[2],
		"start etcd", "start " + x.names[1], "start " + x.names[2], "start " + x.names[0], "start daemon-" + x.names[1], "start daemon-" + x.names[2], "takeover daemon-" + x.names[2], "start " + x.names[0], "join " + first,
		"start " + first, "start client", "verify client"}
	if got := strings.Join(p.did, ", "); got != strings.Join(want, ", ") {
		t.Errorf("the order was %s", got)
	}
	// The volume takes new writes through the same mount.
	x.on(3, nil, "rm "+x.dir+"/stop && mkdir "+c+"/again && cd "+x.dir+" && : >rounds && { setsid nohup python3 rounds.py "+c+"/again "+x.dir+"/stop >rounds 2>&1 </dev/null & }")
	x.moreRounds(5)
	x.on(3, nil, "touch "+x.dir+"/stop")
	x.until("the end of the program", func() error {
		if took, all := x.rounds(); !all {
			return fmt.Errorf("%d rounds", len(took))
		}
		return nil
	})
	x.on(3, nil, "umount "+c)
}

package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

// vmHarness gives the harness of hfs-lab these VMs, with one volume or two on them. As in vmPower, what is a command on a VM comes from the
// manifest. A node is named here by its VM, 0 to 2, as a volume can have another one as its first.
type vmHarness struct {
	t        *testing.T
	all      []*vmPower
	roles    [][3]int // of each volume: the sequencer, the partner and the third node now
	mounts   []vmMount
	commands powercycle.Commands
	did      []string
	person   sync.WaitGroup
	behind   func(op string) // each effect
}

// vmMount is a mount of the Linux client at a node. In the one with the name c its program writes.
type vmMount struct {
	volume int
	name   string
	at     int
}

func (c vmMount) target(x *takeoverVMs) string { return "client-" + c.name + "-" + itoa(x.port) }

// of is the place of VM host in volume x.
func (p *vmHarness) of(x *vmPower, host int) int {
	for m, name := range x.names[:3] {
		if name == p.all[0].names[host] {
			return m
		}
	}
	p.t.Fatalf("no VM %d", host)
	return -1
}

func (p *vmHarness) id(host int) string { return nodeOf(p.t, p.all[0].configs[host]).String() }

func (p *vmHarness) daemon(volume, host int) string {
	return "daemon-" + p.all[0].names[host] + "-" + itoa(p.all[volume].port)
}

func (p *vmHarness) Run(ctx context.Context, t powercycle.Target, op string) (out []byte, err error) {
	if op != powercycle.Observe && op != powercycle.Status && op != powercycle.Plan {
		p.did = append(p.did, op+" "+t.Name)
		if p.behind != nil {
			defer func() { p.behind(op + " " + t.Name) }()
		}
	}
	first, x, host := p.all[0], p.all[0], 0
	for h := range 3 {
		if t.Node == p.id(h) {
			host = h
		}
	}
	for _, one := range p.all {
		if t.Volume == one.volume.String() {
			x = one
		}
	}
	m := p.of(x, host)
	switch string(t.Kind) + " " + op {
	case "coordination observe":
		if first.etcd.servers[0] == nil {
			return []byte("down"), nil
		}
		return []byte("up etcd"), nil
	case "coordination stop":
		first.etcd.stop(0)
		return nil, nil
	case "coordination start":
		first.etcd.start(0)
		return nil, nil
	case "guest observe":
		list, err := first.vm(ctx, "list").Output()
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(strings.TrimSpace(lineOf(string(list), t.Name)), " off") {
			return []byte("down"), nil
		}
		is, err := first.fences.Target(t.Name)
		return []byte("up " + is.Launch.Launch.String()), err
	case "guest start":
		return nil, p.startsGuest(host)
	case "daemon start":
		x.relaunches(m)
		x.until("a status of "+t.Name, func() error { _, err := x.lag(m); return err })
		return nil, nil
	case "daemon stop":
		x.gone[m] = true
	case "daemon join":
		return nil, x.newFiles(m)
	case "daemon takeover":
		if out, err = p.commands.Run(ctx, t, op); err == nil {
			var r admin.TakeoverReply
			if err := json.Unmarshal(out, &r); err != nil || r.Attempt == "" {
				return out, err
			}
			p.person.Go(func() { x.approvesAll(r.Attempt) })
		}
		return out, err
	}
	return p.commands.Run(ctx, t, op)
}

// startsGuest starts the VM, with the grant of a person if it needs one. Each volume has its own folder for what the guest says of itself, and the
// statement for the broker reads all of them.
func (p *vmHarness) startsGuest(host int) error {
	first := p.all[0]
	stated := first.stated
	first.stated = false
	defer func() { first.stated = stated }()
	if err := first.takeoverVMs.startsGuest(host); err != nil {
		return err
	}
	for _, x := range p.all[1:] {
		x.saysLaunch(p.of(x, host))
	}
	if stated {
		first.states(host)
	}
	return nil
}

// manifest is that for the maintenance of the VM gone, or for a power-off if gone is negative.
func (p *vmHarness) manifest(run byte, gone int) powercycle.Manifest {
	p.t.Helper()
	script, err := filepath.Abs("../../tools/cloud/vm.sh")
	if err != nil {
		p.t.Fatal(err)
	}
	raw, err := os.ReadFile(script) //nolint:gosec // of this repository
	if err != nil {
		p.t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	on := func(name, text string) []string { return []string{script, "ssh", name, text} }
	here := []string{"/usr/bin/false"} // this process does it
	m := powercycle.Manifest{Version: 1, Disposable: true, Run: uuidN(run).String(), StateDir: filepath.Join(p.t.TempDir(), "run"), Seconds: 6 * 60 * 60,
		Files:  []powercycle.File{{Path: script, SHA256: hex.EncodeToString(sum[:])}},
		Limits: powercycle.Limits{Observe: 60, Client: 300, Drain: 300, Daemon: 300, Coordination: 60, Guest: 120, GuestStart: 900, Recover: 3 * 60 * 60, Copies: 1800}}
	idle := gone >= 0
	if idle {
		m.Maintain = p.id(gone)
	}
	several := func(t powercycle.Target, x *vmPower) powercycle.Target {
		if len(p.all) > 1 {
			t.Volume = x.volume.String()
		}
		return t
	}
	for v, x := range p.all {
		if v == 0 {
			m.Volume = x.volume.String()
		} else {
			m.Also = append(m.Also, x.volume.String())
		}
		a, b, c := p.roles[v][0], p.roles[v][1], p.roles[v][2]
		idle = idle && gone == c
		leads, lost, stays := c, a, " --stops-recorded"
		switch {
		case gone < 0:
			stays = " --cold"
		case gone == b:
			leads, lost, stays = a, b, " --stops-recorded --owner-stays"
		}
		x.at, x.lost = p.of(x, leads), p.of(x, lost)
		x.next = 3 - x.at - x.lost
		for _, mount := range p.mounts {
			if mount.volume == v {
				t := several(p.client(mount, gone < 0 || gone != c && mount.at != c, on), x)
				if gone >= 0 {
					t.Node = p.id(mount.at)
				}
				m.Targets = append(m.Targets, t)
			}
		}
		runs := "p=$(cat " + x.dir + "/pid) && ps -p $p -o comm= | grep -q ^daemon-with"
		third := powercycle.Third
		if gone < 0 {
			third = powercycle.Leader
		}
		for host, role := range map[int]string{a: powercycle.Sequencer, b: powercycle.Partner, c: third} {
			name := p.all[0].names[host]
			ops := map[string][]string{
				powercycle.Observe: on(name, "if "+runs+"; then echo up $p-$(stat -f %m "+x.dir+"/pid); else echo down; fi"),
				powercycle.Status:  on(name, `echo '{"version":1,"operation":"replication-lag"}' | nc -N -U `+x.dir+"/control/"+serveAdminSocket),
			}
			if host == leads || gone >= 0 && gone != c {
				ops[powercycle.Plan] = on(name, x.program()+"takeover-plan"+x.named())
			}
			if host == leads && gone != c {
				ops[powercycle.Takeover] = on(name, x.program()+"takeover-start"+x.named()+stays)
			}
			if gone < 0 || host == gone {
				ops[powercycle.Stop], ops[powercycle.Start] = on(name, runs+" && kill -TERM $p"), here
			}
			if host == lost && gone != c {
				ops[powercycle.Join] = here
			}
			m.Targets = append(m.Targets, several(powercycle.Target{Name: p.daemon(v, host), Kind: powercycle.Daemon, Node: p.id(host), Role: role, Commands: ops}, x))
		}
	}
	etcd := map[string][]string{powercycle.Observe: here}
	if gone < 0 {
		etcd[powercycle.Stop], etcd[powercycle.Start] = here, here
	}
	m.Targets = append(m.Targets, powercycle.Target{Name: "etcd", Kind: powercycle.Coordination, Commands: etcd})
	for host := range 3 {
		name := p.all[0].names[host]
		ops := map[string][]string{powercycle.Observe: here}
		if gone < 0 || host == gone {
			ops[powercycle.Start] = here
		}
		if gone < 0 || host == gone && idle {
			ops[powercycle.Stop] = on(name, "shutdown -p now")
		}
		m.Targets = append(m.Targets, powercycle.Target{Name: name, Kind: powercycle.Guest, Node: p.id(host), Commands: ops})
	}
	if err := m.Validate(); err != nil {
		p.t.Fatal(err)
	}
	p.commands = powercycle.Commands{Manifest: m}
	return m
}

// options are those of the mount at the port of this volume.
func (p *vmHarness) options(volume int) string {
	return strings.ReplaceAll(labMountOptions, "20490", itoa(20490+volume))
}

// client is the target of a mount. One that moves goes to the third node of now.
func (p *vmHarness) client(c vmMount, moves bool, on func(name, text string) []string) powercycle.Target {
	x := p.all[c.volume]
	dir, linux := x.dir+"/"+c.name, x.names[3]
	t := powercycle.Target{Name: c.target(x.takeoverVMs), Kind: powercycle.Client, Commands: map[string][]string{
		powercycle.Observe: on(linux, "if grep -q ' "+dir+" nfs ' /proc/mounts; then echo up mounted; else echo down; fi")}} // without a call to the server
	if !moves {
		return t
	}
	stop, verify := "umount "+dir, `[ "$(cat `+dir+`/through-a/file)" = "of A" ]`
	if c.name == "c" {
		stop = "touch " + x.dir + "/stop && for i in $(seq 120); do ! grep -q ^ALL " + x.dir + "/rounds || break; sleep 2; done && grep ^ALL " + x.dir + "/rounds && " + stop
		verify += ` && n=$(sed -n 's/^ALL //p' ` + x.dir + `/rounds) && w=` + dir + `/$(cat ` + x.dir + `/where) && [ "$n" -gt 0 ] && seq 0 $((n-1)) | cmp - $w/log && ` +
			`python3 -c 'import sys; n = int(sys.argv[2]) - 1; assert open(sys.argv[1], "rb").read() == (b"round %d " % n) * 400' $w/saved "$n"`
	}
	t.Commands[powercycle.Stop], t.Commands[powercycle.Verify] = on(linux, stop), on(linux, verify)
	t.Commands[powercycle.Start] = on(linux, "mount -t nfs -o "+p.options(c.volume)+" "+p.all[0].addresses[p.roles[c.volume][2]]+":/ "+dir)
	return t
}

// does gives one call. With an effect named it ends the harness behind that one first, and has another one go on.
func (p *vmHarness) does(m powercycle.Manifest, end string, do func(*powercycle.Runner, context.Context) (powercycle.Report, error)) powercycle.Report {
	p.t.Helper()
	began := time.Now()
	runner := func() *powercycle.Runner {
		return &powercycle.Runner{Manifest: m, Executor: p, Clock: powercycle.Wall{}, Say: func(s string) { p.t.Log(time.Now().Format(time.TimeOnly), s) }}
	}
	if end != "" {
		ctx, cancel := context.WithCancel(p.t.Context())
		defer cancel()
		p.behind = func(did string) {
			if did == end {
				p.t.Logf("the harness ends behind %q", did)
				cancel()
			}
		}
		if rep, err := do(runner(), ctx); err == nil || rep.Complete {
			p.t.Fatalf("it was not ended: %+v", rep)
		}
		p.behind = nil
	}
	rep, err := do(runner(), p.t.Context())
	if err != nil || !rep.Complete || !rep.Drained {
		p.t.Fatalf("%+v, %v", rep, err)
	}
	p.person.Wait()
	p.t.Logf("%s after %v: %+v", rep.Phase, time.Since(began).Round(time.Second), rep)
	return rep
}

// writes begins the program of volume v anew, in a folder of its own. It rests between two rounds: an emulated machine needs longer for each takeover the
// more was ever written, and here one comes behind the other.
func (p *vmHarness) writes(v int, name string) {
	p.t.Helper()
	x := p.all[v]
	x.on(3, nil, "cd "+x.dir+" && rm -f stop && mkdir c/"+name+" && echo "+name+" >where && : >rounds && { ROUND_PAUSE="+itoa(20*len(p.all)-10)+" setsid nohup python3 rounds.py "+x.dir+"/c/"+name+" "+x.dir+"/stop >rounds 2>&1 </dev/null & }")
	x.moreRounds(3)
}

// follows takes the authority that volume v is served under as the one that the next command names.
func (p *vmHarness) follows(v int) {
	p.t.Helper()
	x := p.all[v]
	out, err := x.try(p.of(x, p.roles[v][1]), nil, x.program()+"takeover-plan"+x.named()) // it blocks, as its names are the old ones
	var is admin.TakeoverPlan
	if e := json.Unmarshal(out, &is); e != nil {
		p.t.Fatalf("no plan: %v, %v", e, err)
	}
	if n, err := hex.Decode(x.hash[:], []byte(is.Found.Authority)); err != nil || n != len(x.hash) {
		p.t.Fatalf("no hash in %q: %v", is.Found.Authority, err)
	}
}

// guestStops are how many launches of each guest the fence broker has ended.
func (p *vmHarness) guestStops() (n [3]int) {
	said := p.all[0].said.String()
	for host := range n {
		n[host] = strings.Count(said, "fence host: stop "+p.all[0].names[host]+", attempt 1\n")
	}
	return n
}

// oneStop holds that the broker ended the launch of this guest since then if it had to, once for all volumes, and no other one.
func (p *vmHarness) oneStop(before [3]int, host int, had bool) {
	p.t.Helper()
	if had {
		before[host]++
	}
	if now := p.guestStops(); now != before {
		p.t.Errorf("the broker stopped the guests %v times, and not %v", now, before)
	}
}

// away takes one VM out and brings it back, while the clients write. endDown and endUp are where the harness is ended once.
func (p *vmHarness) away(run byte, gone int, endDown, endUp string) {
	p.t.Helper()
	p.t.Logf("%s goes. The roles are %v", p.all[0].names[gone], p.roles)
	m := p.manifest(run, gone)
	p.did = nil
	before := p.guestStops()
	rep := p.does(m, endDown, (*powercycle.Runner).Down)
	moved, took := 0, 0
	for v, x := range p.all {
		a, b, c := p.roles[v][0], p.roles[v][1], p.roles[v][2]
		began := false
		if gone != c {
			took++
			for i := range p.mounts {
				if mount := &p.mounts[i]; mount.volume == v && mount.at != c {
					mount.at = c
					moved++
					began = began || mount.name == "c"
				}
			}
			if gone == a {
				a = b
			}
			p.roles[v] = [3]int{a, c, gone}
			x.at = p.of(x, c) // takeover-base is asked there
		}
		want := map[string]string{powercycle.Sequencer: p.daemon(v, p.roles[v][0]), powercycle.Partner: p.daemon(v, p.roles[v][1]), powercycle.Third: p.daemon(v, p.roles[v][2])}
		if is := rep.Roles[x.volume.String()]; !maps.Equal(is, want) {
			p.t.Errorf("the roles of volume %d are %v, and not %v", v, is, want)
		}
		if began {
			p.writes(v, "run"+itoa(int(run)))
		}
	}
	if len(rep.Verified) != moved {
		p.t.Errorf("%d clients moved, and %v looked for what they wrote", moved, rep.Verified)
	}
	p.oneStop(before, gone, took != 0)
	p.more(5)
	p.t.Logf("the clients write while %s is down", p.all[0].names[gone])
	p.does(m, endUp, (*powercycle.Runner).Back)
	for v := range p.all {
		if p.roles[v][2] == gone {
			p.follows(v)
		}
	}
	p.more(5)
	p.t.Logf("%s is back. The order was %s", p.all[0].names[gone], strings.Join(p.did, ", "))
}

func (p *vmHarness) more(rounds int) {
	p.t.Helper()
	for _, x := range p.all {
		x.moreRounds(rounds)
	}
}

// ends ends the programs of the client and unmounts.
func (p *vmHarness) ends() {
	p.t.Helper()
	for _, x := range p.all {
		x.on(3, nil, "touch "+x.dir+"/stop")
		x.until("the end of the program", func() error {
			if took, all := x.rounds(); !all {
				return fmt.Errorf("%d rounds", len(took))
			}
			return nil
		})
	}
	for _, c := range p.mounts {
		p.all[0].on(3, nil, "umount "+p.all[c.volume].dir+"/"+c.name)
	}
}

// Each of the three nodes goes away for its maintenance and comes back whole, one behind the other, by the harness of hfs-lab, and a Linux client
// writes meanwhile: first B, as the partner of the first authority; B once more, as the third node that only keeps copies; then C, as the partner,
// whose client moves; then A, as the sequencer. Each guest is down in between, and comes back in a new launch. At the end every node was away once
// or twice, the roles have moved on, and the client finds all that was confirmed to it.
func TestLabOneNodeAwayThreeVMs(t *testing.T) {
	x, _ := roundsAtC(t, "")
	x.on(3, nil, "echo work >"+x.dir+"/where && mount -t nfs -o "+labMountOptions+" "+x.addresses[0]+":/ "+x.dir+"/a")
	p := &vmHarness{t: t, all: []*vmPower{{takeoverVMs: x}}, roles: [][3]int{{0, 1, 2}}, mounts: []vmMount{{0, "a", 0}, {0, "c", 2}}}
	p.away(211, 1, "takeover "+p.daemon(0, 0), "start "+p.daemon(0, 1))
	p.away(212, 1, "stop "+p.daemon(0, 1), "")
	p.away(213, 2, "stop "+p.daemon(0, 2), "join "+p.daemon(0, 2))
	p.away(214, 0, "", "start "+x.names[0])
	if p.roles[0] != [3]int{1, 2, 0} {
		t.Errorf("the roles are %v", p.roles)
	}
	p.ends()
}

// The manifests of these tests pass the checks of hfs-lab, for each node and each state of the roles. This needs no VM.
func TestTheManifestsForTheVMs(t *testing.T) {
	for volumes := 1; volumes <= 2; volumes++ {
		for shift := range volumes { // of the roles of the second one
			for gone := shift - 1; gone < 3; gone++ { // a power-off is only for the same roles
				p := &vmHarness{t: t}
				for v := range volumes {
					x := &takeoverVMs{labVMs: &labVMs{labProcesses: &labProcesses{catchUpCluster: &catchUpCluster{serveCluster: &serveCluster{t: t, configs: make([]Config, 3)}}}, volume: uuidN(byte(7 + v)), port: 7640 + 10*v, dir: "/x/v" + itoa(v)}}
					for m := range 3 {
						host := (m + shift*v) % 3
						x.names[m], x.configs[m].NodeID = "n"+itoa(host), uuidN(byte(60+host)).String()
					}
					p.all = append(p.all, &vmPower{takeoverVMs: x})
					p.roles = append(p.roles, [3]int{shift * v, shift*v + 1, (shift*v + 2) % 3})
					at := p.roles[v][2]
					if at == gone { // the third node goes only with no client of its own
						at = p.roles[v][1]
					}
					p.mounts = append(p.mounts, vmMount{v, "c", at})
				}
				if m := p.manifest(byte(230+gone), gone); len(m.Targets) != 4+4*volumes {
					t.Errorf("%d volumes without %d: %d targets", volumes, gone, len(m.Targets))
				}
			}
		}
	}
}

// twoVolumes are two volumes with a daemon each on the three VMs, and a mount of the Linux client at the C of each. The second one has its A on
// the second VM, its B on the third one and its C on the first, or all as the first one has it.
func twoVolumes(t *testing.T, same bool) *vmHarness {
	t.Helper()
	t.Setenv("MEM", "2560")
	t.Setenv("SSH_PATIENCE", "30")
	p := &vmHarness{t: t, roles: [][3]int{{0, 1, 2}, {1, 2, 0}}, mounts: []vmMount{{0, "c", 2}, {1, "c", 0}}}
	shift := 1
	if same {
		shift, p.roles[1], p.mounts[1].at = 0, p.roles[0], 2
	}
	volumes := []record.UUID{uuidN(7), uuidN(8)}
	for v, id := range volumes {
		x := &takeoverVMs{at: 2, lost: 0, next: 1, volumes: volumes, memory: "500MiB", runs: byte(30 * v), labVMs: newLabVMs(t, func(c *Config, listen string) {
			listen = strings.ReplaceAll(listen, "20490", itoa(20490+v))
			withVMTakeover(c, listen)
			withLabMount(c, listen)
			c.AllOriginNFSLabTakeover, c.AllOriginNamelessEnd = true, true
		})}
		x.volume, x.port, x.dir = id, 7640+10*v, x.dir+"-v"+itoa(v)
		if v > 0 {
			first := p.all[0]
			x.fences, x.found, x.etcd, x.bin = first.fences, first.found, first.etcd, first.bin
			for m := range x.configs {
				host := (m + shift) % 3
				x.names[m], x.addresses[m], x.nodeIDs[m] = first.names[host], first.addresses[host], first.configs[host].NodeID
			}
		}
		x.launchesAll(false)
		p.all = append(p.all, &vmPower{takeoverVMs: x})
	}
	first, second := p.all[0], p.all[1]
	first.builds()
	second.builds()
	first.put(0, "exchange/also1", strings.NewReader(string(second.on(0, nil, "cat "+second.dir+"/exchange/source")))) // the first registration names all
	first.also = append(first.also, first.dir+"/exchange/also1")
	for v, x := range p.all {
		x.register()
		a := x.installs()
		x.carriesFormation()
		x.forms(a)
		x.opened()
		x.on(3, nil, "mkdir -p -m 700 "+x.dir)
		dirA, _, _ := x.mountFormed(p.options(v))
		x.on(3, nil, "mkdir "+dirA+"/through-a && echo of A >"+dirA+"/through-a/file && sync -f "+dirA+"/through-a/file && umount "+dirA)
		x.newGuests()
		x.put(3, "rounds.py", strings.NewReader(labRounds))
		p.writes(v, "work")
	}
	first.beside = []*takeoverVMs{second.takeoverVMs}
	first.stateAll()
	return p
}

// Two volumes are on the same three guests, with their roles on other nodes. The second VM goes, where one of them has its partner and the other one
// its sequencer: both are taken over, and the guest ends once. Then the first VM goes, in the same way. Behind that both volumes have the same roles
// on the same nodes, and only then a power-off takes them together, with one cold start of each. HFS_ONLY_POWER=1 has the same roles from the
// beginning and no node away, which takes half an hour and not two.
func TestLabTwoVolumesPowerThreeVMs(t *testing.T) {
	only := os.Getenv("HFS_ONLY_POWER") != ""
	p := twoVolumes(t, only)
	if !only {
		p.away(221, 1, "stop "+p.daemon(0, 1), "start "+p.daemon(0, 1))
		p.away(222, 0, "takeover "+p.daemon(1, p.roles[1][0]), "")
	}
	if p.roles[0] != p.roles[1] {
		t.Fatalf("the roles are %v", p.roles)
	}
	m := p.manifest(223, -1)
	p.did = nil
	before := p.guestStops()
	p.does(m, "stop "+p.daemon(0, p.roles[0][0]), (*powercycle.Runner).Off)
	rep := p.does(m, "takeover "+p.daemon(0, p.roles[0][2]), (*powercycle.Runner).On)
	if p.oneStop(before, p.roles[0][0], true); len(rep.Verified) != 2 {
		t.Errorf("%v looked for what they wrote", rep.Verified)
	}
	t.Logf("the order was %s", strings.Join(p.did, ", "))
	for v := range p.all {
		p.writes(v, "last")
	}
	p.more(3)
	p.ends()
}

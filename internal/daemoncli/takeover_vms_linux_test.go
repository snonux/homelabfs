package daemoncli

// A whole takeover in VMs (task ad5): three FreeBSD VMs with a pool each, etcd on this machine, and the fence host of
// internal/recovery/exclusion/fencehost, which starts the VMs and is the only one to say that one of them is gone.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/fencehost"
)

const vmTakeoverPatience = 5 * time.Minute // for what a takeover does without anybody, on emulated VMs

// takeoverVMs are the daemons with clients at B and C.
type takeoverVMs struct {
	*labVMs
	fences *fencehost.Host
	auth   record.NormalAuthority
	hash   record.Hash
	gone   [3]bool // the VM has lost its power, or its daemon was ended
}

// withVMTakeover are the keys of a node that can be taken over, without an export: none goes with them.
func withVMTakeover(c *Config, _ string) {
	withRetention(c)
	c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginReadiness = true, true, true, true
	c.AllOriginTakeover, c.AllOriginEtcdGate = true, true
}

// newTakeoverVMs starts the three VMs, which must be off, and forms the volume with the commands of an operator.
func newTakeoverVMs(t *testing.T) *takeoverVMs {
	t.Helper()
	x := &takeoverVMs{labVMs: newLabVMs(t, withVMTakeover)}
	var all sync.WaitGroup
	all.Go(func() { x.build(); x.buildDaemon() }) // while the VMs start
	x.starts3()
	all.Wait()
	if t.Failed() {
		t.FailNow()
	}
	for m := range x.configs {
		all.Go(func() {
			x.prepare(m)
			x.putFile(m, "daemon-with-client", filepath.Join(x.bin, "daemon-with-client"))
			x.on(m, nil, "chmod 700 "+x.dir+"/daemon-with-client && mkdir -m 700 "+x.client(m))
		})
	}
	all.Wait()
	if t.Failed() {
		t.FailNow()
	}
	var members []fencehost.Member
	for m := range x.configs {
		members = append(members, fencehost.Member{Node: nodeOf(t, x.configs[m]), Roles: []fencebroker.Role{{Kind: fencebroker.RoleReplica, Subject: uuidN(7)}}})
	}
	if err := x.fences.Enrol(uuidN(1), members...); err != nil {
		t.Fatal(err)
	}
	x.keys = func(m int, c *Config, e *etcdMembers) {
		c.AllOriginNFSLabClient = ""
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = x.dir+"/controller.crt", x.dir+"/controller.key"
		c.AllOriginEtcdCert, c.AllOriginEtcdKey = x.dir+"/daemon.crt", x.dir+"/daemon.key"
		for _, user := range []string{"daemon", "controller"} {
			cert, key := e.pki.identity(t, user, false)
			x.putFile(m, user+".crt", cert)
			x.putFile(m, user+".key", key)
		}
	}
	x.etcd = x.configure()
	x.etcd.withRoles(t)
	t.Cleanup(x.clean)
	x.flags = x.formationDirs()
	for m := range x.configs {
		x.daemon = "env " + vmDaemon + "=1 "
		if m != 0 {
			x.daemon += vmClient + "=" + x.client(m) + " "
		}
		x.daemon += x.dir + "/daemon-with-client -test.run '^TestTakeoverVMDaemon$' -test.timeout 0 --"
		x.launch(m)
	}
	x.auth = x.formOrdered()
	var err error
	if x.hash, err = record.NormalAuthorityHash(x.auth); err != nil {
		t.Fatal(err)
	}
	return x
}

func (x *takeoverVMs) client(m int) string { return x.dir + "/" + []string{"a", "b", "c"}[m] }

// starts3 starts the VMs side by side under the fence host.
func (x *takeoverVMs) starts3() {
	x.t.Helper()
	vms := os.Getenv("HFS_VMS")
	if vms == "" {
		vms = filepath.Join(os.Getenv("HOME"), "hfs-vms")
	}
	var err error
	if x.fences, err = fencehost.New(fencehost.Config{Dir: x.t.TempDir(), VMs: vms, Script: "../../tools/cloud/vm.sh", Names: x.names[:3], Say: x.t.Logf}); err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { // off, for the next run needs them so; what is on their disks stays
		var all sync.WaitGroup
		for _, name := range x.names[:3] {
			all.Go(func() {
				if out, err := x.vm(context.Background(), "stop", name).CombinedOutput(); err != nil {
					x.t.Errorf("stop %s: %v\n%s", name, err, out)
				}
			})
		}
		all.Wait()
		if err := x.fences.Close(); err != nil {
			x.t.Error(err)
		}
	})
	var all sync.WaitGroup
	for _, name := range x.names[:3] {
		all.Go(func() {
			if _, err := x.fences.Start(x.t.Context(), name); err != nil {
				x.t.Error(err)
			}
		})
	}
	all.Wait()
	if x.t.Failed() {
		x.t.FailNow()
	}
}

// buildDaemon builds this test binary for the VMs.
func (x *takeoverVMs) buildDaemon() {
	x.t.Helper()
	c := exec.CommandContext(x.t.Context(), "go", "test", "-c", "-ldflags=-s -w", "-o", x.bin+"/daemon-with-client", ".") //nolint:gosec // a folder of this test
	c.Env = append(os.Environ(), "GOOS=freebsd", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := c.CombinedOutput(); err != nil {
		x.t.Fatalf("%v\n%s", err, out)
	}
}

// lag is the status of node m. No command asks for it, so the script speaks with the socket, as an operator has to.
func (x *takeoverVMs) lag(m int) (admin.ReplicationLag, error) {
	x.t.Helper()
	out, err := x.try(m, nil, `echo '{"version":1,"operation":"replication-lag"}' | nc -N -U `+x.dir+"/control/"+serveAdminSocket)
	var r admin.Response
	if err == nil {
		err = json.Unmarshal(out, &r)
	}
	if err != nil || r.ReplicationLag == nil {
		return admin.ReplicationLag{}, fmt.Errorf("no status: %w: %s", err, out)
	}
	return *r.ReplicationLag, nil
}

// until repeats f until it finds nothing to say.
func (x *takeoverVMs) until(what string, f func() error) {
	x.t.Helper()
	var last error
	for end := time.Now().Add(vmTakeoverPatience); time.Now().Before(end); time.Sleep(2 * time.Second) {
		if last = f(); last == nil {
			return
		}
		for m, exit := range x.exits {
			select {
			case err := <-exit:
				if !x.gone[m] {
					x.t.Fatalf("%s: the daemon of %s ended: %v", what, x.names[m], err)
				}
			default:
			}
		}
	}
	x.t.Fatalf("%s: %v", what, last)
}

// writes are the numbers that the client at m said behind word, in their order.
func (x *takeoverVMs) writes(m int, word string) (numbers []int) {
	for line := range strings.Lines(x.logs[m].String()) {
		var client string
		var n int
		if _, err := fmt.Sscanf(line, word+" %s %d", &client, &n); err == nil {
			numbers = append(numbers, n)
		}
	}
	return numbers
}

// goesOn waits for more confirmed writes of the client at m.
func (x *takeoverVMs) goesOn(m, more int) {
	x.t.Helper()
	want := len(x.writes(m, "done")) + more
	x.until("writes at "+x.names[m], func() error {
		if n := len(x.writes(m, "done")); n < want {
			return fmt.Errorf("%d of %d", n, want)
		}
		return nil
	})
}

func (x *takeoverVMs) named() string {
	return " --config " + x.dir + "/config.json --volume " + uuidN(7).String() + " --lost-node " + x.auth.Sequencer.Node.String() + " --authority " + hexHash(x.hash)
}

// plan are the names of what stands in the way of a takeover at node m.
func (x *takeoverVMs) plan(m int) (names []string, _ error) {
	x.t.Helper()
	out, err := x.try(m, nil, x.program()+"takeover-plan"+x.named())
	var p admin.TakeoverPlan
	if e := json.Unmarshal(out, &p); e != nil {
		return nil, fmt.Errorf("%w: %w", e, err)
	}
	return planNamesOf(p.Blocks), nil
}

// holdsAll reads all files of both clients at C: each has the last confirmed write of its client, or a later one that was sent.
func (x *takeoverVMs) holdsAll() {
	x.t.Helper()
	var names []string
	last := map[string]int{}
	for m, client := range map[int]string{1: "b", 2: "c"} {
		for _, n := range x.writes(m, "done") {
			last[vmFile(client, n)] = n
		}
	}
	for name := range last {
		names = append(names, name)
	}
	slices.Sort(names)
	raw, err := json.Marshal(names)
	if err != nil {
		x.t.Fatal(err)
	}
	dir := x.client(2)
	x.on(2, bytes.NewReader(raw), "rm -f "+dir+"/tree; cat >"+dir+"/read.part && mv "+dir+"/read.part "+dir+"/read")
	var tree map[string]string
	if err := json.Unmarshal(x.on(2, nil, "for i in $(jot 120); do test -s "+dir+"/tree && exec cat "+dir+"/tree; sleep 1; done; exit 1"), &tree); err != nil {
		x.t.Fatal(err)
	}
	if len(names) != 2*vmFiles {
		x.t.Errorf("only %d files were written", len(names))
	}
	for _, name := range names {
		m := map[byte]int{'b': 1, 'c': 2}[name[0]]
		good := func(n int) bool {
			return n >= last[name] && vmFile(name[:1], n) == name && tree[name] == vmWrite(name[:1], n)
		}
		if !slices.ContainsFunc(x.writes(m, "sent"), good) {
			x.t.Errorf("%s: the last confirmed write is %d, and C has %q", name, last[name], tree[name])
		}
	}
}

// Node A dies under clients of B and C. Today the takeover ends behind D5, as the later steps are no part of a daemon yet.
func TestLabTakeoverThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	for m := range x.configs {
		x.until("the etcd gate of "+x.names[m], func() error {
			lag, err := x.lag(m)
			if err == nil && (lag.EtcdGate == nil || lag.EtcdGate.State != etcdgate.Open) {
				err = fmt.Errorf("%+v", lag.EtcdGate)
			}
			return err
		})
	}
	t.Log("all gates are open")
	x.goesOn(1, 2*vmFiles)
	x.goesOn(2, 2*vmFiles)
	x.holdsAll()
	x.until("a plan without a block", func() error {
		blocks, err := x.plan(2)
		if err == nil && len(blocks) != 0 {
			err = fmt.Errorf("%v", blocks)
		}
		return err
	})
	t.Log("C holds what both clients wrote, and nothing blocks a takeover: A is cut")
	x.gone[0] = true
	x.host("cut", 0)
	var r admin.TakeoverReply
	if err := json.Unmarshal(x.homelabfs(2, "takeover-start"+x.named()), &r); err != nil || r.Attempt == "" {
		t.Fatal(r, err)
	}
	t.Log("attempt ", r.Attempt)
	x.until("the takeover", func() error {
		lag, err := x.lag(2)
		if err != nil {
			return err
		}
		if lag.Takeover == nil || lag.Takeover.Controller == nil || lag.Takeover.Controller.State != throughD5 {
			return fmt.Errorf("%+v", lag.Takeover)
		}
		return nil
	})
}

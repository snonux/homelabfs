package daemoncli

// A whole takeover in VMs (task ad5): three FreeBSD VMs with a pool each, etcd on this machine, and the fence host of
// internal/recovery/exclusion/fencehost, which starts the VMs and is the only one to say that one of them is gone.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
	"git.buetow.org/homelabfs/internal/fencebroker/handin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/fencehost"
	"git.buetow.org/homelabfs/internal/transport"
)

const vmTakeoverPatience = 10 * time.Minute // for one step of a takeover, on emulated VMs: a second one has more journals to read

const vmSlowDisk = 40 // reads and writes in a second

// takeoverVMs are the daemons with clients at B and C.
type takeoverVMs struct {
	*labVMs
	fences *fencehost.Host
	found  *fencehost.Statements // the inventory of the broker, from what each guest says
	beside []*takeoverVMs        // the other volumes on these VMs
	papers brokerPapers
	stated bool // each guest has said once what it is, so from now on it says so at each start
	auth   record.NormalAuthority
	hash   record.Hash // of the authority that a takeover ends
	gone   [4]bool     // the VM has lost its power, or its daemon was ended
	// at is the node whose controller works and which has the client afterwards, lost the one that is replaced, and next the third one.
	at, lost, next int
	// spare is the node of four that keeps no copy, which each takeover stops too; zero for none.
	spare        int
	volumes      []record.UUID                    // on the VMs, this one and the others
	memory       string                           // that Go may use in a daemon, "" for its own choice
	runs         byte                             // of the broker, so far
	again        [4]int                           // how often the daemon was started again
	built        func()                           // called once the programs are built, or nil
	plain        bool                             // the daemon is homelabfs itself and not this test binary
	restartFlags string                           // of a daemon that is started again
	launcher     string                           // what follows homelabfs in the name of the program that reads the launch of a guest
	earlier      [4]string                        // what the launches of the daemon before the present one said: the writes of their clients count for good
	said         syncBuffer                       // by the fence host
	hangs        func()                           // called when the broker could not stop the guest, before the next approval; or nil
	sees         func(step string, confirmed int) // each look at the attempt: its step, and what x.at had confirmed before
}

// withVMTakeover are the keys of a node that can be taken over, without an export: none goes with them.
func withVMTakeover(c *Config, _ string) {
	withRetention(c)
	c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginReadiness = true, true, true, true
	c.AllOriginTakeover, c.AllOriginEtcdGate = true, true
}

// newTakeoverVMs starts the three VMs, which must be off, and forms the volume with the commands of an operator.
func newTakeoverVMs(t *testing.T, changes ...func(*takeoverVMs)) *takeoverVMs {
	t.Helper()
	return newTakeoverVMsWith(t, withVMTakeover, true, changes...)
}

// newTakeoverVMsWith is newTakeoverVMs with other keys, and perhaps with no clients inside the daemons.
func newTakeoverVMsWith(t *testing.T, export func(*Config, string), clients bool, changes ...func(*takeoverVMs)) *takeoverVMs {
	t.Helper()
	x := &takeoverVMs{labVMs: newLabVMs(t, export), at: 2, lost: 0, next: 1}
	x.volumes = []record.UUID{x.volume}
	for _, change := range changes {
		change(x)
	}
	x.launchesAll(clients)
	x.forms(x.formOrdered())
	x.stateAll()
	return x
}

// launchesAll starts the VMs, unless another volume is on them, and the three daemons of this volume in them.
func (x *takeoverVMs) launchesAll(clients bool) {
	x.t.Helper()
	t := x.t
	var all sync.WaitGroup
	if x.fences == nil {
		all.Go(func() { // while the VMs start
			x.build()
			if !x.plain {
				x.buildDaemon()
			}
			if x.built != nil {
				x.built()
			}
		})
		x.starts3()
		all.Wait()
	}
	if t.Failed() {
		t.FailNow()
	}
	for m := range x.configs {
		all.Go(func() {
			x.prepare(m)
			x.on(m, nil, "mkdir -m 700 "+x.client(m))
			if x.plain {
				return
			}
			x.putFile(m, "daemon-with-client", filepath.Join(x.bin, "daemon-with-client"))
			x.on(m, nil, "chmod 700 "+x.dir+"/daemon-with-client")
		})
	}
	all.Wait()
	if t.Failed() {
		t.FailNow()
	}
	first := x.etcd == nil
	if first {
		var members []fencehost.Member
		var roles []fencebroker.Role
		for _, volume := range x.volumes {
			for _, kind := range []fencebroker.RoleKind{fencebroker.RoleSequencer, fencebroker.RolePartner, fencebroker.RoleReplica} {
				roles = append(roles, fencebroker.Role{Kind: kind, Subject: volume})
			}
		}
		for m := range x.configs {
			members = append(members, fencehost.Member{Node: nodeOf(t, x.configs[m]), Roles: roles})
		}
		if err := x.fences.Enrol(uuidN(1), members...); err != nil {
			t.Fatal(err)
		}
	}
	for m := range x.configs {
		all.Go(func() { x.handsIn(m) })
	}
	all.Wait()
	if t.Failed() {
		t.FailNow()
	}
	x.keys = func(m int, c *Config, e *etcdMembers) {
		if !c.AllOriginNFSLabMount {
			c.AllOriginNFSLabClient = ""
		}
		c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = x.fence(), x.dir+"/guest/launch"
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = x.dir+"/controller.crt", x.dir+"/controller.key"
		c.AllOriginEtcdCert, c.AllOriginEtcdKey = x.dir+"/daemon.crt", x.dir+"/daemon.key"
		for _, user := range []string{"daemon", "controller"} {
			cert, key := e.pki.identity(t, user, false)
			x.putFile(m, user+".crt", cert)
			x.putFile(m, user+".key", key)
		}
	}
	x.etcd = x.configure()
	if first {
		x.etcd.withRoles(t)
	}
	t.Cleanup(x.clean)
	x.flags = x.formationDirs()
	for m := range x.configs {
		x.launches(m, clients && m != 0)
	}
}

// forms takes the authority that the daemons formed with.
func (x *takeoverVMs) forms(a record.NormalAuthority) {
	x.t.Helper()
	x.auth = a
	var err error
	if x.hash, err = record.NormalAuthorityHash(a); err != nil {
		x.t.Fatal(err)
	}
}

func (x *takeoverVMs) launches(m int, client bool) {
	x.t.Helper()
	if x.plain {
		x.launch(m)
		return
	}
	x.daemon = x.as() + "env " + vmDaemon + "=1 "
	if x.memory != "" {
		x.daemon += memoryLimitName + "=" + x.memory + " "
	}
	if client {
		x.daemon += vmClient + "=" + x.client(m) + " " + vmCount + "=" + itoa(vmFiles) + " "
	}
	x.daemon += x.dir + "/daemon-with-client -test.run '^TestTakeoverVMDaemon$' -test.timeout 0 --"
	x.launch(m)
}

func (x *takeoverVMs) fence() string { return x.dir + "/fence" }

// handsIn gives node m what its host knows: the allowlist, and which launch of which guest it is. A person writes that for this first launch, as
// the host started it before it knew which node lives there: on a real host too, the enrolment needs a guest that runs.
func (x *takeoverVMs) handsIn(m int) {
	x.t.Helper()
	x.on(m, nil, "mkdir -m 700 "+x.fence()+" "+x.dir+"/guest"+x.given(x.fence()+" "+x.dir+"/guest"))
	x.put(m, "fence/allowlist", bytes.NewReader(x.fences.Allowlist()))
	x.on(m, nil, "mount -t tmpfs tmpfs "+x.dir+"/guest")
	target, err := x.fences.Target(x.names[m])
	raw, err2 := exclusion.EncodeGuest(target)
	serial, _ := handin.Text(target)
	is := []string{serial, target.VM.String()}
	if !standing() { // there nobody put the launch into the firmware, and no broker stops a guest
		is = strings.Fields(string(x.on(m, nil, "kenv smbios.system.serial; kenv smbios.system.uuid")))
	}
	if err = errors.Join(err, err2); err != nil || !slices.Equal(is, []string{serial, target.VM.String()}) {
		x.t.Errorf("%s says that it is %q, and the host started %+v: %v", x.names[m], is, target, err)
		return
	}
	x.put(m, "guest/launch", bytes.NewReader(raw))
}

// saysLaunch has VM m, which was started again, read its launch from its firmware, as the rc service homelabfs_launch does at each boot.
func (x *takeoverVMs) saysLaunch(m int) {
	x.t.Helper()
	x.on(m, nil, "mount -t tmpfs -o mode=755 tmpfs "+x.dir+"/guest")
	x.on(m, nil, strings.TrimSpace(x.program())+x.launcher+" guest-launch --out "+x.dir+"/guest/launch")
	started, err := x.fences.Target(x.names[m])
	want, err2 := exclusion.EncodeGuest(started)
	if is := x.on(m, nil, "cat "+x.dir+"/guest/launch"); errors.Join(err, err2) != nil || !bytes.Equal(is, want) {
		x.t.Errorf("%s says that it is %q, and the host started %q: %v", x.names[m], is, want, errors.Join(err, err2))
		return
	}
	if x.stated {
		x.states(m)
	}
}

// states is a person who has VM m say what runs in it, and keeps that for the broker (docs/lab/Fence-store.md). The daemons may be off.
func (x *takeoverVMs) states(m int) {
	x.t.Helper()
	args := "fence-statement --by tester --nothing-else --config " + x.dir + "/config.json"
	for _, other := range x.beside {
		args += " --config " + other.dir + "/config.json"
	}
	if err := x.found.Say(x.on(m, nil, x.program()+args), x.clusterJSON(x.address)); err != nil {
		x.t.Errorf("what %s says of itself: %v", x.names[m], err)
	}
}

// stateAll is states at each VM, while all daemons run.
func (x *takeoverVMs) stateAll() {
	x.t.Helper()
	if standing() {
		return // no broker asks there, and a statement refuses an etcd that seems to be in the guest, as the one of a tunnel does
	}
	var all sync.WaitGroup
	for m := range x.configs {
		all.Go(func() { x.states(m) })
	}
	all.Wait()
	if x.t.Failed() {
		x.t.FailNow()
	}
	x.stated = true
}

// client is the folder of the client at m. A daemon that is started again gets another client, so the files of the first one stay as they were.
func (x *takeoverVMs) client(m int) string {
	return x.dir + "/" + string(rune('a'+m+len(x.configs)*x.again[m]))
}

// starts3 starts the VMs side by side under the fence host.
func (x *takeoverVMs) starts3() {
	x.t.Helper()
	vms := os.Getenv("HFS_VMS")
	if vms == "" {
		vms = filepath.Join(os.Getenv("HOME"), "hfs-vms")
	}
	var err error
	x.found = &fencehost.Statements{Dir: x.t.TempDir(), Source: ownFiles}
	if x.fences, err = fencehost.New(fencehost.Config{Inventory: x.found, Dir: x.t.TempDir(), VMs: vms, Script: vmScript(), Standing: standing(), Names: x.names[:len(x.configs)], Say: func(text string, a ...any) { x.t.Logf(text, a...); _, _ = fmt.Fprintf(&x.said, text+"\n", a...) }, Open: filestore.OpenCopiedUnprivileged, Read: filestore.ReadUnprivileged}); err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { // off, for the next run needs them so; what is on their disks stays
		var all sync.WaitGroup
		if standing() {
			_ = x.fences.Close()
			return
		}
		for _, name := range x.names[:len(x.configs)] {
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
	for _, name := range x.names[:len(x.configs)] {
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
	if os.Getenv(guestsBuilt) != "" {
		return
	}
	c := exec.CommandContext(x.t.Context(), "go", "test", "-c", "-ldflags=-s -w", "-o", x.bin+"/daemon-with-client", ".") //nolint:gosec // a folder of this test
	c.Env = append(os.Environ(), "GOOS=freebsd", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := c.CombinedOutput(); err != nil {
		x.t.Fatalf("%v\n%s", err, out)
	}
}

// lag is the status of node m. No command asks for it, so the script speaks with the socket, as an operator has to.
func (x *takeoverVMs) lag(m int) (admin.ReplicationLag, error) {
	x.t.Helper()
	out, err := x.try(m, nil, `echo '{"version":1,"operation":"replication-lag"}' | `+x.as()+`nc -N -U `+x.dir+"/control/"+serveAdminSocket)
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
func (x *takeoverVMs) writes(m int, word string) []int {
	n := len(x.configs)
	return slices.Concat(x.writesOf('a'+m, word), x.writesOf('a'+m+n, word), x.writesOf('a'+m+2*n, word))
}

func (x *takeoverVMs) writesOf(name int, word string) (numbers []int) {
	m := (name - 'a') % len(x.configs)
	for line := range strings.Lines(x.earlier[m] + x.logs[m].String()) {
		var client string
		var n int
		if _, err := fmt.Sscanf(line, word+" %s %d", &client, &n); err == nil && client == string(rune(name)) {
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
	return " --config " + x.dir + "/config.json --volume " + x.volume.String() + " --lost-node " + nodeOf(x.t, x.configs[x.lost]).String() + " --authority " + hexHash(x.hash)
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

// reads is what the files with these names hold at the node that serves.
func (x *takeoverVMs) reads(names []string) (tree map[string]string) {
	x.t.Helper()
	raw, err := json.Marshal(names)
	if err != nil {
		x.t.Fatal(err)
	}
	dir := x.client(x.at)
	x.on(x.at, bytes.NewReader(raw), "rm -f "+dir+"/tree; cat >"+dir+"/read.part && mv "+dir+"/read.part "+dir+"/read")
	if err := json.Unmarshal(x.on(x.at, nil, "for i in $(jot 120); do test -s "+dir+"/tree && exec cat "+dir+"/tree; sleep 1; done; exit 1"), &tree); err != nil {
		x.t.Fatal(err)
	}
	return tree
}

// holdsAll reads all files of the clients at the node that serves: each has the last confirmed write of its client, or a later one that was sent.
func (x *takeoverVMs) holdsAll() {
	x.t.Helper()
	var names []string
	last := x.last()
	for name := range last {
		names = append(names, name)
	}
	slices.Sort(names)
	tree := x.reads(names)
	// The first clients of B and C, whose daemons may have been started again since, and the one that goes on here.
	for _, client := range []string{"b", "c", filepath.Base(x.client(x.at))} {
		if n := len(slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name[:1] != client })); n != vmFiles {
			x.t.Errorf("client %s has %d of its %d files in the comparison", client, n, vmFiles)
		}
	}
	for _, name := range names {
		if !x.wrote(name, last[name], tree[name]) {
			x.t.Errorf("%s: the last confirmed write is %d, and %q is there", name, last[name], tree[name])
		}
	}
}

// last is the last confirmed write of each file.
func (x *takeoverVMs) last() map[string]int {
	last := map[string]int{}
	for name := 'a'; name < 'a'+3*rune(len(x.configs)); name++ {
		for _, n := range x.writesOf(int(name), "done") {
			last[vmFile(string(name), n)] = n
		}
	}
	return last
}

// wrote reports whether text is a write to the file name that its client sent, from number from on.
func (x *takeoverVMs) wrote(name string, from int, text string) bool {
	return slices.ContainsFunc(x.writesOf(int(name[0]), "sent"), func(n int) bool {
		return n >= from && vmFile(name[:1], n) == name && text == vmWrite(name[:1], n)
	})
}

// Node A dies under clients of B and C, and C takes the volume over with B.
func TestLabTakeoverThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	t.Log("A loses its power")
	x.gone[0] = true
	x.notices(func() { x.host("cut", 0) })
	x.takesOver(nil)
}

// The same with an A that lives and reaches neither the other nodes nor etcd, while the disk of B is slow.
func TestLabTakeoverCutOffThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	if err := x.fences.SlowDisk(t.Context(), x.names[1], vmSlowDisk); err != nil {
		t.Fatal(err)
	}
	t.Log("the disk of B is slow, and A is cut off")
	x.gone[0] = true                  // it may end by itself
	x.notices(func() { x.cutOff(0) }) // the time has the login and the check of the cut in it, some seconds
	x.takesOver(func() {
		t.Logf("the daemon of A lives: %s", x.on(0, nil, "ps -p $(cat "+x.dir+"/pid) >/dev/null && echo yes || echo no"))
	})
}

// A loses its power, and C takes over with B. The VM of A starts again under a grant of the broker, a person copies two files, and A
// keeps copies. Then B loses its power: A takes over with C, has every write that any client was told of, and takes the next ones.
func TestLabTakeoverTwiceThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	t.Log("A loses its power")
	x.gone[0] = true
	x.notices(func() { x.host("cut", 0) })
	x.takesOver(nil)

	x.comesBack(0)
	x.goesOn(2, 2*vmFiles)
	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A without a block", x.unblocked)
	t.Log("B loses its power")
	x.gone[1] = true
	x.host("cut", 1) // A is the third node now, which is never READY, so its log does not say when it noticed
	x.takesOver(nil)
}

// A loses its power, and C begins the takeover. As that waits for a person, with both nodes stopped, C loses its power too: the attempt has no
// controller any more. The broker records that the guest of C has ended, C starts again, and a new command there ends the takeover.
func TestLabTakeoverControllerDiesThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	t.Log("A loses its power")
	x.gone[0] = true
	x.host("cut", 0)
	first := x.begins("")
	x.asks(first)
	t.Log("C loses its power in the middle of it")
	x.gone[2] = true
	x.host("cut", 2)
	x.brokerStops(2)
	x.rises(2)
	x.ends(x.begins(" --supersede "+first), nil)
}

// startsGuest starts VM m again, whose launch is over. If the broker fenced it, a person gives "hfs-fence grant" with an approval first.
func (x *takeoverVMs) startsGuest(m int) error {
	x.t.Helper()
	over, fenced, err := x.fences.Fenced(x.names[m])
	if err != nil {
		return err
	}
	if fenced {
		x.runs++
		paper, err := json.Marshal(grantrun.Approval{Version: 1, ID: uuidN(180 + x.runs).String(), Over: approvals.TargetOf(over), By: "tester"})
		if err != nil {
			return err
		}
		out := &syncBuffer{}
		err = x.fences.Grant(x.t.Context(), out, paper)
		x.t.Logf("grant: %v\n%s", err, out.String())
		if err != nil {
			return err
		}
	}
	if _, err := x.fences.Start(x.t.Context(), x.names[m]); err != nil {
		return err
	}
	x.saysLaunch(m)
	return nil
}

// rises starts VM m again, under a grant if the broker has a stop of it, and the daemon in it.
func (x *takeoverVMs) rises(m int) {
	x.t.Helper()
	if err := x.startsGuest(m); err != nil {
		x.t.Error(err)
		return
	}
	x.relaunches(m)
}

// brokerStops is a person who has the broker prove and record that the guest of VM m has ended, for no takeover.
func (x *takeoverVMs) brokerStops(m int) {
	x.t.Helper()
	target, err := x.fences.Target(x.names[m])
	if err != nil {
		x.t.Fatal(err)
	}
	x.runs++
	attempt := uuidN(176 + x.runs)
	paper, err := approvals.Read(x.signs(attempt.String(), 1, approvals.TargetOf(target)), attempt, 1)
	if err != nil {
		x.t.Fatal(err)
	}
	v := x.auth.Volumes[0]
	old := record.Authority{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Owner: x.auth.Sequencer.Node, Partner: x.auth.OwnerPartner.Node, Members: v.Replicas,
		CoordinatorTerm: 1, OwnerIncarnation: x.auth.Sequencer.Incarnation, PartnerIncarnation: x.auth.OwnerPartner.Incarnation}
	next := old
	next.Epoch, next.CoordinatorTerm = old.Epoch+1, 2
	raw, err := codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: paper.Run, PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(x.fences.Allowlist()), Recovery: attempt, Target: target,
		Form1:              codec.Form1Binding{PlanSHA256: paper.Plan, Predecessors: []record.Authority{old}, Successors: []record.Authority{next}},
		ServingGenerations: []record.UUID{x.volume}, Nonce: record.Hash{5, x.runs}, Authorization: paper.Authorization})
	if err != nil {
		x.t.Fatal(err)
	}
	looks, calls := x.found.Looks(), x.t.TempDir()
	node, err := brokerfiles.NewClient(x.t.Context(), calls, transport.WallClock())
	if err != nil {
		x.t.Fatal(err)
	}
	asks, cancel := context.WithTimeout(x.t.Context(), time.Second)
	defer cancel()
	if _, err := node.Submit(asks, raw); !errors.Is(err, exclusion.ErrStillAsked) {
		x.t.Fatal(err)
	}
	if err := x.runsBroker(x.t.Context(), calls); err != nil {
		x.t.Fatal(err)
	}
	if res, err := node.Submit(x.t.Context(), raw); err != nil || res.Unknown {
		x.t.Fatalf("the broker does not prove that %s has ended: %+v, %v", x.names[m], res, err)
	}
	if x.found.Looks() == looks {
		x.t.Fatal("the broker did not look at its inventory")
	}
	x.t.Logf("the broker recorded that %s has ended", x.names[m])
}

// relaunches starts the daemon of VM m, which lost its power and runs again, with a client unless clients mount the volume. The daemon clears
// the socket that the dead one left.
func (x *takeoverVMs) relaunches(m int) {
	x.t.Helper()
	x.flags = x.restartFlags // the first launch alone forms
	x.earlier[m] += x.logs[m].String() + "\n"
	x.again[m]++
	x.on(m, nil, "mkdir -m 700 "+x.client(m))
	x.launches(m, !x.configs[m].AllOriginNFSLabMount)
	x.gone[m] = false
}

// comesBack starts VM m again, brings its daemon the files of the successor, and waits until it has all copies.
func (x *takeoverVMs) comesBack(m int) {
	x.t.Helper()
	x.joins(m)
	x.copiesAt(m, x.at, x.next)
	x.t.Logf("%s is back and has the copies", x.names[m])
}

// joins starts VM m again, and its daemon with the files of the successor.
func (x *takeoverVMs) joins(m int) {
	x.t.Helper()
	if err := x.startsGuest(m); err != nil {
		x.t.Fatal(err)
	}
	var r admin.TakeoverReply
	if err := json.Unmarshal(x.homelabfs(x.at, "takeover-base --config "+x.dir+"/config.json --volume "+x.volume.String()), &r); err != nil || len(r.Files) != 2 {
		x.t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		x.on(m, bytes.NewReader(x.on(x.at, nil, "cat "+name)), "umask 077; cat >"+name)
	}
	text, _ := strings.CutPrefix(filepath.Ext(r.Files[0]), ".successor-")
	if n, err := hex.Decode(x.hash[:], []byte(text)); err != nil || n != len(x.hash) {
		x.t.Fatalf("no hash in %s: %v", r.Files[0], err)
	}
	x.relaunches(m)
}

// copiesAt waits until node m has the journals of these nodes, but for a few frames.
func (x *takeoverVMs) copiesAt(m int, nodes ...int) {
	x.t.Helper()
	for _, from := range nodes {
		x.until("the copies of "+x.names[from]+" at "+x.names[m], func() error {
			lag, err := x.lag(from)
			if err != nil {
				return err
			}
			for _, e := range lag.Entries {
				if e.ReplicaNode == x.configs[m].NodeID && e.StreamOrigin == x.configs[from].NodeID && e.FramesBehind < 20 {
					return nil
				}
			}
			return fmt.Errorf("%+v", lag.Entries)
		})
	}
}

// unblocked says what the plan at x.at has against a takeover.
func (x *takeoverVMs) unblocked() error {
	blocks, err := x.plan(x.at)
	if err == nil && len(blocks) != 0 {
		err = fmt.Errorf("%v", blocks)
	}
	return err
}

// ready waits until all three serve, both clients have written each file twice, C holds that and nothing blocks a takeover there.
func (x *takeoverVMs) ready() {
	x.t.Helper()
	x.opened()
	x.goesOn(1, 2*vmFiles)
	x.goesOn(2, 2*vmFiles)
	if most := os.Getenv("HFS_TAKEOVER_WRITES"); most != "" { // that many in all before the loss, to see how the length of a takeover grows
		want, err := strconv.Atoi(most)
		if err != nil {
			x.t.Fatal(err)
		}
		all := func() int { return len(x.writes(1, "done")) + len(x.writes(2, "done")) }
		for all() < want {
			x.goesOn(1, vmFiles)
		}
		x.t.Logf("%d writes are confirmed", all())
	}
	x.holdsAll()
	x.newGuests()
	x.t.Log("C holds what both clients wrote, and nothing blocks a takeover")
}

func (x *takeoverVMs) opened() {
	x.t.Helper()
	for m := range x.configs {
		x.until("the etcd gate of "+x.names[m], func() error {
			lag, err := x.lag(m)
			if err == nil && (lag.EtcdGate == nil || lag.EtcdGate.State != etcdgate.Open) {
				err = fmt.Errorf("%+v", lag.EtcdGate)
			}
			return err
		})
	}
	x.t.Log("all gates are open")
}

// newGuests is the person who says at each node that no broker ever stopped a guest of this cluster.
func (x *takeoverVMs) newGuests() {
	x.t.Helper()
	for m := range x.configs {
		if x.spare != 0 && m == x.spare {
			continue // it is never asked for a floor
		}
		x.homelabfs(m, "takeover-floors --config "+x.dir+"/config.json --volume "+x.volume.String()+" --new-guests")
	}
	x.until("a plan without a block", x.unblocked)
}

// cutOff takes both ways out of node m, the private wire and etcd, and leaves ssh.
func (x *takeoverVMs) cutOff(m int) {
	x.t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(x.configs[m].AllOriginEtcdEndpoints[0], "https://"))
	if err != nil {
		x.t.Fatal(err)
	}
	other := x.addresses[(m+1)%3]
	x.on(m, nil, "kenv net.inet.ip.fw.default_to_accept=1 && kldload ipfw && "+
		"ipfw -q add deny ip from any to 10.77.0.0/24 && ipfw -q add deny ip from 10.77.0.0/24 to any && "+
		"ipfw -q add deny tcp from any to "+hostFromVM+" dst-port "+port+" && "+
		"! nc -z -w 2 "+other+" 7640 && ! nc -z -w 2 "+hostFromVM+" "+port)
}

// notices does what makes x.lost unreachable, and logs how long x.at took to see it: until its daemon said that it is not READY. Only a person or a
// program begins a takeover, so that is all there is of a detection. Behind a takeover the third node is never READY, so it cannot be x.at then.
func (x *takeoverVMs) notices(loss func()) {
	x.t.Helper()
	const ready, not = `"msg":"replication READY changed","ready":true`, `"msg":"replication READY changed","ready":false`
	is := func() bool {
		log := x.logs[x.at].String()
		return strings.LastIndex(log, ready) > strings.LastIndex(log, not)
	}
	x.until(x.names[x.at]+" to be READY", func() error {
		if !is() {
			return errors.New("it is not")
		}
		return nil
	})
	began := time.Now()
	loss()
	for end := time.Now().Add(2 * time.Minute); is(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			x.t.Fatal(x.names[x.at], " is READY long after ", x.names[x.lost], " was gone")
		}
	}
	x.t.Logf("%s noticed the loss after %v", x.names[x.at], time.Since(began).Round(100*time.Millisecond))
}

// takesOver has the controller at x.at take the volume over: takeover-start, a carrier to the fence host, and the approval that the status asks for.
// Before the approval no write of a client is confirmed, and wait is called there. Behind the end x.at has all that a client was told of,
// and goes on.
func (x *takeoverVMs) takesOver(wait func()) { x.t.Helper(); x.ends(x.begins(""), wait) }

// begins gives the command, with more options if there are any, and waits until the attempt has begun.
func (x *takeoverVMs) begins(more string) (attempt string) {
	x.t.Helper()
	var r admin.TakeoverReply
	x.until("takeover-start", func() error { // a slow disk can take the time of the plan
		out, err := x.try(x.at, nil, x.program()+"takeover-start"+x.named()+more)
		if err == nil {
			err = json.Unmarshal(out, &r)
		}
		if err != nil || r.Attempt == "" {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	})
	x.t.Log("attempt ", r.Attempt)
	return r.Attempt
}

// ends carries the files of the attempt, is the person that it asks, and waits until the volume goes on. wait is before the first approval.
func (x *takeoverVMs) ends(attempt string, wait func()) {
	x.t.Helper()
	began := time.Now()
	before := make([]int, len(x.configs))
	x.finishes(attempt, func() {
		for m := range before {
			before[m] = len(x.writes(m, "done"))
		}
		time.Sleep(10 * time.Second)
		for m, n := range before {
			if len(x.writes(m, "done")) != n {
				x.t.Errorf("%s confirms writes behind its stop", x.names[m])
			}
		}
		if wait != nil {
			wait()
		}
	})
	x.goesOn(x.at, 2*vmFiles)
	x.holdsAll()
	if n := len(x.writes(x.next, "done")); n != before[x.next] {
		x.t.Errorf("%s has the order now, and confirmed %d writes to its own client", x.names[x.next], n-before[x.next])
	}
	x.t.Logf("%s has all that the clients wrote, and goes on, %v after the command", x.names[x.at], time.Since(began).Round(time.Second))
}

// finishes is ends without a look at any client.
func (x *takeoverVMs) finishes(attempt string, wait func()) {
	x.t.Helper()
	began := time.Now()
	ctx, cancel := context.WithCancel(x.t.Context())
	var carrier sync.WaitGroup
	carrier.Go(func() { x.carries(ctx, x.at, x.fence()) })
	defer func() { cancel(); carrier.Wait() }()

	want, looks := x.asks(attempt), x.found.Looks()
	x.t.Logf("the pair is stopped, and %s waits for %s, %v after the command", x.names[x.at], want.File, time.Since(began).Round(time.Second))
	wait()
	x.approves(want, attempt)
	did := map[string]bool{want.File: true}
	x.comesTo(attempt, "the end", func(c *admin.TakeoverController) bool {
		if a := c.Approval; a != nil && !did[a.File] { // one for each guest that the broker is asked about
			did[a.File] = true
			if a.Number > 8 {
				x.t.Fatalf("approval %d, and the broker still proves no end: %+v", a.Number, c)
			}
			if x.hangs != nil && a.Number == 2 {
				x.hangs()
			}
			x.approves(*a, attempt)
		}
		return c.Over
	})
	x.t.Logf("the takeover is FINISHED, %v after the command", time.Since(began).Round(time.Second))
	if want.Stop && x.found.Looks() == looks {
		x.t.Error("the broker stopped a guest and did not look at its inventory")
	}
	if out, err := x.vm(x.t.Context(), "list").Output(); err != nil || !strings.Contains(lineOf(string(out), x.names[x.lost]), " off") {
		x.t.Errorf("the VM of the lost node is not off: %v\n%s", err, out)
	}
}

func lineOf(text, name string) string {
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, name+" ") {
			return line
		}
	}
	return ""
}

// asks waits for the approval that the attempt asks a person for.
func (x *takeoverVMs) asks(attempt string) (want admin.TakeoverApproval) {
	x.t.Helper()
	x.comesTo(attempt, "the wait for a person", func(c *admin.TakeoverController) bool {
		if c.Approval != nil {
			want = *c.Approval
		}
		return c.Approval != nil
	})
	return want
}

// comesTo waits until the attempt is as is says, with the patience of until for each step: with a slow disk one can take minutes.
// An end other than FINISHED is a failure, whatever is waited for.
func (x *takeoverVMs) comesTo(attempt, what string, is func(*admin.TakeoverController) bool) {
	x.t.Helper()
	said := ""
	for done := false; !done; {
		x.until(what, func() error {
			confirmed := 0
			if x.sees != nil {
				confirmed = x.confirmed(x.at)
			}
			lag, err := x.lag(x.at)
			if err != nil {
				return err
			}
			c := lag.Takeover.Controller
			if c == nil || c.Attempt != attempt {
				return fmt.Errorf("%+v", c)
			}
			if c.Over && c.State != "FINISHED" {
				x.t.Fatalf("%s: %+v", what, c)
			}
			if x.sees != nil {
				x.sees(c.Step, confirmed)
			}
			now := c.Step + " " + c.State
			if done = is(c); !done && now == said {
				return fmt.Errorf("%+v", c)
			}
			if now != said {
				x.t.Logf("%s %s: %s", time.Now().Format(time.TimeOnly), now, c.Detail)
			}
			said = now
			return nil
		})
	}
}

// approves is the person at the fence host and at the controller: the plan of a run, and the paper for the one stop that it asks for.
func (x *takeoverVMs) approves(want admin.TakeoverApproval, attempt string) {
	x.t.Helper()
	target := approvals.Target{VM: want.VM, Node: want.Node, Incarnation: want.Incarnation, Launch: want.Launch}
	stops, err1 := target.Codec()
	of, err2 := x.fences.Target(x.names[x.lost])
	if x.spare != 0 && want.Node == x.configs[x.spare].NodeID {
		of, err2 = x.fences.Target(x.names[x.spare])
	}
	if err := errors.Join(err1, err2); err != nil || want.Stop && stops != of { // else the broker is only asked what it recorded
		x.t.Fatalf("the controller wants to stop %+v, and the lost node is %+v: %v", stops, of, err)
	}
	raw := x.signs(attempt, want.Number, target)
	name := x.fence() + "/" + want.File
	x.on(x.at, bytes.NewReader(raw), "umask 077; cat >"+name+".new && mv "+name+".new "+name)
	x.t.Log("approved: ", want.File)
}

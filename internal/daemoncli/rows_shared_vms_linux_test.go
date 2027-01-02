package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sharedMount does the calls of sharednames_test.go in a mount, a line of JSON for each and one for each answer. A file is read and written around the
// cache of the kernel. The kernel makes a new file and sets its mode in two calls, so if another client removes it in between nobody knows: doubt.
const sharedMount = `import errno, json, os, stat, sys
top = sys.argv[1]
os.umask(0)
codes = {errno.EEXIST: "exists", errno.ENOENT: "not_found", errno.ENOTEMPTY: "not_empty", errno.EISDIR: "type", errno.ENOTDIR: "type"}
def shows(s):
    return {"File": s.st_ino, "Kind": "directory" if stat.S_ISDIR(s.st_mode) else "file", "Mode": stat.S_IMODE(s.st_mode), "Nlink": s.st_nlink, "Size": s.st_size}
def does(c):
    do, name, to = c["Do"], "/".join(p for p in (top, c["Dir"], c["Name"]) if p), "/".join((top, c["Dir"], c["To"]))
    if do == "create":
        fd = os.open(name, os.O_CREAT | os.O_EXCL | os.O_WRONLY, c["Mode"])
        try: return shows(os.fstat(fd))
        finally: os.close(fd)
    if do == "mkdir":
        os.mkdir(name, c["Mode"])
        return shows(os.stat(name))
    if do in ("unlink", "rmdir"):
        return getattr(os, do)(name) or {}
    if do == "rename":
        return os.rename(name, to) or {}
    if do in ("read", "write"):
        fd = os.open(name, os.O_DIRECT | (os.O_RDONLY if do == "read" else os.O_WRONLY | os.O_SYNC))
        try:
            a = {"File": os.fstat(fd).st_ino}
            if do == "read": a["Data"] = os.pread(fd, 64, 0).decode()
            else: a["Count"] = os.pwrite(fd, c["Data"].encode(), c["Offset"])
            return a
        finally: os.close(fd)
    s = os.stat(name)
    if do == "lookup": return shows(s)
    if do == "truncate": os.truncate(name, c["Size"])
    elif do == "chmod": os.chmod(name, c["Mode"])
    elif do == "link": os.link(name, to)
    else: raise ValueError(do)
    return {"File": s.st_ino}
for line in iter(sys.stdin.readline, ""):
    c = json.loads(line)
    try: a = dict(does(c), Code="ok")
    except OSError as e:
        a = {"Code": codes.get(e.errno, "error"), "Text": str(e)}
        if e.errno == errno.ESTALE: a["Code"] = {"create": "doubt", "lookup": "none"}.get(c["Do"], "error")
    print(json.dumps(a), flush=True)
`

// sharedLine runs command on VM m and gives its client the calls in lines of JSON.
func (v *labVMs) sharedLine(m int, command string) func(sharedCall) sharedAnswer {
	t := v.t
	t.Helper()
	c := v.vm(context.Background(), "ssh", v.names[m], command)
	var said bytes.Buffer
	c.Stderr = &said
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = c.Process.Kill() // a program in a mount that is gone does not end
		_, _ = io.Copy(io.Discard, out)
		if err := c.Wait(); said.Len() > 0 {
			t.Logf("%s on %s: %v\n%s", command, v.names[m], err, said.String())
		}
	})
	asks, answers := json.NewEncoder(in), json.NewDecoder(bufio.NewReader(out))
	return func(call sharedCall) (a sharedAnswer) {
		err := asks.Encode(call)
		if err == nil {
			err = answers.Decode(&a)
		}
		if err != nil {
			return sharedAnswer{Code: "error", Text: fmt.Sprintf("%s on %s: %v", command, v.names[m], err)}
		}
		return a
	}
}

// sharedInside are two clients inside the daemon of node m, whose own clients rest from now on.
func (x *takeoverVMs) sharedInside(m int) (clients []*sharedClient) {
	x.t.Helper()
	x.on(m, nil, "touch "+x.client(m)+"/hold")
	for n := range 2 {
		clients = append(clients, sharedAt("client", m, n, false, x.sharedLine(m, x.as()+"nc -U "+x.client(m)+"/ask")))
	}
	x.until("an answer at "+x.names[m], func() error {
		if a := clients[0].does(sharedCall{Do: "lookup", Name: "no such name"}); a.Code != "not_found" {
			return fmt.Errorf("%+v", a)
		}
		return nil
	})
	return clients
}

// Clients at two nodes change the same few names and files at once, and sim.CheckConcurrentHistory judges each history of all of them (task jr3, finding
// D5 of the October audit). Here two clients are inside each of the daemons of B and C. The wire of C is cut in the middle of their calls and mended, and
// then A loses its power in the middle of them: each call without an answer counted once or not at all, for all clients alike. Behind the takeover B has the
// order and takes no more calls of a client inside it, so C's clients go on alone. An A that comes back only keeps copies (OldOwnerReturns).
//
// The node that gives the order takes no calls of a client inside it, so clients at all three nodes are in TestLabRowSharedMountsThreeVMs.
func TestLabRowSharedNamesThreeVMs(t *testing.T) {
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		c.AllOriginNamelessEnd = true
	}, true)
	x.ready()
	b, c := x.sharedInside(1), x.sharedInside(2)
	both := []*sharedClient{c[0], b[0], c[1], b[1]}
	run := newSharedRun(t, x.volume)
	run.does(8, both)
	x.cutsUnder(2, run, both)
	run.does(2, both)
	x.diesUnder(run, both)
	run.does(4, c)
	run.all.said(t, both)
}

// The same with programs in the mounts at A, at B and at C (key all_origin_nfs_lab_partner), made by the kernel of r0. B and C each take the calls of their
// own mount, and A passes those of its mount to one of the two. The wire of B is cut and mended in the middle of the calls, and then that of C. Each time a
// call of a program at A may be in doubt, by design (docs/design/Lab-mount-without-C.md), and no other. Then the program at B rests, and A loses its power
// under two programs at C. They get no error. Behind the takeover B has the order, and the mount at B goes on by way of C.
func TestLabRowSharedMountsThreeVMs(t *testing.T) {
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover, c.AllOriginNFSLabPartner, c.AllOriginNamelessEnd = true, true, true
	}, false)
	x.startsClient()
	x.opened()
	x.on(3, nil, "mkdir -p -m 700 "+x.dir)
	x.newGuests()
	x.put(3, "shared.py", strings.NewReader(sharedMount))
	var unknown atomic.Int64 // errors of a program at A
	in := func(m, n int) *sharedClient { return x.sharedIn(m, n, x.dir+"/"+x.names[m], &unknown) }
	for m := range 3 {
		x.logged(m, labReady)
		x.on(3, nil, "mkdir "+x.dir+"/"+x.names[m]+" && mount -t nfs -o "+labMountOptions+" "+x.addresses[m]+":/ "+x.dir+"/"+x.names[m])
	}
	c, b, a := []*sharedClient{in(2, 0), in(2, 1)}, in(1, 0), in(0, 0)
	all := []*sharedClient{c[0], b, a, c[1]}
	run := newSharedRun(t, x.volume)
	run.does(8, all)
	x.cutsUnder(1, run, all)
	run.does(2, all)
	x.cutsUnder(2, run, all)
	run.does(2, all)
	run.all.said(t, all)
	x.on(3, nil, "umount "+x.dir+"/"+x.names[0]) // no program of A has a file open
	x.diesUnder(run, c)
	run.does(4, all[:2])
	t.Logf("%d of %d calls in doubt were errors at A", unknown.Load(), run.all.doubts)
	if run.all.doubts != int(unknown.Load()) {
		t.Error("a call at B or C was in doubt")
	}
	x.on(3, nil, "umount "+x.dir+"/"+x.names[1]+" "+x.dir+"/"+x.names[2])
}

// sharedIn is a program in dir, a mount of node m. One at A can get an error for a call that went by way of another node
// (docs/design/Lab-mount-without-C.md): nobody can say what became of it. unknown counts these.
func (x *takeoverVMs) sharedIn(m, n int, dir string, unknown *atomic.Int64) *sharedClient {
	x.t.Helper()
	does := x.sharedLine(3, "exec python3 "+x.dir+"/shared.py "+dir)
	return sharedAt("mount", m, n, true, func(c sharedCall) sharedAnswer {
		a := does(c)
		if m == 0 && a.Code == "error" && strings.HasPrefix(a.Text, "[Errno 5]") && c.Do != "lookup" && c.Do != "read" {
			a.Code = "doubt"
			unknown.Add(1)
		}
		return a
	})
}

// Real daemons, and NFS calls without a kernel at all three at once.
func TestThreeMountsShareNames(t *testing.T) {
	l := newPartnerLab(t, true)
	var clients []*sharedClient
	for _, m := range []int{2, 1, 0} {
		at := l.mountAt(m, nameOf(m))
		clients = append(clients, sharedAt("mount", m, 0, false, (&sharedRaw{rpc: at.rpc, root: at.root}).does))
	}
	run := newSharedRun(t, uuidN(7))
	run.does(12, clients)
	run.all.said(t, clients)
}

// startsClient starts the Linux VM, and stops it at the end.
func (v *labVMs) startsClient() {
	v.t.Helper()
	v.host("start", 3)
	v.t.Cleanup(func() {
		if out, err := v.vm(context.Background(), "stop", v.names[3]).CombinedOutput(); err != nil {
			v.t.Errorf("stop %s: %v\n%s", v.names[3], err, out)
		}
	})
	v.on(3, nil, "command -v mount.nfs >/dev/null || dnf -y -q install nfs-utils")
}

// cutsUnder takes the wire from node m for a while, in the middle of a round.
func (x *takeoverVMs) cutsUnder(m int, run *sharedRun, clients []*sharedClient) {
	x.t.Helper()
	x.t.Log("the wire of " + x.names[m] + " is cut")
	run.across(clients, false, func() { x.cuts(m, wireOff) }, func() {
		time.Sleep(20 * time.Second)
		x.heals(m, wireOff)
		x.t.Log("the wire of " + x.names[m] + " is mended")
	})
}

// diesUnder takes the power from A in the middle of a round, and C takes over before the clients begin another call.
func (x *takeoverVMs) diesUnder(run *sharedRun, clients []*sharedClient) {
	x.t.Helper()
	x.until("a plan without a block", x.unblocked)
	x.gone[0] = true
	run.across(clients, true, func() { x.host("cut", 0); x.t.Log("A lost its power") }, func() {
		x.finishes(x.begins(""), func() {})
	})
}

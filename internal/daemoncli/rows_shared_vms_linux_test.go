package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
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
// D5 of the October audit).
//
// "inside": two clients inside each of the daemons of B and C. The wire of C is cut in the middle of their calls and mended, and then A loses its power
// in the middle of them: each call without an answer counted once or not at all, for all clients alike. Behind the takeover B has the order and takes
// no more calls of a client inside it. A comes back, and its clients and those of C are at the same names.
//
// "mounts": the volume mounted at A and at C by the kernel of r0. A passes the calls of its mount to the NFS server at C (normalnode.LabRelay), so this is
// two mounts of one server, and "inside" is where two nodes give calls of their own. The wire of B is cut and mended under both mounts. That of C
// only when the mount at A is gone: with it the export of A ends for good and gives errors, by design. Then A loses its power. The two programs in the
// mount at C get no error from either.
//
// B has no export, and no client goes inside a daemon with one, so no history has clients at all three nodes.
func TestLabRowSharedNamesThreeVMs(t *testing.T) {
	t.Run("inside", func(t *testing.T) {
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
		x.comesBack(0)
		a := x.sharedInside(0)
		run.does(8, []*sharedClient{c[0], a[0], c[1], a[1]})
		run.all.said(t, append(both, a...))
	})
	t.Run("mounts", func(t *testing.T) {
		x := newTakeoverVMsWith(t, func(c *Config, listen string) {
			withVMTakeover(c, listen)
			withLabMount(c, listen)
			c.AllOriginNFSLabTakeover, c.AllOriginNamelessEnd = true, true
		}, false)
		x.startsClient()
		x.opened()
		x.on(3, nil, "mkdir -p -m 700 "+x.dir)
		a, c, _ := x.mountFormed(labMountOptions)
		x.newGuests()
		x.put(3, "shared.py", strings.NewReader(sharedMount))
		in := func(m, n int, mount string) *sharedClient {
			return sharedAt("mount", m, n, true, x.sharedLine(3, "exec python3 "+x.dir+"/shared.py "+mount))
		}
		both := []*sharedClient{in(2, 0, c), in(0, 0, a), in(2, 1, c), in(0, 1, a)}
		run := newSharedRun(t, x.volume)
		run.does(8, both)
		x.cutsUnder(1, run, both)
		run.does(2, both)
		run.all.said(t, both)
		x.on(3, nil, "umount "+a) // no program of A has a file open
		atC := []*sharedClient{both[0], both[2]}
		x.cutsUnder(2, run, atC)
		run.does(2, atC)
		x.diesUnder(run, atC)
		run.does(2, atC)
		if run.all.doubts != 0 {
			t.Errorf("%d calls in a hard mount were in doubt", run.all.doubts)
		}
		x.on(3, nil, "umount "+c)
	})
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

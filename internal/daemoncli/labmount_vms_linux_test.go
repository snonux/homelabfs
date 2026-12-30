package daemoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
)

// labMountOptions are those of a client that trusts no cache for long: every look
// asks the server (noac), also whether a name exists.
const labMountOptions = "vers=3,proto=tcp,port=20490,mountport=20490,mountproto=tcp,nolock,hard,timeo=600,retrans=2,noac,lookupcache=none"

// labMountPrograms change the volume through one mount, $1, and look at the
// result through the other, $2. $3 names the round.
const labMountPrograms = `set -euo pipefail
d=$1/$3 e=$2/$3
mkdir "$d"
echo "hello from $3" >"$d/text"
[ "$(cat "$e/text")" = "hello from $3" ]
head -c 10000 /dev/urandom >/run/hfs-$3
dd if=/run/hfs-$3 of="$d/data" bs=4096 conv=fsync status=none
cmp /run/hfs-$3 "$e/data"
echo "a second line" >>"$d/text"
[ "$(wc -l <"$e/text")" = 2 ]
echo short >"$d/text" # an existing file, cut to nothing first
[ "$(cat "$e/text")" = short ]
mv "$d/text" "$d/moved"
[ ! -e "$e/text" ] && [ "$(cat "$e/moved")" = short ]
ln -s moved "$d/symlink"
[ "$(cat "$e/symlink")" = short ]
ln "$d/moved" "$d/second"
[ "$(stat -c %h "$e/moved")" = 2 ]
chmod 600 "$d/moved"
[ "$(stat -c %a "$e/second")" = 600 ]
touch "$d/moved"
truncate -s 3 "$d/moved"
[ "$(cat "$e/second")" = sho ]
( set -C; ! echo x >"$e/moved" ) 2>/dev/null # O_EXCL finds the other client's file
[ "$(ls "$e")" = "$(printf 'data\nmoved\nsecond\nsymlink')" ]
python3 - "$d/pages" "$e/pages" <<'P'
# The other client changes page 1 while this one has it in its cache and the file
# open. This one then writes page 0. It must not take the new times for its own:
# the next open has to show the other client's page (close-to-open).
import os, sys
def page(fd): return os.pread(fd, 4096, 4096)
mine = os.open(sys.argv[1], os.O_RDWR | os.O_CREAT, 0o644)
os.pwrite(mine, b"o" * 4096, 4096)
assert page(mine) == b"o" * 4096
other = os.open(sys.argv[2], os.O_RDWR)
os.pwrite(other, b"n" * 4096, 4096)
os.pwrite(mine, b"m", 0)
print("still open for writing, page of the other client:", "new" if page(mine) == b"n" * 4096 else "old")
os.close(mine)
mine = os.open(sys.argv[1], os.O_RDONLY)
assert page(mine) == b"n" * 4096, "an old page after the next open"
os.close(other)
other = os.open(sys.argv[2], os.O_RDONLY)
assert os.pread(other, 1, 0) == b"m"
P
rm "$d/pages"
rm "$e/second" "$d/data" # each side removes one
[ "$(ls -A "$d")" = "$(printf 'moved\nsymlink')" ]
rm "$d/moved" "$d/symlink"
rmdir "$e"
[ ! -e "$d" ]
echo "ROUND $3 OK"
`

// labGuestOptions are the profile that guests use (docs/NFS6-result.md): a cached answer may
// be a second old, and "no such file" is always asked. The control keeps answers for 4 s.
const (
	labGuestOptions   = "vers=3,proto=tcp,port=20490,mountport=20490,mountproto=tcp,nolock,hard,timeo=600,retrans=2,actimeo=1,lookupcache=positive"
	labControlOptions = "vers=3,proto=tcp,port=20490,mountport=20490,mountproto=tcp,nolock,hard,timeo=600,retrans=2,actimeo=4,lookupcache=positive"
)

// mountBoth forms the volume and mounts it on the client VM at A and at C.
func (v *labVMs) mountBoth() (a, c string, umount func()) {
	v.t.Helper()
	return v.mountWith(labMountOptions)
}

func (v *labVMs) mountWith(options string) (a, c string, umount func()) {
	v.t.Helper()
	v.form()
	return v.mountFormed(options)
}

// mountFormed is mountWith for a volume that is formed.
func (v *labVMs) mountFormed(options string) (a, c string, umount func()) {
	v.t.Helper()
	v.logged(0, labReady)
	v.logged(2, labReady)
	v.logged(1, labIsB)
	a, c = v.dir+"/a", v.dir+"/c"
	v.on(3, nil, "umask 022; mkdir "+a+" "+c+
		" && mount -t nfs -o "+options+" "+v.addresses[0]+":/ "+a+
		" && mount -t nfs -o "+options+" "+v.addresses[2]+":/ "+c)
	mounted := true
	v.t.Cleanup(func() {
		if mounted { // the test failed: free the VM for the next run
			_ = v.vm(context.Background(), "ssh", v.names[3], "umount -f -l "+a+" "+c).Run()
		}
	})
	return a, c, func() {
		mounted = false
		v.on(3, nil, "umount "+a+" && umount "+c)
	}
}

// labSaves saves a file by rename, as an editor does, and adds a line to a log, each with an
// fsync, now through one mount and now through the other, and reads both through the other.
// Arguments: the two mounts, the first and the last turn.
const labSaves = `import os, sys, time
mounts, first, last = sys.argv[1:3], int(sys.argv[3]), int(sys.argv[4])
def put(path, flags, data):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | flags, 0o644)
    assert os.write(fd, data) == len(data)
    os.fsync(fd)
    os.close(fd)
slowest = 0
for n in range(first, last):
    here, there = mounts[n % 2], mounts[1 - n % 2]
    data, start = (b"turn %d " % n) * 400, time.time()
    put(here + "/new", os.O_EXCL, data)
    os.rename(here + "/new", here + "/saved")
    put(here + "/log", os.O_APPEND, b"%d\n" % n)
    slowest = max(slowest, time.time() - start)
    assert open(there + "/saved", "rb").read() == data, n
    assert open(there + "/log").read() == "".join("%d\n" % i for i in range(n + 1)), n
    assert sorted(os.listdir(there)) == ["log", "saved"], n
print("SAVES %d to %d OK, slowest turn %.1f s" % (first, last, slowest))
`

// labAges changes a file, a name or a folder through one mount while a thread looks at it all
// the time through the other, so that its cache is as fresh as it can be. The age of an old
// answer is the start of that look, counted from the end of the change. Arguments: the mount
// that changes, the one that looks, the round, the seconds that the mounts keep an answer.
const labAges = `import json, os, sys, threading, time
here, there, turn, cache = sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4])
os.mkdir(here + "/" + turn)
here, there = here + "/" + turn, there + "/" + turn
def put(name, data, flags=os.O_TRUNC):
    fd = os.open(here + "/" + name, os.O_WRONLY | os.O_CREAT | flags, 0o644)
    assert os.write(fd, data) == len(data)
    os.fsync(fd)
    os.close(fd)
def read(name):
    with open(there + "/" + name, "rb") as f: return f.read()
def exists(name):
    try: os.stat(there + "/" + name)
    except FileNotFoundError: return False
    return True
for name in ("reopen", "stat", "held", "removed", "renamed"): put(name, b"old")
put("other", b"new")
held = os.open(there + "/held", os.O_RDONLY)
kinds = { # the look, what it finds after the change, the change, the longest age allowed
    "reopen": (lambda: read("reopen"), b"new", lambda: put("reopen", b"new"), 0),
    "missing": (lambda: exists("missing"), True, lambda: put("missing", b"x"), 0),
    "stat": (lambda: os.stat(there + "/stat").st_size, 5, lambda: put("stat", b"er", os.O_APPEND), cache + 0.5),
    "held": (lambda: os.pread(held, 9, 0), b"new", lambda: put("held", b"new", 0), cache + 0.5),
    "removed": (lambda: exists("removed"), False, lambda: os.remove(here + "/removed"), cache + 0.5),
    "renamed": (lambda: read("renamed"), b"new", lambda: os.rename(here + "/other", here + "/renamed"), cache + 0.5),
    "list": (lambda: "listed" in os.listdir(there), True, lambda: os.mkdir(here + "/listed"), cache + 0.5),
}
ages = {}
for kind, (look, new, change, limit) in kinds.items():
    looks, stop = [], threading.Event()
    def watch():
        while not stop.is_set():
            start = time.monotonic()
            try: seen = look()
            except OSError as err: seen = repr(err)
            looks.append((start, seen))
            time.sleep(0.01)
    assert look() != new, kind
    thread = threading.Thread(target=watch)
    thread.start()
    time.sleep(0.3)
    try:
        change()
        end = time.monotonic()
        time.sleep(cache + 2)
    finally:
        stop.set()
        thread.join()
    after = [(start - end, seen) for start, seen in looks if start >= end]
    old = [age for age, seen in after if seen != new]
    ages[kind] = round(max(old, default=0), 2)
    assert after and after[-1][1] == new, (kind, after[-3:])
    assert not old or max(old) <= limit, (kind, max(old), [seen for age, seen in after if seen != new][-1])
os.close(held)
print("AGES %s OK %s" % (turn, json.dumps(ages)))
`

// Two clients with the options that guests use, one at A and one at C: a new open and a
// missing name are never answered from the cache, all else is old for about a second at most.
// After that time each sees all that the other did, also when B has stopped.
//
// A change takes about a second on emulated machines, so an answer from before it has mostly
// run out when it returns, and the ages are near zero. Only the control, which keeps answers
// for longer, shows that the test sees an old one.
func TestLabMountCachedThreeVMs(t *testing.T) {
	v := startLabVMs(t, func(c *Config, listen string) { withLabMount(c, listen); withLabRetirement(c) })
	a, c, umount := v.mountWith(labControlOptions)
	ages := func(from, to, turn string, cache int) (oldest float64) {
		t.Helper()
		out := v.on(3, strings.NewReader(labAges), "python3 - "+from+" "+to+" "+turn+" "+itoa(cache))
		_, found, ok := strings.Cut(string(out), "AGES "+turn+" OK ")
		var ages map[string]float64
		if !ok || json.Unmarshal([]byte(found), &ages) != nil || len(ages) != 7 {
			t.Fatalf("%s: %s", turn, out)
		}
		t.Logf("%s", out)
		for _, age := range ages {
			oldest = max(oldest, age)
		}
		return oldest
	}
	kept := func(seconds string) {
		t.Helper()
		mounts := v.on(3, nil, "grep "+v.dir+" /proc/mounts")
		want := "acregmin=" + seconds + ",acregmax=" + seconds + ",acdirmin=" + seconds + ",acdirmax=" + seconds
		if bytes.Count(mounts, []byte(want)) != 2 || bytes.Count(mounts, []byte("lookupcache=pos")) != 2 {
			t.Fatalf("other options than asked for:\n%s", mounts)
		}
	}
	kept("4")
	for turn, way := range map[string][2]string{"control-A": {a, c}, "control-C": {c, a}} {
		if oldest := ages(way[0], way[1], turn, 4); oldest < 1.5 {
			t.Fatalf("%s: answers kept for 4 s were %.2f s old at most: the test does not see old ones", turn, oldest)
		}
	}
	v.on(3, nil, "umount "+a+" && umount "+c+" && mount -t nfs -o "+labGuestOptions+" "+v.addresses[0]+":/ "+a+
		" && mount -t nfs -o "+labGuestOptions+" "+v.addresses[2]+":/ "+c)
	kept("1")
	ages(a, c, "at-A", 1)
	ages(c, a, "at-C", 1)
	v.term(1)
	ages(a, c, "at-A-without-B", 1)
	ages(c, a, "at-C-without-B", 1)
	umount()
	v.notOver(0)
	v.notOver(2)
	v.term(2)
	v.term(0)
}

// labClaims makes the same new files as another guest at the same time, each for itself alone
// (O_EXCL), and writes its own name into those that it got. Arguments: the mount, the guest.
const labClaims = `import os, sys, time
top, me = sys.argv[1], sys.argv[2]
open(top + "/ready-" + me, "x").close()
while not (os.path.exists(top + "/ready-1") and os.path.exists(top + "/ready-2")): time.sleep(0.05)
won = []
for n in range(12):
    try: fd = os.open("%s/claim-%d" % (top, n), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
    except FileExistsError: continue
    os.write(fd, me.encode())
    os.fsync(fd)
    os.close(fd)
    won.append(n)
print("WON", *won)
`

// Two guests, each with its own kernel and address, mount the volume at A and at C with the
// options that guests use. What one saved the other reads in a new open, whichever node each
// of them uses, also when B has stopped; and of two that make one file only one gets it.
// HFS_M1_GUEST2 names the VM of the second guest.
func TestLabMountTwoGuestsThreeVMs(t *testing.T) {
	name := os.Getenv("HFS_M1_GUEST2")
	if name == "" {
		t.Skip("HFS_M1_GUEST2 does not name a VM for the second guest")
	}
	var second string
	v := newLabVMs(t, func(c *Config, listen string) {
		withLabMount(c, listen)
		withLabRetirement(c)
		c.AllOriginNFSLabSecondClient = second
	})
	out, err := v.vm(t.Context(), "address", name).Output()
	if err != nil {
		t.Fatalf("no VM %s: %v", name, err)
	}
	second = strings.TrimSpace(string(out))
	v.start()
	a, c, umount := v.mountWith(labGuestOptions)
	guest := func(g int, stdin, script string) (string, error) {
		vm := v.names[3]
		if g == 2 {
			vm = name
		}
		ctx, cancel := context.WithTimeout(t.Context(), vmStep)
		defer cancel()
		cmd := v.vm(ctx, "ssh", vm, script)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(g int, script string) string {
		t.Helper()
		out, err := guest(g, "", "set -e; "+script)
		if err != nil {
			t.Fatalf("guest %d: %s: %v\n%s", g, script, err, out)
		}
		return out
	}
	t.Cleanup(func() {
		if t.Failed() {
			_, _ = guest(2, "", "umount -f -l "+a+" "+c)
		}
	})
	must(2, "mkdir -p "+a+" "+c+"; mount -t nfs -o "+labGuestOptions+" "+v.addresses[0]+":/ "+a+
		"; mount -t nfs -o "+labGuestOptions+" "+v.addresses[2]+":/ "+c)
	turn := 0
	exchange := func() {
		t.Helper()
		for _, at := range [][2]string{{a, a}, {a, c}, {c, a}, {c, c}} {
			for _, from := range []int{1, 2} {
				turn++
				to, n := 3-from, itoa(turn)
				must(from, "umask 022; echo turn "+n+" >"+at[0]+"/text; sync "+at[0]+"/text; echo "+n+" >>"+at[0]+"/log; echo new >"+at[0]+"/new-"+n)
				if got := must(to, "cat "+at[1]+"/text "+at[1]+"/new-"+n+"; tail -n 1 "+at[1]+"/log; wc -l <"+at[1]+"/log; rm "+at[1]+"/new-"+n); got != "turn "+n+"\nnew\n"+n+"\n"+n+"\n" {
					t.Fatalf("turn %s from guest %d at %s to %s: %q", n, from, at[0], at[1], got)
				}
				if got := must(from, "sleep 2; ls "+at[0]); got != "log\ntext\n" {
					t.Fatalf("turn %s, 2 s after guest %d removed a file: %q", n, to, got)
				}
			}
		}
	}
	claims := func(one, two string) {
		t.Helper()
		must(1, "mkdir -m 777 "+one+"/claims")
		var wg sync.WaitGroup
		said := [3]string{}
		for g, top := range map[int]string{1: one, 2: two} {
			wg.Go(func() {
				out, err := guest(g, labClaims, "python3 - "+top+"/claims "+itoa(g))
				if said[g] = out; err != nil {
					t.Errorf("guest %d: %v", g, err)
				}
			})
		}
		wg.Wait()
		owner := map[string]string{}
		for g := 1; g < 3; g++ {
			for _, n := range strings.Fields(strings.TrimPrefix(said[g], "WON")) {
				if owner[n] != "" {
					t.Errorf("both guests got file %s", n)
				}
				owner[n] = itoa(g)
			}
		}
		for g, top := range map[int]string{1: one, 2: two} {
			got := must(g, "cd "+top+"/claims; for n in 0 1 2 3 4 5 6 7 8 9 10 11; do echo $n $(cat claim-$n); done")
			for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
				if n, who, _ := strings.Cut(line, " "); who == "" || owner[n] != who {
					t.Errorf("guest %d reads that %q has file %s, which guest %q got", g, who, n, owner[n])
				}
			}
		}
		t.Logf("guest 1 %s guest 2 %s", said[1], said[2])
		must(2, "rm -r "+two+"/claims")
		must(1, "sleep 2")
	}
	exchange()
	claims(a, a)
	claims(c, a)
	v.term(1)
	exchange()
	must(2, "umount "+a+"; umount "+c)
	umount()
	v.notOver(0)
	v.notOver(2)
	v.term(2)
	v.term(0)
}

// A volume with retirement takes more changes than A's view has room for (63), from a stock
// Linux kernel, through both mounts and also after B has stopped. The authority comes from the
// commands that an operator uses.
func TestLabMountGoesOnThreeVMs(t *testing.T) {
	v := startLabVMs(t, func(c *Config, listen string) { withLabMount(c, listen); withLabRetirement(c) })
	a, c, umount := v.mountBoth()
	saves := func(first, last int) {
		t.Helper()
		out := v.on(3, strings.NewReader(labSaves), "python3 - "+a+" "+c+" "+itoa(first)+" "+itoa(last))
		if !bytes.Contains(out, []byte("SAVES "+itoa(first)+" to "+itoa(last)+" OK")) {
			t.Fatalf("%s", out)
		}
		t.Logf("%s", out)
	}
	for n := 0; n < 100; n += 10 { // each turn is four changes or more
		if n == 60 {
			v.term(1)
		}
		saves(n, n+10) // one ssh command has a time limit
	}
	umount()
	v.notOver(0)
	v.notOver(2)
	v.term(2)
	v.term(0)
}

// The shared volume on a stock Linux kernel: a Rocky VM mounts it at A and at C,
// on two FreeBSD VMs, and ordinary programs change it at one and read it at the
// other, both ways round, also after B has stopped.
func TestLabMountThreeVMs(t *testing.T) {
	v := startLabVMs(t, withLabMount)
	a, c, umount := v.mountBoth()
	t.Logf("kernel client:\n%s", v.on(3, nil, "uname -r; grep "+v.dir+" /proc/mounts"))
	round := func(from, to, name string) {
		t.Helper()
		out := v.on(3, strings.NewReader(labMountPrograms), "bash -s "+from+" "+to+" "+name)
		if !bytes.Contains(out, []byte("ROUND "+name+" OK")) {
			t.Fatalf("%s: %s", name, out)
		}
		t.Logf("%s", out)
	}
	round(a, c, "at-A")
	round(c, a, "at-C")
	v.term(1)
	last := v.on(3, nil, "set -e; echo without-B >"+a+"/last; cat "+c+"/last; echo again-C >>"+c+"/last; cat "+a+"/last; ls "+a)
	if string(last) != "without-B\nwithout-B\nagain-C\nlast\n" {
		t.Fatalf("without B: %q", last)
	}
	umount()
	v.notOver(0)
	v.notOver(2)
	v.term(2)
	v.term(0)
}

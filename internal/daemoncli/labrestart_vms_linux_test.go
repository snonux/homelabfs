package daemoncli

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const orderedPortFlag = " --ordered-restart-port 7641"

// formationDirs makes the exchange folder of an ordered first launch on each VM.
func (v *labVMs) formationDirs() string {
	v.t.Helper()
	dir := v.dir + "/" + uuidN(101).String()
	for m := range v.configs {
		v.on(m, nil, "mkdir -m 700 "+dir+v.given(dir))
	}
	flags := " --ordered-formation-dir " + dir
	if v.configs[0].AllOriginNFSLabRestart {
		return orderedPortFlag + flags
	}
	return flags // a takeover cluster has no port for returns
}

// ordered reports whether the daemons begin with an ordered first launch.
func (v *labVMs) ordered() bool {
	return v.configs[0].AllOriginNFSLabRestart || v.configs[0].AllOriginTakeover
}

// register is authority-register on A's VM. The certificate of the operator is there meanwhile.
func (v *labVMs) register() {
	v.t.Helper()
	user := "first"
	if v.configs[0].AllOriginTakeover {
		user = "root" // that etcd has its access control on
	}
	cert, key := v.etcd.pki.identity(v.t, user, false)
	v.putFile(0, "exchange/first.crt", cert)
	v.putFile(0, "exchange/first.key", key)
	x := v.dir + "/exchange/"
	also := ""
	for _, name := range v.also {
		also += " --also " + name
	}
	v.homelabfs(0, "authority-register --config "+v.dir+"/config.json --authority "+x+"source --cluster "+uuidN(1).String()+" --etcd-cert "+x+"first.crt --etcd-key "+x+"first.key"+also)
	v.on(0, nil, "rm "+x+"first.crt "+x+"first.key")
}

// formOrdered makes the authority with the commands that an operator uses, and carries the
// records of the first launch from node to node (docs/spec/Static-cluster.md, "The first
// authority of an ordered formation").
func (v *labVMs) formOrdered() record.NormalAuthority {
	v.t.Helper()
	a := v.form()
	v.carriesFormation()
	return a
}

// carriesFormation carries the records of the first launch.
func (v *labVMs) carriesFormation() {
	v.t.Helper()
	dir := uuidN(101).String()
	for _, kind := range []string{"attestation", "receipt"} {
		for m := range v.configs {
			name := filepath.Join(dir, formationFile(nodeOf(v.t, v.configs[m]), kind))
			path := v.dir + "/" + name
			raw := v.on(m, nil, "for i in $(jot 120); do test -s "+path+" && test -z \"$(tail -c 1 "+path+")\" && exec cat "+path+"; sleep 1; done; exit 1")
			for to := range v.configs {
				if to != m {
					v.put(to, name+".part", bytes.NewReader(raw))
					v.on(to, nil, "mv "+v.dir+"/"+name+".part "+v.dir+"/"+name)
				}
			}
		}
	}
}

// host runs a command of tools/cloud/vm.sh on the VM m itself.
func (v *labVMs) host(command string, m int) {
	v.t.Helper()
	c := v.vm(v.t.Context(), command, v.names[m])
	c.Stdout, c.Stderr = os.Stderr, os.Stderr // no pipe: the VM would hold it
	if err := c.Run(); err != nil {
		v.t.Fatalf("%s %s: %v", command, v.names[m], err)
	}
}

// Node C loses its power and comes back with its data, under a kernel client that
// mounts A and never lets go. What was confirmed is there, and the program that
// wrote while C was away ends as if nothing had happened.
func TestLabRestartThreeVMs(t *testing.T) {
	v := startLabVMs(t, withLabRestart)
	v.formOrdered()
	v.logged(0, labReady)
	v.logged(2, labReady)
	a := v.dir + "/a"
	v.on(3, nil, "umask 022; mkdir "+a+" && mount -t nfs -o "+labMountOptions+" "+v.addresses[0]+":/ "+a)
	mounted := true
	defer func() {
		if mounted { // the test failed: free the VM for the next run
			_ = v.vm(t.Context(), "ssh", v.names[3], "umount -f -l "+a).Run()
		}
	}()
	v.on(3, nil, "set -e; cd "+a+"; mkdir d; head -c 10000 /dev/urandom >/run/hfs-kept; dd if=/run/hfs-kept of=d/kept bs=4096 conv=fsync status=none; echo old >d/text; chmod 640 d/text; mv d/text d/name; sync -f d")
	v.host("cut", 2)
	<-v.exits[2] //nolint:errcheck // the ssh of a VM that is gone
	v.daemons[2] = nil
	v.logged(0, "node C is gone")
	v.on(3, nil, "nohup sh -c 'cd "+a+" && echo during >d/during && cat d/name d/during >/run/hfs-part && mv /run/hfs-part /run/hfs-waited' </dev/null >/run/hfs-waiter 2>&1 & sleep 5; ! test -s /run/hfs-waited")
	v.host("start", 2)
	v.on(2, nil, "rm "+v.dir+"/control/"+serveAdminSocket) // the operator's part after a power cut
	v.flags = orderedPortFlag + " --restart"
	v.launch(2)
	v.logged(0, "node C is back")
	v.logged(2, labReady)
	out := v.on(3, nil, "for i in $(seq 120); do test -s /run/hfs-waited && break; sleep 1; done; cat /run/hfs-waited /run/hfs-waiter; rm -f /run/hfs-waited; cd "+a+
		"; cmp /run/hfs-kept d/kept && stat -c %a d/name && echo new >>d/name && cat d/name d/during && ls d")
	if string(out) != "old\nduring\n640\nold\nnew\nduring\nduring\nkept\nname\n" {
		t.Fatalf("after C's return: %q", out)
	}
	c := v.dir + "/c" // and C serves its own clients again
	out = v.on(3, nil, "mkdir "+c+" && mount -t nfs -o "+labMountOptions+" "+v.addresses[2]+":/ "+c+" && cat "+c+"/d/name; umount "+c)
	if string(out) != "old\nnew\n" {
		t.Fatalf("at C: %q", out)
	}
	mounted = false
	v.on(3, nil, "umount "+a)
	v.notOver(0)
	v.notOver(2)
	time.Sleep(time.Second)
	v.term(2)
	v.term(1)
	v.term(0)
}

// Node C loses its power three times while two programs write, one through A and one through
// C, each write synced before the next. Both go on each time C is back, and no byte is missing or old.
// HFS_M1_CUTS is the number of rounds, each with three empty nodes and at another moment.
func TestLabRestartUnderLoadThreeVMs(t *testing.T) {
	rounds := 1
	if s := os.Getenv("HFS_M1_CUTS"); s != "" {
		var err error
		if rounds, err = strconv.Atoi(s); err != nil {
			t.Fatal(err)
		}
	}
	for i := range rounds {
		t.Run(strconv.Itoa(i), func(t *testing.T) { cutUnderLoad(t, 3+7*i%17, 3, 28, 512) })
	}
}

// The same with the larger volume, nearly filled: 220 writes of 2 KiB. Every write costs a
// record besides its data: the 238th gets NO_SPACE, also without a restart.
func TestLabRestartLargeVolumeThreeVMs(t *testing.T) {
	cutUnderLoad(t, 60, 2, 110, 2048, withLabLarge)
}

// The same on a volume that goes on: 200 writes and as many syncs, three times what A's view
// has room for. Each return begins at A's floor, and checkpoints and retirement go on between.
func TestLabRestartGoesOnThreeVMs(t *testing.T) {
	cutUnderLoad(t, 40, 3, 100, 128, withLabGoesOn)
}

// cutUnderLoad cuts C's power for the first time once the program at A has count writes confirmed. The volume
// takes 63 changes, or 255 withLabLarge, or more withLabGoesOn: two files, twice that many writes and what the mounts need.
func cutUnderLoad(t *testing.T, count, cuts, writes, size int, more ...func(*Config)) {
	v := startLabVMs(t, func(c *Config, listen string) {
		withLabRestart(c, listen)
		for _, change := range more {
			change(c)
		}
	})
	v.formOrdered()
	v.logged(0, labReady)
	v.logged(2, labReady)
	mounts := map[string]string{"a": v.addresses[0], "c": v.addresses[2]}
	mounted := true
	defer func() {
		if mounted { // the test failed: free the VM for the next run
			_ = v.vm(t.Context(), "ssh", v.names[3], "pkill -f hfs-load; umount -f -l "+v.dir+"/a "+v.dir+"/c").Run()
		}
	}()
	v.on(3, nil, "rm -f /run/hfs-load-* /run/hfs-acked-*")
	for m, address := range mounts {
		v.on(3, nil, "set -e; mkdir "+v.dir+"/"+m+"; mount -t nfs -o "+labMountOptions+" "+address+":/ "+v.dir+"/"+m+
			"; head -c "+strconv.Itoa(writes*size)+" /dev/urandom >/run/hfs-load-"+m+"; : >"+v.dir+"/"+m+"/"+m+"; : >/run/hfs-acked-"+m)
	}
	for m := range mounts {
		v.on(3, nil, "nohup sh -c 'for i in $(seq 0 "+strconv.Itoa(writes-1)+"); do dd if=/run/hfs-load-"+m+" of="+v.dir+"/"+m+"/"+m+
			" bs="+strconv.Itoa(size)+" skip=$i seek=$i count=1 conv=notrunc oflag=dsync status=none || exit 1; echo $i >>/run/hfs-acked-"+m+
			"; done; echo done >>/run/hfs-acked-"+m+"' </dev/null >/run/hfs-load-"+m+".log 2>&1 &")
	}
	for i := range cuts { // C comes back after each, and the last one leaves writes to do
		v.on(3, nil, "for i in $(seq 1200); do test $(wc -l </run/hfs-acked-a) -ge "+strconv.Itoa(count+i*(writes-count)/cuts)+" && exit 0; sleep 0.1; done; exit 1")
		v.host("cut", 2)
		<-v.exits[2] //nolint:errcheck // the ssh of a VM that is gone
		v.daemons[2] = nil
		v.loggedTimes(0, "node C is gone", i+1)
		t.Logf("confirmed at cut %d: %s", i+1, v.on(3, nil, "wc -l /run/hfs-acked-a /run/hfs-acked-c"))
		v.host("start", 2)
		v.on(2, nil, "rm "+v.dir+"/control/"+serveAdminSocket) // the operator's part after a power cut
		v.flags = orderedPortFlag + " --restart"
		v.launch(2)
		v.loggedTimes(0, "node C is back", i+1)
		v.logged(2, labReady)
		for _, line := range strings.Split(v.logs[2].String(), "\n") {
			if strings.Contains(line, "the write that was open") {
				t.Log(line)
			}
		}
	}
	for m := range mounts {
		v.on(3, nil, "for i in $(seq 300); do grep -q done /run/hfs-acked-"+m+" && break; sleep 1; done; grep -q done /run/hfs-acked-"+m+" || { cat /run/hfs-acked-"+m+" /run/hfs-load-"+m+".log; exit 1; }")
	}
	for at := range mounts {
		for m := range mounts {
			v.on(3, nil, "cmp /run/hfs-load-"+m+" "+v.dir+"/"+at+"/"+m)
		}
	}
	mounted = false
	v.on(3, nil, "umount "+v.dir+"/a "+v.dir+"/c")
	v.notOver(0)
	v.notOver(2)
	time.Sleep(time.Second)
	v.term(2)
	v.term(1)
	v.term(0)
}

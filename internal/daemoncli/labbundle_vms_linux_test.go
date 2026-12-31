package daemoncli

// Every host of a volume is lost, and a machine that never knew it gets the files back out of a set and its recovery bundle (task nv3;
// docs/spec/Backup-policy/07-recovery-bundle.md), in VMs: real ZFS, a stock Linux client as the witness, a real package.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/snapshot/writeout"
)

const (
	vmEntrance = "/var/db/hfs-recovery"     // the recovery administrator's, who is snapUser in this test. The daemons are root's
	vmAsk      = "/var/db/hfs-recovery-ask" // where that person keeps the program and the request
)

// seen is one name as a client or a copy has it.
type seen struct {
	Kind     string `json:"kind"`
	Mode     int64  `json:"mode"`
	UID      int    `json:"uid"`
	GID      int    `json:"gid"`
	Modified int64  `json:"modified"` // nanoseconds
	SHA256   string `json:"sha256"`
	Target   string `json:"target"`
	Same     string `json:"same"` // the first name of the same file, by the order of names, if it has another one
}

// vmTree makes what the plain files of the other tests do not have, in the 64 KiB of such a volume, and vmWitness writes down all of a mount.
// FreeBSD cannot have the link vmFar: its text is longer than a path there.
const (
	vmFar  = "tree/far"
	vmTree = `import os, sys
os.chdir(sys.argv[1])
os.umask(0)
os.makedirs("tree/deep/er", 0o750)
def write(name, data, mode, uid, gid):
    with open(name, "wb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    os.chown(name, uid, gid)
    os.chmod(name, mode)
write("tree/tool", b"#!/bin/sh\n", 0o4755, 0, 0)
write("tree/deep/random", bytes((i * i * 7 + i // 251) % 256 for i in range(17000)), 0o640, 1234, 5678)
write("tree/deep/er/holes", b"\0" * 3000 + b"end", 0o600, 65534, 65534)
write("tree/empty", b"", 0, 1234, 0)
write("tree/two words\nand lines", b"name", 0o644, 0, 0)
write("tree/\u00fcml\u00e4ut", b"utf-8", 0o644, 0, 0)
os.link("tree/deep/random", "tree/again")
os.symlink("../../etc/passwd", "tree/away")
os.symlink("deep", "tree/dir link")
os.symlink("far/" * 500, "tree/far")
os.lchown("tree/dir link", 77, 88)
os.chown("tree/deep/er", 1234, 5678)
os.chmod("tree/deep/er", 0o1770)
os.utime("tree/empty", ns=(10**18, 10**18 + 5))
os.utime("tree/deep/er", ns=(10**18, 10**18))
os.chmod("tree", 0o500)
for d in ("tree", "tree/deep", "tree/deep/er", "."):
    fd = os.open(d, os.O_RDONLY)
    os.fsync(fd)
    os.close(fd)
`
	vmWitness = `import hashlib, json, os, stat, sys
os.chdir(sys.argv[1])
names = ["."]
for at, dirs, files in os.walk("."):
    names += [os.path.normpath(os.path.join(at, n)) for n in dirs + files]
out, first = {}, {}
for n in sorted(names):
    s = os.lstat(n)
    e = {"mode": stat.S_IMODE(s.st_mode), "uid": s.st_uid, "gid": s.st_gid, "modified": s.st_mtime_ns}
    if stat.S_ISDIR(s.st_mode):
        e["kind"] = "directory"
    elif stat.S_ISLNK(s.st_mode):
        e["kind"], e["target"] = "symlink", os.readlink(n)
    else:
        e["kind"], e["sha256"] = "file", hashlib.sha256(open(n, "rb").read()).hexdigest()
        e["same"] = first.setdefault(s.st_ino, n) if s.st_nlink > 1 else ""
    out[n] = e
print(json.dumps(out))
`
)

// vmRestore is the test: a volume with a sealed set on A's VM, and the machine that is there in the end.
type vmRestore struct {
	*vmRollback
	spare  string
	oracle []byte
	digest string // of SHA256SUMS in the bundle
	at     string // the folder on the spare machine
}

func (v *vmRestore) spareVM(args ...string) *exec.Cmd {
	return exec.CommandContext(context.Background(), "../../tools/cloud/vm.sh", args...) //nolint:gosec // the name comes from who runs the test
}

// on4 is a script on the spare machine.
func (v *vmRestore) on4(stdin io.Reader, script string) []byte {
	v.t.Helper()
	c := v.spareVM("ssh", v.spare, script)
	var said bytes.Buffer
	c.Stdin, c.Stderr = stdin, &said
	out, err := c.Output()
	if err != nil {
		v.t.Fatalf("%s: %s: %v\n%s%s", v.spare, script, err, out, said.String())
	}
	return out
}

// TestLabRecoveryBundleVMs needs a fifth VM, FreeBSD, off and without anything of the volume: HFS_BUNDLE_VM (tools/cloud/takeover.sh).
func TestLabRecoveryBundleVMs(t *testing.T) {
	v := &vmRestore{spare: os.Getenv("HFS_BUNDLE_VM")}
	if v.spare == "" {
		t.Skip("HFS_BUNDLE_VM does not name a fifth VM")
	}
	v.vmRollback, _ = newVMRollbackWith(t, func(c *Config) {
		c.AllOriginAdminPolicy, c.AllOriginAdminRecoveryDir = filepath.Dir(c.ControlDir)+"/policy.json", vmEntrance
	}, letsAdministratorIn, func(r *vmRollback) {
		r.on(3, strings.NewReader(vmTree), "python3 - "+r.c)
		v.oracle = r.on(3, strings.NewReader(vmWitness), "python3 - "+r.c)
	})
	v.forgets()
	v.bundles()
	shelf := v.shelves()
	t.Log("all three hosts lose their power, and etcd is gone")
	for m := range v.configs {
		v.x.gone[m] = true
		v.x.host("cut", m)
	}
	v.etcd.stop(0)
	v.restores(shelf)
}

// letsAdministratorIn makes the way in for another user than the daemon's on VM m.
func letsAdministratorIn(r *vmRollback, m int) {
	r.t.Helper()
	policy, err := admin.EncodePolicy(admin.Policy{Schema: admin.PolicySchema, DaemonUID: 0, Realm: uuidN(0x21).String(), Read: []uint32{0, snapUID}, Control: []uint32{0}, Recovery: []uint32{snapUID}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.put(m, "policy.json", bytes.NewReader(policy))
	r.on(m, nil, "set -e; pw user show "+snapUser+" >/dev/null 2>&1 || pw useradd "+snapUser+" -u "+strconv.Itoa(snapUID)+" -d /nonexistent -s /usr/sbin/nologin; mkdir -p "+vmEntrance+" "+vmAsk+
		"; chown root:"+snapUser+" "+vmEntrance+"; chmod 750 "+vmEntrance+"; chown "+snapUser+" "+vmAsk+"; chmod 700 "+vmAsk+"; cp "+r.dir+"/homelabfs "+vmAsk+"/; chmod 755 "+vmAsk+"/homelabfs")
}

// forgets lets A forget the set, which a person has in SET now: the operator writes the request, and another user, the recovery administrator, sends it.
func (v *vmRestore) forgets() {
	t := v.t
	t.Helper()
	set, file := uuidN(0xc1), v.op+"/release"
	if st := v.phase(set, "RELEASED"); !st.Pinned {
		t.Fatalf("%+v", st)
	}
	says := v.says(0, "snapshot release-request --mode DISCARD --closure "+v.e.auth.Closure.String()+" --set "+set.String()+" --expected-authority-sha256 "+hexHash(v.x.hash)+" --set-dir "+v.op+"/set --signer "+v.signer+" --out "+file)
	t.Logf("the request: %v", says)
	v.on(0, nil, "cp "+file+" "+vmAsk+"/request && chown "+snapUser+" "+vmAsk+"/request")
	out := v.on(0, nil, "chroot -u "+snapUser+" -g "+snapUser+" / "+vmAsk+"/homelabfs recovery --socket "+vmEntrance+"/"+admin.RecoverySocket+" --daemon-uid 0 --request "+vmAsk+"/request")
	t.Logf("the daemon: %s", out)
	if st := v.phase(set, "RELEASED"); st.Pinned {
		t.Fatalf("A keeps the set: %+v", st)
	}
	v.write(v.a, "k5") // and serves on
	v.on(3, nil, "umount "+v.a+" && umount "+v.c)
	v.mounted = false
}

// bundles makes a package of the daemon that runs, and the bundle with it, on A's VM.
func (v *vmRestore) bundles() {
	t := v.t
	t.Helper()
	in := v.op + "/in"
	v.on(0, strings.NewReader(`{"name":"homelabfs-lab","origin":"sysutils/homelabfs-lab","version":"0.0.1","comment":"test","desc":"test","maintainer":"ports@localhost.invalid","www":"https://example.invalid","prefix":"/usr/local"}`),
		"set -e; umask 077; mkdir "+in+"; cat >"+in+"/manifest; umask 022; mkdir -p "+in+"/root/usr/local/bin; cp "+v.dir+"/homelabfs "+in+"/root/usr/local/bin/; chmod 555 "+in+"/root/usr/local/bin/homelabfs; echo bin/homelabfs >"+in+
			"/plist; pkg create -M "+in+"/manifest -p "+in+"/plist -r "+in+"/root -o "+in+" >/dev/null")
	files := []string{"package=" + in + "/homelabfs-lab-0.0.1.pkg", "trust=" + v.dir + "/ca.pem", "trust=" + v.dir + "/policy.json"}
	for m := range v.configs {
		name := in + "/node-" + v.names[m] + ".json"
		v.on(0, bytes.NewReader(v.on(m, nil, "cat "+v.dir+"/config.json")), "umask 077; cat >"+name)
		files = append(files, "config="+name)
	}
	doc, err := os.ReadFile("../../docs/spec/Backup-policy/07-recovery-bundle.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"runbook": doc, "keys": []byte("The signer is with the operator, on no host of the volume.\n"), "oracle": v.oracle} {
		v.on(0, bytes.NewReader(raw), "umask 077; cat >"+in+"/"+name+".txt")
		files = append(files, name+"="+in+"/"+name+".txt")
	}
	without := []string{}
	for _, role := range []string{"previous", "source", "hosts", "etcd", "fence", "client", "images"} {
		without = append(without, role+"=not-needed-in-this-test")
	}
	says := v.says(0, "snapshot bundle --set-dir "+v.op+"/set --key "+v.op+"/signer --out "+v.op+"/bundle "+strings.Join(append(each("--file", files), each("--without", without)...), " "))
	v.digest = says["sums_sha256"].(string)
	t.Logf("the bundle: %v", says)
}

// shelves brings the set and the bundle, and nothing else, to this machine.
func (v *vmRestore) shelves() []byte {
	v.t.Helper()
	return v.on(0, nil, "tar -C "+v.op+" -cf - set bundle")
}

// restores is all that a person does on the new machine, who knows two texts: the signer and the digest of the bundle.
func (v *vmRestore) restores(shelf []byte) {
	t := v.t
	t.Helper()
	began := time.Now()
	t.Cleanup(func() {
		if out, err := v.spareVM("stop", v.spare).CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", v.spare, err, out)
		}
	})
	if out, err := v.spareVM("start", v.spare).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", v.spare, err, out)
	}
	v.at = "/root/restore-" + strconv.FormatInt(began.Unix(), 10)
	v.on4(bytes.NewReader(shelf), "set -e; pkg delete -fy homelabfs-lab >/dev/null 2>&1 || true; ! which homelabfs; mkdir -m 700 "+v.at+"; tar -C "+v.at+" -xpf -")
	checks := " && [ $(sha256 -q SHA256SUMS) = " + v.digest + " ] && sha256sum -c SHA256SUMS >/dev/null"
	v.on4(nil, "set -e; cp -R "+v.at+"/bundle "+v.at+"/forged; cd "+v.at+"/forged; echo x >>files/package/homelabfs-lab-0.0.1.pkg; if true"+checks+"; then exit 7; fi; "+
		"sed -i '' \"s/^[0-9a-f]*  files.package/$(sha256 -q files/package/homelabfs-lab-0.0.1.pkg)  files\\/package/\" SHA256SUMS; sha256sum -c SHA256SUMS >/dev/null; if true"+checks+"; then exit 8; fi")
	v.on4(nil, "cd "+v.at+"/bundle"+checks+" && pkg add files/package/homelabfs-lab-0.0.1.pkg >/dev/null && which homelabfs")
	t.Logf("checked: %s", v.on4(nil, "homelabfs snapshot bundle-check --bundle "+v.at+"/bundle --signer "+v.signer+" --set-dir "+v.at+"/set"))
	said := v.on4(nil, "homelabfs snapshot files --owners --set-dir "+v.at+"/set --signer "+v.signer+" --out "+v.at+"/out 2>&1 && exit 9; exit 0")
	t.Logf("restored: %s", said)
	if !strings.Contains(string(said), "but 1 names could not be made") {
		t.Error("nobody is told of the link that FreeBSD cannot have")
	}
	t.Logf("%v after the first look at the new machine", time.Since(began).Round(time.Second))

	want := map[string]seen{}
	if err := json.Unmarshal(v.oracle, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != 20 { // the root, 6 files of the writers and 13 of vmTree
		t.Errorf("the client saw %d names", len(want))
	}
	v.compare("the listing", want, v.listed(v.on4(nil, "cat "+v.at+"/out/"+keptListing)))
	top := want["."]
	top.Mode = 0o700 // it stays closed to others
	want["."] = top
	delete(want, vmFar)
	got := v.unpacked(v.on4(nil, "tar -C "+v.at+"/out/"+keptFiles+" --format pax -cf - ."))
	for name, e := range want {
		if e.Kind == "symlink" { // FreeBSD gives a link the mode that it likes
			e.Mode = got[name].Mode
			want[name] = e
		}
	}
	v.compare("the directory", want, got)
}

func (v *vmRestore) compare(what string, want, got map[string]seen) {
	v.t.Helper()
	for name := range maps.Keys(want) {
		if got[name] != want[name] {
			v.t.Errorf("%s has %q as %+v, and the client saw %+v", what, name, got[name], want[name])
		}
	}
	for name := range maps.Keys(got) {
		if _, ok := want[name]; !ok {
			v.t.Errorf("%s has %q, which the client never saw", what, name)
		}
	}
}

func (v *vmRestore) listed(raw []byte) map[string]seen {
	v.t.Helper()
	all := map[string]seen{}
	for s := bufio.NewScanner(bytes.NewReader(raw)); s.Scan(); {
		var l writeout.Line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			v.t.Fatal(err)
		}
		mode, err1 := strconv.ParseInt(l.Mode, 8, 64)
		at, err2 := time.Parse(time.RFC3339Nano, l.Modified)
		if err := errors.Join(err1, err2); err != nil {
			v.t.Fatal(err)
		}
		e := seen{Kind: l.Kind, Mode: mode, UID: int(l.UID), GID: int(l.GID), Modified: at.UnixNano(), SHA256: l.SHA256, Target: l.Target}
		if l.SameAs != "" {
			first := all[l.SameAs]
			first.Same, e.SHA256, e.Same = l.SameAs, first.SHA256, l.SameAs
			all[l.SameAs] = first
		}
		all[l.Path] = e
	}
	return all
}

// unpacked is what the restored directory really has, by the tar of the new machine.
func (v *vmRestore) unpacked(raw []byte) map[string]seen {
	v.t.Helper()
	all := map[string]seen{}
	links := map[string]string{}
	for t := tar.NewReader(bytes.NewReader(raw)); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			v.t.Fatal(err)
		}
		e := seen{Kind: "file", Mode: h.Mode & 0o7777, UID: h.Uid, GID: h.Gid, Modified: h.ModTime.UnixNano(), Target: h.Linkname}
		switch h.Typeflag {
		case tar.TypeDir:
			e.Kind = "directory"
		case tar.TypeSymlink:
			e.Kind = "symlink"
		case tar.TypeLink:
			links[path.Clean(h.Name)] = path.Clean(h.Linkname)
		default:
			sum := sha256.New()
			if _, err := io.Copy(sum, t); err != nil {
				v.t.Fatal(err)
			}
			e.SHA256 = hex.EncodeToString(sum.Sum(nil))
		}
		all[path.Clean(h.Name)] = e
	}
	for name, of := range links { // the client calls both by the name that comes first
		e := all[of]
		e.Same = min(name, of)
		all[name], all[of] = e, e
	}
	return all
}

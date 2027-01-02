package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/snapshot/book"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
)

// S01 of docs/Integration-tests.md on real machines (cb5): steps 1 to 3 and 7 of
// docs/spec/Simulation/05-placement-and-snapshots.md. The daemons run as another user than
// root, for root is then the recovery administrator who releases a set to its backup.

const (
	snapUser = "hfsd" // of the daemons on the VMs
	snapUID  = 1500
)

// vmSnapshots are the VMs of labVMs with a dataset for each role of each node, the
// snapshot keys, and the volume mounted by a Linux kernel at A and at C.
type vmSnapshots struct {
	*labVMs
	e       *evidenceCluster // the configurations, the allowlist and the authority
	key     ed25519.PrivateKey
	a, c    string            // the mounts on the client
	files   map[string]string // what a program wrote and was told is done
	mounted bool
	leads   int // the node with the barrier's service
}

// owner is the user that the daemons run as.
func (s *vmSnapshots) owner() string {
	if s.user == "" {
		return "root"
	}
	return s.user
}

func startVMSnapshots(t *testing.T) *vmSnapshots {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &vmSnapshots{key: key, files: map[string]string{}}
	s.labVMs = newLabVMs(t, func(c *Config, listen string) {
		withSnapshotCheckpoints(c)
		withLabMount(c, listen)
		c.AllOriginAdminPolicy, c.AllOriginSnapshotSigner = s.dir+"/policy.json", hex.EncodeToString(pub)
	})
	s.user, s.prepared = snapUser, s.datasets
	s.e = &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s.serveCluster}}
	for m := range s.configs {
		s.on(m, nil, "pw user show "+snapUser+" >/dev/null 2>&1 || pw useradd "+snapUser+" -u "+strconv.Itoa(snapUID)+" -d /nonexistent -s /usr/sbin/nologin")
	}
	s.start()
	s.e.auth = s.form()
	s.logged(0, labReady)
	s.logged(2, labReady)
	s.logged(1, labIsB)
	s.allowlist()
	s.mount()
	return s
}

// dataset is where VM m keeps role: below POOL/ROLE/hfs-run-7, as an allowlist demands.
func (s *vmSnapshots) dataset(m int, role string) string {
	return "hfsdata0/" + role + "/hfs-run-7/" + filepath.Base(s.dir) + "-" + s.names[m]
}

// datasets gives VM m a dataset for each role, and the policy that lets root
// release sets. The node identity moves into the control dataset.
func (s *vmSnapshots) datasets(m int) {
	s.t.Helper()
	if s.user != "" {
		policy, err := admin.EncodePolicy(admin.Policy{Schema: admin.PolicySchema, DaemonUID: snapUID, Realm: uuidN(0x21).String(), Read: []uint32{0, snapUID}, Control: []uint32{snapUID}, Recovery: []uint32{0}})
		if err != nil {
			s.t.Fatal(err)
		}
		s.put(m, "policy.json", bytes.NewReader(policy))
	}
	script := "set -e; cd " + s.dir + "; mv control before\n"
	for _, role := range []string{"control", "journal", "data"} { // the journal lies in the control directory
		name, dir := s.dataset(m, role), roleDir(s.configs[m], role)
		script += "zfs create -p -o mountpoint=none " + filepath.Dir(name) + "; zfs create -o mountpoint=" + dir + " " + name + "; chmod 700 " + dir +
			"; chown " + s.owner() + " " + dir + "; zfs allow -u " + s.owner() + " snapshot,hold,userprop " + name + "\n"
	}
	s.on(m, nil, script+"cp -p before/node.json control/")
}

// allowlist names the nine datasets as the VMs report them.
func (s *vmSnapshots) allowlist() {
	s.t.Helper()
	s.e.buildAllowlist()
	for i, x := range s.e.allow.Entries {
		m := s.e.daemonOf(x.Node)
		x.Host, x.Dataset = s.names[m], s.dataset(m, x.Role)
		got := strings.Fields(string(s.on(m, nil, "zfs get -Hp -o value guid,encryptionroot "+x.Dataset)))
		x.DatasetGUID, x.EncryptionRoot = got[0], got[1]
		s.e.allow.Entries[i] = x
	}
	raw, err := admin.EncodeSnapshotAllowlist(s.e.allow)
	if err != nil {
		s.t.Fatal(err)
	}
	for m := range s.configs {
		s.put(m, "allow.json", bytes.NewReader(raw))
	}
}

func (s *vmSnapshots) mount() {
	s.t.Helper()
	s.a, s.c = s.dir+"/a", s.dir+"/c"
	s.put(3, "write.py", strings.NewReader(vmWriter))
	s.put(3, "read.py", strings.NewReader(vmReader))
	s.on(3, nil, "umask 022; mkdir "+s.a+" "+s.c+
		" && mount -t nfs -o "+labMountOptions+" "+s.addresses[0]+":/ "+s.a+
		" && mount -t nfs -o "+labMountOptions+" "+s.addresses[2]+":/ "+s.c)
	s.mounted = true
	s.t.Cleanup(func() {
		if s.mounted { // A is gone, or the test failed: free the VM for the next run
			_ = s.vm(context.Background(), "ssh", s.names[3], "umount -f -l "+s.a+" "+s.c).Run()
		}
	})
}

// vmWriter writes one new file after the other in one directory. It says "begin" before the
// first. After each it says its name and how long it took: from then on the file has to be
// there, whole. The text of a file follows from its name.
const vmWriter = `import os, sys, time
d, names = sys.argv[1], sys.argv[2:]
print("begin", flush=True)
for name in names:
    start = time.monotonic()
    fd = os.open(os.path.join(d, name), os.O_WRONLY | os.O_CREAT, 0o644)
    os.write(fd, ("text of %s\n" % name).encode())
    os.fsync(fd)
    os.close(fd)
    print(name, round(time.monotonic() - start, 1), flush=True)
`

// vmReader reads one file that it keeps open, again and again, and says how long each
// read took. It ends when nobody hears it any more.
const vmReader = `import os, sys, time
fd = os.open(sys.argv[1], os.O_RDONLY)
while True:
    start = time.monotonic()
    text = os.pread(fd, 100, 0).decode().strip()
    print("%s: %.1f" % (text, time.monotonic() - start), flush=True)
    time.sleep(0.5)
`

func vmText(name string) string { return "text of " + name + "\n" }

// vmWriting is a running vmWriter.
type vmWriting struct {
	s     *vmSnapshots
	names []string
	done  int         // of names
	lines chan string // closed at its end
	err   error       // then
	stop  context.CancelFunc
}

func (s *vmSnapshots) writing(dir string, names ...string) *vmWriting {
	s.t.Helper()
	w := s.client3("write.py " + dir + " " + strings.Join(names, " "))
	w.names = names
	if line := <-w.lines; line != "begin" { // it runs now: that it says no more later means that it waits
		s.t.Fatalf("the writer of %v says %q", names, line)
	}
	return w
}

// client3 runs a program of this test on the client.
func (s *vmSnapshots) client3(args string) *vmWriting {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 2*vmStep)
	s.t.Cleanup(cancel)
	c := s.vm(ctx, "ssh", s.names[3], "python3 "+s.dir+"/"+args+" 2>&1")
	out, err := c.StdoutPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		s.t.Fatal(err)
	}
	w := &vmWriting{s: s, lines: make(chan string, 1000), stop: cancel}
	go func() {
		for in := bufio.NewScanner(out); in.Scan(); {
			w.lines <- in.Text()
		}
		w.err = c.Wait()
		close(w.lines)
	}()
	return w
}

// next waits for the next file.
func (w *vmWriting) next() {
	w.s.t.Helper()
	line, ok := <-w.lines
	if !ok {
		w.s.t.Fatalf("the writer of %v ended: %v", w.names, w.err)
	}
	w.finished(line)
}

func (w *vmWriting) finished(line string) {
	w.s.t.Helper()
	name, took, _ := strings.Cut(line, " ")
	if !slices.Contains(w.names, name) {
		w.s.t.Fatalf("the writer of %v says %q", w.names, line)
	}
	w.s.files[name] = vmText(name)
	w.done++
	w.s.t.Logf("%s written in %s s", name, took)
}

// caught takes the files that were finished until now, and wants more to come.
func (w *vmWriting) caught(when string) {
	w.s.t.Helper()
	for len(w.lines) > 0 {
		w.next()
	}
	if w.done == len(w.names) {
		w.s.t.Fatalf("%s the writer of %v is through: the gate did not close while it wrote", when, w.names)
	}
}

// fails waits for the end of a writer that must not finish another file, and wants an I/O error.
func (w *vmWriting) fails(when string) {
	w.s.t.Helper()
	said := ""
	for end := time.After(vmStep); ; {
		select {
		case line, ok := <-w.lines:
			if !ok {
				if w.err == nil || !strings.Contains(said, "Input/output error") {
					w.s.t.Fatalf("%s the writer of %v ended with %v and says %q", when, w.names, w.err, said)
				}
				return
			}
			if name, _, _ := strings.Cut(line, " "); slices.Contains(w.names, name) {
				w.s.t.Fatalf("%s: %q", when, line)
			}
			said += line + "\n"
		case <-end:
			w.s.t.Fatalf("%s the writer of %v still waits; it says %q", when, w.names, said)
		}
	}
}

// reads takes what a reader has read until now: at least so many times, always the text.
func (w *vmWriting) reads(when string, least int) {
	w.s.t.Helper()
	n, slowest := 0, 0.0
	for {
		select {
		case line := <-w.lines:
			took, ok := strings.CutPrefix(line, strings.TrimSpace(vmText("k1"))+": ")
			secs, err := strconv.ParseFloat(took, 64)
			if !ok || err != nil {
				w.s.t.Fatalf("%s a reader says %q (%v)", when, line, w.err)
			}
			n, slowest = n+1, max(slowest, secs)
			continue
		default:
		}
		break
	}
	if w.s.t.Logf("%s %d reads of an open file, the slowest %.1f s", when, n, slowest); n < least {
		w.s.t.Fatal("too few")
	}
}

// quiet fails if another file was finished.
func (w *vmWriting) quiet(when string) {
	w.s.t.Helper()
	for {
		select {
		case line, ok := <-w.lines:
			if name, _, _ := strings.Cut(line, " "); slices.Contains(w.names, name) {
				w.s.t.Fatalf("%s: %q", when, line)
			} else if !ok {
				return
			}
			w.s.t.Logf("%s the writer of %v says %q", when, w.names, line)
		default:
			return
		}
	}
}

func (s *vmSnapshots) write(dir string, names ...string) {
	s.t.Helper()
	for w := s.writing(dir, names...); len(names) > 0; names = names[1:] {
		w.next()
	}
}

// same compares both mounts with files. The directory "tree" is of another test (labbundle_vms_linux_test.go).
func (s *vmSnapshots) same() {
	s.t.Helper()
	for _, dir := range []string{s.a, s.c} {
		got := map[string]string{}
		if err := json.Unmarshal(s.on(3, nil, "cd "+dir+" && python3 -c 'import json, os; print(json.dumps({n: open(n).read() for n in os.listdir() if n != \"tree\"}))'"), &got); err != nil {
			s.t.Fatal(err)
		}
		if !maps.Equal(got, s.files) {
			s.t.Fatalf("%s has %q, written were %q", dir, got, s.files)
		}
	}
}

// snapshotAt runs one snapshot command on VM m.
func (s *vmSnapshots) snapshotAt(m int, args string) (admin.SnapshotBarrierStatus, error) {
	var st admin.SnapshotBarrierStatus
	out, err := s.try(m, nil, s.program()+"snapshot "+strings.Replace(args, " ", " --config "+s.dir+"/config.json ", 1))
	if err == nil {
		err = json.Unmarshal(out, &st)
	}
	return st, err
}

// barrier asks the leading node for a barrier of set.
func (s *vmSnapshots) barrier(set record.UUID, d admin.SnapshotDeadlines) (admin.SnapshotBarrierStatus, error) {
	s.t.Helper()
	h, err := record.NormalAuthorityHash(s.e.auth)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.snapshotAt(s.leads, fmt.Sprintf("barrier --closure %s --set %s --allowlist %s/allow.json --plan-sha256 %s --expected-authority-sha256 %x --gate-ms %d --cut-ms %d --hold-ms %d",
		s.e.auth.Closure, set, s.dir, s.e.allow.PlanSHA256, h, d.GateMS, d.CutMS, d.HoldMS))
}

var vmDeadlines = admin.SnapshotDeadlines{GateMS: 30000, CutMS: 30000, HoldMS: 120000}

// vmCaptured are the records of a set that went well.
var vmCaptured = []uint8{uint8(snapshot.PhaseRequested), uint8(snapshot.PhaseCut), uint8(snapshot.PhaseReleased)}

// started is a barrier that A accepts.
func (s *vmSnapshots) started(set record.UUID, d admin.SnapshotDeadlines) {
	s.t.Helper()
	if _, err := s.barrier(set, d); err != nil {
		s.t.Fatal(err)
	}
}

func (s *vmSnapshots) phase(set record.UUID, want string) admin.SnapshotBarrierStatus {
	s.t.Helper()
	for end := time.Now().Add(vmStep); ; time.Sleep(200 * time.Millisecond) {
		st, err := s.snapshotAt(s.leads, "status --set "+set.String())
		if err != nil {
			s.t.Fatal(err)
		}
		if st.Phase == want {
			return st
		}
		if st.Phase == "ABORTED" || st.Phase == "RELEASED" || time.Now().After(end) {
			why := ""
			if st.AbortReason != nil {
				why = *st.AbortReason
			}
			s.t.Fatalf("set %s is %s (%s), not %s", set, st.Phase, why, want)
		}
	}
}

func (s *vmSnapshots) set(id byte) *evidenceSet {
	set := &evidenceSet{e: s.e, id: uuidN(id), auth: s.e.auth, dir: s.t.TempDir(), entries: map[string]*snapshot.StorageEntry{}, signer: s.key}
	set.book = s.book
	return set
}

// hold runs the hold tool on the hosts at the same time and returns the names of the acks
// by host. They lie on the leading node then, in the folder of the set.
func (s *vmSnapshots) hold(set *evidenceSet, st admin.SnapshotBarrierStatus, hosts ...int) map[int][]string {
	s.t.Helper()
	status, err := json.Marshal(st)
	if err != nil {
		s.t.Fatal(err)
	}
	dir := s.dir + "/set-" + set.id.String()
	out, errs := [3][]byte{}, make(chan error, len(hosts))
	for _, m := range hosts {
		go func() {
			var err error
			out[m], err = s.try(m, bytes.NewReader(status), "set -e; mkdir -m 700 -p "+dir+"; cat >"+dir+"/status.json; chown -R "+s.owner()+" "+dir+"\n"+
				s.program()+"snapshot hold --config "+s.dir+"/config.json --set "+set.id.String()+" --allowlist "+s.dir+"/allow.json --out "+dir+" --status "+dir+"/status.json >/dev/null\n"+
				"tar -C "+dir+" -cf - $(cd "+dir+" && ls | grep -v status.json)")
			errs <- err
		}()
	}
	for range hosts {
		if err := <-errs; err != nil {
			s.t.Fatal(err)
		}
	}
	acks := map[int][]string{}
	for _, m := range hosts {
		local := s.t.TempDir()
		untar(s.t, local, out[m])
		if m != s.leads {
			s.on(s.leads, bytes.NewReader(out[m]), "mkdir -m 700 -p "+dir+" && tar -C "+dir+" -xf - && chown -R "+s.owner()+" "+dir)
		}
		names, err := filepath.Glob(filepath.Join(local, "*.ack.json"))
		if err != nil || len(names) != 3 {
			s.t.Fatalf("%s has the acks %v, %v", s.names[m], names, err)
		}
		for _, name := range names {
			acks[m] = append(acks[m], dir+"/"+filepath.Base(name))
			raw, err := os.ReadFile(strings.TrimSuffix(name, ".ack.json") + ".entry.json") //nolint:gosec // from the VM of this test
			if err != nil {
				s.t.Fatal(err)
			}
			entry, err := snapshot.DecodeStorageEntry(raw)
			if err != nil {
				s.t.Fatal(err)
			}
			for _, x := range s.e.allow.Entries {
				if x.Node == entry.Node && x.Role == entry.Role {
					set.entries[x.Dataset] = &entry
				}
			}
		}
	}
	return acks
}

// untar unpacks what tar wrote on a VM, as files of who runs this test.
func untar(t *testing.T, dir string, raw []byte) {
	t.Helper()
	c := exec.CommandContext(t.Context(), "tar", "--no-same-owner", "-xpf", "-", "-C", dir) //nolint:gosec // a folder of this test
	c.Stdin = bytes.NewReader(raw)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func (s *vmSnapshots) acknowledge(set *evidenceSet, acks ...string) error {
	_, err := s.try(s.leads, nil, "for f in "+strings.Join(acks, " ")+"; do "+s.program()+"snapshot hold-ack --config "+s.dir+"/config.json --set "+set.id.String()+" --ack $f >/dev/null || exit 1; done")
	return err
}

// receive copies the held snapshots of all hosts here, as a backup gets them.
func (s *vmSnapshots) receive(set *evidenceSet) {
	s.t.Helper()
	tag := s.e.allow.HoldPrefix + set.id.String()
	for _, x := range s.e.allow.Entries {
		m := s.e.daemonOf(x.Node)
		dir := filepath.Join(set.dir, entryDir(x))
		if err := os.Mkdir(dir, 0o700); err != nil {
			s.t.Fatal(err)
		}
		untar(s.t, dir, s.on(m, nil, "zfs holds -H "+x.Dataset+"@"+tag+" | cut -f2 | grep -qx "+tag+" && tar -C "+roleDir(s.configs[m], x.Role)+"/.zfs/snapshot/"+tag+" --exclude '*.sock' -cf - ."))
		if x.Role == "control" { // the empty place of the journal's dataset
			if err := os.Remove(filepath.Join(dir, "normal-journal")); err != nil {
				s.t.Fatal(err)
			}
		}
	}
}

// journal copies the journal that node m has now.
func (s *vmSnapshots) journal(m int) string {
	s.t.Helper()
	dir := s.t.TempDir()
	untar(s.t, dir, s.on(m, nil, "tar -C "+roleDir(s.configs[m], "journal")+" -cf - ."))
	return dir
}

// streams are those that the nodes keep of their own.
func (s *vmSnapshots) streams() (out []record.OriginStream) {
	s.t.Helper()
	for m, c := range s.configs {
		own, err := segment.OriginStreams(s.t.Context(), openRoot(s.t, s.journal(m)), s.e.auth.Cluster, s.e.auth.Volumes[0].Volume, nodeOf(s.t, c))
		if err != nil {
			s.t.Fatal(err)
		}
		out = append(out, own...)
	}
	return out
}

// book reads the records of snapshots that node m has on its disk now.
func (s *vmSnapshots) book(m int) []barrier.Entry {
	s.t.Helper()
	dir := s.t.TempDir()
	untar(s.t, dir, s.on(m, nil, "tar -C "+s.dir+"/control -cf - "+snapshotBookName))
	b, err := book.Open(s.t.Context(), openRoot(s.t, dir), snapshotBookName, record.Launch{Node: nodeOf(s.t, s.configs[m]), Incarnation: uuidN(0x32)}, s.e.auth.Cluster, s.e.auth.Volumes[0].Volume)
	if err != nil {
		s.t.Fatal(err)
	}
	entries, err := b.Entries(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return entries
}

// phases are the kind 24 records of set at node m, in order, its acks and its releases.
func (s *vmSnapshots) phases(m int, set record.UUID) (phases []uint8, cut snapshot.Barrier, acks int, releases []snapshot.BackupRelease) {
	s.t.Helper()
	for _, x := range s.book(m) {
		var err error
		switch x.Kind {
		case snapshot.BarrierKind:
			var b snapshot.Barrier
			if b, err = snapshot.DecodeBarrier(x.Body); err == nil && b.Set == set {
				phases = append(phases, uint8(b.Phase))
				if b.Phase == snapshot.PhaseCut {
					cut = b
				}
			}
		case snapshot.HoldAckKind:
			var a snapshot.HoldAck
			if a, err = snapshot.DecodeHoldAck(x.Body); a.Set == set {
				acks++
			}
		case snapshot.ReleaseKind:
			var r snapshot.BackupRelease
			if r, err = snapshot.DecodeRelease(x.Body); r.Set == set {
				releases = append(releases, r)
			}
		}
		if err != nil {
			s.t.Fatal(err)
		}
	}
	return phases, cut, acks, releases
}

// contents are the files of the checkpoint that the journal root dir names as its newest.
func (s *vmSnapshots) contents(dir string) map[string]string {
	s.t.Helper()
	m, raw, err := closurestore.ReadCurrent(s.t.Context(), openRoot(s.t, dir), s.e.auth.Cluster, s.e.auth.Closure)
	if err != nil {
		s.t.Fatal(err)
	}
	b, err := baseline.Decode(m, raw)
	if err != nil {
		s.t.Fatal(err)
	}
	data, out := map[fsapi.ObjectID]string{}, map[string]string{}
	for i, p := range b.Snapshot.Image.Payloads {
		data[p.Object] = string(b.Snapshot.Data[i])
	}
	for _, x := range b.Snapshot.Image.Entries {
		if x.Target != nil {
			out[x.Name] = data[*x.Target]
		}
	}
	return out
}

// restores validates the received set as after the loss of all nodes, and returns the
// files that it brings back.
func (s *vmSnapshots) restores(set *evidenceSet) (restore.Input, map[string]string) {
	s.t.Helper()
	old := evidenceLimits
	evidenceLimits = segment.OriginLimits{}
	defer func() { evidenceLimits = old }()
	target, in, err := set.received(s.leads)
	if err != nil {
		s.t.Fatal(err)
	}
	m, _, err := closurestore.ReadCurrent(s.t.Context(), openRoot(s.t, set.journalOfA(target)), s.e.auth.Cluster, s.e.auth.Closure)
	if err != nil {
		s.t.Fatal(err)
	}
	if m.Predecessor != nil && set.predecessor == nil {
		set.names(target, *m.Predecessor)
		if target, in, err = set.received(s.leads); err != nil {
			s.t.Fatal(err)
		}
	}
	out, err := restore.Validate(s.t.Context(), in)
	if err != nil || out.Route != restore.RouteRollback || len(out.Nodes) != 3 {
		s.t.Fatalf("restore: %+v %v", out, err)
	}
	return in, s.contents(set.journalOfA(target))
}

// release sends one backup-release to A as user, without a client: there is none for a
// recovery administrator who is not the daemon's user.
func (s *vmSnapshots) release(user string, call admin.BackupReleaseCall) admin.Response {
	s.t.Helper()
	call.Version, call.Operation = 1, admin.OpBackupRelease
	raw, err := json.Marshal(call)
	if err != nil {
		s.t.Fatal(err)
	}
	var r admin.Response
	out := s.on(s.leads, bytes.NewReader(append(raw, '\n')), "chroot -u "+user+" / nc -w 60 -U "+s.dir+"/control/"+serveAdminSocket)
	if err := json.Unmarshal(out, &r); err != nil {
		s.t.Fatalf("%v: %q", err, out)
	}
	return r
}

func (s *vmSnapshots) releaseRequest(set record.UUID, mode string, edit func(*admin.BackupReleaseRequest)) []byte {
	s.t.Helper()
	h, err := record.NormalAuthorityHash(s.e.auth)
	if err != nil {
		s.t.Fatal(err)
	}
	r := admin.BackupReleaseRequest{Schema: admin.BackupReleaseRequestSchema, Closure: s.e.auth.Closure.String(), Set: set.String(), Mode: mode, ExpectedAuthoritySHA256: hex.EncodeToString(h[:])}
	edit(&r)
	raw, err := admin.EncodeBackupReleaseRequest(r)
	if err != nil {
		s.t.Fatal(err)
	}
	return raw
}

// replace is the release of a set to the backup that in describes.
func (s *vmSnapshots) replace(set record.UUID, in restore.Input) admin.BackupReleaseCall {
	s.t.Helper()
	d, last := sha256.Sum256(in.Manifest), sha256.Sum256(in.Inventory[len(in.Inventory)-1])
	digest := hex.EncodeToString(d[:])
	return admin.BackupReleaseCall{Manifest: in.Manifest, Seal: in.Seal, Inventory: in.Inventory, Request: s.releaseRequest(set, admin.BackupReplace, func(r *admin.BackupReleaseRequest) {
		r.SetSHA256, r.Inventory = &digest, &admin.BackupInventory{Sequence: strconv.Itoa(len(in.Inventory)), SHA256: hex.EncodeToString(last[:])}
	})}
}

func (s *vmSnapshots) refused(what string, r admin.Response, reason string) {
	s.t.Helper()
	got := r.Error
	if r.BackupRelease != nil && r.BackupRelease.Refusal != "" {
		got = r.BackupRelease.Refusal
	}
	if got != reason || r.BackupRelease != nil && r.BackupRelease.Result != nil {
		s.t.Fatalf("%s: %q (%s), not %q", what, got, r.Error, reason)
	}
}

// discard gives up the incomplete set: only with the words of an approval.
func (s *vmSnapshots) discard(set record.UUID) { s.discardAs(set, "INCOMPLETE") }

func (s *vmSnapshots) discardAs(set record.UUID, outcome string) {
	s.t.Helper()
	call := admin.BackupReleaseCall{Request: s.releaseRequest(set, admin.BackupDiscard, func(r *admin.BackupReleaseRequest) { r.Outcome = &outcome })}
	s.refused("a DISCARD without an approval", s.release("root", call), barrier.RefuseApproval)
	call.Confirm = admin.BackupReleaseConfirmText(admin.BackupDiscard, set.String(), call.Request)
	if r := s.release("root", call); r.Error != "" || r.BackupRelease.Result.Status.Pinned {
		s.t.Fatalf("DISCARD: %+v", r)
	}
}

// S01 in VMs, steps 1 to 3 and 7: three FreeBSD hosts with real ZFS, a stock Linux kernel
// that has the volume mounted at A and at C and writes all the time, the hold tool
// on each host, and root as the recovery administrator.
func TestSnapshotThreeVMs(t *testing.T) {
	s := startVMSnapshots(t)
	s.write(s.a, "k1")
	s.write(s.c, "k2")
	set, in := s.capture()
	s.replaceSet(set, in)
	s.faults(in)
	s.powerCut()
}

// capture is steps 1 to 3: a set while two programs write, and writes after it.
func (s *vmSnapshots) capture() (*evidenceSet, restore.Input) {
	t := s.t
	t.Helper()
	readers := []*vmWriting{s.client3("read.py " + s.a + "/k1"), s.client3("read.py " + s.c + "/k1")}
	for _, r := range readers {
		<-r.lines
	}
	var many [2][]string // more than fit between the first and the gate
	for i := range 7 {
		many[0], many[1] = append(many[0], "a"+itoa(i)), append(many[1], "c"+itoa(i))
	}
	atA, atC := s.writing(s.a, many[0]...), s.writing(s.c, many[1]...)
	atA.next()
	atC.next()
	set := s.set(0x41)
	begin := time.Now()
	s.started(set.id, vmDeadlines)
	st := s.phase(set.id, "HELD")
	t.Logf("HELD after %v", time.Since(begin).Round(time.Second/10))
	during := []*vmWriting{s.writing(s.a, "during-a"), s.writing(s.c, "during-c")}
	for _, r := range readers {
		r.reads("before HELD", 0)
	}
	acks := s.hold(set, st, 0, 1, 2)
	t.Logf("nine snapshots held %v after the request", time.Since(begin).Round(time.Second/10))
	for _, w := range during {
		w.quiet("before the last hold-ack")
	}
	// What a program was told is done until now was done before the gate closed: a change can
	// only be done again after the release. So the set must have it.
	atA.caught("before the last hold-ack")
	atC.caught("before the last hold-ack")
	before := maps.Clone(s.files)
	for _, r := range readers {
		r.reads("under HELD", 1)
		r.stop()
	}
	if err := s.acknowledge(set, slices.Concat(acks[0], acks[1], acks[2])...); err != nil {
		t.Fatal(err)
	}
	if st := s.phase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("%+v", st)
	}
	t.Logf("RELEASED after %v", time.Since(begin).Round(time.Second/10))
	for _, w := range during {
		w.next()
	}
	for _, w := range []*vmWriting{atA, atC} {
		for w.done < len(w.names) {
			w.next()
		}
	}
	s.write(s.a, "k3")
	s.write(s.c, "k4")
	s.same()
	if phases, _, n, _ := s.phases(0, set.id); !slices.Equal(phases, vmCaptured) || n != 9 {
		t.Fatalf("A has the phases %v and %d hold-acks", phases, n)
	}
	s.receive(set)
	if set.streams = s.streams(); len(set.streams) != 3 {
		t.Fatalf("the nodes keep the streams %v of their own", set.streams)
	}
	in, got := s.restores(set)
	s.checkCut(before, got)
	return set, in
}

// checkCut looks at the files of a set: all that were done before its gate closed, none that
// was begun under HELD or later, and no gap in what one program wrote. Only the last file
// of a program can be empty, when the gate closed between its CREATE and its WRITE.
func (s *vmSnapshots) checkCut(before, got map[string]string) {
	s.t.Helper()
	for name, text := range before {
		if got[name] != text {
			s.t.Fatalf("the set has %q for %s, which was done before it", got[name], name)
		}
	}
	for name, text := range got {
		if text != "" && text != vmText(name) {
			s.t.Fatalf("the set has %q for %s", text, name)
		}
		if i := name[1] - '0'; len(name) == 2 && name[0] != 'k' && i > 0 && got[name[:1]+string('0'+i-1)] != vmText(name[:1]+string('0'+i-1)) {
			s.t.Fatalf("the set has %s without the one before it", name)
		}
	}
	for _, name := range []string{"during-a", "during-c", "k3", "k4"} {
		if _, ok := got[name]; ok {
			s.t.Fatalf("the set has %s, which was begun later", name)
		}
	}
	s.t.Logf("the set brings back %v", slices.Sorted(maps.Keys(got)))
}

// replaceSet is step 2: the backup takes over what the snapshots kept.
func (s *vmSnapshots) replaceSet(set *evidenceSet, in restore.Input) {
	s.t.Helper()
	call := s.replace(set.id, in)
	s.refused("a release by the daemon's own user", s.release(snapUser, call), "control denied or unsupported")
	short := in // the request names this inventory, so only the missing component is wrong
	short.Inventory = short.Inventory[:len(short.Inventory)-1]
	s.refused("a release with an inventory that lacks one component", s.release("root", s.replace(set.id, short)), barrier.RefuseSet)
	r := s.release("root", call)
	if r.Error != "" || !r.BackupRelease.Result.Status.Pinned {
		s.t.Fatalf("REPLACE: %+v", r)
	}
	for m := range 2 {
		phases, cut, n, releases := s.phases(m, set.id)
		if !slices.Equal(phases, vmCaptured) || n != 9 { // B gets the end of a set at the latest with its release
			s.t.Fatalf("node %d has the phases %v and %d hold-acks", m, phases, n)
		}
		if len(cut.Floors) == 0 || len(releases) != 1 || releases[0].Mode != snapshot.ModeReplace || !slices.Equal(releases[0].Installed, cut.Floors) || !slices.Equal(releases[0].Released, cut.Floors) {
			s.t.Fatalf("node %d has the releases %+v of the cut %+v", m, releases, cut.Floors)
		}
	}
}

// faults is step 7 without the crash: every deadline runs out once and the operator
// aborts once. After each a client writes again.
func (s *vmSnapshots) faults(in restore.Input) {
	t := s.t
	t.Helper()
	aborted := func(id byte, reason string, d admin.SnapshotDeadlines) *evidenceSet {
		t.Helper()
		set := s.set(id)
		s.started(set.id, d)
		if st := s.phase(set.id, "ABORTED"); *st.AbortReason != reason {
			t.Fatalf("aborted by %s, not %s", *st.AbortReason, reason)
		}
		s.write(s.c, fmt.Sprintf("after-%x", id))
		return set
	}
	// ended wants the pins only where A's records have a CUT, and one end.
	ended := func(set *evidenceSet, want ...snapshot.Phase) {
		t.Helper()
		phases, _, _, _ := s.phases(0, set.id)
		var all []uint8
		for _, p := range want {
			all = append(all, uint8(p))
		}
		if st := s.phase(set.id, "ABORTED"); !slices.Equal(phases, all) || st.Pinned != slices.Contains(want, snapshot.PhaseCut) {
			t.Fatalf("phases %v, want %v; %+v", phases, all, st)
		}
	}
	pinned := func(set *evidenceSet, want bool) {
		t.Helper()
		if st := s.phase(set.id, "ABORTED"); st.Pinned != want || *st.Outcome != "INCOMPLETE" {
			t.Fatalf("%+v", st)
		}
	}
	gate := aborted(0x42, "gate-timeout", admin.SnapshotDeadlines{GateMS: 1, CutMS: 30000, HoldMS: 120000})
	pinned(gate, false)
	ended(gate, snapshot.PhaseRequested, snapshot.PhaseAborted)
	cut := aborted(0x43, "cut-timeout", admin.SnapshotDeadlines{GateMS: 30000, CutMS: 1, HoldMS: 120000})
	if s.phase(cut.id, "ABORTED").Pinned { // the CUT was just in time
		ended(cut, snapshot.PhaseRequested, snapshot.PhaseCut, snapshot.PhaseAborted)
		s.discard(cut.id)
	} else {
		ended(cut, snapshot.PhaseRequested, snapshot.PhaseAborted)
	}

	held := admin.SnapshotDeadlines{GateMS: 30000, CutMS: 30000, HoldMS: 2000}
	hold := aborted(0x44, "hold-timeout", held)
	pinned(hold, true)
	if phases, _, n, _ := s.phases(0, hold.id); !slices.Equal(phases, []uint8{uint8(snapshot.PhaseRequested), uint8(snapshot.PhaseCut), uint8(snapshot.PhaseAborted)}) || n != 0 {
		t.Fatalf("phases %v and %d hold-acks", phases, n)
	}
	if st, err := s.barrier(hold.id, held); err != nil || st.Phase != "ABORTED" {
		t.Fatalf("the same request again: %+v %v", st, err)
	}
	ended(hold, snapshot.PhaseRequested, snapshot.PhaseCut, snapshot.PhaseAborted) // and nothing twice
	if _, err := s.barrier(hold.id, vmDeadlines); err == nil || !strings.Contains(err.Error(), barrier.RefuseSetReused) {
		t.Fatalf("another request of the same set: %v", err)
	}
	if _, err := s.barrier(uuidN(0x45), vmDeadlines); err == nil || !strings.Contains(err.Error(), barrier.RefuseRetentionLimit) {
		t.Fatalf("a barrier beside two pinned sets: %v", err)
	}
	s.discard(hold.id)
	pinned(hold, false)

	operator := s.set(0x46)
	s.started(operator.id, vmDeadlines)
	acks := s.hold(operator, s.phase(operator.id, "HELD"), 1)
	if err := s.acknowledge(operator, acks[1][0]); err != nil {
		t.Fatal(err)
	}
	if st, err := s.snapshotAt(0, "release --set "+operator.id.String()+" --abort"); err != nil || *st.AbortReason != "operator" {
		t.Fatalf("%+v %v", st, err)
	}
	if err := s.acknowledge(operator, acks[1][1]); err == nil || !strings.Contains(err.Error(), barrier.RefuseAborted) {
		t.Fatalf("a hold-ack after the abort: %v", err)
	}
	s.write(s.a, "after-46")
	pinned(operator, true)
	ended(operator, snapshot.PhaseRequested, snapshot.PhaseCut, snapshot.PhaseAborted)
	s.refused("a REPLACE of an aborted set", s.release("root", s.replace(operator.id, in)), barrier.RefuseMode)
	pinned(operator, true)
	s.discard(operator.id)
	s.same()
}

// powerCut is the crash of step 7: A's machine loses its power under HELD, while a program
// writes. A stays out then, for only the next sequencer can end the set, which needs 9d5 and
// ad5. Until then nothing may count as released, and no write as done.
func (s *vmSnapshots) powerCut() {
	t := s.t
	t.Helper()
	set := s.set(0x47)
	s.started(set.id, vmDeadlines)
	st := s.phase(set.id, "HELD")
	writer := s.writing(s.c, "lost")
	acks := s.hold(set, st, 0, 1, 2)
	if err := s.acknowledge(set, acks[0]...); err != nil {
		t.Fatal(err)
	}
	if out, err := s.vm(t.Context(), "cut", s.names[0]).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := <-s.exits[0]; err == nil {
		t.Fatal("A's daemon ended well before its power went")
	}
	start := s.vm(t.Context(), "start", s.names[0])
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	writer.fails("after the power cut")
	if out := string(s.on(0, nil, "zpool status -x")); !strings.Contains(out, "healthy") {
		t.Fatalf("A's pool: %s", out)
	}
	s.launch(0)
	select {
	case err := <-s.exits[0]:
		if err == nil || !strings.Contains(s.logs[0].String(), "stays out") {
			t.Errorf("A started again: %v", err)
		}
	case <-time.After(vmStep):
		t.Error("A runs again")
	}
	if _, err := s.snapshotAt(1, "hold-ack --set "+set.id.String()+" --ack "+acks[1][0]); err == nil || !strings.Contains(err.Error(), barrier.RefuseNotSequencer) {
		t.Fatalf("a hold-ack at B: %v", err)
	}
	for m := range 2 {
		phases, _, n, _ := s.phases(m, set.id)
		if !slices.Equal(phases, []uint8{uint8(snapshot.PhaseRequested), uint8(snapshot.PhaseCut)}) {
			t.Fatalf("node %d has the phases %v of the set that A left open", m, phases)
		}
		if t.Logf("node %d has %d hold-acks of the open set", m, n); m == 0 && n != 3 {
			t.Fatal("A took three and lost some of them with its power")
		}
	}
	s.receive(set) // each is there and held
	if got := s.contents(s.journal(0)); !maps.Equal(got, s.files) {
		t.Fatalf("after the power cut A's newest checkpoint has %q, written were %q", got, s.files)
	}
	s.term(2)
	s.term(1)
}

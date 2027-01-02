package daemoncli

// A volume goes back to a snapshot set in VMs (task or3, R7): S01 step 5 and S02 of docs/spec/Simulation/05-placement-and-snapshots.md, with real ZFS,
// real daemons, the commands of the operator and a Linux client.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
)

// vmRollback is the operator, whose files are on A's VM.
type vmRollback struct {
	*vmSnapshots
	x          *takeoverVMs
	op         string // the folder of these files, on each VM
	signer     string
	old        []vmOldPlace
	statements []string
	n          int
}

// vmOldPlace is an old directory on VM m, whose configuration is in dir.
type vmOldPlace struct {
	m      int
	dir    string
	digest string // of its last statement
}

// newVMRollback is a formed volume with a set in a folder of A's VM, files that the set has, and files that it does not have.
func newVMRollback(t *testing.T) (r *vmRollback, inSet map[string]string) {
	t.Helper()
	return newVMRollbackWith(t, func(*Config) {}, func(*vmRollback, int) {}, func(*vmRollback) {})
}

// newVMRollbackWith is newVMRollback with more keys, more on VM m before its daemon starts, and more that a client does before the set.
func newVMRollbackWith(t *testing.T, keys func(*Config), more func(r *vmRollback, m int), before func(*vmRollback)) (r *vmRollback, inSet map[string]string) {
	t.Helper()
	s := &vmSnapshots{files: map[string]string{}}
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover, c.AllOriginNamelessEnd, c.AllOriginSnapshotHolder = true, true, "lab-hold-tool"
		keys(c)
	}, false, func(x *takeoverVMs) {
		s.labVMs = x.labVMs
		x.prepared = func(m int) {
			s.datasets(m)
			more(&vmRollback{vmSnapshots: s, x: x}, m)
		}
	})
	s.e = &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: x.serveCluster, auth: x.auth}}
	r = &vmRollback{vmSnapshots: s, x: x, op: x.dir + "/operator"}
	for m := range x.configs {
		x.on(m, nil, "mkdir -m 700 "+r.op)
	}
	cert, key := x.etcd.pki.identity(t, "root", false)
	x.putFile(0, "operator/root.crt", cert)
	x.putFile(0, "operator/root.key", key)
	s.allowlist()
	x.opened()
	r.mounts()
	s.write(s.a, "k1", "a1", "a2")
	s.write(s.c, "k2", "c1", "c2")
	before(r)

	set := s.set(0xc1)
	s.started(set.id, vmDeadlines)
	acks := s.hold(set, s.phase(set.id, "HELD"), 0, 1, 2)
	if err := s.acknowledge(set, slices.Concat(acks[0], acks[1], acks[2])...); err != nil {
		t.Fatal(err)
	}
	if st := s.phase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" {
		t.Fatalf("%+v", st)
	}
	inSet = maps.Clone(s.files)
	s.write(s.a, "k3")
	s.write(s.c, "k4")
	s.same()
	r.lays(set)
	return r, inSet
}

// mounts mounts the volume at A and at C on the Linux client.
func (r *vmRollback) mounts() {
	r.t.Helper()
	r.logged(0, labReady)
	r.logged(2, labReady)
	r.logged(1, labIsB)
	r.on(3, nil, "mkdir -p -m 700 "+r.dir)
	r.mount()
}

// lays packs the held snapshots on each VM while the daemons serve, and seals the set on A's VM.
func (r *vmRollback) lays(set *evidenceSet) {
	t := r.t
	t.Helper()
	packs, id := r.op+"/packs", set.id.String()
	r.on(0, nil, "mkdir -m 700 "+packs)
	for m, papers := range []string{" --papers", "", ""} {
		began, own := time.Now(), r.op+"/own"
		out := r.on(m, nil, "mkdir -m 700 "+own+" && "+r.program()+"snapshot pack --config "+r.dir+"/config.json --set "+id+" --allowlist "+r.dir+"/allow.json --entries "+r.dir+"/set-"+id+" --out "+own+papers)
		t.Logf("%s packed in %v: %s", r.names[m], time.Since(began).Round(time.Second), out)
		r.on(0, bytes.NewReader(r.on(m, nil, "tar -C "+own+" -cf - .")), "tar -C "+packs+" -xf -")
	}
	r.signer = r.says(0, "snapshot key --out "+r.op+"/signer")["signer"].(string)
	t.Logf("sealed: %v", r.says(0, "snapshot seal --set "+id+" --packs "+packs+" --key "+r.op+"/signer --destination "+r.names[0]+" --out "+r.op+"/set"))
}

// carries brings a file of the operator from one VM to another one.
func (r *vmRollback) carries(name string, from, to int) {
	r.t.Helper()
	if from != to {
		r.on(to, bytes.NewReader(r.on(from, nil, "cat "+name)), "umask 077; cat >"+name)
	}
}

// ran is a command of the operator on VM m, and its answer.
func (r *vmRollback) ran(m int, args string) (map[string]any, error) {
	r.t.Helper()
	out, err := r.try(m, nil, r.program()+args)
	if err != nil {
		return nil, err
	}
	var says map[string]any
	if err := json.Unmarshal(out, &says); err != nil {
		r.t.Fatalf("%s: %v: %s", args, err, out)
	}
	return says, nil
}

func (r *vmRollback) says(m int, args string) map[string]any {
	r.t.Helper()
	says, err := r.ran(m, args)
	if err != nil {
		r.t.Fatal(err)
	}
	return says
}

// stops ends the three daemons of now, and their directories are old ones from then on.
func (r *vmRollback) stops() {
	r.t.Helper()
	for m := range r.configs {
		r.x.gone[m] = true
		r.on(m, nil, "p=$(cat "+r.dir+"/pid) && kill -TERM $p && { pwait -t 120 $p || ! kill -0 $p; }")
		<-r.exits[m] //nolint:errcheck // how it ends is no matter here
		r.old = append(r.old, vmOldPlace{m: m, dir: r.dir})
		for _, role := range []string{"control", "journal", "data"} {
			r.on(m, nil, "zfs snapshot "+r.dataset(m, role)+"@stopped")
		}
	}
}

// states is rollback-state at each old directory, and brings the statements to A's VM.
func (r *vmRollback) states() {
	r.t.Helper()
	r.n++
	r.statements = nil
	for i := range r.old {
		d := &r.old[i]
		name := r.op + "/statement-" + itoa(r.n) + "-" + itoa(i)
		said := r.says(d.m, "rollback-state --config "+d.dir+"/config.json --set "+uuidN(0xc1).String()+" --out "+name)
		d.digest = said["digest"].(string)
		r.t.Logf("%s: %v", r.names[d.m], said)
		r.carries(name, d.m, 0)
		r.statements = append(r.statements, name)
	}
}

// fresh starts three daemons on new, empty datasets of the same nodes, with the keys of those before and this recovery generation.
func (r *vmRollback) fresh(generation byte) {
	t := r.t
	t.Helper()
	before := r.dir
	base, _, _ := strings.Cut(before, "-g")
	r.dir = base + "-g" + hex.EncodeToString([]byte{generation})
	for m := range r.configs {
		r.on(m, nil, "zfs create "+strings.TrimPrefix(r.dir, "/")+" && chmod 700 "+r.dir+" && mkdir -m 700 "+r.dir+"/mount && cd "+before+
			" && cp -p homelabfs daemon-with-client ca.pem cluster.json allow.json etcd.crt etcd.key daemon.crt daemon.key controller.crt controller.key "+r.dir+"/")
		r.homelabfs(m, "node-init --control "+r.dir+"/control --node-id "+r.configs[m].NodeID)
		raw, err := json.Marshal(r.configs[m])
		if err != nil {
			t.Fatal(err)
		}
		var c Config
		if err := json.Unmarshal(bytes.ReplaceAll(raw, []byte(before+"/"), []byte(r.dir+"/")), &c); err != nil {
			t.Fatal(err)
		}
		c.AllOriginPromiseGeneration, c.AllOriginRestored = uuidN(generation).String(), true
		r.configs[m] = c
		r.datasets(m)
		if raw, err = json.Marshal(c); err != nil {
			t.Fatal(err)
		}
		r.put(m, "config.json", bytes.NewReader(raw))
		r.x.handsIn(m)
	}
	r.flags = r.formationDirs()
	for m := range r.configs {
		r.x.earlier[m] += r.logs[m].String() + "\n"
		r.x.launches(m, false)
		r.x.gone[m] = false
	}
	for m := range r.configs {
		r.on(m, nil, "for i in $(jot 120); do test -S "+r.dir+"/control/"+serveAdminSocket+" && exit 0; sleep 1; done; exit 1")
	}
}

// rolls is one rollback to the set, from the statements to the commit. It gives the transition.
func (r *vmRollback) rolls(name, more string) (transition string, plan map[string]any) {
	t := r.t
	t.Helper()
	began := time.Now()
	r.states()
	statements := " " + strings.Join(each("--statement", r.statements), " ")
	dir := r.op + "/" + name
	if more == "" {
		r.refusesAll(statements)
	}
	checked := r.says(0, "rollback-check --set-dir "+r.op+"/set --signer "+r.signer+" --view-out "+dir+"-view --report-out "+dir+"-report"+statements)
	if checked["whole"] != true {
		t.Fatalf("%v", checked)
	}
	of := " --config " + r.dir + "/config.json"
	etcd := " --etcd-cert " + r.op + "/root.crt --etcd-key " + r.op + "/root.key"
	identities := ""
	for m, node := range []string{"a", "b", "c"} {
		file := dir + "-identity-" + node
		r.homelabfs(m, "authority-first-identity --disposable-validation --ordered"+of+" --output "+file)
		r.carries(file, m, 0)
		identities += " --" + node + " " + file
	}
	plan = r.says(0, "rollback-plan"+of+" --view "+dir+"-view --checked "+dir+"-report --out "+dir+"-plan"+etcd+identities+statements+more)
	t.Logf("the plan: %v", plan)
	if _, err := r.ran(0, "rollback-run"+of+" --plan "+dir+"-plan --view "+dir+"-view --dir "+dir+"-run"+etcd); err == nil {
		t.Fatal("it ran without an approval")
	}
	r.says(0, "rollback-approve --plan "+dir+"-plan --confirm '"+plan["confirm"].(string)+"'")
	answers := ""
	for range 10 {
		says := r.says(0, "rollback-run"+of+" --plan "+dir+"-plan --view "+dir+"-view --dir "+dir+"-run"+etcd+answers)
		if says["committed"] == true {
			r.committed()
			t.Logf("committed %v after the first statement", time.Since(began).Round(time.Second))
			return plan["transition"].(string), plan
		}
		answers = ""
		for _, w := range says["waits_for"].([]any) {
			answers += " --answer " + r.does(w.(map[string]any), dir+"-view")
		}
	}
	t.Fatal("no end")
	return "", nil
}

// refusesAll is step 6 of S01: what is wrong with the set or its target is refused by its reason, with no file made and no snapshot or hold changed.
// What only the seal would find is sealed again under a key of the test, which stands for a signer that signs anything.
func (r *vmRollback) refusesAll(statements string) {
	t := r.t
	t.Helper()
	pins := func() (all string) {
		for m := range r.configs {
			all += string(r.on(m, nil, "zfs list -H -p -t snapshot -o name,guid,userrefs,defer_destroy && zfs list -H -t snapshot -o name | xargs zfs holds -H"))
		}
		return all
	}
	before := pins()
	set := r.op + "/set/"
	sum := func() string {
		return string(r.on(0, nil, "cd "+set+" && find . | sort | sha256 && cat *.json | sha256"))
	}
	whole := sum()
	manifest, components := r.on(0, nil, "cat "+set+rollback.SetManifest), string(r.on(0, nil, "cat "+set+rollback.SetComponents))
	allow, seal := string(r.on(0, nil, "cat "+set+rollback.SetAllowlist)), r.on(0, nil, "cat "+set+rollback.SetSeal)
	m, err := snapshot.DecodeRecoverySet(manifest)
	if err != nil {
		t.Fatal(err)
	}
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	writes := func(name string, raw []byte) { r.on(0, bytes.NewReader(raw), "cat >"+set+name) }
	refused := func(what string, reason restore.Reason, signer, more string) {
		t.Helper()
		out, err := r.try(0, nil, r.program()+"rollback-check --set-dir "+r.op+"/set --signer "+signer+" --view-out "+r.op+"/no-view --report-out "+r.op+"/no-report"+statements+more+" 2>&1")
		if err == nil || !strings.Contains(string(out), "restore: refused ("+string(reason)+")") {
			t.Fatalf("%s: %v: %s", what, err, out)
		}
		r.on(0, nil, "! test -e "+r.op+"/no-view && ! test -e "+r.op+"/no-report")
		t.Logf("%s: %s", what, bytes.TrimSpace(out))
	}
	sealed := func(what string, reason restore.Reason, change func(*snapshot.RecoverySet)) {
		t.Helper()
		of := m
		of.Storage = slices.Clone(m.Storage)
		change(&of)
		raw, err := snapshot.EncodeRecoverySet(of)
		if err != nil {
			t.Fatal(err)
		}
		d := sha256.Sum256(raw)
		again, err := snapshot.EncodeSeal(snapshot.Seal{Schema: snapshot.SealSchema, SetSHA256: hex.EncodeToString(d[:]), Signer: snapshot.SignerFingerprint(public), Algorithm: "ed25519", Signature: hex.EncodeToString(ed25519.Sign(key, d[:]))})
		if err != nil {
			t.Fatal(err)
		}
		writes(rollback.SetManifest, raw)
		writes(rollback.SetSeal, again)
		refused(what, reason, hex.EncodeToString(public), "")
		writes(rollback.SetManifest, manifest)
		writes(rollback.SetSeal, seal)
	}
	changed := func(text, from, to string) []byte {
		t.Helper()
		is := strings.Replace(text, from, to, 1)
		if is == text {
			t.Fatalf("%s is not there", from)
		}
		return []byte(is)
	}

	sealed("a set without one storage entry", restore.ReasonMissing, func(m *snapshot.RecoverySet) { m.Storage = m.Storage[1:] })
	for what, change := range map[string]func(*rollback.SetComponent){"dataset": func(c *rollback.SetComponent) { c.DatasetGUID ^= 1 }, "snapshot": func(c *rollback.SetComponent) { c.SnapshotGUID ^= 1 }} {
		var all []rollback.SetComponent
		if err := json.Unmarshal([]byte(components), &all); err != nil {
			t.Fatal(err)
		}
		change(&all[0])
		raw, err := json.Marshal(all)
		if err != nil {
			t.Fatal(err)
		}
		writes(rollback.SetComponents, raw)
		refused("another GUID of a "+what, restore.ReasonGUID, r.signer, "")
	}
	writes(rollback.SetComponents, []byte(components))
	var run struct {
		Run string `json:"run"`
	}
	if err := json.Unmarshal([]byte(allow), &run); err != nil {
		t.Fatal(err)
	}
	other := changed(allow, run.Run, uuidN(0xee).String())
	writes(rollback.SetAllowlist, other)
	sealed("a set of another run", restore.ReasonBinding, func(m *snapshot.RecoverySet) {
		d := sha256.Sum256(other)
		m.AllowlistSHA256 = hex.EncodeToString(d[:])
	})
	writes(rollback.SetAllowlist, []byte(allow))
	sealed("a manifest with another checkpoint than the CUT record", restore.ReasonBinding, func(m *snapshot.RecoverySet) { m.CheckpointSHA256 = strings.Repeat("ab", 32) })
	writes(rollback.SetManifest, changed(string(manifest), m.CheckpointSHA256, strings.Repeat("ab", 32)))
	refused("a broken seal", restore.ReasonSeal, r.signer, "")
	writes(rollback.SetManifest, manifest)
	refused("another signer", restore.ReasonSeal, hex.EncodeToString(public), "")
	refused("a target in the directory of a daemon", restore.ReasonLiveTarget, r.signer, " --live "+r.op+"/set")
	if got := sum(); got != whole {
		t.Fatal("the test left another set")
	}
	if after := pins(); after != before {
		t.Errorf("snapshots and holds were\n%s\nand are\n%s", before, after)
	}
}

// does the command of an order on its VM, and gives the file with the answer, on A's VM.
func (r *vmRollback) does(w map[string]any, view string) string {
	r.t.Helper()
	order, command := w["order"].(string), w["command"].(string)
	m := slices.IndexFunc(r.configs[:], func(c Config) bool { return c.NodeID == w["node"] })
	dir := r.dir
	if statement, ok := w["statement"].(string); ok {
		i := slices.IndexFunc(r.old, func(d vmOldPlace) bool { return d.digest == statement })
		if i < 0 || r.old[i].m != m {
			r.t.Fatalf("%v is of no directory of that node", w)
		}
		dir = r.old[i].dir
	}
	r.on(m, nil, "mkdir -p -m 700 "+filepath.Dir(order))
	r.carries(order, 0, m)
	args := command + " --config " + dir + "/config.json --order " + order + " --out " + order + ".done"
	if strings.HasSuffix(command, " --view") || strings.HasSuffix(command, " --authority") && m == 2 {
		r.carries(view, 0, m)
		args += " --view-file " + view
	}
	r.says(m, args)
	r.carries(order+".done", m, 0)
	return order + ".done"
}

// committed takes the new authority from the disk of A.
func (r *vmRollback) committed() {
	t := r.t
	t.Helper()
	name := filepath.Join(t.TempDir(), "authority")
	if err := os.WriteFile(name, r.on(0, nil, "cat "+r.configs[0].AllOriginAuthority), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := readAuthority(name)
	if err != nil {
		t.Fatal(err)
	}
	if r.x.hash, err = record.NormalAuthorityHash(a); err != nil {
		t.Fatal(err)
	}
	r.x.auth, r.e.auth = a, a
}

// serves: the new daemons form, and the client that never let go of its mounts gets an error for each old handle, and through a new mount the files.
func (r *vmRollback) serves(files map[string]string) {
	t := r.t
	t.Helper()
	r.carriesFormation()
	r.x.opened()
	r.logged(0, labReady)
	r.logged(2, labReady)
	for _, dir := range slices.Compact([]string{r.a, r.c}) { // one, if nobody mounts at A
		out, err := r.try(3, nil, "timeout 120 cat "+dir+"/k1 2>&1")
		if err == nil || !strings.Contains(string(out), "Stale file handle") {
			t.Errorf("an old mount says %q, %v", out, err)
		}
		r.on(3, nil, "umount -f -l "+dir)
	}
	r.mounted = false
	if got := string(r.on(3, nil, "for i in $(seq 60); do test -s "+r.held()+" && break; sleep 1; done; cat "+r.held())); !strings.Contains(got, "ESTALE") {
		t.Errorf("a file that was open all the time reads %q", got)
	}
	r.files = maps.Clone(files)
	r.mounts()
	r.same()
}

// held is where a program of the client says what it reads from a file that it has open since before the rollback.
func (r *vmRollback) held() string { return filepath.Join(filepath.Dir(r.a), "held") }

// holds starts that program. It reads once the stop file is there, or the mount answers again.
func (r *vmRollback) holds() {
	r.t.Helper()
	r.on(3, strings.NewReader(`import errno, os, sys, time
fd = os.open(sys.argv[1], os.O_RDONLY)
print("open", flush=True)
while True:
    try:
        os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
        os.pread(fd, 100, 0)
        os.fstat(fd)
    except OSError as e:
        open(sys.argv[2], "w").write(errno.errorcode[e.errno] + "\n")
        break
    time.sleep(1)
`), "cat >"+r.dir+"/hold.py; cd "+r.dir+" && { setsid nohup python3 hold.py "+r.c+"/k1 "+r.held()+" >held.log 2>&1 </dev/null & }; for i in $(seq 60); do grep -q open held.log && exit 0; sleep 1; done; exit 1")
}

// kept: a rollback changed nothing in the old journals and data, and of the control directory only what shuts it.
func (r *vmRollback) kept(dir string) {
	r.t.Helper()
	for m := range r.configs {
		for _, role := range []string{"journal", "data", "control"} {
			name := "hfsdata0/" + role + "/hfs-run-7/" + filepath.Base(dir) + "-" + r.names[m]
			for line := range strings.Lines(string(r.on(m, nil, "zfs diff -H "+name+"@stopped "+name))) {
				f := strings.Fields(line)
				of := strings.TrimPrefix(strings.TrimPrefix(f[len(f)-1], dir+"/control"), "/")
				if role != "control" || !slices.ContainsFunc([]string{"node.json", "rolled-back", "promise", "retire", "lock"}, func(part string) bool { return of == "" || strings.Contains(of, part) }) {
					r.t.Errorf("%s changed in %s: %q", r.names[m], name, line)
				} else {
					r.t.Logf("%s: %q", r.names[m], line)
				}
			}
		}
	}
}

// etcdOf puts another state of etcd in the place of the one of now.
func (r *vmRollback) etcdOf(dir string) {
	r.t.Helper()
	r.etcd.stop(0)
	r.etcd.configs[0].Dir = dir
	r.etcd.start(0)
}

func (r *vmRollback) etcdCopy() string {
	r.t.Helper()
	r.etcd.stop(0)
	dir := r.t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(r.etcd.configs[0].Dir)); err != nil {
		r.t.Fatal(err)
	}
	r.etcd.start(0)
	return dir
}

// oldEtcd is S02: etcd is as it was before the rollback, and the daemons of the volume go on running. No gate opens again, no client is told that a write
// is done, no person can accept that etcd, and a daemon on a directory of before does not start.
func (r *vmRollback) oldEtcd(before string) {
	t := r.t
	t.Helper()
	r.etcdOf(before)
	var at admin.EtcdGate
	for m := range r.configs {
		r.x.until("the gate of "+r.names[m]+" to close for an older etcd", func() error {
			lag, err := r.x.lag(m)
			if err == nil && (lag.EtcdGate == nil || lag.EtcdGate.State != etcdgate.Closed || lag.EtcdGate.Etcd == "") {
				err = fmt.Errorf("%+v", lag.EtcdGate)
			}
			if err == nil {
				at = *lag.EtcdGate
				t.Logf("%s: %+v", r.names[m], at)
			}
			return err
		})
	}
	r.on(3, nil, "cd "+r.dir+" && { setsid nohup python3 write.py "+r.c+" lost >lost.log 2>&1 </dev/null & }; sleep 20; ! grep -q lost lost.log")
	for m := range r.configs {
		out, err := r.try(m, nil, fmt.Sprintf("%setcd-accept --config %s/config.json --volume %s --etcd %s --revision %d", r.program(), r.dir, r.configs[m].VolumeID, at.Etcd, at.Revision))
		if err == nil {
			t.Errorf("%s accepts an etcd of before the rollback: %s", r.names[m], out)
		} else {
			t.Logf("etcd-accept at %s: %v", r.names[m], err)
		}
	}
	if got := string(r.on(3, nil, "cat "+r.dir+"/lost.log")); strings.TrimSpace(got) != "begin" {
		t.Errorf("the writer says %q", got)
	}
}

// staysShut: the daemon of an old directory does not start.
func (r *vmRollback) staysShut(d vmOldPlace) {
	r.t.Helper()
	out, err := r.try(d.m, nil, "cd "+d.dir+" && timeout 120 "+d.dir+"/homelabfs replication-serve --config "+d.dir+"/config.json 2>&1")
	if err == nil || !strings.Contains(string(out), "shut for good by a rollback") {
		r.t.Errorf("a daemon on the old directory of %s: %v: %s", r.names[d.m], err, out)
	}
}

// The volume goes back to a set by the commands of the operator, with a client that never unmounted. Then etcd is lost and an older one is put in its
// place, and the volume goes back to the same set once more, which is the only way on without a newer copy. At the end A loses its power, and C takes the
// volume over with a real broker.
func TestLabRollbackThreeVMs(t *testing.T) {
	r, inSet := newVMRollback(t)
	x := r.x
	r.holds()
	r.stops()
	before := r.etcdCopy()
	origin := r.dir
	r.fresh(0x61)
	first, _ := r.rolls("first", "")
	r.serves(inSet)
	r.kept(origin)
	r.staysShut(r.old[0])
	r.write(r.a, "k5")
	r.write(r.c, "k6")
	r.same()
	t.Log("the volume went back to the set, and goes on")

	r.holds()
	served := hexHash(x.hash)
	r.oldEtcd(before)
	r.stops()
	r.staysShut(r.old[1])
	second := r.dir
	r.fresh(0x71)
	_, plan := r.rolls("second", " --supersede "+first+" --served "+served)
	if n := plan["slots_lost_at_most"].(float64); n < 4 { // k3 and k4, k5 and k6
		t.Errorf("%v slots", n)
	}
	r.serves(inSet)
	r.kept(second)
	r.staysShut(r.old[3])
	r.write(r.a, "k7")
	r.write(r.c, "k8")
	r.same()
	t.Log("behind an older etcd the volume went back to the set once more")

	x.newGuests()
	t.Log("A loses its power")
	r.on(3, nil, "umount -f -l "+r.a)
	x.gone[0] = true
	x.host("cut", 0)
	x.finishes(x.begins(""), func() {})
	r.write(r.c, "k9")
	r.a = r.c // nobody mounts at A any more
	r.same()
}

// moves has the program at node m move the file from to the name to, as transaction number of this authority.
func (r *vmRollback) moves(m int, number uint64, from, to string) {
	t := r.t
	t.Helper()
	got, err := r.transacts(m, number, r.configs[m].AllOriginPromiseGeneration, from, to)
	if err != nil || got.State != admin.TransactionCommitted {
		t.Fatalf("%s to %s at %s: %+v, %v", from, to, r.names[m], got, err)
	}
	r.files[to] = r.files[from]
	delete(r.files, from)
}

// transacts runs that command for the recovery generation of, or without one.
func (r *vmRollback) transacts(m int, number uint64, of, from, to string) (admin.Transaction, error) {
	words := []string{admin.TransactRename, "/" + from, "/" + to}
	args := " --number " + strconv.FormatUint(number, 10)
	if of != "" {
		args += " --generation " + of
	}
	out, end := r.try(m, nil, r.program()+"transaction --config "+r.dir+"/config.json --volume "+r.configs[m].VolumeID+args+" "+strings.Join(words, " "))
	return answerOf(number, words, out, end)
}

// The same with all_origin_transactions (or3; docs/spec/Transactions/24-a-set-with-transactions.md): the last change before the set is a transaction, so
// what the set holds is a start and no checkpoint. Another one follows behind the set and is gone with the rollback. The new volume decides its own,
// also behind a takeover.
func TestLabRollbackTransactionsThreeVMs(t *testing.T) {
	r, inSet := newVMRollbackWith(t, func(c *Config) { withTransactionsInstead(0, c) }, func(*vmRollback, int) {}, func(r *vmRollback) { r.moves(0, 1, "a1", "moved") })
	x := r.x
	if on, _ := r.e.auth.Runs(); !on {
		t.Fatal("the volume has no transactions")
	}
	r.moves(0, 2, "moved", "behind-the-set")
	r.same()
	r.holds()
	r.stops()
	origin := r.dir
	r.fresh(0x61)
	r.rolls("first", "")
	r.serves(inSet)
	r.kept(origin)
	r.staysShut(r.old[0])
	r.write(r.a, "k5")
	// The first command of before the rollback once more, which the set has: it must not touch the new file of that name.
	r.write(r.c, "a1")
	if got, err := r.transacts(0, 1, "", "a1", "moved"); err != nil || got.Reason != admin.TransactionRolledBack || got.Generation != r.configs[0].AllOriginPromiseGeneration {
		t.Fatalf("a command of before the rollback: %+v, %v", got, err)
	}
	r.moves(0, 1, "moved", "moved-again")
	r.write(r.c, "k6")
	r.same()
	t.Log("the volume went back to the set, and goes on with transactions")

	x.newGuests()
	t.Log("A loses its power")
	r.on(3, nil, "umount -f -l "+r.a)
	x.gone[0] = true
	x.host("cut", 0)
	x.finishes(x.begins(""), func() {})
	r.write(r.c, "k7")
	r.moves(1, 2, "moved-again", "behind-the-takeover")
	r.write(r.c, "k8")
	r.a = r.c // nobody mounts at A any more
	r.same()
}

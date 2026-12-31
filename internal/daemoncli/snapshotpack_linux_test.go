//go:build linux

package daemoncli

// A set goes from the held snapshots to a rollback by commands alone (task or3, R8): pack on each host, seal where the set is kept.

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/setpack"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold/zfsmodel"
)

// packing is a volume with a set that the hold tool took, and files that it does not have. Its daemons run.
type packing struct {
	*rolling
	s         *evidenceSet
	pool      *zfsmodel.Pool
	f         holdFiles
	out       string // for all hosts
	key       string
	signerHex string
}

// packedText is in "file 0". The other files are empty.
const packedText = "what the set has"

func newPacking(t *testing.T) *packing {
	t.Helper()
	l := newSnapshotLab(t)
	l.makes(7, 1, 2)
	first := l.s.c.must(1, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: l.s.c.root(1), Name: "file 0"}).Attr.Object
	l.s.c.must(1, fsapi.Command{Operation: fsapi.Write, Object: first, Data: []byte(packedText)})
	kept := maps.Clone(l.want)
	set := l.s.set(0xc1)
	p := &packing{rolling: &rolling{snapshotLab: l, before: l.auth}, s: set, pool: modelStorage(t, l.s.evidenceCluster, set), out: privateTemp(t)}
	l.s.hold(set.id, l.s.auth)
	p.f = set.holdFiles()
	set.heldEverywhere(p.f)
	l.makes(5, 1, 2)
	p.want = kept
	p.key = filepath.Join(privateTemp(t), "signer")
	p.signerHex = p.says("snapshot", "key", "--out", p.key)["signer"].(string)
	return p
}

func privateTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (p *packing) packs(m int, more ...string) error {
	p.t.Helper()
	var out, logs strings.Builder
	return Run(p.t.Context(), append([]string{"snapshot", "pack", "--config", configName(p.configs[m]), "--set", p.s.id.String(), "--allowlist", p.f.allow, "--entries", p.f.out, "--out", p.out}, more...), &out, &logs)
}

func (p *packing) seals(out string) (map[string]any, error) {
	p.t.Helper()
	return p.ran("snapshot", "seal", "--set", p.s.id.String(), "--packs", p.out, "--key", p.key, "--destination", "a shelf", "--out", out)
}

func (p *packing) file(m int, name func(set, node, role string) string, role string) string {
	return filepath.Join(p.out, name(p.s.id.String(), p.configs[m].NodeID, role))
}

func (p *packing) refuses(what string, err error, says string) {
	p.t.Helper()
	if err == nil || !strings.Contains(err.Error(), says) {
		p.t.Errorf("%s: %v", what, err)
	}
}

// changed is a file with other bytes for a while.
func (p *packing) changed(name string, edit func([]byte) []byte, while func()) {
	p.t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		p.t.Fatal(err)
	}
	put := func(raw []byte) {
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
	put(edit(slices.Clone(raw)))
	while()
	put(raw)
}

// The daemons serve while the set is packed, and the volume goes back to it.
func TestARollbackOfAPackedSet(t *testing.T) {
	p := newPacking(t)
	p.refuses("no entries", p.ranErr("snapshot", "pack", "--config", configName(p.configs[0]), "--set", p.s.id.String(), "--allowlist", p.f.allow, "--entries", t.TempDir(), "--out", p.out), "has no entry of it")
	p.refuses("papers at C", p.packs(2, "--papers"), "no record that set")
	for m, more := range [][]string{{"--papers"}, nil, nil} {
		if err := p.packs(m, more...); err != nil {
			t.Fatalf("host %d: %v", m, err)
		}
	}
	if left, err := filepath.Glob(filepath.Join(p.out, "*")); err != nil || len(left) != 19 { // 9 archives, 9 slips, the papers
		t.Fatalf("%v, %v", left, err)
	}
	p.exported()
	set := filepath.Join(privateTemp(t), "set")
	says, err := p.seals(set)
	if err != nil {
		t.Fatal(err)
	}
	if says["signer"] != p.signerHex || says["set"] != p.s.id.String() {
		t.Fatalf("%v", says)
	}
	_, err = p.seals(set)
	p.refuses("a set that is there", err, "is there already")
	look := privateTemp(t)
	before := p.says("rollback-check", "--content", "--set-dir", set, "--signer", p.signerHex, "--view-out", look+"/view", "--report-out", look+"/report")
	if before["whole"] != false || before["view"] != says["view"] {
		t.Fatalf("%v, sealed as %v", before, says)
	}
	p.stop()
	p.rollsBackTo(set)
}

// ranErr is ran for a command that is to fail.
func (x *rolling) ranErr(args ...string) error {
	_, err := x.ran(args...)
	return err
}

// exported: the papers have what the daemons go by in etcd.
func (p *packing) exported() {
	p.t.Helper()
	raw, err := os.ReadFile(filepath.Join(p.out, setpack.PapersName(p.s.id.String())))
	if err != nil {
		p.t.Fatal(err)
	}
	papers, err := setpack.DecodePapers(raw)
	if err != nil {
		p.t.Fatal(err)
	}
	var e coord.Exported
	if err := json.Unmarshal(papers.Coordination, &e); err != nil {
		p.t.Fatal(err)
	}
	have := map[string]bool{}
	for _, k := range e.Keys {
		if len(k.Value) == 0 || k.ModRevision > e.Revision || have[k.Key] {
			p.t.Errorf("%s of revision %d, in an export of %d", k.Key, k.ModRevision, e.Revision)
		}
		have[k.Key] = true
	}
	under := "/homelabfs/v1/clusters/" + e.Cluster + "/"
	for _, name := range []string{"policy", "grants/" + p.configs[0].VolumeID, "activations/" + p.configs[0].VolumeID} {
		if !have[under+name] {
			p.t.Errorf("the export has no %s: %v", name, have)
		}
	}
}

// rollsBackTo is the whole way of the operator, from a directory that a command made.
func (p *packing) rollsBackTo(set string) {
	t := p.t
	t.Helper()
	signer, err := hex.DecodeString(p.signerHex)
	if err != nil {
		t.Fatal(err)
	}
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	v, _, err := rollback.CheckSet(t.Context(), rollback.SetInput{Dir: set, Signer: ed25519.PublicKey(signer), Content: true, View: limits})
	if err != nil {
		t.Fatal(err)
	}
	p.view, p.limit = v, 30*time.Second
	p.received.Signer, p.received.Cut.Set = signer, p.s.id
	o := &operator{rolling: p.rolling, at: privateTemp(t), set: set}
	o.cert, o.key = p.e.pki.identity(t, "root", false)
	o.states()
	o.checked("report")
	p.ordered = true
	p.fresh(0x61, nil)
	if _, err := o.plans("report", "plan"); err != nil {
		t.Fatal(err)
	}
	o.approves("plan")
	o.goes("plan", "run", "")
	p.forms()
	p.makes(1, 2)
	p.has(1, 2)
}

// What is not whole or not of this set is packed by nobody and sealed by nobody, and a run that died can be made again.
func TestNoSetIsSealedThatIsNotWhole(t *testing.T) {
	p := newPacking(t)
	journal := ""
	for _, x := range p.s.e.allow.Entries {
		if x.Node == p.configs[1].NodeID && x.Role == "journal" {
			journal = x.Dataset
		}
	}
	mounted := p.pool.Datasets[journal].Dir
	p.pool.Datasets[journal].Dir = ""
	p.refuses("an unmounted journal", p.packs(1), "not on "+journal)
	p.pool.Datasets[journal].Dir = mounted
	if err := os.WriteFile(p.file(1, setpack.ArchiveName, "journal")+".part", []byte("of a run that died"), 0o600); err != nil {
		t.Fatal(err)
	}
	for m, more := range [][]string{{"--papers"}, nil, nil} {
		if err := p.packs(m, more...); err != nil {
			t.Fatalf("host %d: %v", m, err)
		}
	}
	first, err := os.ReadFile(p.file(1, setpack.SlipName, "journal"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.file(1, setpack.SlipName, "journal")); err != nil { // it died before this one
		t.Fatal(err)
	}
	at := privateTemp(t)
	n := 0
	seals := func(what, says string) {
		t.Helper()
		n++
		out := filepath.Join(at, "set-"+itoa(n))
		_, err := p.seals(out)
		p.refuses(what, err, says)
		if present(out) || present(out+".part/"+rollback.SetSeal) {
			t.Errorf("%s: something is there that looks like a set", what)
		}
	}
	seals("no slip", "no such file")
	if err := p.packs(1); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(p.file(1, setpack.SlipName, "journal")); err != nil || string(again) != string(first) {
		t.Errorf("the same snapshot packs to %s, %v, and before to %s", again, err, first)
	}
	flip := func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw }
	p.changed(p.file(1, setpack.ArchiveName, "journal"), flip, func() { seals("a flipped bit", "journal") })
	p.changed(p.file(2, setpack.ArchiveName, "control"), func(raw []byte) []byte { return append(raw, 0) }, func() { seals("a byte more", "its host packed") })
	p.changed(p.file(0, setpack.ArchiveName, "journal"), func(raw []byte) []byte { return raw[:len(raw)-1024] }, func() { seals("a cut archive", "its host packed") })
	papers := filepath.Join(p.out, setpack.PapersName(p.s.id.String()))
	edited := func(edit func(*setpack.Papers)) func([]byte) []byte {
		return func(raw []byte) []byte {
			x, err := setpack.DecodePapers(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(&x)
			if raw, err = x.Encode(); err != nil {
				t.Fatal(err)
			}
			return raw
		}
	}
	p.changed(papers, edited(func(x *setpack.Papers) { x.Records = x.Records[:len(x.Records)-1] }), func() { seals("a hold-ack that is missing", "hold-ack") })
	p.changed(papers, edited(func(x *setpack.Papers) { x.Records = x.Records[1:] }), func() { seals("no cut", "") })
	p.changed(papers, edited(func(x *setpack.Papers) { x.Set = uuidN(0xc2).String() }), func() { seals("papers of another set", "the papers are of set") })
	// The archive of A's journal in the place of B's, with its slip: each is whole, and the entry says whose it is.
	p.changed(p.file(1, setpack.SlipName, "journal"), func([]byte) []byte {
		raw, err := os.ReadFile(p.file(0, setpack.SlipName, "journal"))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}, func() { seals("the slip of another host", "is of") })
	if _, err := p.seals(filepath.Join(at, "whole")); err != nil {
		t.Fatal(err)
	}
}

// A set that ended without all holds has nothing to pack.
func TestNoPapersOfASetThatWasNotCaptured(t *testing.T) {
	p := newPacking(t)
	if _, err := p.s.e.snapshotCommand(0, "status", "--set", p.s.id.String()); err != nil {
		t.Fatal(err)
	}
	next := p.snapshotLab.s.set(0xc2)
	p.snapshotLab.s.hold(next.id, p.snapshotLab.s.auth)
	if _, err := p.s.e.snapshotCommand(0, "release", "--set", next.id.String(), "--abort"); err != nil {
		t.Fatal(err)
	}
	_, _, err := setpack.RecordsOf(p.framesOf(0), next.id)
	p.refuses("an aborted set", err, "was not captured")
}

func (p *packing) framesOf(m int) [][]byte {
	p.t.Helper()
	frames, err := packer{c: p.configs[m], out: privateTemp(p.t), allow: p.s.e.allow}.records(p.t.Context())
	if err != nil {
		p.t.Fatal(err)
	}
	return frames
}

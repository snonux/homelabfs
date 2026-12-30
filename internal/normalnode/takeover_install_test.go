package normalnode

// I2 and I3 at two real nodes behind M4 (task ad5, T12). The controller here is takeover.Courier; internal/recovery/takeover has the
// steps, and internal/daemoncli both with a real etcd.

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// installing are B and C behind M4, each with an authority file.
type installing struct {
	*choosing
	files [2]*cutDisk
	names [2]string
	q     record.ReportInstall
}

func (x *choosing) installing(files ...*installing) *installing {
	x.t.Helper()
	y := &installing{choosing: x}
	raw, err := record.EncodeNormalAuthority(x.w.authority)
	if err != nil {
		x.t.Fatal(err)
	}
	for i := range 2 {
		if len(files) > 0 {
			y.names[i], y.files[i] = files[0].names[i], files[0].files[i]
			y.files[i].at, y.files[i].n = 0, 0
		} else {
			y.names[i] = filepath.Join(x.t.TempDir(), "authority")
			writeRaw(x.t, y.names[i], string(raw), 0o600)
			y.files[i] = newCutDisk(x.t, filepath.Dir(y.names[i]))
		}
		y.process(i)
	}
	return y
}

// process gives node i the files as a new process has them.
func (y *installing) process(i int) {
	y.t.Helper()
	s, err := NewSuccessorFiles(y.names[i], y.self(y.nodes[i]).Node)
	if err != nil {
		y.t.Fatal(err)
	}
	s.syncFile, s.syncDir, s.rename = y.files[i].syncFile, y.files[i].syncDir, y.files[i].rename
	y.at(i).successors = s
}

// manifests is what the controller hands to both nodes behind M4.
func (y *installing) manifests() {
	y.t.Helper()
	b, err := y.at(0).pair(y.t.Context(), y.choosing.q.Survey)
	if err != nil {
		y.t.Fatal(err)
	}
	next := y.choosing.q.Successor
	// Both nodes of this world were started again, so it is a cold start.
	m := record.TransitionManifest{Transition: y.promise.Transition, Trigger: record.ManifestCold, Promise: y.promise, Successor: ptHash(y.t, next), Sequencer: next.Sequencer, Partner: next.OwnerPartner,
		Predecessors: []record.Hash{y.promise.PredecessorAuthority}, Fences: []record.Hash{{7}}, Reservation: record.Hash{9}, ReservationRevision: 5, Frontend: transition.FrontendFor(y.promise.Transition)}
	for i, s := range b.sets {
		says, err := y.says(record.ReportView, i)
		if err != nil {
			y.t.Fatal(err)
		}
		m.Reports, m.Recoveries = append(m.Reports, s.Refs[len(s.Refs)-1]), append(m.Recoveries, *says.At)
	}
	inOrder(y.t, m.Reports)
	inOrder(y.t, m.Recoveries)
	y.q = record.ReportInstall{Survey: y.choosing.q.Survey, Recovery: y.choosing.q.Agreed.Recovery, Manifest: m, Writes: true}
}

func inOrder(t *testing.T, refs []record.NormalRef) {
	t.Helper()
	slices.SortFunc(refs, func(a, b record.NormalRef) int {
		x, err1 := record.EncodeNormalRef(a)
		y, err2 := record.EncodeNormalRef(b)
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
		return bytes.Compare(x, y)
	})
}

func (y *installing) install(what uint8, i int) (record.ReportInstalled, error) {
	return y.courier().Install(y.t.Context(), what, y.self(y.nodes[i]), y.q)
}

// toI3 is I2 and I3 at both.
func (y *installing) toI3() error {
	y.manifests()
	for _, what := range []uint8{record.ReportManifest, record.ReportStored} {
		for i := range 2 {
			if _, err := y.install(what, i); err != nil {
				return err
			}
		}
	}
	return nil
}

// ready: what is on the disks of both is a manifest by the rules of the format, and each node starts with the successor once etcd has the
// activation, and with the authority that it had while etcd has not.
func (y *installing) ready() {
	y.t.Helper()
	next, frames := y.choosing.q.Successor, map[record.NormalRef][]byte{}
	var own [2][]byte
	for i := range 2 {
		for _, raw := range y.nodes[i].frames() {
			ref, err := record.NormalReference(raw)
			if err != nil {
				y.t.Fatal(err)
			}
			frames[ref] = raw
			f, err := record.DecodeNormal(raw)
			if err != nil {
				y.t.Fatal(err)
			}
			if m, ok := f.Payload.(record.TransitionManifest); ok && m.Transition == y.promise.Transition {
				if own[i] != nil {
					y.t.Fatalf("node %d has two manifests of the attempt", i)
				}
				own[i] = raw
			}
		}
	}
	if err := record.VerifyTransitionManifest(record.ManifestGraph{A: own[0], B: own[1], Successor: next, Predecessors: []record.NormalAuthority{y.w.authority}, Frames: frames}); err != nil {
		y.t.Fatal(err)
	}
	digest, err := record.ManifestHash(y.q.Manifest)
	if err != nil {
		y.t.Fatal(err)
	}
	hash, old := y.q.Manifest.Successor, y.promise.PredecessorAuthority
	v := y.w.authority.Volumes[0]
	x := coord.Activation{Format: 1, Cluster: next.Cluster, Volume: v.Volume, Attempt: y.promise.Transition, Authority: hex.EncodeToString(hash[:]), Manifest: hex.EncodeToString(digest[:]),
		Sequencer: coord.Launch(next.Sequencer), Partner: coord.Launch(next.OwnerPartner), Lineage: []string{hex.EncodeToString(old[:])}}
	for i := range 2 {
		y.files[i].powerCut(false)
		y.process(i)
		if got, err := y.at(i).successors.chooseSuccessor(y.w.authority, old, x); err != nil || ptHash(y.t, got.Authority) != hash {
			y.t.Fatalf("node %d would start with %+v, %v", i, got, err)
		}
	}
}

// Both nodes write the same manifest and store the same authority, once. A repeat and a look write nothing. The next attempt, over
// disks with all that, leaves its own beside it.
func TestTheInstallAtBothNodes(t *testing.T) {
	x := aWorld(t, 950)
	if err := x.toM4(); err != nil {
		t.Fatal(err)
	}
	y := x.installing()
	y.manifests()
	y.q.Writes = false
	for i := range 2 {
		if _, err := y.install(record.ReportManifest, i); !strings.HasPrefix(takeover.EndName(err), "NEEDS_OPERATOR(no-manifest:") {
			t.Fatal(err)
		}
	}
	if err := y.toI3(); err != nil {
		t.Fatal(err)
	}
	y.ready()
	before := len(y.nodes[0].frames()) + len(y.nodes[1].frames())
	if err := y.toI3(); err != nil {
		t.Fatal(err)
	}
	y.q.Writes = false
	for i := range 2 {
		if says, err := y.install(record.ReportStored, i); err != nil || says.Stored != y.q.Manifest.Successor {
			t.Fatal(says, err)
		}
	}
	if n := len(y.nodes[0].frames()) + len(y.nodes[1].frames()); n != before {
		t.Fatalf("a repeat wrote %d frames", n-before)
	}
	next := y.later()
	if err := next.toI3(); err != nil {
		t.Fatal(err)
	}
	next.holds()
	next.ready()
	for i := range 2 {
		if entries, err := os.ReadDir(filepath.Dir(y.names[i])); err != nil || len(entries) != 3 {
			t.Fatal(entries, err)
		}
	}
}

// later is the next attempt behind M4, by the next launches over the same disks.
func (y *installing) later() *installing {
	y.t.Helper()
	for i, n := range y.nodes {
		n.crash()
		y.files[i].powerCut(false)
	}
	x, ok := y.w.chooses(y.nodes[0], y.nodes[1], 2)
	if !ok {
		y.t.Fatal("the certificate is gone")
	}
	if err := x.toM4(); err != nil {
		y.t.Fatal(err)
	}
	return x.installing(y)
}

// The power of B goes at each sync of its journal in I2, and that of C at some steps of its authority file in I3. The next attempt comes to I3.
func TestThePowerGoesInTheInstall(t *testing.T) {
	for victim := range 2 {
		inFile := victim == 1
		for at := 1; ; at += map[bool]int{false: 1, true: 6}[inFile] { // the tests of the file have each step
			gone := &power{}
			x := aWorld(t, 950, func(x *choosing) {
				n := x.nodes[victim]
				gone.Simulator = n.disk
				x.pairOf.nodes[n.starts[0].Node] = n.launch(func(d *vfs.Simulator) segment.Backend {
					if d == n.disk {
						return gone
					}
					return d
				})
			})
			if err := x.toM4(); err != nil {
				t.Fatal(err)
			}
			y := x.installing()
			if y.manifests(); inFile {
				y.files[victim].at = at
			} else {
				gone.at = gone.syncs + at
			}
			ended := y.ends(victim)
			if !ended {
				if at < 3 {
					t.Fatal("no sync at all")
				}
				t.Logf("node %d, in the file %v: %d places", victim, inFile, at-1)
				break
			}
			next := y.later()
			if err := next.toI3(); err != nil {
				t.Fatalf("node %d, in the file %v, place %d: %v", victim, inFile, at, err)
			}
			next.holds()
			next.ready()
		}
	}
}

// ends runs I2 and I3 and says whether the process of node i ended in it.
func (y *installing) ends(i int) (ended bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(processEnd); !ok {
				panic(r)
			}
			ended = true
		}
	}()
	err := y.toI3()
	if err != nil && takeover.WaitReason(err) == "" {
		y.t.Fatalf("node %d: an end and no wait: %v", i, err)
	}
	return err != nil
}

// What a node does not take for the manifest or the authority of this attempt, by its name. Nothing of it is written.
func TestTheInstallEnds(t *testing.T) {
	m := func(edit func(*record.TransitionManifest)) func(*installing) {
		return func(y *installing) { edit(&y.q.Manifest) }
	}
	for name, z := range map[string]struct {
		behind int // 0: M4, 2: I2, 3: I3
		do     func(*installing)
		want   string
	}{
		"another authority":             {0, m(func(m *record.TransitionManifest) { m.Successor[0]++ }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another predecessor":           {0, m(func(m *record.TransitionManifest) { m.Predecessors = []record.Hash{m.Predecessors[0], {255, 255}} }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another fence":                 {0, m(func(m *record.TransitionManifest) { m.Fences[0][0]++ }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another report":                {0, m(func(m *record.TransitionManifest) { m.Reports[0].Sequence++ }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another recovery":              {0, m(func(m *record.TransitionManifest) { m.Recoveries[0].Sequence++; m.Recoveries[1].Sequence++ }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another front-end":             {0, m(func(m *record.TransitionManifest) { m.Frontend = id(99) }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another trigger":               {0, m(func(m *record.TransitionManifest) { m.Trigger = record.ManifestSequencer }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"another term":                  {0, m(func(m *record.TransitionManifest) { m.Promise.Term++ }), "NEEDS_OPERATOR(manifest-invalid:0)"},
		"the hash of another recovery":  {0, func(y *installing) { y.q.Recovery[0]++ }, "NEEDS_OPERATOR(recovery-differs:0)"},
		"another survey":                {0, func(y *installing) { y.q.Survey[0]++ }, "NEEDS_OPERATOR(survey-changed:0)"},
		"another reservation behind I2": {2, m(func(m *record.TransitionManifest) { m.ReservationRevision++ }), "NEEDS_OPERATOR(manifest-differs:0)"},
		"no authority file":             {2, func(y *installing) { y.at(0).successors, y.at(0).noSuccessor = nil, errors.New("no name") }, "NEEDS_OPERATOR(no-authority-file:0)"},
		"another installed authority": {2, func(y *installing) {
			other := y.w.authority
			other.ManifestVersion += 3
			raw, err := record.EncodeNormalAuthority(other)
			if err != nil {
				y.t.Fatal(err)
			}
			writeRaw(y.t, y.names[0], string(raw), 0o600)
		}, "NEEDS_OPERATOR(successor-refused:0)"},
		"no room": {2, func(y *installing) {
			for i := range maxSuccessorFiles {
				writeRaw(y.t, y.at(0).successors.path(record.Hash{byte(i)}), "x", 0o600)
			}
		}, "NEEDS_OPERATOR(successor-room:0)"},
		"a damaged file": {3, func(y *installing) { writeRaw(y.t, y.at(0).successors.path(y.q.Manifest.Successor), "x", 0o600) }, "NEEDS_OPERATOR(successor-file:0)"},
		"the file is gone at I4": {3, func(y *installing) {
			if err := os.Remove(y.at(0).successors.path(y.q.Manifest.Successor)); err != nil {
				y.t.Fatal(err)
			}
			y.q.Writes = false
		}, "NEEDS_OPERATOR(no-successor:0)"},
	} {
		t.Run(name, func(t *testing.T) {
			x := aWorld(t, 970)
			if err := x.toM4(); err != nil {
				t.Fatal(err)
			}
			y := x.installing()
			y.manifests()
			what := record.ReportManifest
			for _, w := range []uint8{record.ReportManifest, record.ReportStored}[:max(0, z.behind-1)] {
				if _, err := y.install(w, 0); err != nil {
					t.Fatal(err)
				}
				what = record.ReportStored
			}
			before := len(y.nodes[0].frames())
			z.do(y)
			_, err := y.install(what, 0)
			if want := strings.Replace(z.want, ":0", ":"+y.nodes[0].starts[0].Node.String(), 1); takeover.EndName(err) != want {
				t.Fatalf("%s: %v", takeover.EndName(err), err)
			}
			if n := len(y.nodes[0].frames()); n != before {
				t.Fatalf("%d frames were written", n-before)
			}
		})
	}
}

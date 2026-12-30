//go:build linux

package daemoncli

// I2 to V1 of a takeover over real daemons and a real etcd (task ad5, T12), behind what TestProofChoice has.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// manifest is what I2 hands to both nodes, with the reservation as etcd has it.
func (x *surveying) manifest(sets [3]survey.Set, next record.NormalAuthority, says [3]record.ReportChosen) record.TransitionManifest {
	x.t.Helper()
	reserved, err := x.p.ctl.GetAttempt(x.t.Context(), x.attempt.Attempt)
	if err != nil {
		x.t.Fatal(err)
	}
	raw, err := json.Marshal(reserved.Attempt)
	if err != nil {
		x.t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		x.t.Fatal(err)
	}
	m := record.TransitionManifest{Transition: x.attempt.Attempt, Trigger: record.ManifestSequencer, Promise: x.promise, Successor: hash, Sequencer: next.Sequencer, Partner: next.OwnerPartner,
		Predecessors: []record.Hash{x.hash}, Fences: []record.Hash{fenceOf(x.attempt.Attempt)}, Reservation: sha256.Sum256(raw), ReservationRevision: uint64(reserved.Revision), Frontend: transition.FrontendFor(x.attempt.Attempt)}
	for _, n := range []int{1, 2} {
		m.Reports, m.Recoveries = append(m.Reports, sets[n].Refs[len(sets[n].Refs)-1]), append(m.Recoveries, *says[n].At)
	}
	for _, refs := range [][]record.NormalRef{m.Reports, m.Recoveries} {
		slices.SortFunc(refs, func(a, b record.NormalRef) int {
			p, err1 := record.EncodeNormalRef(a)
			q, err2 := record.EncodeNormalRef(b)
			if err := errors.Join(err1, err2); err != nil {
				x.t.Fatal(err)
			}
			return bytes.Compare(p, q)
		})
	}
	return m
}

// installs is I2 and I3, while each ask fails in turn, and then I4, twice. It gives where each node has the manifest.
func (x *surveying) installs(sets [3]survey.Set, next record.NormalAuthority, says [3]record.ReportChosen) (first [3]record.NormalRef) {
	x.t.Helper()
	q := record.ReportInstall{Survey: x.agreed, Recovery: says[1].Recovery, Manifest: x.manifest(sets, next, says), Writes: true}
	for n := range 6 {
		if n > 0 {
			x.sent = 0
			x.fails(n)
		}
		at, err := x.toI3(q)
		if n == 0 {
			first = at
		}
		if err != nil && (n == 0 || takeover.WaitReason(err) == "") || err == nil && at != first {
			x.t.Fatalf("message %d: %v, and first %v: %v", n, at, first, err)
		}
	}
	x.before, x.after = nil, nil
	digest, err := record.ManifestHash(q.Manifest)
	if err != nil {
		x.t.Fatal(err)
	}
	r := coord.ActivateRequest{Attempt: x.attempt.Attempt, Authority: hexHash(q.Manifest.Successor), Manifest: hex.EncodeToString(digest[:]), Sequencer: coord.Launch(next.Sequencer), Partner: coord.Launch(next.OwnerPartner),
		Activations: []coord.MemberRevision{{Volume: uuidN(7), Revision: x.p.granted}}}
	x.chosen(false, record.Hash{})
	active, err := x.p.ctl.Activate(x.t.Context(), r)
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := x.p.ctl.Activate(x.t.Context(), r); !errors.Is(err, coord.ErrConflict) {
		x.t.Fatalf("a second time: %v", err)
	}
	x.chosen(true, q.Manifest.Successor)
	e := takeover.ReadEtcd(x.t.Context(), x.p.ctl, uuidN(7))
	if l := e.Blocks(x.auth, x.hash, x.auth.RegistryRevision); len(l) == 0 || !slices.ContainsFunc(l, func(l takeover.Line) bool { return l.Name == takeover.BlockSucceeded }) {
		x.t.Errorf("against a takeover of the old authority stands only %v", l)
	}
	x.keeps(q, digest, uint64(active.Revision))
	return first
}

// keeps is I5 and V1 over the real door: both daemons keep the activation, and none of them has anything that serves it.
func (x *surveying) keeps(q record.ReportInstall, manifest record.Hash, revision uint64) {
	x.t.Helper()
	m := q.Manifest
	q.Writes = false
	a := record.ReportActive{Install: q, View: record.Hash{1}, Through: 1, Activation: record.SeenActivation{Attempt: m.Transition, Authority: m.Successor, Manifest: manifest, Revision: revision,
		Sequencer: m.Sequencer, Partner: m.Partner, Lineage: []record.Hash{x.hash}}}
	want, err := record.SeenActivationHash(a.Activation)
	if err != nil {
		x.t.Fatal(err)
	}
	onDisk := a.Activation
	if first := x.p.filed(); first != x.hash {
		onDisk.Lineage = []record.Hash{x.hash, first}
	}
	for _, n := range []int{2, 1} {
		says, err := x.courier().Active(x.t.Context(), record.ReportActivated, x.pair[n], a)
		if err != nil || says.Kept != want {
			x.t.Fatalf("daemon %d keeps %+v, %v", n, says, err)
		}
		serves := x.p.turned > 0 && n == 1 // since the takeover before, and it would take the ask
		if serves {
			x.t.Logf("daemon %d is not asked to serve", n)
		} else if _, err := x.courier().Active(x.t.Context(), record.ReportServe, x.pair[n], a); takeover.EndName(err) != "NEEDS_OPERATOR(serve-not-built:"+x.pair[n].Node.String()+")" {
			x.t.Fatalf("daemon %d: %v", n, err)
		}
		files, err := normalnode.NewSuccessorFiles(x.s.configs[n].AllOriginAuthority, x.pair[n].Node)
		if err != nil {
			x.t.Fatal(err)
		}
		if kept, ok, err := files.KeptActivation(); err != nil || !ok || !reflect.DeepEqual(kept, onDisk) {
			x.t.Fatalf("daemon %d has %+v on its disk, %v %v", n, kept, ok, err)
		}
	}
}

func (x *surveying) toI3(q record.ReportInstall) (at [3]record.NormalRef, err error) {
	ctx, cancel := context.WithTimeout(x.t.Context(), proofPatience)
	defer cancel()
	way := x.courier()
	for _, what := range []uint8{record.ReportManifest, record.ReportStored} {
		for _, m := range []int{1, 2} {
			says, err := way.Install(ctx, what, x.pair[m], q)
			if err != nil {
				return at, err
			}
			at[m] = *says.At
		}
	}
	return at, nil
}

// chosen is what a start of each node would take: nothing as long as etcd names nothing, or the old authority where etcd has that, then B and
// C the successor. A has never heard of it, and takes nothing. The authority that a node runs under stays that of its file.
func (x *surveying) chosen(active bool, next record.Hash) {
	x.t.Helper()
	for m := range 3 {
		name := x.s.configs[m].AllOriginAuthority
		files, err := normalnode.NewSuccessorFiles(name, x.p.launch(m).Node)
		if err != nil {
			x.t.Fatal(err)
		}
		c, err := files.Choose(x.t.Context(), x.p.ctl)
		if registered := !active && x.p.granted != 0; registered {
			if err != nil || c.Successor != (x.p.turned > 0) || c.Hash != x.hash {
				x.t.Errorf("a start of daemon %d would not take what etcd has: %x, %v", m, c.Hash[:4], err)
			}
		} else if want := active && m > 0; (err == nil) != want || want && (!c.Successor || c.Hash != next) || active && m == 0 && !errors.Is(err, normalnode.ErrSuccessorAbsent) {
			x.t.Errorf("a start of daemon %d would take %x: %v", m, c.Hash[:4], err)
		}
		if old, ok, err := normalnode.LoadAuthorityFile(name); err != nil || !ok || hashOfAuthority(x.t, old) != x.p.filed() {
			x.t.Errorf("daemon %d has another authority installed: %v", m, err)
		}
	}
}

func hashOfAuthority(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

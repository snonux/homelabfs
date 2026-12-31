package collateral

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of the all-origin inventory (docs/reviews/REVIEW-mb5-inventory.md).

const allOrigin, second = 0x03, 0x04

// emptied is the cluster file of an all-origin cluster.
func emptied() string {
	s, _, _ := strings.Cut(clusterFile(), `"volumes":[`)
	return s + `"volumes":[]}`
}

// ofAllOrigin makes the rig one of an all-origin cluster of three guests. has are the all-origin volumes of each.
func (r *rig) ofAllOrigin(has ...[]byte) {
	r.t.Helper()
	r.enrol(enrolled(0), enrolled(1), enrolled(2))
	r.put(r.cluster, emptied())
	var guests []string
	for n, volumes := range has {
		var ids []string
		for _, v := range volumes {
			ids = append(ids, `"`+text(uid(v))+`"`)
		}
		g := strings.ReplaceAll(entry(byte(n)), digest([]byte(clusterFile())), digest([]byte(emptied())))
		guests = append(guests, strings.Replace(g, `"all_origin_volumes":[]`, `"all_origin_volumes":[`+strings.Join(ids, ",")+`]`, 1))
	}
	r.put(r.inventory, r.documentOf(guests...))
	r.req.Form1.Predecessors[0].Volume, r.req.Form1.Successors[0].Volume = uid(allOrigin), uid(allOrigin)
}

func everywhere(v ...byte) [][]byte { return [][]byte{v, v, v} }

func (r *rig) brokerWith(store fencebroker.Store, h *calls, roles []fencebroker.Role) *fencebroker.Broker {
	r.t.Helper()
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: store, Executor: h, Collateral: r.source, Authorizer: h, Clock: clock{},
		Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
			Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: roles}}}}})
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// Whatever the inventory shows in the guest has to be in the plan, one by one: the second all-origin volume, etcd, view and workload.
func TestReviewInventoryEachRoleHasToBePlanned(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.ofAllOrigin(everywhere(allOrigin, second)...)
	all, err := r.look()
	if err != nil || len(all.Roles) != 9 {
		t.Fatal(all, err)
	}
	for i, left := range all.Roles {
		h := &calls{}
		b := r.brokerWith(r.store(), h, slices.Delete(slices.Clone(all.Roles), i, i+1))
		if res, err := b.Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || h.stops != 0 || res.Attestation != nil {
			t.Errorf("without %v: %v %v, %d stops", left, res, err, h.stops)
		}
	}
	h := &calls{}
	if res, err := r.brokerWith(r.store(), h, all.Roles).Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed || h.stops != 1 {
		t.Errorf("the whole plan: %v %v, %d stops", res, err, h.stops)
	}
}

// Finding 2, closed: the other two guests have a second all-origin volume, and in the target nobody has seen it. The stop would hit a volume
// that the plan never named.
func TestReviewInventoryAVolumeThatTheTargetHides(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	r.ofAllOrigin(everywhere(allOrigin)...)
	all, err := r.look()
	if err != nil {
		t.Fatal(err)
	}
	b := r.brokerWith(r.store(), h, all.Roles)
	for _, has := range [][][]byte{{{allOrigin}, {allOrigin, second}, {allOrigin, second}}, {{allOrigin}, {allOrigin}, {allOrigin, second}}} {
		r.ofAllOrigin(has...)
		if _, err := b.Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || !strings.Contains(err.Error(), "which was not seen in hfs-test0") || h.stops != 0 {
			t.Fatal(err, h.stops)
		}
	}
}

// Finding 2, closed also for form 2, whose predecessors name no members: every guest has to have the volume.
func TestReviewInventoryFormTwoWithoutMembers(t *testing.T) {
	t.Parallel()
	for i, has := range [][][]byte{everywhere(allOrigin), {{allOrigin}, nil, nil}, {{allOrigin}, {allOrigin}, nil}} {
		r := newRig(t)
		r.ofAllOrigin(has...)
		r.req.Form1, r.req.Form2.FencePredecessors = codec.Form1Binding{}, []codec.PredecessorAuthority{{Volume: uid(allOrigin)}}
		if _, err := r.look(); errors.Is(err, ErrInventory) != (i > 0) || (err == nil) != (i == 0) {
			t.Error(i, err)
		}
	}
}

// Finding 4, closed: the cluster file names no all-origin volume.
func TestReviewInventoryAVolumeInBothPlaces(t *testing.T) {
	t.Parallel()
	for n := range byte(2) { // the target or the other guest
		r := newRig(t)
		r.enrol(enrolled(0), enrolled(1))
		guests := []string{entry(0), entry(1)}
		guests[n] = strings.Replace(guests[n], `"all_origin_volumes":[]`, `"all_origin_volumes":["`+text(uid(volume1))+`"]`, 1)
		r.put(r.inventory, r.documentOf(guests...))
		if _, err := r.look(); !errors.Is(err, ErrInventory) || !strings.Contains(err.Error(), "which the cluster file names") {
			t.Error(n, err)
		}
	}
}

// A node that is no member any more, and a member that is not enrolled, hold nothing up. So a change of placement does not either.
func TestReviewInventoryAChangeOfPlacementHoldsNothingUp(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.ofAllOrigin([]byte{allOrigin}, []byte{allOrigin}, nil)
	members := &r.req.Form1.Predecessors[0].Members
	if _, err := r.look(); !errors.Is(err, ErrInventory) {
		t.Fatal("hfs-test2 is a member and has not got it:", err)
	}
	*members = []record.UUID{uid(node), uid(node + 1), uid(node + 9)} // hfs-test2 left, and its place has a node that is not enrolled
	if _, err := r.look(); err != nil {
		t.Fatal(err)
	}
}

// The words that no writer may leave out, and format 2 of the cluster file, which no daemon loads yet.
func TestReviewInventoryRefusesOddFiles(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(r *rig, doc string){
		"null": func(r *rig, doc string) {
			r.put(r.inventory, strings.Replace(doc, `"all_origin_volumes":["`+text(uid(allOrigin))+`"]`, `"all_origin_volumes":null`, 1))
		},
		"capitals": func(r *rig, doc string) {
			r.put(r.inventory, strings.ReplaceAll(doc, `"all_origin_volumes"`, `"All_origin_volumes"`))
		},
		"format 2": func(r *rig, doc string) {
			two := strings.Replace(strings.Replace(emptied(), `"format_version":1`, `"format_version":2`, 1), `,"volumes":[]`, "", 1)
			r.put(r.cluster, two)
			r.put(r.inventory, strings.ReplaceAll(doc, digest([]byte(emptied())), digest([]byte(two))))
		},
	} {
		r := newRig(t)
		r.ofAllOrigin(everywhere(allOrigin)...)
		if _, err := r.look(); err != nil {
			t.Fatal(err)
		}
		change(r, string(must(r.source.read(r.inventory))))
		if got, err := r.look(); !errors.Is(err, ErrInventory) || got.Roles != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

// The answer about a stop that is recorded does not hang on who has the volume by now. What refuses a stop does not refuse it.
func TestReviewInventoryTheRecordedStopStays(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	r.ofAllOrigin(everywhere(allOrigin)...)
	all, err := r.look()
	if err != nil {
		t.Fatal(err)
	}
	other := fencebroker.NewMemStore()
	if err := other.Put(fencebroker.AllowlistPath, r.raw); err != nil {
		t.Fatal(err)
	}
	both, err := fencebroker.WithCopy(r.store(), other)
	if err != nil {
		t.Fatal(err)
	}
	b := r.brokerWith(both, h, all.Roles)
	if res, err := b.Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed {
		t.Fatal(res, err)
	}
	q := codec.StopQuestion{Run: uid(run), Attempt: uid(1), Promise: record.Hash{2}, Nonce: record.Hash{1}, Target: r.req.Target, Views: r.req.Views}
	for i, has := range [][][]byte{everywhere(allOrigin), {nil, {allOrigin}, {allOrigin}}, {{allOrigin}, {allOrigin}, nil}, {nil, {second}, nil}} {
		r.ofAllOrigin(has...)
		if _, err := b.RecordedStop(t.Context(), q); err != nil {
			t.Error(fmt.Sprint(i), err)
		}
	}
}

// Second look, several volumes in one cluster: a takeover of either goes on, also if another guest lacks the volume that is not asked for. If the
// target lacks it, it refuses, as while a second volume is set up on the other two guests first. That is the narrow choice of agree.
func TestReviewInventoryTwoSeveralVolumes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		has   [][]byte
		asked byte
		right bool
	}{
		"both everywhere, the first":         {everywhere(allOrigin, second), allOrigin, true},
		"both everywhere, the second":        {everywhere(allOrigin, second), second, true},
		"in another order":                   {[][]byte{{second, allOrigin}, {allOrigin, second}, {allOrigin, second}}, second, true},
		"the other one is not at C":          {[][]byte{{allOrigin, second}, {allOrigin, second}, {allOrigin}}, allOrigin, true},
		"the other one is at the target":     {[][]byte{{allOrigin, second}, {allOrigin}, {allOrigin}}, allOrigin, true},
		"the other one is not at the target": {[][]byte{{allOrigin}, {allOrigin, second}, {allOrigin, second}}, allOrigin, false},
		"the asked one is not at C":          {[][]byte{{allOrigin, second}, {allOrigin, second}, {allOrigin}}, second, false},
	} {
		r := newRig(t)
		r.ofAllOrigin(c.has...)
		r.req.Form1.Predecessors[0].Volume = uid(c.asked)
		got, err := r.look()
		if (err == nil) != c.right || err != nil && !errors.Is(err, ErrInventory) {
			t.Errorf("%s: %v", name, err)
		}
		if c.right && len(got.Roles) != 3+3*len(c.has[0]) { // etcd, view, workload, and each volume whole
			t.Errorf("%s: %v", name, got.Roles)
		}
	}
}

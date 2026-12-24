package collateral

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Attacks of the review of mb5-collateral (REVIEW-mb5-local.md, third part).

// calls is host, and remembers which guest was named.
type calls struct {
	host
	names []string
}

func (c *calls) Stop(ctx context.Context, call fencebroker.Call) error {
	c.names = append(c.names, call.Target.Name)
	return c.host.Stop(ctx, call)
}

// broker is a new broker process over the store, with a plan that names all of want.
func (r *rig) broker(store fencebroker.Store, h *calls) *fencebroker.Broker {
	r.t.Helper()
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: store, Executor: h, Collateral: r.source, Authorizer: h, Clock: clock{},
		Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
			Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: want()}}}}})
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

func (r *rig) request() []byte {
	r.t.Helper()
	raw, err := codec.EncodeRequest(r.req)
	if err != nil {
		r.t.Fatal(err)
	}
	return raw
}

func (r *rig) store() *fencebroker.MemStore {
	r.t.Helper()
	s := fencebroker.NewMemStore()
	if err := s.Put(fencebroker.AllowlistPath, r.raw); err != nil {
		r.t.Fatal(err)
	}
	return s
}

// forgotten writes an inventory with one etcd member more than the plan names.
func (r *rig) forgotten() {
	id := `"etcd_members":["` + text(uid(etcd)) + `"`
	r.put(r.inventory, strings.Replace(r.document(), id, id+`,"`+text(uid(etcd+1))+`"`, 1))
}

// Finding C1: a broker that is killed between the request's record and its first
// state has done nothing yet. The next one, whenever it comes, looks at the inventory
// again and stops nothing if the guest hosts more by then or the inventory is gone.
func TestAResumedRequestIsLookedAtAgain(t *testing.T) {
	t.Parallel()
	for name, later := range map[string]func(*rig){
		"the guest hosts more": (*rig).forgotten,
		"no inventory":         func(r *rig) { r.source.inventory += ".not" },
	} {
		r, h := newRig(t), &calls{}
		s := r.store()
		s.CrashAfter(1) // request.bin lands, the state does not
		if _, err := r.broker(s, h).Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCrashed) || h.stops != 0 {
			t.Fatalf("%s: %v, %d stops", name, err, h.stops)
		}
		s.Restart()
		later(r)
		if _, err := r.broker(s, h).Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || h.stops != 0 {
			t.Errorf("%s: %v, %d stops", name, err, h.stops)
		}
	}
}

// The control: before the request is stored the same change stops nothing.
func TestAnInventoryThatGrewRefusesANewRequest(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	r.forgotten()
	if _, err := r.broker(r.store(), h).Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || h.stops != 0 {
		t.Errorf("%v, %d stops", err, h.stops)
	}
}

// Finding C2: the audit record of the stop names the inventory, the cluster file and
// the person that allowed it.
func TestTheRecordOfAStopNamesTheInventory(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	b := r.broker(r.store(), h)
	if res, err := b.Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed {
		t.Fatalf("%+v %v", res, err)
	}
	audits, err := b.Audit()
	if err != nil {
		t.Fatal(err)
	}
	want := "inventory=" + digest([]byte(r.document())) + " cluster=" + digest([]byte(clusterFile())) + " by=tester authorization="
	i := slices.IndexFunc(audits, func(a fencebroker.AuditRecord) bool { return a.Event == fencebroker.EventStopSignalled })
	if i < 0 || !strings.HasPrefix(audits[i].Detail, want) {
		t.Errorf("%+v", audits)
	}
}

// second enrols hfs-test1 too and adds its entry, changed.
func (r *rig) second(change func(string) string) {
	r.enrol(r.target, enrolled(1))
	r.put(r.inventory, r.documentOf(entry(0), change(entry(1))))
}

// Finding C3: one identity in two guests is a contradiction, for example a guest that
// was looked at twice under two names. So is a guest that is not complete or not said.
func TestTwoGuestsMayNotClaimTheSame(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ old, now, says string }{
		"right":                          {"", "", ""},
		"the same incarnation":           {text(uid(incarnation + 1)), text(uid(incarnation)), "hfs-test0 and hfs-test1 both have incarnation"},
		"the same launch":                {text(uid(launch + 1)), text(uid(launch)), "hfs-test0 and hfs-test1 both have launch"},
		"the same etcd member":           {text(uid(etcd + 1)), text(uid(etcd)), "hfs-test0 and hfs-test1 both have etcd member"},
		"the same view":                  {text(uid(view + 1)), text(uid(view)), "hfs-test0 and hfs-test1 both have mount"},
		"the same workload":              {text(uid(work + 1)), text(uid(work)), "hfs-test0 and hfs-test1 both have workload"},
		"the same node":                  {text(uid(node + 1)), text(uid(node)), "hfs-test1 is enrolled with another node"},
		"the same guest under two names": {entry(1), strings.Replace(entry(0), "hfs-test0", "hfs-test1", 1), "hfs-test1 is enrolled with another node"},
		"the other one is not complete":  {"true", "false", "hfs-test1 is not stated to be complete"},
		"the other one loaded another":   {digest([]byte(clusterFile())), strings.Repeat("0", 64), "hfs-test1 has, or its daemons loaded"},
		"a guest that is not enrolled":   {"hfs-test1", "hfs-test2", `"hfs-test2" is not enrolled`},
	} {
		r := newRig(t)
		r.second(func(g string) string { return strings.ReplaceAll(g, c.old, c.now) })
		if c.old == "" {
			r.second(func(g string) string { return g })
		}
		got, err := r.look()
		if c.says == "" {
			if err != nil || !slices.Equal(got.Roles, want()) {
				t.Errorf("%s: %v %v", name, got, err)
			}
			continue
		}
		if !errors.Is(err, ErrInventory) || !strings.Contains(err.Error(), c.says) || got.Roles != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	r := newRig(t)
	r.enrol(r.target, enrolled(1))
	r.put(r.inventory, r.document())
	if got, err := r.look(); !errors.Is(err, ErrInventory) || !strings.Contains(err.Error(), "hfs-test1 is enrolled and not in it") {
		t.Errorf("a guest that is not said: %v %v", got, err)
	}
}

// Finding C4: a volume that a daemon serves by its own configuration has a place now,
// and the plan has to name it. Two guests may both have it only if it is a volume of
// the cluster file.
func TestAnOwnVolumeStopsNothingUnplanned(t *testing.T) {
	t.Parallel()
	own := func(id byte) func(string) string {
		return func(g string) string {
			return strings.Replace(g, `"own_volumes":[]`, `"own_volumes":["`+text(uid(id))+`"]`, 1)
		}
	}
	r, h := newRig(t), &calls{}
	r.put(r.inventory, r.documentOf(own(0x03)(entry(0))))
	if _, err := r.broker(r.store(), h).Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || h.stops != 0 {
		t.Errorf("not in the plan: %v, %d stops", err, h.stops)
	}
	for id, ok := range map[byte]bool{0x03: false, volume1: true} {
		r := newRig(t)
		r.enrol(r.target, enrolled(1))
		r.put(r.inventory, r.documentOf(own(id)(entry(0)), own(id)(entry(1))))
		if _, err := r.look(); ok != (err == nil) {
			t.Errorf("volume %x in two guests: %v", id, err)
		}
	}
}

// Whatever the inventory says about names, only the guest of the request is
// stopped: the source gives roles, never a target.
func TestNoInventoryChoosesTheGuest(t *testing.T) {
	t.Parallel()
	q := func(b byte) string { return text(uid(b)) }
	for name, c := range map[string]struct {
		change func(*rig)
		ok     bool
	}{
		"right": {func(*rig) {}, true},
		"names exchanged": {func(r *rig) {
			r.second(func(g string) string {
				return strings.NewReplacer(q(node), q(node+1), q(incarnation), q(incarnation+1), q(launch), q(launch+1)).Replace(g)
			})
			doc := string(must(r.source.read(r.inventory)))
			r.put(r.inventory, strings.NewReplacer("hfs-test0", "hfs-test1", "hfs-test1", "hfs-test0").Replace(doc))
		}, false},
		"the target under another name": {func(r *rig) { r.put(r.inventory, strings.Replace(r.document(), "hfs-test0", "hfs-test1", 1)) }, false},
		"Rocky":                         {func(r *rig) { r.put(r.inventory, strings.Replace(r.document(), "hfs-test0", "rocky", 1)) }, false},
		"another spelling":              {func(r *rig) { r.put(r.inventory, strings.Replace(r.document(), "hfs-test0", "HFS-TEST0", 1)) }, false},
		"complete said twice": {func(r *rig) {
			r.put(r.inventory, strings.Replace(r.document(), `"complete":true`, `"complete":true,"\u0063omplete":true`, 1))
		}, false},
		"node in capitals": {func(r *rig) {
			r.req.Target.Launch.Node, r.target.Node = uid(0xab), uid(0xab)
			r.put(r.inventory, strings.Replace(r.document(), q(node), strings.ToUpper(q(0xab)), 1))
		}, false},
	} {
		r, h := newRig(t), &calls{}
		c.change(r)
		_, err := r.broker(r.store(), h).Submit(t.Context(), r.request())
		if c.ok != (err == nil) || c.ok != slices.Equal(h.names, []string{"hfs-test0"}) || !c.ok && h.names != nil {
			t.Errorf("%s: %v, stopped %q", name, err, h.names)
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// corrected is a host on which the first stop gets lost. Meanwhile a person sees that
// the view belongs to the other guest and corrects the inventory. The guest goes down
// a little later.
type corrected struct {
	calls
	correct func()
	seen    int
	exitAt  int
}

func (c *corrected) Stop(ctx context.Context, call fencebroker.Call) error {
	c.correct()
	return errors.Join(c.calls.Stop(ctx, call), errors.New("reply lost"))
}

func (c *corrected) Observe(ctx context.Context, call fencebroker.Call) (fencebroker.Observation, error) {
	o, err := c.calls.Observe(ctx, call)
	c.seen++
	o.Exited = c.seen >= c.exitAt
	return o, err
}

// Finding D2, closed: no proof is signed for a view that a look placed elsewhere, where
// its clients go on, whether or not there was a look since the stop. The guest is down
// and stays revoked, and a request with the right view gets its proof.
func TestNoProofForAViewThatALookPlacedElsewhere(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ exitAt, refusals int }{"looked at and refused": {2, 3}, "not looked at since the stop": {1, 2}} {
		r := newRig(t)
		r.second(func(g string) string { return g })
		h := &corrected{exitAt: c.exitAt}
		h.correct = func() { // exchange the views of the two guests
			doc := string(must(r.source.read(r.inventory)))
			r.put(r.inventory, strings.NewReplacer(text(uid(view)), text(uid(view+1)), text(uid(view+1)), text(uid(view))).Replace(doc))
		}
		s, at := r.store(), &later{}
		b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: h, Collateral: r.source, Authorizer: h, Clock: at,
			Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
				Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: want()}}}}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := submitTwice(t, b, at, r.request())
		if err != nil || res.Outcome != fencebroker.Unknown || res.Attestation != nil || h.stops != 1 {
			t.Errorf("%s: %v %v, %d stops", name, res.Outcome, err, h.stops)
			continue
		}
		if _, err := r.look(); !errors.Is(err, ErrInventory) || !strings.Contains(err.Error(), "is not in this guest") {
			t.Fatalf("%s: the inventory still allows it: %v", name, err)
		}
		audits, err := b.Audit()
		if err != nil {
			t.Fatal(err)
		}
		refusals := 0
		for _, a := range audits {
			if a.Event == fencebroker.EventRefused {
				refusals++
			}
		}
		if refusals != c.refusals {
			t.Errorf("%s: %d refusals", name, refusals)
		}
		if names, err := s.List("attest/"); err != nil || len(names) != 0 {
			t.Errorf("%s: a proof was stored: %v %v", name, names, err)
		}
		// Another plan and request, with the view that is there. The guest is down already.
		r.req.Views, r.req.Nonce = []record.UUID{uid(view + 1)}, record.Hash{0x77}
		roles := append(want(), fencebroker.Role{Kind: fencebroker.RoleMount, Subject: uid(view + 1)})
		if b, err = fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: h, Collateral: r.source, Authorizer: h, Clock: at,
			Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
				Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: roles}}}}}); err != nil {
			t.Fatal(err)
		}
		h.correct = func() {}
		if res, err = b.Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed {
			t.Errorf("%s: the right request: %v %v", name, res.Outcome, err)
			continue
		}
		v, err := codec.NewVerifier(codec.Pins{Form: codec.Form1, Run: uid(run), Recovery: uid(recovery), PlanSHA256: record.Hash{9},
			AllowlistSHA256: sha256.Sum256(r.raw), Allowlist: r.raw}, b, b)
		if err != nil {
			t.Fatal(err)
		}
		for id, right := range map[record.UUID]bool{uid(view): false, uid(view + 1): true} {
			err := v.Verify(fence.Attestation{Ref: res.Ref, Launch: record.Launch{Node: uid(node), Incarnation: uid(incarnation)}, Views: []record.UUID{id}})
			if (err == nil) != right {
				t.Errorf("%s: view %v: %v", name, id, err)
			}
		}
	}
}

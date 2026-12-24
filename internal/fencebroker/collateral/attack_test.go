package collateral

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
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
	if err := s.Put(fencebroker.AllowlistPath, r.allow); err != nil {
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
// state looks at the inventory once and never again. The next one, whenever it
// comes, starts a fresh 120 s and stops the guest, also if the guest hosts more by
// then or the inventory is gone. Nothing was signalled before, so it could look
// again. When this fails the gap is closed: turn it round.
func TestKnownGapAResumedRequestStopsWithoutAnotherLook(t *testing.T) {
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
		if _, err := r.source.Roles(t.Context(), r.target, r.req); name == "no inventory" && err == nil {
			t.Fatal("the inventory is still there")
		}
		res, err := r.broker(s, h).Submit(t.Context(), r.request())
		if err != nil || res.Outcome != fencebroker.Completed || h.stops != 1 {
			t.Errorf("%s: %+v %v, %d stops: the gap is closed", name, res, err, h.stops)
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

// Finding C2: a completed stop leaves no trace of the inventory that allowed it, so
// a wrong statement cannot be found, or blamed on anything, afterwards.
func TestKnownGapNoRecordNamesTheInventory(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	s := r.store()
	if res, err := r.broker(s, h).Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed {
		t.Fatalf("%+v %v", res, err)
	}
	names, err := s.List("")
	if err != nil || len(names) < 5 {
		t.Fatalf("%q %v", names, err)
	}
	sum := sha256.Sum256([]byte(r.document()))
	short := hex.EncodeToString(sum[:4])
	for _, name := range names {
		b, err := s.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), string(sum[:4])) || strings.Contains(string(b), short) {
			t.Errorf("%s names it: the gap is closed", name)
		}
	}
}

// second is the entry of hfs-test1, with what a careful person would write.
func (r *rig) second(change func(string) string) {
	doc := r.document()
	_, g, _ := strings.Cut(doc, `"guests":[`)
	g = strings.TrimSuffix(g, "]}")
	r.put(r.inventory, strings.Replace(doc, g, g+","+change(strings.Replace(g, "hfs-test0", "hfs-test1", 1)), 1))
}

// Finding C3: one etcd member, view, node and launch in two guests is a
// contradiction, for example a guest that was looked at twice under two names. It is
// not noticed, and the other guest's entry may also say that it is not complete.
func TestKnownGapTwoGuestsMayClaimTheSame(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(string) string{
		"the same guest under two names": func(g string) string { return g },
		"the other one is not complete":  func(g string) string { return strings.Replace(g, "true", "false", 1) },
	} {
		r := newRig(t)
		r.second(change)
		if got, err := r.source.Roles(t.Context(), r.target, r.req); err != nil || !slices.Equal(got, want()) {
			t.Errorf("%s: %v %v: the gap is closed", name, got, err)
		}
	}
}

// Finding C4: a volume that the daemon serves by its own configuration (volume_id
// with nfs-serve) is in no cluster file. The document has no place to say so; only
// "complete": false is honest then.
func TestAVolumeOutsideTheClusterFileCannotBeSaid(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.put(r.inventory, strings.Replace(r.document(), `"complete"`, `"volumes":["`+text(uid(0x03))+`"],"complete"`, 1))
	if got, err := r.source.Roles(t.Context(), r.target, r.req); !errors.Is(err, ErrInventory) || got != nil {
		t.Errorf("%v %v", got, err)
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

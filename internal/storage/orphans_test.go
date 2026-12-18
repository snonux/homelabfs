package storage

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestOrphansAndPinsIndex (S4a A4): the orphan set (allocated, Nlink 0,
// not retired) pages in ID order with the sum of orphan sizes; a reclaim
// leaves it; Pin finds one pin by ID and PinsOf lists an object's pins,
// active and released, without an export. VerifyIndex recounts both.
func TestOrphansAndPinsIndex(t *testing.T) {
	f := fixtureFor(t, "simulator")
	var ids []fsapi.ObjectID
	for i := range 70 {
		id := objectID(uint64(200 + i))
		ids = append(ids, id)
		f.apply(f.create(fmt.Sprintf("o%03d", i), fsapi.Regular, id))
		f.apply(f.write(id, 0, make([]byte, i+1)))
		f.apply(f.unlink(fmt.Sprintf("o%03d", i)))
	}
	f.apply(f.create("kept", fsapi.Regular, objectID(999)))
	f.apply(f.pin(ids[3], uuid(5001)))
	f.apply(f.pin(ids[3], uuid(5000)))
	f.apply(f.release(uuid(5001)))
	var all []fsapi.ObjectID
	var after fsapi.ObjectID
	for {
		page, bytes, err := f.store.Orphans(t.Context(), after, 64)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Bytes{}).Add(70 * 71 / 2); bytes != want {
			t.Fatalf("orphan bytes %v, want %v", bytes, want)
		}
		all = append(all, page...)
		if len(page) < 64 {
			break
		}
		after = page[len(page)-1]
	}
	if len(all) != 70 {
		t.Fatalf("%d orphans, want 70", len(all))
	}
	for i := 1; i < len(all); i++ {
		if lessID(all[i-1], all[i]) >= 0 {
			t.Fatal("orphans not in ID order")
		}
	}
	pins, err := f.store.PinsOf(t.Context(), ids[3])
	if err != nil || len(pins) != 2 || pins[0].ID != uuid(5000) || !pins[0].Active || pins[1].Active {
		t.Fatalf("pins of the object: %+v %v", pins, err)
	}
	if p, ok, err := f.store.Pin(t.Context(), uuid(5001)); err != nil || !ok || p.Active || p.Object != ids[3] {
		t.Fatalf("released pin by ID: %+v %t %v", p, ok, err)
	}
	if _, ok, _ := f.store.Pin(t.Context(), uuid(5002)); ok {
		t.Fatal("an unknown pin was found")
	}
	reclaim := f.op(Reclaim, ids[5])
	o := f.store.objects[ids[5]]
	reclaim.ExpectedRevision, reclaim.ExpectedLedgerRevision = o.Attr.Revision, o.LedgerRevision
	f.apply(reclaim)
	page, bytes, err := f.store.Orphans(t.Context(), fsapi.ObjectID{}, 1024)
	if err != nil || len(page) != 69 || bytes != (Bytes{}).Add(70*71/2-6) {
		t.Fatalf("after a reclaim: %d orphans, %v bytes, %v", len(page), bytes, err)
	}
	if _, err = f.store.VerifyIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.store.Orphans(t.Context(), fsapi.ObjectID{}, 0); err == nil {
		t.Fatal("limit 0 accepted")
	}
}

package nfsfront

import (
	"net/netip"
	"testing"
)

// A reply cached under one serving epoch must never answer a retry under
// another: after a revocation the client retries under the new epoch, and
// the old reply (or an old call still in progress) does not hold there
// (755 review). The epoch is part of the duplicate cache key.
func TestDuplicateCacheKeyedByEpoch(t *testing.T) {
	d := newDRC(8)
	addr := netip.MustParseAddr("192.0.2.7")
	c := &call{xid: 42, prog: progNFS, vers: versNFS, proc: procCreate}
	args := []byte("create a")

	e, dup := d.begin(newDRCKey(addr, 1, c, args))
	if dup {
		t.Fatal("first call under epoch 1 reported as a duplicate")
	}
	d.finish(e, []byte("reply under epoch 1"))

	if _, dup := d.begin(newDRCKey(addr, 1, c, args)); !dup {
		t.Fatal("retry under the same epoch must get the cached reply")
	}
	e2, dup := d.begin(newDRCKey(addr, 2, c, args))
	if dup {
		t.Fatal("retry under epoch 2 got the reply cached under epoch 1")
	}
	d.finish(e2, []byte("reply under epoch 2"))

	// An entry still in progress under epoch 3 must not hold a retry under 4.
	if _, dup := d.begin(newDRCKey(addr, 3, c, args)); dup {
		t.Fatal("first call under epoch 3 reported as a duplicate")
	}
	if _, dup := d.begin(newDRCKey(addr, 4, c, args)); dup {
		t.Fatal("retry under epoch 4 waited on a call of epoch 3")
	}
}

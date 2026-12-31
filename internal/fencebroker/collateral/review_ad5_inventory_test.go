package collateral

// Attacks of the review of the commands that write the inventory (docs/reviews/REVIEW-mb5-inventory.md, "The commands that write it").

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Finding 5: what one guest alone gets wrong is refused there, as nobody can ask the guest any more when the host finds it.
func TestReviewInventoryASlipIsFoundInTheGuest(t *testing.T) {
	t.Parallel()
	s := Statement{StatedBy: "tester", VM: text(uid(vm)), Guest: Guest{Node: text(uid(node)), Incarnation: text(uid(incarnation)), Launch: text(uid(launch)), Mounts: []string{text(uid(view)), text(uid(view))}, Complete: true}}
	if _, err := s.Encode(); !errors.Is(err, ErrStatement) || !strings.Contains(err.Error(), "twice") {
		t.Fatal(err)
	}
	s.Guest.Mounts = s.Guest.Mounts[:1]
	if _, err := s.Encode(); err != nil {
		t.Fatal(err)
	}
}

// Finding 6: the statement of an earlier launch of a guest that is not to be stopped goes through. Only the guest to be stopped is compared
// with the request.
func TestReviewInventoryShowsAnOldStatementOfAnotherGuest(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.ofAllOrigin(everywhere(allOrigin, second)...)
	compose := func(old int) {
		t.Helper()
		var all [][]byte
		for n := range 3 {
			all = append(all, said(t, byte(n), func(s *Statement) {
				if n == old {
					s.Guest.Launch = text(uid(0xe0))
				}
			}))
		}
		raw, err := Compose(uid(run), r.raw, []byte(emptied()), all...)
		if err != nil {
			t.Fatal(err)
		}
		r.put(r.inventory, string(raw))
	}
	compose(1)
	if _, err := r.look(); err != nil {
		t.Errorf("an old statement of another guest: cured? %v", err)
	}
	compose(0)
	if _, err := r.look(); err == nil || !strings.Contains(err.Error(), "looked at in another launch") {
		t.Errorf("an old statement of the guest to be stopped: %v", err)
	}
}

// Nothing that a statement says is lost on its way into the document, and each field that is taken out of one refuses.
func TestReviewInventoryNothingIsLostBetween(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.ofAllOrigin(everywhere(allOrigin, second)...)
	statements := [][]byte{said(t, 0, nil), said(t, 1, nil), said(t, 2, nil)}
	raw, err := Compose(uid(run), r.raw, []byte(emptied()), statements...)
	if err != nil {
		t.Fatal(err)
	}
	var v Inventory
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for n, one := range statements {
		s, err := DecodeStatement(one)
		if err != nil {
			t.Fatal(err)
		}
		if g := v.Guests[n]; !slices.Equal(g.claims(), s.Guest.claims()) || g.ClusterSHA256 != s.Guest.ClusterSHA256 || g.LoadedClusterSHA256 != s.Guest.LoadedClusterSHA256 {
			t.Errorf("guest %d: %+v of %+v", n, g, s.Guest)
		}
	}
	for _, field := range []string{"vm", "own_volumes", "all_origin_volumes", "etcd_members", "mounts", "workloads", "loaded_cluster_sha256", "cluster_sha256", "launch", "incarnation"} {
		for what, now := range map[string]string{"gone": "", "another case": `"` + strings.ToUpper(field) + `": `} {
			bad := bytes.Replace(statements[0], []byte(`"`+field+`": `), []byte(`"x": `), 1)
			if now != "" {
				bad = bytes.Replace(statements[0], []byte(`"`+field+`": `), []byte(now), 1)
			}
			if bytes.Equal(bad, statements[0]) {
				t.Fatalf("no %s", field)
			}
			if _, err := Compose(uid(run), r.raw, []byte(emptied()), bad, statements[1], statements[2]); err == nil {
				t.Errorf("%s %s is taken", field, what)
			}
		}
	}
}

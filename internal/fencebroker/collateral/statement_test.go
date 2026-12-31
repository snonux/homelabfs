package collateral

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
)

// said is what fence-statement prints in guest hfs-test<n> of an all-origin cluster.
func said(t *testing.T, n byte, change func(*Statement)) []byte {
	t.Helper()
	sum := digest([]byte(emptied()))
	s := Statement{StatedBy: "tester", VM: text(uid(vm + n)), Guest: Guest{Node: text(uid(node + n)), Incarnation: text(uid(incarnation + n)), Launch: text(uid(launch + n)), ClusterSHA256: sum, LoadedClusterSHA256: sum,
		AllOriginVolumes: []string{text(uid(second)), text(uid(allOrigin))}, Complete: true}}
	if n == 0 {
		s.Guest.EtcdMembers, s.Guest.Mounts, s.Guest.Workloads = []string{text(uid(etcd))}, []string{text(uid(view))}, []string{text(uid(work))}
	}
	if change != nil {
		change(&s)
	}
	raw, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The document that Compose makes is one that the source takes, for the stop of each guest. The order of the statements does not matter.
func TestStatementsMakeAnInventory(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.ofAllOrigin(everywhere(allOrigin, second)...)
	raw, err := Compose(uid(run), r.raw, []byte(emptied()), said(t, 2, nil), said(t, 0, nil), said(t, 1, nil))
	if err != nil {
		t.Fatal(err)
	}
	r.put(r.inventory, string(raw))
	for n, roles := range []int{9, 6, 6} {
		r.target, r.req.Target.VM = enrolled(byte(n)), uid(vm+byte(n))
		r.req.Target.Launch.Node, r.req.Target.Launch.Incarnation, r.req.Target.Launch.Launch = uid(node+byte(n)), uid(incarnation+byte(n)), uid(launch+byte(n))
		if n > 0 {
			r.req.Views = nil
		}
		if got, err := r.look(); err != nil || len(got.Roles) != roles || !strings.HasSuffix(got.Evidence, " by=tester") {
			t.Errorf("guest %d: %v %v", n, got, err)
		}
	}
	again, err := Compose(uid(run), r.raw, []byte(emptied()), said(t, 0, nil), said(t, 1, nil), said(t, 2, nil))
	if err != nil || !bytes.Equal(raw, again) {
		t.Errorf("another order, other bytes: %v", err)
	}
}

func TestStatementsThatMakeNoInventory(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.ofAllOrigin(everywhere(allOrigin)...)
	three := func(at byte, change func(*Statement)) (out [][]byte) {
		for n := range byte(3) {
			if n == at {
				out = append(out, said(t, n, change))
			} else {
				out = append(out, said(t, n, nil))
			}
		}
		return out
	}
	edit := func(old, now string) [][]byte {
		all := three(9, nil)
		if bytes.Count(all[1], []byte(old)) != 1 {
			t.Fatalf("%q in\n%s", old, all[1])
		}
		all[1] = bytes.Replace(all[1], []byte(old), []byte(now), 1)
		return all
	}
	for name, c := range map[string]struct {
		says string
		all  [][]byte
		by   error
	}{
		"none":                      {"no guest said anything", nil, ErrStatement},
		"a guest is missing":        {"hfs-test2 is enrolled and not in it", three(9, nil)[:2], ErrInventory},
		"a guest twice":             {"hfs-test0 is in it twice", append(three(9, nil), said(t, 0, nil)), ErrInventory},
		"a VM that is not enrolled": {"which is not enrolled", three(1, func(s *Statement) { s.VM = text(uid(0xee)) }), ErrStatement},
		"another node":              {"enrolled with another node", three(1, func(s *Statement) { s.Guest.Node = text(uid(0xee)) }), ErrInventory},
		"two persons":               {"one person answers for all", three(1, func(s *Statement) { s.StatedBy = "other" }), ErrStatement},
		"a volume is missing":       {"which was not seen in hfs-test1", three(1, func(s *Statement) { s.Guest.AllOriginVolumes = s.Guest.AllOriginVolumes[:1] }), ErrInventory},
		"another cluster file":      {"another cluster file", three(1, func(s *Statement) { s.Guest.ClusterSHA256 = strings.Repeat("0", 64) }), ErrInventory},
		"another one was loaded":    {"another cluster file", three(1, func(s *Statement) { s.Guest.LoadedClusterSHA256 = strings.Repeat("0", 64) }), ErrInventory},
		"one view in two guests":    {"both have mount", three(1, func(s *Statement) { s.Guest.Mounts = []string{text(uid(view))} }), ErrInventory},
		"another schema":            {"schema", edit("fence-statement/1", "fence-statement/2"), ErrStatement},
		"an inventory":              {"unknown or duplicate", [][]byte{[]byte(r.document())}, ErrStatement},
		"not complete":              {"nobody says", edit(`"complete": true`, `"complete": false`), ErrStatement},
		"it names the guest":        {"which only the host does", edit(`"name": ""`, `"name": "hfs-test1"`), ErrStatement},
		"an identity that is none":  {"is no identity", edit(text(uid(launch+1)), "x"), ErrStatement},
		"a VM that is none":         {"is no identity", edit(text(uid(vm+1)), text(uid(0))), ErrStatement},
		"nobody":                    {"names no person", edit(`"tester"`, `"The Tester"`), ErrStatement},
		"a word behind it":          {"trailing", [][]byte{append(said(t, 0, nil), "{}"...)}, ErrStatement},
		"too large":                 {"oversized", [][]byte{append(said(t, 0, nil), bytes.Repeat([]byte(" "), maxInventory)...)}, ErrStatement},
	} {
		if raw, err := Compose(uid(run), r.raw, []byte(emptied()), c.all...); !errors.Is(err, c.by) || !strings.Contains(err.Error(), c.says) || raw != nil {
			t.Errorf("%s: %v\n%s", name, err, raw)
		}
	}
	good := three(9, nil)
	if _, err := Compose(uid(0), r.raw, []byte(emptied()), good...); !errors.Is(err, ErrStatement) {
		t.Error("no run:", err)
	}
	if _, err := Compose(uid(run), r.raw[1:], []byte(emptied()), good...); !errors.Is(err, ErrStatement) {
		t.Error("no allowlist:", err)
	}
	if _, err := Compose(uid(run), r.raw, []byte(clusterFile()), good...); !errors.Is(err, ErrInventory) {
		t.Error("the broker has another cluster file:", err)
	}
	if _, err := (Statement{StatedBy: "tester", Guest: Guest{Complete: true}}).Encode(); !errors.Is(err, ErrStatement) {
		t.Error("a statement of no guest:", err)
	}
	sum := sha256.Sum256(r.raw)
	if raw, err := Compose(uid(run), r.raw, []byte(emptied()), good...); err != nil || !slices.ContainsFunc(strings.Split(string(raw), "\n"), func(l string) bool { return strings.Contains(l, hex.EncodeToString(sum[:])) }) {
		t.Error("the control:", err)
	}
}

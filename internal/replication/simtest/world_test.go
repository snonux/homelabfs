package simtest

import (
	"testing"
)

// TestRotationPlacesRoles: rotation k puts A on machine k and cycles B and C
// over the other replica machines; D and E stay put, the replica set is the
// same three machines, and a non-permutation is refused (SN02).
func TestRotationPlacesRoles(t *testing.T) {
	t.Parallel()
	var replicas [Rotations]string
	for k := range Rotations {
		w := NewRotated(t, 3, Rotate(k))
		want := Rotation{k, (k + 1) % 3, (k + 2) % 3, 3, 4}
		if w.Rotation != want {
			t.Fatalf("rotation %d: %v, want %v", k, w.Rotation, want)
		}
		for r := range nodeCount {
			if w.Launch(r) != w.host.Launch(want[r]) {
				t.Fatalf("rotation %d: role %s not on machine %d", k, r, want[r])
			}
		}
		if w.Authority.Sequencer != w.host.Launch(k) || w.Authority.OwnerPartner != w.host.Launch((k+1)%3) {
			t.Fatalf("rotation %d: authority roles %+v", k, w.Authority)
		}
		replicas[k] = string(w.Authority.Volumes[0].Replicas[0][:]) + string(w.Authority.Volumes[0].Replicas[2][:])
	}
	if replicas[0] != replicas[1] || replicas[1] != replicas[2] {
		t.Fatal("rotations changed the replica set")
	}
	for _, bad := range []Rotation{{0, 0, 2, 3, 4}, {0, 1, 2, 3, 5}, {-1, 1, 2, 3, 4}} {
		if validRotation(bad) {
			t.Fatalf("rotation %v accepted", bad)
		}
	}
}

// TestClosuresShareHostMachines: three closures on one host have their own
// volume, closure and A, share the machines and the bus, and keep their
// faults to themselves. One machine crash hits every closure; a restart
// re-arms the role that machine plays in each.
func TestClosuresShareHostMachines(t *testing.T) {
	t.Parallel()
	h := NewHost(t, 5)
	ws := [Rotations]*World{h.Closure(Rotate(0)), h.Closure(Rotate(1)), h.Closure(Rotate(2))}
	for i := range ws {
		for j := i + 1; j < len(ws); j++ {
			if ws[i].volume == ws[j].volume || ws[i].Authority.Closure == ws[j].Authority.Closure || ws[i].Launch(NodeA) == ws[j].Launch(NodeA) {
				t.Fatalf("closures %d and %d share a volume, closure or A", i, j)
			}
		}
	}
	// A hold in closure 0 parks only closure 0's traffic.
	ws[0].Bus.Fault(hold(all))
	c0 := ws[0].Submit(NodeD, "c0", write("f", 0, "00"))
	c1 := ws[1].Submit(NodeD, "c1", write("f", 0, "11"))
	ws[0].Run()
	if ws[1].History.Reply(c1) == nil || ws[0].History.Reply(c0) != nil || len(ws[0].Bus.Held()) == 0 || len(ws[1].Bus.Held()) != 0 {
		t.Fatalf("faults leaked across closures: reply1 %v reply0 %v held %d/%d", ws[1].History.Reply(c1), ws[0].History.Reply(c0), len(ws[0].Bus.Held()), len(ws[1].Bus.Held()))
	}
	ws[0].Bus.ClearFaults()
	ws[0].Bus.Release(all)
	ws[1].Run()
	if ws[0].History.Reply(c0) == nil {
		t.Fatal("closure 0 did not complete after the release")
	}
	for _, w := range ws {
		w.History.Read("after")
		clean(t, w)
		linearizable(t, w)
	}
	// Machine 2 is C of closure 0, B of closure 1 and A of closure 2.
	oldB := ws[1].B
	old := ws[0].Launch(NodeC)
	ws[0].Crash(NodeC)
	if !ws[1].machines[NodeB].down || !ws[2].machines[NodeA].down {
		t.Fatal("machine crash did not reach every closure")
	}
	ws[0].Restart(NodeC)
	if ws[1].machines[NodeB].down || ws[1].Launch(NodeB) == old || ws[1].Launch(NodeB) != ws[0].Launch(NodeC) || ws[2].Launch(NodeA) != ws[0].Launch(NodeC) {
		t.Fatal("restart did not give every closure the new lifetime")
	}
	if ws[1].B == oldB || ws[1].B.RoleErr == nil {
		t.Fatalf("closure 1's B was not re-armed for the unnamed incarnation: %v", ws[1].B.RoleErr)
	}
}

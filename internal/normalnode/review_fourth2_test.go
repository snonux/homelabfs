package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Every authority that the codec takes, over up to five nodes: what the scopes of a formation and of a return say.
func TestReviewFourth2Scopes(t *testing.T) {
	ids := []record.UUID{id(2), id(3), id(4), id(5), id(6)}
	subset := func(mask int) (of []record.UUID) {
		for i, n := range ids {
			if mask&(1<<i) != 0 {
				of = append(of, n)
			}
		}
		return of
	}
	valid, form, back := 0, 0, 0
	for am := 1; am < 32; am++ {
		for rm := 1; rm < 32; rm++ {
			for a := range ids {
				for b := range ids {
					x := record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: subset(am),
						Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: subset(rm)}},
						Sequencer: record.Launch{Node: ids[a], Incarnation: id(30)}, OwnerPartner: record.Launch{Node: ids[b], Incarnation: id(31)}, FenceLineage: []record.Hash{{1}}}
					_, err := record.EncodeNormalAuthority(x)
					old := len(x.Admitted) == 3 && slices.Equal(x.Admitted, x.Volumes[0].Replicas)
					now := threeCopies(&x)
					if err != nil {
						if now && a != b {
							t.Errorf("the scope takes what the codec refuses: %+v", x)
						}
						continue
					}
					valid++
					want := old || len(x.Admitted) == 4 && len(x.Volumes[0].Replicas) == 3
					if now != want {
						t.Errorf("now %v, want %v: %+v", now, want, x)
					}
					if (now && len(x.Admitted) == 3) != old {
						t.Errorf("the return of three differs: %+v", x)
					}
					if now {
						form++
					}
					if old {
						back++
					}
				}
			}
		}
	}
	t.Logf("%d valid, %d form, %d return", valid, form, back)
}

// A duplicate copy or node is no authority.
func TestReviewFourth2Duplicates(t *testing.T) {
	base := func() record.NormalAuthority {
		all := []record.UUID{id(2), id(3), id(4), id(5)}
		return record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: all,
			Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: slices.Clone(all[:3])}},
			Sequencer: record.Launch{Node: id(2), Incarnation: id(30)}, OwnerPartner: record.Launch{Node: id(3), Incarnation: id(31)}, FenceLineage: []record.Hash{{1}}}
	}
	if _, err := record.EncodeNormalAuthority(base()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*record.NormalAuthority){
		"a copy twice": func(x *record.NormalAuthority) { x.Volumes[0].Replicas[2] = id(3) },
		"a node twice": func(x *record.NormalAuthority) { x.Admitted = []record.UUID{id(2), id(3), id(4), id(4)} },
	} {
		x := base()
		change(&x)
		if _, err := record.EncodeNormalAuthority(x); err == nil {
			t.Errorf("%s passes the codec; scope says %v", name, threeCopies(&x))
		}
	}
}

// Members of three under an authority of four, by every way in.
func TestReviewFourth2ManifestOfThree(t *testing.T) {
	a := record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: []record.UUID{id(2), id(3), id(4), id(5)},
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: []record.UUID{id(2), id(3), id(4)}}},
		Sequencer: record.Launch{Node: id(2), Incarnation: id(30)}, OwnerPartner: record.Launch{Node: id(3), Incarnation: id(31)}, FenceLineage: []record.Hash{{1}}}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	var atts []FormationAttestation
	for i, n := range a.Admitted {
		atts = append(atts, FormationAttestation{Cluster: a.Cluster, Closure: a.Closure, Authority: h, Member: record.Launch{Node: n, Incarnation: id(byte(30 + i))}})
	}
	whole, err := NewFormationManifest(id(90), a, atts)
	if err != nil {
		t.Fatal(err)
	}
	for name, of := range map[string][]FormationAttestation{
		"without D": atts[:3], "without C": {atts[0], atts[1], atts[3]}, "C twice": {atts[0], atts[1], atts[2], atts[2]}, "D twice": append(slices.Clone(atts), atts[3]),
	} {
		if _, err := NewFormationManifest(id(90), a, of); err == nil {
			t.Errorf("a manifest %s", name)
		}
	}
	mh, err := whole.Hash()
	if err != nil {
		t.Fatal(err)
	}
	var rs []FormationReceipt
	for _, m := range whole.Members {
		rs = append(rs, FormationReceipt{Formation: whole.Formation, Member: m, Manifest: mh})
	}
	if (FormationCommit{whole, rs}).complete() != nil {
		t.Fatal("whole")
	}
	if (FormationCommit{whole, rs[:3]}).complete() == nil || (FormationCommit{whole, append(slices.Clone(rs[:3]), rs[2])}).complete() == nil {
		t.Error("complete without D's receipt")
	}
}

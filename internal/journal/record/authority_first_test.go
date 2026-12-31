package record

import "testing"

// Each authority is one of the three, and what comes behind a restored one is a successor.
func TestTheKindOfAnAuthority(t *testing.T) {
	volume, generation := UUID{7}, UUID{8}
	restored := NormalAuthority{ManifestVersion: 1, RecoveryGeneration: generation,
		Volumes: []NormalVolume{{Volume: volume, Generation: generation, Configuration: RestoredConfiguration(volume, generation), Epoch: 4}}}
	kinds := func(a NormalAuthority) [3]bool { return [3]bool{FirstAuthority(a), RestoredAuthority(a), TakenOver(a)} }
	with := func(set func(a *NormalAuthority, v *NormalVolume)) NormalAuthority {
		a := restored
		a.Volumes = []NormalVolume{restored.Volumes[0]}
		set(&a, &a.Volumes[0])
		return a
	}
	first, second, third := [3]bool{true}, [3]bool{1: true}, [3]bool{2: true}
	for name, c := range map[string]struct {
		a    NormalAuthority
		want [3]bool
	}{
		"restored":                         {restored, second},
		"first":                            {with(func(_ *NormalAuthority, v *NormalVolume) { v.Epoch, v.Configuration = 1, UUID{9} }), first},
		"first, of a restored one's shape": {with(func(_ *NormalAuthority, v *NormalVolume) { v.Epoch = 1 }), first},
		"taken over from a restored one":   {with(func(_ *NormalAuthority, v *NormalVolume) { v.Epoch, v.Configuration = 5, UUID{9} }), third},
		"taken over from a first one": {with(func(a *NormalAuthority, v *NormalVolume) {
			v.Configuration, a.RecoveryGeneration = UUID{9}, UUID{10}
		}), third},
		"another volume":           {with(func(_ *NormalAuthority, v *NormalVolume) { v.Volume = UUID{11} }), third},
		"another generation":       {with(func(a *NormalAuthority, v *NormalVolume) { a.RecoveryGeneration, v.Generation = UUID{12}, UUID{12} }), third},
		"moved to another version": {with(func(a *NormalAuthority, _ *NormalVolume) { a.ManifestVersion = 2 }), third},
	} {
		if got := kinds(c.a); got != c.want {
			t.Errorf("%s: first, restored, taken over: %v", name, got)
		}
	}
	if !RestoredConfiguration(volume, generation).Valid() {
		t.Error("no UUID")
	}
}

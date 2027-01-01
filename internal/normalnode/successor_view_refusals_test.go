package normalnode

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// Task ad5, T7: what nextview refuses, and who holds the setting of all_origin_nameless_end.

// endedHistory is a world that ended after six slots with a checkpoint at the fourth.
func endedHistory(t *testing.T, seed uint64, edit ...func(*RoleConfig)) (w *lastWorld, disks []survey.Disk, k *baseline.Baseline) {
	t.Helper()
	w = newLastWorld(t, seed, edit...)
	w.more(4)
	w.mustPass(w.p)
	w.more(2)
	w.net.settle()
	whole := w.claimWorld.judge(4, 4).whole
	return w, w.surveyed(), &whole
}

// Each setting with the other key and with an authority that says nothing, before the first
// checkpoint and after it: the only histories that are repeated are those whose setting is
// known and is the key of this node.
func TestSuccessorViewNeedsTheSettingOfTheOldAuthority(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		w, disks, k := endedHistory(t, 900, edit...)
		on := w.namelessEnds()
		for what, from := range map[string]*baseline.Baseline{"before the first checkpoint": nil, "after it": k} {
			in := w.input(disks, from)
			built(t, in)
			in.NamelessEnd = !on
			if _, err := nextview.Build(t.Context(), in); !errors.Is(err, nextview.ErrSettingDiffers) || !strings.Contains(err.Error(), "all_origin_nameless_end") {
				t.Errorf("%s, with the other key: %v", what, err)
			}
			for _, runs := range []record.Hash{record.RunsManifest(), record.RunsNamelessManifest()} {
				in.NamelessEnd, in.Old.ManifestSHA256 = on, runs
				if _, err := nextview.Build(t.Context(), in); !errors.Is(err, nextview.ErrTransactions) {
					t.Errorf("%s, of an authority with transactions: %v", what, err)
				}
			}
		}
		silent, says := w.authority, func(b bool) *bool { return &b }
		silent.ManifestSHA256 = record.Hash{}
		other := silent
		other.ManifestSHA256 = record.Hash{7} // the digest of some other manifest
		for _, a := range []record.NormalAuthority{silent, other} {
			if err := nextview.CheckSetting(a, nil, on); !errors.Is(err, nextview.ErrSettingUnknown) {
				t.Errorf("nobody says it: %v", err)
			}
			if err := nextview.CheckSetting(a, says(on), on); err != nil {
				t.Errorf("the checkpoint alone says it: %v", err)
			}
			if err := nextview.CheckSetting(a, says(!on), on); !errors.Is(err, nextview.ErrSettingDiffers) {
				t.Errorf("the checkpoint alone says the other: %v", err)
			}
		}
		for _, key := range []bool{false, true} {
			if err := nextview.CheckSetting(w.authority, says(!on), key); !errors.Is(err, nextview.ErrSettingContradicts) {
				t.Errorf("the authority and its checkpoint say different things: %v", err)
			}
		}
		in := w.input(disks, nil)
		in.Old = silent
		hash, err := record.NormalAuthorityHash(silent)
		if err != nil {
			t.Fatal(err)
		}
		in.Survey.Authority = hash
		if _, err := nextview.Build(t.Context(), in); !errors.Is(err, nextview.ErrSettingUnknown) {
			t.Errorf("without a checkpoint, and the authority is silent: %v", err)
		}
	})
}

// The next authority has to say the same setting: the takeover after it needs it again.
func TestSuccessorViewIsForAnAuthorityThatKeepsTheSetting(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		w, disks, _ := endedHistory(t, 910, edit...)
		in := w.input(disks, nil)
		v, on := built(t, in), w.namelessEnds()
		for _, manifest := range []record.Hash{{}, record.SettingsManifest(!on)} {
			c := logicalview.Config{Authority: w.nextAuthority(on), Generation: id(94), Budget: viewBudget(t), Verifier: allowChecks{}, Limits: in.Limits, NamelessEnd: on}
			c.Authority.ManifestSHA256 = manifest
			if _, err := v.Succeed(t.Context(), c, nil); !errors.Is(err, fsapi.Stale) {
				t.Errorf("%x: %v", manifest[:3], err)
			}
		}
	})
}

// A history that is not whole, or not this one, gives no view.
func TestSuccessorViewRefusesAnotherHistory(t *testing.T) {
	w, disks, k := endedHistory(t, 920)
	_, _, foreign := endedHistory(t, 921)
	forgets := *k
	forgets.State.Identities = slices.Clone(k.State.Identities)[1:]
	elsewhere := *k
	elsewhere.Cut.Certificate.Sequence++
	for what, c := range map[string]struct {
		from *baseline.Baseline
		edit func(*nextview.Input)
	}{
		"no evidence of the frontier":           {nil, func(in *nextview.Input) { in.Survey.Frontier.Basis = 0 }},
		"a slot is missing":                     {nil, func(in *nextview.Input) { in.Survey.Grants = in.Survey.Grants[1:]; dropSerial(in, 3) }},
		"nobody has the bytes of a grant":       {nil, func(in *nextview.Input) { in.Grants = without{in.Grants, 3} }},
		"the bytes of another grant":            {nil, func(in *nextview.Input) { in.Grants = shifted{in.Grants, in} }},
		"other files before slot 1":             {nil, func(in *nextview.Input) { in.Empty.Image.Objects[0].Attr.Mode = 0o700 }},
		"both starts":                           {nil, func(in *nextview.Input) { in.Checkpoint = k }},
		"no start":                              {nil, func(in *nextview.Input) { in.Empty = nil }},
		"the slots begin behind slot 1":         {nil, func(in *nextview.Input) { in.Survey.Base = 4 }},
		"the slots begin behind the checkpoint": {k, func(in *nextview.Input) { in.Survey.Base = 5 }},
		"the slots begin before the checkpoint": {k, func(in *nextview.Input) { in.Survey.Base = 3 }},
		"a checkpoint of another volume":        {k, func(in *nextview.Input) { in.Checkpoint = foreign }},
		"a checkpoint that forgot an operation": {k, func(in *nextview.Input) { in.Checkpoint = &forgets }},
		"a checkpoint with another certificate": {k, func(in *nextview.Input) { in.Checkpoint = &elsewhere }},
		"no permanent ledger":                   {nil, func(in *nextview.Input) { in.Limits.Ledger = 0 }},
		"nobody to verify the start":            {nil, func(in *nextview.Input) { in.Verifier = nil }},
		"the verifier refuses":                  {nil, func(in *nextview.Input) { in.Verifier = viewTrustNever{} }},
	} {
		t.Run(what, func(t *testing.T) {
			in := w.input(disks, c.from)
			built(t, in)
			c.edit(&in)
			if v, err := nextview.Build(t.Context(), in); err == nil || v != nil {
				t.Fatal("a view was built")
			} else {
				t.Log(err)
			}
		})
	}
}

func dropSerial(in *nextview.Input, serial uint64) {
	kept := in.Survey.Grants[:0:0]
	for _, g := range in.Survey.Grants {
		if g.Serial != serial {
			kept = append(kept, g)
		}
	}
	in.Survey.Grants = kept
}

type without struct {
	nextview.Grants
	serial uint64
}

func (g without) Grant(ref record.NormalRef) ([]byte, bool) {
	raw, ok := g.Grants.Grant(ref)
	if f, err := record.DecodeNormal(raw); err == nil && f.Payload.(record.NormalGrant).Slot.Serial == g.serial {
		return nil, false
	}
	return raw, ok
}

// shifted gives the bytes of the first grant for every one.
type shifted struct {
	nextview.Grants
	in *nextview.Input
}

func (g shifted) Grant(record.NormalRef) ([]byte, bool) {
	return g.Grants.Grant(g.in.Survey.Grants[0].Ref)
}

type viewTrustNever struct{}

func (viewTrustNever) Check(context.Context, logicalview.Check) error { return fsapi.Permission }

// A makes no view under an authority that says another setting than its key. So what the
// authority says is what A did.
func TestAHoldsItsKeyToTheAuthority(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		var set RoleConfig
		for _, e := range edit {
			e(&set)
		}
		for _, says := range []bool{set.NamelessEnd, !set.NamelessEnd} {
			w, _ := newCarrierWorldWith(t, 31930, false, func(_ int, rc *RoleConfig) {
				rc.Limits, rc.NamelessEnd = ledgerLimits(64), set.NamelessEnd
			})
			w.authority.ManifestSHA256 = record.SettingsManifest(says)
			err := w.nodes[roleA].r.Install(w.authority)
			if says == set.NamelessEnd && err != nil || says != set.NamelessEnd && !errors.Is(err, nextview.ErrSettingDiffers) {
				t.Errorf("the key is %v, and the authority says %v: %v", set.NamelessEnd, says, err)
			}
		}
	})
}

// No successor changes the setting or forgets it, whoever makes it. One of an authority that
// said nothing may begin to say it.
func TestASuccessorKeepsTheSetting(t *testing.T) {
	_, old, _, next := replaceable(t)
	files := &SuccessorFiles{local: old.Admitted[0]}
	states := []record.Hash{{}, record.SettingsManifest(false), record.SettingsManifest(true)}
	for i, before := range states {
		for j, after := range states {
			old.ManifestSHA256, next.ManifestSHA256 = before, after
			refused := i > 0 && i != j
			if err := successorWithAnotherB(old, next); errors.Is(err, ErrNoSuccessor) != refused {
				t.Errorf("another B, %d to %d: %v", i, j, err)
			}
			if err := files.follows(old, next); errors.Is(err, ErrNotSuccessor) != refused {
				t.Errorf("a stored successor, %d to %d: %v", i, j, err)
			}
		}
	}
}

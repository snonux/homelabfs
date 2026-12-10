package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TestPlannedReleaseMatchesDrop pins the plan-time preflight of a pin's
// release (task mv4): plannedRelease names the HandleRelease exactly when
// Service.drop would journal one, so the source check at planning sees what
// applying the FORGET or RELEASE will append, and releaseOnly recognizes it
// as the cleanup the release reserve was kept for.
func TestPlannedReleaseMatchesDrop(t *testing.T) {
	root := fsapi.ObjectID{Home: uid(1), Allocation: uid(2)}
	object := fsapi.ObjectID{Home: uid(1), Allocation: uid(3)}
	forget := func(id fsapi.ObjectID, count uint64) fsapi.Command {
		return fsapi.Command{Operation: fsapi.Forget, Object: id, Count: count}
	}
	release := fsapi.Command{Operation: fsapi.Release, Object: object}
	for _, test := range []struct {
		name     string
		life     *lifetime
		plan     ControlledPlan
		wantsPin bool
	}{
		{"last lookup", &lifetime{pin: uid(9), lookups: 2}, ControlledPlan{Command: forget(object, 2)}, true},
		{"lookups remain", &lifetime{pin: uid(9), lookups: 2}, ControlledPlan{Command: forget(object, 1)}, false},
		{"a handle remains", &lifetime{pin: uid(9), lookups: 1, handles: 1}, ControlledPlan{Command: forget(object, 1)}, false},
		{"zero count", &lifetime{pin: uid(9)}, ControlledPlan{Command: forget(object, 0)}, false},
		{"more than held", &lifetime{pin: uid(9), lookups: 1}, ControlledPlan{Command: forget(object, 2)}, false},
		{"transient forget", &lifetime{pin: uid(9), lookups: 1}, ControlledPlan{Command: forget(object, 1), TransientForget: true}, false},
		{"no lifetime", nil, ControlledPlan{Command: forget(object, 1)}, false},
		{"pinless root", &lifetime{lookups: 1}, ControlledPlan{Command: forget(root, 1)}, false},
		{"last handle", &lifetime{pin: uid(9), handles: 1}, ControlledPlan{Command: release}, true},
		{"a lookup remains", &lifetime{pin: uid(9), lookups: 1, handles: 1}, ControlledPlan{Command: release}, false},
		{"no handle", &lifetime{pin: uid(9), lookups: 1}, ControlledPlan{Command: release}, false},
		{"another operation", &lifetime{pin: uid(9), lookups: 1}, ControlledPlan{Command: fsapi.Command{Operation: fsapi.Sync, Object: object}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &Service{lifetimes: map[fsapi.ObjectID]*lifetime{}}
			s.config.Storage.Root = root
			s.config.Workspace.ID = uid(30)
			s.config.Authority.OwnerIncarnation = uid(31)
			if test.life != nil {
				s.lifetimes[test.plan.Command.Object] = test.life
			}
			test.plan.Operation = uid(40)
			effects := s.plannedRelease(test.plan)
			if !test.wantsPin {
				if effects != nil {
					t.Fatalf("planned a release: %+v", effects)
				}
				return
			}
			want := record.HandleRelease{Pin: uid(9), Object: object, ServingGeneration: uid(30), Incarnation: uid(31), Reason: 1}
			if len(effects) != 1 || effects[0].ID != uid(40) || effects[0].Payload != want {
				t.Fatalf("planned %+v, want one release %+v", effects, want)
			}
			if !releaseOnly(effects) {
				t.Fatal("the planned release is not release-only")
			}
		})
	}
}

// TestReleaseOnlyNeedsNothingButReleases is the negative half: an empty
// effect list and one that also carries a pin or a mutation are not the
// cleanup the reserve was kept for. A pin or a mutation stays subject to
// the reserve; an empty list has its own check, which takes nothing from it
// (SourceBytesUnchanged, task sv4).
func TestReleaseOnlyNeedsNothingButReleases(t *testing.T) {
	release := ControlledEffect{uid(1), record.HandleRelease{}}
	for name, effects := range map[string][]ControlledEffect{
		"none":                 nil,
		"a pin":                {{uid(2), record.HandlePin{}}},
		"a mutation":           {{uid(3), record.Mutation{}}},
		"a release and a pin":  {release, {uid(2), record.HandlePin{}}},
		"a pin, then releases": {{uid(2), record.HandlePin{}}, release},
	} {
		if releaseOnly(effects) {
			t.Errorf("%s: counted as release-only", name)
		}
	}
	if !releaseOnly([]ControlledEffect{release, release}) {
		t.Error("two releases: not release-only")
	}
}

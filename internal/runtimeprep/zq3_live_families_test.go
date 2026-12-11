//go:build linux

package runtimeprep

import (
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// zq3LiveFamilies is the zq3 spec's Views.LiveFamilies, chosen by the project
// owner on 2026-12-11 (task tx4, vv4 step S6): the largest value whose
// LedgerBytes term fits the spec's unchanged LedgerBytes (README "Choosing
// LiveFamilies"; TestValidBoundsLiveFamiliesTerm in viewcontrol checks the
// 92/93 edge against the same spec values).
const zq3LiveFamilies = 92

// zq3LedgerBytes is the spec's LedgerBytes, which S6 leaves unchanged.
const zq3LedgerBytes = 197132288

// TestZQ3SpecLiveMode: the zq3 spec runs live mode with LiveFamilies 92 at
// today's LedgerBytes, and the committed bootstrap fixture's proposal and
// signed enrollment carry the same bound (TestBootstrapFixtureAboveSourceFloor
// compares the whole Bounds; this names the field).
func TestZQ3SpecLiveMode(t *testing.T) {
	views := exampleSpec(t).Views
	if views.LiveFamilies != zq3LiveFamilies || views.LedgerBytes != zq3LedgerBytes {
		t.Fatalf("zq3 spec LiveFamilies %d LedgerBytes %d, want %d at %d",
			views.LiveFamilies, views.LedgerBytes, zq3LiveFamilies, zq3LedgerBytes)
	}
	var proposal viewcontrol.Enrollment
	var enrollment struct {
		Authorization struct{ Enrollment viewcontrol.Enrollment }
	}
	readFixtureJSON(t, "proposal.json", &proposal)
	readFixtureJSON(t, "enrollment.json", &enrollment)
	if proposal.Bounds.LiveFamilies != zq3LiveFamilies || enrollment.Authorization.Enrollment.Bounds.LiveFamilies != zq3LiveFamilies {
		t.Fatalf("bootstrap fixture LiveFamilies proposal %d enrollment %d, want %d; regenerate it (see TestExportBootstrapFixture)",
			proposal.Bounds.LiveFamilies, enrollment.Authorization.Enrollment.Bounds.LiveFamilies, zq3LiveFamilies)
	}
}

// TestGenerateLiveFamiliesEdge: the generator accepts the zq3 spec with 92
// (TestGenerateExampleSpecPassesActualRuntimeValidation builds the whole
// bundle from it) and refuses a bound the controller would refuse at
// enrollment: 93 does not fit today's LedgerBytes, 1 and MaxLiveFamilies + 1
// are outside the range. The refusal comes from the actual runtime validator
// (Views are runtime-owned, like "runtime views" in specRefusals), so the
// generator keeps no second copy of the LedgerBytes floor.
func TestGenerateLiveFamiliesEdge(t *testing.T) {
	for _, l := range []int{zq3LiveFamilies + 1, 1, viewcontrol.MaxLiveFamilies + 1, -1} {
		s := exampleSpec(t)
		s.OperatorPublicKey = hex.EncodeToString(make([]byte, 32))
		s.Views.LiveFamilies = l
		_, err := Generate(t.Context(), s, filepath.Join(shortRoot(t), "out"), rand.Reader)
		if err == nil || !strings.Contains(err.Error(), "actual runtime validation") {
			t.Fatalf("LiveFamilies %d: %v, want a refusal by the actual runtime validation", l, err)
		}
	}
}

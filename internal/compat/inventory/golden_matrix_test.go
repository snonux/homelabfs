package inventory_test

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
	"git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TestGoldenMatrix is the EM09 cross-version golden matrix (Versioning
// "Verification"): the v1 reader rejects normal3 and E2 goldens, the normal3
// reader rejects v1 and E2, and the E2 reader decodes v1 only through the v1
// decoder. Every fixture file's SHA-256 is equal before and after.
func TestGoldenMatrix(t *testing.T) {
	before, err := simtest.Hashes(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	g := goldens(t)
	t.Run("v1 reader", func(t *testing.T) { v1ReaderRejects(t, g) })
	t.Run("normal3 reader", func(t *testing.T) { normal3ReaderRejects(t, g) })
	t.Run("E2 reader", func(t *testing.T) { e2ReaderDispatch(t, g) })
	after, err := simtest.Hashes(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	if d := simtest.DiffHashes(before, after); len(d) != 0 {
		t.Fatalf("golden fixtures changed: %v", d)
	}
}

func foreignTo(g simtest.Goldens, family string) map[string][][]byte {
	all := map[string][][]byte{"v1": g.V1Frames, "normal3 frame": g.Normal3Frames, "normal3 object": g.Normal3Object,
		"E2 frame": g.E2Frames, "E2 object": g.E2Objects}
	out := map[string][][]byte{}
	for k, v := range all {
		if len(k) < len(family) || k[:len(family)] != family {
			out[k] = v
		}
	}
	return out
}

func v1ReaderRejects(t *testing.T, g simtest.Goldens) {
	for _, b := range g.V1Frames {
		if _, err := record.Decode(b); err != nil {
			t.Fatalf("v1 golden: %v", err)
		}
	}
	for set, frames := range foreignTo(g, "v1") {
		for i, b := range frames {
			if _, err := record.Decode(b); err == nil {
				t.Fatalf("record.Decode accepted %s golden %d", set, i)
			}
			if res := inventory.ClassifyFrame(inventory.V1, b); res.Outcome == compat.OutcomeSupported || res.V1 != nil {
				t.Fatalf("v1 reader classified %s golden %d as %v", set, i, res)
			}
		}
	}
	// The E2 journal frames share the v1 magic: they are a version refusal.
	for i, b := range g.E2Frames {
		if res := inventory.ClassifyFrame(inventory.V1, b); res.Outcome != compat.OutcomeUnsupportedVersion || res.Family != compat.FamilyEmergency {
			t.Fatalf("v1 reader on E2 frame %d: %+v", i, res)
		}
	}
}

func normal3ReaderRejects(t *testing.T, g simtest.Goldens) {
	for i, b := range g.Normal3Frames {
		if res := inventory.ClassifyFrame(inventory.Normal3, b); res.Outcome != compat.OutcomeSupported {
			t.Fatalf("normal3 golden %d: %+v", i, res)
		}
	}
	for i, b := range g.Normal3Object {
		if res := inventory.ClassifyObject(inventory.Normal3, b); res.Outcome != compat.OutcomeSupported {
			t.Fatalf("normal3 object golden %d: %+v", i, res)
		}
	}
	for set, frames := range foreignTo(g, "normal3") {
		for i, b := range frames {
			if _, err := record.DecodeNormal(b); err == nil {
				t.Fatalf("record.DecodeNormal accepted %s golden %d", set, i)
			}
			if _, err := record.DecodeNormalAuthority(b); err == nil {
				t.Fatalf("record.DecodeNormalAuthority accepted %s golden %d", set, i)
			}
			if _, err := record.DecodeClosureCheckpoint(b); err == nil {
				t.Fatalf("record.DecodeClosureCheckpoint accepted %s golden %d", set, i)
			}
			if res := inventory.ClassifyFrame(inventory.Normal3, b); res.Outcome == compat.OutcomeSupported {
				t.Fatalf("normal3 reader classified %s golden %d as supported", set, i)
			}
			if res := inventory.ClassifyObject(inventory.Normal3, b); res.Outcome == compat.OutcomeSupported {
				t.Fatalf("normal3 reader classified %s golden %d as a supported object", set, i)
			}
		}
	}
}

func e2ReaderDispatch(t *testing.T, g simtest.Goldens) {
	e2v1 := inventory.E2 | inventory.V1
	for i, b := range g.V1Frames {
		want, err := record.Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		res := inventory.ClassifyFrame(e2v1, b)
		if res.Outcome != compat.OutcomeSupported || res.Family != compat.FamilyLegacy || res.V1 == nil || !reflect.DeepEqual(*res.V1, want) {
			t.Fatalf("E2 reader did not decode v1 golden %d through record.Decode: %+v", i, res)
		}
		// Without the v1 decoder the E2 reader refuses v1 bytes: it never
		// decodes them itself.
		if res := inventory.ClassifyFrame(inventory.E2, b); res.Outcome != compat.OutcomeUnsupportedVersion || res.V1 != nil {
			t.Fatalf("E2-only reader on v1 golden %d: %+v", i, res)
		}
		if _, err := emergency.DecodeObject(b); err == nil {
			t.Fatalf("emergency.DecodeObject accepted v1 golden %d", i)
		}
		if _, err := emergency.DecodePointer(b, emergency.KindPublication); err == nil {
			t.Fatalf("emergency.DecodePointer accepted v1 golden %d", i)
		}
		if res := inventory.ClassifyObject(e2v1, b); res.Outcome != compat.OutcomeCorrupt {
			t.Fatalf("E2 object reader on v1 golden %d: %+v", i, res)
		}
	}
	for i, b := range g.E2Frames {
		if res := inventory.ClassifyFrame(inventory.E2, b); res.Outcome != compat.OutcomeSupported || res.V1 != nil {
			t.Fatalf("E2 frame golden %d: %+v", i, res)
		}
	}
	for i, b := range g.E2Objects {
		if res := inventory.ClassifyObject(inventory.E2, b); res.Outcome != compat.OutcomeSupported {
			t.Fatalf("E2 object golden %d: %+v", i, res)
		}
	}
	for set, frames := range map[string][][]byte{"normal3 frame": g.Normal3Frames, "normal3 object": g.Normal3Object} {
		for i, b := range frames {
			if res := inventory.ClassifyFrame(e2v1, b); res.Outcome == compat.OutcomeSupported {
				t.Fatalf("E2 reader without normal3 accepted %s golden %d", set, i)
			}
			if res := inventory.ClassifyObject(e2v1, b); res.Outcome == compat.OutcomeSupported {
				t.Fatalf("E2 reader without normal3 accepted %s golden %d as object", set, i)
			}
		}
	}
}

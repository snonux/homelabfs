package normalnode

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// Review of r15 slice 4d-4 (0858cadd), my own attacks. Report: REVIEW-r15-4d4-look.md.

// B's roles are kept by authority and never made again. In 4d-4 what a second install of the
// same authority gave to For was not used: neither its way to tell A, nor its streams (K1 of
// the report). Since 4d-4b the word that B takes back goes where the newest install says,
// and For takes nothing else that ends with an install.
func TestLook4d4ASecondInstallChangesWhereBTells(t *testing.T) {
	w, _ := newCarrierWorld(t, 3, false)
	var kept KeptPartners
	r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	b := w.nodes[roleB].launch
	told := map[string]int{}
	build := func(install string) *KeptPartner {
		p, err := kept.For(memory.Config{Self: b, Authority: w.authority, Baseline: sha256.Sum256([]byte{1}),
			Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}}, bytes.NewReader(bytes.Repeat([]byte{7}, 16)),
			func() { told[install]++ })
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := build("first")
	second := build("second")
	if first != second || second.Known().Lost {
		t.Fatalf("not the same roles, or lost: %v", second.Known().Lost)
	}
	second.Phases().Lose()
	if !second.Known().Lost || told["first"] != 0 || told["second"] != 1 {
		t.Fatalf("lost %v; told %v", second.Known().Lost, told)
	}
	// and the roles of the authority stay lost for this process, whoever asks again
	if third := build("third"); third != first || !third.Known().Lost {
		t.Fatal("the roles came back")
	}
	for name, c := range map[string]memory.Config{"stream": {Stream: idleStream{}}, "coverage": {Coverage: &ownCopies{}}} {
		c.Self, c.Authority, c.Baseline = b, w.authority, sha256.Sum256([]byte{1})
		if _, err := kept.For(c, bytes.NewReader(nil), func() {}); err == nil {
			t.Errorf("For takes the %s of an install", name)
		}
	}
}

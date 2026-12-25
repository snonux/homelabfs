package normalnode

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// Review of r15 slice 4d-4 (0858cadd), my own attacks. Report: REVIEW-r15-4d4-look.md.

// B's roles are kept by authority and never made again. So what a second install of the
// same authority gives to For is not used: neither its way to tell A, nor its streams. The
// word that B takes back after that install goes where the first install said. This test
// passes; it holds the fact for 4d-4b, whose roles must give For something that outlives
// an install (K1 of the report), else A never hears that B is lost.
func TestLook4d4ASecondInstallDoesNotChangeWhereBTells(t *testing.T) {
	w, _ := newCarrierWorld(t, 3, false)
	var kept KeptPartners
	r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	b := w.nodes[roleB].launch
	told := map[string]int{}
	build := func(install string) *origintxn.Partner {
		p, err := kept.For(origintxn.NewStreams(b, nil), memory.Config{Self: b, Authority: w.authority, Baseline: sha256.Sum256([]byte{1}),
			Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Stream: idleStream{}}, bytes.NewReader(bytes.Repeat([]byte{7}, 16)),
			func(k origintxn.OrderKnown) {
				if k.Lost {
					told[install]++
				}
			})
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
	if !second.Known().Lost || told["first"] != 1 || told["second"] != 0 {
		t.Fatalf("lost %v; told %v", second.Known().Lost, told)
	}
	// and the roles of the authority stay lost for this process, whoever asks again
	if third := build("third"); third != first || !third.Known().Lost {
		t.Fatal("the roles came back")
	}
}

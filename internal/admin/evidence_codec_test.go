package admin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func evUUID(n byte) string {
	return "00000000-0000-0000-0000-0000000000" + hex.EncodeToString([]byte{n})
}

func evHash(n byte) string { return strings.Repeat(hex.EncodeToString([]byte{n}), 32) }

func evLaunch(n byte) EvidenceLaunch {
	return EvidenceLaunch{Node: evUUID(n), Incarnation: evUUID(n + 100)}
}

func evStream(origin byte) EvidenceStream {
	return EvidenceStream{Cluster: evUUID(1), Volume: evUUID(2), Generation: evUUID(3), Configuration: evUUID(4), Epoch: "1", Origin: evUUID(origin), Journal: evUUID(origin + 50)}
}

func evRef(origin byte, seq string) EvidenceRef {
	return EvidenceRef{Stream: evStream(origin), Sequence: seq, Creator: evLaunch(origin), Kind: 7, SHA256: evHash(origin)}
}

func u64p(s string) *string { return &s }

func boolp(b bool) *bool { return &b }

// sampleEvidence is a blocked report with every field populated.
func sampleEvidence() RecoveryEvidence {
	ref := evRef(13, "4")
	return RecoveryEvidence{
		Schema: EvidenceSchema, Cluster: evUUID(1), Closure: evUUID(9), Observer: evLaunch(11), ObservedAt: "2026-12-12T10:00:00Z",
		State: EvidenceBlocked, WaitReason: "missing-report",
		Authorities: []EvidenceAuthority{{Hash: evHash(1), RecoveryGeneration: evUUID(5), RegistryRevision: "18446744073709551615",
			Admitted: []string{evUUID(11), evUUID(12), evUUID(13), evUUID(14)}, Volumes: []EvidenceVolume{{Volume: evUUID(2), Epoch: "1", Replicas: []string{evUUID(11), evUUID(12), evUUID(13)}}},
			Sequencer: evLaunch(11), OwnerPartner: evLaunch(12)}},
		Promise:  &EvidencePromise{RegistryRevision: "1", Epoch: "2", Term: "3", Transition: evUUID(20)},
		Issued:   []EvidenceIssued{{Sequencer: evLaunch(11), IssuedThrough: nil, Continuous: nil}},
		Selected: []EvidenceSelected{{Volume: evUUID(2), Serial: u64p("3"), Certificate: &ref, Visible: nil, Installed: u64p("3"), Checkpoint: nil}},
		Origins: []EvidenceOrigin{{Launch: evLaunch(11), InReplicas: true, Report: "COMPLETE", Ref: &ref, LostRAM: boolp(true)},
			{Launch: evLaunch(14), InReplicas: false, Report: "MISSING", Ref: nil, LostRAM: nil}},
		Sources:         []EvidenceSource{{Stream: evStream(13), Holder: evLaunch(13), Through: "4", Last: &ref, Verified: true}},
		Exclusions:      []EvidenceExclusion{{Launch: evLaunch(11), Route: "host-boot-succession", Attestation: u64p(evHash(7)), CacheDomainsCovered: boolp(true)}, {Launch: evLaunch(14), Route: "none"}},
		Slots:           []EvidenceSlot{{Serial: "2", Grant: &ref, Class: "unknown", Result: "INDETERMINATE"}, {Serial: "10", Class: "staged", Choice: u64p("DECLINE"), Result: "PENDING", Request: u64p(evUUID(30))}},
		UnknownOutcomes: true,
		Contradictions:  []EvidenceContradiction{{First: evRef(12, "1"), Second: evRef(12, "2")}},
		Dependencies:    []EvidenceDependency{{Kind: "anchor", Ref: ref}},
		Pins:            []EvidencePin{{Category: "snapshot", Stream: evStream(13), ID: "snap<1>", From: u64p("2")}},
		Usable:          []EvidenceUsable{{Kind: "source", Holder: evLaunch(13), Ref: ref}},
		Choices: []EvidenceChoice{{Action: "WAIT", Missing: []string{"report:" + evUUID(14)}}, {Action: "RECOVER_SOURCE", Launch: launchp(evLaunch(14))},
			{Action: "RESTORE_BASELINE", Artifact: u64p("or3:backup-1"), Checkpoint: u64p(strings.Repeat("0c", 32)), ExcludedSlots: u64p("0")}},
	}
}

func launchp(l EvidenceLaunch) *EvidenceLaunch { return &l }

func TestRecoveryEvidenceRoundTripIsCanonical(t *testing.T) {
	v := sampleEvidence()
	b, err := EncodeRecoveryEvidence(v)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeRecoveryEvidence(b)
	if err != nil {
		t.Fatalf("decode: %v\n%s", err, b)
	}
	again, err := EncodeRecoveryEvidence(got)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("re-encode differs: %v", err)
	}
	if d := RecoveryEvidenceDigest(b); d != sha256.Sum256(b) {
		t.Fatal("digest is not SHA-256 of the canonical bytes")
	}
	// Canonical: keys sorted bytewise at every level, no whitespace, no
	// HTML escaping, u64 as decimal strings, unknown as null.
	var generic any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		t.Fatal(err)
	}
	requireSortedKeys(t, b)
	for _, want := range []string{`"schema":"homelabfs.recovery-evidence/1"`, `"registry_revision":"18446744073709551615"`, `"issued_through":null`, `"id":"snap<1>"`, `"lost_ram":null`} {
		if !bytes.Contains(b, []byte(want)) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	if bytes.ContainsAny(b, " \n\t") {
		t.Fatal("insignificant whitespace")
	}
}

// requireSortedKeys walks the token stream and checks every object's keys
// are strictly increasing bytewise.
func requireSortedKeys(t *testing.T, b []byte) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	type frame struct {
		object bool
		last   string
		key    bool
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				if len(stack) > 0 && stack[len(stack)-1].object {
					stack[len(stack)-1].key = true
				}
				stack = append(stack, frame{object: v == '{', key: true})
			default:
				stack = stack[:len(stack)-1]
			}
			continue
		case string:
			if top := &stack[len(stack)-1]; top.object && top.key {
				if top.last != "" && v <= top.last {
					t.Fatalf("keys not sorted: %q after %q", v, top.last)
				}
				top.last, top.key = v, false
				continue
			}
		}
		if top := &stack[len(stack)-1]; top.object {
			top.key = true
		}
	}
}

func TestRecoveryEvidenceEncodeSortsAndFillsEmptyArrays(t *testing.T) {
	v := sampleEvidence()
	slices.Reverse(v.Origins)
	slices.Reverse(v.Slots)
	v.Pins, v.Usable = nil, nil
	b, err := EncodeRecoveryEvidence(v)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"pins":[]`)) || !bytes.Contains(b, []byte(`"usable":[]`)) {
		t.Fatalf("empty arrays not []: %s", b)
	}
	got, err := DecodeRecoveryEvidence(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Origins[0].Report != "COMPLETE" || got.Slots[0].Serial != "2" || got.Slots[1].Serial != "10" {
		t.Fatalf("not sorted by launch/serial: %+v %+v", got.Origins, got.Slots)
	}
}

func TestRecoveryEvidenceRejectsInvalidValues(t *testing.T) {
	cases := map[string]func(*RecoveryEvidence){
		"schema":        func(v *RecoveryEvidence) { v.Schema = "homelabfs.recovery-evidence/2" },
		"state":         func(v *RecoveryEvidence) { v.State = "SERVING" },
		"wait reason":   func(v *RecoveryEvidence) { v.WaitReason = "timeout" },
		"uuid case":     func(v *RecoveryEvidence) { v.Cluster = strings.ToUpper(evUUID(0xab)) },
		"uuid zero":     func(v *RecoveryEvidence) { v.Closure = "00000000-0000-0000-0000-000000000000" },
		"u64 leading 0": func(v *RecoveryEvidence) { v.Authorities[0].RegistryRevision = "01" },
		"u64 overflow":  func(v *RecoveryEvidence) { v.Authorities[0].RegistryRevision = "18446744073709551616" },
		"hash":          func(v *RecoveryEvidence) { v.Authorities[0].Hash = strings.ToUpper(evHash(0xab)) },
		"time zone":     func(v *RecoveryEvidence) { v.ObservedAt = "2026-12-12T11:00:00+01:00" },
		"report":        func(v *RecoveryEvidence) { v.Origins[0].Report = "SEALED" },
		"route":         func(v *RecoveryEvidence) { v.Exclusions[0].Route = "operator-says-rebooted" },
		"class":         func(v *RecoveryEvidence) { v.Slots[0].Class = "none" },
		"result":        func(v *RecoveryEvidence) { v.Slots[0].Result = "DONE" },
		"choice":        func(v *RecoveryEvidence) { v.Slots[1].Choice = u64p("MAYBE") },
		"action":        func(v *RecoveryEvidence) { v.Choices[0].Action = "FORCE" },
		"pin category":  func(v *RecoveryEvidence) { v.Pins[0].Category = "origin" },
		"dependency":    func(v *RecoveryEvidence) { v.Dependencies[0].Kind = "grant" },
		"duplicate launch": func(v *RecoveryEvidence) {
			v.Origins = append(v.Origins, v.Origins[0])
		},
		"unknown outcome hidden": func(v *RecoveryEvidence) { v.UnknownOutcomes = false },
		"accept loss shape":      func(v *RecoveryEvidence) { v.Choices[0].AcceptLoss = &EvidenceAcceptLoss{ExcludedSlots: "1"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			v := sampleEvidence()
			mutate(&v)
			if b, err := EncodeRecoveryEvidence(v); err == nil {
				t.Fatalf("invalid report encoded: %s", b)
			}
		})
	}
}

func TestRecoveryEvidenceDecodeRejectsNoncanonicalBytes(t *testing.T) {
	b, err := EncodeRecoveryEvidence(sampleEvidence())
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	bad := map[string]string{
		"whitespace":     strings.Replace(s, `{"authorities"`, `{ "authorities"`, 1),
		"trailing":       s + "\n",
		"trailing value": s + "{}",
		"key alias":      strings.Replace(s, `"schema"`, `"Schema"`, 1),
		"duplicate key":  strings.Replace(s, `{"authorities"`, `{"state":"BLOCKED","authorities"`, 1),
		"unknown field":  strings.Replace(s, `{"authorities"`, `{"aaa":1,"authorities"`, 1),
		"null array":     strings.Replace(s, `"pins":[`, `"pins":null,"x":[`, 1),
		"escaped":        strings.Replace(s, `snap<1>`, `snap\u003c1\u003e`, 1),
		"float":          strings.Replace(s, `"kind":7`, `"kind":7.0`, 1),
		"number u64":     strings.Replace(s, `"through":"4"`, `"through":4`, 1),
		"too large":      s[:len(s)-1] + `,"z":"` + strings.Repeat("a", MaxRecoveryEvidence) + `"}`,
	}
	for name, raw := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeRecoveryEvidence([]byte(raw)); err == nil {
				t.Fatal("noncanonical report accepted")
			}
		})
	}
}

func TestRecoveryEvidenceDecodeRejectsUnsortedArrays(t *testing.T) {
	v := sampleEvidence()
	slices.Reverse(v.Slots)
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRecoveryEvidence(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))); err == nil {
		t.Fatal("unsorted slots accepted")
	}
}

func TestRecoveryEvidenceRejectsHiddenUnknownsAndBadChoiceShapes(t *testing.T) {
	cases := map[string]func(*RecoveryEvidence){
		"missing origin, no slots": func(v *RecoveryEvidence) { v.Slots, v.UnknownOutcomes = nil, false },
		"unknown origin, no slots": func(v *RecoveryEvidence) {
			v.Slots, v.UnknownOutcomes, v.Origins[1].Report = nil, false, "UNKNOWN"
		},
		"slots, origins complete": func(v *RecoveryEvidence) { v.Origins[1].Report, v.UnknownOutcomes = "COMPLETE", false },
		"wait without missing":    func(v *RecoveryEvidence) { v.Choices[0].Missing = nil },
		"accept loss without body": func(v *RecoveryEvidence) {
			v.Choices = append(v.Choices, EvidenceChoice{Action: "ACCEPT_LOSS"})
		},
		"accept loss without cut": func(v *RecoveryEvidence) {
			v.Choices = append(v.Choices, EvidenceChoice{Action: "ACCEPT_LOSS", AcceptLoss: &EvidenceAcceptLoss{ExcludedSlots: "1"}})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			v := sampleEvidence()
			mutate(&v)
			if b, err := EncodeRecoveryEvidence(v); err == nil {
				t.Fatalf("invalid report encoded: %s", b)
			}
		})
	}
	ok := sampleEvidence()
	ok.Slots, ok.Origins[1].Report, ok.UnknownOutcomes = nil, "COMPLETE", false
	ok.Origins[1].Ref = ok.Origins[0].Ref
	ok.Choices = append(ok.Choices[1:], EvidenceChoice{Action: "ACCEPT_LOSS", AcceptLoss: &EvidenceAcceptLoss{Cuts: []EvidenceCut{{Volume: evUUID(2), Serial: "2"}}, ExcludedSlots: "0"}})
	if _, err := EncodeRecoveryEvidence(ok); err != nil {
		t.Fatalf("valid report refused: %v", err)
	}
}

func TestRecoveryEvidenceDecodeBoundsInputFirst(t *testing.T) {
	_, err := DecodeRecoveryEvidence(bytes.Repeat([]byte(" "), MaxRecoveryEvidence+1))
	if err == nil || !strings.Contains(err.Error(), "4 MiB") {
		t.Fatalf("oversized input: %v", err)
	}
}

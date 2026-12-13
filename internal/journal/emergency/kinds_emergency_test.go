package emergency

import (
	"bytes"
	"errors"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func fxObjectRef(kind Kind, fill byte) ObjectRef {
	return ObjectRef{Kind: kind, Length: 24, SHA256: [32]byte(bytes.Repeat([]byte{fill}, 32))}
}

func fxPrefix(seq uint64) []Position {
	return []Position{{Volume: uid(0x11), Generation: uid(0x23), Configuration: uid(0x34), Epoch: 8, Sequence: seq}}
}

func fxNormal3Authority(t *testing.T) AuthorityRef {
	t.Helper()
	a, err := DecodeAuthorityRef(golden(t, "v21/normal3_authority_ref"), Minor21)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// fxEDecision is the generator's abort candidate as a typed body.
func fxEDecision() EDecision {
	decision := fxDecisionRef().ID
	decision.Term = 9
	id := TValue{Value: decision, Slots: []Slot{{Path: "ID.Request", Kind: SlotRequest, Request: fxRequest()}}}
	return EDecision{ID: id, Digest: [32]byte(bytes.Repeat([]byte{0xbb}, 32)), Begin: fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa),
		Outcome: OutcomeAbort, Result: TValue{Value: record.TerminalResult{Status: 2, Code: 15}}, Selected: fxObjectRef(KindSelection, 0xa3)}
}

// emergencyFrame builds a valid frame of kind 128-133 for the minor.
func emergencyFrame(t *testing.T, kind, minor uint16) Frame {
	t.Helper()
	f := Frame{Header: fxHeader(kind, minor, 9), Mode: ModeEmergency, Authority: fxEmergencyAuthority(t)}
	deps := []RecordRef{fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa)}
	switch kind {
	case RecordECommit:
		f.Body = ECommit{Mutation: deps[0], Dependencies: fxPrefix(1), Selected: fxObjectRef(KindSelection, 0xa3)}
	case RecordEDecision:
		f.Body = fxEDecision()
	case RecordEProtect:
		pred := fxRef(EncodingV2, ProtectionEmergency, 2, 0xab)
		f.Body = EProtect{Target: fxRef(EncodingV2, ProtectionEmergency, 3, 0xac), Prefix: fxPrefix(3), Dependencies: deps,
			Objects: []ObjectRef{fxObjectRef(KindPlan, 0xa2), fxObjectRef(KindSelection, 0xa3)}, Predecessor: &pred}
	case RecordEImport:
		original := fxRef(EncodingV1, ProtectionNormal, 1, 0xaa)
		if minor == Minor21 {
			r3, err := DecodeRecordRef(golden(t, "v21/normal3_record_ref"), Minor21)
			if err != nil {
				t.Fatal(err)
			}
			original = r3
		}
		f.Body = EImport{Original: original, Selection: fxObjectRef(KindSelection, 0xa3), Dependencies: deps}
	case RecordECheckpoint:
		pred := fxRef(EncodingV2, ProtectionEmergency, 2, 0xab)
		f.Body = ECheckpoint{Checkpoint: fxObjectRef(KindCheckpoint, 0xca), Dependencies: deps, Predecessor: &pred}
	case RecordModeInstall:
		vector := []AuthorityRef{fxNormalAuthority()}
		f.Mode, f.Authority = ModeNormal, fxNormalAuthority()
		if minor == Minor21 {
			vector = []AuthorityRef{fxNormal3Authority(t)}
			f.Mode, f.Authority = ModeEmergency, fxEmergencyAuthority(t)
		}
		f.Body = ModeInstall{Mode: NormalRequired, Exit: fxObjectRef(KindExitPrepare, 0xe1), AuthorityVector: vector, Dependencies: deps}
	}
	return f
}

// TestEmergencyKindsRoundTrip encodes, decodes and re-encodes every kind
// 128-133 in both minors.
func TestEmergencyKindsRoundTrip(t *testing.T) {
	for _, minor := range []uint16{Minor20, Minor21} {
		for kind := RecordECommit; kind <= RecordModeInstall; kind++ {
			name := "2." + strconv.Itoa(int(minor)) + "/kind" + strconv.Itoa(int(kind))
			b, err := EncodeFrame(emergencyFrame(t, kind, minor))
			if err != nil {
				t.Fatalf("%s: encode: %v", name, err)
			}
			f, err := DecodeFrame(b)
			if err != nil {
				t.Fatalf("%s: decode: %v", name, err)
			}
			again, err := EncodeFrame(f)
			if err != nil || !bytes.Equal(again, b) {
				t.Fatalf("%s: re-encode differs: %v", name, err)
			}
		}
	}
}

// TestEmergencyAbortCandidateGolden rebuilds the generator's abort
// candidate from typed values and compares the exact bytes.
func TestEmergencyAbortCandidateGolden(t *testing.T) {
	f := Frame{Header: fxHeader(RecordEDecision, Minor20, 5), Mode: ModeEmergency, Authority: fxEmergencyAuthority(t), Body: fxEDecision()}
	b, err := EncodeFrame(f)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, golden(t, "e_abort_candidate")) {
		t.Fatal("typed abort candidate differs from the golden")
	}
}

// TestEmergencyKindNegatives covers the codec-local rules of kinds 128-133.
func TestEmergencyKindNegatives(t *testing.T) {
	for _, c := range append(emergencyNegatives(t), installDecisionNegatives(t)...) {
		if c.err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	f := emergencyFrame(t, RecordECommit, Minor20)
	f.Mode, f.Authority = ModeNormal, fxNormalAuthority()
	if _, err := EncodeFrame(f); !errors.Is(err, ErrModeConfusion) {
		t.Errorf("E_COMMIT mode NORMAL: %v", err)
	}
}

type namedErr struct {
	name string
	err  error
}

func mutateEmergency(t *testing.T) func(kind, minor uint16, change func(f *Frame)) error {
	return func(kind, minor uint16, change func(f *Frame)) error {
		f := emergencyFrame(t, kind, minor)
		change(&f)
		_, err := EncodeFrame(f)
		return err
	}
}

func emergencyNegatives(t *testing.T) []namedErr {
	mutate := mutateEmergency(t)
	normalV2 := fxRef(EncodingV2, ProtectionNormal, 1, 0xaa)
	return []namedErr{
		{"E_COMMIT of a NORMAL mutation", mutate(RecordECommit, Minor20, func(f *Frame) {
			b := f.Body.(ECommit)
			b.Mutation = normalV2
			f.Body = b
		})},
		{"E_COMMIT selected wrong kind", mutate(RecordECommit, Minor21, func(f *Frame) {
			b := f.Body.(ECommit)
			b.Selected.Kind = KindPlan
			f.Body = b
		})},
		{"E_COMMIT in payload mode NORMAL", mutate(RecordECommit, Minor20, func(f *Frame) {
			f.Mode, f.Authority = ModeNormal, fxNormalAuthority()
		})},
		{"E_COMMIT unsorted dependencies", mutate(RecordECommit, Minor21, func(f *Frame) {
			b := f.Body.(ECommit)
			b.Dependencies = append(fxPrefix(1), fxPrefix(1)...)
			f.Body = b
		})},
		{"E_PROTECT of a NORMAL target", mutate(RecordEProtect, Minor20, func(f *Frame) {
			b := f.Body.(EProtect)
			b.Target = normalV2
			f.Body = b
		})},
		{"E_PROTECT unsorted objects", mutate(RecordEProtect, Minor21, func(f *Frame) {
			b := f.Body.(EProtect)
			b.Objects[0], b.Objects[1] = b.Objects[1], b.Objects[0]
			f.Body = b
		})},
		{"E_PROTECT NORMAL predecessor", mutate(RecordEProtect, Minor20, func(f *Frame) {
			b := f.Body.(EProtect)
			b.Predecessor = &normalV2
			f.Body = b
		})},
		{"E_IMPORT of an EMERGENCY record", mutate(RecordEImport, Minor21, func(f *Frame) {
			b := f.Body.(EImport)
			b.Original = fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa)
			f.Body = b
		})},
		{"E_CHECKPOINT wrong object kind", mutate(RecordECheckpoint, Minor21, func(f *Frame) {
			b := f.Body.(ECheckpoint)
			b.Checkpoint.Kind = KindArchive
			f.Body = b
		})},
	}
}

func installDecisionNegatives(t *testing.T) []namedErr {
	mutate := mutateEmergency(t)
	normalV2 := fxRef(EncodingV2, ProtectionNormal, 1, 0xaa)
	return []namedErr{
		{"MODE_INSTALL body mode 2", mutate(RecordModeInstall, Minor21, func(f *Frame) {
			b := f.Body.(ModeInstall)
			b.Mode = 2
			f.Body = b
		})},
		{"MODE_INSTALL payload mode 1 in 2.1", mutate(RecordModeInstall, Minor21, func(f *Frame) {
			f.Mode, f.Authority = ModeNormal, fxNormalAuthority()
		})},
		{"MODE_INSTALL payload mode 2 in 2.0", mutate(RecordModeInstall, Minor20, func(f *Frame) {
			f.Mode, f.Authority = ModeEmergency, fxEmergencyAuthority(t)
		})},
		{"MODE_INSTALL duplicate vector volume", mutate(RecordModeInstall, Minor21, func(f *Frame) {
			b := f.Body.(ModeInstall)
			b.AuthorityVector = append(b.AuthorityVector, b.AuthorityVector[0])
			f.Body = b
		})},
		{"E_DECISION identity of another history", mutate(RecordEDecision, Minor20, func(f *Frame) {
			f.Header.Epoch = 9
		})},
		{"E_DECISION commit outcome with abort result", mutate(RecordEDecision, Minor20, func(f *Frame) {
			b := f.Body.(EDecision)
			b.Outcome = OutcomeCommit
			f.Body = b
		})},
		{"E_DECISION provisional result with a decision", mutate(RecordEDecision, Minor21, func(f *Frame) {
			b := f.Body.(EDecision)
			ref := fxDecisionRef()
			b.Result = TValue{Value: record.TerminalResult{Status: 2, Code: 15, Decision: &ref}, Slots: []Slot{
				{Path: "Result.Decision.ID.Request", Kind: SlotRequest, Request: fxRequest()},
				{Path: "Result.Decision.Decision", Kind: SlotRecord, Record: fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa)}}}
			f.Body = b
		})},
		{"E_DECISION NORMAL begin", mutate(RecordEDecision, Minor20, func(f *Frame) {
			b := f.Body.(EDecision)
			b.Begin = normalV2
			f.Body = b
		})},
	}
}

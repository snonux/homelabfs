package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestCheckpointGoldenManifest checks every EM06 fixture against its manifest.
func TestCheckpointGoldenManifest(t *testing.T) {
	raw, err := os.ReadFile("testdata/checkpoint/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]vectorInfo
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 20 {
		t.Fatalf("checkpoint manifest has %d vectors, want 20", len(manifest))
	}
	for name, info := range manifest {
		b := golden(t, "checkpoint/"+name)
		sum := sha256.Sum256(b)
		if len(b) != info.Bytes || hex.EncodeToString(sum[:]) != info.SHA256 {
			t.Errorf("%s: fixture bytes do not match manifest", name)
		}
	}
}

// ckCase builds a controlCase for one typed object codec.
func ckCase[T any](name string, minor uint16, v T, enc func(T, uint16) ([]byte, error),
	dec func([]byte, uint16) (T, error)) controlCase {
	return controlCase{name, minor, v, func(m uint16) ([]byte, error) { return enc(v, m) },
		func(b []byte, m uint16) (any, error) { return dec(b, m) }}
}

func checkpointCases() []controlCase {
	return []controlCase{
		ckCase("checkpoint_object", Minor20, ckCheckpoint(nil), EncodeCheckpointObject, DecodeCheckpointObject),
		ckCase("checkpoint21_object", Minor21, ckCheckpoint([]RecordRef{ckRecordRef3()}), EncodeCheckpointObject, DecodeCheckpointObject),
		ckCase("archive_object", Minor20, ckArchive(), EncodeArchiveObject, DecodeArchiveObject),
		ckCase("archive21_object", Minor21, ckArchive21(), EncodeArchiveObject, DecodeArchiveObject),
		ckCase("snapshot_object", Minor20, ckSnapshot(), EncodeSnapshotObject, DecodeSnapshotObject),
		ckCase("retrieval_object", Minor20, ckRetrieval(), EncodeRetrievalObject, DecodeRetrievalObject),
		ckCase("retention_object", Minor20, ckRetention(ckObligation()), EncodeRetentionObject, DecodeRetentionObject),
		ckCase("retention21_object", Minor21, ckRetention(ckObligation21()), EncodeRetentionObject, DecodeRetentionObject),
		ckCase("final_cut_object", Minor20, ckFinalCut(), EncodeFinalCutObject, DecodeFinalCutObject),
		ckCase("exit_prepare_object", Minor20, ckExitPrepare(), EncodeExitPrepareObject, DecodeExitPrepareObject),
		ckCase("exit_prepare21_object", Minor21, ckExitPrepare21(), EncodeExitPrepareObject, DecodeExitPrepareObject),
		ckCase("exit_committed_object", Minor20, ckExitCommitted(), EncodeExitCommittedObject, DecodeExitCommittedObject),
		ckCase("exit_committed21_object", Minor21, ckExitCommitted21(), EncodeExitCommittedObject, DecodeExitCommittedObject),
		ckCase("replacement_object", Minor20, ckReplacement(), EncodeReplacementObject, DecodeReplacementObject),
		ckCase("publication_object", Minor20, ckPublication(), EncodePublicationObject, DecodePublicationObject),
		ckCase("migration_object", Minor20, ckMigration(Minor20, ctlHistory().Suffix), EncodeMigrationObject, DecodeMigrationObject),
		ckCase("migration21_object", Minor21, ckMigration(Minor21, []RecordRef{ckRecordRef3()}), EncodeMigrationObject, DecodeMigrationObject),
	}
}

// TestCheckpointGoldenRoundTrip: each Go value encodes to its golden object,
// the golden bytes decode to exactly that value, and the other minor never
// reads them.
func TestCheckpointGoldenRoundTrip(t *testing.T) {
	for _, c := range checkpointCases() {
		t.Run(c.name, func(t *testing.T) {
			want := golden(t, "checkpoint/"+c.name)
			got, err := c.encode(c.minor)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("encode differs from golden\n got %x\nwant %x", got, want)
			}
			back, err := c.decode(want, c.minor)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if !reflect.DeepEqual(back, c.value) {
				t.Fatalf("decode differs\n got %+v\nwant %+v", back, c.value)
			}
			if _, err := c.decode(want, c.minor^1); err == nil {
				t.Fatal("other minor decoded the object")
			}
		})
	}
}

func TestFormatMarkerGolden(t *testing.T) {
	for _, c := range []struct {
		name   string
		marker FormatMarker
	}{
		{"data_marker", ckMarker(MarkerData, Minor20)},
		{"journal_marker", ckMarker(MarkerJournal, Minor20)},
		{"data21_marker", ckMarker(MarkerData, Minor21)},
	} {
		want := golden(t, "checkpoint/"+c.name)
		got, err := EncodeFormatMarker(c.marker)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: encode %q, want %q (%v)", c.name, got, want, err)
		}
		back, err := DecodeFormatMarker(want)
		if err != nil || back != c.marker {
			t.Fatalf("%s: decode %+v (%v)", c.name, back, err)
		}
	}
	data, err := DecodeFormatMarker(golden(t, "checkpoint/data_marker"))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := DecodeFormatMarker(golden(t, "checkpoint/journal_marker"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckMarkerPair(data, journal); err != nil {
		t.Fatal(err)
	}
	if err := CheckMarkerPair(ckMarker(MarkerData, Minor21), journal); err == nil {
		t.Fatal("markers of different minors agreed")
	}
}

// specAcceptance decodes the spec generator's acceptance vectors, which the
// 2.0 generator built over a v2 NORMAL ref (tag 1) and an E2 pair (tag 2).
func specAcceptance(t *testing.T, name string, minor uint16) CheckpointAcceptance {
	t.Helper()
	b := golden(t, name)
	a, err := DecodeCheckpointAcceptance(b, minor)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	back, err := a.Encode(minor)
	if err != nil || !bytes.Equal(back, b) {
		t.Fatalf("%s: re-encode differs (%v)", name, err)
	}
	return a
}

func TestGoldenCheckpointAcceptanceDecode(t *testing.T) {
	n := specAcceptance(t, "normal_checkpoint_acceptance", Minor20)
	e := specAcceptance(t, "emergency_checkpoint_acceptance", Minor20)
	if n.Tag != AcceptanceNormal || e.Tag != AcceptanceEmergency {
		t.Fatal("acceptance tags")
	}
	// D8 point 4: 2.1 keeps tag 2 only; the tag-1 vector is refused there,
	// while the tag-2 vector (all E2 EMERGENCY refs) also reads as 2.1.
	if _, err := DecodeCheckpointAcceptance(golden(t, "normal_checkpoint_acceptance"), Minor21); err == nil {
		t.Fatal("2.1 decoded a tag-1 acceptance")
	}
	specAcceptance(t, "emergency_checkpoint_acceptance", Minor21)
}

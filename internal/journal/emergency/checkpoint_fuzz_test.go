package emergency

import (
	"bytes"
	"os"
	"testing"
)

// fuzzCheckpointCodec runs the EM04 canonical-form property over the EM06
// fixtures: any object or bare payload a decoder accepts re-encodes to
// exactly the same bytes, under both minors.
func fuzzCheckpointCodec[T any](f *testing.F, seeds []string, kind Kind,
	dec func([]byte, uint16) (T, error), enc func(T, uint16) ([]byte, error)) {
	paths := make([]string, len(seeds))
	for i, s := range seeds {
		paths[i] = "../checkpoint/" + s
	}
	fuzzControlCodec(f, paths, kind, dec, enc)
}

func FuzzCheckpointObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"checkpoint_object", "checkpoint21_object"}, KindCheckpoint, DecodeCheckpoint, EncodeCheckpoint)
}

func FuzzArchiveObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"archive_object", "archive21_object"}, KindArchive, DecodeArchive, EncodeArchive)
}

func FuzzSnapshotObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"snapshot_object"}, KindSnapshot, DecodeSnapshot, EncodeSnapshot)
}

func FuzzRetrievalObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"retrieval_object"}, KindRetrieval, DecodeRetrieval, EncodeRetrieval)
}

func FuzzRetentionObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"retention_object", "retention21_object"}, KindRetention, DecodeRetention, EncodeRetention)
}

func FuzzFinalCutObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"final_cut_object"}, KindFinalCut, DecodeFinalCut, EncodeFinalCut)
}

func FuzzExitPrepareObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"exit_prepare_object", "exit_prepare21_object"}, KindExitPrepare, DecodeExitPrepare, EncodeExitPrepare)
}

func FuzzExitCommittedObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"exit_committed_object", "exit_committed21_object"}, KindExitCommitted, DecodeExitCommitted, EncodeExitCommitted)
}

func FuzzReplacementObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"replacement_object"}, KindReplacement, DecodeReplacement, EncodeReplacement)
}

func FuzzPublicationObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"publication_object"}, KindPublication, DecodePublication, EncodePublication)
}

func FuzzMigrationObject(f *testing.F) {
	fuzzCheckpointCodec(f, []string{"migration_object", "migration21_object"}, KindMigration, DecodeMigration, EncodeMigration)
}

// FuzzCheckpointAcceptance: an accepted acceptance re-encodes exactly.
func FuzzCheckpointAcceptance(f *testing.F) {
	for _, name := range []string{"normal_checkpoint_acceptance", "emergency_checkpoint_acceptance"} {
		raw, err := os.ReadFile("testdata/" + name + ".hex")
		if err != nil {
			f.Fatal(err)
		}
		b, err := decodeHexLine(raw)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		for _, minor := range []uint16{Minor20, Minor21} {
			if a, err := DecodeCheckpointAcceptance(in, minor); err == nil {
				out, err := a.Encode(minor)
				if err != nil || !bytes.Equal(out, in) {
					t.Fatalf("accepted 2.%d acceptance is not canonical: %v", minor, err)
				}
			}
		}
	})
}

// FuzzFormatMarker: an accepted marker re-encodes to exactly its bytes.
func FuzzFormatMarker(f *testing.F) {
	for _, name := range []string{"data_marker", "journal_marker", "data21_marker"} {
		raw, err := os.ReadFile("testdata/checkpoint/" + name + ".hex")
		if err != nil {
			f.Fatal(err)
		}
		b, err := decodeHexLine(raw)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		if m, err := DecodeFormatMarker(in); err == nil {
			out, err := EncodeFormatMarker(m)
			if err != nil || !bytes.Equal(out, in) {
				t.Fatalf("accepted marker is not canonical: %v", err)
			}
		}
	})
}

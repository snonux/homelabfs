package daemoncli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func TestOrderedRestartChecksCopies(t *testing.T) {
	for _, mode := range []string{"complete", "changed", "absent", "torn", "short", "unconfirmed damaged", "quarantined", "closure store", "wrong epoch", "extra valid"} {
		t.Run(mode, func(t *testing.T) {
			j, dir, a, s := scanJournal(t)
			prev := record.Launch{Node: s.Origin, Incarnation: uuidN(99)}
			other := s
			other.Origin, other.Journal = uuidN(8), uuidN(9)
			a.Admitted = []record.UUID{s.Origin, other.Origin}
			a.Volumes[0].Replicas = a.Admitted
			data := restartCopyFrame(t, other, 1, 71)
			own := restartCheckpointFrame(t, s, prev, data)
			if mode == "unconfirmed damaged" || mode == "extra valid" {
				own = restartCopyFrame(t, s, 1, 71)
			}
			if err := os.WriteFile(filepath.Join(dir, segment.FrameName(1)), own, 0600); err != nil {
				t.Fatal(err)
			}
			root := strings.TrimSuffix(dir, segment.OriginDirectory(s))
			placeRestartCopy(t, root, other, data, mode)
			cfg := orderedRestart(j, uuidN(7), segment.OriginLimits{})
			if _, err := cfg.Streams(t.Context(), a, prev); err != nil {
				t.Fatal(err)
			}
			got, err := cfg.Disk.Scan(t.Context(), s)
			if mode == "complete" || mode == "extra valid" {
				if err != nil || len(got.Frames) != 1 || !bytes.Equal(got.Frames[0].Raw, own) {
					t.Fatalf("own stream %v %v", got, err)
				}
			} else if err == nil || len(got.Frames) > 0 {
				t.Fatalf("unchecked copy passed LOCAL_VERIFY: %v", mode)
			}
		})
	}
}

func placeRestartCopy(t *testing.T, root string, s record.OriginStream, data []byte, mode string) {
	t.Helper()
	switch mode {
	case "absent":
		return
	case "changed":
		data = restartCopyFrame(t, s, 1, 72)
	case "wrong epoch":
		s.Epoch++
		data = restartCopyFrame(t, s, 1, 71)
	case "torn", "unconfirmed damaged":
		data = data[:17]
	case "quarantined", "closure store":
		name := "replica-quarantine-v3"
		if mode == "closure store" {
			name = "closure-v3"
		}
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	d := filepath.Join(root, strings.Replace(segment.OriginDirectory(s), "origin-v3", "replica-v3", 1))
	if err := os.MkdirAll(d, 0700); err != nil {
		t.Fatal(err)
	}
	if mode != "short" {
		if err := os.WriteFile(filepath.Join(d, segment.FrameName(1)), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func restartCopyFrame(t *testing.T, s record.OriginStream, seq uint64, label byte) []byte {
	t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: seq, Operation: uuidN(101), Creator: record.Launch{Node: s.Origin, Incarnation: uuidN(99)}, Payload: record.OriginOpen{Segment: uuidN(label), MaximumBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func restartCheckpointFrame(t *testing.T, s record.OriginStream, prev record.Launch, raw []byte) []byte {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	f := record.NormalFrontier{Stream: ref.Stream, Received: ref.Sequence, Durable: ref.Sequence, Sources: []record.SourceCoverage{{Stream: ref.Stream, Holder: prev, Through: ref.Sequence, Last: ref}}}
	data, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: uuidN(100), Creator: prev, Payload: f})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

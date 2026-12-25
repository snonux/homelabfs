package orderwire

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// quiet is a Machine of A that B lacks nothing of.
type quiet struct{}

func (quiet) PartnerSays(origintxn.OrderKnown) error { return nil }
func (quiet) Unseen() [][]byte                       { return nil }
func (quiet) RunHolds(record.OrderedSlot) bool       { return false }
func (quiet) Due() bool                              { return false }
func (quiet) NextPart() ([][]byte, error)            { return nil, nil }

// wire notes what an End sends.
type wire struct{ data [][]byte }

func (w *wire) Control(context.Context, any) error { return nil }
func (w *wire) Data(_ context.Context, frame []byte) error {
	w.data = append(w.data, frame)
	return nil
}

func endOfA(t *testing.T, frame func(record.NormalRef) ([]byte, bool)) *End {
	t.Helper()
	ids := []fsapi.UUID{a.Node, b.Node, c.Node}
	authority := record.NormalAuthority{Cluster: id(20), Registry: id(50), RegistryRevision: 1, RecoveryGeneration: id(51), Closure: id(52), ManifestVersion: 1, Admitted: ids,
		Volumes: []record.NormalVolume{{Volume: id(21), Generation: id(22), Configuration: id(23), Epoch: 1, Replicas: ids}}, Sequencer: a, OwnerPartner: b, FenceLineage: []record.Hash{{1}}}
	e, err := New(Config{Self: a, Authority: authority, Machine: quiet{}, Frame: frame,
		Locked:  func(_ context.Context, step func() error) error { return step() },
		Deliver: func(context.Context, origintxn.Message) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A's certificate of the slot goes to B directly before the result of a write of A's own,
// each time (part 8 of the transactions, item 6). An End whose A has the frame store and
// not the certificate refuses, and sends nothing. An End without a frame store sends the
// result alone, as before part 2: the memory role of B refuses a result whose certificate
// it lacks. To another node, and before a frame that is no result, nothing is added.
func TestTheCertificateGoesBeforeAResultToB(t *testing.T) {
	// The End does not look into what the store gives it, so A's grant stands for the
	// certificate, under the reference that the result names.
	certificate, _, choice, grant := phase(t, 2)
	selected := record.NormalRef{Stream: stream(1, 31), Sequence: 5, Creator: a, Kind: record.NormalSelectionKind, SHA256: record.Hash{2}}
	slot := record.OrderedSlot{Authority: endOfA(t, nil).hash, Sequencer: a, Serial: 2}
	result, _ := encode(t, a, 8, record.NormalResult{Grant: grant, Selected: record.SelectedRef{Slot: slot, Certificate: selected}, Value: record.GrantResult{Code: 1}})
	held := func(ref record.NormalRef) ([]byte, bool) { return certificate, ref == selected }
	lacks := func(record.NormalRef) ([]byte, bool) { return nil, false }
	for _, x := range []struct {
		name  string
		frame func(record.NormalRef) ([]byte, bool)
		to    record.Launch
		send  []byte
		want  [][]byte
		err   error
	}{
		{"A holds the certificate", held, b, result, [][]byte{certificate, result}, nil},
		{"again", held, b, result, [][]byte{certificate, result}, nil},
		{"A does not hold it", lacks, b, result, nil, ErrNoCertificate},
		{"no frame store", nil, b, result, [][]byte{result}, nil},
		{"a choice", held, b, choice, [][]byte{choice}, nil},
		{"to another node", held, c, result, [][]byte{result}, nil},
	} {
		w := &wire{}
		err := endOfA(t, x.frame).Data(t.Context(), x.to, x.send, w)
		if !errors.Is(err, x.err) || len(w.data) != len(x.want) {
			t.Fatalf("%s: %d frames sent, %v", x.name, len(w.data), err)
		}
		for i := range x.want {
			if !bytes.Equal(w.data[i], x.want[i]) {
				t.Fatalf("%s: frame %d is not the one that is due there", x.name, i)
			}
		}
	}
}

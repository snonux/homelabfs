package closure

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// A capture refuses a phase grant wherever it lies: above the cut, below it, in a stream
// that is held whole and in one that is read frame by frame and keeps nothing of it.
func TestCaptureRefusesAPhaseGrant(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	whole := simView(t, w)
	k := whole.Cut
	for name, serial := range map[string]uint64{"above the cut": k.Slot.Serial + 1, "at the cut": k.Slot.Serial} {
		for form, read := range map[string]bool{"whole": false, "read": true} {
			t.Run(name+" "+form, func(t *testing.T) {
				v := simView(t, w)
				if _, err := Capture(v, simMeta()); err != nil {
					t.Fatalf("without a phase grant: %v", err)
				}
				header := record.TxnSlot{Authority: w.Authority, Slot: record.OrderedSlot{Authority: k.Slot.Authority, Sequencer: k.Slot.Sequencer, Serial: serial},
					Baseline: hash(0xb0), Origin: w.Stream(simtest.NodeD), OriginLaunch: w.Launch(simtest.NodeD), Recipient: w.Authority.Sequencer, NoEffectResult: record.GrantResult{Code: 1}}
				if serial > 1 {
					header.Predecessor = &k
				}
				own := &v.Streams[0]
				raw, err := record.EncodeNormal(record.NormalRecord{Stream: own.Stream, Sequence: uint64(len(own.Frames)) + 1, Operation: id(0x0e), Creator: w.Authority.Sequencer,
					Payload: record.TxnSession{Header: header, Principal: record.Principal{Realm: id(0x51), Subject: "u"}, Anchor: w.Authority.Volumes[0].Volume, Nonce: id(0x52), State: record.TxnSessionOpen,
						Credentials: record.Credentials{UID: 1000, GID: 1000}}})
				if err != nil {
					t.Fatal(err)
				}
				frames := append(own.Frames, raw)
				own.Frames = frames
				if read {
					own.Frames = nil
					for i, raw := range frames {
						ref, err := record.NormalReference(raw)
						if err != nil {
							t.Fatal(err)
						}
						if err := own.Take(ref, raw, i < len(frames)-1); err != nil {
							t.Fatal(err)
						}
					}
				}
				var refusal *Refusal
				if _, err := Capture(v, simMeta()); !errors.As(err, &refusal) || refusal.Rule != RuleDecisions {
					t.Fatalf("captured: %v", err)
				}
			})
		}
	}
}

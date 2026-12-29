package fsservice

import (
	"cmp"
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Use A's exact selection and ledger alongside the origin journals. The
// standalone foreign-manifest fixture is never evidence for a positive case.
func checkpointEvidence(t *testing.T, f *txFixture, in *TransactionRecovery) closure.View {
	t.Helper()
	g, raw, err := f.seq.Graph()
	if err != nil || g.Selected == nil {
		t.Fatal(err, g.Selected)
	}
	raw = maps.Clone(raw)
	v := closure.View{Authority: in.Evidence.Predecessors[len(in.Evidence.Predecessors)-1], Cut: *g.Selected}
	for _, j := range in.Evidence.Journals {
		for _, frame := range j.Frames {
			ref, err := record.NormalReference(frame)
			if err != nil {
				t.Fatal(err)
			}
			raw[ref] = frame
		}
	}
	for _, n := range v.Authority.Admitted {
		for _, vol := range v.Authority.Volumes {
			s := closure.Stream{Stream: txJournals(v.Authority)(n, vol.Volume), Anchor: 1}
			for ref, frame := range raw {
				if ref.Stream == s.Stream {
					s.Frames = append(s.Frames, frame)
				}
			}
			slices.SortFunc(s.Frames, func(a, b []byte) int {
				ra, _ := record.NormalReference(a)
				rb, _ := record.NormalReference(b)
				return cmp.Compare(ra.Sequence, rb.Sequence)
			})
			v.Streams = append(v.Streams, s)
		}
	}
	checkpointWitness(t, v, &in.Evidence)
	return v
}

func checkpointWitness(t *testing.T, v closure.View, in *origintxn.RecoverInput) {
	t.Helper()
	a := v.Authority
	j := origintxn.Journal{Node: a.Sequencer.Node}
	var ledger [][]byte
	var statements []selection.Statement
	for _, s := range v.Streams {
		if s.Stream.Origin != j.Node {
			continue
		}
		for _, raw := range s.Frames {
			j.Frames = append(j.Frames, raw)
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if p, ok := r.Payload.(record.SlotSelection); ok {
				statements = append(statements, selection.Statement{Stream: p.Choice.Stream, Through: p.Choice.Sequence, Frame: &p.Choice})
			} else if _, ok := record.PhaseGrant(r.Payload); ok {
				ledger = append(ledger, raw)
			}
		}
	}
	w := witness(a, j)
	w.Ledger = ledger
	w.Disk.Selected = v.Cut.Slot.Serial
	w.Disk.Statements = statements
	for i := range in.Witnesses {
		if in.Witnesses[i].Authority != w.Authority {
			continue
		}
		if in.Witnesses[i].Disk.Node == j.Node {
			in.Witnesses[i] = w
			continue
		}
		// The checkpoint also requires each memory holder to have synced its
		// acceptance frames beside the origin frames in its sealed streams.
		holder := origintxn.Journal{Node: in.Witnesses[i].Disk.Node}
		for _, s := range v.Streams {
			if s.Stream.Origin == holder.Node {
				holder.Frames = append(holder.Frames, s.Frames...)
			}
		}
		in.Witnesses[i] = witness(a, holder)
	}
}

func TestCheckpointProofRequiresExactJournalFacts(t *testing.T) {
	_, in, _ := look5cRecovered(t)
	raw, err := record.EncodeMixedClosureCheckpoint(*in.Evidence.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*record.MixedClosureCheckpoint){
		"certificate": func(c *record.MixedClosureCheckpoint) {
			c.Manifest.Cut.Certificate.SHA256[0] ^= 1
			c.Mixed.Place = c.Manifest.Cut
			c.Manifest.Slots[len(c.Manifest.Slots)-1].Selection = c.Manifest.Cut.Certificate
		},
		"source": func(c *record.MixedClosureCheckpoint) {
			for i, s := range c.Manifest.Sources {
				if s.Last != nil {
					c.Manifest.Sources[i].Last.SHA256[0] ^= 1
					return
				}
			}
		},
		"highest":  func(c *record.MixedClosureCheckpoint) { c.Mixed.Highest[0].Serial++ },
		"session":  func(c *record.MixedClosureCheckpoint) { c.Mixed.Sessions[0].Nonce[0] ^= 1 },
		"answer":   func(c *record.MixedClosureCheckpoint) { c.Mixed.Answers = nil },
		"identity": func(c *record.MixedClosureCheckpoint) { c.Mixed.Identities = nil },
		"volume":   func(c *record.MixedClosureCheckpoint) { c.Manifest.Volumes[0].Cut.Certificate.SHA256[0] ^= 1 },
		"choice":   func(c *record.MixedClosureCheckpoint) { c.Manifest.Slots[0].Choice.SHA256[0] ^= 1 },
	} {
		t.Run(name, func(t *testing.T) {
			c, err := record.DecodeMixedClosureCheckpoint(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(&c)
			if _, err := record.EncodeMixedClosureCheckpoint(c); err != nil {
				t.Fatalf("test needs valid bytes: %v", err)
			}
			in.Evidence.Checkpoint = &c
			if _, err := RecoverTransactions(t.Context(), in); err == nil {
				t.Fatal("changed checkpoint accepted")
			}
		})
	}
}

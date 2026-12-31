package record

import "bytes"

// NormalSequencerJournalsKind is the word of the partner of an authority that its copies have all of the sequencer's journals.
const NormalSequencerJournalsKind uint16 = 35

const normalJournalsMinor uint16 = 9

// SequencerJournals says that the launch of the sequencer that Authority names is over, that the journals which it wrote under that
// authority end at Ends on its own disk, and that the node of this journal has each frame of them up to there in its copies
// (docs/spec/Transactions/19-the-disk-of-the-lost-node.md). What the partner had in memory of the sequencer's own work is in them, as
// the sequencer sent it nothing that its own disk did not have.
type SequencerJournals struct {
	Authority Hash
	Ends      []NormalRef `wire:"min=1,max=1024"` // the last frame of each, in the order of their streams
}

func validateSequencerJournals(v SequencerJournals) error {
	if v.Authority == (Hash{}) || len(v.Ends) == 0 {
		return failure("sequencer journals without an authority or a journal")
	}
	for i, e := range v.Ends {
		if e.Creator != v.Ends[0].Creator || e.Creator.Node != e.Stream.Origin {
			return failure("sequencer journals of several launches")
		}
		if i > 0 && !streamBefore(v.Ends[i-1].Stream, e.Stream) {
			return failure("sequencer journals not in their order")
		}
	}
	return nil
}

func streamBefore(x, y OriginStream) bool {
	if c := bytes.Compare(x.Volume[:], y.Volume[:]); c != 0 {
		return c < 0
	}
	return bytes.Compare(x.Journal[:], y.Journal[:]) < 0
}

func sequencerJournalsContext(r NormalRecord, p SequencerJournals) error {
	for _, e := range p.Ends {
		if e.Creator.Node == r.Creator.Node || e.Stream.Cluster != r.Stream.Cluster {
			return failure("sequencer journals of the own node or of another cluster")
		}
	}
	return nil
}

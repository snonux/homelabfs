package origintxn

import "git.buetow.org/homelabfs/internal/journal/record"

// ResultAcceptance names the RESULT_ACCEPT that protects grant, the end of its
// P1-P7 exchange. Inside Planner.Publish the grant of COMPLETE has one already.
// With Frame it makes A's chain a record.TxnFrames.
func (s *Sequencer) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	ref, ok := s.accepted[grant]
	return ref, ok
}

func (s *Sequencer) accept(grant, accept record.NormalRef) {
	if s.accepted == nil {
		s.accepted = map[record.NormalRef]record.NormalRef{}
	}
	s.accepted[grant] = accept
}

var _ record.TxnFrames = (*Sequencer)(nil)

package sequencer

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// AllowRuns is the switch of the runs. Only this package's tests can turn it before the
// last part of 4d of the one order.
func (m *Machine) AllowRuns(t *testing.T, ledgers map[record.UUID]Ledger, base uint64) error {
	if err := m.AllowRunsAlone(t, ledgers, base); err != nil {
		return err
	}
	return m.PartnerKnowsOrder(m.config.Authority.OwnerPartner)
}

// AllowRunsAlone leaves out B's word.
func (m *Machine) AllowRunsAlone(t *testing.T, ledgers map[record.UUID]Ledger, base uint64) error {
	return m.AllowRunsWith(t, RunInputs{Ledgers: ledgers, Base: base, Certificates: framesOf{m.config.Frames},
		Stop: func(map[record.UUID]uint64) {}, Now: func() time.Time { return time.Time{} }})
}

// framesOf reads A's certificates back out of its retained frames.
type framesOf struct{ Frames }

func (f framesOf) Certificate(ref record.NormalRef) ([]byte, error) {
	if raw, ok := f.Frame(ref); ok {
		return raw, nil
	}
	return nil, fsapi.NotFound
}

// AllowRunsWith gives the inputs of the caller.
func (m *Machine) AllowRunsWith(t *testing.T, in RunInputs) error {
	return m.allowRuns(t.Context(), in)
}

// NewJoined is NewWithRuns.
func NewJoined(t *testing.T, c Config, in RunInputs, over func(*Machine) error) (*Machine, error) {
	return NewWithRuns(t.Context(), c, in, over)
}

// testOrder is the identity of B's order where a test does not build B with Partners.New.
var testOrder = record.UUID{0xb0, 6: 0x40, 8: 0x80}

// PartnerKnowsOrder gives the word for such a B, which knows what A thinks that it knows.
func (m *Machine) PartnerKnowsOrder(b record.Launch) error {
	k := origintxn.OrderKnown{Authority: m.hash, Launch: b, Order: testOrder}
	if m.runs != nil {
		k.Last = m.runs.row.known
	}
	return m.PartnerSays(k)
}

// PartnerLearned gives its answer.
func (m *Machine) PartnerLearned(last record.SelectedRef) error {
	return m.PartnerSays(origintxn.OrderKnown{Authority: m.hash, Launch: m.config.Authority.OwnerPartner, Order: testOrder, Last: &last})
}

// InRAM is how many certificates A keeps, and how many parts of older ones it can read.
func (m *Machine) InRAM() (int, int) { return len(m.runs.row.tail), len(m.runs.row.parts) }

// ReadFrom replaces the reader of A's streams.
func (m *Machine) ReadFrom(r CertificateReader) { m.runs.inputs.Certificates = r }

const (
	MaxUnseen = maxUnseen
	PartSlots = partSlots
)

var (
	ErrPartner = errPartner
	ErrSilent  = errSilent
	ErrGivenUp = errGivenUp
	ErrTaken   = errTaken
	ErrLost    = errLost
	ErrUnread  = errUnread
)

package rollback

// The small files that a person carries between the hosts of a rollback (docs/design/Rollback-in-the-daemon.md, "The steps"). Each command writes one of
// them or reads one, and none of them reaches another host.
//
//	Statement  rollback-state, on the host of an old directory: what that directory has. It goes into the plan.
//	Order      rollback-run, for one node and one step: what that node has to do, and for which approved plan.
//	Answer     the command that did it: rollback-shut, rollback-retire, rollback-install. rollback-run goes on with it.

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrPaper: these bytes are not a whole paper of that kind.
var ErrPaper = errors.New("rollback: not a whole file of this kind")

// Statement is what one old control directory and its journals have, while no daemon runs there. The directory may have been shut by an earlier
// rollback that this one supersedes.
type Statement struct {
	Cluster, Node record.UUID
	Launches      []record.UUID // each incarnation that ever ran there, ascending
	Joined        []StatedJoin  // each launch, of any node, that a record of joining an authority there names
	Authorities   [][]byte      // record.EncodeNormalAuthority of each that is there: installed, kept, or a stored successor
	Streams       []StatedStream
	Generations   []record.UUID // each recovery generation that anything there names, ascending
	Slots         []StatedSlot  // of each authority of which anything there names a slot, ascending by its hash
	Epoch         uint64        // also of promises, and of stored successors
	Serial        uint64        // of an identity namespace
	Losses        []StatedLoss
	Committed     []record.Hash          // the authorities under which a formation was completed there (committed.json)
	Set           *StatedSet             // of the set that the command was asked about
	Emergency     bool                   // there is any record of an emergency
	Files         record.Hash            // of all files but the promise store and the mark, with node.json as it was before a shut
	Promises      record.Hash            // of the promise store without the retirements
	Kept          *record.SeenActivation // what the node keeps of the last takeover, with every authority before it
	Shut          []record.UUID          // the transitions whose mark or retirement is there
	Cleared       []record.Hash          // the authorities whose journals went from the disk as a whole, below a start that the nodes agreed on
	Filled        *StatedFill            `json:",omitempty"` // disk-fill made this directory in place of a lost one
	LeftOut       []string               // names that are no files, as the socket of a killed daemon
}

// StatedFill is what the mark of disk-fill says of a lost disk: its launches, and the journals that were brought, each ascending.
type StatedFill struct {
	Launches []record.UUID
	Journals []StatedBrought `json:",omitempty"`
}

// StatedBrought is a journal under one authority: a launch has the same ID of its journal under each.
type StatedBrought struct {
	Authority record.Hash
	Journal   record.UUID
}

// Lacks is whether the launch had a disk that is lost, and disk-fill did not bring what it wrote in stream, so that nobody can have taken that away since. of
// finds an authority, and is nil for one that is unknown: then the journal counts as brought.
func (f *StatedFill) Lacks(launch record.UUID, stream record.OriginStream, of func(record.Hash) *record.NormalAuthority) bool {
	return f != nil && slices.Contains(f.Launches, launch) && !slices.ContainsFunc(f.Journals, func(b StatedBrought) bool {
		if b.Journal != stream.Journal {
			return false
		}
		a := of(b.Authority)
		return a == nil || Wrote(*a, stream)
	})
}

// Digest is what an order names, and what a shut compares. The same directory has the same one before and behind a shut and a retirement, with the socket of a killed
// daemon and without it, and whichever set the command was asked about. So it leaves out Set, Shut and LeftOut, and what the loss of a retirement
// can raise: Generations, Epoch and Serial. All else that these three come from is in Files and Promises.
func (s Statement) Digest() (record.Hash, error) {
	s.Set, s.Shut, s.LeftOut = nil, nil, nil
	s.Generations, s.Epoch, s.Serial = nil, 0, 0
	raw, err := seal(digestMagic, s)
	return sha256.Sum256(raw), err
}

// Whole is the SHA-256 of the statement as it is, with all that Digest leaves out. Whatever rests on what a statement says binds this one.
func (s Statement) Whole() (record.Hash, error) {
	raw, err := s.Encode()
	return sha256.Sum256(raw), err
}

// StatedSlot is the highest slot that anything in the directory names of one authority. Each authority counts its slots from 1. The cut that the
// record of a retirement names is not in it: the directory of the set's authority has that slot itself.
type StatedSlot struct {
	Authority record.Hash
	Slot      uint64
}

// StatedJoin is one launch that joined an authority.
type StatedJoin struct {
	Authority record.Hash
	Launch    record.Launch
}

// StatedStream is one journal or copy.
type StatedStream struct {
	Stream record.OriginStream
	Copy   bool // of another node's journal
	Last   *record.NormalRef
}

// StatedLoss is one record of kind 19.
type StatedLoss struct {
	Transition, Generation record.UUID
	Frame                  record.Hash
}

// StatedSet is what the live book of the node has of a set: the records themselves, as the snapshot was taken before the last of them were there.
type StatedSet struct {
	Set     record.UUID
	Records [][]byte
}

// Step is one answer that a rollback waits for.
type Step string

const (
	StepShut      Step = "shut"      // L3, at an old directory
	StepView      Step = "view"      // L5, at the new A and B
	StepRecord    Step = "record"    // L6, at the new A and B
	StepRetire    Step = "retire"    // L7, at an old directory
	StepAuthority Step = "authority" // L7, at each new node
)

// Order is one step at one node.
type Order struct {
	Step        Step
	Transition  record.UUID
	Node        record.UUID
	Incarnation record.UUID // of the new daemon; zero at an old directory
	Plan, Terms record.Hash
	Statement   record.Hash   // Statement.Digest of that old directory; else zero
	Supersedes  []record.UUID // a mark or a retirement by one of these counts as done
	Authority   []byte        // the new one; at an old directory nothing
	Start       []byte        // Start.Encode, from StepRecord on
	View        record.Hash   // nextview.View.Digest
}

// Answer says that the step of an order is done, on the disk and read back.
type Answer struct {
	Order record.Hash // SHA-256 of the order
	Step  Step
	Node  record.UUID
	By    record.UUID // the transition whose mark or retirement is there: that of the order, or one that it supersedes
	What  record.Hash // of what was read back: the mark, the base file, the record, the authority, or the retirement
}

const (
	statementMagic = "HOMELABFS-ROLLBACK-STATEMENT/1\n"
	digestMagic    = "HOMELABFS-ROLLBACK-STATEMENT-DIGEST/1\n"
	orderMagic     = "HOMELABFS-ROLLBACK-ORDER/1\n"
	answerMagic    = "HOMELABFS-ROLLBACK-ANSWER/1\n"
)

func (s Statement) Encode() ([]byte, error) { return seal(statementMagic, s) }

func (o Order) Encode() ([]byte, error)  { return seal(orderMagic, o) }
func (a Answer) Encode() ([]byte, error) { return seal(answerMagic, a) }

// DecodeStatement reads what Encode wrote. Whether it is true only the directory can show.
func DecodeStatement(raw []byte) (s Statement, err error) { return s, unseal(statementMagic, raw, &s) }

// DecodeOrder reads what Encode wrote.
func DecodeOrder(raw []byte) (o Order, err error) { return o, unseal(orderMagic, raw, &o) }

// DecodeAnswer reads what Encode wrote.
func DecodeAnswer(raw []byte) (a Answer, err error) { return a, unseal(answerMagic, raw, &a) }

// seal gives the same bytes for the same value on each host: a line with the kind, the value, and the SHA-256 of both.
func seal(magic string, v any) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("rollback: %w", err)
	}
	raw := append([]byte(magic), body...)
	sum := sha256.Sum256(raw)
	return append(raw, sum[:]...), nil
}

// unseal takes only the bytes that seal gives for what they say.
func unseal(magic string, raw []byte, v any) error {
	body := len(raw) - sha256.Size
	if body < len(magic) || string(raw[:len(magic)]) != magic || sha256.Sum256(raw[:body]) != [sha256.Size]byte(raw[body:]) {
		return fmt.Errorf("%w: it is cut off, damaged, or something else", ErrPaper)
	}
	d := json.NewDecoder(bytes.NewReader(raw[len(magic):body]))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%w: %w", ErrPaper, err)
	}
	if again, err := seal(magic, v); err != nil || !bytes.Equal(again, raw) {
		return fmt.Errorf("%w: it was not written by this program", ErrPaper)
	}
	return nil
}

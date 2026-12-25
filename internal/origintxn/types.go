package origintxn

import (
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	// ErrLost is a memory holder's refusal after a known RAM loss.
	ErrLost = errors.New("origintxn: memory lost its retained frames")
	// ErrBinding is a frame that does not bind the slot it claims.
	ErrBinding = errors.New("origintxn: frame fails its phase binding")
	// ErrRole is a message for a launch that does not play the addressed role.
	ErrRole = errors.New("origintxn: launch does not play the addressed role")
	// ErrUnknown is a message for a grant the role never saw.
	ErrUnknown = errors.New("origintxn: unknown grant")
)

// Kind names one message of the phase exchange or of the request path.
type Kind uint8

const (
	MsgGrant        Kind = iota + 1 // A -> M and A -> O: the phase grant (P1)
	MsgPrepared                     // M -> O: PREPARED_ACCEPT (P2)
	MsgChoice                       // O -> M: synced fragment and choice (P3)
	MsgChoiceAccept                 // M -> A: CHOICE_ACCEPT and its evidence (P4)
	MsgSelection                    // A -> O: the slot selection (P5)
	MsgResult                       // O -> M: synced result and the selection (P6)
	MsgResultAccept                 // M -> A: RESULT_ACCEPT and the result (P7)
	MsgDomain                       // A -> a reader or cache domain: barrier request
	MsgReply                        // A -> the receiving origin: reply to a request
)

// Message is one step between two launches. Frames are exact creator bytes.
// Memory marks a grant addressed to the memory role of To; the other copy of
// the same grant goes to the origin role.
type Message struct {
	Kind     Kind
	From, To record.Launch
	Grant    record.NormalRef
	Frames   [][]byte
	Through  uint64
	Memory   bool
	Domain   record.UUID
	ID       record.TxnID
	Reply    *Reply
}

// State is what a request's anchor index answers.
type State uint8

const (
	Unknown   State = iota // no OPEN session or no claim: nothing was reserved
	Pending                // claimed, not terminal
	Rejected               // protected preflight rejection
	Committed              // protected COMMIT, published
	Aborted                // protected ABORT
	Conflict               // the identity already claims other request bytes
	Retired                // at or below a durable floor, or the session is CLOSED
)

// Reply answers one Execute. Origin is the original durable origin, never
// the retry's receiver; Result names the anchor's protected TxnResult.
type Reply struct {
	ID      record.TxnID
	State   State
	Origin  record.Launch
	Outcome *record.TxnOutcome
	Result  record.NormalRef
}

// Request is one Execute as A receives it from the origin that took it. Session is
// the connection it came on, if the caller knows one: under an Order the end of that
// session takes the request back while nothing of it was granted.
type Request struct {
	Session     record.UUID
	Origin      record.Launch
	Operation   record.UUID
	Original    record.OriginalRequest
	Credentials record.Credentials
}

// Plan is the single resolution of a request against the committed logical
// view: the bound intent and each participant's private redo.
type Plan struct {
	Participants   []record.UUID
	Intent         record.Intent
	Redo           map[record.UUID]record.Redo
	Authorizations []record.Authorization
	Source         record.ObjectID
	Replacement    *record.ObjectID
}

// Planner is the filesystem seam (fsservice implements it, W7). Plan runs
// once per request, after its claim is protected. Install stages one
// participant's protected install in A's logical RAM projection without
// making it visible; Publish is the one atomic visibility advance over every
// staged install; Discard drops the staging of an ABORT.
type Planner interface {
	Plan(id record.TxnID, original record.OriginalRequest, credentials record.Credentials) (Plan, fsapi.TransactionCode)
	Install(id record.TxnID, volume record.UUID, redo record.Redo)
	Publish(id record.TxnID, generation uint64)
	Discard(id record.TxnID)
}

// Log is O's journal: an appended frame is durable only after Sync. After a Sync that
// failed, a later one gives no error only if it covers every frame appended before; a log
// that cannot know that keeps its error, as the service's does.
type Log interface {
	Append(frame []byte) error
	Sync() error
}

// Domain is one reader, cache or view domain whose positive acknowledgement
// the view barrier needs.
type Domain struct {
	ID   record.UUID
	Kind uint8
}

// Bug removes one check, as the Negative profiles of OriginTransactions.tla
// do. It exists for the negative tests only.
type Bug uint8

const (
	BugNone       Bug = iota
	BugPrepare        // COMMIT without the last participant's prepare and install
	BugVisibility     // publish after each participant's install
	BugResult         // reply COMMITTED once the bind is protected
	BugSelf           // name O itself as the memory recipient
)

// Config is A's installed closure and its seams. Streams are A's creator
// positions; a Memory colocated with A shares them. Order and Gate are required: the
// engine gives out no serial itself (order.go).
type Config struct {
	Authority record.NormalAuthority
	Streams   *Streams
	Journals  Journals
	Baseline  record.Hash
	Planner   Planner
	Domains   []Domain
	Bug       Bug
	Order     Order
	Gate      Gate
}

// Ordinary is one single-slot operation outside any transaction, of a chain that is Alone. Build
// returns its grant payload (a kind 3 grant of the ordinary pipeline) for the
// header A reserved; a nil payload means the operation is denied without a
// slot. Done reports the slot's selection, or false without one.
type Ordinary struct {
	Origin    record.Launch
	Volume    record.UUID
	Operation record.UUID
	Build     func(record.TxnSlot) (any, error)
	Done      func(committed bool, selected record.SelectedRef)
}

// Barrier is an ordinary closure barrier: it takes the reservation without a
// slot, captures the selected cut and the visibility generation, and holds
// the reservation until CompleteBarrier.
type Barrier struct {
	Operation record.UUID
	Captured  func(cut *record.SelectedRef, generation uint64)
}

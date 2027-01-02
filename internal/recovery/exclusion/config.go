package exclusion

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

var (
	// ErrNotStopped is the broker's word, for a question, that it has no completed stop of the launch. Only then is a stop
	// asked for. A client gives it for nothing else, least of all for silence.
	ErrNotStopped = errors.New("exclusion: the broker recorded no completed stop of this launch")
	// ErrNotSent: the client knows that nothing left this node, by this call or an earlier one, so the nonce is as good as new.
	ErrNotSent = errors.New("exclusion: nothing was sent to the broker")
	// ErrStillAsked: the time of the call is over, and what it asked still waits for its answer. A later call with the same bytes gets that.
	ErrStillAsked = errors.New("exclusion: the broker has not answered yet, and its answer is still waited for")
	// ErrRefused: the broker's host answered this very call with an error, so nothing of it is under way any more. It says nothing about a guest.
	ErrRefused = errors.New("exclusion: the broker answered with an error")
	// ErrNotUnderstood: the broker could not read this very question, as it is of a build from before that form. A client gives it for no other
	// refusal and never for silence: an older form follows, and "no stop" as the answer to that lets C3 order one.
	ErrNotUnderstood = errors.New("exclusion: the broker is of an older build and cannot read this question")
)

// Broker is a client of the fence broker. It returns when ctx ends. Every error but those above says nothing. No answer
// is trusted for what it says beside a signature, but two: ErrNotStopped and UNKNOWN can at worst cause a stop that a person
// has approved.
type Broker interface {
	// Submit hands a request in, or asks for the state of its operation: the same bytes are one operation.
	Submit(ctx context.Context, request []byte) (Result, error)
	// RecordedStop asks one question, once, in the form that q has. As far as that takes it, the answer can be that the guest or the host started again since.
	RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error)
	// Current is codec.GuardState at the broker, the guard's part of the first check of an attestation.
	Current(ctx context.Context, vm record.UUID, launch codec.NodeLaunch, guard codec.GuardBinding) error
}

// Result is how an operation ended: with an attestation, or UNKNOWN for Reason.
type Result struct {
	Attestation []byte
	Unknown     bool
	Reason      string
}

// Run is one daemon launch that had anything under an authority.
type Run struct {
	Daemon record.Launch
	// Guest is the launch of the guest that the daemon ran in, from its join record (Takeover, part 8, "Whose incarnation the
	// stop names"). It is zero if there is none, or if there are two that differ: then nothing about a guest closes this launch.
	Guest codec.Target
	// Generations are the serving generations and Views the views that it had.
	Generations []record.UUID
	Views       []View
}

// View is one view of a daemon launch.
type View struct {
	ID      record.UUID
	Mounted bool
}

// Orders are what a person approved for an attempt. An error of takeover.WaitFor keeps its name, which says for whom the attempt waits.
type Orders interface {
	// Run is the run whose plan the broker has for this attempt. about is the launch that the broker is to be asked about.
	Run(ctx context.Context, attempt record.UUID, about codec.Target) (record.UUID, error)
	// Stop gives the digest of that plan and the authorization of one stop. earlier are the authorizations that this
	// attempt used for the guest. Each stop needs one of its own.
	Stop(ctx context.Context, o Order, earlier []record.Artifact) (plan record.Hash, authorization record.Artifact, err error)
}

// Order is the stop that is asked for.
type Order struct {
	Attempt, Run             record.UUID
	Target                   codec.Target
	Predecessors, Successors []record.Authority
	Generations, Views       []record.UUID
}

// Floors are the floors of one node (participant.FloorStore at the own one).
type Floors interface {
	Floor(ctx context.Context, vm record.UUID) ([]byte, error)
	Keep(ctx context.Context, vm record.UUID, signed []byte) error
}

// Config is what an Excluder works with. Everything in it is the node's own word or comes from a person, nothing from the
// broker.
type Config struct {
	Asks   *participant.AskStore
	Broker Broker
	// Allowlist are the exact bytes that this node was given. They pin the broker's key and the guests.
	Allowlist []byte
	// Runs are all daemon launches that ever had a right or a view under the authority, of every node: also a C that was
	// started again before anybody took part in a takeover, and a later launch of the lost node. A join record is at another node
	// before a launch gets a right, so the records of the two of the pair, which come with the authority, are this list. If one of them cannot be read, that is an error.
	Runs func(context.Context, record.NormalAuthority, [2]record.Launch) ([]Run, error)
	// Creators are the launches that wrote the frames in the journals and copies of this node under the authority. Each has
	// to be one of Runs. An error if one cannot be read.
	Creators func(context.Context, record.NormalAuthority) ([]record.Launch, error)
	Orders   Orders
	// Ended are the launches under the authority of a node of the pair that ended before the one that runs there now, in the same launch of
	// its guest, as that node says (Takeover part 21, "A daemon that was started again in its guest"). Nil: no node says that of any.
	Ended func(ctx context.Context, a record.NormalAuthority, node record.UUID) ([]Run, error)
	// Floors gives those of a node of the pair.
	Floors func(node record.UUID) (Floors, error)
	Clock  transport.Clock
}

// Limits of the calls. A stop may take the broker 120 s.
const (
	stopTime  = 3 * time.Minute
	shortTime = time.Minute
	// Each question is a new nonce and two records in the log, so they come more and more slowly.
	firstPause   = 30 * time.Second
	mostPause    = time.Hour
	maxQuestions = 1024 // about one guest launch in one attempt
)

// of is a guest launch as one attempt asks about it.
type of struct {
	attempt record.UUID
	target  codec.Target
	again   bool // at I5
}

// Excluder is C3 for the controller of one node.
type Excluder struct {
	cfg    Config
	digest record.Hash
	allow  codec.Allowlist
	key    ed25519.PublicKey
	random io.Reader

	mu        sync.Mutex
	open      map[record.Hash]codec.StopQuestion // by their nonce: stored, and to be sent as they are (ErrNotSent, ErrStillAsked)
	taken     map[record.Hash][]byte             // attestations by the nonce of their request, whose guard nobody was heard about yet
	refused   map[record.Hash]error              // what the broker said to a request, by its nonce, while a question behind that has no answer
	next      map[of]time.Time                   // the earliest next question
	unstopped map[of]bool                        // the broker's last word about the launch was ErrNotStopped
	moved     map[of]*nextLaunch                 // where the guest of a launch is by now, by the last answer about that launch
	joined    map[record.Hash][]record.Launch    // the daemon launches that a proof stands for, by its digest
}

var _ takeover.Excluder = (*Excluder)(nil)

// New reads and asks nothing.
func New(cfg Config) (*Excluder, error) {
	if cfg.Asks == nil || cfg.Broker == nil || cfg.Runs == nil || cfg.Creators == nil || cfg.Orders == nil || cfg.Floors == nil || cfg.Clock == nil {
		return nil, errors.New("exclusion: incomplete configuration")
	}
	allow, err := codec.DecodeAllowlist(cfg.Allowlist)
	if err != nil {
		return nil, fmt.Errorf("exclusion: allowlist: %w", err)
	}
	cfg.Allowlist = slices.Clone(cfg.Allowlist)
	return &Excluder{cfg: cfg, digest: sha256.Sum256(cfg.Allowlist), allow: allow, key: slices.Clone(allow.AttestationKey[:]), random: rand.Reader,
		open: map[record.Hash]codec.StopQuestion{}, taken: map[record.Hash][]byte{}, refused: map[record.Hash]error{}, next: map[of]time.Time{}, unstopped: map[of]bool{}, moved: map[of]*nextLaunch{}, joined: map[record.Hash][]record.Launch{}}, nil
}

// Exclusion is the whole of it for takeover.CloseConfig.
func (e *Excluder) Exclusion() *takeover.Exclusion {
	return &takeover.Exclusion{Step: e, Domains: e.Domains, Proofs: e.Proofs, Verifier: verifier{e}, Look: e.Look, Ended: e.Ended}
}

func (e *Excluder) enrolled(t codec.Target) bool {
	return slices.ContainsFunc(e.allow.Targets, func(x codec.EnrolledTarget) bool { return x.VM == t.VM && x.Node == t.Launch.Node })
}

// nonce is 32 bytes of the system's random source, made of nothing else.
func (e *Excluder) nonce() (h record.Hash, err error) {
	if _, err = io.ReadFull(e.random, h[:]); err == nil && h == (record.Hash{}) {
		err = errors.New("exclusion: the random source gives zeros")
	}
	return h, err
}

package record

// The question what a node has for D1 and D5 of a takeover, and the answer
// (docs/spec/Takeover/18-building-the-controller.md, "9c. What a node says for D1 and D5"; task ad5). Only a
// takeover session carries them. The question stops and writes nothing. The answer is no evidence: it is
// what one node saw in one look.

import "slices"

// The limits of a TakeoverFacts. All together stay far below MaxStepControl.
const (
	MaxFactsAuthority = 256 << 10 // one volume, three nodes, and the longest lineage
	MaxFactsBlocks    = 32
	MaxFactsText      = 128 // a reason
	MaxFactsAnswered  = 1024
	MaxFactsLaunches  = 1024
	MaxFactsJournals  = 1024
	MaxFactsStarts    = 4096 // what a store of starts has room for
)

// TakeoverQuestion is kind 52, controller to node. Ask is as in StepAsk. The authority and the closure of
// the header are those of the asker and ask for nothing: the node says what it has itself.
type TakeoverQuestion struct{ Ask UUID }

// TakeoverFacts is kind 53, node to controller. By is the launch that looked. Only FactsTold has more
// than By and, for some states, Detail.
type TakeoverFacts struct {
	Ask       UUID
	State     uint8 `wire:"enum=1:4"`
	By        Launch
	Authority []byte       `wire:"max=262144"` // EncodeNormalAuthority, empty: the node knows none
	Members   []UUID       `wire:"max=64,sort"`
	Blocks    []FactsBlock `wire:"max=32"`
	Room      bool
	Gate      bool   // it runs with the etcd gate (part 08, T13)
	Etcd      uint64 // the ID of the etcd that this gate saw at its last look, 0 if that failed
	Registry  uint64
	Epoch     uint64
	Term      uint64
	Answered  []UUID        `wire:"max=1024,sort"`
	Launches  []Launch      `wire:"max=1024,sort"`
	Work      []JournalWork `wire:"max=1024"` // each journal and copy there that has any
	Detail    string        `wire:"max=128"`
	// Asks is the highest ask of kind 54 that the node knows (ReportAsk.What). A build from before the field says nothing,
	// which is zero.
	Asks uint8 `wire:"tail"`
	// Activated is the activation that the node keeps on its disk (SeenActivation), nil for none. A node that says one has Asks.
	Activated *SeenActivation `wire:"tail"`
	// Space is what its disks have room for, nil if it does not know all of its journals. A node that says it has Asks.
	Space *FactsSpace `wire:"tail"`
	// Starts are the starts for transactions that it can begin a recovery at, nil if it has no transactions or cannot say it. A node that
	// says them has Asks.
	Starts *FactsStarts `wire:"tail"`
	// Ends show a disk that was set back, nil if the node does not know all of its journals and starts. A node that says them has Asks.
	Ends *FactsEnds `wire:"tail"`
	// Spare is the one node that this one's registry and its fence broker's allowlist have and the authority does not admit: a takeover can
	// take it in. Nil for none, or for a build from before that is said. A node that says one has Asks.
	Spare *UUID `wire:"tail"`
}

// FactsEnds is what a node has of its own journals, and what it knows of those of others. If another node knows more of its journals or
// of its starts than it has itself, its disk was set back.
type FactsEnds struct {
	Starts []UUID       `wire:"max=4096,sort"` // the launches of this node that its disk knows
	Joined []Launch     `wire:"max=1024,sort"` // those of any node that it has a join record of, under the authority
	Own    []JournalEnd `wire:"max=1024"`      // each journal of its own, up to its last frame
	Named  []JournalEnd `wire:"max=1024"`      // of any journal the highest frame that it has a copy of or that a certificate names; none that a recovery wrote
}

// JournalEnd is a journal up to a frame.
type JournalEnd struct {
	Stream  OriginStream
	Through uint64 `wire:"min=1"`
}

// FactsStarts is what a controller needs to know whether both nodes have the start that a survey would begin at.
type FactsStarts struct {
	Agreed *AgreedStart // the last one of the authority of which it noted that all nodes agree, nil for none, also if it is not among Kept
	// Kept are those of the authority from Agreed on at which it could begin, in the order of their slots: all of their files were read and
	// are sound, and its journals have the frame at each of their cuts.
	Kept []AgreedStart `wire:"max=4096"`
	// NoBase says that what the authority began from names a start of one before, and the node does not have it whole. It is needed only as
	// long as no node noted a start of this authority.
	NoBase bool
}

func (s *FactsStarts) check() error {
	for i, x := range s.Kept {
		if i > 0 && x.Serial <= s.Kept[i-1].Serial {
			return failure("FactsStarts.Kept: not in the order of the slots")
		}
	}
	return nil
}

// FactsSpace is what a controller needs to know whether S2 finds room at the other node of the pair, and at this one. It counts blocks
// of a disk, not work: a frame is a file of its own.
type FactsSpace struct {
	// Places are what is asked for its space. None: a promise closed the authority, and nothing is asked any more.
	Places   []FactsPlace  `wire:"max=3"`
	Slots    uint64        // the highest slot that it knows; the next base has room for each
	Report   uint64        // the most that its report brings to the other node
	Journals []JournalWork `wire:"max=1024"` // each journal and copy there with a frame, what a recovery wrote too, in bytes of a disk
}

// FactsPlace is one of them. Wants is without what the other node brings.
type FactsPlace struct {
	Place uint8 `wire:"enum=1:3"`
	Free  uint64
	Wants uint64
}

// The places of a FactsPlace. Each one also wants what goes to those behind it, as all can be of one pool.
const (
	PlaceJournals uint8 = iota + 1
	PlaceControl
	PlaceBeside // the directory of the authority file
)

// maxPlaceBytes is far above what one number of a FactsSpace can be, and no sum of them overflows. Free may be any.
const maxPlaceBytes = 1 << 50

// frameBlocks is more than a file system takes for a frame beside its bytes: it gives whole blocks of 4 KiB.
const frameBlocks = 4 << 10

// DiskOf is what frame counts for in a FactsSpace.
func DiskOf(frame []byte) uint64 { return uint64(len(frame)) + frameBlocks }

func (s *FactsSpace) check() error {
	for i, p := range s.Places {
		if p.Wants > maxPlaceBytes || i > 0 && p.Place <= s.Places[i-1].Place {
			return failure("FactsSpace.Places: too much, or not in their order")
		}
	}
	if s.Slots > maxPlaceBytes>>10 || s.Report > maxPlaceBytes || slices.ContainsFunc(s.Journals, func(j JournalWork) bool { return j.Bytes > maxPlaceBytes }) {
		return failure("FactsSpace: more than any disk has")
	}
	return nil
}

// FactsBlock is one thing at the node that stands against a takeover. The reader takes neither field for
// text that it may show as it is.
type FactsBlock struct {
	Name   string `wire:"min=1,max=64"`
	Reason string `wire:"max=128"`
}

// The states of a TakeoverFacts.
const (
	FactsTold    uint8 = iota + 1
	FactsBusy          // a look at this node still runs, and there is no second one beside it
	FactsRefused       // the asker is no node of the authority here: that is all it is told
	FactsNotSaid       // this node could not look or cannot say it, for the reason in Detail
)

func validateFacts(v TakeoverFacts) error {
	if v.State != FactsTold {
		if len(v.Authority)+len(v.Members)+len(v.Blocks)+len(v.Answered)+len(v.Launches)+len(v.Work) > 0 || v.Room || v.Gate || v.Etcd|v.Registry|v.Epoch|v.Term != 0 || v.Asks != 0 || v.Activated != nil || v.Space != nil || v.Starts != nil || v.Ends != nil || v.Spare != nil {
			return failure("TakeoverFacts.State: facts of a node that told none")
		}
		if v.State == FactsRefused && v.Detail != "" {
			return failure("TakeoverFacts.Detail: at a bare refusal")
		}
		return nil
	}
	switch {
	case v.Detail != "":
		return failure("TakeoverFacts.Detail: beside facts")
	case v.Etcd != 0 && !v.Gate:
		return failure("TakeoverFacts.Etcd: without a gate")
	case v.Registry == 0:
		return failure("TakeoverFacts.Registry: missing")
	case v.Activated != nil && v.Asks == 0:
		return failure("TakeoverFacts.Activated: of a node that knows no ask")
	case v.Activated != nil && v.Activated.check() != nil:
		return v.Activated.check()
	case v.Space != nil && v.Asks == 0:
		return failure("TakeoverFacts.Space: of a node that knows no ask")
	case v.Space != nil && v.Space.check() != nil:
		return v.Space.check()
	case v.Starts != nil && v.Asks == 0:
		return failure("TakeoverFacts.Starts: of a node that knows no ask")
	case v.Starts != nil && v.Starts.check() != nil:
		return v.Starts.check()
	case v.Ends != nil && v.Asks == 0:
		return failure("TakeoverFacts.Ends: of a node that knows no ask")
	case v.Spare != nil && (v.Asks == 0 || !v.Spare.Valid()):
		return failure("TakeoverFacts.Spare: no node, or of a node that knows no ask")
	case len(v.Authority) == 0:
		return nil
	}
	if _, err := DecodeNormalAuthority(v.Authority); err != nil {
		return failure("TakeoverFacts.Authority: " + err.Error())
	}
	return nil
}

// CheckFacts checks an answer against the exact question that it answers: on the same session, in the other
// direction, under the same header, and of the launch that sends it. An answer that another launch looked
// for is none.
func CheckFacts(question, answer NormalControl) (TakeoverFacts, error) {
	q, ok := question.Payload.(TakeoverQuestion)
	a, also := answer.Payload.(TakeoverFacts)
	h, r := question.Header, answer.Header
	switch {
	case !ok || !also:
		return TakeoverFacts{}, failure("takeover facts: not a question and its answer")
	case r != ControlHeader{Authority: h.Authority, Closure: h.Closure, Session: h.Session, Sender: h.Receiver, Receiver: h.Sender}:
		return TakeoverFacts{}, failure("takeover facts: ControlHeader differs")
	case a.Ask != q.Ask:
		return TakeoverFacts{}, failure("takeover facts: TakeoverFacts.Ask differs")
	case a.By != r.Sender:
		return TakeoverFacts{}, failure("takeover facts: TakeoverFacts.By is not the launch that answers")
	}
	return a, nil
}

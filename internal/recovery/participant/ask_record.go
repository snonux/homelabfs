package participant

// The records of the controller's log of its asks (T9, slice 9a, task ad5;
// docs/spec/Takeover/18-building-the-controller.md, "The log of the asks").

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	askMagic = "HFSNASK\x00"
	// maxAskBytes leaves a record room around the largest request or answer that can be sent.
	maxAskBytes = maxRecordBytes + 4096
	// maxAskMembers is that of a closure (transition.AttemptHeader, coord.MaxClosureMembers).
	maxAskMembers = 32
	// maxAskProblem is the bound of a reason in the attempt log.
	maxAskProblem = 128
	// maxAskTold is more than two nodes can tell in one look (record.MaxFactsLaunches).
	maxAskTold = 4096
)

type askKind uint8

const (
	askFound    askKind = iota + 1 // before D2: what D1 found
	askReserved                    // D2 was read back from etcd
	askIntent                      // a request, before its first send
	askNotYet                      // when a key was first told NOT_YET
	askAnswer                      // the first answer under a key
	askGone                        // the launch that was asked is over
	askEnd                         // the whole attempt ended, or holds for good
	askPromises                    // the exact bytes of every promise, before the INTENT of C1
	askClosed                      // FENCE_COMPLETED: one domain of an old launch is closed
	askTold                        // launches under the authority that a node told of, before C4 relies on them
	askBegun                       // before askTold, if D1 has not found all yet: whose attempt it is, and against what
	askSent                        // a request or a question to the fence broker, before it is sent
	askProof                       // what the broker signed, and this node accepted as the answer to one of those
	askUnknown                     // the broker's word that a request ended UNKNOWN
)

// askMinorTold is the version 1.x of the kinds from askTold on. A build that does not know them has to say that the
// record is of a newer one: it would call an unknown kind damage and tell a person to move the log away.
const askMinorTold = 1

// askMinorAgain is that of a question of I5 (Exchange.Again), for the same reason.
const askMinorAgain = 2

func (r askRecord) minor() uint16 {
	if r.Kind == askSent && r.Exchange.Again {
		return askMinorAgain
	}
	return r.Kind.minor()
}

func (k askKind) minor() uint16 {
	if k >= askTold {
		return askMinorTold
	}
	return 0
}

// AskFound is what D1 found, synced before D2 reserves anything. Activations are the revisions of
// etcd's activations of Members, in their order. Pair is A' and B'.
type AskFound struct {
	Controller   record.Launch
	Revision     uint64 // of the controller's registry, and so of every promise of the attempt
	Trigger      transition.Trigger
	Members      []record.UUID
	Predecessors []record.Hash
	Pair         [2]record.Launch
	Activations  []uint64
}

// begins is what an attempt has before D1 found all.
func (f AskFound) begins() AskFound {
	return AskFound{Controller: f.Controller, Members: f.Members, Predecessors: f.Predecessors}
}

// AskReserved is what D2 reserved: the common counters of the attempt, and etcd's revision.
type AskReserved struct{ Epoch, Term, Revision uint64 }

// AskEnd is why an attempt goes no further. Action is AskSuperseded, AskQuarantined or
// AskNeedsOperator. Step and Node are zero if no reply ended it. Floor is what the next attempt has to keep to.
type AskEnd struct {
	Step     uint16
	Node     record.UUID
	Action   AskAction
	Response Response // if the reply was an answer
	Floor    RevisionFloor
	Problem  string
	At       time.Time
}

// askRecord is one file. Only the fields of its kind are set. Step and Node are the key of the kinds
// about one request, and of an end.
type askRecord struct {
	Cluster, Attempt record.UUID
	Ordinal          uint64
	Previous         record.Hash // of the bytes of the record before; zero in the first one
	Kind             askKind
	Found            AskFound
	Reserved         AskReserved
	Step             uint16
	Node             record.UUID
	Request          Request
	Promises         []Close
	Closed           fence.Completion
	Told             []record.Launch
	Exchange         Exchange
	At               time.Time
	Response         Response
	End              AskEnd
}

func (r askRecord) key() transition.Key {
	return transition.Key{Attempt: r.Attempt, Code: r.Step, Instance: r.Node}
}

// keyed: the kind is about the ask of one step at one node.
func (k askKind) keyed() bool { return k >= askIntent && k <= askEnd }

func encodeAsk(r askRecord) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	be := binary.BigEndian
	b := append(append([]byte(nil), r.Cluster[:]...), r.Attempt[:]...)
	b = append(append(be.AppendUint64(b, r.Ordinal), r.Previous[:]...), byte(r.Kind))
	if r.Kind.keyed() {
		b = append(be.AppendUint16(b, r.Step), r.Node[:]...)
	}
	switch r.Kind {
	case askFound:
		b = r.Found.append(b)
	case askReserved:
		b = be.AppendUint64(be.AppendUint64(be.AppendUint64(b, r.Reserved.Epoch), r.Reserved.Term), r.Reserved.Revision)
	case askIntent:
		b = r.Request.appendTo(b)
	case askNotYet:
		b = be.AppendUint64(b, uint64(r.At.UnixNano()))
	case askAnswer:
		b = appendBytes(appendLaunch(b, r.Response.By), r.Response.Answer)
	case askEnd:
		b = r.End.append(b)
	case askPromises:
		b = appendCloses(b, r.Promises)
	case askClosed:
		raw, err := EncodeCompletion(r.Closed)
		if err != nil {
			return nil, err
		}
		b = appendBytes(b, raw)
	case askTold:
		b = be.AppendUint32(b, uint32(len(r.Told)))
		for _, l := range r.Told {
			b = appendLaunch(b, l)
		}
	case askBegun:
		b = r.Found.appendBegun(b)
	case askSent, askProof, askUnknown:
		b = r.appendExchange(b)
	}
	return sealAs(askMagic, r.minor(), b)
}

func (f AskFound) appendBegun(b []byte) []byte {
	b = binary.BigEndian.AppendUint32(appendLaunch(b, f.Controller), uint32(len(f.Members)))
	for _, v := range f.Members {
		b = append(b, v[:]...)
	}
	b = binary.BigEndian.AppendUint32(b, uint32(len(f.Predecessors)))
	for _, p := range f.Predecessors {
		b = append(b, p[:]...)
	}
	return b
}

func (r askRecord) appendExchange(b []byte) []byte {
	x := r.Exchange
	switch r.Kind {
	case askSent:
		kind := byte(1)
		if x.Question {
			kind = 2
		}
		if x.Again {
			kind = 3
		}
		return appendBytes(append(appendTarget(append(b, kind), x.Target), x.Nonce[:]...), x.Sent)
	case askProof:
		return appendBytes(append(b, x.Nonce[:]...), x.Proof)
	}
	return appendBytes(append(b, x.Nonce[:]...), []byte(x.Unknown))
}

func (r *reader) exchange(kind askKind) (x Exchange) {
	switch kind {
	case askSent:
		what := r.u8()
		r.bad = r.bad || what < 1 || what > 3
		return Exchange{Question: what != 1, Again: what == 3, Target: r.target(), Nonce: r.hash(), Sent: r.bytes()}
	case askProof:
		return Exchange{Nonce: r.hash(), Proof: r.bytes()}
	}
	return Exchange{Nonce: r.hash(), Unknown: string(r.bytes())}
}

func (f AskFound) append(b []byte) []byte {
	be := binary.BigEndian
	b = append(be.AppendUint64(appendLaunch(b, f.Controller), f.Revision), byte(f.Trigger))
	b = be.AppendUint32(b, uint32(len(f.Members)))
	for i, v := range f.Members {
		b = be.AppendUint64(append(b, v[:]...), f.Activations[i])
	}
	b = be.AppendUint32(b, uint32(len(f.Predecessors)))
	for _, p := range f.Predecessors {
		b = append(b, p[:]...)
	}
	return appendLaunch(appendLaunch(b, f.Pair[0]), f.Pair[1])
}

// appendTo writes what the key of the record and its cluster do not say already.
func (r Request) appendTo(b []byte) []byte {
	b = append(append(appendLaunch(b, r.To), byte(r.Trigger)), r.Closure[:]...)
	return appendCloses(b, r.Closes)
}

func appendCloses(b []byte, closes []Close) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(closes)))
	for _, c := range closes {
		b = appendBytes(append(b, c.Predecessor[:]...), c.Promise)
	}
	return b
}

func (e AskEnd) append(b []byte) []byte {
	b = appendBytes(appendLaunch(append(b, byte(e.Action)), e.Response.By), e.Response.Answer)
	b = binary.BigEndian.AppendUint64(append(b, e.Floor.Node[:]...), e.Floor.Revision)
	return binary.BigEndian.AppendUint64(appendBytes(b, []byte(e.Problem)), uint64(e.At.UnixNano()))
}

// decodeAsk accepts only bytes that encodeAsk writes.
func decodeAsk(b []byte) (askRecord, error) { return decode(askMagic, b, readAsk, encodeAsk) }

func readAsk(r *reader) askRecord {
	a := askRecord{Cluster: r.uuid(), Attempt: r.uuid(), Ordinal: r.u64(), Previous: r.hash(), Kind: askKind(r.u8())}
	if a.Kind.keyed() {
		a.Step, a.Node = r.u16(), r.uuid()
	}
	switch a.Kind {
	case askFound:
		a.Found = r.found()
	case askReserved:
		a.Reserved = AskReserved{Epoch: r.u64(), Term: r.u64(), Revision: r.u64()}
	case askIntent:
		a.Request = Request{Cluster: a.Cluster, Key: a.key(), To: r.launch(), Trigger: transition.Trigger(r.u8()), Closure: r.uuid(), Closes: r.closes()}
	case askNotYet:
		a.At = r.time()
	case askAnswer:
		a.Response = Response{By: r.launch(), Answer: r.bytes()}
	case askEnd:
		a.End = AskEnd{Step: a.Step, Node: a.Node, Action: AskAction(r.u8()), Response: Response{By: r.launch(), Answer: r.bytes()},
			Floor: RevisionFloor{Node: r.uuid(), Revision: r.u64()}, Problem: string(r.bytes()), At: r.time()}
	case askPromises:
		a.Promises = r.closes()
	case askClosed:
		var err error
		a.Closed, err = DecodeCompletion(r.bytes())
		r.bad = r.bad || err != nil
	case askTold:
		for range r.count(32) {
			a.Told = append(a.Told, r.launch())
		}
	case askBegun:
		a.Found.Controller = r.launch()
		for range r.count(16) {
			a.Found.Members = append(a.Found.Members, r.uuid())
		}
		for range r.count(32) {
			a.Found.Predecessors = append(a.Found.Predecessors, r.hash())
		}
	case askSent, askProof, askUnknown:
		a.Exchange = r.exchange(a.Kind)
	}
	return a
}

func (r *reader) closes() (out []Close) {
	for range r.count(36) {
		out = append(out, Close{Predecessor: r.hash(), Promise: r.bytes()})
	}
	return out
}

func (r *reader) time() time.Time { return time.Unix(0, int64(r.u64())) }

func (r *reader) found() AskFound {
	f := AskFound{Controller: r.launch(), Revision: r.u64(), Trigger: transition.Trigger(r.u8())}
	for range r.count(24) {
		f.Members, f.Activations = append(f.Members, r.uuid()), append(f.Activations, r.u64())
	}
	for range r.count(32) {
		f.Predecessors = append(f.Predecessors, r.hash())
	}
	f.Pair = [2]record.Launch{r.launch(), r.launch()}
	return f
}

// check looks at one record alone; whether it may follow the others is askAttempt.allows.
func (r askRecord) check() error {
	switch {
	case !r.Cluster.Valid() || !r.Attempt.Valid() || r.Ordinal == 0 || (r.Ordinal == 1) != (r.Previous == record.Hash{}):
		return corrupt("ask identity")
	case r.Kind < askFound || r.Kind > askUnknown || r.Ordinal == 1 && r.Kind != askFound && r.Kind != askBegun || r.Ordinal != 1 && r.Kind == askBegun:
		return corrupt("ask kind")
	case r.Kind.keyed() && (!isStep(r.Step) || !r.Node.Valid()) && !r.ofNoReply():
		return corrupt("ask key")
	}
	switch r.Kind {
	case askFound:
		return r.Found.check()
	case askReserved:
		if v := r.Reserved; v.Epoch == 0 || v.Term == 0 || v.Revision == 0 || v.Revision > math.MaxInt64 {
			return corrupt("ask reservation")
		}
	case askIntent:
		if err := r.Request.check(); err != nil || r.Request.Cluster != r.Cluster || r.Request.Key != r.key() || !r.Request.Closure.Valid() {
			return corrupt("ask request")
		}
	case askNotYet:
		if !validTime(r.At) {
			return corrupt("ask time")
		}
	case askAnswer:
		if !validLaunch(r.Response.By) || len(r.Response.Answer) == 0 {
			return corrupt("ask answer")
		}
	case askEnd:
		return r.checkEnd()
	case askPromises:
		if checkCloses(r.Promises, r.Attempt, true) != nil {
			return corrupt("ask promises")
		}
	case askTold:
		if len(r.Told) == 0 || len(r.Told) > maxAskTold || slices.ContainsFunc(r.Told, func(l record.Launch) bool { return !validLaunch(l) }) {
			return corrupt("ask launches")
		}
	case askBegun:
		return r.Found.checkBegun()
	case askSent:
		return checkSent(r.Attempt, r.Exchange)
	case askProof, askUnknown:
		x := r.Exchange
		if x.Nonce == (record.Hash{}) || (r.Kind == askProof) != (len(x.Proof) != 0) || (r.Kind == askUnknown) != (x.Unknown != "") || x.Unknown != askProblem(x.Unknown) {
			return corrupt("answer of the broker")
		}
	}
	return nil
}

// ofNoReply is an end that the controller or a person made.
func (r askRecord) ofNoReply() bool {
	return r.Kind == askEnd && r.Step == 0 && r.Node == (record.UUID{}) && len(r.End.Response.Answer) == 0 && r.End.Floor == (RevisionFloor{})
}

func validTime(t time.Time) bool { return !t.IsZero() && t.UnixNano() > 0 }

func (r askRecord) checkEnd() error {
	e := r.End
	switch {
	case e.Step != r.Step || e.Node != r.Node:
		return corrupt("ask end of another key")
	case e.Action != AskSuperseded && e.Action != AskQuarantined && e.Action != AskNeedsOperator || !validTime(e.At):
		return corrupt("ask end")
	case validLaunch(e.Response.By) != (len(e.Response.Answer) != 0) || !validLaunch(e.Response.By) && e.Response.By != (record.Launch{}):
		return corrupt("ask end answer")
	case e.Floor.Node.Valid() != (e.Floor.Revision > 0) || !e.Floor.Node.Valid() && e.Floor.Node != (record.UUID{}):
		return corrupt("ask end registry floor")
	case len(e.Problem) > maxAskProblem || e.Problem != askProblem(e.Problem):
		return corrupt("ask end reason")
	}
	return nil
}

func (f AskFound) check() error {
	if err := f.checkBegun(); err != nil {
		return err
	}
	switch {
	case f.Revision == 0 || f.Trigger != transition.TriggerSequencer && f.Trigger != transition.TriggerCold:
		return corrupt("ask attempt")
	case len(f.Activations) != len(f.Members):
		return corrupt("ask volumes")
	case !validLaunch(f.Pair[0]) || !validLaunch(f.Pair[1]) || f.Pair[0].Node == f.Pair[1].Node:
		return corrupt("ask pair")
	}
	for _, a := range f.Activations {
		if a == 0 || a > math.MaxInt64 {
			return corrupt("ask activation")
		}
	}
	return nil
}

func (f AskFound) checkBegun() error {
	switch {
	case !validLaunch(f.Controller):
		return corrupt("ask attempt")
	case len(f.Members) == 0 || len(f.Members) > maxAskMembers || !rising(f.Members) || !f.Members[0].Valid():
		return corrupt("ask volumes")
	case len(f.Predecessors) == 0 || len(f.Predecessors) > maxCloses || f.Predecessors[0] == (record.Hash{}) ||
		!slices.IsSortedFunc(f.Predecessors, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) }) ||
		len(slices.Compact(slices.Clone(f.Predecessors))) != len(f.Predecessors):
		return corrupt("ask predecessors")
	}
	return nil
}

func rising(ids []record.UUID) bool {
	for i := 1; i < len(ids); i++ {
		if bytes.Compare(ids[i-1][:], ids[i][:]) >= 0 {
			return false
		}
	}
	return true
}

// askProblem makes s a reason that the attempt log takes too: printable ASCII, and not too long.
func askProblem(s string) string {
	b := []byte(s[:min(len(s), maxAskProblem)])
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '?'
		}
	}
	return string(b)
}

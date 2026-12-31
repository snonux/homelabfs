package fencebroker

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// OpenOperation is what the records say about an operation that has not ended.
type OpenOperation struct {
	Request  record.Hash
	Target   codec.Target
	Run      record.UUID
	Recovery record.UUID
	Step     Step // 0: accepted, but no start was stored
	Attempts uint8
	Started  time.Time // zero at step 0
	// Exit says that the end of the guest is recorded and the operation not completed.
	Exit bool
	// Proof says that the proof of that exit is stored too, exactly as a broker would sign it: it needs
	// its plan to be completed, and no look (Broker.sign).
	Proof bool
	// Other names what the request was accepted under and this store or build does not have: a
	// recorded exit cannot be completed then (Broker.bind). It is empty if nothing differs, else
	// OtherAllowlist, OtherPolicy or OtherBoth.
	Other string
	// Over says that EndExpired would end it at now, unless Exit.
	Over bool
	// Left is what is left of its time at now. That of a recorded exit does not
	// matter: it counts from the start of the next broker.
	Left time.Duration

	req codec.Request
}

// Planned says whether plans hold the plan of the operation, which a recorded exit needs to be completed.
func (o OpenOperation) Planned(plans []Plan) error {
	_, err := planned(plans, o.req)
	return err
}

// Asked is the request as it was accepted.
func (o OpenOperation) Asked() codec.Request { return o.req }

// Planned says whether plans hold exactly the plan that a request names, as the broker asks before all else.
func Planned(plans []Plan, req codec.Request) error {
	_, err := planned(plans, req)
	return err
}

// Obstacle says why a run that has no Authorizer and no inventory must leave the operation alone, or nothing. That the
// records of the guest agree and that the plan of an exit is there is asked elsewhere.
func (o OpenOperation) Obstacle() string {
	switch {
	case o.Other != "":
		return "it was accepted under another " + o.Other
	case o.Exit && !o.Proof:
		return "its exit is recorded and its proof is not stored: only broker-run may ask for it, with the inventory and the approval of that stop"
	}
	return ""
}

// StepOf returns the step of a stored operation, for whoever only looks.
func StepOf(s Reader, request record.Hash) (Step, error) {
	op, err := readOperation(s, request)
	return op.state.Step, err
}

// Requests are all requests that were ever accepted.
func Requests(s Reader) (out []codec.Request, err error) {
	ops, err := readOperations(s)
	for _, op := range ops {
		out = append(out, op.req)
	}
	return out, err
}

// Settled reports whether a broker answers this request without a look at the inventory or the Authorizer that could end in a stop: its
// operation has ended, or a later start of the guest or a completed stop already says that its launch is over. No document is worth a wait then.
func Settled(s Reader, raw []byte) (bool, error) {
	d := record.Hash(sha256.Sum256(raw))
	switch op, err := readOperation(s, d); {
	case err == nil:
		return !op.open, nil
	case !errors.Is(err, ErrNotFound):
		return false, err
	}
	req, err := decodeRequest(raw)
	if err != nil {
		return true, nil // no document makes one of it
	}
	v, err := checkVM(s, req.Target.VM)
	if err != nil {
		return false, err
	}
	return v.over(req.Target) != nil || slices.ContainsFunc(v.ops, func(op stored) bool {
		return op.state.Step == StepCompleted && op.req.Target == req.Target
	}), nil
}

// What OpenOperation.Other says. The allowlist is part of the store, the policy of the build.
const (
	OtherAllowlist = "allowlist"
	OtherPolicy    = "policy"
	OtherBoth      = "allowlist and policy"
)

func otherThan(req codec.Request, allowlist record.Hash) string {
	list, policy := req.AllowlistSHA256 != allowlist, req.PolicySHA256 != codec.PolicyDigest()
	switch {
	case list && policy:
		return OtherBoth
	case list:
		return OtherAllowlist
	case policy:
		return OtherPolicy
	}
	return ""
}

// OpenOperations returns the open operations in s at now, and the newest time that any record
// holds, for whoever only looks. It writes nothing. Whether the records of a guest
// agree is asked by CheckRecords; no broker ends an operation if they do not.
func OpenOperations(s Reader, now time.Time) (open []OpenOperation, newest time.Time, err error) {
	audits, err := readAudits(s)
	if err != nil {
		return nil, newest, err
	}
	ops, err := readOperations(s)
	if err != nil {
		return nil, newest, err
	}
	raw, err := s.Get(AllowlistPath)
	if err != nil {
		return nil, newest, err
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return nil, newest, fmt.Errorf("%w: allowlist: %w", ErrCorrupt, err)
	}
	later := func(t record.Time) {
		if t := goTime(t); t.After(newest) {
			newest = t
		}
	}
	for _, a := range audits {
		later(a.Time)
	}
	for _, op := range ops {
		st := op.state
		if st.Step != 0 {
			later(st.Started)
			later(st.Observed)
		}
		if !op.open {
			continue
		}
		o := OpenOperation{Request: op.digest, Target: op.req.Target, Run: op.req.Run, Recovery: op.req.Recovery,
			Step: st.Step, Attempts: st.Attempts, Exit: st.Step == StepObserved, Left: TotalBudget, req: op.req}
		o.Other = otherThan(op.req, sha256.Sum256(raw))
		if o.Exit {
			if o.Proof, err = proofStored(s, op, allow.AttestationKey); err != nil {
				return nil, newest, err
			}
		}
		if st.Step != 0 {
			o.Started = goTime(st.Started)
			o.Left = max(0, o.Started.Add(TotalBudget).Sub(now.Round(0)))
			o.Over = now.Before(o.Started) || o.Left == 0 // as Broker.over
		}
		open = append(open, o)
	}
	return open, newest, nil
}

// proofStored reports whether the store holds the bytes that Broker.sign would sign for the recorded exit op. Of
// any other proof it says no: a broker would look again.
func proofStored(s Reader, op stored, key [32]byte) (bool, error) {
	t, guard, ok, err := readTombstone(s, op.req.Target.VM)
	if errors.Is(err, ErrIncident) || err == nil && (!ok || t.Revision != op.state.GuardRevision || !t.revokes(op.req.Target.Launch)) {
		return false, nil // CheckRecords says so
	}
	if err != nil {
		return false, err
	}
	raw, err := s.Get(requestPath(op.digest))
	if err != nil {
		return false, err
	}
	want := attestationBody(raw, op.req, op.state, guard)
	names, err := s.List("attest/")
	if err != nil {
		return false, err
	}
	for _, n := range names {
		signed, err := s.Get(n)
		if err != nil {
			return false, err
		}
		a, err := codec.OpenAttestation(signed, key[:])
		if err == nil && n == attestPath(sha256.Sum256(signed)) && reflect.DeepEqual(a.Body, want) {
			return true, nil
		}
	}
	return false, nil
}

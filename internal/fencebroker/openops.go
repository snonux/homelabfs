package fencebroker

import (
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
	// Exit says that the end of the guest is recorded and only the proof is missing.
	Exit bool
	// Over says that EndExpired would end it at now, unless Exit.
	Over bool
	// Left is what is left of its time at now. That of a recorded exit does not
	// matter: it counts from the start of the next broker.
	Left time.Duration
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
			Step: st.Step, Attempts: st.Attempts, Exit: st.Step == StepObserved, Left: TotalBudget}
		if st.Step != 0 {
			o.Started = goTime(st.Started)
			o.Left = max(0, o.Started.Add(TotalBudget).Sub(now.Round(0)))
			o.Over = now.Before(o.Started) || o.Left == 0 // as Broker.over
		}
		open = append(open, o)
	}
	return open, newest, nil
}

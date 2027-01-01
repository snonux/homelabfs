package canary

import (
	"errors"
	"os"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

// Case is a line of the report.
type Case struct {
	ID       string    `json:"id"`
	Result   Result    `json:"result"`
	Attempt  int       `json:"attempt,omitempty"`
	Ended    time.Time `json:"ended,omitzero"`
	Why      string    `json:"why,omitempty"`
	Shows    string    `json:"shows,omitempty"` // only what has passed shows anything
	NotShown []string  `json:"does_not_show,omitempty"`
}

// Report is what a run has shown, and what it has not.
type Report struct {
	Run   string `json:"run"`
	Site  string `json:"site_sha256"`
	Cases []Case `json:"cases"`
}

// Report looks at the state of the run and at that of its power-off, and at no machine.
func (r *Runner) Report() (rep Report, err error) {
	if err := r.open(false); err != nil {
		return rep, err
	}
	defer func() { err = errors.Join(err, r.lock.Close()) }()
	rep = Report{Run: r.state.Run, Site: r.state.Site}
	for _, e := range []Exercise{Deploy, Restore, Load, Fence} {
		begun := false
		for _, x := range r.state.Records {
			if x.Exercise != e {
				continue
			}
			begun = true
			c := Case{ID: string(e), Result: x.Result, Attempt: x.Attempt, Ended: x.Ended, Why: x.Why}
			if x.Result != Pass {
				rep.Cases = append(rep.Cases, c)
				continue
			}
			p, err := PlanOf(r.Site, e, x.Attempt)
			if err != nil {
				return rep, err
			}
			if is, err := p.Hash(); err != nil || is != x.Plan {
				c.Why = "it was done by another build of this tool, which knows what it showed"
			} else {
				c.Shows, c.NotShown = p.Shows, p.NotShown
			}
			if i := slices.IndexFunc(x.Steps, func(d Done) bool { return d.Name == "owner-lives" }); i >= 0 && x.Steps[i].Said != "runs" {
				c.Why = "nobody saw what the daemon of the owner would have confirmed later: it had ended by itself behind the cut"
				if x.Steps[i].Said == "unseen" {
					c.Why = "nobody saw what the daemon of the owner would have confirmed later: its guest was stopped before this tool had looked"
				}
			}
			rep.Cases = append(rep.Cases, c)
		}
		if !begun {
			rep.Cases = append(rep.Cases, Case{ID: string(e), Result: NotRun})
		}
	}
	rep.Cases = append(rep.Cases, r.power(),
		Case{ID: "K01-K05", Result: NotRun, Why: "Kubernetes has its own tool, tools/cloud/csi_vms.py, and runbook 03"},
		Case{ID: "host-loss", Result: NotRun, Why: "no script here cuts the power of a physical host; what the loss of a guest shows is in docs/lab/Runbooks/06-takeover.md, section 4"})
	return rep, nil
}

func (r *Runner) power() Case {
	c := Case{ID: "power", Result: NotRun}
	if r.Site.Power == nil {
		return c
	}
	s, err := powercycle.ReadState(r.Site.Power.StateDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.Result, c.Why = Incomplete, err.Error()
		}
		return c
	}
	drained, unclean := s.Drain()
	switch {
	case s.Run != r.Site.derived("power"):
		c.Why = "that state is of another run"
	case s.Manifest != r.state.Values["power_manifest"]:
		c.Result, c.Why = Incomplete, "that power-off had another manifest than the one that this tool wrote"
	case len(unclean) != 0:
		c.Result, c.Why = Fail, "this was no clean power-off: "+unclean[0]
	case !s.Done || s.Phase != powercycle.Serving || len(s.Verified) == 0:
		c.Result, c.Why = Incomplete, "it is at "+string(s.Phase)
	case !drained || s.Parts[r.Site.Volume] == nil:
		c.Result, c.Why = Incomplete, "nothing says that every write was on three disks"
	default:
		c.Result, c.Ended = Pass, s.Since
		c.Shows = "clients, daemons, etcd and guests ended in order with every write on three disks, started again in order, and a client found all that was confirmed to it"
		c.NotShown = []string{"a real loss of power"}
	}
	return c
}

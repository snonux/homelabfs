package smokeadapter

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// collect is the last look at the whole run, after L09 or after the step that failed. It sends
// only reads, and it writes no record of its own. What it cannot prove for one volume does not
// keep it from the others.

// gathered is what collect knows of one volume. It has findings of its own, so that a doubt
// about one volume does not stop the questions about another.
type gathered struct {
	req    labrunner.SmokeRequest // of this volume
	v      labrunner.SmokeVolume
	f      findings
	t      *Transport // nil if a machine is not the one of the plan
	ledger ledgerView
	// checkpoint is the slot that L07 found, or 0.
	checkpoint uint64
	// oracleDigest is what L07 had there.
	oracleDigest string
	// asks are the nodes that have the candidate installed: only that program is started.
	asks map[string]bool
	// serves is true if the owner's daemon answered and is the recorded one.
	serves bool
}

func newFindings() findings {
	return findings{needed: map[string][]string{}, observed: map[string]map[string]any{}, missing: map[string][]string{}}
}

// take adds the findings about volume to f.
func (f findings) take(volume string, g findings) {
	for check, subjects := range g.needed {
		for _, s := range subjects {
			f.needs(check, volume+" "+s)
		}
	}
	for check, seen := range g.observed {
		for s, what := range seen {
			_ = f.note(check, volume+" "+s, what, nil)
		}
	}
	for check, why := range g.missing {
		for _, w := range why {
			f.missing[check] = append(f.missing[check], volume+" "+w) // cut already
		}
	}
}

// timeFor says why a question must not be sent any more, or nothing. A command that the time
// limit ends has no certain end, and then there would be no receipt at all.
func timeFor(ctx context.Context, seconds int) error {
	if end, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(end) < time.Duration(seconds)*time.Second {
		return refused("%w: it needs %d s", errNoTime, seconds)
	}
	return nil
}

// collect reads the controller's records first, for which no machine is needed. Then it asks
// the machines of every volume the short questions, and only then the replicas, which can take
// all the time that is left. If the end of a read is unknown there is no receipt, as everywhere.
func (a adapter) collect(ctx context.Context, req labrunner.SmokeRequest, f findings, _ *labrunner.SmokeReceipt) error {
	f.needs("operation-history", "runner")
	steps, err := journalSteps(req)
	_ = f.note("operation-history", "runner", steps, err)
	foreignRecords(req, f)
	var all []*gathered
	defer func() {
		for _, g := range all {
			if g.t != nil {
				_ = g.t.Close()
			}
		}
	}()
	for i, v := range req.Plan.Live.Volumes {
		one := req
		one.Volume = v.ID
		g := &gathered{req: one, v: v, f: newFindings(), asks: map[string]bool{}}
		all = append(all, g)
		g.checksums()
		g.history()
		if err := a.gather(ctx, g, req.Plan.Targets[i]); err != nil {
			return fmt.Errorf("%s: %w", v.ID, err)
		}
	}
	for i, g := range all {
		if err := a.positions(ctx, g, len(all)-i); err != nil {
			return fmt.Errorf("%s: %w", g.v.ID, err)
		}
		f.take(g.v.ID, g.f)
	}
	return nil
}

// gather asks for the versions and the health of one volume. An error is uncertain.
func (a adapter) gather(ctx context.Context, g *gathered, target labrunner.Target) error {
	v, f, running := g.v, g.f, g.v.Owner+" running daemon"
	f.needs("versions", v.Guest, v.Owner, running)
	for name := range otherReplicas(v) {
		f.needs("versions", name)
	}
	if a.health == nil {
		f.lacks("health", noFacts)
	} else {
		f.needs("health", v.Owner)
	}
	if err := timeFor(ctx, keepSeconds); err != nil {
		f.lacks("versions", "no machine was asked: "+err.Error())
		return nil
	}
	var err error
	if g.t, err = a.connect(ctx, g.req, v, "connection", f); g.t == nil {
		return err
	}
	guest, err := g.t.guestVersions(ctx, target)
	if err := f.note("versions", v.Guest, guest, err); err != nil {
		return err
	}
	if err := g.installed(ctx, v.Owner); err != nil {
		return err
	}
	for name := range otherReplicas(v) {
		if err := g.installed(ctx, name); err != nil {
			return err
		}
	}
	if !g.asks[v.Owner] {
		return nil // the next commands are this binary's
	}
	if err := timeFor(ctx, keepSeconds); err != nil {
		f.lacks("versions", running+": "+err.Error())
		return nil
	}
	daemon, err := a.askDaemon(ctx, g.t, v, func(err error) bool { return err != nil })
	if err == nil {
		err = daemon.build(candidate(g.req.Plan))
		if m, merr := readMade(g.req); merr == nil { // without the record checksums is open
			err = errors.Join(err, daemon.mine(m))
		}
		g.serves = err == nil
	}
	if err := f.note("versions", running, daemon.NFS.BinarySHA256, err); err != nil {
		return err
	}
	if a.health == nil {
		return nil
	}
	if err := timeFor(ctx, keepSeconds); err != nil {
		f.lacks("health", v.Owner+": "+err.Error())
		return nil
	}
	seen, err := a.health(ctx, g.t, v)
	return f.note("health", v.Owner, seen, err)
}

// installed looks at the system and the installed program of a storage host.
func (g *gathered) installed(ctx context.Context, name string) error {
	on := machineOf(g.v, name)
	err := timeFor(ctx, keepSeconds)
	if err == nil && on != Host { // connect looked at the owner
		err = g.t.CheckSystem(ctx, on)
	}
	if err != nil {
		return g.f.note("versions", name, nil, err)
	}
	host, err := g.t.versionsOn(ctx, on, candidate(g.req.Plan))
	g.asks[name] = err == nil
	return g.f.note("versions", name, host, err)
}

// newestOf looks for the owner's newest slot, again and again while it does not answer. It
// begins at L07's checkpoint, because each question can take the node some seconds.
func (a adapter) newestOf(ctx context.Context, g *gathered, m made) (admin.ReplicaInspection, error) {
	var shown admin.ReplicaInspection
	var why error
	for {
		var err error
		if shown.Slot == 0 && g.checkpoint != 0 {
			if shown, err = g.t.inspect(ctx, g.v, m, g.v.Owner, g.checkpoint); err != nil {
				shown = admin.ReplicaInspection{} // it can be about another slot
			} else if shown.Digest != g.oracleDigest {
				return shown, refused("at L07's checkpoint %d it has the digest %s now, L07 had %s", shown.Slot, shown.Digest, g.oracleDigest)
			}
		}
		if err == nil || notThere(err, 0) { // behind the checkpoint: then from the first slot
			shown, err = g.t.newest(ctx, g.v, m, g.v.Owner, shown)
		}
		if why = reason(why, err); !a.again(ctx, why) {
			return shown, why
		}
	}
}

// positions asks every replica of one volume for the newest slot of the owner. L09 wrote after
// L07, so that slot is a later one than L07's checkpoint. sharing volumes, this one too, still
// have to be asked: each gets its part of the time, because a node that is behind is asked again
// and again.
func (a adapter) positions(ctx context.Context, g *gathered, sharing int) error {
	const check = "replication-positions"
	v, f := g.v, g.f
	m, err := readMade(g.req)
	if err == nil {
		err = m.nodesOf(v)
	} else if v.Formation == nil {
		err = refused("%s", noNodes)
	}
	if err != nil {
		f.lacks(check, "nobody was asked: "+err.Error())
		return nil
	}
	f.needs(check, v.Replicas...)
	if g.t == nil || !g.serves {
		f.lacks(check, "nobody was asked: "+v.Owner+" does not say its newest slot, see versions")
		return nil
	}
	if end, ok := ctx.Deadline(); ok {
		part := max(time.Until(end)/time.Duration(sharing), (askSeconds+10)*time.Second)
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, part)
		defer cancel()
	}
	at, err := a.newestOf(ctx, g, m)
	if err != nil {
		return f.note(check, v.Owner, at, err)
	}
	if at.Slot < g.checkpoint || at.Slot == g.checkpoint && g.ledger.wrote("L09") {
		f.lacks(check, fmt.Sprintf("%s: its newest slot is %d, L07 had %d and L09 wrote after that", v.Owner, at.Slot, g.checkpoint))
	}
	asked := v
	asked.Replicas = nil
	for _, name := range v.Replicas {
		if g.asks[name] {
			asked.Replicas = append(asked.Replicas, name)
		} else {
			f.lacks(check, name+": not asked, its installed program is not known to be the candidate")
		}
	}
	points, err := a.askAll(ctx, g.t, asked, m, at.Slot, check, f)
	if err != nil {
		return err
	}
	for _, p := range points {
		if p.Digest != at.Digest {
			f.lacks(check, fmt.Sprintf("%s: its digest at slot %d is %s, %s has %s", p.Node, at.Slot, p.Digest, v.Owner, at.Digest))
		}
	}
	return nil
}

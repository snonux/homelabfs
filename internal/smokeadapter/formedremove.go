package smokeadapter

import (
	"context"
	"path"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The removal of a volume on three nodes, in a clean L10 whose other checks are all proven. The
// script is that of a volume of one node (remove.go) with other names in it, once on each node.
// Nothing is removed anywhere before all three daemons have ended normally, all three logs are
// copied, and a look on every node found exactly what create and the daemon made. The owner's
// node goes last. No file of the operator is touched, and the daemons write nothing in etcd.

// ofThreeNodes is what one of them has. The daemon holds a lock on normal-journal while it
// runs. journal-ends-v1 it writes at its end, but not if its last calls failed, as they do on
// node A, whose peers stop before it.
func ofThreeNodes(role string) keptPlace {
	k := keptPlace{
		root: labrunner.SmokeFormedRoot, lock: `$c/$5/normal-journal`, own: []string{`$c/$5/normal-journal`, `$c/$5/incarnations`},
		host:    []string{"config.json", "daemon.log", "cluster.json", "identity.json", authorityFile},
		control: []string{"authority", "cluster.json", "incarnations", "node.json", "normal-journal", "replication-admin.audit.jsonl"},
		maybe:   []string{"journal-ends-v1"},
	}
	if role == "a" { // joinNodes collects the identities there
		k.host = append(k.host, "a.json", "b.json", "c.json")
	}
	return k
}

// removableBody is the look of removeBody alone, before any removal has begun. It changes
// nothing. The arguments are the same.
func (k keptPlace) removableBody() string {
	return k.lookBody(`[ "$b" ] && no volume that is whole; `)
}

// removeSeconds is what one look or removal may take. None is sent with less time for it and
// for all that must follow, since a removal that the time limit cuts has no certain end. An
// emulated FreeBSD VM took 3 s for 1,100 files.
const removeSeconds = 30

// formedRemoval is what the script of a node is called with.
type formedRemoval struct {
	formed
	place keptPlace
	args  []string
	Log   keptLog `json:"log"`
}

// removeFormed stops, looks and removes. commands are those of earlier steps.
func (t *Transport) removeFormed(ctx context.Context, v labrunner.SmokeVolume, m made, commands commandEnds, f findings, r *labrunner.SmokeReceipt) error {
	const check = "volume-deleted"
	failed, err := t.stopNodes(ctx, v, m, commands, check, f)
	for _, n := range failed {
		_ = f.note(check, n.name+" stop", nil, refused("an earlier L10 could not stop this daemon normally"))
	}
	if err != nil || f.open(check) {
		return err
	}
	nodes, err := t.removableNodes(ctx, v, m, check, f)
	if err != nil || f.open(check) {
		return err
	}
	if err := t.unmounted(ctx, v); err != nil {
		return f.note(check, v.Guest, nil, err)
	}
	for i, n := range nodes {
		err := enoughFor(ctx, len(nodes)-i)
		if err == nil {
			name := n.command("remove")
			_, err = t.script(ctx, n.on, script{name: name, body: n.place.removeBody(name), args: n.args, effects: true})
		}
		if err := f.note(check, n.name, n, err); err != nil || f.open(check) {
			return err
		}
	}
	r.VolumeDeleted = true
	return nil
}

// removableNodes looks at every node and copies its daemon's log.
func (t *Transport) removableNodes(ctx context.Context, v labrunner.SmokeVolume, m made, check string, f findings) ([]formedRemoval, error) {
	name := path.Base(v.ControlDir(t.req.Plan.RunID))
	var nodes []formedRemoval
	for _, n := range formedNodes(v) {
		q := formedRemoval{formed: n, place: ofThreeNodes(n.role)}
		file := "smoke-daemon." + v.ID + ".log"
		if n.on != Host {
			file = "smoke-daemon." + v.ID + "." + n.role + ".log"
		}
		err := t.sameNode(ctx, v, n.on, m.VolumeID, m.Nodes[n.name])
		if err == nil {
			q.Log, err = t.keepLog(ctx, v, n.on, file)
		}
		if err == nil {
			q.args = []string{t.req.Plan.RunID, v.ID, m.MarkSHA256, m.recorded(n).ConfigSHA256, name, m.VolumeID, q.Log.SHA256}
			err = enoughFor(ctx, 1)
		}
		if err == nil {
			_, err = t.script(ctx, n.on, script{name: "removable", body: q.place.removableBody(), args: q.args})
		}
		if err := f.note(check, n.name+" look", q, err); err != nil || f.open(check) {
			return nil, err
		}
		nodes = append(nodes, q)
	}
	return nodes, nil
}

// enoughFor refuses to begin the first of n looks or removals without time for all of them.
func enoughFor(ctx context.Context, n int) error {
	left, err := remoteSeconds(ctx)
	if err == nil && left < n*removeSeconds {
		err = refused("nothing was sent: %d s are left of the step, and %d nodes may take %d each", left, n, removeSeconds)
	}
	return err
}

package smokeadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// Slice A6: L07 and L08 ask every node of the volume what its own replica has at one slot
// (docs/Live-smoke-tests.md, "How the adapter asks"). They write nothing anywhere.

const (
	// inspectSeconds is what one question may take on its machine: the daemon's 30 s and the
	// command's own few (internal/admin). It is not asked with less time left, because a
	// command that the time limit ends has no certain end.
	inspectSeconds = 40
	askSeconds     = reserveSeconds + inspectSeconds
	// maxSlot is where the search for the newest slot gives up. The lab mount has 64.
	maxSlot = 1 << 16
	// notPublished is how a daemon says that a slot is behind the newest one (errViewBehind in
	// internal/normalnode), at the beginning of its reason: inside another error it is the
	// story of a rebuild that ended for that other reason. Every other error says nothing about the slot.
	// TestReplicaInspectThreeDaemons in internal/daemoncli holds the daemon to it.
	notPublished = "replica inspection: normalnode: A has not published this slot"
	// publishedNone ends that text if the daemon shows no slot at all.
	publishedNone = "and A published none"
	noNodes       = "create made a volume of one node, and no record names the nodes of a shared one"
)

// errForeign is in the error of an answer that is not about what was asked. Asking again
// would not help.
var errForeign = errors.New("not an answer to the question")

// errNoTime is in the error of a question that was not sent.
var errNoTime = errors.New("too little time is left")

func replicaOn(name string) Machine { return Machine("replica " + name) }

// machineOf is where the node name of v runs.
func machineOf(v labrunner.SmokeVolume, name string) Machine {
	if name == v.Owner {
		return Host
	}
	return replicaOn(name)
}

// otherReplicas are the nodes of v beside the owner and how to reach them, in the plan's
// order. Without live.replica_inspect a plan has none.
func otherReplicas(v labrunner.SmokeVolume) iter.Seq2[string, labrunner.SmokeSSH] {
	return func(yield func(string, labrunner.SmokeSSH) bool) {
		for i, e := range v.ReplicaSSH {
			if i < len(v.Replicas) && v.Replicas[i] != v.Owner && !yield(v.Replicas[i], e) {
				return
			}
		}
	}
}

// nodesOf says why the record does not name exactly the nodes of v, each another one, or
// nothing.
func (m made) nodesOf(v labrunner.SmokeVolume) error {
	if len(m.Nodes) == 0 {
		return refused("%s", noNodes)
	}
	names := map[string]string{} // by ID
	for _, name := range v.Replicas {
		id := m.Nodes[name]
		if other, twice := names[id]; !uuidText.MatchString(id) || twice {
			return refused("the record of create gives %s the node ID %q, and %q the same", name, id, other)
		}
		names[id] = name
	}
	if len(m.Nodes) != len(v.Replicas) || m.Nodes[v.Owner] != m.NodeID {
		return refused("the record of create names the nodes %v, the plan %q", m.Nodes, v.Replicas)
	}
	return nil
}

// inspect asks the node name once for its own replica of v at slot.
func (t *Transport) inspect(ctx context.Context, v labrunner.SmokeVolume, m made, name string, slot uint64) (admin.ReplicaInspection, error) {
	const command = "replica-inspect"
	var got admin.ReplicaInspection
	if err := t.plainHostDir(v); err != nil {
		return got, err
	}
	if !uuidText.MatchString(m.VolumeID) || slot == 0 {
		return got, refused("no replica of %q at slot %d", m.VolumeID, slot)
	}
	if left, err := remoteSeconds(ctx); err != nil {
		return got, refused("%s was not asked: %w: %w", name, errNoTime, err)
	} else if left < inspectSeconds {
		return got, refused("%s was not asked: %w: %d s, a question may take %d", name, errNoTime, left, inspectSeconds)
	}
	out, err := t.read(ctx, machineOf(v, name), command, fmt.Sprintf("%s %s --config %s/config.json --volume %s --slot %d", daemonBinary, command, v.HostDir, m.VolumeID, slot))
	if err != nil {
		return got, err
	}
	if _, err := says(command, []byte(out)); err != nil {
		return got, refused("%s: %w: %w", name, errForeign, err)
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		return got, refused("%s: %w: %w", name, errForeign, err)
	}
	switch {
	case got.Node != m.Nodes[name] || got.Volume != m.VolumeID || got.Slot != slot:
		err = fmt.Errorf("it is of node %s, volume %s and slot %d, not of %s, %s and %d", got.Node, got.Volume, got.Slot, m.Nodes[name], m.VolumeID, slot)
	case min(got.Received, got.Durable, got.Applied) < slot:
		err = fmt.Errorf("received %d, durable %d and applied %d do not all reach slot %d", got.Received, got.Durable, got.Applied, slot)
	case !validSHA256(got.Digest):
		err = fmt.Errorf("the digest is %.100q", got.Digest)
	}
	if err != nil {
		return got, refused("%s: %w: %w", name, errForeign, err)
	}
	return got, nil
}

// newest looks for the last slot that the node name can show, from one that it has shown, or
// from the zero answer. It ends only when the node says of the very next slot, asked after
// that one was shown, that it is not published. With an error it returns the last slot that
// was shown so far.
func (t *Transport) newest(ctx context.Context, v labrunner.SmokeVolume, m made, name string, shown admin.ReplicaInspection) (admin.ReplicaInspection, error) {
	behind := uint64(0) // a slot that was not published when it was asked for, or 0
	for stride := uint64(1); ; {
		slot := shown.Slot + stride
		if behind != 0 {
			slot = shown.Slot + max((behind-shown.Slot)/2, 1)
		}
		if slot > maxSlot {
			return shown, refused("%s has more than %d slots", name, maxSlot)
		}
		got, err := t.inspect(ctx, v, m, name, slot)
		switch {
		case err == nil:
			shown, stride = got, 2*stride
			if slot == behind { // published meanwhile
				behind, stride = 0, 1
			}
		case !notThere(err, shown.Slot):
			return shown, err
		case slot > shown.Slot+1:
			behind = slot
		case shown.Slot == 0:
			return shown, refused("%s: nothing is published yet", name)
		default:
			return shown, nil
		}
	}
}

// notThere says whether err is the daemon's word that the slot is behind its newest one. A
// daemon that has shown a slot and now shows none does not say that.
func notThere(err error, shown uint64) bool {
	text := err.Error()
	return !isUncertain(err) && !errors.Is(err, errForeign) && strings.Contains(text, notPublished) && (shown == 0 || !strings.Contains(text, publishedNone))
}

// reason is why a check is not proven, after one more try that ended with now. A question that
// was not sent takes no earlier reason away.
func reason(before, now error) error {
	if before != nil && errors.Is(now, errNoTime) {
		return before
	}
	return now
}

// again says whether to repeat a question that ended with err, after the pause.
func (a adapter) again(ctx context.Context, err error) bool {
	return err != nil && !isUncertain(err) && !errors.Is(err, errForeign) && pauseKeeping(ctx, a.pause, askSeconds)
}

// settled finds the checkpoint of the run: the newest slot of the node that serves the guest,
// once what that node has on its disk there is the expected tree. Until then it asks again.
func (a adapter) settled(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, want expected) (admin.ReplicaInspection, error) {
	var shown admin.ReplicaInspection
	var why error
	for {
		var err error
		if shown, err = t.newest(ctx, v, m, v.Owner, shown); err == nil {
			var digest string
			if digest, err = want.digest(shown.Slot); err == nil && shown.Digest != digest {
				err = refused("%s has the digest %s at its newest slot %d, the records of the steps give %s", v.Owner, shown.Digest, shown.Slot, digest)
			}
		}
		if why = reason(why, err); !a.again(ctx, why) {
			return shown, why
		}
	}
}

// askAll asks every node of v for slot, those that have no answer again and again, and notes
// each under check. An uncertain error ends it.
func (a adapter) askAll(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, slot uint64, check string, f findings) ([]labrunner.ReplicaPoint, error) {
	answers, why := map[string]admin.ReplicaInspection{}, map[string]error{}
	for more := true; more; {
		var open error // of a node that is worth another question
		for _, name := range v.Replicas {
			if _, ok := answers[name]; ok || errors.Is(why[name], errForeign) {
				continue
			}
			got, err := t.inspect(ctx, v, m, name, slot)
			if isUncertain(err) {
				return nil, f.note(check, name, nil, err)
			}
			if err == nil {
				answers[name] = got
				continue
			}
			why[name] = reason(why[name], err)
			if !errors.Is(err, errForeign) {
				open = err
			}
		}
		more = a.again(ctx, open)
	}
	var points []labrunner.ReplicaPoint
	// The frame with which A selected the slot is the same one for all, or they have two histories.
	first := ""
	for _, name := range v.Replicas {
		got, ok := answers[name]
		if ok && first == "" {
			first = name
		} else if ok && got.Certificate != answers[first].Certificate {
			f.lacks(check, fmt.Sprintf("%s: slot %d has another certificate than on %s", name, slot, first))
		}
		if ok && got.Base != answers[first].Base { // behind a takeover: the next one would not take them together
			f.lacks(check, fmt.Sprintf("%s: this authority began with another base than on %s", name, first))
		}
		if !ok {
			_ = f.note(check, name, nil, why[name]) // not uncertain
			continue
		}
		_ = f.note(check, name, got, nil)
		points = append(points, labrunner.ReplicaPoint{Node: name, Received: got.Received, Durable: got.Durable, Applied: got.Applied, Digest: got.Digest})
	}
	return points, nil
}

// catchUp is L07. The node that serves the guest must have on its disk exactly what the
// records of the steps say, at its newest slot: that slot is the checkpoint. Then every node
// must reach it before the deadline.
func (a adapter) catchUp(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	v, _ := volumeOf(req)
	f.needs("sync-contract", v.Owner)
	f.needs("async-catchup", v.Replicas...)
	t, m, want, err := a.replicated(ctx, req, v, "sync-contract", f, r)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	return a.catchUpOf(ctx, t, v, m, want, f, r)
}

func (a adapter) catchUpOf(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, want expected, f findings, r *labrunner.SmokeReceipt) error {
	at, err := a.settled(ctx, t, v, m, want)
	if err := f.note("sync-contract", v.Owner, at, err); err != nil || f.open("sync-contract") {
		return err
	}
	r.Checkpoint, r.OracleDigest = at.Slot, at.Digest // which is the expected one
	r.Replicas, err = a.askAll(ctx, t, v, m, at.Slot, "async-catchup", f)
	return err
}

// compareReplicas is L08: the digest of every node at the checkpoint that L07 found.
func (a adapter) compareReplicas(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	v, _ := volumeOf(req)
	f.needs("checkpoint-inspection", v.Replicas...)
	f.needs("content-metadata-match", v.Replicas...)
	t, m, want, err := a.replicated(ctx, req, v, "content-metadata-match", f, r)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	return a.compareOf(ctx, t, v, m, want, f, r)
}

func (a adapter) compareOf(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, want expected, f findings, r *labrunner.SmokeReceipt) error {
	digest, err := want.digest(t.req.Checkpoint)
	if err == nil && digest != t.req.OracleDigest {
		err = refused("the records give the digest %s at checkpoint %d, L07 had %q", digest, t.req.Checkpoint, t.req.OracleDigest)
	}
	if err != nil {
		return f.note("content-metadata-match", "records", nil, err)
	}
	r.Checkpoint, r.OracleDigest = t.req.Checkpoint, digest
	if r.Replicas, err = a.askAll(ctx, t, v, m, r.Checkpoint, "checkpoint-inspection", f); err != nil {
		return err
	}
	for _, p := range r.Replicas {
		var err error
		if p.Digest != digest {
			err = refused("its digest is not that of what the run wrote, %s", digest)
		}
		_ = f.note("content-metadata-match", p.Node, map[string]string{"digest": p.Digest, "expected": digest}, err)
	}
	return nil
}

// replicated is what L07 and L08 begin with. Before any machine is contacted it has the
// expected tree and the record of the nodes. Then it reads once more what serves the guest
// and whether every other node has the candidate installed. The transport is nil if that
// failed, as in connect.
func (a adapter) replicated(ctx context.Context, req labrunner.SmokeRequest, v labrunner.SmokeVolume, check string, f findings, r *labrunner.SmokeReceipt) (*Transport, made, expected, error) {
	m, err := readMade(req)
	if err == nil {
		_, err = ledgerOf(req).ended()
	}
	if err == nil {
		err = m.nodesOf(v)
	}
	var want expected
	if err == nil {
		want, err = expectedOf(req, treeSteps)
	}
	if err != nil {
		return nil, m, want, f.note(check, "records", nil, err)
	}
	t, err := a.connect(ctx, req, v, "connection", f)
	if t == nil {
		return nil, m, want, err
	}
	identify(r, v)
	if err := a.nodesReady(ctx, t, v, m, f, r); err != nil || f.open("connection", "versions", "workplace") {
		return nil, m, want, errors.Join(err, t.Close())
	}
	return t, m, want, nil
}

func (a adapter) nodesReady(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, f findings, r *labrunner.SmokeReceipt) error {
	daemon, err := a.workplace(ctx, t, v, m, r)
	if err == nil {
		var whole labrunner.SmokeNFSMount
		whole, err = t.wholeMount(ctx, v, daemon, *r.NFS)
		r.NFS = &whole
	}
	if err := f.note("workplace", v.Owner, daemon, err); err != nil || f.open("workplace") {
		return err
	}
	return a.othersReady(ctx, t, v, f)
}

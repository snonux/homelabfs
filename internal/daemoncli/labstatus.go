package daemoncli

// What replication-serve says of its lab mount export (keys all_origin_nfs_lab_mount with
// all_origin_admin; docs/design/Lab-mount.md, "What a node says of its export"): the commands
// nfs-status, status and inspect answer for such a configuration as they do beside nfs-serve,
// so that who looks after a run needs to know only one way to ask. The answers are read from
// memory and change nothing.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// labState is what the loop of an export last saw of it. A question reads it and never waits
// for the export, whose locks a call holds for as long as the other node takes.
type labState int32

const (
	labStarts labState = iota // no export yet
	labServes
	labAway    // at A: node C is gone and may come back
	labEnded   // for good
	labNoPart  // this node is B
	labAlone   // at C: no session with a leading node
	labNobody  // at A, with all_origin_nfs_lab_partner: neither B nor C takes calls
	labAgain   // this node, C, started again, and no takeover came since
	labAAgain  // the same at A
	labBAgain  // the same at B, without which A and C go on
	labBehind  // the same, behind a takeover
	labDAgain  // D, the fourth node, which keeps no copy, started again, and no takeover came since
	labDBehind // D started behind a takeover. It serves if it is its first start there
	labDLater  // and it was not
)

// labWaits are the wait reasons of a volume that is not served here.
var labWaits = map[labState]string{labStarts: "the lab export has not started", labAway: "node C is gone", labEnded: "the lab run is over", labAlone: "there is no leading node", labNobody: "neither of the other nodes takes calls",
	labAgain: labAgainReason, labAAgain: labAgainReason, labBAgain: "this node is B and started again: A and C go on without it. If they do not serve, nothing is served until a takeover-start", labBehind: "this node started again behind a takeover, and serves only behind the next one",
	labDAgain: "this node is D and started again: nothing is served here until it has the files of takeover-base of a takeover that came meanwhile, or until a takeover-start", labDBehind: "this node is D and started behind a takeover: it serves once it has the base and its session, if this is its first start there",
	labDLater: "another start of this node, D, had the right to serve behind this takeover: this one serves only behind the next one"}

const labAgainReason = "this node started again: nothing is served here until a takeover-start"

// labClosed is the wait reason while the daemon stops: its loop does not see that.
const labClosed = "the lab export is closed"

type labFacts struct {
	state  atomic.Int32
	binary ownBinary
	relay  atomic.Pointer[normalnode.LabRelay] // at A, once its export has started
	self   *selfReport                         // what the disk and the kernel say, or nil
	end    func()                              // of the reading of the binary; of the loop alone
}

func (f *labFacts) saw(s labState) { f.state.Store(int32(s)) }

// serves is saw(labServes) for a new export. Only then the daemon reads its own program, as
// nfs-serve does, and the export does not wait for it.
func (f *labFacts) serves(ctx context.Context, log *slog.Logger) {
	f.saw(labServes)
	if f.end == nil { // else the export turned from a mount into a relay
		f.end = f.binary.start(ctx, takeOwnBinary, log)
	}
}

// used is what counts against logical_bytes. Only A knows it: its view decides about room.
func (f *labFacts) used() (uint64, bool) {
	if r := f.relay.Load(); r != nil {
		return r.UsedBytes()
	}
	return 0, false
}

// report starts what nfs-status says of this node's disk and host, if this is the daemon of a
// lab mount. The caller closes it.
func (l *labNFS) report(c Config) *selfReport {
	if l == nil || !hasLabStatus(c) {
		return nil
	}
	l.facts.self = runSelfReport(l.facts.used, l.space, labLook(c))
	return l.facts.self
}

func (f *labFacts) stop() {
	if f.end != nil {
		f.end()
	}
}

// hasLabStatus says whether the daemon of c answers for a lab mount.
func hasLabStatus(c Config) bool { return c.AllOriginNFSLabMount && c.AllOriginAdmin }

// addLabStatus gives the admin socket the answers of the lab mount, if this is its daemon.
func addLabStatus(config *admin.Config, c Config, node *normalnode.Node, l *labNFS) {
	if l == nil || !hasLabStatus(c) {
		return
	}
	config.NFS = l.observation
	plain := config.Status
	config.Status = func(ctx context.Context) (admin.Status, error) {
		s, err := plain(ctx)
		if v, ok := l.volume(node.Client()); err == nil && ok {
			s.Volumes = append(s.Volumes, v)
		}
		return s, err
	}
}

// observation is the answer to nfs-status. On B, and until the export has started, only the
// configured addresses and what every node says of its own disk and host are known.
func (l *labNFS) observation(ctx context.Context) (admin.NFS, error) {
	if err := ctx.Err(); err != nil {
		return admin.NFS{}, err
	}
	state := labState(l.facts.state.Load())
	epoch, granted := l.auth.Serving()
	n := admin.NFS{Enabled: state != labNoPart, Listen: l.listen.String(), Client: l.client.String(), MaxConnections: l.connections(), LogicalBytes: l.bytes,
		Epoch: epoch, Serving: granted && state == labServes, DomainClosed: l.auth.Quiesced(), BinarySHA256: l.facts.binary.SHA256(),
		Usage: l.facts.self.usage(), Host: l.facts.self.host()}
	if l.second.IsValid() {
		n.SecondClient = l.second.String()
	}
	l.mu.Lock()
	server := l.server
	l.mu.Unlock()
	if server != nil {
		st := server.Stats()
		n.Open, n.Accepted, n.Refused, n.Limited, n.Calls, n.Jukebox, n.Dropped = st.Open, st.Accepted, st.Refused, st.Limited, st.Calls, st.Jukebox, st.Dropped
		n.Leaked, n.RootFileID = server.LeakedReferences(), server.RootFileID()
	}
	return n, nil
}

// volume is the volume as status shows it. There is none before the authority is installed:
// authority-first takes only a node that has none. B has a copy, and serves nobody
// without all_origin_nfs_lab_partner, so it shows none either then.
func (l *labNFS) volume(client *normalnode.Client) (admin.VolumeStatus, bool) {
	at, err := client.LabPosition()
	state := labState(l.facts.state.Load())
	if err != nil || state == labNoPart {
		return admin.VolumeStatus{}, false
	}
	v := admin.VolumeStatus{VolumeID: at.Volume.String(), Generation: at.Generation.String(), State: "SERVING", Profile: labProfile, SourcePosition: adminPosition(at)}
	if _, granted := l.auth.Serving(); state != labServes {
		v.State, v.WaitReason = "BLOCKED", labWaits[state]
	} else if !granted {
		v.State, v.WaitReason = "BLOCKED", labClosed
	}
	return v, true
}

// labProfile is the profile of a volume that three nodes keep for a lab mount. It has no
// volume_dir, and no other daemon opens it.
const labProfile = "disposable-lab-mount"

// inspectLabVolume is inspect for a node of a lab mount: who it is and which volume the
// installed authority gives it. Like inspect it reads the disk alone, with or without a daemon.
func inspectLabVolume(c Config) (volumeIdentity, error) {
	var v volumeIdentity
	if err := checkNode(c); err != nil {
		return v, err
	}
	a, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	if err == nil && !ok {
		err = errors.New("no authority is installed, so this node has no volume yet")
	}
	if err == nil {
		err = checkAuthorityNode(c, a)
	}
	if err == nil && len(a.Volumes) != 1 {
		err = fmt.Errorf("the authority names %d volumes", len(a.Volumes))
	}
	if err != nil {
		return v, err
	}
	return volumeIdentity{FormatVersion: formatVersion, Profile: labProfile, NodeID: c.NodeID, VolumeID: c.VolumeID,
		Generation: a.Volumes[0].Generation.String(), Configuration: a.Volumes[0].Configuration.String()}, nil
}

// statusSocket is the admin socket that status and nfs-status ask.
func statusSocket(c Config) string {
	if hasLabStatus(c) {
		return filepath.Join(c.ControlDir, serveAdminSocket)
	}
	return socketPath(c)
}

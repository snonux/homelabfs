package daemoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A fresh local directory per member. The operator copies two sets of
// small public records. Only the normal sessions can supply actual votes.
type firstFormation struct {
	dir       *vfs.OS
	id        record.UUID
	local     normalnode.FormationAttestation
	commit    normalnode.FormationCommit
	finished  bool
	committed bool
	sent      normalnode.FormationLinks
	announced normalnode.FormationLinks
	lacks     string                 // what the last step came to, if it did not end
	said      atomic.Pointer[string] // for the status, empty once committed
}

// formationEnded begins what the status says of a launch that never forms.
const formationEnded = "it ended, and this launch never forms: "

// waits is what the status says from now on.
func (f *firstFormation) waits(what string) { f.said.Store(&what) }

// status is nil for a launch without a formation directory. The admin socket asks beside the dial loop.
func (f *firstFormation) status() *admin.OrderedFormation {
	if f == nil {
		return nil
	}
	what := *f.said.Load()
	return &admin.OrderedFormation{ID: f.id.String(), Formed: what == "", Waits: what}
}

func checkFormationDir(c Config, o serveOptions) error {
	name := o.formationDir
	if err := checkFormationKeys(c, o); err != nil {
		return err
	}
	for _, other := range []string{c.ControlDir, c.VolumeDir, c.Mountpoint, c.AllOriginAuthority} {
		if other != "" && (containsPath(name, other) || containsPath(other, name)) {
			return errors.New("ordered formation needs a separate directory")
		}
	}
	if _, err := fsapi.ParseUUID(filepath.Base(name)); err != nil {
		return fmt.Errorf("formation directory: %w", err)
	}
	if err := privateDir(name); err != nil {
		return err
	}
	if !emptyDir(name) {
		return errors.New("ordered formation directory must start empty")
	}
	return nil
}

// checkFormationKeys: a daemon that can be taken over forms without the ordered port. That port is for the return of C,
// which seals and replaces a launch beside the steps of a takeover. A formation does not need it.
func checkFormationKeys(c Config, o serveOptions) error {
	switch {
	case o.restart || !c.AllOriginPromises || !c.AllOriginReadiness:
		return errors.New("ordered formation needs a first launch, without --restart, with readiness and promises")
	case !c.AllOriginTakeover && o.restartPort == 0:
		return errors.New("ordered formation needs the ordered port, unless the daemon has all_origin_takeover")
	case c.AllOriginTakeover:
		return checkTakeoverFormation(c, o)
	}
	return nil
}

// checkTakeoverFormation keeps out what checkRestartPort does, but for what a takeover needs: the clients, their
// checkpoints and the catch-up between all nodes.
func checkTakeoverFormation(c Config, o serveOptions) error {
	if o.restartPort != 0 || o.restart || o.versionGate || c.AllOriginTransition || c.AllOriginAcceptLoss || c.AllOriginSnapshotHolder != "" ||
		c.AllOriginEmergency || c.AllOriginEmergencyBootGate || c.Trim || o.assemble != nil || o.retention != nil {
		return errors.New("the first formation of a daemon with all_origin_takeover excludes the ordered port, --restart, a version gate, transitions, accepted loss, snapshots, emergency and trim")
	}
	return nil
}

func (s *replicationServe) beginFormation(ctx context.Context, newRoot bool) error {
	if !newRoot || s.restartReader() == nil {
		return errors.New("ordered formation requires a fresh journal and coordination")
	}
	prior, err := incarnations(s.controlDir)
	if err != nil {
		return err
	}
	if len(prior) != 0 {
		return errors.New("ordered formation refuses an earlier launch")
	}
	id, err := fsapi.ParseUUID(filepath.Base(s.opts.formationDir))
	if err != nil {
		return err
	}
	dir, err := vfs.NewOS(ctx, s.opts.formationDir)
	if err != nil {
		return err
	}
	s.formation = &firstFormation{dir: dir, id: id}
	s.formation.waits("no authority is installed: authority-register, and then authority-install on each node")
	return nil
}

// The dial loop owns the state. Check the activation again on each
// advancing step. No replay of an uncertain disk write in this lifetime.
func (f *firstFormation) step(ctx context.Context, s *replicationServe) {
	sessions := normalnode.RestartSessions{Node: s.node}
	var links normalnode.FormationLinks
	if f.finished {
		if !f.committed {
			return
		}
		current, ok := sessions.FormationLinks(f.commit.Manifest)
		if !ok || current == f.sent {
			return
		}
		links = current
	}
	a, err := f.coordinated(ctx, s)
	s.report("formation coordination", record.UUID{}, err)
	if err != nil {
		if !f.committed {
			f.waits(cutError(err))
		}
		return
	}
	if f.committed {
		if err := sessions.RepeatFormation(ctx, f.commit, links); err != nil {
			s.report("repeat formation vote", record.UUID{}, err)
			return
		}
		f.sent = links
		return
	}
	done, err := f.advance(ctx, s.node, a)
	if err != nil {
		s.report("formation", record.UUID{}, err)
		f.finished = true
		f.waits(formationEnded + cutError(err))
		return
	}
	f.finished = done
	if !done {
		f.waits(f.lacks)
	} else {
		f.waits("")
		s.log.Info("ordered formation committed", "formation", f.id.String())
	}
}

// coordinated is the authority to form, if etcd and this node's floor say so now.
func (f *firstFormation) coordinated(ctx context.Context, s *replicationServe) (record.NormalAuthority, error) {
	sessions := normalnode.RestartSessions{Node: s.node}
	a, h, err := sessions.FormationCandidate()
	if err != nil {
		return a, err
	}
	for _, member := range a.Admitted {
		if member != a.Sequencer.Node && member != a.OwnerPartner.Node {
			if err := sessions.CheckFormation(ctx, s.restartReader(), h, member); err != nil {
				return a, err
			}
		}
	}
	return a, nil
}

func (f *firstFormation) advance(ctx context.Context, n *normalnode.Node, a record.NormalAuthority) (bool, error) {
	if !f.local.Member.Node.Valid() {
		att, err := n.FormationAttest(ctx)
		if err != nil {
			return false, err
		}
		f.local, f.lacks = att, "the attestations of the other nodes"
		return false, f.emit(ctx, "attestation", att)
	}
	if !f.commit.Manifest.Formation.Valid() {
		return false, f.prepare(ctx, n, a)
	}
	if len(f.commit.Receipts) == 0 {
		receipts, err := collectFormation[normalnode.FormationReceipt](ctx, f, a, "receipt")
		if err != nil || receipts == nil {
			return false, err
		}
		f.commit.Receipts = receipts
	}
	sessions := normalnode.RestartSessions{Node: n}
	links, ok := sessions.FormationLinks(f.commit.Manifest)
	if f.lacks = "a session with A, or at A with both others"; !ok {
		return false, nil
	}
	if f.local.Member != a.Sequencer && f.announced != links {
		if err := n.FormationAnnounce(ctx); err != nil {
			if current, ok := sessions.FormationLinks(f.commit.Manifest); !ok || current != links ||
				errors.Is(err, normalnode.ErrNotReady) || errors.Is(err, net.ErrClosed) {
				return false, nil
			}
			return false, err
		}
		f.announced = links
	}
	return f.finish(ctx, n, links)
}

func (f *firstFormation) finish(ctx context.Context, n *normalnode.Node, links normalnode.FormationLinks) (bool, error) {
	err := (normalnode.RestartSessions{Node: n}).CommitFormation(ctx, f.commit, links)
	switch {
	case err == nil:
		f.sent = links
	case errors.Is(err, normalnode.ErrCommittedNotSent):
		// Commit succeeded. Retry delivery without reporting SERVING again.
	case errors.Is(err, normalnode.ErrNotFormable), errors.Is(err, normalnode.ErrNotReady):
		f.lacks = "the votes of the other nodes: " + cutError(err)
		return false, nil // votes can still be in flight
	default:
		return false, err
	}
	f.committed = true
	return true, nil
}

func (f *firstFormation) prepare(ctx context.Context, n *normalnode.Node, a record.NormalAuthority) error {
	atts, err := collectFormation[normalnode.FormationAttestation](ctx, f, a, "attestation")
	if err != nil || atts == nil {
		return err
	}
	manifest, err := normalnode.NewFormationManifest(f.id, a, atts)
	if err != nil {
		return err
	}
	if manifest.Supersedes != nil {
		return errors.New("ordered formation refuses recovery manifests")
	}
	receipt, err := n.FormationPrepare(ctx, manifest)
	if err != nil {
		return err
	}
	f.commit.Manifest = manifest
	return f.emit(ctx, "receipt", receipt)
}

func formationFile(member record.UUID, kind string) string {
	return member.String() + "." + kind + ".json"
}

// Bind the directory's UUID to each record, including the attestations
// which precede construction of the manifest.
type carriedFormation[T any] struct {
	Formation record.UUID `json:"formation"`
	Record    T           `json:"record"`
}

func (f *firstFormation) emit(ctx context.Context, kind string, value any) (retErr error) {
	data, err := json.Marshal(carriedFormation[any]{f.id, value})
	if err != nil {
		return err
	}
	name := formationFile(f.local.Member.Node, kind)
	handle, err := f.dir.Open(ctx, name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, handle.Close()) }()
	data = append(data, '\n')
	n, err := handle.WriteAt(ctx, data, 0)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if err := handle.Sync(ctx); err != nil {
		return err
	}
	return f.dir.SyncDir(ctx, ".")
}

func collectFormation[T normalnode.FormationReceipt | normalnode.FormationAttestation](ctx context.Context, f *firstFormation, a record.NormalAuthority, kind string) ([]T, error) {
	var values []T
	for _, member := range a.Admitted {
		raw, err := f.read(ctx, formationFile(member, kind))
		if errors.Is(err, fs.ErrNotExist) {
			f.lacks = "the file " + formationFile(member, kind) + " in " + f.id.String()
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var item carriedFormation[T]
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		want, err := json.Marshal(item)
		if err != nil || item.Formation != f.id || !bytes.Equal(raw, append(want, '\n')) {
			return nil, errors.New("changed or foreign formation record")
		}
		switch v := any(item.Record).(type) {
		case normalnode.FormationAttestation:
			if v.Member.Node != member || v.Supersedes != nil {
				return nil, normalnode.ErrNotFormable
			}
		case normalnode.FormationReceipt:
			hash, err := f.commit.Manifest.Hash()
			if err != nil || v.Formation != f.id || v.Manifest != hash || v.Member != f.commit.Manifest.Members[len(values)] {
				return nil, normalnode.ErrNotFormable
			}
		}
		values = append(values, item.Record)
	}
	return values, nil
}

func (f *firstFormation) read(ctx context.Context, name string) (_ []byte, retErr error) {
	info, err := f.dir.Stat(ctx, name)
	if err != nil {
		return nil, err
	}
	if info.Mode != 0600 || info.Links != 1 || info.UID != uint32(os.Geteuid()) || info.Size <= 0 || info.Size > 8192 {
		return nil, errors.New("formation exchange needs private bounded records")
	}
	handle, err := f.dir.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, handle.Close()) }()
	raw := make([]byte, info.Size+1)
	n, err := handle.ReadAt(ctx, raw, 0)
	if !errors.Is(err, io.EOF) || int64(n) != info.Size {
		return nil, errors.New("formation record changed during read")
	}
	return raw[:n], nil
}

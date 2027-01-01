package daemoncli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// versionInventory runs twice. The preflight precedes opening any grant
// client or journal. The definitive check holds the node lifetime lock,
// before recording the new incarnation. Only a quiescent, already bound
// normal control tree with a journal root is eligible for this first gate.
// With the keys of a takeover it reads all that such a node keeps
// (version_gate_takeover.go), but not at the first start, which forms.
func (s *replicationServe) versionInventory(c Config) func(fsapi.UUID) error {
	if !s.opts.versionGate {
		return nil
	}
	return func(cluster fsapi.UUID) error {
		if s.opts.orderLaunches || c.AllOriginEmergency || c.AllOriginEmergencyBootGate {
			return errors.New("version gate requires an ordinary normal unit without emergency or ordered launches")
		}
		node, err := fsapi.ParseUUID(c.NodeID)
		if err != nil || !node.Valid() {
			return errors.New("version inventory requires node_id")
		}
		volume, err := fsapi.ParseUUID(c.VolumeID)
		if err != nil || !volume.Valid() {
			return errors.New("version inventory requires volume_id")
		}
		if err := privateDir(c.ControlDir); err != nil {
			return err
		}
		reader := inventory.Reader{MatchNormalStream: true, Cluster: cluster, Node: node, Volume: volume, Caps: inventory.V1 | inventory.Normal3}
		look := func() error { return inventoryNormal(c.ControlDir, reader) }
		if c.AllOriginTakeover {
			reader.TakesCutEnd = true // A was stopped by the broker, and its disk may end within a frame
			look = func() error { return inventoryTakeover(c, s.opts.configFile, reader) }
		}
		if err := look(); err != nil {
			return fmt.Errorf("version inventory: %w", err)
		}
		s.log.Info("version gate: this build reads all that the control directory has")
		return privateDir(filepath.Join(c.ControlDir, "normal-journal"))
	}
}

func inventoryNormal(dir string, reader inventory.Reader) (retErr error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	// A closure CURRENT is not a legacy pointer. Refuse this tree
	// explicitly before EM09 could mistake it for a damaged one.
	if _, err := root.Lstat("normal-journal/" + closurestore.Root); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("UNSUPPORTED_VERSION: closure checkpoint inventory unavailable")
	}
	report, err := inventory.Walk(root.FS(), reader)
	if err != nil {
		return err
	}
	bound := false
	for _, f := range report.Findings {
		if f.Outcome != compat.OutcomeSupported {
			return errors.New(f.String())
		}
		switch f.Surface {
		case inventory.SurfaceControlBinding:
			bound = bound || f.Path == "cluster.json"
		case inventory.SurfaceNormal3Origin, inventory.SurfaceNormal3Private, inventory.SurfaceNormal3Evidence:
			if !journalIdentity(f.Path, reader) {
				return fmt.Errorf("FOREIGN journal path %q", f.Path)
			}
		default:
			return fmt.Errorf("unexpected surface in normal control tree: %s", f)
		}
	}
	if !bound {
		return errors.New("missing cluster.json in normal control tree")
	}
	return nil
}

// No refusal reason is sent over the wire before a session exists.
func (s *replicationServe) versionRefused() func(compat.Refusal) {
	if !s.opts.versionGate {
		return nil
	}
	return func(r compat.Refusal) {
		s.log.Warn("version negotiation refused", "outcome", inventory.OutcomeName(r.Outcome()), "reason", r.Error())
	}
}

// Require the unit's own prefix even for private files that EM09
// recognizes by magic only. Their owners still validate their layouts.
func journalIdentity(name string, r inventory.Reader) bool {
	name, ok := strings.CutPrefix(name, "normal-journal/")
	tree, rest, _ := strings.Cut(name, "/")
	if !ok || tree != "origin-v3" && tree != "replica-v3" {
		return false
	}
	if dir, tail, _ := strings.Cut(rest, "/"); dir == "torn-evidence" || dir == "divergent-evidence" {
		rest = tail
	}
	return strings.HasPrefix(rest, r.Cluster.String()+"/"+r.Volume.String()+"/")
}

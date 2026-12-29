package cluster

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// StartReplicaOnly is for an ordered deployment that cannot enroll any
// frontend, including remote clients, for the entire lifetime. (The NFS server
// of the lab mount enrolls none: normalnode.Config.ReplicaOnlyBoot.) It records
// that contract before its caller can start a service. A gap (including
// an ordinary ordered start) cannot later be treated as an empty inventory.
func StartReplicaOnly(ctx context.Context, dir string, cluster, node, boot fsapi.UUID) (*Lifetime, error) {
	if !boot.Valid() {
		return nil, errors.New("cluster: unknown replica boot")
	}
	l, err := StartOrdered(ctx, dir, cluster, node)
	if err != nil {
		return nil, err
	}
	d, err := vfs.NewOS(ctx, dir)
	if err == nil {
		err = errors.Join(l.writeBoot(ctx, d, boot), d.Close(), ctx.Err())
	}
	if err != nil {
		return nil, errors.Join(err, l.Close())
	}
	l.replicaDir, l.replicaBoot = dir, boot
	return l, nil
}

type bootNote struct {
	Boot  string `json:"boot"`
	Check string `json:"sha256"`
}

func bootName(id Identity) string {
	return "replica-only-v1-" + id.Incarnation.String() + ".json"
}

// The checksum binds a fixed-length boot ID to one launch at one
// position. Like the launch order, this assumes a private control root.
func noteFor(id Identity, number int, boot fsapi.UUID) bootNote {
	h := sha256.Sum256([]byte(fmt.Sprintf("replica-only-v1/%s/%s/%s/%d/%s", id.Cluster, id.Node, id.Incarnation, number, boot)))
	return bootNote{boot.String(), fmt.Sprintf("%x", h)}
}

func (l *Lifetime) writeBoot(ctx context.Context, d lifetimeDisk, boot fsapi.UUID) error {
	name := bootName(l.identity)
	note := noteFor(l.identity, len(l.ordered), boot)
	if err := writeNew(ctx, d, name, note); err != nil {
		return err
	}
	if err := d.SyncDir(ctx, "."); err != nil {
		return err
	}
	return matchManifest(ctx, d, name, note)
}

// ReplicaBoot returns the successor's boot only if every prior launch
// recorded the no-frontend contract and none ran under the current boot.
// Check the entire history even when an intermediate attempt did not serve.
func (l *Lifetime) ReplicaBoot(ctx context.Context) (fsapi.UUID, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var zero fsapi.UUID
	if l.lock == nil {
		return zero, false, errors.New("cluster: closed replica lifetime")
	}
	if !l.replicaBoot.Valid() || len(l.ordered) < 2 {
		return zero, false, ctx.Err()
	}
	d, err := vfs.NewOS(ctx, l.replicaDir)
	if err != nil {
		return zero, false, err
	}
	changed, err := l.checkBoots(ctx, d)
	if err = errors.Join(err, d.Close(), ctx.Err()); err != nil || !changed {
		return zero, false, err
	}
	return l.replicaBoot, true, nil
}

func (l *Lifetime) checkBoots(ctx context.Context, d lifetimeDisk) (bool, error) {
	changed := true
	for i, id := range l.ordered {
		b, err := readBoot(ctx, d, id, i+1)
		if err != nil {
			return false, fmt.Errorf("cluster: replica-only history at launch %d: %w", i+1, err)
		}
		if i == len(l.ordered)-1 {
			if id != l.identity || b != l.replicaBoot {
				return false, errors.New("cluster: wrong current boot")
			}
		} else if b == l.replicaBoot {
			changed = false
		}
	}
	return changed, nil
}

func readBoot(ctx context.Context, d lifetimeDisk, id Identity, number int) (fsapi.UUID, error) {
	raw, err := readManifest(ctx, d, bootName(id))
	if err != nil {
		return fsapi.UUID{}, err
	}
	var note bootNote
	if err := json.Unmarshal(raw, &note); err != nil {
		return fsapi.UUID{}, err
	}
	boot, err := fsapi.ParseUUID(note.Boot)
	if err != nil || !boot.Valid() {
		return fsapi.UUID{}, errors.New("invalid boot identity")
	}
	want, err := json.Marshal(noteFor(id, number, boot))
	if err != nil || !bytes.Equal(raw, append(want, '\n')) {
		return fsapi.UUID{}, errors.New("invalid boot record")
	}
	return boot, nil
}

// ReplicaRanIn reports whether a replica-only launch of dir already ran under
// boot. It is a look before a start, so that one without a reboot need not use up
// a launch; the evidence itself is ReplicaBoot's.
func ReplicaRanIn(dir string, boot fsapi.UUID) (bool, error) {
	names, err := filepath.Glob(filepath.Join(dir, "replica-only-v1-*.json"))
	if err != nil {
		return false, err
	}
	for _, name := range names {
		raw, err := os.ReadFile(name) //nolint:gosec // below the node's own control directory
		if err != nil {
			return false, err
		}
		var note bootNote
		if err := json.Unmarshal(raw, &note); err != nil {
			return false, fmt.Errorf("cluster: %s: %w", name, err)
		}
		if note.Boot == boot.String() {
			return true, nil
		}
	}
	return false, nil
}

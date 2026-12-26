package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

const orderDir = "launch-order-v1"

// StartOrdered records the order of local lifetimes under the same lock as
// Start. Only for a fresh control directory that uses it from the first start.
// A failed start counts too. Any gap stops this path and preserves the files.
func StartOrdered(ctx context.Context, dir string, cluster, node fsapi.UUID) (*Lifetime, error) {
	l, err := Start(ctx, dir, cluster, node)
	if err != nil {
		return nil, err
	}
	disk, err := vfs.NewOS(ctx, dir)
	if err == nil {
		l.previous, err = recordOrder(ctx, disk, l.identity)
		err = errors.Join(err, disk.Close(), ctx.Err())
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("launch order in %s incomplete, resources preserved: %w", dir, err), l.Close())
	}
	return l, nil
}

// Previous returns the immediately preceding recorded local lifetime, if
// known. That lifetime need never have reached a peer or held any rights.
func (l *Lifetime) Previous() (Identity, bool) {
	return l.previous, l.previous.Incarnation.Valid()
}

type orderEntry struct {
	incarnationManifest
	Number   int    `json:"number"`
	Previous string `json:"previous"`
}

// recordOrder compares the complete set of incarnation manifests with
// the chain, including the new incarnation that Start has already synced.
func recordOrder(ctx context.Context, d lifetimeDisk, self Identity) (Identity, error) {
	ids, err := listBounded(ctx, d, incarnationsDir, 4096)
	if err != nil {
		return Identity{}, err
	}
	if len(ids) == 0 {
		return Identity{}, fmt.Errorf("require 1 to 4096 incarnations, got %d", len(ids))
	}
	if len(ids) == 1 {
		if err := d.Mkdir(ctx, orderDir, 0700); err != nil {
			return Identity{}, err
		}
	}
	st, err := d.Stat(ctx, orderDir)
	if err != nil {
		return Identity{}, err
	}
	if st.Mode != fs.ModeDir|0700 || st.UID != uint32(os.Geteuid()) {
		return Identity{}, errors.New("launch order needs a private directory")
	}
	entries, err := listBounded(ctx, d, orderDir, 4096)
	if err != nil {
		return Identity{}, err
	}
	if len(entries) != len(ids)-1 {
		return Identity{}, errors.New("unordered or missing launch")
	}
	previous, err := verifyOrder(ctx, d, self, entries)
	if err != nil {
		return Identity{}, err
	}
	if err := appendOrder(ctx, d, self, previous, len(ids)); err != nil {
		return Identity{}, err
	}
	return previous, nil
}

func verifyOrder(ctx context.Context, d lifetimeDisk, self Identity, entries []vfs.Entry) (Identity, error) {
	slices.SortFunc(entries, func(a, b vfs.Entry) int { return strings.Compare(a.Name, b.Name) })
	seen := map[fsapi.UUID]bool{self.Incarnation: true}
	var previous Identity
	for i, e := range entries {
		_, text, _ := strings.Cut(e.Name, "-")
		id, err := fsapi.ParseUUID(text)
		if err != nil || seen[id] || e.Name != orderName(i+1, id) {
			return Identity{}, fmt.Errorf("invalid launch order at %q", e.Name)
		}
		seen[id] = true
		here := Identity{Cluster: self.Cluster, Node: self.Node, Incarnation: id}
		entry, err := orderedEntry(ctx, d, here, previous, i+1)
		if err != nil {
			return Identity{}, err
		}
		if err := matchManifest(ctx, d, orderDir+"/"+e.Name, entry); err != nil {
			return Identity{}, err
		}
		previous = here
	}
	// The last attempt may have returned a sync error after writing the
	// whole file. Make it durable before writing our reference to it.
	if len(entries) > 0 {
		f, err := d.Open(ctx, orderDir+"/"+entries[len(entries)-1].Name, os.O_RDONLY, 0)
		if err != nil {
			return Identity{}, err
		}
		if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
			return Identity{}, err
		}
	}
	return previous, nil
}

func orderName(number int, id fsapi.UUID) string { return fmt.Sprintf("%08d-%s", number, id) }

func orderedEntry(ctx context.Context, d lifetimeDisk, here, prev Identity, number int) (orderEntry, error) {
	m := incarnationManifest{FormatVersion: 1, Cluster: here.Cluster.String(), Node: here.Node.String(), Incarnation: here.Incarnation.String()}
	err := matchManifest(ctx, d, incarnationsDir+"/"+m.Incarnation+".json", m)
	return orderEntry{incarnationManifest: m, Number: number, Previous: prev.Incarnation.String()}, err
}

func matchManifest(ctx context.Context, d lifetimeDisk, path string, want any) error {
	raw, err := readManifest(ctx, d, path)
	if err != nil {
		return err
	}
	b, err := json.Marshal(want)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, append(b, '\n')) {
		return fmt.Errorf("unexpected launch record %s", path)
	}
	return nil
}

func appendOrder(ctx context.Context, d lifetimeDisk, self, previous Identity, number int) error {
	entry, err := orderedEntry(ctx, d, self, previous, number)
	if err != nil {
		return err
	}
	name := orderDir + "/" + orderName(number, self.Incarnation)
	if err := writeNew(ctx, d, name, entry); err != nil {
		return err
	}
	if err := d.SyncDir(ctx, orderDir); err != nil {
		return err
	}
	if err := d.SyncDir(ctx, "."); err != nil {
		return err
	}
	return matchManifest(ctx, d, name, entry)
}

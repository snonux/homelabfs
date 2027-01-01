package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The marks of disk-fill in a control directory (docs/design/Fill-an-older-disk.md). FillBegunName is there from before the first write until
// everything is there: such a disk is neither the older one nor a whole one. FillDoneName says what the last one that ended brought.
const (
	FillBegunName = "disk-fill-begun-v1"
	FillDoneName  = "disk-fill-v1"
)

// ErrFilling refuses a directory in which a disk-fill did not end.
var ErrFilling = errors.New("a disk-fill began here and did not end")

func checkNotFilling(dir string) error {
	name := filepath.Join(dir, FillBegunName)
	if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("%w: %s is there, so this disk may lack frames that this node wrote. Give the same disk-fill again; never remove the mark", ErrFilling, name)
}

// CheckPicture reads node.json in dir, which may be a picture of a directory, and wants it to be of node. It takes no lock.
func CheckPicture(dir string, node fsapi.UUID) (retErr error) {
	name := filepath.Join(dir, "node.json")
	f, err := openPrivate(name)
	if err != nil {
		return nodeError(name, err)
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return err
	}
	return identifies(raw, name, node)
}

// LaunchFile gives the name and the bytes of the record of a start, as the start itself makes them.
func LaunchFile(l Identity) (name string, raw []byte, err error) {
	raw, err = json.Marshal(incarnationManifest{FormatVersion: 1, Cluster: l.Cluster.String(), Node: l.Node.String(), Incarnation: l.Incarnation.String()})
	return incarnationsDir + "/" + l.Incarnation.String() + ".json", append(raw, '\n'), err
}

// BindNewDisk does to a new control directory what the first start of node does, without a start: it names the cluster and makes the directory of
// the starts. So starts from before can be recorded there (AddLaunch). Again it changes nothing. The caller holds the directory (HoldStopped).
func BindNewDisk(ctx context.Context, disk *vfs.OS, cluster, node fsapi.UUID) error {
	if err := bindCluster(ctx, disk, cluster, node); err != nil {
		return err
	}
	if err := disk.Mkdir(ctx, incarnationsDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return disk.SyncDir(ctx, ".")
}

// AddLaunch records a start of the node that its disk does not know, for disk-fill. The caller holds the directory (HoldStopped).
func AddLaunch(ctx context.Context, disk vfs.FS, l Identity) error {
	name, raw, err := LaunchFile(l)
	if err != nil {
		return err
	}
	return vfs.PublishFile(ctx, disk, name+".tmp", name, raw, nil)
}

// OrdersLaunches says whether the starts in disk are a chain, to which none can be added in the middle.
func OrdersLaunches(ctx context.Context, disk vfs.Discovery) (bool, error) {
	_, err := disk.Stat(ctx, orderDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// FilledAttempts are the takeovers that the marks of disk-fill in the control directory dir name, by the hash in hex of the authority that they
// were against. Another node answered them, and this one may have done so on a disk that is gone.
func FilledAttempts(dir string) (map[string][]fsapi.UUID, error) {
	out := map[string][]fsapi.UUID{}
	for _, name := range []string{FillBegunName, FillDoneName} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var m struct {
			Authority string   `json:"authority"`
			Attempts  []string `json:"attempts"`
		}
		if err == nil {
			err = json.Unmarshal(raw, &m)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, text := range m.Attempts {
			id, err := fsapi.ParseUUID(text)
			if err != nil {
				return nil, fmt.Errorf("%s: attempt %q: %w", name, text, err)
			}
			if !slices.Contains(out[m.Authority], id) {
				out[m.Authority] = append(out[m.Authority], id)
			}
		}
	}
	return out, nil
}

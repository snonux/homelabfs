package daemoncli

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// maxAuthorityInput bounds the authority an operator hands the installer.
const maxAuthorityInput = 1 << 20

// runAuthorityInstall is "authority-install --config FILE --authority SRC
// --cluster UUID" (G-06 installer, task y25; Configuration.md). It installs
// the canonical NormalAuthority in SRC as the configuration's
// all_origin_authority file.
// Defaults recorded 2026-12-15 under Paul's standing rule (fail closed,
// smallest scope): it needs all_origin set (off by default, so a default
// configuration installs nothing); SRC must be a regular file (no symlink)
// holding exactly the canonical encoding; the authority must name the
// cluster the operator states with --cluster (task 135: the disposable
// configuration has no cluster, and a node start refuses an authority of
// another cluster, so the installer refuses it first), admit this node and
// name this volume; and only a first install is allowed
// (normalnode.InstallAuthorityFile). With all_origin_client_io or
// all_origin_snapshot_checkpoints it also refuses
// an authority over earlier data of the volume. Beside an ordered launch it asks etcd
// first (checkRegistered). It never starts, contacts or signals a daemon. A daemon reads the file at its next start,
// and a running replication-serve without an installed authority at its next
// dial tick (task 435).
func runAuthorityInstall(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("authority-install", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "private version 1 JSON configuration file with all_origin set")
	source := f.String("authority", "", "file holding the canonical NormalAuthority to install")
	clusterID := f.String("cluster", "", "UUID of the static cluster the authority must name")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *source == "" || *clusterID == "" || f.NArg() != 0 {
		return fmt.Errorf("authority-install requires --config FILE --authority FILE --cluster UUID and no positional arguments")
	}
	want, err := fsapi.ParseUUID(*clusterID)
	if err != nil {
		return fmt.Errorf("authority-install --cluster: %w", err)
	}
	c, err := loadConfig(ctx, *config)
	if err != nil {
		return err
	}
	if !c.AllOrigin {
		return fmt.Errorf("authority-install requires all_origin (the all-origin wiring is off by default)")
	}
	if err := cluster.CheckNotShut(c.ControlDir); err != nil {
		return err
	}
	a, err := readAuthority(*source)
	if err == nil && a.Cluster != want {
		err = fmt.Errorf("authority names cluster %s, not %s", a.Cluster, want)
	}
	if err == nil {
		err = checkAuthorityNode(c, a)
	}
	if err == nil && (c.AllOriginClientIO || c.AllOriginSnapshotCheckpoints) {
		err = checkEarlierData(ctx, filepath.Join(c.ControlDir, "normal-journal"), a)
	}
	if err == nil {
		err = checkRegistered(ctx, c, a)
	}
	if err == nil {
		err = normalnode.InstallAuthorityFile(c.AllOriginAuthority, a)
	}
	if err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]string{"installed": c.AllOriginAuthority, "authority_hash": hex.EncodeToString(hash[:])})
}

// checkEarlierData refuses a over a journal root that holds other data of its
// volume (task 9d5, slice 6a), so that not even the authority file is written.
// The daemon checks again before it installs. A root that does not exist holds
// nothing, and is not created here.
func checkEarlierData(ctx context.Context, dir string, a record.NormalAuthority) (retErr error) {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := checkPath(dir, false); err != nil {
		return err
	}
	root, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return normalnode.CheckEarlierData(ctx, root, a)
}

// readAuthority reads exactly one canonical NormalAuthority from a bounded
// regular file, opened without following a symlink or blocking.
func readAuthority(name string) (record.NormalAuthority, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return record.NormalAuthority{}, fmt.Errorf("authority source: %w", err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return record.NormalAuthority{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size > maxAuthorityInput {
		return record.NormalAuthority{}, fmt.Errorf("authority source must be a bounded regular file: %s", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxAuthorityInput+1))
	if err != nil {
		return record.NormalAuthority{}, err
	}
	a, err := record.DecodeNormalAuthority(raw)
	if err != nil {
		return record.NormalAuthority{}, fmt.Errorf("authority source: %w", err)
	}
	if canonical, err := record.EncodeNormalAuthority(a); err != nil || !bytes.Equal(canonical, raw) {
		return record.NormalAuthority{}, fmt.Errorf("authority source is not canonical")
	}
	return a, nil
}

// checkAuthorityNode requires the authority to admit this node and to name
// this node's volume. If it says a setting of all_origin_nameless_end, that is the key's.
func checkAuthorityNode(c Config, a record.NormalAuthority) error {
	node, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		return err
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return err
	}
	if !slices.Contains(a.Admitted, node) {
		return fmt.Errorf("authority does not admit node %s", c.NodeID)
	}
	if !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == volume }) {
		return fmt.Errorf("authority does not name volume %s", c.VolumeID)
	}
	return nextview.CheckStated(a, c.AllOriginNamelessEnd, false) // no key turns transactions on
}

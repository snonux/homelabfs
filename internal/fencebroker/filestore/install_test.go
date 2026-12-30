package filestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func testAllowlist(t *testing.T) []byte {
	t.Helper()
	a := codec.Allowlist{HostKeySHA256: record.Hash{1}, Datastore: codec.Datastore, Root: codec.DatastoreRoot, AttestationKey: [32]byte{2}}
	for i, name := range codec.EnrolledNames {
		n := byte(i + 1)
		a.Targets = append(a.Targets, codec.EnrolledTarget{Name: name, VM: record.UUID{1, n}, Node: record.UUID{2, n}, Cluster: record.UUID{3},
			ConfigPath: "/zroot/bhyve/homelabfs-lab/" + name + "/" + name + ".conf", ConfigSHA256: record.Hash{n},
			Datasets: []uint64{uint64(n)}, Disks: []record.Hash{{4, n}}})
	}
	b, err := codec.EncodeAllowlist(a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type installation struct {
	t            *testing.T
	dir, copyDir string
	mounts       map[string]Mount
	props        map[string]map[string]string
}

func installed(t *testing.T) *installation {
	t.Helper()
	i := &installation{t: t, dir: layout(t), copyDir: copyLayout(t)}
	for _, d := range []string{i.dir, i.copyDir} {
		i.replace(d+"/allowlist.bin", testAllowlist(t), 0o400)
	}
	i.replace(i.dir+"/key/attest.ed25519", []byte("not a key"), 0o400)
	permits := i.dir + "/permits"
	if err := os.Mkdir(permits, 0o700); err != nil {
		t.Fatal(err)
	}
	good := map[string]string{"sync": "standard", "canmount": "on", "readonly": "off"}
	i.mounts = map[string]Mount{
		"/":       {"zfs", "zroot/ROOT/default", "/"},
		i.dir:     {"zfs", "zroot/hfs-fence", i.dir},
		i.copyDir: {"zfs", "zdata/hfs-fence-copy", i.copyDir},
		permits:   {"tmpfs", "tmpfs", permits},
	}
	i.props = map[string]map[string]string{"zroot/hfs-fence": good, "zdata/hfs-fence-copy": good}
	return i
}

func (i *installation) replace(path string, b []byte, mode os.FileMode) {
	i.t.Helper()
	if err := os.WriteFile(path+".new", b, mode); err != nil {
		i.t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		i.t.Fatal(err)
	}
}

// failed returns the names of the failed findings. The directories above a
// test's temporary directory are safe only for some values of TMPDIR; the
// report must say the same as the broker's own check.
func (i *installation) failed() (out []string) {
	i.t.Helper()
	above := 0
	for _, f := range (install{dir: i.dir, copyDir: i.copyDir, uid: os.Getuid(), host: Host{
		Mount: func(p string) (Mount, error) {
			m, ok := i.mounts[p]
			if !ok {
				return Mount{}, errors.New("no such mount")
			}
			return m, nil
		},
		Properties: func(_ context.Context, ds string, _ []string) (map[string]string, error) {
			return i.props[ds], nil
		},
	}}).check(i.t.Context()) {
		if f.Err == nil {
			continue
		}
		if f.What == "store: directories above it" || f.What == "copy: directories above it" {
			above++
			continue
		}
		out = append(out, f.What)
	}
	want := 0
	for _, d := range []string{i.dir, i.copyDir} {
		if checkParents(d, os.Getuid()) != nil {
			want++
		}
	}
	if above != want {
		i.t.Errorf("%d of %d unsafe parents reported", above, want)
	}
	return out
}

func TestInstallationCheck(t *testing.T) {
	tomb := fencebroker.TombstonePath(record.UUID{1, 1})
	set := func(dir func(*installation) string, m Mount) func(*installation) {
		return func(i *installation) {
			if m.Point == "" {
				m.Point = dir(i)
			}
			i.mounts[dir(i)] = m
			i.props[m.Dataset] = i.props["zroot/hfs-fence"]
		}
	}
	store := func(i *installation) string { return i.dir }
	copied := func(i *installation) string { return i.copyDir }
	root := func(*installation) string { return "/" }
	prop := func(ds, name, value string) func(*installation) {
		return func(i *installation) {
			i.props[ds] = map[string]string{"sync": "standard", "canmount": "on", "readonly": "off"}
			i.props[ds][name] = value
		}
	}
	const apart = "copy: on another pool than the store"
	for name, c := range map[string]struct {
		change func(*installation)
		want   []string
	}{
		"complete":            {func(*installation) {}, nil},
		"root mode":           {func(i *installation) { chmod(t, i.dir, 0o750) }, []string{"store: root directory", "records: readable"}},
		"directory mode":      {func(i *installation) { chmod(t, i.dir+"/audit", 0o755) }, []string{"store: directory audit"}},
		"directory missing":   {func(i *installation) { move(t, i.dir+"/attest") }, []string{"store: directory attest", "records: readable"}},
		"copy directory":      {func(i *installation) { move(t, i.copyDir+"/guard") }, []string{"copy: directory guard", "records: readable"}},
		"allowlist mode":      {func(i *installation) { chmod(t, i.dir+"/allowlist.bin", 0o600) }, []string{"store: allowlist.bin"}},
		"allowlist of copy":   {func(i *installation) { i.replace(i.copyDir+"/allowlist.bin", []byte("x"), 0o400) }, []string{"records: same allowlist in store and copy"}},
		"allowlist corrupt":   {func(i *installation) { i.replace(i.dir+"/allowlist.bin", []byte("x"), 0o400) }, []string{"records: same allowlist in store and copy", "records: allowlist"}},
		"permits on the disk": {func(i *installation) { i.mounts[i.dir+"/permits"] = i.mounts[i.dir] }, []string{"store: permits is emptied by a boot"}},
		"permits missing":     {func(i *installation) { move(t, i.dir+"/permits") }, []string{"store: permits is emptied by a boot"}},
		"permits for others":  {func(i *installation) { chmod(t, i.dir+"/permits", 0o755) }, []string{"store: permits is emptied by a boot"}},
		"key missing":         {func(i *installation) { move(t, i.dir+"/key/attest.ed25519") }, []string{"store: key/attest.ed25519 (not opened)"}},
		"key mode":            {func(i *installation) { chmod(t, i.dir+"/key/attest.ed25519", 0o440) }, []string{"store: key/attest.ed25519 (not opened)"}},
		"key linked": {func(i *installation) {
			if err := os.Link(i.dir+"/key/attest.ed25519", i.dir+"/key/second"); err != nil {
				t.Fatal(err)
			}
		}, []string{"store: key/attest.ed25519 (not opened)"}},
		"key empty":           {func(i *installation) { i.replace(i.dir+"/key/attest.ed25519", nil, 0o400) }, []string{"store: key/attest.ed25519 (not opened)"}},
		"key directory mode":  {func(i *installation) { chmod(t, i.dir+"/key", 0o755) }, []string{"store: directory key"}},
		"not ZFS":             {set(store, Mount{"ufs", "/dev/ada0p2", ""}), []string{"store: own dataset (/dev/ada0p2)", apart}},
		"no own dataset":      {set(store, Mount{"zfs", "zroot/var", "/var"}), []string{"store: own dataset (zroot/var)"}},
		"in boot environment": {set(store, Mount{"zfs", "zroot/ROOT/default/fence", ""}), []string{"store: own dataset (zroot/ROOT/default/fence)"}},
		"copy in boot env":    {set(copied, Mount{"zfs", "zroot/ROOT/other", ""}), []string{"copy: own dataset (zroot/ROOT/other)", apart}},
		"unknown root":        {set(root, Mount{"ufs", "/dev/ada0p2", "/"}), []string{"store: own dataset (zroot/hfs-fence)", "copy: own dataset (zdata/hfs-fence-copy)"}},
		"one pool":            {set(copied, Mount{"zfs", "zroot/hfs-fence-copy", ""}), []string{apart}},
		"sync disabled":       {prop("zroot/hfs-fence", "sync", "disabled"), []string{"store: dataset properties"}},
		"copy sync disabled":  {prop("zdata/hfs-fence-copy", "sync", "disabled"), []string{"copy: dataset properties"}},
		"not mounted at boot": {prop("zroot/hfs-fence", "canmount", "noauto"), []string{"store: dataset properties"}},
		"read-only copy":      {prop("zdata/hfs-fence-copy", "readonly", "on"), []string{"copy: dataset properties"}},
		"property unknown":    {func(i *installation) { delete(i.props, "zroot/hfs-fence") }, []string{"store: dataset properties"}},
		"corrupt tombstone": {func(i *installation) {
			for _, d := range []string{i.dir, i.copyDir} {
				write(t, filepath.Join(d, tomb), "x")
			}
		}, []string{"records: hfs-test0", "records: tombstone copy of hfs-test0"}},
		"tombstone only in the copy": {func(i *installation) { write(t, filepath.Join(i.copyDir, tomb), "x") }, []string{"records: tombstone copy of hfs-test0"}},
		"tombstone of a stranger":    {func(i *installation) { write(t, filepath.Join(i.copyDir, guard), "x") }, []string{"records: tombstones of enrolled VMs only"}},
	} {
		t.Run(name, func(t *testing.T) {
			i := installed(t)
			c.change(i)
			before := tree(t, i.dir, i.copyDir)
			if got := i.failed(); !slices.Equal(got, c.want) {
				t.Errorf("failed %q, want %q", got, c.want)
			}
			if after := tree(t, i.dir, i.copyDir); !slices.Equal(before, after) {
				t.Errorf("the check changed something:\n%+v\n%+v", before, after)
			}
		})
	}
}

// The check runs beside a broker, and on a host it knows nothing about it
// does not pass.
func TestInstallationCheckBesideABroker(t *testing.T) {
	i := installed(t)
	mustOpenCopied(t, i.dir, i.copyDir)
	if got := i.failed(); got != nil {
		t.Errorf("failed %q", got)
	}
	for _, f := range CheckInstallation(t.Context(), i.dir, i.copyDir, SystemHost()) {
		if f.What == "store: own dataset ()" && f.Err == nil {
			t.Error("a temporary directory passed as a dataset")
		}
	}
}

// Finding W2 of the review of mb5-local: the check knows pools by their names only.
// A second pool on the stick with the hosts' keys, on a file inside the first pool
// or on any device that can be pulled out passes it. The sheet has to name the
// device. When this fails the gap is closed: turn it round.
func TestKnownGapTheCheckDoesNotSeeWhatThePoolLiesOn(t *testing.T) {
	t.Parallel()
	i := installed(t)
	const onTheStick = "keys/homelabfs-fence-copy"
	i.mounts["/keys"] = Mount{"zfs", "keys", "/keys"}
	i.mounts[i.copyDir] = Mount{"zfs", onTheStick, i.copyDir}
	i.props[onTheStick] = i.props["zroot/hfs-fence"]
	if got := i.failed(); len(got) != 0 {
		t.Errorf("the check sees it now: %q", got)
	}
}

// A copy whose pool is not there (a stick pulled out, or not imported at a boot)
// leaves its empty mount point, in the root file system or not at all: the check
// fails, and the guard's exclusion refuses before anything starts.
func TestACopyWithoutItsPoolIsRefused(t *testing.T) {
	t.Parallel()
	i := installed(t)
	empty := filepath.Join(t.TempDir(), "copy")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	i.copyDir = empty
	i.mounts[empty] = Mount{"zfs", "zroot/ROOT/default", "/"}
	if got := i.failed(); !slices.Contains(got, "copy: on another pool than the store") || !slices.Contains(got, "copy: allowlist.bin") {
		t.Errorf("findings %q", got)
	}
	for _, dir := range []string{empty, empty + "-not-there"} {
		if x, err := ExcludeUnprivileged(i.dir, dir); err == nil {
			t.Errorf("excluded with the copy %s", dir)
			_ = x.Close()
		}
		// The refusal left no lock behind.
	}
	names, err := os.ReadDir(empty)
	if err != nil || len(names) != 0 {
		t.Errorf("something was made in the empty mount point: %v %v", names, err)
	}
}

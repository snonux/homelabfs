package sshexec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The statement of each guest makes the inventory of a run, once: a file that is there is never replaced.
func TestTheInventoryOfARun(t *testing.T) {
	t.Parallel()
	id := func(n byte) record.UUID { return record.UUID{0: 1, 15: n} }
	text := func(n byte) string { return fsapi.UUID(id(n)).String() }
	dir := t.TempDir()
	put := func(name string, raw []byte) string {
		name = filepath.Join(dir, name)
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	static := fmt.Appendf(nil, `{"format_version":1,"cluster_id":%q,"registry_revision":1,"nodes":[{"node_id":%q,"admission":"admitted","replication_addresses":["192.0.2.1"]}],"volumes":[]}`, text(1), text(2))
	sum := sha256.Sum256(static)
	allow, err := codec.EncodeAllowlist(codec.Allowlist{HostKeySHA256: record.Hash{1}, Datastore: codec.Datastore, Root: codec.DatastoreRoot, AttestationKey: [32]byte{1},
		Targets: []codec.EnrolledTarget{{Name: "hfs-test0", VM: id(3), Node: id(2), Cluster: id(1), ConfigPath: "/c", ConfigSHA256: record.Hash{1}, Datasets: []uint64{1}, Disks: []record.Hash{{2}}}}})
	if err != nil {
		t.Fatal(err)
	}
	said, err := collateral.Statement{StatedBy: "tester", VM: text(3), Guest: collateral.Guest{Node: text(2), Incarnation: text(4), Launch: text(5), ClusterSHA256: hex.EncodeToString(sum[:]), LoadedClusterSHA256: hex.EncodeToString(sum[:]),
		AllOriginVolumes: []string{text(6)}, Complete: true}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"inventory", "-run", text(7), "-allowlist", put("allowlist", allow), "-cluster", put("cluster.json", static), "-statement", put("guest0.json", said), "-out", filepath.Join(dir, "collateral.json")}
	var out bytes.Buffer
	c := cli{out: &out, file: filestore.ReadFileUnprivileged}
	if err := c.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "collateral.json"))
	if err != nil || !strings.Contains(out.String(), fmt.Sprintf("inventory of run %s: 1 guest(s), sha256 %x", text(7), sha256.Sum256(raw))) || !bytes.Contains(raw, []byte(`"name": "hfs-test0"`)) {
		t.Fatalf("%v: %s\n%s", err, out.String(), raw)
	}
	if err := c.run(t.Context(), args); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a second time: %v", err)
	}
	for says, change := range map[string]func([]string) []string{
		"usage":           func(a []string) []string { return a[:len(a)-2] },
		"-run":            func(a []string) []string { a[2] = "x"; return a },
		"names hfs-test0": func(a []string) []string { return append(a, "-statement", dir+"/hfs-test0.json") },
		"twice":           func(a []string) []string { return append(a, "-statement", dir+"/guest0.json") },
		"no such file":    func(a []string) []string { a[4] += ".none"; return a },
	} {
		if err := c.run(t.Context(), change(append([]string{}, args...))); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v", says, err)
		}
	}
}

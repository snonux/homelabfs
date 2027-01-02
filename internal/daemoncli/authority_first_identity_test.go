package daemoncli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func identify(config, dst string) []string {
	return []string{"authority-first-identity", "--disposable-validation", "--config", config, "--output", dst}
}

func fromIdentities(files []string, dst string) []string {
	return firstFrom(append([]string{"authority-first", "--disposable-validation", "--from-identities"}, "--output", dst), files)
}

// firstFrom puts the files of the nodes, of which a fourth one is D, before the last flag of args.
func firstFrom(args, files []string) []string {
	var of []string
	for m, name := range files {
		of = append(of, []string{"--a", "--b", "--c", "--d"}[m], name)
	}
	return slices.Insert(args, len(args)-2, of...)
}

// identified starts three daemons and lets each write its own identity file.
func identified(t *testing.T) (s *serveCluster, files []string, dst string) {
	t.Helper()
	s, _, dst = firstDaemons(t, retentionServeOptions)
	files = make([]string, len(s.configs))
	for m, c := range s.configs {
		files[m] = filepath.Join(filepath.Dir(dst), "node"+itoa(m))
		if err := Run(t.Context(), identify(configName(c), files[m]), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	return s, files, dst
}

func installFirst(t *testing.T, s *serveCluster, dst string) {
	t.Helper()
	for _, c := range s.admitted() {
		if err := Run(t.Context(), install(configName(c), dst), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
}

// The three files alone make the authority that the three configs make, and the
// daemons form with it.
func TestFirstIdentityInstall(t *testing.T) {
	s, files, dst := identified(t)
	var out bytes.Buffer
	if err := Run(t.Context(), fromIdentities(files, dst), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var report map[string]string
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report["source"] != dst || !strings.Contains(report["note"], "was not checked") {
		t.Fatalf("report %q: %v", out.String(), err)
	}
	got, err := readAuthority(dst)
	if err != nil {
		t.Fatal(err)
	}
	want, err := firstAuthority(t.Context(), firstArgs{nodes: []string{configName(s.configs[0]), configName(s.configs[1]), configName(s.configs[2])}, dst: dst + ".local"})
	if err != nil {
		t.Fatal(err)
	}
	// Four IDs are drawn anew for every authority.
	want.Registry, want.Closure = got.Registry, got.Closure
	want.Volumes[0].Generation, want.Volumes[0].Configuration = got.Volumes[0].Generation, got.Volumes[0].Configuration
	a, errA := record.NormalAuthorityHash(got)
	b, errB := record.NormalAuthorityHash(want)
	if a != b || errA != nil || errB != nil || report["authority_hash"] != hexHash(a) {
		t.Fatalf("from files %+v, from configs %+v", got, want)
	}
	if err := Run(t.Context(), fromIdentities(files, dst), io.Discard, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replacement of the source: %v", err)
	}
	installFirst(t, s, dst)
	s.await("three daemons ready", s.allReady)
	s.await("A has every earlier-data report", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	refuseFirst(t, identify(configName(s.configs[0]), dst), dst+".late")
}

// A node that started again after it wrote its file is not the launch that the
// authority names, and authority-first cannot see it. No data is at risk:
//   - A again: nobody is ready, since only the named launch may order.
//   - B again: A and C are ready, but A grants no first write without B's word.
//   - C again: the three form. The authority names no launch of C; A takes the
//     first that it meets, and that one looked at its disk itself. With
//     all_origin_nfs_lab it would not have started (TestLabNFSTakesOnlyAFirstStart).
//
// The restarted node itself cannot write a new file: it had two launches.
func TestFirstIdentityOfAnEndedLaunch(t *testing.T) {
	for m, role := range []string{"A", "B", "C"} {
		t.Run(role, func(t *testing.T) {
			s, files, dst := identified(t)
			s.stopOne(m)
			s.startOne(m, retentionServeOptions)
			refuseFirst(t, identify(configName(s.configs[m]), dst), files[m]+".again")
			if err := Run(t.Context(), fromIdentities(files, dst), io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			installFirst(t, s, dst)
			ready := func(m int) bool { return s.serves[m].node.Replication().Ready() == nil }
			write := func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil }
			bad := func() bool { return ready(0) && write() }
			switch m {
			case 0:
				s.await("the authority everywhere", func() bool {
					return s.serves[0].node.Replication().Installed() && s.serves[1].node.Replication().Installed() && s.serves[2].node.Replication().Installed()
				})
				bad = func() bool { return ready(0) || ready(1) || ready(2) }
			case 1:
				s.await("A and C ready", func() bool { return ready(0) && ready(2) })
			case 2:
				s.await("three nodes that may write", func() bool { return s.allReady() && write() })
				return
			}
			for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if bad() {
					t.Fatal("an ended launch does not hold the volume back")
				}
			}
		})
	}
}

// The file has the public facts and nothing else, and is private and never replaced.
func TestFirstIdentityFile(t *testing.T) {
	s, files, _ := identified(t)
	id := s.serves[1].node.Identity()
	raw, err := os.ReadFile(files[1])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if hash, _ := got["registry_sha256"].(string); len(hash) != 64 {
		t.Fatalf("registry hash: %s", raw)
	}
	delete(got, "registry_sha256")
	want := map[string]any{"format_version": 1., "cluster_id": uuidN(1).String(), "registry_revision": 1., "volume_id": uuidN(7).String(), "promise_generation": uuidN(11).String(),
		"replication_port": float64(s.configs[1].AllOriginPort), "all_origin_nfs_lab": false, "all_origin_nfs_lab_large": false, "all_origin_retirement": false, "all_origin_nameless_end": false, "node_id": id.Node.String(), "incarnation_id": id.Incarnation.String()}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("file %v, want %v", got, want)
	}
	lab := s.configs[1]
	withLabNFS(&lab, "127.0.0.1:20490")
	writeAllOrigin(t, configName(lab), lab)
	if x, err := identifyFirst(t.Context(), configName(lab), files[1]+".lab", false); err != nil || !x.NFSLab {
		t.Fatalf("with all_origin_nfs_lab: %+v, %v", x, err)
	}
	withLabMount(&lab, "127.0.0.1:20490")
	lab.AllOriginNFSLabLarge = true
	writeAllOrigin(t, configName(lab), lab)
	if x, err := identifyFirst(t.Context(), configName(lab), files[1]+".large", false); err != nil || !x.NFSLab || !x.Large {
		t.Fatalf("with all_origin_nfs_lab_large: %+v, %v", x, err)
	}
	withLabRetirement(&lab)
	writeAllOrigin(t, configName(lab), lab)
	if x, err := identifyFirst(t.Context(), configName(lab), files[1]+".retires", false); err != nil || !x.Retires || !x.Ends {
		t.Fatalf("with all_origin_retirement: %+v, %v", x, err)
	}
	writeAllOrigin(t, configName(lab), s.configs[1])
	if info, err := os.Lstat(files[1]); err != nil || info.Mode() != 0o600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	if err := Run(t.Context(), identify(configName(s.configs[1]), files[1]), io.Discard, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replacement of the file: %v", err)
	}
	if again, err := os.ReadFile(files[1]); err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("the file changed: %s, %v", again, err)
	}
}

// Each node's own checks are those of authority-first on one host.
func TestFirstIdentityScope(t *testing.T) {
	s, _, source := firstDaemons(t, retentionServeOptions)
	c, dst := s.configs[1], source+".node"
	args := identify(configName(c), dst)
	refuseFirst(t, slices.Delete(slices.Clone(args), 1, 2), dst)
	refuseFirst(t, append([]string{args[0], "--config", configName(c)}, args[1:]...), dst)
	refuseFirst(t, []string{args[0], args[1], "--output", dst}, dst)
	refuseFirst(t, args, "node")
	refuseFirst(t, args, filepath.Join(c.ControlDir, "node"))
	refuseFirst(t, args, c.AllOriginAuthority)
	refused := func(why string, change func(*Config)) {
		t.Helper()
		other := c
		change(&other)
		writeAllOrigin(t, configName(c), other)
		err := Run(t.Context(), args, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), why) || present(dst) {
			t.Fatalf("wanted %q, got %v", why, err)
		}
	}
	refused("needs all_origin_client_io", func(c *Config) { c.AllOriginClientIO = false })
	refused("needs all_origin_client_io", func(c *Config) { c.AllOriginReadiness = true })
	refused("names a different node", func(c *Config) { c.ControlDir = s.configs[0].ControlDir })
	refused("not admitted", func(c *Config) { c.NodeID = uuidN(40).String() })
	refused("three nodes and no earlier volumes", func(c *Config) { c.AllOriginCluster = twoNodes(t, c.AllOriginCluster) })
	writeAllOrigin(t, configName(c), c)
	s.stopOne(1)
	refuseFirst(t, args, dst)
}

// twoNodes is the registry in name without its third node.
func twoNodes(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	nodes, _ := r["nodes"].([]any)
	r["nodes"] = nodes[:2]
	return writeIdentity(t, filepath.Join(t.TempDir(), "two.json"), r)
}

func writeIdentity(t *testing.T, name string, x any) string {
	t.Helper()
	raw, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// threeIdentities are files as three nodes write them, without any daemon.
func threeIdentities(t *testing.T) (ids [3]firstIdentity, files []string, dst string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files = make([]string, len(ids))
	for m := range ids {
		ids[m] = firstIdentity{Version: 1, Cluster: uuidN(1).String(), Revision: 3, Registry: strings.Repeat("ab", 32), Volume: uuidN(7).String(), Promise: uuidN(11).String(),
			Port: 7000, NFSLab: true, Node: uuidN(byte(m + 2)).String(), Incarnation: uuidN(byte(m + 20)).String()}
		files[m] = writeIdentity(t, filepath.Join(dir, "node"+itoa(m)), ids[m])
	}
	return ids, files, filepath.Join(dir, "source")
}

func TestFromIdentitiesMustAgree(t *testing.T) {
	ids, files, dst := threeIdentities(t)
	for name, c := range map[string]struct {
		change func(*firstIdentity)
		why    string
	}{
		"another cluster":          {func(x *firstIdentity) { x.Cluster = uuidN(30).String() }, "one static registry"},
		"another revision":         {func(x *firstIdentity) { x.Revision++ }, "one static registry"},
		"another registry":         {func(x *firstIdentity) { x.Registry = strings.Repeat("cd", 32) }, "one static registry"},
		"another volume":           {func(x *firstIdentity) { x.Volume = uuidN(31).String() }, "common volume"},
		"another promise":          {func(x *firstIdentity) { x.Promise = uuidN(32).String() }, "common volume"},
		"another port":             {func(x *firstIdentity) { x.Port++ }, "common volume"},
		"no NFS there":             {func(x *firstIdentity) { x.NFSLab = false }, "all_origin_nfs_lab on every node"},
		"more room there":          {func(x *firstIdentity) { x.Large = true }, "all_origin_nfs_lab_large on every node"},
		"retirement there":         {func(x *firstIdentity) { x.Retires = true }, "all_origin_retirement and all_origin_nameless_end"},
		"another end of names":     {func(x *firstIdentity) { x.Ends = true }, "all_origin_retirement and all_origin_nameless_end"},
		"the node of A":            {func(x *firstIdentity) { x.Node = ids[0].Node }, "three distinct nodes"},
		"the launch of A":          {func(x *firstIdentity) { x.Incarnation = ids[0].Incarnation }, "ambiguous first launch"},
		"a format to come":         {func(x *firstIdentity) { x.Version = 2 }, "unsupported format"},
		"no format":                {func(x *firstIdentity) { x.Version = 0 }, "unsupported format"},
		"no revision":              {func(x *firstIdentity) { x.Revision = 0 }, "invalid registry"},
		"a short hash":             {func(x *firstIdentity) { x.Registry = "ab" }, "invalid registry"},
		"no port":                  {func(x *firstIdentity) { x.Port = 0 }, "replication port"},
		"a port out of range":      {func(x *firstIdentity) { x.Port = 65536 }, "replication port"},
		"a node that is no UUID":   {func(x *firstIdentity) { x.Node = "f1" }, "UUID"},
		"a launch that is no UUID": {func(x *firstIdentity) { x.Incarnation = "" }, "UUID"},
	} {
		x := ids[2]
		c.change(&x)
		writeIdentity(t, files[2], x)
		err := Run(t.Context(), fromIdentities(files, dst), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.why) || present(dst) {
			t.Errorf("%s: %v", name, err)
		}
	}
	writeIdentity(t, files[2], ids[2])
	if err := Run(t.Context(), fromIdentities(files, dst), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

// The reader takes one private regular file with every field once and no other.
func TestFromIdentitiesReadsStrictly(t *testing.T) {
	_, files, dst := threeIdentities(t)
	good, err := os.ReadFile(files[2])
	if err != nil {
		t.Fatal(err)
	}
	text := string(good)
	for name, bad := range map[string]string{
		"an unknown field":   strings.Replace(text, "{", `{"address":"10.0.0.1",`, 1),
		"a field twice":      strings.Replace(text, "{", `{"format_version":1,`, 1),
		"a field in capital": strings.Replace(text, "node_id", "Node_ID", 1),
		"a missing field":    strings.Replace(text, `"all_origin_nfs_lab":true,`, "", 1),
		"a null":             strings.Replace(text, "true", "null", 1),
		"two documents":      text + text,
		"half of it":         text[:len(text)/2],
		"nothing":            "",
		"more than 64 KiB":   text + strings.Repeat(" ", maxJSONFile),
	} {
		if err := os.WriteFile(files[2], []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Run(t.Context(), fromIdentities(files, dst), io.Discard, io.Discard); err == nil || present(dst) {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := os.WriteFile(files[2], good, 0o600); err != nil {
		t.Fatal(err)
	}
	link := files[2] + ".link"
	if err := os.Symlink(files[2], link); err != nil {
		t.Fatal(err)
	}
	refuseFirst(t, fromIdentities([]string{files[0], files[1], link}, dst), dst)
	refuseFirst(t, fromIdentities([]string{files[0], files[1], filepath.Dir(dst)}, dst), dst)
	refuseFirst(t, slices.Delete(fromIdentities(files, dst), 2, 3), dst) // they are no configs
	if err := os.Chmod(files[2], 0o644); err != nil {                    //nolint:gosec // to be refused
		t.Fatal(err)
	}
	refuseFirst(t, fromIdentities(files, dst), dst)
}

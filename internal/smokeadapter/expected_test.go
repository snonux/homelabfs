package smokeadapter

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
)

// exported lists what is in the export of the test, with the root of a replicated volume.
func (m *machines) exported(t *testing.T) []treedigest.Object {
	t.Helper()
	tree, err := exportedTree(m.path("export"))
	must(t, err)
	return tree
}

func exportedTree(top string) (tree []treedigest.Object, err error) {
	return tree, filepath.WalkDir(top, func(at string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var st syscall.Stat_t
		if err := syscall.Lstat(at, &st); err != nil {
			return err
		}
		name := strings.TrimPrefix(strings.TrimPrefix(at, top), "/")
		o := treedigest.Object{Names: []string{name}, Kind: fsapi.Directory, Mode: uint16(st.Mode & 0o7777), UID: st.Uid, GID: st.Gid}
		if name == "" {
			o.Mode = 0o755
		}
		if st.Mode&syscall.S_IFMT == syscall.S_IFREG {
			raw, err := os.ReadFile(at)
			if err != nil {
				return err
			}
			o.Kind, o.Size, o.SHA256 = fsapi.Regular, uint64(len(raw)), sha256.Sum256(raw)
		}
		tree = append(tree, o)
		return nil
	})
}

// written is a lab after L02 to L06, each passed with the real probe's code and with a login
// whose umask would give other modes.
func written(t *testing.T) *machines {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: the probe runs as root in the guest")
	}
	m := writing(t, "os.umask(0o077)")
	for _, operation := range treeSteps {
		if r, err := m.step(t, operation); err != nil || !r.Success {
			t.Fatalf("%s: %q, %v", operation, r.Message, err)
		}
		m.req.Plan.Steps = append(m.req.Plan.Steps, labrunner.Step{ID: operation + "-0", Test: operation, Contract: "live-smoke-v1:" + operation + ":" + m.req.Volume})
	}
	return m
}

// expectedDigest is the digest at checkpoint, or none without every record.
func expectedDigest(req labrunner.SmokeRequest, checkpoint uint64) (string, error) {
	want, err := expectedOf(req, treeSteps)
	if err != nil {
		return "", err
	}
	return want.digest(checkpoint)
}

// The controller's records alone give the digest of what the probe really left.
func TestExpectedDigestIsWhatTheProbeLeft(t *testing.T) {
	t.Parallel()
	m := written(t)
	made, err := readMade(m.req)
	must(t, err)
	volume, err := fsapi.ParseUUID(made.VolumeID)
	must(t, err)
	tree := m.exported(t)
	want, err := treedigest.Digest(volume, 26, tree)
	must(t, err)
	got, err := expectedDigest(m.req, 26)
	if err != nil || got != want || len(tree) != 12 {
		expected, terr := expectedTree(m.req, treeSteps)
		t.Fatalf("%s, %v; want %s of %d objects\n%+v, %v\n%+v", got, err, want, len(tree), expected, terr, tree)
	}
	// One wrong bit in the volume is another digest.
	must(t, os.Chmod(m.path("export", "hfs-smoke-run-L05", "locked"), 0o640))
	if other, err := treedigest.Digest(volume, 26, m.exported(t)); err != nil || other == got {
		t.Errorf("another mode: %s, %v", other, err)
	}
}

// Without every record there is no expected digest, and none of a part.
func TestExpectedDigestNeedsEveryRecord(t *testing.T) {
	t.Parallel()
	m := written(t)
	at := func(operation string) labrunner.SmokeRequest {
		req := m.req
		req.Step.ID = operation + "-0"
		return req
	}
	edit := func(from, to string) func([]byte) []byte {
		return func(raw []byte) []byte {
			if !strings.Contains(string(raw), from) {
				t.Fatalf("no %q in %s", from, raw)
			}
			return []byte(strings.Replace(string(raw), from, to, 1))
		}
	}
	without := func(key string) func([]byte) []byte {
		return func(raw []byte) []byte {
			fields := map[string]json.RawMessage{}
			must(t, json.Unmarshal(raw, &fields))
			delete(fields, key)
			raw, err := json.Marshal(fields)
			must(t, err)
			return raw
		}
	}
	gone := func([]byte) []byte { return nil }
	l6 := operationPath(at("L06"))
	for name, tc := range map[string]struct {
		path string
		edit func([]byte) []byte
	}{
		"no create":               {madePath(m.req), gone},
		"no step":                 {operationPath(at("L03")), gone},
		"another run's step":      {operationPath(at("L03")), edit(m.req.PlanHash, strings.Repeat("0", 64))},
		"another step's":          {operationPath(at("L03")), edit(`"L03-0"`, `"L02-0"`)},
		"another operation":       {operationPath(at("L03")), edit(`"operation": "L03"`, `"operation": "L05"`)},
		"no list of files":        {operationPath(at("L03")), without("files")},
		"no list of databases":    {l6, without("unpredicted")},
		"no digest":               {operationPath(at("L03")), edit(sum([]byte("fi")), "")},
		"a mode that is none":     {operationPath(at("L04")), edit(`"0600"`, `"0x18"`)},
		"no read-back":            {seenPath(at("L06")), gone},
		"another run's read-back": {seenPath(at("L06")), edit(m.req.PlanHash, strings.Repeat("0", 64))},
		"another file read back":  {seenPath(at("L06")), edit("database-WAL", "database-WAX")},
		"a file nobody read":      {l6, edit(`"database-WAL"`, `"database-WAL", "third"`)},
	} {
		raw, err := os.ReadFile(tc.path)
		must(t, err)
		if changed := tc.edit(raw); changed == nil {
			must(t, os.Remove(tc.path))
		} else {
			must(t, os.WriteFile(tc.path, changed, 0o600))
		}
		if got, err := expectedDigest(m.req, 26); err == nil || got != "" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		must(t, os.WriteFile(tc.path, raw, 0o600))
	}
	if _, err := expectedDigest(m.req, 26); err != nil {
		t.Errorf("with all of them again: %v", err)
	}
	if got, err := expectedDigest(m.req, 0); err == nil || got != "" {
		t.Errorf("checkpoint 0: %q, %v", got, err)
	}
	m.req.Plan.Steps = nil
	if got, err := expectedDigest(m.req, 26); err == nil || got != "" {
		t.Errorf("a plan without steps: %q, %v", got, err)
	}
}

// L06 passes only if what the client read is what the owner's journal has.
func TestDatabasesAreReadBack(t *testing.T) {
	t.Parallel()
	const run = `
real_run = Probe.run
def lying(self):
    said = real_run(self)
    %s
    return said
Probe.run = lying`
	for name, tc := range map[string]struct{ change, want string }{
		"another content": {`said["history"][1]["sha256"] = "0" * 64`, "the client read"},
		"another size":    {`said["history"][1]["length"] += 1`, "the client read"},
		"not read":        {`del said["history"][1]`, "read back 1 files"},
		"another file":    {`said["history"].reverse()`, "not database-DELETE"},
		"too long":        {`said["history"][0]["length"] = 32769`, "not database-DELETE"},
		"no digest":       {`said["history"][0]["sha256"] = "A" * 64`, "not database-DELETE"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := writing(t, fmt.Sprintf(run, tc.change))
			r, err := m.step(t, "L06")
			if err != nil || r.Success || !strings.Contains(r.Message, tc.want) {
				raw, _ := json.Marshal(r)
				t.Errorf("%.2000s, %v", raw, err)
			}
			if _, err := os.Stat(seenPath(m.req)); err == nil {
				t.Error("a record of what was not confirmed")
			}
		})
	}
}

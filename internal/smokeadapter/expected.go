package smokeadapter

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
)

// The expected side of L08 (docs/Live-smoke-tests.md, "The digest of the replicas"): what the
// controller's own records say a replica must have. L07 has the tree before it asks any
// replica, and both steps compare the answers with its digest (replicas.go).

// maxDatabase is the probe's limit for each SQLite file.
const maxDatabase = 8 * 4096

// treeSteps are the steps before L07 that leave a directory. The adapter always takes all of
// them; the trial in VMs leaves L06 out, which does not fit in the volume of the lab mount.
var treeSteps = []string{"L02", "L03", "L04", "L05", "L06"}

// seenFiles is the record of what the client read back of files that no plan determines,
// written once the owner's journal has said the same.
type seenFiles struct {
	PlanHash string        `json:"plan_hash"`
	Step     string        `json:"step"`
	Volume   string        `json:"volume"`
	Files    []writtenFile `json:"files"`
}

func seenPath(req labrunner.SmokeRequest) string {
	return filepath.Join(req.Plan.StateDir, "smoke-seen."+req.Volume+"."+req.Step.ID+".json")
}

// readBack is what the probe read of the step's Unpredicted, in their order.
func (p probed) readBack(o operation) ([]writtenFile, error) {
	if len(o.Unpredicted) == 0 {
		return nil, nil
	}
	if len(p.History) != len(o.Unpredicted) {
		return nil, refused("the probe read back %d files, not %q", len(p.History), o.Unpredicted)
	}
	var out []writtenFile
	for i, name := range o.Unpredicted {
		var read struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
			Length int    `json:"length"`
		}
		if err := json.Unmarshal(p.History[i], &read); err != nil || read.Name != name || !validSHA256(read.SHA256) || read.Length <= 0 || read.Length > maxDatabase {
			return nil, refused("the probe read back %.300q, not %s", p.History[i], name)
		}
		out = append(out, writtenFile{Name: name, Size: read.Length, SHA256: read.SHA256})
	}
	return out, nil
}

func validSHA256(text string) bool {
	raw, err := hex.DecodeString(text)
	return err == nil && len(raw) == 32 && hex.EncodeToString(raw) == text
}

// expected is what every replica of a volume must have.
type expected struct {
	volume fsapi.UUID
	tree   []treedigest.Object
}

// expectedOf takes it from the records of create and of steps alone.
func expectedOf(req labrunner.SmokeRequest, steps []string) (expected, error) {
	m, err := readMade(req)
	if err != nil {
		return expected{}, err
	}
	volume, err := fsapi.ParseUUID(m.VolumeID)
	if err != nil {
		return expected{}, err
	}
	tree, err := expectedTree(req, steps)
	return expected{volume, tree}, err
}

func (e expected) digest(checkpoint uint64) (string, error) {
	return treedigest.Digest(e.volume, checkpoint, e.tree)
}

// expectedTree needs the record of each of steps exactly once: the volume was new, so nothing
// else is in it.
func expectedTree(req labrunner.SmokeRequest, steps []string) ([]treedigest.Object, error) {
	// A replicated volume starts with this root (normalnode.EmptyBaseline).
	tree := []treedigest.Object{{Names: []string{""}, Kind: fsapi.Directory, Mode: 0o755}}
	for _, name := range steps {
		o, err := recordOf(req, name)
		if err != nil {
			return nil, err
		}
		mode := uint16(0o700) // as the probe makes it
		if name == "L04" {
			mode = 0o755 // so that another user gets as far as the file
		}
		tree = append(tree, treedigest.Object{Names: []string{o.Directory}, Kind: fsapi.Directory, Mode: mode})
		for _, f := range slices.Concat(o.Files, o.seen) {
			file, err := f.object(o.Directory)
			if err != nil {
				return nil, err
			}
			tree = append(tree, file)
		}
	}
	return tree, nil
}

// recordOf reads what the controller wrote of one step, with what the client saw.
func recordOf(req labrunner.SmokeRequest, name string) (operation, error) {
	at := slices.IndexFunc(req.Plan.Steps, func(s labrunner.Step) bool {
		return s.Test == name && s.Contract == "live-smoke-v1:"+name+":"+req.Volume
	})
	if at < 0 {
		return operation{}, refused("the plan has no %s for %s", name, req.Volume)
	}
	req.Step, req.Operation = req.Plan.Steps[at], name
	var o operation
	if err := labrunner.ReadJSON(operationPath(req), &o); err != nil {
		return o, refused("record of %s: %w", name, err)
	}
	if o.PlanHash != req.PlanHash || o.Step != req.Step.ID || o.Operation != name || o.Volume != req.Volume {
		return o, refused("the record of %s is of another step", name)
	}
	// The plan alone says what a step leaves, so a record that lost a file is none.
	want := operationOf(req, nil, o.RootFileID)
	if o.Directory != want.Directory || !reflect.DeepEqual(o.Files, want.Files) || !slices.Equal(o.Unpredicted, want.Unpredicted) {
		return o, refused("the record of %s does not name what the step leaves", name)
	}
	if len(o.Unpredicted) == 0 {
		return o, nil
	}
	var s seenFiles
	if err := labrunner.ReadJSON(seenPath(req), &s); err != nil {
		return o, refused("what the client read in %s: %w", name, err)
	}
	if s.PlanHash != o.PlanHash || s.Step != o.Step || s.Volume != o.Volume || !slices.EqualFunc(s.Files, o.Unpredicted, func(f writtenFile, name string) bool { return f.Name == name }) {
		return o, refused("what the client read in %s is of another step, or not of %q", name, o.Unpredicted)
	}
	o.seen = s.Files
	return o, nil
}

// object is the file in the tree. The probe runs as root with umask 022, so what the record
// does not name is 0:0 and 0644.
func (f writtenFile) object(dir string) (treedigest.Object, error) {
	out := treedigest.Object{Names: []string{dir + "/" + f.Name}, Kind: fsapi.Regular, Mode: 0o644}
	var errs []error
	if f.Mode != "" {
		mode, err := strconv.ParseUint(f.Mode, 8, 12)
		out.Mode, errs = uint16(mode), append(errs, err)
	}
	if f.Owner != nil {
		if min(f.Owner.UID, f.Owner.GID) < 0 || max(f.Owner.UID, f.Owner.GID) > math.MaxUint32 {
			errs = append(errs, refused("owner %+v", *f.Owner))
		}
		out.UID, out.GID = uint32(f.Owner.UID), uint32(f.Owner.GID) //nolint:gosec // checked above
	}
	digest, err := hex.DecodeString(f.SHA256)
	if err != nil || len(digest) != len(out.SHA256) || f.Size < 0 {
		errs = append(errs, refused("size %d, SHA-256 %q", f.Size, f.SHA256))
	}
	copy(out.SHA256[:], digest)
	out.Size = uint64(max(f.Size, 0))
	if err := errors.Join(errs...); err != nil {
		return out, refused("record of %s: %w", out.Names[0], err)
	}
	return out, nil
}

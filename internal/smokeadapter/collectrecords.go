package smokeadapter

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// What collect says of the records on the controller. Nothing here contacts a machine or
// changes a file.

// writeSteps are the steps in which the probe writes.
var writeSteps = append(slices.Clone(treeSteps), "L09")

// maxRecord bounds a record as labrunner.ReadJSON does.
const maxRecord = 4 << 20

// ledgerView is what the ledger has of one volume.
type ledgerView struct {
	ends commandEnds
	open []string // commands without a certain end
	ids  map[string]string
}

// wrote reports whether the probe of the operation has a recorded end after which its work is done.
func (l ledgerView) wrote(operation string) bool {
	id := l.ids[operation]
	for key, end := range l.ends {
		if id != "" && attemptOf(key) == id+".probe" && did(end) {
			return true
		}
	}
	return false
}

// fileSums are the digests of many small files as one: the SHA-256 of what sha256sum prints for
// them, in the byte order of their names.
type fileSums struct {
	Files  int    `json:"files"`
	SHA256 string `json:"sha256_of_sha256sum"`
}

// digestOf is the SHA-256 of a file.
func digestOf(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxRecord+1))
	if err == nil && len(raw) > maxRecord {
		err = fmt.Errorf("%s has more than %d bytes", filepath.Base(path), maxRecord)
	}
	return sum(raw), err
}

// stepOf is req for the step of one operation on its volume.
func stepOf(req labrunner.SmokeRequest, operation string) (labrunner.SmokeRequest, error) {
	at := slices.IndexFunc(req.Plan.Steps, func(s labrunner.Step) bool { return s.Contract == "live-smoke-v1:"+operation+":"+req.Volume })
	if at < 0 {
		return req, refused("the plan has no %s for %s", operation, req.Volume)
	}
	req.Step, req.Operation = req.Plan.Steps[at], operation
	return req, nil
}

// checksums is the check for one volume: every record that a whole run leaves is there and is of
// this plan. The digest of one that is there goes into the evidence, also if it is a wrong one.
func (g *gathered) checksums() {
	const check = "checksums"
	g.f.needs(check, "records", "commands")
	digests := map[string]string{}
	add := func(what, path string, err error) {
		digest, rerr := digestOf(path)
		if rerr == nil {
			digests[what] = digest
		}
		if err = cmp.Or(err, rerr); err != nil {
			g.f.lacks(check, what+": "+err.Error())
		}
	}
	_, err := readMade(g.req)
	add("create", madePath(g.req), err)
	probe := slices.IndexFunc(g.req.Plan.Artifacts, func(a labrunner.Artifact) bool { return a.ID == g.req.Plan.Live.Probe })
	for _, name := range writeSteps {
		step, err := stepOf(g.req, name)
		if err != nil {
			g.f.lacks(check, err.Error())
			continue
		}
		o, err := recordOf(g.req, name)
		if err == nil && (probe < 0 || o.ProbeSHA256 != g.req.Plan.Artifacts[probe].SHA256) {
			err = refused("the record names another probe than the plan: %s", o.ProbeSHA256)
		}
		add(name, operationPath(step), err)
		if len(operationOf(step, nil, 0).Unpredicted) != 0 {
			add(name+" read back", seenPath(step), nil) // recordOf judged it
		}
	}
	add("L07 receipt", labrunner.SmokeOraclePath(g.req.Plan, g.req.Volume), g.oracle())
	_ = g.f.note(check, "records", digests, nil)
}

// oracle reads the receipt that the driver kept of L07 and holds it to the records of now.
func (g *gathered) oracle() error {
	var r labrunner.SmokeReceipt
	if err := labrunner.ReadJSON(labrunner.SmokeOraclePath(g.req.Plan, g.req.Volume), &r); err != nil {
		return refused("no receipt of L07: %w", err)
	}
	step, err := stepOf(g.req, "L07")
	if err != nil {
		return err
	}
	if r.PlanHash != g.req.PlanHash || r.Volume != g.req.Volume || r.Step != step.Step.ID || !r.Terminal || !r.Success || r.Checkpoint == 0 {
		return refused("the receipt of L07 is of another step, or not of one that passed")
	}
	g.checkpoint = r.Checkpoint
	want, err := expectedOf(g.req, treeSteps)
	if err != nil {
		return err
	}
	digest, err := want.digest(r.Checkpoint)
	if err == nil && digest != r.OracleDigest {
		err = refused("the records give the digest %s at checkpoint %d, L07 had %.100q", digest, r.Checkpoint, r.OracleDigest)
	}
	return err
}

// history is the check for one volume: every command that was sent has a certain end after which
// its work was done, and every step that writes has its record and one such probe.
func (g *gathered) history() {
	const check = "operation-history"
	g.f.needs(check, "commands")
	g.ledger = ledgerView{ends: commandEnds{}, ids: map[string]string{}}
	for _, name := range writeSteps {
		if step, err := stepOf(g.req, name); err == nil {
			g.ledger.ids[name] = step.Step.ID
		}
	}
	entries, err := os.ReadDir(g.req.Plan.StateDir)
	if err != nil {
		g.f.lacks(check, err.Error())
		return
	}
	said, lines, files := map[string]string{}, "", 0
	for _, e := range entries {
		key, sent := g.keyOf(e.Name(), sentPrefix)
		ended := false
		if !sent {
			key, ended = g.keyOf(e.Name(), endedPrefix)
		}
		if !sent && !ended {
			continue
		}
		digest, err := digestOf(filepath.Join(g.req.Plan.StateDir, e.Name()))
		if err != nil {
			g.f.lacks("checksums", key+": "+err.Error())
			continue
		}
		lines += digest + "  " + e.Name() + "\n"
		files++
		if ended {
			if _, err := os.Lstat(filepath.Join(g.req.Plan.StateDir, sentPrefix+g.v.ID+"."+key+".json")); err != nil {
				g.f.lacks("checksums", key+": an end without the record of what was sent: "+err.Error())
			}
			continue
		}
		if err := g.sentHere(key); err != nil {
			g.f.lacks("checksums", key+": "+err.Error())
		}
		end, err := readEnd(filepath.Join(g.req.Plan.StateDir, endedPrefix+g.v.ID+"."+key+".json"))
		if err != nil {
			said[key] = "no certain end"
			g.ledger.open = append(g.ledger.open, key)
			g.f.lacks(check, key+" has no certain end: "+err.Error())
			continue
		}
		g.ledger.ends[key] = end
		switch {
		case !end.Sent:
			said[key] = "not sent"
		case end.Busy:
			said[key] = "in use"
		default:
			said[key] = "exit " + strconv.Itoa(end.Exit)
		}
	}
	if files != 0 {
		_ = g.f.note("checksums", "commands", fileSums{files, sum([]byte(lines))}, nil)
	}
	_ = g.f.note(check, "commands", said, nil)
	g.whole()
}

// whole says which steps the ledger and the records do not show as done.
func (g *gathered) whole() {
	const check = "operation-history"
	steps, err := stepsOf(g.req)
	if err != nil {
		g.f.lacks(check, err.Error())
	}
	if len(g.ledger.open) == 0 { // else unclean would call an unknown end none
		if why := g.ledger.ends.unclean(steps); why != "" {
			g.f.lacks(check, why)
		}
	}
	if !g.ledger.ends.any("mount", did) {
		g.f.lacks(check, "create has no mount on record that was done")
	}
	recorded := map[string]bool{}
	for _, o := range steps {
		recorded[o.Step] = true
	}
	for _, name := range writeSteps {
		id := g.ledger.ids[name]
		if slices.ContainsFunc(g.ledger.open, func(key string) bool { return attemptOf(key) == id+".probe" }) {
			continue // said already
		}
		if !g.ledger.wrote(name) || !recorded[id] {
			g.f.lacks(check, cmp.Or(id, name)+" has no record, or no probe that was done")
		}
	}
}

// keyOf is STEP.COMMAND, with .NUMBER from the second attempt on, of a file of the ledger for
// this volume.
func (g *gathered) keyOf(file, prefix string) (string, bool) {
	key, ok := strings.CutPrefix(file, prefix+g.v.ID+".")
	key, is := strings.CutSuffix(key, ".json")
	return key, ok && is
}

// sentHere says why the record of a command is not one of this plan under its own name, or nothing.
func (g *gathered) sentHere(key string) error {
	var r sentRecord
	if err := labrunner.ReadJSON(filepath.Join(g.req.Plan.StateDir, sentPrefix+g.v.ID+"."+key+".json"), &r); err != nil {
		return err
	}
	name := ledger{volume: g.v.ID, step: r.Step}.key(r.Command, r.Attempt)
	if r.PlanHash != g.req.PlanHash || name != g.v.ID+"."+key+".json" {
		return refused("the record is of another plan or command: %.12s, %.100q", r.PlanHash, name)
	}
	return nil
}

// foreignRecords looks for records that no step of this plan can have written. It judges only
// the names that the adapter and the driver give their own records.
func foreignRecords(req labrunner.SmokeRequest, f findings) {
	const check = "checksums"
	entries, err := os.ReadDir(req.Plan.StateDir)
	if err != nil {
		f.lacks(check, "controller: "+err.Error())
		return
	}
	single := map[string]bool{} // whole names
	steps := map[string]bool{}  // VOLUME.STEP
	for _, v := range req.Plan.Live.Volumes {
		one := req
		one.Volume = v.ID
		for _, path := range []string{madePath(one), labrunner.SmokeOraclePath(one.Plan, one.Volume), lockPrefix + v.ID} {
			single[filepath.Base(path)] = true
		}
		for _, s := range req.Plan.Steps {
			if strings.HasSuffix(s.Contract, ":"+v.ID) {
				one.Step = s
				steps[v.ID+"."+s.ID] = true
				single[filepath.Base(operationPath(one))], single[filepath.Base(seenPath(one))] = true, true
			}
		}
	}
	for _, e := range entries {
		name := e.Name()
		for _, prefix := range []string{sentPrefix, endedPrefix} {
			if key, ok := strings.CutPrefix(name, prefix); ok && !steps[attemptOf(key)] {
				f.lacks(check, name+": a record of no step of this plan")
			}
		}
		for _, prefix := range []string{"smoke-made.", "smoke-operation.", "smoke-seen.", "smoke-oracle-", lockPrefix} {
			if strings.HasPrefix(name, prefix) && !single[name] {
				f.lacks(check, name+": a record of no step of this plan")
			}
		}
	}
}

// journalSteps are the states that the runner wrote down of all steps, and why they are not those
// of a run in which every step before this one ended without a failure.
func journalSteps(req labrunner.SmokeRequest) (map[string]string, error) {
	var s labrunner.State
	states := map[string]string{}
	if err := labrunner.ReadJSON(filepath.Join(req.Plan.StateDir, journalName), &s); err == nil {
		for _, r := range s.Results {
			states[r.ID] = r.Status
		}
	}
	return states, cleanJournal(req)
}

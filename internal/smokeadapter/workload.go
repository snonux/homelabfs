package smokeadapter

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// Slice A4: the steps in which the guest probe writes into the volume that create made.

// probeChecks are what the probe itself proves in each step that writes, in its order.
var probeChecks = map[string][]string{
	"L02": {"write-fsync-reopen-checksum", "numeric-identities"},
	"L03": {"mkdir-rmdir", "rename-replace", "truncate", "hardlink", "unlink-open"},
	"L04": {"uid-gid-mode", "allowed-access", "denied-access"},
	"L05": {"flock-contention", "fcntl-contention", "mmap-flush-sync"},
	"L06": {"sqlite-delete-full", "sqlite-wal-full", "sqlite-reopen-integrity"},
	"L09": {"bounded-mix"},
}

// contentCheck is the one of a step's checks that also needs the owner's journal.
var contentCheck = map[string]string{"L02": "write-fsync-reopen-checksum", "L03": "truncate", "L04": "uid-gid-mode",
	"L05": "mmap-flush-sync", "L06": "sqlite-reopen-integrity", "L09": "bounded-mix"}

// operation is the controller's record of one step that writes: what the probe is about to
// leave in the volume if it passes. It is written before the probe is sent, from the plan
// alone, so it does not depend on what a guest, a daemon or a replica says later. It says
// nothing about whether the step ran; that is in the ledger.
type operation struct {
	PlanHash    string        `json:"plan_hash"`
	Step        string        `json:"step"`
	Operation   string        `json:"operation"`
	Volume      string        `json:"volume"`
	Directory   string        `json:"directory"` // in the export's root
	ProbeSHA256 string        `json:"probe_sha256"`
	RootFileID  uint64        `json:"root_file_id"`
	Files       []writtenFile `json:"files"`
	// Unpredicted are files whose bytes the plan does not determine.
	Unpredicted []string `json:"unpredicted"`
	// OnlyIfCut are further names that a step may leave if it was killed or failed. An
	// incomplete one of Files is no surprise then either.
	OnlyIfCut []string  `json:"only_if_cut"`
	At        time.Time `json:"at"`
	// seen is what the probe read back of Unpredicted. It is not in this record, which is
	// older than the probe's run, but in one of its own (seenPath).
	seen []writtenFile
}

type writtenFile struct {
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	// Owner and Mode are there only if the probe sets them.
	Owner *owner `json:"owner,omitempty"`
	Mode  string `json:"mode,omitempty"`
}

type owner struct {
	UID int `json:"uid"`
	GID int `json:"gid"`
}

func operationPath(req labrunner.SmokeRequest) string {
	return filepath.Join(req.Plan.StateDir, "smoke-operation."+req.Volume+"."+req.Step.ID+".json")
}

// nfsNames are what an NFS client makes of a removed file that is still open.
const nfsNames = ".nfs*"

// cutDirectory is the only directory in an only_if_cut.
const cutDirectory = "directory"

// operationOf follows tools/lab/smoke-probe.py; TestProbeWritesWhatTheRecordSays compares.
func operationOf(req labrunner.SmokeRequest, probe []byte, rootFileID uint64) operation {
	o := operation{PlanHash: req.PlanHash, Step: req.Step.ID, Operation: req.Operation, Volume: req.Volume, Directory: "hfs-smoke-" + req.Plan.RunID + "-" + req.Operation,
		ProbeSHA256: sum(probe), RootFileID: rootFileID, Files: []writtenFile{}, Unpredicted: []string{}, OnlyIfCut: []string{}, At: time.Now().UTC()}
	file := func(name, data string) writtenFile {
		return writtenFile{Name: name, Size: len(data), SHA256: sum([]byte(data))}
	}
	own := &owner{req.Plan.Live.UID, req.Plan.Live.GID}
	switch req.Operation {
	case "L02":
		f := file("payload", strings.Repeat(rawSum(req.PlanHash), 128))
		f.Owner = own
		o.Files = append(o.Files, f)
	case "L03":
		o.Files = append(o.Files, file("b", "fi"))
		o.OnlyIfCut = append(o.OnlyIfCut, cutDirectory, "a", "link", nfsNames)
	case "L04":
		f := file("private", "private")
		f.Owner, f.Mode = own, "0600"
		o.Files = append(o.Files, f)
	case "L05":
		o.Files = append(o.Files, file("locked", "mmap"+strings.Repeat("\x00", 4092)))
	case "L06":
		o.Unpredicted = append(o.Unpredicted, "database-DELETE", "database-WAL")
		o.OnlyIfCut = append(o.OnlyIfCut, "database-DELETE-journal", "database-WAL-journal", "database-WAL-wal", "database-WAL-shm", nfsNames) // SQLite removes the last while it is open
	case "L09":
		for i := range 8 {
			n := strconv.Itoa(i)
			o.Files = append(o.Files, file("mixed-"+n, strings.Repeat(rawSum(req.PlanHash+n), 16)))
		}
	}
	return o
}

// workload is one step in which the probe writes. It reads all facts about owner, daemon and
// mount again, writes down what is to come, runs the probe once, holds its report to that,
// asks the daemon once more, and holds the owner's journal to it too. A probe whose end is not certified is uncertain and stops
// every later step on the volume.
func (a adapter) workload(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	v, _ := volumeOf(req)
	checks := probeChecks[req.Operation]
	first := checks[0] // carries what is seen on the owner
	a.workloadNeeds(req, v, f)
	m, err := readMade(req)
	if err == nil {
		_, err = ledgerOf(req).ended()
	}
	if err != nil {
		return f.note(first, v.Owner, nil, err)
	}
	t, err := a.connect(ctx, req, v, "connection", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	identify(r, v)
	before, err := a.workplace(ctx, t, v, m, r)
	if err := f.note(first, v.Owner, before, err); err != nil || f.open(first) {
		return err
	}
	planned := operationOf(req, t.probe, before.NFS.RootFileID)
	if err := labrunner.WriteJSON(operationPath(req), planned); err != nil {
		return f.note(first, "record", nil, refused("record of the operation: %w", err))
	}
	report, err := t.mountedProbe(ctx, v, before.NFS, m.Device, checks)
	if err == nil {
		r.NFS, r.IOBytes, r.Operations = &report.NFS, report.IOBytes, report.Operations
		if err = report.asPlanned(req, planned); err == nil {
			planned.seen, err = report.readBack(planned)
		}
	}
	for _, check := range checks {
		if err := f.note(check, v.Guest, report, err); err != nil {
			return err
		}
	}
	return a.afterProbe(ctx, t, v, m, before, planned, f)
}

// workloadNeeds names who must be seen for what, and what nothing answers yet.
func (a adapter) workloadNeeds(req labrunner.SmokeRequest, v labrunner.SmokeVolume, f findings) {
	operation := req.Operation
	checks := probeChecks[operation]
	for _, check := range checks {
		f.needs(check, v.Guest)
	}
	f.needs(checks[0], v.Owner, v.Owner+" after")
	f.needs(contentCheck[operation], v.Owner+" journal")
	if operation == "L09" {
		if v.Formation == nil {
			f.lacks("bounded-lag", noReplicas)
		} else {
			f.needs("bounded-lag", v.Replicas...)
		}
		if !req.Plan.Live.DaemonFacts {
			f.lacks("bounded-resources", noUsedBytes)
		}
		if a.health == nil {
			f.lacks("health-after", noFacts)
		}
	}
}

// workplace says of the owner, the daemon and the mount that they are still the approved
// and recorded ones.
func (a adapter) workplace(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, r *labrunner.SmokeReceipt) (daemonFacts, error) {
	want := candidate(t.req.Plan)
	if _, err := t.hostVersions(ctx, want); err != nil {
		return daemonFacts{}, err
	}
	daemon, err := a.askDaemon(ctx, t, v, func(err error) bool { return err != nil })
	if err != nil {
		return daemon, err
	}
	r.Epoch, r.HostFilesystem = daemon.NFS.Epoch, labrunner.SmokeHostFilesystem
	if err := errors.Join(daemon.ready(v), daemon.mine(m), daemon.build(want)); err != nil {
		return daemon, err
	}
	g, err := t.recordedMount(ctx, v, m)
	if err != nil {
		return daemon, err
	}
	seen := tableMount(g)
	seen.DaemonListen, seen.RootFileID = daemon.NFS.Listen, daemon.NFS.RootFileID
	r.Filesystem, r.NFS = seen.Type, &seen
	if err := labrunner.CheckSmokeMountTable(v, seen); err != nil {
		return daemon, refused("%w", err)
	}
	return daemon, nil
}

// afterProbe asks whether the same daemon still serves the volume and, in L09, for the
// health. All frames between the positions of both answers are the step's.
func (a adapter) afterProbe(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, before daemonFacts, planned operation, f findings) error {
	var after daemonFacts
	ask := func() (*admin.Position, error) {
		var err error
		if after, err = t.daemon(ctx, v); err == nil {
			err = errors.Join(after.ready(v), after.mine(m), after.build(candidate(t.req.Plan)))
		}
		// status gives a daemon a new generation at every start.
		if err == nil && after.Status.Volumes[0].Generation != before.Status.Volumes[0].Generation {
			err = refused("the daemon was started again during the step")
		}
		if err != nil {
			return nil, err
		}
		return after.Status.Volumes[0].SourcePosition, nil
	}
	to, err := ask()
	if err := f.note(probeChecks[t.req.Operation][0], v.Owner+" after", after, err); err != nil {
		return err
	}
	if err == nil && t.req.Operation == "L09" && v.Formation != nil {
		if err := a.lag(ctx, t, v, m, after, f); err != nil {
			return err
		}
	}
	if err == nil && !f.open(contentCheck[t.req.Operation]) {
		kept, err := a.keptByOwner(ctx, t, v, m, before.Status.Volumes[0].SourcePosition, to, planned, ask)
		if err == nil && len(planned.seen) != 0 {
			err = labrunner.WriteJSON(seenPath(t.req), seenFiles{t.req.PlanHash, t.req.Step.ID, v.ID, planned.seen})
		}
		if err := f.note(contentCheck[t.req.Operation], v.Owner+" journal", kept, err); err != nil {
			return err
		}
	}
	if t.req.Operation != "L09" {
		return nil
	}
	if t.req.Plan.Live.DaemonFacts {
		seen, err := t.resources(ctx, v, m, before, after)
		if err := f.note("bounded-resources", v.Owner, seen, err); err != nil {
			return err
		}
	}
	if a.health == nil {
		return nil
	}
	seen, err := a.health(ctx, t, v)
	return f.note("health-after", v.Owner, seen, err)
}

// asPlanned says why a passed probe's report does not fit the budget or the record that was
// written before, or nothing.
func (p probed) asPlanned(req labrunner.SmokeRequest, planned operation) error {
	n := len(req.Plan.Live.Volumes) * 7
	if p.IOBytes <= 0 || p.IOBytes > req.Plan.Budget.IOBytes/int64(n) || p.Operations <= 0 || p.Operations > req.Plan.Live.MaxOperations/n {
		return refused("the probe reserved %d bytes and %d operations, beyond the plan's share or none", p.IOBytes, p.Operations)
	}
	if req.Operation != "L02" { // the only one that reports what it read back
		return nil
	}
	var read struct {
		SHA256 string `json:"sha256"`
		Length int    `json:"length"`
		UID    int    `json:"uid"`
		GID    int    `json:"gid"`
	}
	want := planned.Files[0]
	if len(p.History) != 1 || json.Unmarshal(p.History[0], &read) != nil || read.SHA256 != want.SHA256 || read.Length != want.Size || (owner{read.UID, read.GID}) != *want.Owner {
		return refused("the probe read back %.300q, the record says %+v of %+v", p.History, want, *want.Owner)
	}
	return nil
}

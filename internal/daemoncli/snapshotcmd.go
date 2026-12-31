package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
)

// The snapshot client (task ab5; docs/spec/Backup-policy/02-restore-plan-and-barrier.md,
// "Admin barrier operations"): "homelabfs snapshot barrier|status|hold-ack|release"
// sends one operation to the replication-serve socket of the configured node
// and prints the barrier's state. They touch no dataset and wait for nothing.
// "hold" is the hold tool of a storage host (snapshothold.go).
// "pack", "seal" and "key" make a set to keep out of a held one (snapshotpack.go).
// "files", "bundle", "bundle-check" and "release-request" are for a set that is kept (snapshotkeep.go).
// "rollback-preview" prints no preview yet: the daemon refuses and says why.

// snapshotFlags are the flags of all commands; each registers its own.
type snapshotFlags struct {
	config, set, ack                    string
	status, out                         string
	closure, allowlist, plan, authority string
	deadlines                           admin.SnapshotDeadlines
	abort                               bool
}

const snapshotUsage = "snapshot requires barrier, status, hold, hold-ack, release, pack, seal, key, files, bundle, bundle-check, release-request or rollback-preview (see docs/spec/Configuration.md)"

func runSnapshotCommand(ctx context.Context, args []string, output, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(snapshotUsage)
	}
	for name, run := range map[string]func(context.Context, []string, io.Writer, io.Writer) error{"pack": runSnapshotPack, "seal": runSnapshotSeal, "key": runSnapshotKey,
		"files": runSnapshotFiles, "bundle": runSnapshotBundle, "bundle-check": runSnapshotBundleCheck, "release-request": runSnapshotReleaseRequest} {
		if args[0] == name {
			return run(ctx, args[1:], output, stderr)
		}
	}
	v, err := parseSnapshotFlags(args[0], args[1:], stderr)
	if err != nil {
		return err
	}
	c, err := withSockets(loadStatusConfig(ctx, v.config))
	if err != nil {
		return err
	}
	if args[0] == "hold" {
		return v.hold(ctx, c, output)
	}
	r, err := v.request(args[0])
	if err != nil {
		return err
	}
	reply, err := admin.CallSnapshot(ctx, filepath.Join(c.ControlDir, serveAdminSocket), r)
	if err != nil {
		return err // it names the refusal
	}
	err = v.check(reply.Status)
	if reply.Status != nil && reply.Status.Set == v.set {
		err = errors.Join(json.NewEncoder(output).Encode(reply.Status), err)
	}
	return err
}

// check refuses an answer that is not about the requested set, and one that
// says the requested abort did not happen.
func (v snapshotFlags) check(st *admin.SnapshotBarrierStatus) error {
	switch {
	case st == nil:
		return errors.New("the daemon answered without a barrier status")
	case st.Set != v.set:
		return fmt.Errorf("the daemon answered about set %s, not %s", st.Set, v.set)
	case v.abort && st.Phase != "ABORTED":
		how := "is " + st.Phase
		if st.Outcome != nil {
			how = "had ended " + st.Phase
		}
		return fmt.Errorf("the set %s; nothing was aborted", how)
	}
	return nil
}

func parseSnapshotFlags(command string, args []string, stderr io.Writer) (snapshotFlags, error) {
	var v snapshotFlags
	f := flag.NewFlagSet("snapshot "+command, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&v.config, "config", "", "private version 1 JSON configuration file of the closure's sequencer")
	required := map[string]*string{"config": &v.config}
	if command != "rollback-preview" {
		f.StringVar(&v.set, "set", "", "recovery set UUID; fresh for every barrier")
		required["set"] = &v.set
	}
	switch command {
	case "rollback-preview":
	case "status":
	case "hold":
		f.StringVar(&v.allowlist, "allowlist", "", "file holding the canonical homelabfs.snapshot-allowlist/1 of the barrier")
		f.StringVar(&v.out, "out", "", "existing directory outside the snapshotted datasets for the acks and manifest entries")
		f.StringVar(&v.status, "status", "", "file with what \"snapshot status\" printed on the sequencer; without it this node is asked")
		required["allowlist"], required["out"] = &v.allowlist, &v.out
	case "hold-ack":
		f.StringVar(&v.ack, "ack", "", "file holding one canonical homelabfs.snapshot-hold-ack/1")
		required["ack"] = &v.ack
	case "release":
		f.BoolVar(&v.abort, "abort", false, "abort a barrier that is not released; without it only report")
	case "barrier":
		f.StringVar(&v.closure, "closure", "", "closure UUID")
		f.StringVar(&v.allowlist, "allowlist", "", "file holding the canonical homelabfs.snapshot-allowlist/1")
		f.StringVar(&v.plan, "plan-sha256", "", "SHA-256 of the approved plan")
		f.StringVar(&v.authority, "expected-authority-sha256", "", "hash of the installed authority the barrier is meant for")
		v.deadlines = admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 60000}
		f.Func("gate-ms", "deadline of the gate (default 15000)", milliseconds(&v.deadlines.GateMS))
		f.Func("cut-ms", "deadline of the checkpoint and pins (default 15000)", milliseconds(&v.deadlines.CutMS))
		f.Func("hold-ms", "deadline of all hold-acks (default 60000)", milliseconds(&v.deadlines.HoldMS))
		required["closure"], required["allowlist"], required["plan-sha256"], required["expected-authority-sha256"] = &v.closure, &v.allowlist, &v.plan, &v.authority
	default:
		return v, fmt.Errorf("%s: not %q", snapshotUsage, command)
	}
	if err := f.Parse(args); err != nil {
		return v, err
	}
	for name, value := range required {
		if *value == "" {
			return v, fmt.Errorf("snapshot %s requires --%s", command, name)
		}
	}
	if f.NArg() != 0 {
		return v, fmt.Errorf("snapshot %s takes no positional arguments", command)
	}
	return v, nil
}

// milliseconds parses a u32; the daemon refuses a value above its cap.
func milliseconds(to *uint32) func(string) error {
	return func(s string) error {
		n, err := strconv.ParseUint(s, 10, 32)
		*to = uint32(n)
		return err
	}
}

// request reads the documents and builds the admin request.
func (v snapshotFlags) request(command string) (admin.SnapshotRequest, error) {
	switch command {
	case "rollback-preview":
		return admin.SnapshotRequest{Operation: admin.OpRollbackPreview}, nil
	case "hold-ack":
		raw, err := readDocument(v.ack)
		if err != nil {
			return admin.SnapshotRequest{}, err
		}
		doc, err := admin.DecodeSnapshotHoldAck(raw)
		if err != nil {
			return admin.SnapshotRequest{}, err
		}
		if doc.Set != v.set {
			return admin.SnapshotRequest{}, fmt.Errorf("the hold-ack names set %s, not %s", doc.Set, v.set)
		}
		return admin.SnapshotRequest{Operation: admin.OpSnapshotHoldAck, Ack: raw}, nil
	case "release":
		return admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRelease, Set: v.set, Abort: v.abort}, nil
	case "barrier":
		allow, err := readDocument(v.allowlist)
		if err != nil {
			return admin.SnapshotRequest{}, err
		}
		d := sha256.Sum256(allow)
		raw, err := admin.EncodeSnapshotBarrierRequest(admin.SnapshotBarrierRequest{Schema: admin.SnapshotBarrierRequestSchema, Closure: v.closure, Set: v.set,
			AllowlistSHA256: hex.EncodeToString(d[:]), PlanSHA256: v.plan, ExpectedAuthoritySHA256: v.authority, Kind: "clean", Deadlines: v.deadlines})
		return admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRequest, Request: raw, Allowlist: allow}, err
	}
	return admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierStatus, Set: v.set}, nil
}

// readDocument reads one document of at most the allowlist's bound.
func readDocument(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, admin.MaxSnapshotAllowlist+1))
	if err == nil && len(raw) > admin.MaxSnapshotAllowlist {
		err = fmt.Errorf("%s exceeds %d bytes", name, admin.MaxSnapshotAllowlist)
	}
	return raw, err
}

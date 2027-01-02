package daemoncli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Run parses a complete invocation and runs foreground until ctx is canceled.
// It never invokes a shell or admits normal publication. Only "snapshot hold"
// changes datasets: it adds snapshots and holds.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "-version" || args[0] == "--version" || args[0] == "version") {
		_, err := fmt.Fprintln(stdout, internal.Version)
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: homelabfs -version | node-init --control DIR [--node-id UUID] | authority-first-identity --disposable-validation [--ordered] --config FILE --output FILE | authority-first --disposable-validation [--ordered] [--from-identities] --a FILE --b FILE --c FILE --output FILE | authority-install --config FILE --authority FILE --cluster UUID | authority-register --config FILE --authority FILE --cluster UUID --etcd-cert FILE --etcd-key FILE [--also FILE]... | replication-serve --config FILE [--restart] | emergency --config FILE --status|--request FILE | snapshot barrier|status|hold|hold-ack|release|rollback-preview --config FILE [options] | snapshot key --out FILE | snapshot pack --config FILE --set UUID --allowlist FILE --entries DIR [--papers] --out DIR | snapshot seal --set UUID --packs DIR --key FILE --destination NAME --out DIR | volume-init|inspect|status|mount|serve|nfs-serve|nfs-supervise|nfs-status|nfs-csi-init --config FILE | volume-repair-tail --config FILE --disposable-validation [--confirm DIGEST] | journal-repair-tail --config FILE --disposable-validation [--journal UUID] [--witness FILE]... [--confirm DIGEST] | journal-witness --config FILE --disposable-validation --stream NAME --sequence N | disk-fill --config FILE --a DIR --b DIR [--own DIR]... [--starts DIR | --new-disk] [--confirm] | replica-inspect --config FILE --volume UUID --slot N | replica-resync --config FILE --volume UUID --replica NODE | transaction --config FILE --volume UUID --number N rename [--replace] FROM TO | transaction --config FILE --volume UUID --number N link FROM TO | transaction --config FILE --volume UUID --number N status|cancel|retire | takeover-plan --config FILE [--volume UUID --lost-node UUID --authority HASH] | takeover-start --config FILE --volume UUID --lost-node UUID --authority HASH [--supersede UUID]... [--node-gone UUID]... [--on-b] | takeover-end --config FILE --volume UUID --attempt UUID | takeover-floors --config FILE --volume UUID [--new-guests] [--node-gone NODE] | takeover-base --config FILE --volume UUID [--new-disk] | takeover-journals --config FILE --authority HASH | fence-statement --config FILE... --by NAME --nothing-else [--view UUID]... [--etcd-member UUID]... [--workload UUID]... | etcd-accept --config FILE --volume UUID --etcd ID --revision N | rollback-state --config FILE [--set UUID] --out FILE | rollback-shut|rollback-retire --config FILE --order FILE --out FILE | rollback-check [--content] --set-dir DIR --signer KEY [--statement FILE]... [--live DIR]... --view-out FILE --report-out FILE | rollback-plan --config FILE --etcd-cert FILE --etcd-key FILE --view FILE --checked FILE --statement FILE... --a FILE --b FILE --c FILE [--served HASH]... [--supersede UUID]... [--gone NODE [--superseded-plan DIR]] --out DIR | rollback-approve --plan DIR [--confirm TEXT] | rollback-run --config FILE --etcd-cert FILE --etcd-key FILE --plan DIR --view FILE --dir DIR [--answer FILE]... | rollback-install --config FILE --view|--record|--authority --order FILE [--view-file FILE] --out FILE | metrics --config FILE --textfile DIR | health --config FILE [--probe live|ready] | behavior --disposable-validation [options] (see docs/spec/Configuration.md)")
	}
	if args[0] == "behavior" {
		return runBehaviorCommand(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "node-init" {
		return runNodeInit(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "authority-install" {
		return runAuthorityInstall(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "authority-register" {
		return runAuthorityRegister(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "authority-first-identity" {
		return runFirstIdentity(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "authority-first" {
		return runAuthorityFirst(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "authority-replace" { // switched off (authorityReplaceOn)
		return runAuthorityReplace(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "emergency" {
		return runEmergency(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "recovery" {
		return runRecovery(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "snapshot" {
		return runSnapshotCommand(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "replication-serve" {
		return runReplicationServe(ctx, args[1:], stderr)
	}
	if args[0] == "journal-repair-tail" {
		return runRepairJournal(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "journal-witness" {
		return runJournalWitness(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "disk-fill" {
		return runDiskFill(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "replica-inspect" {
		return runReplicaInspect(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "replica-resync" {
		return runReplicaResync(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "transaction" {
		return runTransaction(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "takeover-plan" {
		return runTakeoverPlan(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "takeover-start" {
		return runTakeoverStart(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "takeover-end" {
		return runTakeoverEnd(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "takeover-floors" {
		return runTakeoverFloors(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "takeover-base" {
		return runTakeoverBase(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "fence-statement" {
		return runFenceStatement(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "guest-launch" {
		return runGuestLaunch(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "takeover-journals" {
		return runTakeoverJournals(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "etcd-accept" {
		return runEtcdAccept(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-state" {
		return runRollbackState(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-shut" {
		return runRollbackShut(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-retire" {
		return runRollbackRetire(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-check" {
		return runRollbackCheck(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-plan" {
		return runRollbackPlan(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-approve" {
		return runRollbackApprove(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-run" {
		return runRollbackRun(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "rollback-install" {
		return runRollbackInstall(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "metrics" {
		return runMetrics(ctx, args[1:], stderr)
	}
	if args[0] == "health" {
		return runHealth(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "nfs-csi-init" {
		return runNFSCSIInit(ctx, args[1:], stderr)
	}
	if args[0] == "nfs-csi-claim" {
		return runNFSCSIClaim(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "nfs-csi-end-refused" {
		return runNFSCSIEndRefused(ctx, args[1:], stdout, stderr)
	}
	return runVolumeCommand(ctx, args, stdout, stderr)
}

func runNodeInit(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("node-init", flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("control", "", "new private control directory (parent must exist)")
	node := f.String("node-id", "", "the ID that this node has already: for the new directories of a rollback, or for another volume of the same cluster. Two directories of one node for one volume must never both run")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *dir == "" || f.NArg() != 0 {
		return fmt.Errorf("node-init requires --control DIR and no positional arguments")
	}
	init := initNode
	if *node != "" {
		id, err := fsapi.ParseUUID(*node)
		if err != nil {
			return fmt.Errorf("node-init --node-id: %w", err)
		}
		init = func(ctx context.Context, dir string) (nodeIdentity, error) { return initNodeAs(ctx, dir, id) }
	}
	if _, err := io.WriteString(stderr, nodeSocketWarning(*dir)); err != nil {
		return err
	}
	n, err := init(ctx, *dir)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(n)
}

// volumeFlags are the flags of a volume command.
type volumeFlags struct {
	command                          string
	config                           string
	validation, selfClient, selfTest bool
	refuseAll                        bool   // nfs-serve only (task 865)
	tightStart                       bool   // nfs-serve only (task el5)
	textfile                         string // nfs-supervise only (task 7c5)
	confirm                          string // volume-repair-tail only (task 9c5)
}

func runVolumeCommand(ctx context.Context, args []string, output, stderr io.Writer) error {
	v, err := parseVolumeFlags(args, stderr)
	if err != nil {
		return err
	}
	if v.command == "status" {
		return runStatus(ctx, v.config, output)
	}
	if v.command == "nfs-status" {
		return runNFSStatus(ctx, v.config, output)
	}
	if v.command == "nfs-supervise" {
		return runNFSSupervise(ctx, v.config, v.textfile, output, stderr) // task ta5
	}
	c, err := loadConfig(ctx, v.config)
	if err != nil {
		return err
	}
	switch v.command {
	case "volume-init":
		if _, err := io.WriteString(stderr, socketWarning(c)); err != nil {
			return err
		}
		identity, err := initVolume(ctx, c)
		return encodeVolume(output, identity, err)
	case "inspect":
		if hasLabStatus(c) {
			identity, err := inspectLabVolume(c)
			return encodeVolume(output, identity, err)
		}
		identity, err := inspectVolume(c)
		return encodeVolume(output, identity, err)
	case "volume-repair-tail":
		return runRepairTail(ctx, c, v.config, v.confirm, output, stderr)
	}
	return runServing(ctx, c, v, output, stderr)
}

// runServing is mount, serve and nfs-serve. All but nfs-serve --refuse-all bind
// the admin socket, so they refuse a control_dir that is too long for it before
// they open the volume (task il5).
func runServing(ctx context.Context, c Config, v volumeFlags, output, stderr io.Writer) error {
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	if v.command == "nfs-serve" && v.refuseAll {
		return runNFSRefuseAll(ctx, c, output, logger) // makes no admin socket
	}
	if err := checkSocketPaths(c); err != nil {
		return err
	}
	if v.command == "nfs-serve" {
		c.tightStart = v.tightStart
		return runNFSServe(ctx, c, output, logger)
	}
	if replicationConfig(c).Enabled {
		return errAllOriginServe
	}
	if hasNFSKey(c) {
		return errNFSKeysServe
	}
	return serve(ctx, c, v.selfTest, output, logger)
}

// encodeVolume writes the volume identity unless err is set.
func encodeVolume(output io.Writer, v volumeIdentity, err error) error {
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(v)
}

// parseVolumeFlags parses one volume command and refuses unsupported flag
// combinations before any configuration is read.
func parseVolumeFlags(args []string, stderr io.Writer) (volumeFlags, error) {
	v := volumeFlags{command: args[0]}
	switch v.command {
	case "volume-init", "inspect", "status", "mount", "serve", "nfs-serve", "nfs-supervise", "nfs-status", "volume-repair-tail":
	default:
		return v, fmt.Errorf("unknown command %q", v.command)
	}
	f := flag.NewFlagSet(v.command, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&v.config, "config", "", "private version 1 JSON configuration file")
	f.BoolVar(&v.validation, "disposable-validation", false, "explicit local-only disposable validation; no partner ACK or normal publication")
	f.BoolVar(&v.selfClient, "self-client", false, "admit only this executable's controlled immutable-credential client")
	f.BoolVar(&v.selfTest, "self-test", false, "perform bounded built-in synthetic I/O then normally unmount")
	f.BoolVar(&v.refuseAll, "refuse-all", false, "nfs-serve only: open no volume and answer every volume call NFS3ERR_IO (task 865, hard-mount lab safety)")
	f.BoolVar(&v.tightStart, tightStartFlag, false, "nfs-serve only: start although the free space is less than the start may need, to copy the data out or to remove files: whatever grows gets no space, removes may use the room of the stop; it can fail in the middle and leave a part of a workspace that takes even more")
	f.StringVar(&v.textfile, "textfile", "", "nfs-supervise only: node_exporter textfile directory for the supervisor's state")
	f.StringVar(&v.confirm, "confirm", "", "volume-repair-tail only: the digest of the plan that a run without this flag printed")
	if err := f.Parse(args[1:]); err != nil {
		return v, err
	}
	if v.config == "" || f.NArg() != 0 {
		return v, fmt.Errorf("%s requires --config FILE and no positional arguments", v.command)
	}
	return v, v.check()
}

// check refuses the flag combinations each command does not support.
func (v volumeFlags) check() error {
	switch {
	case v.refuseAll && v.command != "nfs-serve":
		return fmt.Errorf("--refuse-all is only for nfs-serve")
	case v.tightStart && (v.command != "nfs-serve" || v.refuseAll):
		return fmt.Errorf("--%s is only for nfs-serve, without --refuse-all", tightStartFlag)
	case v.textfile != "" && (v.command != "nfs-supervise" || !filepath.IsAbs(v.textfile) || filepath.Clean(v.textfile) != v.textfile):
		return fmt.Errorf("--textfile is only for nfs-supervise and names a clean absolute directory")
	case v.confirm != "" && v.command != "volume-repair-tail":
		return fmt.Errorf("--confirm is only for volume-repair-tail")
	case v.command == "volume-repair-tail" && (!v.validation || v.selfClient || v.selfTest):
		return fmt.Errorf("volume-repair-tail requires --disposable-validation and takes no other flag but --config and --confirm (task 9c5)")
	case (v.command == "inspect" || v.command == "status" || v.command == "nfs-status") && (v.validation || v.selfClient || v.selfTest):
		return fmt.Errorf("%s accepts only --config", v.command)
	case v.command == "volume-init" && (!v.validation || v.selfClient || v.selfTest):
		return fmt.Errorf("volume-init requires --disposable-validation; normal volume initialization is not implemented")
	case v.command == "nfs-serve" && (!v.validation || v.selfClient || v.selfTest):
		return fmt.Errorf("nfs-serve requires --disposable-validation (also with --refuse-all) and takes no --self-client or --self-test (task 855)")
	case v.command == "nfs-supervise" && (!v.validation || v.selfClient || v.selfTest):
		return fmt.Errorf("nfs-supervise requires --disposable-validation and takes no other flag but --config and --textfile (task ta5)")
	case (v.command == "mount" || v.command == "serve") && (!v.validation || !v.selfClient):
		return fmt.Errorf("normal publication is unsupported: real Protocol and native credential/traversal/cache/mmap admission remain unimplemented; validation requires --disposable-validation --self-client")
	}
	return nil
}

// runStatus asks the running daemon for its status without traversing the
// active mount.
func runStatus(ctx context.Context, configPath string, output io.Writer) error {
	c, err := withSockets(loadStatusConfig(ctx, configPath))
	if err != nil {
		return err
	}
	if err := checkNode(c); err != nil {
		return err
	}
	response, err := admin.Call(ctx, statusSocket(c), admin.Request{Version: 1, Operation: "status"})
	if err != nil {
		return err
	}
	if response.Status == nil || response.Status.NodeID != c.NodeID || len(response.Status.Volumes) != 1 || response.Status.Volumes[0].VolumeID != c.VolumeID {
		return fmt.Errorf("admin status target mismatch")
	}
	return json.NewEncoder(output).Encode(response.Status)
}

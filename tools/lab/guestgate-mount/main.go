//go:build linux

// Command guestgate-mount (task tb5) makes and ends one NFS mount of the guest
// gate's G8 with internal/nodemount, so that the gate measures the umount rule
// of docs/spec/CSI.md with the code that will apply it, and keeps its durable
// record as evidence. It is a lab tool: no shipped command imports nodemount.
//
//	guestgate-mount stage|umount --state DIR --target DIR --volume V --stage N
//	    --authority A --stop clean|killed|unknown [--file-id INODE] [--wait 60s]
//
// It runs on Rocky as root, in the root namespaces (nodemount refuses others).
// The driver on the workstation knows the daemon's lifetime and how the last one
// stopped, so --authority and --stop come from it, and the driver calls this
// only while the daemon serves. umount calls Unmount again only while the kernel
// still holds the superblock or a child still runs; it never adds an attempt to
// a wait that gave up. The last line of the output is one JSON object. Exit
// status: 0 done, 1 not done, 2 usage.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/nodemount"
)

const (
	server = "172.31.254.1"
	port   = 32049
	view   = "gate"
)

// told is the export state as the driver knows it.
type told nodemount.ExportState

func (t told) ExportState(context.Context, nodemount.Identity) (nodemount.ExportState, error) {
	return nodemount.ExportState(t), nil
}

// mounter is what this command uses of a nodemount.Manager.
type mounter interface {
	Stage(context.Context, nodemount.StageRequest) (nodemount.Record, error)
	Unmount(context.Context, string, nodemount.Identity) (nodemount.Record, error)
}

type options struct {
	op, state, target, volume, authority, stop string
	stage, fileID                              uint64
	wait                                       time.Duration
}

type result struct {
	Op     string           `json:"op"`
	OK     bool             `json:"ok"`
	Reason string           `json:"reason,omitempty"`
	Error  string           `json:"error,omitempty"`
	Record nodemount.Record `json:"record"`
}

var errUsage = errors.New("usage: guestgate-mount stage|umount --state DIR --target DIR --volume V --stage N --authority A --stop clean|killed|unknown [--file-id INODE] [--wait 60s]")

func parse(args []string, stderr io.Writer) (options, error) {
	var o options
	if len(args) == 0 || args[0] != "stage" && args[0] != "umount" {
		return o, errUsage
	}
	o.op = args[0]
	f := flag.NewFlagSet(o.op, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&o.state, "state", "", "directory of the records")
	f.StringVar(&o.target, "target", "", "mount point")
	f.StringVar(&o.volume, "volume", "", "volume name")
	f.StringVar(&o.authority, "authority", "", "the daemon's lifetime")
	f.StringVar(&o.stop, "stop", "", "how the last daemon stopped")
	f.Uint64Var(&o.stage, "stage", 0, "stage generation")
	f.Uint64Var(&o.fileID, "file-id", 0, "inode number of the volume's root")
	f.DurationVar(&o.wait, "wait", time.Minute, "how long umount waits for the superblock")
	if err := f.Parse(args[1:]); err != nil {
		return o, errors.Join(errUsage, err)
	}
	stop := nodemount.StopKind(o.stop)
	if f.NArg() != 0 || o.state == "" || o.target == "" || o.volume == "" || o.authority == "" || o.stage == 0 || o.wait <= 0 ||
		o.op == "stage" && o.fileID == 0 || stop != nodemount.StopClean && stop != nodemount.StopKilled && stop != nodemount.StopUnknown {
		return o, errUsage
	}
	return o, nil
}

// again reports whether one more Unmount only waits and starts no new umount:
// the target is free and its superblock is not, or a child still runs.
func again(err error) bool {
	var e *nodemount.Error
	if !errors.As(err, &e) {
		return false
	}
	return e.Reason == "superblock-alive" || e.Reason == "umount-running"
}

func perform(ctx context.Context, m mounter, o options, pause time.Duration) result {
	id := nodemount.Identity{Volume: o.volume, View: view, Stage: o.stage}
	var r nodemount.Record
	var err error
	if o.op == "stage" {
		r, err = m.Stage(ctx, nodemount.StageRequest{ID: id, Target: o.target, Port: port, FileID: o.fileID})
	} else {
		deadline := time.Now().Add(o.wait)
		for {
			if r, err = m.Unmount(ctx, o.target, id); !again(err) || !time.Now().Before(deadline) {
				break
			}
			time.Sleep(pause)
		}
	}
	out := result{Op: o.op, OK: err == nil, Record: r}
	if err != nil {
		out.Error = err.Error()
		var e *nodemount.Error
		if errors.As(err, &e) {
			out.Reason = e.Reason
		}
	}
	return out
}

func run(args []string, stdout, stderr io.Writer) int {
	o, err := parse(args, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	m, err := nodemount.Open(nodemount.Config{StateDir: o.state, Server: netip.MustParseAddr(server),
		Export: told{Answer: nodemount.AnswerServing, Authority: o.authority, Stop: nodemount.StopKind(o.stop)},
		Log:    slog.New(slog.NewTextHandler(stderr, nil))})
	if err != nil {
		fmt.Fprintln(stderr, "FAIL", err)
		return 1
	}
	defer func() { _ = m.Close() }()
	out := perform(context.Background(), m, o, time.Second)
	if err := json.NewEncoder(stdout).Encode(out); err != nil || !out.OK {
		return 1
	}
	return 0
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

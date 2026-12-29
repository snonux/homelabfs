package daemoncli

// The entrance of the recovery administrator (o15; internal/admin/entrance.go) on the
// replication-serve admin socket, and the client for it. all_origin_admin_recovery_dir, off by
// default, names its directory and needs all_origin_admin_policy.
//
// The client takes no configuration: that file, like the control directory, is private to the
// daemon's user. The user of the client says where the entrance is and as which user its daemon
// runs, and the kernel has to confirm that.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"git.buetow.org/homelabfs/internal/sockpath"
)

// maxRecoveryRequest bounds the request file: the entrance's largest frame.
const maxRecoveryRequest = 8 << 20

// checkRecoveryDir keeps the entrance out of every private place.
func checkRecoveryDir(c Config) error {
	if c.AllOriginAdminRecoveryDir == "" {
		return nil
	}
	if c.AllOriginAdminPolicy == "" {
		return errors.New("all_origin_admin_recovery_dir requires all_origin_admin_policy")
	}
	if containsPath(c.ControlDir, c.AllOriginAdminRecoveryDir) || containsPath(c.AllOriginAdminRecoveryDir, c.ControlDir) {
		return fmt.Errorf("all_origin_admin_recovery_dir overlaps control_dir %s", c.ControlDir)
	}
	return sockpath.Check("all_origin_admin_recovery_dir", filepath.Join(c.AllOriginAdminRecoveryDir, admin.RecoverySocket))
}

// openRecovery is the entrance of a daemon with the key.
func openRecovery(c Config, p admin.Policy) *admin.RecoveryEntrance {
	if c.AllOriginAdminRecoveryDir == "" {
		return nil
	}
	return &admin.RecoveryEntrance{Dir: c.AllOriginAdminRecoveryDir, Policy: p}
}

// runRecovery is "recovery --socket PATH --daemon-uid N (--status|--request FILE)". It sends one
// request and prints the reply, also that of a refusal.
func runRecovery(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("recovery", flag.ContinueOnError)
	f.SetOutput(stderr)
	socket := f.String("socket", "", "the entrance: "+admin.RecoverySocket+" in the daemon's all_origin_admin_recovery_dir")
	uid := f.Int64("daemon-uid", -1, "the user that the daemon runs as")
	status := f.Bool("status", false, "ask for the daemon's status")
	request := f.String("request", "", "file with one admin request (JSON)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *socket == "" || *uid < 0 || *uid >= math.MaxUint32 || f.NArg() != 0 || *status == (*request != "") {
		return errors.New("recovery requires --socket PATH, --daemon-uid N and exactly one of --status or --request FILE")
	}
	frame := []byte(`{"version":1,"operation":"status"}`)
	if *request != "" {
		raw, err := readBounded(*request, maxRecoveryRequest)
		if err != nil {
			return err
		}
		if frame, err = recoveryFrame(raw); err != nil {
			return fmt.Errorf("%s: %w", *request, err)
		}
	}
	reply, err := admin.CallRecovery(ctx, *socket, uint32(*uid), frame)
	if len(reply) > 0 {
		if _, werr := fmt.Fprintln(output, string(bytes.TrimSpace(reply))); werr != nil {
			return errors.Join(err, werr)
		}
	}
	return err
}

func readBounded(name string, limit int64) (_ []byte, retErr error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(raw)) > limit {
		err = fmt.Errorf("%s exceeds %d bytes", name, limit)
	}
	return raw, err
}

// recoveryFrame makes one line of a request. What approves or applies something is decoded
// strictly here too, so that a slip in the file ends before anything is sent; the server
// decides about the rest.
func recoveryFrame(raw []byte) ([]byte, error) {
	var head struct {
		Operation string `json:"operation"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	if _, ok := emergencyadmin.EmergencyOperationLevel(head.Operation); ok {
		r, err := emergencyadmin.DecodeEmergencyRequest(raw)
		if err != nil {
			return nil, err
		}
		return emergencyadmin.EncodeEmergencyRequest(r)
	}
	if _, ok := admin.LossOperationLevel(head.Operation); ok {
		r, err := admin.DecodeLossRequest(raw)
		if err != nil {
			return nil, err
		}
		return admin.EncodeLossRequest(r)
	}
	var line bytes.Buffer
	err := json.Compact(&line, raw)
	return line.Bytes(), err
}

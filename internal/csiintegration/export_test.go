//go:build linux

package csiintegration

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/container-storage-interface/spec/lib/go/csi"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const viewName = "case-writer"

// export is one volume at one worker's host: the real daemon under nfs-supervise.
type export struct {
	w         *worker
	name      string
	volume    csirecord.ID
	dir       string
	config    string
	port, api int
	sup       *proc
	csi       map[string]any        // the nfs_csi file
	mode      *csi.VolumeCapability // of the PV that the cases use
}

// volume makes a synthetic volume with a claim that nobody holds, served at every
// named worker's host.
func (l *lab) volume(name string, workers ...string) {
	l.t.Helper()
	id := newID(l.t)
	for i, w := range workers {
		e := l.workers[w].newExport(name, id)
		e.supervise()
		e.wantState("serving", 0)
		if i == 0 {
			e.homelabfs("nfs-csi-claim", "--config", e.config, "--confirm", "first claim of "+id.String())
		}
		e.ready()
	}
	l.step("volume %s is ServingReady at %v", name, workers)
}

// newExport prepares the host's directories with the daemon's own commands.
func (w *worker) newExport(name string, id csirecord.ID) *export {
	l := w.l
	l.t.Helper()
	n := len(w.exports)
	e := &export{w: w, name: name, volume: id, dir: l.path(w.name, name), port: 20490 + n, api: 7443 + n, mode: writer}
	e.config = filepath.Join(e.dir, "config.json")
	must(l.t, os.Mkdir(e.dir, 0o700))
	must(l.t, os.Mkdir(filepath.Join(e.dir, "mount"), 0o700))
	var node struct {
		NodeID string `json:"node_id"`
	}
	must(l.t, json.Unmarshal(e.homelabfs("node-init", "--control", filepath.Join(e.dir, "control")), &node))
	in := func(name string) string { return filepath.Join(e.dir, name) }
	e.write("config.json", map[string]any{"format_version": 1, "node_id": node.NodeID, "volume_id": id.String(), "control_dir": in("control"),
		"volume_dir": in("volume"), "mountpoint": in("mount"), "nfs_listen": netip.AddrPortFrom(w.host, uint16(e.port)).String(),
		"nfs_client": w.guest.String(), "nfs_logical_bytes": 64 << 20, "nfs_csi": in("csi.json")})
	e.csi = map[string]any{"format_version": 1, "cluster_id": l.cluster.String(), "worker": w.name, "view": viewName, "dir": in("csi"),
		"api_port": e.api, "api_cert": w.apiCert, "api_key": w.apiKey, "api_client_ca": l.pki.ca, "etcd_endpoints": []string{etcdEndpoint},
		"etcd_ca": l.pki.ca, "etcd_cert": l.pki.etcdCert, "etcd_key": l.pki.etcdKey}
	e.write("csi.json", e.csi)
	e.homelabfs("volume-init", "--config", e.config, "--disposable-validation")
	e.homelabfs("nfs-csi-init", "--config", e.config, "--disposable-validation")
	w.exports = append(w.exports, e)
	return e
}

func (e *export) write(name string, v any) {
	e.w.l.t.Helper()
	raw, err := json.Marshal(v)
	must(e.w.l.t, err)
	must(e.w.l.t, os.WriteFile(filepath.Join(e.dir, name), raw, 0o600))
}

// homelabfs runs one command of the daemon's binary at the host.
func (e *export) homelabfs(args ...string) (out []byte) {
	e.w.l.t.Helper()
	must(e.w.l.t, e.w.l.hosts.do(func() (err error) {
		out, err = exec.Command(os.Getenv(envDaemon), args...).Output()
		var failed *exec.ExitError
		if errors.As(err, &failed) {
			return fmt.Errorf("homelabfs %q: %w: %s", args, err, failed.Stderr)
		}
		return err
	}))
	return out
}

func (e *export) supervise() {
	e.w.l.t.Helper()
	e.sup = e.w.l.start(e.w.l.hosts, e.w.name+"-"+e.name+"-supervisor", "", os.Getenv(envDaemon), "nfs-supervise", "--config", e.config, "--disposable-validation")
}

// supervisorState is the part of the supervisor's lines that the cases use.
type supervisorState struct {
	Supervisor string `json:"supervisor"`
	PID        int    `json:"pid"`
	Reason     string `json:"reason"`
}

func (e *export) states() []supervisorState {
	e.w.l.t.Helper()
	var out []supervisorState
	for _, line := range e.sup.output() {
		var s supervisorState
		must(e.w.l.t, json.Unmarshal([]byte(line), &s))
		out = append(out, s)
	}
	return out
}

// wantState waits until the supervisor's last state, after at least seen lines,
// is this one.
func (e *export) wantState(want string, seen int) supervisorState {
	e.w.l.t.Helper()
	var last supervisorState
	e.w.l.until("supervisor of "+e.name, func() error {
		all := e.states()
		if len(all) > seen {
			if last = all[len(all)-1]; last.Supervisor == want {
				return nil
			}
		}
		if e.sup.ended() {
			e.w.l.t.Fatalf("the supervisor of %s ended: %v (log in %s)", e.name, e.sup.err, e.w.l.dir)
		}
		return fmt.Errorf("state %+v, want %s", last, want)
	})
	return last
}

// killDaemon ends the daemon as a crash does and waits for the refusal.
func (e *export) killDaemon() {
	e.w.l.t.Helper()
	seen := len(e.states())
	must(e.w.l.t, syscall.Kill(e.wantState("serving", 0).PID, syscall.SIGKILL))
	e.wantState("refusing", seen)
}

// hangup is an operator's SIGHUP. It waits for a new daemon that serves.
func (e *export) hangup() {
	e.w.l.t.Helper()
	seen, before := len(e.states()), e.pid()
	e.sup.signal(syscall.SIGHUP)
	if after := e.wantState("serving", seen).PID; after == before {
		e.w.l.t.Fatalf("the daemon is still process %d", after)
	}
	e.ready()
}

// pid is the last daemon's.
func (e *export) pid() (pid int) {
	e.w.l.t.Helper()
	for _, s := range e.states() {
		if s.PID != 0 {
			pid = s.PID
		}
	}
	return pid
}

// ready waits for ServingReady as the worker's own host reports it.
func (e *export) ready() (st csihostapi.StatusResult) {
	e.w.l.t.Helper()
	e.w.l.until(e.name+" at "+e.w.name+" is ServingReady", func() (err error) {
		if st, err = e.status(); err == nil && !st.Ready {
			err = fmt.Errorf("status %+v", st)
		}
		return err
	})
	return st
}

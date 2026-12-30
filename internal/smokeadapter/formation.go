package smokeadapter

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// create for a volume that three nodes keep (docs/Live-smoke-tests.md, "A volume on three
// nodes"): the first formation of docs/design/Core-client-io.md, step by step over ssh. The
// adapter carries between the nodes only what each says in public of itself, and the authority
// that node A builds from that. It never reads a key.
const (
	formedCommand = daemonBinary + ` replication-serve --config $1`
	formedServe   = serveBegin + formedCommand + serveMiddle + formedCommand + serveEnd

	// $1 control directory, $2 PID file.
	formedNodeInit = `umask 077; mkdir ` + labrunner.SmokeFormedRoot + ` 2>/dev/null; [ -L ` + labrunner.SmokeFormedRoot + ` ] && no link; [ -O ` + labrunner.SmokeFormedRoot + ` ] || no control root; ` + nodeInitEnd
	// $1 host directory, $2 file name, $3 SHA-256 of what is on stdin.
	newFileBody = `umask 077; set -C; cd "$1" || no directory; cat >"$2" || no new file; [ "$(sha256 -q "$2")" = "$3" ] || no whole file`
	// $1, $2 and $3 the etcd files. They are only looked at from outside. The daemon takes the
	// key only as a plain file of its own that nobody else may touch (checkPrivateKeyFile).
	etcdFilesBody = `for f in "$1" "$2" "$3"; do [ -f "$f" ] || no file "$f"; done; [ -L "$3" ] && no key file but a link; [ -O "$3" ] || no own key file; ` +
		`[ "$(find "$3" -prune -not -perm -1 -not -perm -2 -not -perm -4 -not -perm -10 -not -perm -20 -not -perm -40)" ] || no private key file`
	// $1 host directory, $2 the daemon's socket, $3 PID file, $4 seconds. A new daemon makes its
	// socket when it is ready to say who it is. It prints the identity.
	identityBody = `umask 077; i=0; until [ -S "$2" ]; do [ -e "$3" ] || { tail -c 400 "$1/daemon.log" >&2; no daemon; }; [ $i -lt "$4" ] || no admin socket after "$4" s; i=$((i+1)); sleep 1; done; ` +
		daemonBinary + ` authority-first-identity --disposable-validation --config "$1/config.json" --output "$1/identity.json" >/dev/null || no identity; cat "$1/identity.json" || no whole identity`
	// $1 host directory of node A. It prints the authority in hexadecimal digits.
	authorityBody = `umask 077; ` + daemonBinary + ` authority-first --disposable-validation --from-identities --a "$1/a.json" --b "$1/b.json" --c "$1/c.json" --output "$1/` + authorityFile + `" >/dev/null || no authority; ` +
		`od -An -v -tx1 "$1/` + authorityFile + `" || no whole authority`
	// $1 host directory, $2 cluster.
	installBody = daemonBinary + ` authority-install --config "$1/config.json" --authority "$1/` + authorityFile + `" --cluster "$2" >/dev/null || no installed authority`

	authorityFile = "authority.new"
	serveSocket   = "replication-admin.sock"

	// A script that the time limit of the step cuts has no certain end, and then nobody may send
	// anything more. So these two know what is left: a new daemon gets at most socketSeconds,
	// and as much stays for the command after it as commandSeconds; formedStop, which waits 40 s,
	// is not sent with less than stopSeconds.
	socketSeconds  = 60
	commandSeconds = 10
	stopSeconds    = 45
)

// peer is a daemon beside the owner's.
type peer struct {
	ConfigSHA256 string `json:"config_sha256"`
	DaemonPID    int    `json:"daemon_pid"`
	// Before is there only under live.daemon_facts, and if the daemon answered.
	Before *hostBefore `json:"before,omitempty"`
}

// formed is one node of a volume that is being formed.
type formed struct {
	name    string // in the plan
	role    string // a, b or c
	on      Machine
	address string
	id      string
}

// command is the name of a script on this node, so that the records tell the nodes apart. The
// owner's are named like those of a volume of one node.
func (n formed) command(name string) string {
	if n.on == Host {
		return name
	}
	return name + "-" + n.role
}

// formedNodes are the nodes in the order A, B, C. C is the owner: it is the one that serves
// clients itself, while A only passes calls on and B has no export.
func formedNodes(v labrunner.SmokeVolume) []formed {
	var nodes []formed
	var owner formed
	for i, name := range v.Replicas {
		n := formed{name: name, on: machineOf(v, name), address: v.Formation.Addresses[i]}
		if n.on == Host {
			owner = n
			continue
		}
		nodes = append(nodes, n)
	}
	nodes = append(nodes, owner)
	for i, role := range []string{"a", "b", "c"} {
		nodes[i].role = role
	}
	return nodes
}

// formable looks at the nodes beside the owner, and at what each needs from the operator,
// before anything is made.
func (a adapter) formable(ctx context.Context, t *Transport, v labrunner.SmokeVolume, f findings) error {
	if err := a.othersReady(ctx, t, v, f); err != nil || f.open("connection", "versions") {
		return err
	}
	e := v.Formation.Etcd
	for _, n := range formedNodes(v) {
		_, err := t.script(ctx, n.on, script{name: "etcd-files", body: etcdFilesBody, args: []string{e.CA, e.Cert, e.Key}})
		if err := f.note("run-ownership", n.name+" etcd files", e, err); err != nil {
			return err
		}
	}
	return nil
}

// othersReady looks at the system and the installed daemon of every node beside the owner.
func (a adapter) othersReady(ctx context.Context, t *Transport, v labrunner.SmokeVolume, f findings) error {
	for name, e := range otherReplicas(v) {
		if err := f.note("connection", name, e, t.CheckSystem(ctx, replicaOn(name))); err != nil || f.open("connection") {
			return err
		}
		host, err := t.versionsOn(ctx, replicaOn(name), candidate(t.req.Plan))
		if err := f.note("versions", name, host, err); err != nil || f.open("versions") {
			return err
		}
	}
	return nil
}

// formVolume makes the three nodes, starts their daemons and gives them their one authority.
// It ends when the owner's daemon serves. It stops at the first failure and undoes nothing.
func (a adapter) formVolume(ctx context.Context, t *Transport, v labrunner.SmokeVolume) (made, error) {
	m, mark, err := t.newVolume(v)
	if err != nil {
		return m, err
	}
	nodes := formedNodes(v)
	m.Nodes, m.Peers = map[string]string{}, map[string]peer{}
	for i := range nodes {
		n := &nodes[i]
		if n.id, err = t.newNode(ctx, v, *n, m, mark); err != nil {
			return m, err
		}
		if other := slices.IndexFunc(nodes[:i], func(o formed) bool { return o.id == n.id }); other >= 0 {
			return m, refused("%s and %s have the same node ID %s", nodes[other].name, n.name, n.id)
		}
		m.Nodes[n.name] = n.id
	}
	m.NodeID = m.Nodes[v.Owner]
	registry, err := clusterFile(t.req.PlanHash, v, nodes)
	if err != nil {
		return m, refused("%w", err)
	}
	for _, n := range nodes {
		p, err := t.serveNode(ctx, v, n, registry)
		if n.on == Host {
			m.ConfigSHA256, m.DaemonPID = p.ConfigSHA256, p.DaemonPID
		} else {
			m.Peers[n.name] = p
		}
		if err != nil {
			return m, err
		}
	}
	if err := t.joinNodes(ctx, v, nodes); err != nil {
		return m, err
	}
	return m, a.exported(ctx, t, v)
}

// newNode makes the directories and the identity of a node and returns that.
func (t *Transport) newNode(ctx context.Context, v labrunner.SmokeVolume, n formed, m made, mark []byte) (id string, err error) {
	run, control := t.req.Plan.RunID, v.ControlDir(t.req.Plan.RunID)
	if _, err := t.script(ctx, n.on, script{name: n.command("host-dir"), body: hostDirBody, args: []string{run, v.ID, m.MarkSHA256}, stdin: mark, effects: true}); err != nil {
		return "", err
	}
	_, err = t.script(ctx, n.on, script{name: n.command("node-init"), body: formedNodeInit, args: []string{control, pidFile(control)}, effects: true,
		check: func(said string) (err error) { id, err = identity(said, "node_id"); return err }})
	return id, err
}

// newFile makes one file in the host directory of a node.
func (t *Transport) newFile(ctx context.Context, v labrunner.SmokeVolume, on Machine, command, name string, raw []byte) error {
	_, err := t.script(ctx, on, script{name: command, body: newFileBody, args: []string{v.HostDir, name, sum(raw)}, stdin: raw, effects: true})
	return err
}

// serveNode configures and starts the daemon of a node.
func (t *Transport) serveNode(ctx context.Context, v labrunner.SmokeVolume, n formed, registry []byte) (p peer, err error) {
	control := v.ControlDir(t.req.Plan.RunID)
	raw, err := formedConfig(t.req.PlanHash, v, n, control)
	if err != nil {
		return p, refused("%w", err)
	}
	p.ConfigSHA256 = sum(raw)
	if err := t.newFile(ctx, v, n.on, n.command("cluster"), "cluster.json", registry); err != nil {
		return p, err
	}
	if err := t.newFile(ctx, v, n.on, n.command("config"), "config.json", raw); err != nil {
		return p, err
	}
	p.DaemonPID, err = t.start(ctx, n.on, n.command("serve"), formedServe, v.HostDir+"/config.json", pidFile(control), v.HostDir+"/daemon.log")
	return p, err
}

// joinNodes makes the one authority of the three running daemons and installs it.
func (t *Transport) joinNodes(ctx context.Context, v labrunner.SmokeVolume, nodes []formed) error {
	control, first := v.ControlDir(t.req.Plan.RunID), nodes[0]
	for _, n := range nodes {
		left, err := remoteSeconds(ctx)
		if err == nil && left <= commandSeconds {
			err = refused("%s was not asked who it is: %d s are left of the step", n.name, left)
		}
		if err != nil {
			return err
		}
		wait := strconv.Itoa(min(socketSeconds, left-commandSeconds))
		var said []byte
		_, err = t.script(ctx, n.on, script{name: n.command("identity"), body: identityBody, args: []string{v.HostDir, control + "/" + serveSocket, pidFile(control), wait}, effects: true, check: func(out string) error {
			id, err := identity(out, "node_id")
			if err == nil && id != n.id {
				err = fmt.Errorf("%s says that it is node %s, not %s", n.name, id, n.id)
			}
			said = []byte(out)
			return err
		}})
		if err != nil {
			return err
		}
		if err := t.newFile(ctx, v, first.on, "join-"+n.role, n.role+".json", said); err != nil {
			return err
		}
	}
	var authority []byte
	_, err := t.script(ctx, first.on, script{name: "authority", body: authorityBody, args: []string{v.HostDir}, effects: true, check: func(out string) (err error) {
		authority, err = hex.DecodeString(strings.Join(strings.Fields(out), ""))
		if err == nil && len(authority) == 0 {
			err = fmt.Errorf("it is empty")
		}
		return err
	}})
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.name != first.name {
			if err := t.newFile(ctx, v, n.on, n.command("authority-copy"), authorityFile, authority); err != nil {
				return err
			}
		}
		if _, err := t.script(ctx, n.on, script{name: n.command("install"), body: installBody, args: []string{v.HostDir, planID("cluster", t.req.PlanHash, v.ID)}, effects: true}); err != nil {
			return err
		}
	}
	return nil
}

// exported waits until the owner's daemon serves and knows its own program. The nodes have to
// find each other first, and only the step's deadline says how long that may take.
func (a adapter) exported(ctx context.Context, t *Transport, v labrunner.SmokeVolume) error {
	for {
		daemon, err := t.daemon(ctx, v)
		if isUncertain(err) {
			return err
		}
		if err == nil && daemon.NFS.Serving && daemon.NFS.BinarySHA256 != "" {
			return nil
		}
		if err == nil {
			err = fmt.Errorf("it says %+v", daemon.NFS)
		}
		if !pauseFor(ctx, a.pause) {
			return refused("the daemon of %s does not serve the volume: %w", v.Owner, err)
		}
	}
}

// clusterFile is the static registry of the three nodes (docs/spec/Static-cluster.md).
func clusterFile(planHash string, v labrunner.SmokeVolume, nodes []formed) ([]byte, error) {
	type node struct {
		ID        string   `json:"node_id"`
		Admission string   `json:"admission"`
		Addresses []string `json:"replication_addresses"`
	}
	c := struct {
		FormatVersion int      `json:"format_version"`
		ClusterID     string   `json:"cluster_id"`
		Revision      int      `json:"registry_revision"`
		Nodes         []node   `json:"nodes"`
		Volumes       []string `json:"volumes"` // none: the authority names the volume
	}{1, planID("cluster", planHash, v.ID), 1, nil, []string{}}
	for _, n := range nodes {
		c.Nodes = append(c.Nodes, node{n.id, "admitted", []string{n.address}})
	}
	return json.Marshal(c)
}

// formedConfig is the config.json of one node. The larger volume has a key, which the other's
// configuration does not name.
func formedConfig(planHash string, v labrunner.SmokeVolume, n formed, control string) ([]byte, error) {
	e := v.Formation.Etcd
	return json.Marshal(struct {
		FormatVersion int      `json:"format_version"`
		NodeID        string   `json:"node_id"`
		VolumeID      string   `json:"volume_id"`
		ControlDir    string   `json:"control_dir"`
		VolumeDir     string   `json:"volume_dir"`
		Mountpoint    string   `json:"mountpoint"`
		AllOrigin     bool     `json:"all_origin"`
		Authority     string   `json:"all_origin_authority"`
		Cluster       string   `json:"all_origin_cluster"`
		Port          int      `json:"all_origin_port"`
		Promises      bool     `json:"all_origin_promises"`
		Generation    string   `json:"all_origin_promise_generation"`
		Endpoints     []string `json:"all_origin_etcd_endpoints"`
		CA            string   `json:"all_origin_etcd_ca"`
		Cert          string   `json:"all_origin_etcd_cert"`
		Key           string   `json:"all_origin_etcd_key"`
		Admin         bool     `json:"all_origin_admin"`
		Retention     bool     `json:"all_origin_retention"`
		ClientIO      bool     `json:"all_origin_client_io"`
		Lab           bool     `json:"all_origin_nfs_lab"`
		LabMount      bool     `json:"all_origin_nfs_lab_mount"`
		LabListen     string   `json:"all_origin_nfs_lab_listen"`
		LabClient     string   `json:"all_origin_nfs_lab_client"`
		Inspect       bool     `json:"all_origin_replica_inspect"`
		Large         bool     `json:"all_origin_nfs_lab_large,omitempty"`
	}{1, n.id, volumeID(planHash, v.ID), control, v.HostDir + "/volume", v.HostDir + "/mountpoint",
		true, control + "/authority", v.HostDir + "/cluster.json", v.Formation.Port, true, planID("promises", planHash, v.ID),
		e.Endpoints, e.CA, e.Cert, e.Key, true, true, true, true, true, n.address + ":" + strconv.Itoa(v.NFSPort), v.NFSClient, true, v.MaxBytes == labrunner.SmokeFormedLarge})
}

// The end of a volume on three nodes. Only the preservation gets there: it stops the daemons
// and keeps what every node has.
const (
	// As stopBody. Node A ends its last calls first, which takes some seconds.
	formedStop = stopBegin + formedCommand + `" ] || no such daemon; kill -TERM "$3" || no signal; ` +
		`i=0; while kill -0 "$3" 2>/dev/null || [ -e "$2" ]; do [ $i -lt 40 ] || no end after 40 s; i=$((i+1)); sleep 1; done`
	// As keptBody, with $5 the control directory, where the journals are.
	formedKept = `LC_ALL=C; export LC_ALL; for d in "$1" "$5" "$5/normal-journal"; do [ -L "$d" ] && no directory but a link: "$d"; [ -d "$d" ] && [ -O "$d" ] || no own directory "$d"; done; cd "$1" || no host directory; ` +
		`[ "$(sha256 -q run.json)" = "$3" ] || no recorded mark; [ "$(sha256 -q config.json)" = "$4" ] || no recorded configuration; [ -e "$2" ] && no stopped daemon; ` +
		`p=$(ps -axww -o command=) && [ "$p" ] || no process table; case "$p" in *"$1/config.json"*) no end of all processes with this configuration;; esac; ` +
		`[ -f "$5/authority" ] || no authority; n=$(find "$5" -type f | wc -l) && k=$(du -sk "$5") || no count; set -- $k; echo "$((n)) $1"`
)

// keptNode is what one node has of a volume at rest.
type keptNode struct {
	ControlDir string `json:"control_dir"`
	NodeID     string `json:"node_id"`
	Files      uint64 `json:"files"`
	DiskKiB    uint64 `json:"disk_kib"`
}

// peersOf says why the record does not name every daemon of the formation, or nothing.
func (m made) peersOf(v labrunner.SmokeVolume) error {
	if err := m.nodesOf(v); err != nil {
		return err
	}
	for name := range otherReplicas(v) {
		if p, ok := m.Peers[name]; !ok || p.DaemonPID < 2 || !validSHA256(p.ConfigSHA256) {
			return refused("the record of create names no daemon of %s: %v", name, slices.Sorted(maps.Keys(m.Peers)))
		}
	}
	return nil
}

// keepFormed is keep for a volume on three nodes. used is what node A said before any daemon was
// told to stop, and unknown says why that is not known.
func (t *Transport) keepFormed(ctx context.Context, v labrunner.SmokeVolume, m made, commands commandEnds, used *uint64, unknown error, f findings, r *labrunner.SmokeReceipt) error {
	if unknown != nil {
		f.lacks("retained-inventory", unknown.Error())
	}
	if kept, err := t.keepNodes(ctx, v, m, commands, f); err != nil || !kept {
		return err
	}
	r.PreservedFailedData = true
	_ = f.note("clients-stopped", v.Owner, map[string]string{"daemon": "ended"}, nil)
	r.ClientsStopped = true
	k := keptOnDisk{HostDir: v.HostDir, VolumeID: m.VolumeID, MaxBytes: v.MaxBytes, UsedBytes: used, RetainUntil: retainUntil(t.req.Plan)}
	if used != nil {
		r.RetainedVolumes = []labrunner.RetainedSmokeVolume{k.retained(v)}
	}
	return f.note("retained-inventory", v.Owner, k, nil)
}

// recorded is the daemon of n in the record of create.
func (m made) recorded(n formed) peer {
	if n.on == Host {
		return peer{ConfigSHA256: m.ConfigSHA256, DaemonPID: m.DaemonPID}
	}
	return m.Peers[n.name]
}

// stopNodes stops every daemon that no earlier L10 told to stop, the owner's first, so that
// nobody serves any more, and notes each under check. A daemon whose stop failed before gets no
// second signal; it is in failed.
func (t *Transport) stopNodes(ctx context.Context, v labrunner.SmokeVolume, m made, commands commandEnds, check string, f findings) (failed []formed, err error) {
	control, config := v.ControlDir(t.req.Plan.RunID), v.HostDir+"/config.json"
	nodes := formedNodes(v)
	slices.Reverse(nodes)
	for _, n := range nodes {
		name := n.command("stop")
		if commands.any(name, did) {
			continue
		}
		if commands.any(name, wasSent) {
			failed = append(failed, n)
			continue
		}
		pid := m.recorded(n).DaemonPID
		left, err := remoteSeconds(ctx)
		if err == nil && left < stopSeconds {
			err = refused("it was not told to stop: %d s are left of the step, and it may take %d", left, stopSeconds)
		}
		if err == nil {
			_, err = t.script(ctx, n.on, script{name: name, body: formedStop, args: []string{config, pidFile(control), strconv.Itoa(pid)}, effects: true})
		}
		if err := f.note(check, n.name+" stop", map[string]int{"daemon_pid": pid}, err); err != nil {
			return failed, err
		}
	}
	return failed, nil
}

// keepNodes stops the daemons. Then it looks at what each node keeps, and reports whether all is
// there and at rest. That look shows of a daemon whose stop failed that it ended, but not how,
// so its normal end stays unproven: it may have died alone.
func (t *Transport) keepNodes(ctx context.Context, v labrunner.SmokeVolume, m made, commands commandEnds, f findings) (kept bool, err error) {
	failed, err := t.stopNodes(ctx, v, m, commands, "normal-unpublish", f)
	if err != nil || f.open("normal-unpublish") {
		return false, err
	}
	control := v.ControlDir(t.req.Plan.RunID)
	for _, n := range slices.Backward(formedNodes(v)) {
		k := keptNode{ControlDir: control, NodeID: m.Nodes[n.name]}
		out, err := t.script(ctx, n.on, script{name: "kept", body: formedKept, args: []string{v.HostDir, pidFile(control), m.MarkSHA256, m.recorded(n).ConfigSHA256, control}})
		if err == nil {
			if c, serr := fmt.Sscanf(out, "%d %d\n", &k.Files, &k.DiskKiB); c != 2 || k.Files == 0 {
				err = refused("the count of the files of %s is %.100q, %v", n.name, out, serr)
			}
		}
		if err == nil {
			err = t.sameNode(ctx, v, n.on, m.VolumeID, k.NodeID)
		}
		if err := f.note("failed-data-preserved", n.name+" node", k, err); err != nil {
			return false, err
		}
	}
	for _, n := range failed {
		_ = f.note("normal-unpublish", n.name+" stop", map[string]int{"daemon_pid": m.recorded(n).DaemonPID},
			refused("an earlier L10 could not stop this daemon normally, so nobody knows how it ended"))
	}
	return !f.open("failed-data-preserved"), nil
}

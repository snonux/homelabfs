package canary

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
)

// daemonConfig is config.json of a node: the keys of a volume that can be taken over, mounted, captured and forgotten. None can be added later.
type daemonConfig struct {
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
	Readiness     bool     `json:"all_origin_readiness"`
	Promises      bool     `json:"all_origin_promises"`
	Generation    string   `json:"all_origin_promise_generation"`
	Endpoints     []string `json:"all_origin_etcd_endpoints"`
	CA            string   `json:"all_origin_etcd_ca"`
	Cert          string   `json:"all_origin_etcd_cert"`
	Key           string   `json:"all_origin_etcd_key"`
	Gate          bool     `json:"all_origin_etcd_gate"`
	Admin         bool     `json:"all_origin_admin"`
	Policy        string   `json:"all_origin_admin_policy,omitempty"`
	Recovery      string   `json:"all_origin_admin_recovery_dir,omitempty"`
	Holder        string   `json:"all_origin_snapshot_holder,omitempty"`
	Retention     bool     `json:"all_origin_retention"`
	ClientIO      bool     `json:"all_origin_client_io"`
	Checkpoints   bool     `json:"all_origin_checkpoints"`
	Retirement    bool     `json:"all_origin_retirement"`
	NamelessEnd   bool     `json:"all_origin_nameless_end"`
	Lab           bool     `json:"all_origin_nfs_lab"`
	LabMount      bool     `json:"all_origin_nfs_lab_mount"`
	LabTakeover   bool     `json:"all_origin_nfs_lab_takeover"`
	LabListen     string   `json:"all_origin_nfs_lab_listen"`
	LabClient     string   `json:"all_origin_nfs_lab_client"`
	Takeover      bool     `json:"all_origin_takeover"`
	FenceDir      string   `json:"all_origin_takeover_fence_dir"`
	Launch        string   `json:"all_origin_takeover_guest_launch"`
	TakeoverCert  string   `json:"all_origin_takeover_etcd_cert"`
	TakeoverKey   string   `json:"all_origin_takeover_etcd_key"`
}

func (s Site) configText(n Node) (string, error) {
	e := s.Etcd
	c := daemonConfig{FormatVersion: 1, NodeID: n.ID, VolumeID: s.Volume, ControlDir: n.roleDir("control"), VolumeDir: n.roleDir("data"), Mountpoint: n.Dir + "/mount",
		AllOrigin: true, Authority: n.Dir + "/control/authority", Cluster: n.Dir + "/cluster.json", Port: s.Port, Readiness: true, Promises: true, Generation: s.Generation,
		Endpoints: e.Endpoints, CA: e.CA, Cert: e.DaemonCert, Key: e.DaemonKey, Gate: true, Admin: true, Retention: true, ClientIO: true, Checkpoints: true, Retirement: true, NamelessEnd: true,
		Lab: true, LabMount: true, LabTakeover: true, LabListen: listen(n.Address, s.NFSPort), LabClient: s.Client.Address,
		Takeover: true, FenceDir: n.FenceDir, Launch: n.Launch, TakeoverCert: e.ControllerCert, TakeoverKey: e.ControllerKey}
	if s.Keep != nil {
		c.Holder, c.Policy, c.Recovery = "hfs-lab-canary", n.Dir+"/policy.json", s.Keep.Recovery.Dir
	}
	raw, err := json.Marshal(c)
	return string(raw), err
}

func listen(address string, port int) string {
	if strings.Contains(address, ":") {
		address = "[" + address + "]"
	}
	return address + ":" + strconv.Itoa(port)
}

func (s Site) clusterText() (string, error) {
	type node struct {
		ID        string   `json:"node_id"`
		Admission string   `json:"admission"`
		Addresses []string `json:"replication_addresses"`
	}
	c := struct {
		ClusterID     string   `json:"cluster_id"`
		FormatVersion int      `json:"format_version"`
		Nodes         []node   `json:"nodes"`
		Revision      int      `json:"registry_revision"`
		Volumes       []string `json:"volumes"` // none: the authority names the volume
	}{s.Cluster, 1, nil, 1, []string{}}
	for _, n := range s.Nodes {
		c.Nodes = append(c.Nodes, node{n.ID, "admitted", []string{n.Address}})
	}
	// In the order of the nodes: the volumes of a guest have one file, whoever is A of them.
	slices.SortFunc(c.Nodes, func(a, b node) int { return strings.Compare(a.ID, b.ID) })
	raw, err := json.Marshal(c)
	return string(raw), err
}

func (s Site) policyText() (string, error) {
	raw, err := admin.EncodePolicy(admin.Policy{Schema: admin.PolicySchema, DaemonUID: 0, Realm: s.derived("realm"), Read: []uint32{0, s.Keep.Recovery.UID}, Control: []uint32{0}, Recovery: []uint32{s.Keep.Recovery.UID}})
	return string(raw), err
}

// freeBytes is what the pair of a takeover needs of its pools at the most (docs/spec/Takeover/21-a-node-that-comes-back.md, "The free space").
const freeBytes = 401 << 20

// ours are the names below the directory of a run that this tool makes there. None may be there at the beginning.
var ours = []string{"control", "volume", "mount", "identity", "exchange", "config.json", "cluster.json", "policy.json", "pid", "log.first", "log.power", "log.back-*", "restore-*", "stopping", "gone"}

// private holds if a file is root's and nobody else may touch it.
func private(file string) string {
	return `[ -f ` + file + ` ] && [ ! -L ` + file + ` ] && [ "$(stat -f '%u %Lp' ` + file + `)" = "0 600" ] || { echo "` + file + ` is no file of root alone" >&2; exit 1; }; `
}

// deploys is the first formation of docs/spec/Static-cluster.md for daemons that can be taken over.
func (b *builder) deploys() error {
	b.shows = "three daemons formed one volume in the order that a takeover needs, each node has a floor, a takeover would not be blocked, and a client reads through C what it wrote through A, and the other way round"
	b.not = []string{"a run on a real host, unless the site names one", "the inventory and the enrolment of the fence broker: a person writes them while all runs, before the first fault"}
	cluster, err := b.clusterText()
	if err != nil {
		return err
	}
	formation := b.derived("formation")
	for i, n := range b.Nodes {
		b.looks(i, n, formation)
	}
	b.add(Step{Name: "look-client", At: b.Client.Name, Does: "the client can mount and has nothing of this run", Script: "[ \"$(id -u)\" = 0 ]; [ \"$(uname -s)\" = Linux ]; for p in mount.nfs python3 setsid pgrep awk timeout; do command -v $p >/dev/null || { echo \"it has no $p\" >&2; exit 1; }; done; " +
		"[ ! -e " + b.Client.Dir + " ]"})
	for i, n := range b.Nodes {
		at := letter(i)
		config, err := b.configText(n)
		if err != nil {
			return err
		}
		b.datasets(i, n, formation)
		b.file("cluster-"+at, n.Name, "the three nodes, as the daemon has to know them", n.Dir+"/cluster.json", cluster)
		b.file("config-"+at, n.Name, "the configuration of the daemon", b.config(n), config)
		if b.Keep != nil {
			policy, err := b.policyText()
			if err != nil {
				return err
			}
			b.file("policy-"+at, n.Name, "who may ask the daemon for what", n.Dir+"/policy.json", policy)
		}
	}
	for i, n := range b.Nodes {
		b.add(Step{Name: "first-start-" + letter(i), At: n.Name, Does: "start the daemon for the first time; it has one such start", Seen: "if [ -e " + n.Dir + "/log.first ]; then echo yes; else echo no; fi",
			Script: b.starts(n, "log.first", " --ordered-formation-dir "+n.Dir+"/"+formation)})
	}
	b.authority()
	b.carriesRecords(formation)
	for i, n := range b.Nodes {
		b.add(Step{Name: "gate-" + letter(i), At: n.Name, Does: "wait until the daemon has formed and its etcd gate is open", Until: true, Check: "open", Script: b.status(n)})
	}
	for i, n := range b.Nodes {
		b.add(Step{Name: "floors-" + letter(i), At: n.Name, Does: "write the first floor of each guest: new_guests is the word of a person", Limit: b.Limits.Settle,
			Script: b.Program + " takeover-floors --config " + b.config(n) + " --volume " + b.Volume + " --new-guests"})
	}
	b.add(Step{Name: "plan-b", At: b.Nodes[1].Name, Does: "B has nothing against it either", Until: true, Check: "unblocked-b", Script: b.Program + " takeover-plan" + b.named(b.Nodes[1]) + " || true"})
	b.unblocked("plan")
	b.add(Step{Name: "client-dir", At: b.Client.Name, Does: "the directory of this run on the client", Script: "mkdir -p -m 700 " + b.Client.Dir + "; echo " + b.Run + " >" + b.Client.Dir + "/run"})
	b.mounts("ac")
	b.file("program-across", b.Client.Name, "the program of the next step", b.Client.Dir+"/across.py", acrossProgram)
	b.add(Step{Name: "across", At: b.Client.Name, Does: "write at each of the two nodes and read at the other one", Judge: true, Script: b.python("across.py") + " " + b.Client.Dir + "/a " + b.Client.Dir + "/c"})
	b.unmounts("ac")
	return nil
}

// looks refuses a node that is not prepared, or that has anything of a run. It changes nothing.
func (b *builder) looks(i int, n Node, formation string) {
	e := b.Etcd
	s := `[ "$(id -u)" = 0 ]; [ "$(uname -s)" = FreeBSD ]; [ "$(sysctl -n kern.vm_guest)" != none ] || { echo "this is no guest" >&2; exit 1; }; cd ` + n.Dir +
		`; [ ! -L ` + n.Dir + ` ]; [ "$(stat -f '%u %Lp' .)" = "0 700" ] || { echo "` + n.Dir + ` is not of root alone" >&2; exit 1; }; ` +
		"for f in " + strings.Join(append(append([]string{}, ours...), formation), " ") + `; do [ ! -e $f ] && [ ! -L $f ] || { echo "$f is there already" >&2; exit 1; }; done; ` +
		"[ \"$(sha256 -q " + b.Program + ")\" = " + b.SHA256 + " ] || { echo 'another program' >&2; exit 1; }; " +
		"! pgrep -lx homelabfs >&2 || { echo 'a daemon runs here' >&2; exit 1; }; "
	for _, f := range []string{e.DaemonKey, e.ControllerKey} {
		s += private(f)
	}
	s += "[ -f " + e.CA + " ]; [ -f " + e.DaemonCert + " ]; [ -f " + e.ControllerCert + " ]; "
	if i == 0 {
		s += private(e.OperatorKey) + "[ -f " + e.OperatorCert + " ]; "
	}
	s += `[ "$(stat -f '%u %Lp' ` + n.FenceDir + `)" = "0 700" ]; ` + private(n.FenceDir+"/allowlist") + "[ -s " + n.Launch + ` ] || { echo "no launch file" >&2; exit 1; }; ` +
		`[ "$(zpool list -H -o health ` + n.Pool + `)" = ONLINE ]; [ "$(zpool list -Hp -o free ` + n.Pool + `)" -ge ` + strconv.Itoa(freeBytes) + ` ] || { echo "too little room" >&2; exit 1; }; `
	for _, role := range roles {
		s += "! zfs list -H -o name " + b.dataset(n, role) + " >&2 2>/dev/null || { echo 'a dataset of the run is there' >&2; exit 1; }; "
	}
	if b.Keep != nil {
		r := b.Keep.Recovery
		s += `[ "$(id -u ` + r.User + `)" = ` + strconv.Itoa(int(r.UID)) + ` ]; [ "$(stat -f '%u %Sg %Lp' ` + r.Dir + `)" = "0 ` + r.User + ` 750" ]; [ "$(stat -f '%u %Lp' ` + r.Ask + `)" = "` + strconv.Itoa(int(r.UID)) + ` 700" ]; chroot -u ` + r.User + ` -g ` + r.User + ` / test -x ` + b.Program + ` || { echo "the recovery administrator cannot run the program" >&2; exit 1; }; `
	}
	b.add(Step{Name: "look-" + letter(i), At: n.Name, Does: "the node is prepared, and has nothing of this run", Check: "clock", Script: s + "date +%s"})
}

// datasets makes the node's own ID and one dataset for each role. All of it can be given again.
func (b *builder) datasets(i int, n Node, formation string) {
	s := "cd " + n.Dir + "; [ -s identity/node.json ] || { rm -rf identity; " + b.Program + " node-init --control " + n.Dir + "/identity --node-id " + n.ID + " >/dev/null; }; "
	get := ""
	for _, role := range roles {
		name, dir := b.dataset(n, role), n.roleDir(role)
		for _, above := range []string{n.Pool + "/" + role, name[:strings.LastIndexByte(name, '/')]} {
			s += "zfs list -H -o name " + above + " >/dev/null 2>&1 || zfs create -o mountpoint=none " + above + "; "
		}
		s += "zfs list -H -o name " + name + " >/dev/null 2>&1 || { zfs create -o mountpoint=" + dir + " " + name + "; }; " +
			`[ "$(zfs get -H -o value mounted ` + name + `)" = yes ]; chmod 700 ` + dir + "; "
		get += "; zfs get -Hp -o value guid,encryptionroot " + name + " | paste -s -d ' ' - | sed 's/^/" + role + " /'"
	}
	s += "[ -s control/node.json ] || { cp -p identity/node.json control/node.json.part; mv control/node.json.part control/node.json; }; for d in mount exchange " + formation + "; do [ -d $d ] || mkdir -m 700 $d; done"
	b.add(Step{Name: "datasets-" + letter(i), At: n.Name, Does: "make the ID of the node and its three datasets", Check: "guids-" + letter(i), Script: s + get})
}

// authority makes the one first authority of the three daemons that run, puts it into etcd and then onto each disk.
func (b *builder) authority() {
	a, from := b.a(), ""
	for i, n := range b.Nodes {
		at, own := letter(i), n.Dir+"/exchange/identity"
		b.add(Step{Name: "socket-" + at, At: n.Name, Does: "wait until the daemon answers", Until: true, Check: "up", Script: b.runs(n) + " && [ -S " + n.Dir + "/control/replication-admin.sock ] && echo up"})
		b.add(Step{Name: "identity-" + at, At: n.Name, Does: "the daemon says who it is", Keep: "identity-" + at,
			Script: "[ -s " + own + " ] || " + b.Program + " authority-first-identity --disposable-validation --ordered --config " + b.config(n) + " --output " + own + " >/dev/null; cat " + own})
		b.add(Step{Name: "identity-" + at + "-at-a", At: a.Name, Does: "bring that to A", From: "identity-" + at, Script: put(a.Dir + "/exchange/" + at + ".identity")})
		from += " --" + at + " " + a.Dir + "/exchange/" + at + ".identity"
	}
	source := a.Dir + "/exchange/source"
	b.add(Step{Name: "authority", At: a.Name, Does: "A writes the first authority of the three", Keep: "authority", Check: "authority",
		Script: "[ -s " + source + " ] || " + b.Program + " authority-first --disposable-validation --ordered --from-identities" + from + " --output " + source + " >/dev/null; cat " + source})
	b.add(Step{Name: "register", At: a.Name, Does: "etcd takes it, before any node does", Check: "registered",
		Script: b.Program + " authority-register --config " + b.config(a) + " --authority " + source + " --cluster " + b.Cluster + " --etcd-cert " + b.Etcd.OperatorCert + " --etcd-key " + b.Etcd.OperatorKey})
	b.add(Step{Name: "operator-gone", At: a.Name, Does: "the daemon could read the key of the operator, so it must not stay", Until: true, Check: "up", Script: "[ ! -e " + b.Etcd.OperatorKey + " ] && [ ! -e " + b.Etcd.OperatorCert + " ] && echo up",
		Person: "take the operator's certificate and key for etcd away from " + a.Name + ": " + b.Etcd.OperatorCert + " and " + b.Etcd.OperatorKey})
	for i, n := range b.Nodes {
		if i != 0 {
			b.add(Step{Name: "authority-at-" + letter(i), At: n.Name, Does: "bring it to the node", From: "authority", Script: put(n.Dir + "/exchange/source")})
		}
		b.add(Step{Name: "install-" + letter(i), At: n.Name, Does: "the node takes the authority", Limit: b.Limits.Settle,
			Script: "[ -s " + n.Dir + "/control/authority ] || " + b.Program + " authority-install --config " + b.config(n) + " --authority " + n.Dir + "/exchange/source --cluster " + b.Cluster + " >/dev/null"})
	}
}

// carriesRecords brings what each node says in the formation to the two others: first that it is there, then that it has seen that of all.
func (b *builder) carriesRecords(formation string) {
	for _, kind := range []string{"attestation", "receipt"} {
		for i, n := range b.Nodes {
			// A record is never replaced: a daemon may have read it.
			file := formation + "/" + n.ID + "." + kind + ".json"
			kept := kind + "-" + letter(i)
			b.add(Step{Name: kept, At: n.Name, Does: "wait for the " + kind + " of the node", Until: true, Check: "json", Keep: kept, Script: "cat " + n.Dir + "/" + file})
			for j, to := range b.Nodes {
				if i != j {
					b.add(Step{Name: kept + "-to-" + letter(j), At: to.Name, Does: "bring it to another node", From: kept,
						Script: put(to.Dir+"/exchange/"+kept) + "; cd " + to.Dir + "; if [ -e " + file + " ]; then cmp " + file + " exchange/" + kept + "; else mv exchange/" + kept + " " + file + "; fi"})
				}
			}
		}
	}
}

// unblocked waits until C says that a takeover from A could begin.
func (b *builder) unblocked(name string) {
	c := b.c()
	b.add(Step{Name: name, At: c.Name, Does: "C says that a takeover from A could begin, and who is who", Until: true, Check: "unblocked", Script: b.Program + " takeover-plan" + b.named(c) + " || true"})
}

// Package canary deploys a disposable volume on three nodes and exercises it there: a takeover from an owner that is cut off, with a client that
// has files of it open and mapped; a snapshot set that is kept, and its files on a machine that never knew the volume; and the removal of it all
// (docs/Canary-exercises.md). It runs outside of the cluster and gives only the commands of a plan that a person can read before. It approves
// nothing: what the fence broker is to do, and each start of a fenced guest, stays with a person.
package canary

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
	"git.buetow.org/homelabfs/internal/snapshot/bundle"
)

// Site is what a person writes down and another one reads: which machines there are, and what was prepared on them. Each login is a program
// with its arguments, to which one shell script is given as the last argument.
type Site struct {
	Version    int    `json:"version"`
	Disposable bool   `json:"disposable"`
	Run        string `json:"run"`
	Cluster    string `json:"cluster"`
	Volume     string `json:"volume"`
	Generation string `json:"promise_generation"`
	RunK       int    `json:"run_k"`     // of the names of datasets, snapshots and holds
	StateDir   string `json:"state_dir"` // on this machine, for one run
	Program    string `json:"program"`   // homelabfs on each node
	SHA256     string `json:"program_sha256"`
	Port       int    `json:"replication_port"`
	NFSPort    int    `json:"nfs_port"`
	// NewGuests is the word of a person that no fence broker ever stopped a guest of these nodes.
	NewGuests bool   `json:"new_guests"`
	Nodes     []Node `json:"nodes"` // A, B and C, in this order
	Client    Client `json:"client"`
	Etcd      Etcd   `json:"etcd"`
	Limits    Limits `json:"limits"`
	Keep      *Keep  `json:"keep,omitempty"`  // for the exercise restore; it also gives the daemons an entrance for the recovery administrator
	Power     *Power `json:"power,omitempty"` // for power-manifest
	// Files are the programs on this machine that the logins and the commands of Power run, but for those of the system.
	Files []powercycle.File `json:"files,omitempty"`
}

// Node is a FreeBSD machine with a daemon.
type Node struct {
	Name    string   `json:"name"`
	ID      string   `json:"node_id"` // the allowlist of the fence broker has it too
	Address string   `json:"address"`
	Login   []string `json:"login"`
	Pool    string   `json:"pool"`
	// Dir was made for this run by a person, root's and 0700. All that the daemon has goes below it.
	Dir      string `json:"dir"`
	FenceDir string `json:"fence_dir"` // with the allowlist of the broker in it
	Launch   string `json:"launch"`    // the file that says which launch of the guest this is
}

// Client is a Linux machine that mounts the volume.
type Client struct {
	Name    string   `json:"name"`
	Address string   `json:"address"`
	Login   []string `json:"login"`
	Dir     string   `json:"dir"` // made by the first exercise
}

// Etcd names the endpoints, and files that a person brought to each node. The operator's pair is at A alone, and goes away again.
type Etcd struct {
	Endpoints      []string `json:"endpoints"`
	CA             string   `json:"ca"`
	DaemonCert     string   `json:"daemon_cert"`
	DaemonKey      string   `json:"daemon_key"`
	ControllerCert string   `json:"controller_cert"`
	ControllerKey  string   `json:"controller_key"`
	OperatorCert   string   `json:"operator_cert"`
	OperatorKey    string   `json:"operator_key"`
}

// Limits are in seconds. A person has the last three in which to do something, and a call that ends before is given again.
type Limits struct {
	Command int `json:"command"` // one script
	Settle  int `json:"settle"`  // something that comes by itself: a gate, a copy, a plan without a block
	Recover int `json:"recover"` // a takeover, with the approvals in it
	Return  int `json:"return"`  // a guest that a person starts again
}

// Place is another machine than the nodes and the client.
type Place struct {
	Name    string   `json:"name"`
	Login   []string `json:"login"`
	Dir     string   `json:"dir"`               // is not there yet; its parent is
	Program string   `json:"program,omitempty"` // homelabfs there
}

// Keep is where a set goes. Sealer has the private key and is no node; Store is FreeBSD and never knew the volume.
type Keep struct {
	Sealer   Place     `json:"sealer"`
	Store    Place     `json:"store"`
	Recovery Recovery  `json:"recovery"`
	Files    []Paper   `json:"files"` // on this machine, for the bundle
	Without  []Without `json:"without"`
}

// Recovery is the administrator who may have a set forgotten: another user than the daemon's, which a person made on each node.
type Recovery struct {
	User string `json:"user"`
	UID  uint32 `json:"uid"`
	Dir  string `json:"dir"` // for the socket: root's, with this user's group, 0750
	Ask  string `json:"ask"` // this user's own, 0700
}

// Paper is a file of this machine for a role of the bundle.
type Paper struct {
	Role   string `json:"role"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Without says why a role of the bundle has no file.
type Without struct {
	Role   string `json:"role"`
	Reason string `json:"reason"`
}

// Power has what the manifest of a power-off needs and this site cannot know: how a guest is seen and started from its host, and the etcd.
type Power struct {
	StateDir     string                         `json:"state_dir"`
	Guests       map[string]map[string][]string `json:"guests"` // by the name of the node: observe and start
	Coordination []powercycle.Target            `json:"coordination"`
	Limits       powercycle.Limits              `json:"limits"`
	Seconds      int                            `json:"seconds"`
	Harness      string                         `json:"harness"` // hfs-lab on this machine, for the files of a node that comes back
	Site         string                         `json:"site"`    // this file
}

var (
	// word holds for all that goes into a script: nothing of it has a meaning for a shell.
	word     = regexp.MustCompile(`^[A-Za-z0-9/._:,@+=-]{1,255}$`)
	nameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	hexRule  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	poolRule = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	roleRule = regexp.MustCompile(`^[a-z]{1,20}$`)
)

// Hash is over the whole site.
func (s Site) Hash() (string, error) { return hashOf(s) }

func hashOf(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// adminSocket is where a daemon answers, below the directory of its node. A name of a socket has at most 103 bytes on FreeBSD (package sockpath
// knows only the system that it is built for).
const adminSocket, socketMax = "/control/replication-admin.sock", 103

// Validate refuses a site that is not complete, or that names what no tool of this project may touch.
func (s Site) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	is := func(what, text string, rule *regexp.Regexp) {
		if !rule.MatchString(text) {
			bad("%s: %q is not allowed", what, text)
		}
	}
	dir := func(what, text string) {
		if !word.MatchString(text) || !filepath.IsAbs(text) || path.Clean(text) != text || strings.Count(text, "/") < 2 {
			bad("%s: %q is no clean absolute path below a directory of the top", what, text)
		}
	}
	if s.Version != 1 {
		bad("version %d is not 1", s.Version)
	}
	if !s.Disposable {
		bad("disposable is not true: this is for lab volumes only")
	}
	ids := map[string]string{"run": s.Run, "cluster": s.Cluster, "volume": s.Volume, "promise_generation": s.Generation}
	if len(s.Nodes) != 3 {
		return errors.Join(append(errs, errors.New("the nodes are not three: A, B and C"))...)
	}
	names, addresses := map[string]bool{}, map[string]bool{}
	machine := func(what, name string, login []string) {
		is(what, name, nameRule)
		if names[name] {
			bad("%s: two machines have the name %q", what, name)
		}
		names[name] = true
		if err := errors.Join(powercycle.CheckCommand(append(slices.Clone(login), name)), s.checkLogin(login)); err != nil {
			bad("%s: login: %w", what, err)
		}
	}
	for i, n := range s.Nodes {
		what := "node " + string(rune('A'+i))
		machine(what, n.Name, n.Login)
		ids[what] = n.ID
		is(what+": pool", n.Pool, poolRule)
		dir(what+": dir", n.Dir)
		if len(n.Dir+adminSocket) > socketMax {
			bad("%s: dir is too long for the socket of its daemon: %d bytes at most", what, socketMax-len(adminSocket))
		}
		dir(what+": fence_dir", n.FenceDir)
		dir(what+": launch", n.Launch)
		if strings.HasPrefix(n.FenceDir+"/", n.Dir+"/control/") {
			bad("%s: fence_dir is in the control directory", what)
		}
		if a, err := netip.ParseAddr(n.Address); err != nil || a.String() != n.Address || addresses[n.Address] {
			bad("%s: address %q", what, n.Address)
		}
		addresses[n.Address] = true
	}
	seen := map[string]string{}
	for what, id := range ids {
		if u, err := fsapi.ParseUUID(id); err != nil || u == (fsapi.UUID{}) || u.String() != id {
			bad("%s: %q is no UUID", what, id)
		}
		if other, ok := seen[id]; ok {
			bad("%s and %s are the same UUID", what, other)
		}
		seen[id] = what
	}
	machine("client", s.Client.Name, s.Client.Login)
	dir("client: dir", s.Client.Dir)
	if a, err := netip.ParseAddr(s.Client.Address); err != nil || a.String() != s.Client.Address || addresses[s.Client.Address] {
		bad("client: address %q", s.Client.Address)
	}
	dir("state_dir", s.StateDir)
	dir("program", s.Program)
	if path.Base(s.Program) != "homelabfs" {
		bad("program: %q: its name has to be homelabfs, by which a daemon is looked for", s.Program)
	}
	is("program_sha256", s.SHA256, hexRule)
	for what, n := range map[string]int{"replication_port": s.Port, "nfs_port": s.NFSPort} {
		if n < 1024 || n > 65535 {
			bad("%s %d is not in 1024 to 65535", what, n)
		}
	}
	if s.Port == s.NFSPort || s.RunK < 1 || s.RunK > 1<<30 {
		bad("the ports are the same, or run_k %d is not in 1 to 2^30", s.RunK)
	}
	if !s.NewGuests {
		bad("new_guests is not true: if a fence broker ever stopped one of these guests, a person has to bring the floors, and not this tool")
	}
	errs = append(errs, s.checkEtcd(dir)...)
	for what, n := range map[string]int{"command": s.Limits.Command, "settle": s.Limits.Settle, "recover": s.Limits.Recover, "return": s.Limits.Return} {
		if n < 10 || n > 24*60*60 {
			bad("limits: %s %d is not in 10 to 86400", what, n)
		}
	}
	if s.Keep != nil {
		errs = append(errs, s.Keep.check(machine, dir)...)
	}
	if p := s.Power; p != nil {
		dir("power: state_dir", p.StateDir)
		dir("power: harness", p.Harness)
		dir("power: site", p.Site)
		if p.StateDir == s.StateDir || len(p.Guests) != 3 {
			bad("power: its state_dir is that of the run, or guests does not name the three nodes")
		}
		if _, err := s.manifest(1, map[string]string{"authority": strings.Repeat("0", 64)}); err != nil {
			bad("power: %w", err)
		}
	}
	return errors.Join(errs...)
}

func (s Site) checkEtcd(dir func(what, text string)) (errs []error) {
	e := s.Etcd
	if len(e.Endpoints) == 0 || len(e.Endpoints) > 7 {
		errs = append(errs, errors.New("etcd: no endpoint, or more than 7"))
	}
	for _, text := range e.Endpoints {
		at, err := netip.ParseAddrPort(strings.TrimPrefix(text, "https://"))
		if err != nil || "https://"+at.String() != text {
			errs = append(errs, fmt.Errorf("etcd: %q is not https://ADDRESS:PORT; a filter needs the address", text))
			continue
		}
		for _, n := range s.Nodes {
			if at.Addr().String() == n.Address {
				errs = append(errs, fmt.Errorf("etcd: %s is on node %s, and ends with its guest", text, n.Name))
			}
		}
	}
	files := map[string]bool{}
	for what, file := range map[string]string{"ca": e.CA, "daemon_cert": e.DaemonCert, "daemon_key": e.DaemonKey, "controller_cert": e.ControllerCert,
		"controller_key": e.ControllerKey, "operator_cert": e.OperatorCert, "operator_key": e.OperatorKey} {
		dir("etcd: "+what, file)
		if files[file] {
			errs = append(errs, fmt.Errorf("etcd: two files are %s: the daemon, the controller and the operator are three users", file))
		}
		files[file] = true
	}
	return errs
}

// checkLogin wants a program that files names, or one of the system.
func (s Site) checkLogin(login []string) error {
	if len(login) == 0 {
		return errors.New("there is none")
	}
	if path.Base(login[0]) == "ssh" {
		if i := slices.Index(login, "-F"); i < 0 || i+1 >= len(login) || !path.IsAbs(login[i+1]) {
			return errors.New("ssh needs -F and the whole path of its configuration, which files names: another one could lead to another machine")
		}
	}
	for _, arg := range login[1:] {
		if strings.HasPrefix(arg, "-i") || strings.HasPrefix(strings.ToLower(arg), "-oidentity") {
			return errors.New("the key belongs into the configuration of ssh: this tool reads what files names, and no private key")
		}
		if i := strings.IndexByte(arg, '/'); i >= 0 && !slices.ContainsFunc(s.Files, func(f powercycle.File) bool { return f.Path == arg[i:] }) {
			return fmt.Errorf("files does not name %s, and a changed one could lead to another machine", arg[i:])
		}
	}
	return powercycle.CheckProgram(login[0], s.Files)
}

func (k Keep) check(machine func(what, name string, login []string), dir func(what, text string)) (errs []error) {
	for what, p := range map[string]Place{"sealer": k.Sealer, "store": k.Store} {
		machine("keep: "+what, p.Name, p.Login)
		dir("keep: "+what+": dir", p.Dir)
	}
	dir("keep: sealer: program", k.Sealer.Program)
	if k.Store.Program != "" {
		errs = append(errs, errors.New("keep: the store has no program of its own: it takes the one of the bundle"))
	}
	r := k.Recovery
	if !nameRule.MatchString(r.User) || r.UID == 0 || r.UID > 1<<31 {
		errs = append(errs, fmt.Errorf("keep: recovery: user %q with the UID %d; it has to be another one than the daemon's, which is root", r.User, r.UID))
	}
	dir("keep: recovery: dir", r.Dir)
	dir("keep: recovery: ask", r.Ask)
	roles := map[string]bool{}
	for _, f := range k.Files {
		dir("keep: files: "+f.Role, f.Path)
		if !roleRule.MatchString(f.Role) || !hexRule.MatchString(f.SHA256) || slices.Contains([]string{"config", "oracle"}, f.Role) {
			errs = append(errs, fmt.Errorf("keep: files: role %q; it needs a SHA-256, and config and oracle come from the run", f.Role))
		}
		roles[f.Role] = true
	}
	for _, w := range k.Without {
		if !roleRule.MatchString(w.Role) || !word.MatchString(w.Reason) || roles[w.Role] {
			errs = append(errs, fmt.Errorf("keep: without: role %q, reason %q", w.Role, w.Reason))
		}
		if slices.Contains([]string{"config", "trust", "oracle"}, w.Role) {
			errs = append(errs, fmt.Errorf("keep: without: %s comes from the run", w.Role))
		}
		if slices.Contains([]string{"package", "keys", "runbook"}, w.Role) {
			errs = append(errs, fmt.Errorf("keep: a bundle without %s is none", w.Role))
		}
		roles[w.Role] = true
	}
	for _, role := range bundle.Roles { // a deployed volume has no second site, so this shows before
		if !roles[role.Name] && !slices.Contains([]string{"config", "trust", "oracle"}, role.Name) {
			errs = append(errs, fmt.Errorf("keep: %s has neither a file nor a reason why it has none", role.Name))
		}
	}
	return errs
}

// Names of one node's datasets and directories, by their role.
func (s Site) dataset(n Node, role string) string {
	return n.Pool + "/" + role + "/hfs-run-" + strconv.Itoa(s.RunK) + "/" + s.Run[:8] + "-" + n.Name
}

func (n Node) roleDir(role string) string {
	switch role {
	case "journal":
		return n.Dir + "/control/normal-journal"
	case "data":
		return n.Dir + "/volume"
	}
	return n.Dir + "/" + role
}

// roles of a node's datasets, in the order in which they are made: the journal lies in the control directory.
var roles = []string{"control", "journal", "data"}

// derived is a UUID of this run that nobody has to write down.
func (s Site) derived(what string) string {
	sum := sha256.Sum256([]byte("homelabfs canary " + s.Run + " " + what))
	u := fsapi.UUID(sum[:16])
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u.String()
}

func (s Site) config(n Node) string { return n.Dir + "/config.json" }

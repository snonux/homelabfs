//go:build linux

package csicommand

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/sockpath"
)

const (
	maxConfig = 64 << 10
	maxAPIs   = 16 // of one node: enough for a guest's volumes, and more is a mistake
)

var (
	// workerName is the host API's rule. It also keeps systemd from finding a
	// variable in the driver's command line.
	workerName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	nodeName   = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
)

type nodesFile struct {
	Cluster csirecord.ID `json:"cluster"`
	Nodes   []nodeEntry  `json:"nodes"`
}

// nodeEntry has either the one API of its host or one for each volume.
type nodeEntry struct {
	Node              string      `json:"node"`
	Worker            string      `json:"worker"`
	HostAPI           string      `json:"host_api,omitempty"`
	HostAPIs          []volumeAPI `json:"host_apis,omitempty"`
	DistinctServerCAs bool        `json:"distinct_server_cas,omitempty"`
}

type volumeAPI struct {
	Volume  csirecord.ID `json:"volume"`
	HostAPI string       `json:"host_api"`
}

// hostAPI is a volume's own API.
type hostAPI struct {
	volume csirecord.ID
	addr   netip.AddrPort
}

// host checks the entry's APIs and returns the one address that they are at.
func (n nodeEntry) host() (netip.Addr, error) {
	if (n.HostAPI == "") == (len(n.HostAPIs) == 0) {
		return netip.Addr{}, errors.New("it needs exactly one of host_api and host_apis")
	}
	if n.DistinctServerCAs && len(n.HostAPIs) < 2 {
		return netip.Addr{}, errors.New("distinct_server_cas needs at least two host_apis")
	}
	if n.HostAPI != "" {
		p, err := parseHost(n.HostAPI)
		return p.Addr(), err
	}
	apis, err := checkAPIs(n.HostAPIs)
	if err != nil {
		return netip.Addr{}, err
	}
	return apis[0].addr.Addr(), nil
}

// checkAPIs refuses whatever would leave open which API serves a volume. A daemon
// serves one volume, so an API that two name is a mistake as well. All are at one
// address: the guest has one host, which its filter rules and the mount library know.
func checkAPIs(list []volumeAPI) (out []hostAPI, err error) {
	if len(list) > maxAPIs {
		return nil, fmt.Errorf("%d host APIs for one node are more than %d", len(list), maxAPIs)
	}
	for _, x := range list {
		addr, err := parseHost(x.HostAPI)
		if err != nil {
			return nil, err
		}
		if !x.Volume.Valid() {
			return nil, fmt.Errorf("the host API %s has no valid volume", addr)
		}
		for _, o := range out {
			if o.volume == x.Volume || o.addr == addr {
				return nil, fmt.Errorf("volume %s or the host API %s is there twice", x.Volume, addr)
			}
			if o.addr.Addr() != addr.Addr() {
				return nil, fmt.Errorf("the host APIs %s and %s are not at one address", o.addr, addr)
			}
		}
		out = append(out, hostAPI{x.Volume, addr})
	}
	return out, nil
}

// parseAPIs reads the list of --host-apis, VOLUME=ADDRESS:PORT with commas between.
func parseAPIs(text string) ([]hostAPI, error) {
	var list []volumeAPI
	for item := range strings.SplitSeq(text, ",") {
		volume, addr, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("--%s must be a list of VOLUME=ADDRESS:PORT with commas between", hostsArg)
		}
		x := volumeAPI{HostAPI: addr}
		if err := x.Volume.UnmarshalText([]byte(volume)); err != nil {
			return nil, fmt.Errorf("--%s: %q is no UUID in lower case", hostsArg, volume)
		}
		list = append(list, x)
	}
	return checkAPIs(list)
}

// loadNodes checks every entry, not only this node's: two guests under one
// worker's name, or at one host, would be a mistake that neither of them sees.
func loadNodes(name string) (f nodesFile, err error) {
	if err := readJSON(name, &f); err != nil {
		return f, err
	}
	bad := func(format string, args ...any) (nodesFile, error) {
		return nodesFile{}, fmt.Errorf(name+": "+format, args...)
	}
	if !f.Cluster.Valid() {
		return bad("no valid cluster")
	}
	if len(f.Nodes) == 0 {
		return bad("no nodes")
	}
	nodes, workers, hosts := map[string]bool{}, map[string]bool{}, map[netip.Addr]bool{}
	for _, n := range f.Nodes {
		if !nodeName.MatchString(n.Node) {
			return bad("node name %q", n.Node)
		}
		if !workerName.MatchString(n.Worker) {
			return bad("worker %q", n.Worker)
		}
		host, err := n.host()
		if err != nil {
			return bad("node %s: %w", n.Node, err)
		}
		if nodes[n.Node] || workers[n.Worker] || hosts[host] {
			return bad("the node, worker or host of %s is there twice", n.Node)
		}
		nodes[n.Node], workers[n.Worker], hosts[host] = true, true, true
	}
	return f, nil
}

func (f nodesFile) find(node string) (nodeEntry, error) {
	i := slices.IndexFunc(f.Nodes, func(n nodeEntry) bool { return n.Node == node })
	if i < 0 {
		return nodeEntry{}, fmt.Errorf("node %q is not in the file of nodes", node)
	}
	return f.Nodes[i], nil
}

// loadViews reads the views; csidriver.NewController checks them.
func loadViews(name string) (out []csihostapi.View, err error) {
	var f struct {
		Views []struct {
			Volume   csirecord.ID `json:"volume"`
			View     string       `json:"view"`
			ReadOnly bool         `json:"read_only"`
			Subtree  bool         `json:"subtree"`
		} `json:"views"`
	}
	if err := readJSON(name, &f); err != nil {
		return nil, err
	}
	for _, v := range f.Views {
		out = append(out, csihostapi.View{Volume: v.Volume, Name: v.View, ReadOnly: v.ReadOnly, Subtree: v.Subtree})
	}
	return out, nil
}

// readJSON accepts only the documented fields, all of them, in their order and
// once: encoding/json alone would take a repeated field, or one in another case,
// over the first. A ConfigMap's file is a symbolic link, so links are followed.
func readJSON(name string, v any) error {
	f, err := os.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return errors.Join(fmt.Errorf("%s is no regular file", name), err)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return err
	}
	if len(raw) > maxConfig {
		return fmt.Errorf("%s has more than %d bytes", name, maxConfig)
	}
	var got bytes.Buffer
	if err := json.Compact(&got, raw); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	want, err := json.Marshal(v)
	if err == nil && !bytes.Equal(got.Bytes(), want) {
		err = errors.New("it must have exactly the documented fields, each once and in their order")
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// parseHost is the rule of csihostapi for a host's address.
func parseHost(text string) (netip.AddrPort, error) {
	p, err := netip.ParseAddrPort(text)
	a := p.Addr()
	if err != nil || p.String() != text || !a.IsPrivate() || a.Zone() != "" || a.Is4In6() || p.Port() < 1024 || p.Port() == 2049 {
		return netip.AddrPort{}, fmt.Errorf("the host API %q is no private address with an unreserved port", text)
	}
	return p, nil
}

// These arguments can be left out: then there are no metrics, and kubelet is in its
// default place. Server CA separation is opt-in. Of the two arguments for
// the host's API there is exactly one.
const (
	hostArg        = "host-api"
	hostsArg       = "host-apis"
	distinctArg    = "distinct-server-cas"
	metricsArg     = "metrics-dir"
	kubeletArg     = "kubelet-dir"
	defaultKubelet = "/var/lib/kubelet"
)

// parseArgs takes exactly the named arguments, each once, as --name=value. Its
// errors do not repeat an argument that it does not know: it could be a secret.
func parseArgs(args []string, names ...string) (map[string]string, error) {
	out := map[string]string{}
	for i, arg := range args {
		name, value, ok := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !ok || !strings.HasPrefix(arg, "--") || !slices.Contains(names, name) {
			return nil, fmt.Errorf("argument %d is unknown; the arguments are --%s=VALUE", i+1, strings.Join(names, "=VALUE --"))
		}
		if _, twice := out[name]; twice || value == "" {
			return nil, fmt.Errorf("--%s is empty or there twice", name)
		}
		out[name] = value
	}
	for _, name := range names {
		if out[name] == "" && !slices.Contains([]string{metricsArg, kubeletArg, hostArg, hostsArg, distinctArg}, name) {
			return nil, fmt.Errorf("--%s is missing", name)
		}
	}
	return out, nil
}

func checkPath(flag, path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.ContainsFunc(path, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return fmt.Errorf("--%s must be a clean, absolute path below the root: %q", flag, path)
	}
	return nil
}

func parseEndpoint(text string) (string, error) {
	path, ok := strings.CutPrefix(text, "unix://")
	if !ok {
		return "", errors.New("--endpoint must be unix://PATH")
	}
	if err := sockpath.Check("--endpoint", path); err != nil {
		return "", err
	}
	return path, checkPath("endpoint", path)
}

type controllerConfig struct{ socket, views string }

func parseController(args []string) (c controllerConfig, err error) {
	a, err := parseArgs(args, "endpoint", "views")
	if err != nil {
		return c, err
	}
	c.views = a["views"]
	c.socket, err = parseEndpoint(a["endpoint"])
	return c, errors.Join(err, checkPath("views", c.views))
}

type launchConfig struct{ node, nodes, install, metrics, kubelet string }

func parseLaunch(args []string) (c launchConfig, err error) {
	a, err := parseArgs(args, "node", "nodes", "install-dir", metricsArg, kubeletArg)
	if err != nil {
		return c, err
	}
	c = launchConfig{node: a["node"], nodes: a["nodes"], install: a["install-dir"], metrics: a[metricsArg], kubelet: a[kubeletArg]}
	for _, name := range []string{metricsArg, kubeletArg} {
		path := a[name]
		if path == "" {
			continue
		}
		// A path on the guest, for the driver; "$" is systemd's.
		err = errors.Join(err, checkPath(name, path))
		if strings.Contains(path, "$") {
			err = errors.Join(err, fmt.Errorf("--%s has a $", name))
		}
	}
	return c, errors.Join(err, checkPath("nodes", c.nodes), checkPath("install-dir", c.install))
}

type nodeConfig struct {
	socket            string
	cluster           csirecord.ID
	worker            string
	host              netip.AddrPort // of the one API; not valid if there are several
	apis              []hostAPI      // several, one for each volume
	distinctServerCAs bool
	credentials       string
	state             string
	kubelet           string // kubelet's root directory
	metrics           string // empty: none
}

// address is the host's, whose exports are mounted.
func (c nodeConfig) address() netip.Addr {
	if len(c.apis) != 0 {
		return c.apis[0].addr.Addr()
	}
	return c.host.Addr()
}

// hosts names the APIs for the log.
func (c nodeConfig) hosts() string {
	if len(c.apis) == 0 {
		return c.host.String()
	}
	var list []string
	for _, x := range c.apis {
		list = append(list, x.addr.String())
	}
	return strings.Join(list, ",")
}

// parseHosts sets the one API or the several.
func (c *nodeConfig) parseHosts(one, several string) (err error) {
	switch {
	case (one == "") == (several == ""):
		return fmt.Errorf("exactly one of --%s and --%s is needed", hostArg, hostsArg)
	case several != "":
		c.apis, err = parseAPIs(several)
	default:
		c.host, err = parseHost(one)
	}
	return err
}

func parseNode(args []string) (c nodeConfig, err error) {
	a, err := parseArgs(args, "endpoint", "cluster", "worker", hostArg, hostsArg, distinctArg, "credentials", "state", metricsArg, kubeletArg)
	if err != nil {
		return c, err
	}
	c = nodeConfig{worker: a["worker"], credentials: a["credentials"], state: a["state"], metrics: a[metricsArg], kubelet: cmp.Or(a[kubeletArg], defaultKubelet)}
	if c.socket, err = parseEndpoint(a["endpoint"]); err != nil {
		return c, err
	}
	if err := c.cluster.UnmarshalText([]byte(a["cluster"])); err != nil || !c.cluster.Valid() {
		return c, errors.New("--cluster is no UUID in lower case")
	}
	if !workerName.MatchString(c.worker) {
		return c, errors.New("--worker is no worker's name")
	}
	if err := c.parseHosts(a[hostArg], a[hostsArg]); err != nil {
		return c, err
	}
	if v, ok := a[distinctArg]; ok {
		if v != "true" || len(c.apis) < 2 {
			return c, fmt.Errorf("--%s requires true and at least two host APIs", distinctArg)
		}
		c.distinctServerCAs = true
	}
	if err := errors.Join(checkPath("credentials", c.credentials), checkPath("state", c.state), checkPath(kubeletArg, c.kubelet)); err != nil {
		return c, err
	}
	trees := []string{c.credentials, c.state}
	if c.metrics != "" {
		if err := checkPath(metricsArg, c.metrics); err != nil {
			return c, err
		}
		trees = append(trees, c.metrics)
	}
	for i, x := range trees {
		for _, y := range slices.Concat(trees[i+1:], []string{filepath.Dir(c.socket), c.kubelet}) { // the socket is in kubelet's directory
			if strings.HasPrefix(x+"/", y+"/") || strings.HasPrefix(y+"/", x+"/") {
				return c, fmt.Errorf("the directories %s and %s overlap", x, y)
			}
		}
	}
	return c, nil
}

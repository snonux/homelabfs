//go:build linux

package csicommand

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"time"
)

const (
	filterTable    = "homelabfs_csi"
	filterPriority = -300
	nftBinary      = "/usr/sbin/nft"
	nftTime        = 10 * time.Second
	nftOutput      = 8 << 20 // a node with many services has thousands of chains
)

// object is one JSON object as encoding/json decodes it, so numbers are float64.
type object = map[string]any

// link is one address of one interface.
type link struct {
	name   string
	prefix netip.Prefix // the address itself with the length of its network
}

// filterCheck asks whether the guest's own rules keep pods off the host-only
// network. It only reads: nothing here installs or repairs a rule.
type filterCheck struct {
	host  netip.Addr
	links func() ([]link, error)
	nft   func(ctx context.Context, args ...string) ([]byte, error)
	ports func() ([]byte, error) // ip_unprivileged_port_start
}

// guestFilter is the check for the network of this host.
func guestFilter(host netip.Addr) func(context.Context) error {
	return filterCheck{host: host, links: hostLinks, nft: runNFT, ports: portStart}.check
}

// portStart reads the first port that every user can bind, in the network namespace
// of the calling thread. That is the guest's: the mount library starts nowhere else.
func portStart() ([]byte, error) {
	return os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
}

// reservedPorts refuses if a user other than root can bind a port that the rules
// and the host take for root's.
func (f filterCheck) reservedPorts() error {
	raw, err := f.ports()
	if err != nil {
		return err
	}
	if first, err := strconv.Atoi(strings.TrimSpace(string(raw))); err != nil || first < 1024 {
		return fmt.Errorf("net.ipv4.ip_unprivileged_port_start is %q, not 1024 or more", raw)
	}
	return nil
}

// check passes only for exactly the specified table. Whatever it cannot read or
// does not know is an error, and then nothing is staged.
func (f filterCheck) check(ctx context.Context) error {
	if !f.host.Is4() {
		return errors.New("the rules are specified for an IPv4 host only")
	}
	if err := f.reservedPorts(); err != nil {
		return err
	}
	at, err := f.hostLink()
	if err != nil {
		return err
	}
	raw, err := f.nft(ctx, "-j", "list", "table", "inet", filterTable)
	if err != nil {
		return err
	}
	have, err := parseListing(raw)
	if err != nil {
		return fmt.Errorf("the listing of table %s: %w", filterTable, err)
	}
	if !reflect.DeepEqual(have, wantedTable(at, f.host)) {
		return fmt.Errorf("table %s is not the specified one for %s", filterTable, at.name)
	}
	if raw, err = f.nft(ctx, "-j", "list", "chains"); err != nil {
		return err
	}
	chains, err := parseListing(raw)
	if err != nil {
		return fmt.Errorf("the listing of the chains: %w", err)
	}
	return noEarlierChain(chains)
}

// hostLink finds the one interface on whose network the host is.
func (f filterCheck) hostLink() (link, error) {
	links, err := f.links()
	if err != nil {
		return link{}, err
	}
	var found []link
	for _, l := range links {
		if l.prefix.Contains(f.host) && l.prefix.Addr() != f.host {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		return link{}, errors.New("no single interface is on the host's network")
	}
	return found[0], nil
}

// parseListing gives the objects nft lists, without what differs between two
// loads of the same rules: the version, the handles and the counters' values.
func parseListing(raw []byte) ([]object, error) {
	var listing struct {
		Nftables []object `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return nil, errors.New("not the JSON of nft")
	}
	if len(listing.Nftables) == 0 || listing.Nftables[0]["metainfo"] == nil {
		return nil, errors.New("it does not start with nft's version")
	}
	list := listing.Nftables[1:]
	for _, o := range list {
		for _, v := range o {
			body, ok := v.(object)
			if !ok {
				return nil, errors.New("an entry is not an object")
			}
			delete(body, "handle")
			statements, _ := body["expr"].([]any)
			for _, s := range statements {
				clearCounter(s)
			}
		}
	}
	return list, nil
}

// clearCounter drops the values of a plain counter and leaves any other alone.
func clearCounter(statement any) {
	s, _ := statement.(object)
	c, _ := s["counter"].(object)
	_, packets := c["packets"]
	_, octets := c["bytes"]
	if len(c) == 2 && packets && octets {
		s["counter"] = object{}
	}
}

// wantedTable is the table of docs/spec/CSI-deployment.md as nft lists it.
func wantedTable(at link, host netip.Addr) []object {
	network := at.prefix.Masked()
	chain := func(name, hook string) object {
		return object{"chain": object{"family": "inet", "table": filterTable, "name": name,
			"type": "filter", "hook": hook, "prio": float64(filterPriority), "policy": "accept"}}
	}
	rule := func(chain string, expr ...any) object {
		return object{"rule": object{"family": "inet", "table": filterTable, "chain": chain, "expr": expr}}
	}
	match := func(op string, left object, right any) object {
		return object{"match": object{"op": op, "left": left, "right": right}}
	}
	meta := func(key string) object { return match("==", object{"meta": object{"key": key}}, at.name) }
	field := func(protocol, name string) object {
		return object{"payload": object{"protocol": protocol, "field": name}}
	}
	counter, drop, accept := object{"counter": object{}}, object{"drop": nil}, object{"accept": nil}
	return []object{
		{"table": object{"family": "inet", "name": filterTable}},
		chain("forw", "forward"), chain("in", "input"), chain("out", "output"), chain("post", "postrouting"),
		rule("forw", match("==", field("ip", "daddr"),
			object{"prefix": object{"addr": network.Addr().String(), "len": float64(network.Bits())}}), counter, drop),
		rule("forw", meta("oifname"), counter, drop),
		rule("in", meta("iifname"),
			match("in", object{"ct": object{"key": "state"}}, []any{"established", "related"}), accept),
		rule("in", meta("iifname"), counter, drop),
		rule("out", meta("oifname"), match("==", field("ip", "daddr"), host.String()),
			match("==", field("tcp", "sport"), object{"range": []any{1.0, 1023.0}}), accept),
		rule("out", meta("oifname"), counter, drop),
		rule("post", meta("oifname"), match("==", field("ip", "saddr"), at.prefix.Addr().String()), match("==", field("ip", "daddr"), host.String()),
			match("==", field("tcp", "sport"), object{"range": []any{1.0, 1023.0}}), accept),
		rule("post", meta("oifname"), counter, drop),
	}
}

// noEarlierChain refuses a chain that sees, and so can change, a packet before
// the specified ones do.
func noEarlierChain(list []object) error {
	for _, o := range list {
		c, _ := o["chain"].(object)
		switch c["hook"] {
		case "forward", "input", "output", "postrouting":
			if p, ok := c["prio"].(float64); !ok || p < filterPriority {
				return fmt.Errorf("a chain of another table comes before those of %s", filterTable)
			}
		}
	}
	return nil
}

// hostLinks lists the addresses of this guest's interfaces.
func hostLinks() ([]link, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var links []link
	for _, i := range interfaces {
		addrs, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				return nil, fmt.Errorf("an address of %s: %w", i.Name, err)
			}
			links = append(links, link{i.Name, p})
		}
	}
	return links, nil
}

// limited keeps up to max bytes and fails the command that writes more.
type limited struct {
	bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if l.Len()+len(p) > l.max {
		return 0, errors.New("too much output")
	}
	return l.Buffer.Write(p)
}

// runNFT runs the guest's own nft, by its full path and with a fixed environment.
func runNFT(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, nftTime)
	defer cancel()
	out := &limited{max: nftOutput}
	cmd := exec.CommandContext(ctx, nftBinary, args...)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.WaitDelay = []string{"LC_ALL=C"}, "/", out, time.Second
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("nft: %w", err)
	}
	return out.Bytes(), nil
}

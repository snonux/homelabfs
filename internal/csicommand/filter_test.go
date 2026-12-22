//go:build linux

package csicommand

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// goodChains is what nft lists beside the table: the chains of iptables-nft.
const goodChains = `{"nftables": [{"metainfo": {"version": "1.0.9"}},
 {"chain": {"family": "ip", "table": "filter", "name": "FORWARD", "handle": 1, "type": "filter", "hook": "forward", "prio": 0, "policy": "accept"}},
 {"chain": {"family": "ip", "table": "raw", "name": "OUTPUT", "handle": 1, "type": "filter", "hook": "output", "prio": -300, "policy": "accept"}},
 {"chain": {"family": "ip", "table": "nat", "name": "PREROUTING", "handle": 1, "type": "nat", "hook": "prerouting", "prio": -400, "policy": "accept"}},
 {"chain": {"family": "ip", "table": "nat", "name": "POSTROUTING", "handle": 2, "type": "nat", "hook": "postrouting", "prio": 100, "policy": "accept"}},
 {"chain": {"family": "ip", "table": "filter", "name": "KUBE-FORWARD", "handle": 2}}]}`

// testFilter is the check for the host 10.9.0.1 with fixed answers.
func testFilter(t *testing.T, table, chains string) filterCheck {
	t.Helper()
	return filterCheck{
		host: netip.MustParseAddr("10.9.0.1"),
		links: func() ([]link, error) {
			return []link{{"lo", netip.MustParsePrefix("127.0.0.1/8")}, {"eth0", netip.MustParsePrefix("192.0.2.7/24")}, {"hostonly0", netip.MustParsePrefix("10.9.0.2/24")}}, nil
		},
		ports: func() ([]byte, error) { return []byte("1024\n"), nil },
		nft: func(_ context.Context, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "-j list table inet homelabfs_csi":
				return []byte(table), nil
			case "-j list chains":
				return []byte(chains), nil
			}
			t.Errorf("nft %q", args)
			return nil, errors.New("not a listing")
		},
	}
}

func goodTable(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/guest-filter.json")
	must(t, err)
	return string(raw)
}

func TestGuestFilter(t *testing.T) {
	table := goodTable(t)
	must(t, testFilter(t, table, goodChains).check(t.Context()))
	for name, x := range map[string]struct{ old, new string }{
		"dormant":                 {`"name": "homelabfs_csi", "handle": 1}`, `"name": "homelabfs_csi", "handle": 1, "flags": "dormant"}`},
		"another network":         {"10.9.0.0", "10.8.0.0"},
		"a smaller network":       {`"len": 24`, `"len": 25`},
		"another interface":       {`"oifname"}}, "right": "hostonly0"`, `"oifname"}}, "right": "eth0"`},
		"another host":            {`"right": "10.9.0.1"`, `"right": "10.9.0.3"`},
		"any source port":         {`[1, 1023]`, `[1, 65535]`},
		"any source address":      {`{"match": {"op": "==", "left": {"payload": {"protocol": "ip", "field": "saddr"}}, "right": "10.9.0.2"}}, `, ``},
		"another source address":  {`"right": "10.9.0.2"`, `"right": "10.1.0.1"`},
		"no post chain's drop":    {`"chain": "post", "handle": 12`, `"chain": "out", "handle": 12`},
		"post after translation":  {`"hook": "postrouting", "prio": -300`, `"hook": "postrouting", "prio": 200`},
		"accept for drop":         {`{"drop": null}`, `{"accept": null}`},
		"later than others":       {`"hook": "forward", "prio": -300`, `"hook": "forward", "prio": 0`},
		"another hook":            {`"hook": "forward"`, `"hook": "input"`},
		"no counter":              {`{"counter": {"packets": 12, "bytes": 720}}, `, ``},
		"a rule before":           {`{"rule": {"family": "inet", "table": "homelabfs_csi", "chain": "forw", "handle": 4`, `{"rule": {"family": "inet", "table": "homelabfs_csi", "chain": "forw", "handle": 2, "expr": [{"accept": null}]}}, {"rule": {"family": "inet", "table": "homelabfs_csi", "chain": "forw", "handle": 4`},
		"a set beside":            {`{"rule"`, `{"set": {"name": "x"}}, {"rule"`},
		"negated":                 {`"op": "=="`, `"op": "!="`},
		"not JSON":                {`{"nftables"`, `nftables`},
		"text behind":             {"]}}]}\n", "]}}]}{}"},
		"nothing":                 {table, ""},
		"an empty listing":        {table, `{"nftables": []}`},
		"another chain's drop":    {`"chain": "forw", "handle": 5`, `"chain": "in", "handle": 5`},
		"counter with a surprise": {`"packets": 12`, `"name": "x", "packets": 12`},
	} {
		bad := strings.Replace(table, x.old, x.new, 1)
		if bad == table {
			t.Fatalf("%s: nothing replaced", name)
		}
		if err := testFilter(t, bad, goodChains).check(t.Context()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGuestFilterOtherChains(t *testing.T) {
	table := goodTable(t)
	for name, x := range map[string]struct{ old, new string }{
		"an earlier forward chain": {`"hook": "forward", "prio": 0`, `"hook": "forward", "prio": -301`},
		"an earlier output chain":  {`"hook": "output", "prio": -300`, `"hook": "output", "prio": -400`},
		"an earlier post chain":    {`"hook": "postrouting", "prio": 100`, `"hook": "postrouting", "prio": -301`},
		"no priority":              {`"hook": "forward", "prio": 0`, `"hook": "forward"`},
		"not JSON":                 {goodChains, "x"},
		"no list":                  {goodChains, "{}"},
	} {
		err := testFilter(t, table, strings.Replace(goodChains, x.old, x.new, 1)).check(t.Context())
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGuestFilterFails(t *testing.T) {
	f := testFilter(t, goodTable(t), goodChains)
	f.host = netip.MustParseAddr("10.7.0.1")
	wantError(t, f.check(t.Context()), "no single interface")
	f = testFilter(t, goodTable(t), goodChains)
	f.links = func() ([]link, error) {
		return []link{{"a", netip.MustParsePrefix("10.9.0.2/24")}, {"b", netip.MustParsePrefix("10.9.0.3/16")}}, nil
	}
	wantError(t, f.check(t.Context()), "no single interface")
	f.links = func() ([]link, error) { return []link{{"a", netip.MustParsePrefix("10.9.0.1/24")}}, nil }
	wantError(t, f.check(t.Context()), "no single interface") // the host's address is this guest's own
	f.links = func() ([]link, error) { return nil, errors.New("no links") }
	wantError(t, f.check(t.Context()), "no links")
	f = testFilter(t, goodTable(t), goodChains)
	f.host = netip.MustParseAddr("fd00::1")
	wantError(t, f.check(t.Context()), "IPv4")
	f = testFilter(t, goodTable(t), goodChains)
	f.nft = func(context.Context, ...string) ([]byte, error) { return nil, errors.New("nft: exit status 1") }
	wantError(t, f.check(t.Context()), "exit status 1")
	for _, start := range []string{"1023\n", "0\n", "", "x"} {
		f = testFilter(t, goodTable(t), goodChains)
		f.ports = func() ([]byte, error) { return []byte(start), nil }
		wantError(t, f.check(t.Context()), "ip_unprivileged_port_start")
	}
	f.ports = func() ([]byte, error) { return nil, errors.New("no such number") }
	wantError(t, f.check(t.Context()), "no such number")
}

// specifiedRules is the document's text for a guest on 10.9.0.0/24.
func specifiedRules(t *testing.T, name, guest string) string {
	t.Helper()
	raw, err := os.ReadFile("../../docs/spec/CSI-deployment.md")
	must(t, err)
	_, rest, ok := strings.Cut(string(raw), "```text guest-filter\n")
	block, _, closed := strings.Cut(rest, "```")
	if !ok || !closed {
		t.Fatal("no block with the rules")
	}
	return strings.NewReplacer("INTERFACE", name, "NETWORK", "10.9.0.0/24", "HOST", "10.9.0.1", "GUEST", guest).Replace(block)
}

// The specification's rules, loaded by the real nft into a network namespace of
// their own, are what the check accepts.
func TestGuestFilterSpecification(t *testing.T) {
	nft, err := exec.LookPath("nft")
	if err != nil || os.Geteuid() != 0 {
		t.Skip("THE SPECIFIED RULES WERE NOT LOADED: it needs root and nft")
	}
	rules := filepath.Join(t.TempDir(), "rules")
	must(t, os.WriteFile(rules, []byte(specifiedRules(t, "hostonly0", "10.9.0.2")), 0o600))
	inside := func(list string) string {
		out, err := exec.Command("unshare", "--net", "sh", "-c", `"$0" -f "$1" && "$0" -j list `+list, nft, rules).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	must(t, testFilter(t, inside("table inet homelabfs_csi"), inside("chains")).check(t.Context()))
}

// The check with this machine's own nft and interfaces, which have no such rules.
func TestGuestFilterHere(t *testing.T) {
	if err := guestFilter(netip.MustParseAddr("10.9.0.1"))(t.Context()); err == nil {
		t.Fatal("this machine passed")
	}
	links, err := hostLinks()
	if err != nil || len(links) == 0 {
		t.Fatal(links, err)
	}
	if _, err := runNFT(t.Context(), "-j", "list", "table", "inet", "homelabfs_csi_none"); err == nil {
		t.Fatal("a table that is not there was listed")
	}
}

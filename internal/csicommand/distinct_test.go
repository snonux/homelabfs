//go:build linux

package csicommand

import (
	"crypto"
	"crypto/x509"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// Synthetic public identities let the policy run without credential files.
type testCAIdentity string

func (id testCAIdentity) Equal(other crypto.PublicKey) bool {
	x, ok := other.(testCAIdentity)
	return ok && id == x
}

func TestDistinctServerCAs(t *testing.T) {
	var calls int
	client := func(csihostapi.ClientConfig) (*csihostapi.Client, error) {
		calls++
		return &csihostapi.Client{}, nil
	}
	makeConfig := func(id testCAIdentity, version byte) csihostapi.ClientConfig {
		return csihostapi.ClientConfig{ServerCA: &x509.Certificate{IsCA: true, Raw: []byte{version}, PublicKey: id}}
	}
	first, other, renewed := makeConfig("a", 1), makeConfig("b", 2), makeConfig("a", 3)
	c := nodeConfig{distinctServerCAs: true}
	open := c.checkedClient(client)
	for _, cfg := range []csihostapi.ClientConfig{first, other} {
		_, err := open(cfg)
		must(t, err)
	}
	for _, cfg := range []csihostapi.ClientConfig{first, renewed, {}, {ServerCA: &x509.Certificate{IsCA: true}}} {
		if h, err := open(cfg); err == nil || h != nil {
			t.Fatal("accepted duplicate or unknown identity")
		}
	}
	if calls != 2 {
		t.Fatalf("%d clients", calls)
	}
	// A fresh start has its own set. The default allows reuse.
	_, err := c.checkedClient(client)(renewed)
	must(t, err)
	open = nodeConfig{}.checkedClient(client)
	for _, cfg := range []csihostapi.ClientConfig{first, renewed} {
		_, err = open(cfg)
		must(t, err)
	}
}

func TestDistinctServerCAArguments(t *testing.T) {
	const field = `, "distinct_server_cas": true`
	const flag = "--distinct-server-cas=true"
	nodes, err := loadNodes(file(t, strings.Replace(severalNodes, several, several+field, 1)))
	must(t, err)
	argv := nodeArgv("NAME", nodes.Cluster, nodes.Nodes[0], "", "")[2:]
	c, err := parseNode(argv)
	must(t, err)
	if !c.distinctServerCAs || !slices.Contains(argv, flag) {
		t.Fatal("setting lost between launcher and node")
	}
	one := nodeArgv("NAME", nodes.Cluster, nodes.Nodes[1], "", "")[2:]
	c, err = parseNode(one)
	must(t, err)
	if c.distinctServerCAs {
		t.Fatal("setting leaked into another worker")
	}
	for _, bad := range [][]string{
		append(slices.Clone(one), flag),
		append(slices.Clone(argv), flag),
		strings.Fields(strings.Replace(strings.Join(argv, " "), flag, "--distinct-server-cas=false", 1)),
	} {
		if _, err := parseNode(bad); err == nil {
			t.Fatal("accepted bad arguments", bad)
		}
	}
	_, err = loadNodes(file(t, strings.Replace(goodNodes, oneLine, oneLine+field, 1)))
	wantError(t, err, "distinct_server_cas")
}

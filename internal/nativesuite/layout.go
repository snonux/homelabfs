// Package nativesuite is the tool behind the native suite on the three lab
// guests (task 205, docs/lab/Native-suite.md): it prepares three
// replication-serve daemons and three etcd members, starts and faults them,
// records what they say, and judges the record. It is part of no daemon.
//
// What it can show today are parts of the matrix rows, never a row: main has no
// client I/O through the core (task 9d5) and no takeover (ad5). judge.go keeps
// both apart, so a row gets its client evidence later without a rewrite.
package nativesuite

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Nodes is the number of guests: node 0 is A, node 1 is B, node 2 is C.
const Nodes = 3

// Services is the folder of the processes that outlive a part: etcd and echo.
const Services = "services"

// Node is one guest. Its daemon has the Replication address, everything else
// the Main one, so that a partition of the daemons cuts neither etcd nor ssh.
type Node struct {
	ID          string `json:"id"`
	Main        string `json:"main"`
	Replication string `json:"replication"`
}

// Topology is one run: its nodes, ports and identities. It holds no secret.
type Topology struct {
	Run           string      `json:"run"`
	Nodes         [Nodes]Node `json:"nodes"`
	Port          int         `json:"port"`
	EtcdClient    int         `json:"etcd_client"`
	EtcdPeer      int         `json:"etcd_peer"`
	Echo          int         `json:"echo"`
	Cluster       string      `json:"cluster"`
	Volume        string      `json:"volume"`
	Generation    string      `json:"generation"`
	Configuration string      `json:"configuration"`
	Registry      string      `json:"registry"`
	Recovery      string      `json:"recovery_generation"`
	Closure       string      `json:"closure"`
	SecurityLog   bool        `json:"security_log,omitempty"` // the daemons say whom they refused
}

// Guest is a Topology seen from one node, with the run's directory there.
type Guest struct {
	Topology
	Self int
	Root string
	// Interface, if set, is what the daemons that Prepare configures keep their replication to.
	Interface string
}

// OpenGuest reads ROOT/conf/topology.json and ROOT/conf/self.
func OpenGuest(root string) (Guest, error) {
	g := Guest{Root: root}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return g, fmt.Errorf("the run's directory must be a clean absolute path: %q", root)
	}
	if err := readJSON(filepath.Join(root, "conf", "topology.json"), &g.Topology); err != nil {
		return g, err
	}
	raw, err := os.ReadFile(filepath.Join(root, "conf", "self"))
	if err != nil {
		return g, err
	}
	if _, err := fmt.Sscanf(string(raw), "%d", &g.Self); err != nil || g.Self < 0 || g.Self >= Nodes {
		return g, fmt.Errorf("conf/self names no node: %q", raw)
	}
	return g, nil
}

func (g Guest) conf(name string) string      { return filepath.Join(g.Root, "conf", name) }
func (g Guest) bin(name string) string       { return filepath.Join(g.Root, "bin", name) }
func (g Guest) partDir(part string) string   { return filepath.Join(g.Root, "parts", part) }
func (g Guest) state(part string) string     { return filepath.Join(g.Root, "state", part) }
func (g Guest) control(part string) string   { return filepath.Join(g.state(part), "control") }
func (g Guest) config(part string) string    { return filepath.Join(g.state(part), "config.json") }
func (g Guest) authority(part string) string { return filepath.Join(g.state(part), "authority") }
func (g Guest) journals(part string) string  { return filepath.Join(g.control(part), "normal-journal") }
func (g Guest) admin(part string) string {
	return filepath.Join(g.control(part), "replication-admin.sock")
}
func (g Guest) supervisor(name string) string { return filepath.Join(g.Root, "run", name+".sock") }

func (t Topology) uuid(text string) record.UUID {
	id, err := fsapi.ParseUUID(text)
	if err != nil {
		panic(fmt.Sprintf("topology: %v", err)) // Check passed
	}
	return id
}

// Check refuses a topology whose identities do not parse.
func (t Topology) Check() error {
	ids := []string{t.Cluster, t.Volume, t.Generation, t.Configuration, t.Registry, t.Recovery, t.Closure}
	for _, n := range t.Nodes {
		ids = append(ids, n.ID)
	}
	for _, id := range ids {
		if u, err := fsapi.ParseUUID(id); err != nil || !u.Valid() {
			return fmt.Errorf("topology: identity %q", id)
		}
	}
	return nil
}

// Stream is node's origin stream with that journal.
func (t Topology) Stream(node int, journal record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: t.uuid(t.Cluster), Volume: t.uuid(t.Volume), Generation: t.uuid(t.Generation), Configuration: t.uuid(t.Configuration),
		Epoch: 1, Origin: t.uuid(t.Nodes[node].ID), Journal: journal}
}

// nodeOf is the number of the node with that ID, or -1.
func (t Topology) nodeOf(id string) int {
	for n, v := range t.Nodes {
		if v.ID == id {
			return n
		}
	}
	return -1
}

// derived is a version 4 shaped UUID that depends on its words alone.
func derived(words ...any) record.UUID {
	h := sha256.Sum256(fmt.Append(nil, words...))
	var id record.UUID
	copy(id[:], h[:])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return id
}

func readJSON(name string, v any) error {
	raw, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func writeJSON(name string, v any) error {
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(name, append(raw, '\n'), 0o600)
}

// appendLine adds one JSON line with one write, so that lines of several
// processes do not mix.
func appendLine(name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	return errors.Join(err, f.Close())
}

// readLines reads a file of JSON lines. A torn last line, as a killed writer
// leaves it, is dropped; a missing file has no lines. For a damaged line in between
// it gives an error, beside all the good ones.
func readLines[T any](name string) ([]T, error) {
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []T
	var errs []error
	n := 0
	for line := range bytes.Lines(raw) {
		n++
		if line[len(line)-1] != '\n' {
			break
		}
		var v T
		if err := json.Unmarshal(line, &v); err != nil {
			errs = append(errs, fmt.Errorf("%s: line %d: %w", filepath.Base(name), n, err))
			continue
		}
		out = append(out, v)
	}
	return out, errors.Join(errs...)
}

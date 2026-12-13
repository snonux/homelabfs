package simtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Record kinds. REFUSED is the transport observation of a dialer whose
// connection the acceptor closed (Versioning G7 rule 4), not a fifth outcome.
const (
	KindUnsupported = "UNSUPPORTED_VERSION"
	KindForeign     = "FOREIGN"
	KindCorrupt     = "CORRUPT"
	KindRefused     = "REFUSED"
)

// Record is one refusal a node made. A disk record names Surface, Path and
// the found version; a handshake record names Peer, Family and (except for
// REFUSED) the found version.
type Record struct {
	Node    string
	Kind    string
	Surface string
	Path    string
	Peer    string
	Family  compat.Family
	Major   uint16
	Minor   uint16
	Detail  string
}

// Unit is one recovery unit: its family, the nodes it is placed on and every
// node whose reader can touch it (the reader inventory).
type Unit struct {
	Name    string
	Family  compat.Family
	Volume  fsapi.UUID
	Placed  []string
	Readers []string
}

// Node is one simulated node. Its pool is a real directory; its installed
// capability set and the durable bars live in the world registry, outside
// every pool.
type Node struct {
	Name    string
	ID      fsapi.UUID
	Pool    string
	Caps    inventory.Capabilities
	Records []Record

	incarnation fsapi.UUID
	open        map[string]bool // units open on this node
}

// Session is one negotiated transport session.
type Session struct {
	Dialer, Acceptor string
	Family           compat.Family
	UUID             fsapi.UUID
	Streams          []string // units with an admitted stream
}

// registry is the durable world state outside the pools: installed binaries
// and durable bars. It is replaced by write-temp-then-rename.
type registry struct {
	Caps   map[string]inventory.Capabilities `json:"caps"`
	Barred map[string][]string               `json:"barred"` // unit -> nodes
}

// World is the M03 simulation.
type World struct {
	Cluster  fsapi.UUID
	Dir      string
	Nodes    map[string]*Node
	Units    map[string]*Unit
	Sessions []*Session

	reg     registry
	counter byte
}

// ErrClosed reports a unit or stream that may not open.
var ErrClosed = errors.New("m03: unit closed")

// NewWorld creates the registry below dir; nodes and units are added next.
func NewWorld(dir string) *World {
	return &World{Cluster: NewIdentity(0xc0).Cluster, Dir: dir, Nodes: map[string]*Node{}, Units: map[string]*Unit{},
		reg: registry{Caps: map[string]inventory.Capabilities{}, Barred: map[string][]string{}}}
}

func (w *World) uuid() fsapi.UUID {
	w.counter++
	return NewIdentity(w.counter).Root
}

// AddNode creates a node with an empty pool and installs caps durably.
func (w *World) AddNode(name string, caps inventory.Capabilities) (*Node, error) {
	n := &Node{Name: name, ID: w.uuid(), Pool: filepath.Join(w.Dir, "pools", name), incarnation: w.uuid(), open: map[string]bool{}}
	if err := os.MkdirAll(n.Pool, 0o700); err != nil {
		return nil, err
	}
	w.Nodes[name] = n
	w.reg.Caps[name] = caps
	n.Caps = caps
	return n, w.saveRegistry(nil)
}

// AddUnit writes the unit's store on every placed node with the given writer.
func (w *World) AddUnit(u *Unit, g Goldens, write func(dir string, id Identity, g Goldens) error) error {
	u.Volume = w.uuid()
	w.Units[u.Name] = u
	for _, name := range u.Placed {
		if err := write(w.UnitDir(name, u.Name), w.identity(name, u), g); err != nil {
			return err
		}
	}
	return nil
}

func (w *World) identity(node string, u *Unit) Identity {
	return Identity{Cluster: w.Cluster, Node: w.Nodes[node].ID, Volume: u.Volume, Root: NewIdentity(byte(u.Volume[0])).Root}
}

// UnitDir is the store root of unit on node.
func (w *World) UnitDir(node, unit string) string { return filepath.Join(w.Nodes[node].Pool, unit) }

// saveRegistry persists the registry. crashBeforeRename models a crash after
// the temporary file is written and before it replaces the old registry.
func (w *World) saveRegistry(crashBeforeRename *bool) error {
	raw, err := json.Marshal(w.reg)
	if err != nil {
		return err
	}
	tmp := filepath.Join(w.Dir, "registry.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if crashBeforeRename != nil && *crashBeforeRename {
		return nil
	}
	return os.Rename(tmp, filepath.Join(w.Dir, "registry.json"))
}

// Install replaces node's binary capability set. It upgrades no unit and
// publishes nothing: open units and sessions are untouched.
func (w *World) Install(node string, caps inventory.Capabilities) error {
	w.reg.Caps[node] = caps
	return w.saveRegistry(nil)
}

// Installed returns node's durably installed capability set, which a
// restart runs.
func (w *World) Installed(node string) inventory.Capabilities { return w.reg.Caps[node] }

// Upgrade installs caps on node and restarts it on the new binary.
func (w *World) Upgrade(node string, caps inventory.Capabilities) error {
	if err := w.Install(node, caps); err != nil {
		return err
	}
	w.Restart(node)
	return nil
}

// Bar durably bars node from unit. With crash set, the process dies before
// the registry rename, so the bar never happened.
func (w *World) Bar(unit, node string, crash bool) error {
	prev := slices.Clone(w.reg.Barred[unit])
	w.reg.Barred[unit] = append(w.reg.Barred[unit], node)
	if err := w.saveRegistry(&crash); err != nil {
		return err
	}
	if crash {
		w.reg.Barred[unit] = prev
		return w.Crash()
	}
	return nil
}

func (w *World) barred(unit, node string) bool { return slices.Contains(w.reg.Barred[unit], node) }

// Crash drops every in-memory state (sessions, open units, records) and
// restarts every node from its pool and the durable registry.
func (w *World) Crash() error {
	raw, err := os.ReadFile(filepath.Join(w.Dir, "registry.json"))
	if err != nil {
		return err
	}
	var reg registry
	if err := json.Unmarshal(raw, &reg); err != nil {
		return err
	}
	w.reg, w.Sessions = reg, nil
	for name, n := range w.Nodes {
		n.Caps, n.Records, n.open, n.incarnation = reg.Caps[name], nil, map[string]bool{}, w.uuid()
	}
	return nil
}

// CrashTwin returns a copy of the world as it restarts after a crash of
// every node at this instant: same pools and units, the registry read back
// from disk, and no session, open unit or record. The receiver is unchanged.
func (w *World) CrashTwin() (*World, error) {
	t := &World{Cluster: w.Cluster, Dir: w.Dir, Nodes: map[string]*Node{}, Units: w.Units, counter: w.counter + 100}
	for name, n := range w.Nodes {
		t.Nodes[name] = &Node{Name: name, ID: n.ID, Pool: n.Pool, open: map[string]bool{}}
	}
	if err := t.Crash(); err != nil {
		return nil, err
	}
	return t, nil
}

// Restart restarts one node: a new incarnation running the installed binary.
// Its sessions end and its units close.
func (w *World) Restart(node string) {
	n := w.Nodes[node]
	n.Caps, n.open, n.incarnation = w.reg.Caps[node], map[string]bool{}, w.uuid()
	w.Sessions = slices.DeleteFunc(w.Sessions, func(s *Session) bool { return s.Dialer == node || s.Acceptor == node })
}

// Classify runs the inventory of unit on node and records every refusal as
// made by that node. It reads only.
func (w *World) Classify(node, unit string) (inventory.Report, error) {
	n, u := w.Nodes[node], w.Units[unit]
	rep, err := inventory.Walk(os.DirFS(w.UnitDir(node, unit)), inventory.Reader{Caps: n.Caps, Cluster: w.Cluster, Node: n.ID, Volume: u.Volume})
	if err != nil {
		return rep, err
	}
	for _, f := range rep.Refusals() {
		n.Records = append(n.Records, Record{Node: node, Kind: inventory.OutcomeName(f.Outcome), Surface: f.Surface,
			Path: unit + "/" + f.Path, Family: f.Family, Major: f.Major, Minor: f.Minor, Detail: f.Detail})
	}
	return rep, nil
}

// capability is the inventory capability a family needs.
func capability(f compat.Family) inventory.Capabilities {
	return map[compat.Family]inventory.Capabilities{compat.FamilyLegacy: inventory.V1, compat.FamilyNormal: inventory.Normal3, compat.FamilyEmergency: inventory.E2}[f]
}

// OpenUnit opens unit on node; see CanOpen.
func (w *World) OpenUnit(node, unit string) error {
	if err := w.CanOpen(node, unit); err != nil {
		return err
	}
	w.Nodes[node].open[unit] = true
	return nil
}

// CanOpen allows unit on node only when node's own inventory accepts every
// marker, and every reader that can touch the unit reads its family or is
// durably barred (Versioning "Whole-unit upgrade").
func (w *World) CanOpen(node, unit string) error {
	u := w.Units[unit]
	if !slices.Contains(u.Placed, node) || w.barred(unit, node) {
		return fmt.Errorf("%w: %s is not placed on or is barred from %s", ErrClosed, node, unit)
	}
	rep, err := w.Classify(node, unit)
	if err != nil {
		return err
	}
	if !rep.Supported() {
		return fmt.Errorf("%w: %s inventory on %s refused %d markers", ErrClosed, unit, node, len(rep.Refusals()))
	}
	for _, r := range u.Readers {
		if !w.barred(unit, r) && !w.Nodes[r].Caps.Has(capability(u.Family)) {
			return fmt.Errorf("%w: reader %s cannot read %s and is not barred", ErrClosed, r, unit)
		}
	}
	return nil
}

// OpenStream admits a unit stream (OPEN_STREAM, READY) on the existing
// session between two nodes. The session family must equal the unit family,
// the unit must be open on both ends and neither end may be barred.
func (w *World) OpenStream(a, b, unit string) error {
	u := w.Units[unit]
	for _, s := range w.Sessions {
		pair := (s.Dialer == a && s.Acceptor == b) || (s.Dialer == b && s.Acceptor == a)
		if !pair || s.Family != u.Family {
			continue
		}
		if w.barred(unit, a) || w.barred(unit, b) || !w.Nodes[a].open[unit] || !w.Nodes[b].open[unit] {
			return fmt.Errorf("%w: no %s stream between %s and %s", ErrClosed, unit, a, b)
		}
		s.Streams = append(s.Streams, unit)
		return nil
	}
	return fmt.Errorf("%w: no family-%d session between %s and %s", ErrClosed, u.Family, a, b)
}

// SessionFamilyInvariant reports a session carrying a unit stream of another
// family: no node may hold one.
func (w *World) SessionFamilyInvariant() error {
	for _, s := range w.Sessions {
		for _, unit := range s.Streams {
			if w.Units[unit].Family != s.Family {
				return fmt.Errorf("session %s-%s family %d carries %s", s.Dialer, s.Acceptor, s.Family, unit)
			}
		}
	}
	return nil
}

func (w *World) identityOf(node string) cluster.Identity {
	n := w.Nodes[node]
	return cluster.Identity{Cluster: w.Cluster, Node: n.ID, Incarnation: n.incarnation}
}

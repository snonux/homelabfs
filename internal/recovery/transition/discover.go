package transition

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// D1 closure discovery (task SN24; Takeover.md, step list row D1: "reads
// only: transitive closure from manifests, joins, transactions, homes, pins
// and folded 7r3 evidence ... any unknown dependency is WAITING(discovery)").
// Discover is the pure part: the caller reads and verifies the facts, and
// builds the step's authority evidence from the members it returns.

// DependencyKind names the source of one closure fact.
type DependencyKind uint8

const (
	DependManifest    DependencyKind = iota + 1 // an installed authority or checkpoint manifest
	DependJoin                                  // a closure join or affinity manifest
	DependTransaction                           // a transaction bind or begin: coordinator and participants
	DependHome                                  // a foreign home or object lifetime
	DependPin                                   // a retention or recovery pin across volumes
)

// Dependency is one fact that ties Volumes into one closure. Known is false
// when the fact exists but could not be read or verified completely; its
// Volumes are then only the ones known so far (possibly none).
type Dependency struct {
	Kind    DependencyKind
	Volumes []record.UUID
	Known   bool
}

// Discovery is the verified input of D1 (and of D5, which repeats it under
// the reservation and the gates).
type Discovery struct {
	Seed         []record.UUID
	Dependencies []Dependency
}

// Discover returns the transitive closure of Seed as sorted Members. An
// unknown dependency that reaches the closure, or names no volume at all,
// holds the step as WAITING(discovery) with no members; so does an empty
// seed. An unknown dependency confined to other volumes does not hold.
func Discover(d Discovery) Outcome {
	waiting := Outcome{Hold: Waiting, Reason: "discovery"}
	if len(d.Seed) == 0 {
		return waiting
	}
	members := map[record.UUID]bool{}
	for _, v := range d.Seed {
		members[v] = true
	}
	touches := func(dep Dependency) bool {
		return slices.ContainsFunc(dep.Volumes, func(v record.UUID) bool { return members[v] })
	}
	for grew := true; grew; {
		grew = false
		for _, dep := range d.Dependencies {
			if !dep.Known || !touches(dep) {
				continue
			}
			for _, v := range dep.Volumes {
				grew = grew || !members[v]
				members[v] = true
			}
		}
	}
	for _, dep := range d.Dependencies {
		if !dep.Known && (len(dep.Volumes) == 0 || touches(dep)) {
			return waiting
		}
	}
	out := make([]record.UUID, 0, len(members))
	for v := range members {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return Outcome{Members: out}
}

// TransactionDependencies reads the closure facts of verified transaction
// phase payloads (normal3 kinds 40-53): a bind's or begin's coordinator and
// participants, an affinity manifest's members, and the foreign homes named
// by a prepare's reference ledgers and by a home ledger record. Other
// payloads state no cross-volume fact.
func TransactionDependencies(payloads []any) []Dependency {
	var out []Dependency
	add := func(kind DependencyKind, volumes ...record.UUID) {
		if len(volumes) > 1 {
			out = append(out, Dependency{Kind: kind, Volumes: volumes, Known: true})
		}
	}
	for _, payload := range payloads {
		switch p := payload.(type) {
		case record.TxnBind:
			add(DependTransaction, append([]record.UUID{p.Coordinator}, p.Participants...)...)
		case record.TxnBegin:
			add(DependTransaction, append([]record.UUID{p.Coordinator}, p.Participants...)...)
		case record.TxnAffinity:
			add(DependJoin, p.Members...)
		case record.TxnPrepared:
			for _, l := range p.Redo.Ledgers {
				volumes := []record.UUID{l.Object.Home}
				for _, r := range slices.Concat(l.Add, l.Remove) {
					if r.Parent.Home != l.Object.Home {
						volumes = append(volumes, r.Parent.Home)
					}
				}
				add(DependHome, volumes...)
			}
		case record.TxnHome:
			for _, e := range p.Edits {
				add(DependHome, e.Object.Home, e.Volume) // Volume is the foreign parent's home
			}
		}
	}
	return out
}

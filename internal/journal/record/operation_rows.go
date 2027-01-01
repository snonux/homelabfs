package record

import (
	"bytes"
	"slices"
)

// Operations is the set of the operations that took effect and may never come again.
//
// With rows (NormalAuthority.NamesObjects) it holds of each row only the highest one: a node gives its changes
// IDs with the same first ten bytes and a number that grows in the last six (normalnode/operation_ids.go), and it asks for
// one only when the one before it has an answer or is given up. So whoever has number n of a row
// takes no lower one for new, and the set grows with the launches of the nodes and not with the
// changes (docs/spec/Transactions/23-no-end-of-the-ledger.md). An ID of another making is a row by itself.
type Operations struct {
	rows bool
	all  map[UUID]bool         // without rows
	tops map[operationRow]UUID // with rows
}

type operationRow [10]byte

func rowOf(id UUID) operationRow { return operationRow(id[:10]) }

// NewOperations is an empty set.
func NewOperations(rows bool) *Operations {
	if rows {
		return &Operations{rows: true, tops: map[operationRow]UUID{}}
	}
	return &Operations{all: map[UUID]bool{}}
}

// Add enters id. With rows it enters all lower ones of its row too.
func (o *Operations) Add(id UUID) {
	if !o.rows {
		o.all[id] = true
	} else if top, ok := o.tops[rowOf(id)]; !ok || bytes.Compare(id[:], top[:]) > 0 {
		o.tops[rowOf(id)] = id
	}
}

// Has reports whether id may not come again.
func (o *Operations) Has(id UUID) bool {
	if !o.rows {
		return o.all[id]
	}
	top, ok := o.tops[rowOf(id)]
	return ok && bytes.Compare(id[:], top[:]) <= 0
}

// Rows is whether the set holds the highest of each row only.
func (o *Operations) Rows() bool { return o.rows }

// Len is the number of entries.
func (o *Operations) Len() int { return len(o.all) + len(o.tops) }

// List is the entries in ascending order: each operation, or the highest of each row. A set with these
// added is the same one.
func (o *Operations) List() []UUID {
	out := make([]UUID, 0, o.Len())
	for id := range o.all {
		out = append(out, id)
	}
	for _, id := range o.tops {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// HighestOfRows leaves of ids, which are in ascending order, the last of each row. That is what a start
// names under an authority with rows.
func HighestOfRows(ids []MixedIdentity) []MixedIdentity {
	out := ids[:0]
	for i, x := range ids {
		if i+1 == len(ids) || rowOf(ids[i+1].Operation) != rowOf(x.Operation) {
			out = append(out, x)
		}
	}
	return out
}

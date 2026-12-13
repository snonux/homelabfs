package normalpublic

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"sort"

	"git.buetow.org/homelabfs/internal/journal/record"
)

type sourcePosition struct {
	stream   record.OriginStream
	sequence uint64
}

// VerifyGraph checks exact complete source bytes and all public typed links. It
// returns the root's original binding and immutable result, independently owned.
// It proves neither contiguous durable prefixes nor external retention/barriers.
// A 1.1 graph that names normal3 transaction sources fails closed with
// ErrBlocked here; VerifyCrossGraph checks those through a Transactions verifier.
func VerifyGraph(g Graph, maxFrames int) (Binding, []byte, error) {
	v, err := verifyGraph(g, maxFrames)
	if err != nil {
		return Binding{}, nil, err
	}
	if len(v.txnRefs) != 0 {
		return Binding{}, nil, fmt.Errorf("%w: public transaction sources require a Transactions verifier", ErrBlocked)
	}
	return v.binding, v.result, nil
}

// VerifyCrossGraph is VerifyGraph for 1.0 and 1.1 graphs, including the
// normal3 transaction sources of cross-volume claims, which t must verify
// (until SN21 supplies VerifyTxnGraph). A nil t blocks transaction graphs.
func VerifyCrossGraph(ctx context.Context, g Graph, maxFrames int, t Transactions) (Binding, []byte, error) {
	v, err := verifyGraph(g, maxFrames)
	if err != nil {
		return Binding{}, nil, err
	}
	if err := v.verifyTxn(ctx, g, t); err != nil {
		return Binding{}, nil, err
	}
	return v.binding, v.result, nil
}

// verifiedGraph is the structural verification result of one graph.
type verifiedGraph struct {
	binding Binding
	result  []byte
	minor   uint16
	txnRefs []record.NormalRef
}

func (v verifiedGraph) verifyTxn(ctx context.Context, g Graph, t Transactions) error {
	if len(v.txnRefs) == 0 {
		return nil
	}
	if nilProvider(t) {
		return fmt.Errorf("%w: public transaction sources require a Transactions verifier", ErrBlocked)
	}
	return t.VerifyTxnSources(ctx, clone(v.binding), append([]byte(nil), v.result...), clone(v.txnRefs), clone(g.Txn.Frames))
}

func verifyGraph(g Graph, maxFrames int) (verifiedGraph, error) {
	minor, err := graphShape(g, maxFrames)
	if err != nil {
		return verifiedGraph{}, err
	}
	total := 0
	normalFrames, err := loadNormalFrames(g, &total)
	if err != nil {
		return verifiedGraph{}, err
	}
	frames, err := loadPublicFrames(g, minor, &total)
	if err != nil {
		return verifiedGraph{}, err
	}
	visited := make(map[Ref]uint8, len(frames))
	if err := walkGraph(g.Root, frames, visited); err != nil {
		return verifiedGraph{}, err
	}
	if len(visited) != len(frames) {
		return verifiedGraph{}, fmt.Errorf("public graph extraneous sources")
	}
	txn, err := verifyUniqueness(frames, normalFrames)
	if err != nil {
		return verifiedGraph{}, err
	}
	result := frames[g.Root].Result
	selection := frames[result.Selection].Selection
	choice := frames[selection.Choice].Choice
	v := verifiedGraph{binding: *frames[choice.Binding].Binding, result: append([]byte(nil), result.Bytes...), minor: minor}
	v.txnRefs, err = txnSources(g, v.binding, txn, &total)
	return v, err
}

// graphShape checks the bounds and returns the single public minor of all frames.
func graphShape(g Graph, maxFrames int) (uint16, error) {
	if maxFrames <= 0 || maxFrames > 4096 || len(g.Frames) == 0 || len(g.Frames) > maxFrames || !validRef(g.Root, ResultKind) {
		return 0, fmt.Errorf("public graph bounds/root")
	}
	count := len(g.NormalFrames) + len(g.Frames)
	if g.Txn != nil {
		count += len(g.Txn.Frames)
	}
	if count > maxFrames || (g.NormalRecovery == nil) != (len(g.NormalFrames) == 0) {
		return 0, fmt.Errorf("public normal source graph shape")
	}
	if len(g.Frames[0]) < 12 {
		return 0, fmt.Errorf("invalid public envelope")
	}
	minor := binary.BigEndian.Uint16(g.Frames[0][10:])
	if err := Negotiate(Major, minor); err != nil {
		return 0, err
	}
	if g.Txn != nil && minor != MinorCross {
		return 0, fmt.Errorf("public transaction sources require 1.1")
	}
	return minor, nil
}

func loadNormalFrames(g Graph, total *int) (map[record.NormalRef][]byte, error) {
	normalFrames := make(map[record.NormalRef][]byte, len(g.NormalFrames))
	for _, data := range g.NormalFrames {
		if len(data) > MaxFrame-*total {
			return nil, fmt.Errorf("public normal source byte bound")
		}
		*total += len(data)
		ref, err := record.NormalReference(data)
		if err != nil {
			return nil, err
		}
		if _, ok := normalFrames[ref]; ok {
			return nil, fmt.Errorf("public duplicate normal source")
		}
		normalFrames[ref] = data
	}
	if g.NormalRecovery != nil {
		if err := record.VerifyNormalGraph(*g.NormalRecovery, normalFrames); err != nil {
			return nil, err
		}
		if len(g.NormalRecovery.Graph) != len(normalFrames) {
			return nil, fmt.Errorf("public normal graph extraneous bytes")
		}
	}
	return normalFrames, nil
}

// loadPublicFrames decodes every frame at exactly minor, so a graph never mixes versions.
func loadPublicFrames(g Graph, minor uint16, total *int) (map[Ref]Frame, error) {
	frames := make(map[Ref]Frame, len(g.Frames))
	positions := make(map[sourcePosition]Ref, len(g.Frames))
	for _, data := range g.Frames {
		if len(data) > MaxFrame-*total {
			return nil, fmt.Errorf("public graph byte bound")
		}
		*total += len(data)
		ref, err := ReferenceMinor(data, minor)
		if err != nil {
			return nil, err
		}
		if _, exists := frames[ref]; exists {
			return nil, fmt.Errorf("public duplicate source")
		}
		position := sourcePosition{ref.Stream, ref.Sequence}
		if _, exists := positions[position]; exists {
			return nil, fmt.Errorf("public conflicting source position")
		}
		positions[position] = ref
		frame, err := DecodeMinor(data, minor)
		if err != nil {
			return nil, err
		}
		frames[ref] = frame
	}
	return frames, nil
}

// verifyUniqueness checks typed links and conflicting originals, and returns
// the transaction sources every binding names (whose bytes are opaque here).
func verifyUniqueness(frames map[Ref]Frame, normalFrames map[record.NormalRef][]byte) (map[record.NormalRef]struct{}, error) {
	operations := make(map[record.UUID]Ref)
	claims := make(map[string]Ref)
	slots := make(map[record.OrderedSlot]Ref)
	choices := make(map[Ref]Ref)
	results := make(map[Ref]Ref)
	selections := make(map[Ref]Ref)
	txn := make(map[record.NormalRef]struct{})
	for ref, frame := range frames {
		if err := verifyLinks(ref, frame, frames); err != nil {
			return nil, err
		}
		if frame.Binding != nil {
			if err := uniqueOriginal(ref, frame.Binding, operations, claims); err != nil {
				return nil, err
			}
			if err := bindingSources(frame.Binding, normalFrames, txn); err != nil {
				return nil, err
			}
		}
		if frame.Choice != nil {
			if _, ok := choices[frame.Choice.Binding]; ok {
				return nil, fmt.Errorf("public conflicting origin choices")
			}
			choices[frame.Choice.Binding] = ref
		}
		if frame.Result != nil {
			if _, ok := results[frame.Result.Selection]; ok {
				return nil, fmt.Errorf("public conflicting results")
			}
			results[frame.Result.Selection] = ref
		}
		if frame.Selection != nil {
			if _, ok := selections[frame.Selection.Choice]; ok {
				return nil, fmt.Errorf("public choice selected more than once")
			}
			selections[frame.Selection.Choice] = ref
			slot := frame.Selection.Slot
			if _, ok := slots[slot]; ok {
				return nil, fmt.Errorf("public conflicting ordered selection")
			}
			slots[slot] = ref
		}
	}
	return txn, nil
}

func uniqueOriginal(ref Ref, b *Binding, operations map[record.UUID]Ref, claims map[string]Ref) error {
	key := fmt.Sprintf("%s/%d", anchorKey(b.Claim.Anchor), b.Claim.Number)
	if _, ok := operations[b.Operation]; ok {
		return fmt.Errorf("public operation has multiple originals")
	}
	if _, ok := claims[key]; ok {
		return fmt.Errorf("public claim has multiple originals")
	}
	operations[b.Operation] = ref
	claims[key] = ref
	return nil
}

// bindingSources requires exact bytes for normal3 sources and collects the
// transaction sources, whose bytes only the Transactions verifier can check.
func bindingSources(b *Binding, normalFrames map[record.NormalRef][]byte, txn map[record.NormalRef]struct{}) error {
	for _, source := range b.Sources {
		if txnSourceKind(source.Kind) {
			txn[source] = struct{}{}
		} else if _, ok := normalFrames[source]; !ok {
			return fmt.Errorf("public missing normal source bytes")
		}
	}
	return nil
}

// txnSources checks Graph.Txn against the root binding and returns every
// named transaction ref, sorted by its 178-byte encoding. A bound root needs
// its TxnResult and TxnComplete; an unbound root may name only a REJECTED
// TxnResult. Any named transaction source requires its exact frame bytes.
func txnSources(g Graph, root Binding, refs map[record.NormalRef]struct{}, total *int) ([]record.NormalRef, error) {
	t := g.Txn
	if root.Cross != nil && (t == nil || t.Result == nil || t.Complete == nil) {
		return nil, fmt.Errorf("public cross result requires TxnResult and TxnComplete")
	}
	if t == nil {
		if len(refs) != 0 {
			return nil, fmt.Errorf("public transaction sources without bytes")
		}
		return nil, nil
	}
	if t.Result != nil {
		if t.Result.Kind != TxnResultKind || !validNormalRef(*t.Result) || t.Result.Stream.Volume != root.Origin.Volume {
			return nil, fmt.Errorf("public TxnResult identity")
		}
		refs[*t.Result] = struct{}{}
	}
	if t.Complete != nil {
		if root.Cross == nil || t.Complete.Kind != TxnCompleteKind || !validNormalRef(*t.Complete) || t.Complete.Stream.Volume != root.Cross.Coordinator {
			return nil, fmt.Errorf("public TxnComplete identity")
		}
		refs[*t.Complete] = struct{}{}
	}
	if len(refs) == 0 || len(t.Frames) == 0 {
		return nil, fmt.Errorf("public transaction source shape")
	}
	seen := make(map[string]struct{}, len(t.Frames))
	for _, data := range t.Frames {
		if len(data) == 0 || len(data) > MaxFrame-*total {
			return nil, fmt.Errorf("public transaction source byte bound")
		}
		*total += len(data)
		if _, ok := seen[string(data)]; ok {
			return nil, fmt.Errorf("public duplicate transaction source")
		}
		seen[string(data)] = struct{}{}
	}
	sorted := make([]record.NormalRef, 0, len(refs))
	for ref := range refs {
		sorted = append(sorted, ref)
	}
	sort.Slice(sorted, func(i, j int) bool { return bytes.Compare(encodeRef(sorted[i]), encodeRef(sorted[j])) < 0 })
	return sorted, nil
}

func walkGraph(ref Ref, frames map[Ref]Frame, visited map[Ref]uint8) error {
	if visited[ref] == 1 {
		return fmt.Errorf("public cyclic source graph")
	}
	if visited[ref] == 2 {
		return nil
	}
	f, ok := frames[ref]
	if !ok {
		return fmt.Errorf("public missing exact source bytes")
	}
	visited[ref] = 1
	for _, dependency := range dependencies(f) {
		if err := walkGraph(dependency, frames, visited); err != nil {
			return err
		}
	}
	visited[ref] = 2
	return nil
}

func dependencies(f Frame) []Ref {
	switch f.Kind {
	case BindingKind:
		return f.Binding.Dependencies
	case ChoiceKind:
		return []Ref{f.Choice.Binding}
	case SelectionKind:
		refs := []Ref{f.Selection.Choice}
		if f.Selection.Predecessor != nil {
			refs = append(refs, *f.Selection.Predecessor)
		}
		return refs
	case ResultKind:
		return []Ref{f.Result.Selection}
	}
	return nil
}

func original(f Frame, frames map[Ref]Frame) *Binding {
	switch f.Kind {
	case BindingKind:
		return f.Binding
	case ChoiceKind:
		return frames[f.Choice.Binding].Binding
	case SelectionKind:
		return original(frames[f.Selection.Choice], frames)
	case ResultKind:
		return original(frames[f.Result.Selection], frames)
	}
	return nil
}

func verifyLinks(ref Ref, f Frame, frames map[Ref]Frame) error {
	b := original(f, frames)
	if b == nil || f.Operation != b.Operation || !sameHistory(f.Stream, b.Origin) {
		return fmt.Errorf("public source operation/history mismatch")
	}
	if f.Kind != SelectionKind && (f.Stream != b.Origin || f.Creator != b.OriginLaunch) {
		return fmt.Errorf("public source original O/creator mismatch")
	}
	switch f.Kind {
	case ChoiceKind:
		if f.Choice.Binding.Sequence >= ref.Sequence {
			return fmt.Errorf("public choice precedes binding")
		}
	case SelectionKind:
		s := f.Selection
		if s.Slot.Authority != b.Scope.Authority || s.Slot.Sequencer != b.Authority.Sequencer || f.Creator != b.Authority.Sequencer {
			return fmt.Errorf("public selection authority/closure mismatch")
		}
		if s.Predecessor != nil {
			previous := frames[*s.Predecessor].Selection
			if previous == nil || previous.Slot.Authority != s.Slot.Authority || previous.Slot.Sequencer != s.Slot.Sequencer || previous.Slot.Serial != s.Slot.Serial-1 {
				return fmt.Errorf("public selection skipped predecessor")
			}
		}
	case ResultKind:
		selection := frames[f.Result.Selection].Selection
		choice := frames[selection.Choice]
		if choice.Sequence >= f.Sequence {
			return fmt.Errorf("public result precedes choice")
		}
	}
	return nil
}

func sameHistory(a, b record.OriginStream) bool {
	return a.Cluster == b.Cluster && a.Volume == b.Volume && a.Generation == b.Generation && a.Configuration == b.Configuration && a.Epoch == b.Epoch
}

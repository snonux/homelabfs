package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Graph errors.
var (
	// ErrMissingDependency is a reference to a frame or object that the
	// graph does not hold: the graph is unusable, never partially accepted.
	ErrMissingDependency = errors.New("emergency: missing graph dependency")
	// ErrGraphCycle is a reference cycle or a forward reference in a stream.
	ErrGraphCycle = errors.New("emergency: graph cycle or forward reference")
)

// Graph caps (Emergency-format.md l.45-53): 4096 vertices and 64 MiB of
// frame/object bytes are checked before decoding; 4096 references
// (RecordRef and ObjectRef edges) while indexing; depth 128 after decoding,
// in checkAcyclic.
const (
	MaxGraphVertices = 4096
	MaxGraphEdges    = 4096
	MaxGraphDepth    = 128
)

// GraphInput is a complete resolved evidence graph of one minor. Frames
// holds exact complete frames: 2.x frames of the minor, v1 frames (2.0
// only) and normal3 HFSNREC frames (2.1 only). Objects holds the exact
// HFS2OBJ objects of the minor that frames reference.
type GraphInput struct {
	Minor   uint16
	Frames  [][]byte
	Objects [][]byte
}

// GraphNode is one resolved frame.
type GraphNode struct {
	Ref   RecordRef
	Bytes []byte
	// Frame is the decoded 2.x frame; nil for v1 and normal3 frames.
	Frame *Frame
	edges []RecordRef
}

// Graph is a verified evidence graph. It proves byte presence and the
// representation rules of l.198-252, not actual sync or authority.
type Graph struct {
	Minor   uint16
	nodes   map[string]*GraphNode
	objects map[ObjectRef][]byte
}

// Node returns the frame that ref names, or nil.
func (g *Graph) Node(ref RecordRef) *GraphNode {
	key, _, err := ref.key(g.Minor)
	if err != nil {
		return nil
	}
	n := g.nodes[string(key)]
	if n == nil || !sameRef(n.Ref, ref, g.Minor) {
		return nil
	}
	return n
}

func sameRef(a, b RecordRef, minor uint16) bool {
	x, err1 := a.Encode(minor)
	y, err2 := b.Encode(minor)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// VerifyEmergencyGraph decodes every frame and object, resolves every
// reference, and applies the graph rules: mode-tag agreement between each
// RecordRef and its target, E_PROTECT/E_IMPORT/E_COMMIT/E_CHECKPOINT target
// rules, MODE_INSTALL as the last nonstructural frame of its stream, the
// tag-2 authority prefix against its EmergencyAuthority, no forward
// reference within a stream, no cycle, and the graph caps.
func VerifyEmergencyGraph(in GraphInput) (*Graph, error) {
	if err := checkMinor(in.Minor); err != nil {
		return nil, err
	}
	if err := checkGraphCaps(in); err != nil {
		return nil, err
	}
	g := &Graph{Minor: in.Minor, nodes: map[string]*GraphNode{}, objects: map[ObjectRef][]byte{}}
	if err := g.indexObjects(in.Objects); err != nil {
		return nil, err
	}
	structurals, err := g.indexFrames(in.Frames)
	if err != nil {
		return nil, err
	}
	for _, n := range g.nodes {
		if err := g.checkNode(n, structurals); err != nil {
			return nil, err
		}
	}
	if err := g.checkAcyclic(); err != nil {
		return nil, err
	}
	return g, nil
}

func checkGraphCaps(in GraphInput) error {
	if len(in.Frames)+len(in.Objects) > MaxGraphVertices {
		return errorf(ErrBound, "graph has %d vertices", len(in.Frames)+len(in.Objects))
	}
	total := 0
	for _, set := range [][][]byte{in.Frames, in.Objects} {
		for _, b := range set {
			total += len(b)
			if total > MaxGraphBytes {
				return errorf(ErrBound, "graph exceeds %d bytes", MaxGraphBytes)
			}
		}
	}
	return nil
}

func (g *Graph) indexObjects(objects [][]byte) error {
	for _, b := range objects {
		ref, err := graphObjectRef(b, g.Minor)
		if err != nil {
			return err
		}
		if _, dup := g.objects[ref]; dup {
			return errorf(ErrDuplicate, "object %x", ref.SHA256[:4])
		}
		g.objects[ref] = b
	}
	return nil
}

// graphObjectRef validates the HFS2OBJ envelope of the graph's minor and
// returns its ObjectRef. The 2.0 envelope is DecodeObject; the 2.1 envelope
// differs only in its minor (D1), which the EM02 envelope codec does not
// accept yet.
func graphObjectRef(b []byte, minor uint16) (ObjectRef, error) {
	if minor == Minor20 {
		return RefOf(b)
	}
	if len(b) < ObjectOverhead || len(b) > ObjectMaxLength {
		return ObjectRef{}, errorf(ErrLength, "%d bytes", len(b))
	}
	patched := append([]byte(nil), b...)
	if binary.BigEndian.Uint16(b[8:]) != ObjectMajor || binary.BigEndian.Uint16(b[10:]) != Minor21 {
		return ObjectRef{}, errorf(ErrVersion, "object is not 2.1")
	}
	// Validate everything else with the strict envelope decoder.
	binary.BigEndian.PutUint16(patched[10:], ObjectMinor)
	binary.BigEndian.PutUint32(patched[len(patched)-4:], crc32c(patched[:len(patched)-4]))
	if crc32c(b[:len(b)-4]) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return ObjectRef{}, ErrCRC
	}
	obj, err := DecodeObject(patched)
	if err != nil {
		return ObjectRef{}, err
	}
	return ObjectRef{Kind: obj.Kind, Length: uint32(len(b)), SHA256: sha256.Sum256(b)}, nil
}

// indexFrames decodes every frame by its exact magic and version and indexes
// it by RecordRef key. Structural frames are kept per stream for the
// MODE_INSTALL rule; they are not reference targets here.
func (g *Graph) indexFrames(frames [][]byte) (map[string][]FrameHeader, error) {
	structurals := map[string][]FrameHeader{}
	edges := 0
	for _, b := range frames {
		n, err := g.decodeNode(b)
		if err != nil {
			return nil, err
		}
		if n.Frame != nil {
			if edges += len(n.edges) + len(frameObjects(*n.Frame)); edges > MaxGraphEdges {
				return nil, errorf(ErrBound, "graph has more than %d edges", MaxGraphEdges)
			}
		}
		if n.Frame != nil && structural(n.Frame.Header.Kind) {
			structurals[streamKey(n.Frame.Header)] = append(structurals[streamKey(n.Frame.Header)], n.Frame.Header)
			continue
		}
		key, full, err := n.Ref.key(g.Minor)
		if err != nil {
			return nil, err
		}
		if old, ok := g.nodes[string(key)]; ok {
			if prev, _ := old.Ref.Encode(g.Minor); !bytes.Equal(prev, full) {
				return nil, errorf(ErrCorrupt, "two frames at one stream key")
			}
			return nil, errorf(ErrDuplicate, "frame given twice")
		}
		g.nodes[string(key)] = n
	}
	return structurals, nil
}

func (g *Graph) decodeNode(b []byte) (*GraphNode, error) {
	if len(b) < 10 {
		return nil, errorf(ErrTruncated, "graph frame")
	}
	switch {
	case string(b[:8]) == FrameMagic && binary.BigEndian.Uint16(b[8:]) == 1:
		if g.Minor != Minor20 {
			return nil, errorf(ErrUnsupportedTag, "v1 frame in a 2.1 graph")
		}
		rec, err := record.Decode(b)
		if err != nil {
			return nil, errorf(ErrValue, "v1 frame: %v", err)
		}
		fr, err := record.ReferenceTo(rec, b)
		if err != nil {
			return nil, errorf(ErrValue, "v1 frame: %v", err)
		}
		return &GraphNode{Ref: RecordRef{Encoding: EncodingV1, Protection: ProtectionNormal, Frame: frameRefFromV1(fr)}, Bytes: b}, nil
	case string(b[:8]) == FrameMagic:
		return g.decodeV2Node(b)
	case string(b[:8]) == "HFSNREC\x00":
		if g.Minor != Minor21 {
			return nil, errorf(ErrUnsupportedTag, "normal3 frame in a 2.0 graph")
		}
		nr, err := record.NormalReference(b)
		if err != nil {
			return nil, errorf(ErrValue, "normal3 frame: %v", err)
		}
		return &GraphNode{Ref: RecordRef{Encoding: EncodingNormal3, Protection: ProtectionNormal, Normal: nr}, Bytes: b}, nil
	}
	return nil, ErrMagic
}

func (g *Graph) decodeV2Node(b []byte) (*GraphNode, error) {
	f, err := DecodeFrame(b)
	if err != nil {
		return nil, err
	}
	if f.Header.Minor != g.Minor {
		return nil, errorf(ErrVersion, "2.%d frame in a 2.%d graph", f.Header.Minor, g.Minor)
	}
	n := &GraphNode{Bytes: b, Frame: &f, edges: frameEdges(f)}
	if structural(f.Header.Kind) {
		return n, nil
	}
	if n.Ref, err = FrameRecordRef(f, b); err != nil {
		return nil, err
	}
	return n, nil
}

func streamKey(h FrameHeader) string {
	p := h.position()
	p.Sequence = 0
	w := &writer{}
	w.position(p)
	return string(w.b)
}

// frameEdges lists every RecordRef a 2.x frame names.
func frameEdges(f Frame) []RecordRef {
	var out []RecordRef
	slots := func(v TValue) {
		for _, s := range v.Slots {
			switch s.Kind {
			case SlotRecord:
				out = append(out, s.Record)
			case SlotAcceptance:
				out = append(out, s.Acceptance.Acceptance)
				if s.Acceptance.Tag == AcceptanceEmergency {
					out = append(out, s.Acceptance.Protection)
				}
			}
		}
	}
	switch b := f.Body.(type) {
	case *Inherited:
		slots(b.Body)
	case ECommit:
		out = append(out, b.Mutation)
	case EDecision:
		out = append(out, b.Begin)
		slots(b.ID)
		for _, p := range b.Prepares {
			slots(p)
		}
		slots(b.Result)
	case EProtect:
		out = append(append(out, b.Target), b.Dependencies...)
		out = appendOptional(out, b.Predecessor)
	case EImport:
		out = append(append(out, b.Original), b.Dependencies...)
	case ECheckpoint:
		out = appendOptional(append(out, b.Dependencies...), b.Predecessor)
	case ModeInstall:
		out = append(out, b.Dependencies...)
	}
	return out
}

func appendOptional(out []RecordRef, r *RecordRef) []RecordRef {
	if r != nil {
		out = append(out, *r)
	}
	return out
}

// frameObjects lists every ObjectRef a 2.x frame names.
func frameObjects(f Frame) []ObjectRef {
	var out []ObjectRef
	if f.Authority.Tag == AuthorityEmergency {
		out = append(out, f.Authority.Emergency)
	}
	switch b := f.Body.(type) {
	case *Inherited:
		for _, s := range b.Body.Slots {
			if s.Kind == SlotAcceptance {
				out = append(out, s.Acceptance.Manifest)
			}
		}
	case ECommit:
		out = append(out, b.Selected)
	case EDecision:
		out = append(out, b.Selected)
	case EProtect:
		out = append(out, b.Objects...)
	case EImport:
		out = append(out, b.Selection)
	case ECheckpoint:
		out = append(out, b.Checkpoint)
	case ModeInstall:
		out = append(out, b.Exit)
		for _, a := range b.AuthorityVector {
			if a.Tag == AuthorityEmergency {
				out = append(out, a.Emergency)
			}
		}
	}
	return out
}

// resolve returns the node a ref names. A same-key node with another
// protection is mode confusion (a normal proof relabelled as emergency or
// the reverse); another hash is a reference mismatch.
func (g *Graph) resolve(ref RecordRef) (*GraphNode, error) {
	key, _, err := ref.key(g.Minor)
	if err != nil {
		return nil, err
	}
	n := g.nodes[string(key)]
	switch {
	case n == nil:
		return nil, ErrMissingDependency
	case n.Ref.Protection != ref.Protection:
		return nil, errorf(ErrModeConfusion, "reference protection %d, target protection %d", ref.Protection, n.Ref.Protection)
	case !sameRef(n.Ref, ref, g.Minor):
		return nil, ErrRefMismatch
	}
	return n, nil
}

func (g *Graph) checkNode(n *GraphNode, structurals map[string][]FrameHeader) error {
	if n.Frame == nil {
		return nil
	}
	f := n.Frame
	for _, ref := range n.edges {
		target, err := g.resolve(ref)
		if err != nil {
			return fmt.Errorf("record kind %d seq %d: %w", f.Header.Kind, f.Header.Sequence, err)
		}
		if err := checkOrder(f.Header, target); err != nil {
			return err
		}
	}
	for _, ref := range frameObjects(*f) {
		if _, ok := g.objects[ref]; !ok {
			return fmt.Errorf("record kind %d seq %d: object kind %d: %w", f.Header.Kind, f.Header.Sequence, ref.Kind, ErrMissingDependency)
		}
	}
	if err := g.checkAuthority(f); err != nil {
		return err
	}
	return g.checkKindRules(n, structurals)
}

// checkOrder rejects a reference to the frame itself or to a later frame
// of the same stream: candidates never reference their later proofs.
func checkOrder(h FrameHeader, target *GraphNode) error {
	if target.Frame == nil || streamKey(target.Frame.Header) != streamKey(h) || target.Ref.Frame.StreamKind != StreamOwner {
		return nil
	}
	if target.Frame.Header.Sequence >= h.Sequence {
		return errorf(ErrGraphCycle, "seq %d references seq %d of its own stream", h.Sequence, target.Frame.Header.Sequence)
	}
	return nil
}

// checkAuthority resolves a tag-2 prefix authority: the EmergencyAuthority
// covers the header volume and history, and the sender incarnation is the
// designated launch (D6).
func (g *Graph) checkAuthority(f *Frame) error {
	if f.Authority.Tag != AuthorityEmergency {
		return nil
	}
	obj, err := decodeTypedMinor(g.objects[f.Authority.Emergency], KindEmergencyAuthority, g.Minor)
	if err != nil {
		return err
	}
	a, err := DecodeEmergencyAuthority(obj, g.Minor)
	if err != nil {
		return err
	}
	h := f.Header
	if h.Incarnation != a.Incarnation {
		return errorf(ErrValue, "frame sender incarnation is not the designated launch")
	}
	for _, p := range a.Histories {
		if p.Volume == h.Volume && p.Generation == h.Generation && p.Configuration == h.Configuration && p.Epoch == h.Epoch {
			return nil
		}
	}
	return errorf(ErrValue, "emergency authority does not cover the header history")
}

// decodeTypedMinor returns the payload of an object of the graph's minor.
func decodeTypedMinor(b []byte, kind Kind, minor uint16) ([]byte, error) {
	ref, err := graphObjectRef(b, minor)
	if err != nil {
		return nil, err
	}
	if ref.Kind != kind {
		return nil, errorf(ErrKindMismatch, "got kind %d, want %d", ref.Kind, kind)
	}
	return b[objectPrefixLen : len(b)-4], nil
}

func (g *Graph) target(ref RecordRef) *GraphNode {
	n, _ := g.resolve(ref)
	return n
}

func v2Kind(n *GraphNode) uint16 {
	if n == nil || n.Frame == nil {
		return 0
	}
	return n.Frame.Header.Kind
}

// checkKindRules applies the per-kind graph rules of l.198-252 and D5/D7.
func (g *Graph) checkKindRules(n *GraphNode, structurals map[string][]FrameHeader) error {
	f := n.Frame
	switch b := f.Body.(type) {
	case ECommit:
		t := g.target(b.Mutation)
		if v2Kind(t) != RecordMutation || streamKey(t.Frame.Header) != streamKey(f.Header) {
			return errorf(ErrValue, "E_COMMIT mutation is not a MUTATION of the same history")
		}
		if t.Frame.Header.Operation != f.Header.Operation {
			return errorf(ErrValue, "E_COMMIT mutation is not of the same operation")
		}
	case EProtect:
		return g.checkProtect(b)
	case EImport:
		return g.checkImport(b)
	case ECheckpoint:
		if b.Predecessor != nil && v2Kind(g.target(*b.Predecessor)) != RecordECheckpoint {
			return errorf(ErrValue, "E_CHECKPOINT predecessor is not an E_CHECKPOINT")
		}
	case ModeInstall:
		return g.checkModeInstall(f.Header)
	}
	// An ACCEPT candidate resolving to a mode-E frame needs no rule here:
	// the candidate is an edge, and resolve already refuses a NORMAL ref
	// to an EMERGENCY target as mode confusion.
	return nil
}

// checkProtect: the target is an earlier mode-E owner frame other than
// E_PROTECT, E_IMPORT or a structural frame; a predecessor is an E_PROTECT.
func (g *Graph) checkProtect(b EProtect) error {
	switch v2Kind(g.target(b.Target)) {
	case 0, RecordEProtect, RecordEImport, RecordSegmentOpen, RecordSegmentSeal:
		return errorf(ErrValue, "E_PROTECT target kind")
	}
	if b.Predecessor != nil && v2Kind(g.target(*b.Predecessor)) != RecordEProtect {
		return errorf(ErrValue, "E_PROTECT predecessor is not an E_PROTECT")
	}
	return nil
}

// checkImport: an import never imports another import. In 2.1 the original
// is a normal3 OriginChoice (4), SlotSelection (6) or NormalResult (7) and
// the dependencies hold the origin's OriginFragment (11) of the same stream
// (D5).
func (g *Graph) checkImport(b EImport) error {
	if b.Original.Encoding == EncodingV2 {
		return errorf(ErrValue, "E_IMPORT original is an E2 frame")
	}
	if b.Original.Encoding != EncodingNormal3 {
		return nil
	}
	switch b.Original.Normal.Kind {
	case 4, 6, 7:
	default:
		return errorf(ErrValue, "E_IMPORT of normal3 kind %d", b.Original.Normal.Kind)
	}
	for _, d := range b.Dependencies {
		if d.Encoding == EncodingNormal3 && d.Normal.Kind == 11 && d.Normal.Stream == b.Original.Normal.Stream {
			return nil
		}
	}
	return errorf(ErrMissingDependency, "E_IMPORT without the origin's OriginFragment")
}

// checkModeInstall: MODE_INSTALL is the last nonstructural frame of its
// stream; only SEGMENT_SEAL may follow it (D7).
func (g *Graph) checkModeInstall(h FrameHeader) error {
	key := streamKey(h)
	for _, n := range g.nodes {
		if n.Frame != nil && streamKey(n.Frame.Header) == key && n.Frame.Header.Sequence > h.Sequence {
			return errorf(ErrValue, "mode-E frame after MODE_INSTALL")
		}
	}
	return nil
}

// checkAcyclic walks every edge between held frames with an explicit depth
// bound; a cycle or a path deeper than MaxGraphDepth rejects the graph.
func (g *Graph) checkAcyclic() error {
	const (
		white = iota
		grey
		black
	)
	color := map[*GraphNode]int{}
	depth := map[*GraphNode]int{}
	var visit func(n *GraphNode) error
	visit = func(n *GraphNode) error {
		switch color[n] {
		case grey:
			return errorf(ErrGraphCycle, "reference cycle")
		case black:
			return nil
		}
		color[n] = grey
		d := 1
		for _, ref := range n.edges {
			t := g.target(ref)
			if err := visit(t); err != nil {
				return err
			}
			d = max(d, depth[t]+1)
		}
		if d > MaxGraphDepth {
			return errorf(ErrBound, "graph depth %d", d)
		}
		color[n], depth[n] = black, d
		return nil
	}
	for _, n := range g.nodes {
		if err := visit(n); err != nil {
			return err
		}
	}
	return nil
}

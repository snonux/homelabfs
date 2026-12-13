package emergency

import (
	"bytes"
	"encoding/binary"
	"math"
	"reflect"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Transformation T (Emergency-format.md l.141-158) takes the exact v1 body
// and replaces every Authority by AuthorityRef, FrameRef by RecordRef,
// RequestID by RequestID2 and RequestDocument by RequestDocument2, at any
// depth. Every other leaf, count, presence byte and field order stays exact.
//
// The walker below applies T to the exported v1 types of package record by
// reflection, reading their `wire` bounds. A decoded T value is the v1-shaped
// Go value with every substitution point left zero, plus the ordered list of
// Slots that hold the tagged replacements. A substituted optional keeps a
// non-nil zero pointer so its presence survives the round trip.

// SlotKind names which tagged type fills a substitution point.
type SlotKind uint8

// Substitution kinds.
const (
	SlotRecord    SlotKind = iota + 1 // FrameRef -> RecordRef
	SlotAuthority                     // Authority -> AuthorityRef
	SlotRequest                       // RequestID -> RequestID2
	SlotDocument                      // RequestDocument -> RequestDocument2
	// SlotAcceptance is one CheckpointAcceptance of kind 65, whose
	// checkpoint_accepts list is the explicit exception to T (l.163-164).
	// The v1 field stays nil; the slots carry the list.
	SlotAcceptance
)

// Slot is one substitution point in field order. Path is the Go field path
// from the body root, for example "Binding.Authorities[0]".
type Slot struct {
	Path       string
	Kind       SlotKind
	Record     RecordRef
	Authority  AuthorityRef
	Request    RequestID2
	Document   RequestDocument2
	Acceptance CheckpointAcceptance
}

// TValue is a decoded T(type) value: the v1-shaped Value with zero
// substitution points and the Slots that fill them, in encoding order.
type TValue struct {
	Value any
	Slots []Slot
}

// Inherited is the body of an inherited kind. Identity is present exactly
// for kinds 16, 20 and 21 (l.165-168).
type Inherited struct {
	Identity *RequestID2
	Body     TValue
}

var (
	typeFrameRef    = reflect.TypeFor[record.FrameRef]()
	typeAuthority   = reflect.TypeFor[record.Authority]()
	typeRequestID   = reflect.TypeFor[record.RequestID]()
	typeDocument    = reflect.TypeFor[record.RequestDocument]()
	typeUUID        = reflect.TypeFor[record.UUID]()
	typeHash        = reflect.TypeFor[record.Hash]()
	typeIntent      = reflect.TypeFor[record.Intent]()
	typeSetattr     = reflect.TypeFor[record.Setattr]()
	typeEvidence    = reflect.TypeFor[record.Evidence]()
	typeDecision    = reflect.TypeFor[record.Decision]()
	typeVector      = reflect.TypeFor[record.Vector]()
	typePrincipal   = reflect.TypeFor[record.Principal]()
	typeDecisionRef = reflect.TypeFor[record.DecisionRef]()
	typeResult      = reflect.TypeFor[record.TerminalResult]()
	typeRetention   = reflect.TypeFor[record.Retention]()
	typeArtifact    = reflect.TypeFor[record.Artifact]()
)

// artifactTag extends the Artifact kinds with T's 8..12 (l.147-150). 2.1
// has no kind 12 ExitCommitted normal authorization (D1).
func artifactTag(minor uint16) string {
	if minor == Minor21 {
		return "enum=1:11"
	}
	return "enum=1:12"
}

// substituted reports whether T replaces t.
func substituted(t reflect.Type) bool {
	return t == typeFrameRef || t == typeAuthority || t == typeRequestID || t == typeDocument
}

// tLimits are the v1 `wire` tag bounds.
type tLimits struct {
	min, max   uint64
	sorted     bool
	name, text bool
	enum       bool
}

func tRules(tag string, defaultMax uint64) tLimits {
	l := tLimits{max: defaultMax}
	for _, part := range strings.Split(tag, ",") {
		switch {
		case part == "sort":
			l.sorted = true
		case part == "name":
			l.name, l.min, l.max = true, 1, 255
		case part == "text":
			l.text = true
		case strings.HasPrefix(part, "min="):
			l.min, _ = strconv.ParseUint(part[4:], 10, 64)
		case strings.HasPrefix(part, "max="):
			l.max, _ = strconv.ParseUint(part[4:], 10, 64)
		case strings.HasPrefix(part, "enum="):
			bounds := strings.Split(part[5:], ":")
			l.min, _ = strconv.ParseUint(bounds[0], 10, 64)
			l.max, _ = strconv.ParseUint(bounds[1], 10, 64)
			l.enum = true
		}
	}
	return l
}

func fieldTag(t reflect.Type, i int) string {
	if t == typePrincipal && t.Field(i).Name == "Subject" {
		return "min=1,max=1024"
	}
	return t.Field(i).Tag.Get("wire")
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// span is the byte range of one decoded value; fields holds the ranges of
// a struct's fields by index.
type span struct {
	start, end int
	fields     []span
}

// tDecoder decodes T(type) bytes. ctx is nil for a standalone DecodeT.
type tDecoder struct {
	r     *reader
	minor uint16
	ctx   *frameContext
	slots []Slot
	spans map[string][]byte
	// provisional holds the paths of TerminalResults that use the
	// provisional DECISION rules (no self decision, visibility or committed
	// positions).
	provisional map[string]bool
}

// frameContext is the enclosing frame of a body.
type frameContext struct {
	header    FrameHeader
	mode      uint8
	authority AuthorityRef
	embedded  bool
}

func (d *tDecoder) fail(err error) {
	if d.r.err == nil {
		d.r.err = err
	}
}

func (d *tDecoder) addSlot(s Slot) {
	if d.r.err == nil {
		d.slots = append(d.slots, s)
	}
}

// slot returns the last slot at path, or nil.
func (d *tDecoder) slot(path string) *Slot {
	for i := len(d.slots) - 1; i >= 0; i-- {
		if d.slots[i].Path == path {
			return &d.slots[i]
		}
	}
	return nil
}

func (d *tDecoder) value(v reflect.Value, tag, path string) span {
	start := d.r.off
	if d.r.err != nil {
		return span{start: start, end: start}
	}
	var fields []span
	if !d.special(v, path) {
		fields = d.generic(v, tag, path)
	}
	if d.r.err == nil && !strings.Contains(path, "[") {
		d.spans[path] = d.r.b[start:d.r.off]
	}
	return span{start: start, end: d.r.off, fields: fields}
}

// special handles the substitution points and the v1 unions.
func (d *tDecoder) special(v reflect.Value, path string) bool {
	switch v.Type() {
	case typeFrameRef:
		d.addSlot(Slot{Path: path, Kind: SlotRecord, Record: d.r.recordRef(d.minor)})
	case typeAuthority:
		a := d.r.authorityRef(d.minor)
		if d.r.err == nil {
			d.fail(a.Validate(d.minor))
		}
		d.addSlot(Slot{Path: path, Kind: SlotAuthority, Authority: a})
	case typeRequestID:
		d.addSlot(Slot{Path: path, Kind: SlotRequest, Request: d.r.requestID2(d.minor)})
	case typeDocument:
		d.addSlot(Slot{Path: path, Kind: SlotDocument, Document: d.document(path)})
	case typeUUID:
		u := d.r.uuid()
		if d.r.err == nil && u.IsZero() {
			d.fail(errorf(ErrZeroUUID, "%s", path))
		}
		v.Set(reflect.ValueOf(record.UUID(u)))
	case typeHash:
		v.Set(reflect.ValueOf(record.Hash(d.r.hash())))
	case typeIntent:
		d.intent(v, path)
	case typeSetattr:
		d.setattr(v, path)
	case typeEvidence:
		d.evidence(v)
	default:
		return false
	}
	return true
}

func (d *tDecoder) generic(v reflect.Value, tag, path string) []span {
	switch v.Kind() {
	case reflect.Pointer:
		switch d.r.u8() {
		case 0:
		case 1:
			v.Set(reflect.New(v.Type().Elem()))
			d.value(v.Elem(), tag, path)
		default:
			d.fail(errorf(ErrValue, "%s: optional presence", path))
		}
	case reflect.Struct:
		return d.structure(v, path)
	case reflect.String, reflect.Slice:
		if v.Kind() == reflect.String || v.Type().Elem().Kind() == reflect.Uint8 {
			d.blob(v, tRules(tag, record.MaxBlob), path)
			return nil
		}
		d.slice(v, tag, path)
	case reflect.Bool:
		switch d.r.u8() {
		case 0:
		case 1:
			v.SetBool(true)
		default:
			d.fail(errorf(ErrValue, "%s: boolean", path))
		}
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		d.number(v, tag, path)
	case reflect.Int64:
		v.SetInt(int64(d.r.u64()))
	default:
		d.fail(errorf(ErrValue, "%s: unsupported schema type %s", path, v.Type()))
	}
	return nil
}

// number reads one unsigned integer of v's width and applies its bounds.
func (d *tDecoder) number(v reflect.Value, tag, path string) {
	var n uint64
	switch v.Kind() {
	case reflect.Uint8:
		n = uint64(d.r.u8())
	case reflect.Uint16:
		n = uint64(d.r.u16())
	case reflect.Uint32:
		n = uint64(d.r.u32())
	default:
		n = d.r.u64()
	}
	l := tRules(tag, math.MaxUint64)
	if d.r.err == nil && (n < l.min || n > l.max) {
		d.fail(errorf(ErrValue, "%s: value %d outside %d..%d", path, n, l.min, l.max))
	}
	v.SetUint(n)
}

func (d *tDecoder) structure(v reflect.Value, path string) []span {
	t := v.Type()
	fields := make([]span, t.NumField())
	for i := range fields {
		f := t.Field(i)
		tag := fieldTag(t, i)
		switch {
		case t == typeDecision && f.Name == "Result":
			d.provisional[join(path, f.Name)] = true
		case t == typeArtifact && f.Name == "Kind":
			tag = artifactTag(d.minor)
		case t == typeRetention && f.Name == "CheckpointAccepts":
			start := d.r.off
			d.acceptances(join(path, f.Name))
			fields[i] = span{start: start, end: d.r.off}
			continue
		}
		fields[i] = d.value(v.Field(i), tag, join(path, f.Name))
	}
	if d.r.err == nil {
		d.fail(d.checkStruct(v, path))
	}
	return fields
}

func (d *tDecoder) blob(v reflect.Value, l tLimits, path string) {
	n := d.r.u32()
	if d.r.err != nil {
		return
	}
	if uint64(n) < l.min || uint64(n) > l.max {
		d.fail(errorf(ErrBound, "%s: blob length %d", path, n))
		return
	}
	b := d.r.take(int(n))
	if d.r.err != nil {
		return
	}
	if v.Kind() == reflect.String {
		v.SetString(string(b))
	} else {
		v.SetBytes(bytes.Clone(b))
	}
	if l.name && !validName(string(b)) {
		d.fail(errorf(ErrValue, "%s: name component", path))
	}
	if l.text && bytes.IndexByte(b, 0) >= 0 {
		d.fail(errorf(ErrValue, "%s: NUL in symlink text", path))
	}
}

// acceptances decodes array<CheckpointAcceptance> into SlotAcceptance slots.
func (d *tDecoder) acceptances(path string) {
	n := d.r.count(MaxArray, 1+2*uuidLen+ObjectRefLength+101)
	set := make([]CheckpointAcceptance, 0, n)
	for i := 0; i < n && d.r.err == nil; i++ {
		a := d.r.checkpointAcceptance(d.minor)
		set = append(set, a)
		d.addSlot(Slot{Path: path + "[" + strconv.Itoa(i) + "]", Kind: SlotAcceptance, Acceptance: a})
	}
	if d.r.err == nil {
		d.fail(checkAcceptanceSet(set))
	}
}

func validName(s string) bool {
	return len(s) >= 1 && len(s) <= 255 && s != "." && s != ".." && !strings.ContainsAny(s, "/\x00")
}

func (d *tDecoder) slice(v reflect.Value, tag, path string) {
	l := tRules(tag, MaxArray)
	if v.Type() == typeVector {
		l.max, l.sorted = 64, true
	}
	n := d.r.u32()
	if d.r.err != nil {
		return
	}
	if uint64(n) < l.min || uint64(n) > l.max {
		d.fail(errorf(ErrBound, "%s: array count %d", path, n))
		return
	}
	elem := v.Type().Elem()
	if uint64(n)*uint64(tMinimum(elem)) > uint64(len(d.r.b)-d.r.off) {
		d.fail(errorf(ErrTruncated, "%s: array exceeds enclosing bytes", path))
		return
	}
	v.Set(reflect.MakeSlice(v.Type(), int(n), int(n)))
	var previous, previousFull []byte
	pathBytes := 0
	for i := 0; i < int(n); i++ {
		elementTag := ""
		if elem.Kind() == reflect.String {
			elementTag = "name,max=" + strconv.Itoa(min(255, 16384-pathBytes))
		}
		at := path + "[" + strconv.Itoa(i) + "]"
		sp := d.value(v.Index(i), elementTag, at)
		if d.r.err != nil {
			return
		}
		if elem.Kind() == reflect.String {
			pathBytes += v.Index(i).Len()
		}
		if !l.sorted {
			continue
		}
		key, full := d.sortKey(v.Type(), sp, at), d.r.b[sp.start:sp.end]
		if i > 0 {
			d.fail(setOrder(previous, previousFull, key, full, at))
		}
		previous, previousFull = key, full
	}
}

// setOrder requires strictly ascending set keys; an equal key with unequal
// bytes is corruption.
func setOrder(previous, previousFull, key, full []byte, at string) error {
	switch bytes.Compare(previous, key) {
	case 1:
		return errorf(ErrUnsorted, "%s", at)
	case 0:
		if !bytes.Equal(previousFull, full) {
			return errorf(ErrCorrupt, "%s", at)
		}
		return errorf(ErrDuplicate, "%s", at)
	}
	return nil
}

// sortKeyFields are the semantic set keys of the v1 element types
// (record.sortKey); every other type sorts by its complete encoding.
var sortKeyFields = map[reflect.Type][]string{
	reflect.TypeFor[record.ObjectEdit]():    {"Object"},
	reflect.TypeFor[record.EntryEdit]():     {"Parent", "Name"},
	reflect.TypeFor[record.LedgerEdit]():    {"Object"},
	reflect.TypeFor[record.ParentEdit]():    {"Directory"},
	reflect.TypeFor[record.Reference]():     {"Parent", "Name"},
	reflect.TypeFor[record.Authorization](): {"Object", "View"},
	reflect.TypeFor[record.PrepareRef]():    {"Participant"},
	reflect.TypeFor[record.Tail]():          {"Received"},
	reflect.TypeFor[record.Alias]():         {"View", "Parent", "Name", "Object"},
	reflect.TypeFor[record.Coverage]():      {"Replica", "Incarnation"},
	reflect.TypeFor[record.Artifact]():      {"Kind", "ID"},
	reflect.TypeFor[record.AffinityRef]():   {"Closure", "ManifestVersion"},
}

// sortKey returns the set key of one decoded element. Tagged elements sort
// by their tagged key: RecordRef by encoding then stream key, AuthorityRef
// by its volume, DecisionRef by its decision RecordRef.
func (d *tDecoder) sortKey(sliceType reflect.Type, sp span, path string) []byte {
	elem := sliceType.Elem()
	full := d.r.b[sp.start:sp.end]
	switch {
	case sliceType == typeVector:
		return full[:uuidLen]
	case elem == typeFrameRef:
		key, _, err := d.slot(path).Record.key(d.minor)
		d.fail(err)
		return key
	case elem == typeAuthority:
		v := d.slot(path).Authority.Volume()
		return v[:]
	case elem == typeDecisionRef:
		key, _, err := d.slot(path + ".Decision").Record.key(d.minor)
		d.fail(err)
		return key
	}
	names, ok := sortKeyFields[elem]
	if !ok {
		return full
	}
	var key []byte
	for _, name := range names {
		f, _ := elem.FieldByName(name)
		fs := sp.fields[f.Index[0]]
		key = append(key, d.r.b[fs.start:fs.end]...)
	}
	return key
}

// tMinimum is a lower bound on the encoded size of t, used to refuse counts
// that the remaining input cannot hold before allocating.
func tMinimum(t reflect.Type) int {
	switch t {
	case typeFrameRef:
		return 2 + 99
	case typeAuthority:
		return minAuthorityRef
	case typeRequestID:
		return 1 + uuidLen + 4 + 1 + 2*uuidLen + 8
	case typeDocument, typeIntent:
		return 3
	case typeSetattr:
		return 32 + 2 + 2
	}
	switch t.Kind() {
	case reflect.Pointer:
		return 1
	case reflect.String, reflect.Slice:
		return 4
	case reflect.Struct:
		n := 0
		for i := 0; i < t.NumField(); i++ {
			n += tMinimum(t.Field(i).Type)
		}
		return max(n, 1)
	case reflect.Array:
		return t.Len() * tMinimum(t.Elem())
	}
	return max(int(t.Size()), 1)
}

// argumentType is the closed v1 mutation argument union (record.argument).
func argumentType(kind uint16) reflect.Type {
	switch kind {
	case 1:
		return reflect.TypeFor[record.Create]()
	case 2:
		return reflect.TypeFor[record.Mkdir]()
	case 3:
		return reflect.TypeFor[record.Symlink]()
	case 4:
		return reflect.TypeFor[record.Link]()
	case 5:
		return reflect.TypeFor[record.Unlink]()
	case 6:
		return reflect.TypeFor[record.Rmdir]()
	case 7:
		return reflect.TypeFor[record.Rename]()
	case 8:
		return reflect.TypeFor[record.Write]()
	case 9:
		return reflect.TypeFor[record.Truncate]()
	case 10:
		return reflect.TypeFor[record.Setattr]()
	}
	return nil
}

// intent decodes an Intent, which T leaves unchanged, and validates it with
// the strict v1 encoder: the v1 bytes must equal the decoded bytes.
func (d *tDecoder) intent(v reflect.Value, path string) {
	start := d.r.off
	kind := d.r.u16()
	at := argumentType(kind)
	if d.r.err == nil && at == nil {
		d.fail(errorf(ErrValue, "%s: unknown mutation kind %d", path, kind))
	}
	if d.r.err != nil {
		return
	}
	arg := reflect.New(at).Elem()
	d.value(arg, "", join(path, "Arguments"))
	selected := reflect.New(reflect.TypeFor[[]record.ObjectEdit]()).Elem()
	d.value(selected, "max=256,sort", join(path, "SelectedMetadata"))
	if d.r.err != nil {
		return
	}
	intent := record.Intent{Kind: kind, Arguments: arg.Interface(), SelectedMetadata: selected.Interface().([]record.ObjectEdit)}
	canonical, err := record.EncodeIntent(intent)
	if err != nil {
		d.fail(errorf(ErrValue, "%s: %v", path, err))
		return
	}
	if !bytes.Equal(canonical, d.r.b[start:d.r.off]) {
		d.fail(errorf(ErrValue, "%s: noncanonical intent", path))
		return
	}
	v.Set(reflect.ValueOf(intent))
}

func (d *tDecoder) setattr(v reflect.Value, path string) {
	d.value(v.Field(0), "", join(path, "Object"))
	d.value(v.Field(1), "min=1,max=31", join(path, "Mask"))
	mask := v.Field(1).Uint()
	for i := 0; i < 5 && d.r.err == nil; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		field := v.Field(i + 2)
		field.Set(reflect.New(field.Type().Elem()))
		tag := ""
		if i == 0 {
			tag = "max=4095"
		}
		d.value(field.Elem(), tag, join(path, v.Type().Field(i+2).Name))
	}
}

// evidence decodes Evidence.frames: bounded complete frames, each
// discriminated by its version (l.152-156). A v1 frame goes through the
// unchanged strict v1 decoder record.Decode, without T, and is referenced
// (1,1); it exists only in 2.0 (2.1 has no v1 history, D1). A 2.x frame
// must have the enclosing minor. No structural frame and no frame whose
// body has an Evidence field may appear. Frames sort by RecordRef key.
func (d *tDecoder) evidence(v reflect.Value) {
	if d.ctx != nil && d.ctx.embedded {
		d.fail(errorf(ErrValue, "recursive evidence field"))
		return
	}
	n := d.r.count(MaxArray, 148)
	if d.r.err != nil {
		return
	}
	frames := make([][]byte, n)
	total := 0
	var previous, previousFull []byte
	for i := range frames {
		size := d.r.u32()
		if d.r.err == nil && (size < 148 || int(size) > record.MaxBlob-total) {
			d.fail(errorf(ErrBound, "evidence frame %d length %d", i, size))
		}
		b := d.r.take(int(size))
		if d.r.err != nil {
			return
		}
		frames[i] = bytes.Clone(b)
		total += len(b)
		ref, err := d.evidenceRef(frames[i])
		if err != nil {
			d.fail(err)
			return
		}
		key, full, err := ref.key(d.minor)
		if err != nil {
			d.fail(err)
			return
		}
		if previous != nil && bytes.Compare(previous, key) >= 0 {
			if bytes.Equal(previous, key) && !bytes.Equal(previousFull, full) {
				d.fail(errorf(ErrCorrupt, "evidence frame %d", i))
			} else {
				d.fail(errorf(ErrUnsorted, "evidence duplicate or unsorted stream key"))
			}
			return
		}
		previous, previousFull = key, full
	}
	v.Set(reflect.ValueOf(record.Evidence{Frames: frames}))
}

func (d *tDecoder) evidenceRef(b []byte) (RecordRef, error) {
	switch binary.BigEndian.Uint16(b[8:10]) {
	case 1:
		if d.minor != Minor20 {
			return RecordRef{}, errorf(ErrUnsupportedTag, "v1 evidence frame in 2.1")
		}
		return v1EvidenceRef(b)
	case FrameMajor:
		f, err := decodeFrame(b, true, &d.minor)
		if err != nil {
			return RecordRef{}, err
		}
		if structural(f.Header.Kind) {
			return RecordRef{}, errorf(ErrValue, "structural evidence frame")
		}
		return FrameRecordRef(f, b)
	}
	return RecordRef{}, errorf(ErrVersion, "evidence frame major %d", binary.BigEndian.Uint16(b[8:10]))
}

// v1EvidenceRef decodes one v1 evidence frame with the unchanged v1 decoder.
func v1EvidenceRef(b []byte) (RecordRef, error) {
	rec, err := record.Decode(b)
	if err != nil {
		return RecordRef{}, errorf(ErrValue, "v1 evidence frame: %v", err)
	}
	t := reflect.TypeOf(rec.Payload)
	if t == reflect.TypeFor[record.SegmentOpen]() || t == reflect.TypeFor[record.SegmentSeal]() {
		return RecordRef{}, errorf(ErrValue, "structural evidence frame")
	}
	for i := 0; i < t.NumField(); i++ {
		if t.Field(i).Type == typeEvidence {
			return RecordRef{}, errorf(ErrValue, "recursive evidence frame")
		}
	}
	fr, err := record.ReferenceTo(rec, b)
	if err != nil {
		return RecordRef{}, errorf(ErrValue, "v1 evidence frame: %v", err)
	}
	return RecordRef{Encoding: EncodingV1, Protection: ProtectionNormal, Frame: frameRefFromV1(fr)}, nil
}

func frameRefFromV1(fr record.FrameRef) FrameRefV1 {
	out := FrameRefV1{StreamKind: fr.StreamKind, SHA256: fr.SHA256, Position: Position{
		Volume: UUID(fr.Position.Volume), Generation: UUID(fr.Position.Generation),
		Configuration: UUID(fr.Position.Configuration), Epoch: fr.Position.Epoch, Sequence: fr.Position.Sequence,
	}}
	if fr.Reporter != nil {
		out.Reporter = UUID(*fr.Reporter)
	}
	if fr.ReporterIncarnation != nil {
		out.ReporterIncarnation = UUID(*fr.ReporterIncarnation)
	}
	return out
}

// decodeT decodes one T(t) value from r.
func decodeT(r *reader, t reflect.Type, minor uint16, ctx *frameContext, path string, provisional bool) TValue {
	d := &tDecoder{r: r, minor: minor, ctx: ctx, spans: map[string][]byte{}, provisional: map[string]bool{path: provisional}}
	v := reflect.New(t).Elem()
	d.value(v, "", path)
	if r.err == nil && ctx != nil && path == "" {
		r.err = d.checkPayload(v)
	}
	return TValue{Value: v.Interface(), Slots: d.slots}
}

// DecodeT strictly decodes exactly one T value of the v1 type of prototype
// (for example record.TerminalResult{}) for the minor. Checks that need the
// enclosing frame header are applied only by DecodeFrame.
func DecodeT(b []byte, prototype any, minor uint16) (TValue, error) {
	if err := checkMinor(minor); err != nil {
		return TValue{}, err
	}
	t := reflect.TypeOf(prototype)
	if t == nil || t.Kind() != reflect.Struct {
		return TValue{}, errorf(ErrValue, "T prototype %T", prototype)
	}
	r := &reader{b: b}
	v := decodeT(r, t, minor, nil, "", false)
	if err := r.finish(); err != nil {
		return TValue{}, err
	}
	return v, nil
}

// EncodeT encodes a T value for the minor and validates the bytes with
// DecodeT. Slots must match the substitution points in order and path.
func EncodeT(v TValue, minor uint16) ([]byte, error) {
	b, err := encodeT(v, minor, "")
	if err != nil {
		return nil, err
	}
	if _, err := DecodeT(b, v.Value, minor); err != nil {
		return nil, err
	}
	return b, nil
}

func encodeT(v TValue, minor uint16, path string) ([]byte, error) {
	if err := checkMinor(minor); err != nil {
		return nil, err
	}
	rv := reflect.ValueOf(v.Value)
	if !rv.IsValid() || rv.Kind() != reflect.Struct {
		return nil, errorf(ErrValue, "T value %T", v.Value)
	}
	e := &tEncoder{w: &writer{}, minor: minor, slots: v.Slots}
	e.value(rv, path)
	if e.err == nil && e.next != len(e.slots) {
		e.err = errorf(ErrValue, "%d unused T slots", len(e.slots)-e.next)
	}
	return e.w.b, e.err
}

// tEncoder writes T bytes; validation is the decoder's job.
type tEncoder struct {
	w     *writer
	minor uint16
	slots []Slot
	next  int
	err   error
}

func (e *tEncoder) take(path string, kind SlotKind) *Slot {
	if e.err != nil {
		return nil
	}
	if e.next >= len(e.slots) || e.slots[e.next].Path != path || e.slots[e.next].Kind != kind {
		e.err = errorf(ErrValue, "T slot for %s missing or out of order", path)
		return nil
	}
	e.next++
	return &e.slots[e.next-1]
}

// acceptances writes the consecutive SlotAcceptance slots at path.
func (e *tEncoder) acceptances(path string) {
	n := 0
	for e.next+n < len(e.slots) && e.slots[e.next+n].Kind == SlotAcceptance {
		n++
	}
	e.w.u32(uint32(n))
	for i := 0; i < n && e.err == nil; i++ {
		s := e.take(path+"["+strconv.Itoa(i)+"]", SlotAcceptance)
		if s == nil {
			return
		}
		b, err := s.Acceptance.encode(e.minor)
		if err != nil {
			e.err = err
		}
		e.w.raw(b)
	}
}

func (e *tEncoder) tagged(path string, kind SlotKind) bool {
	s := e.take(path, kind)
	if s == nil {
		return true
	}
	var b []byte
	var err error
	switch kind {
	case SlotRecord:
		b, err = s.Record.Encode(e.minor)
	case SlotAuthority:
		b, err = s.Authority.Encode(e.minor)
	case SlotRequest:
		b, err = s.Request.Encode(e.minor)
	default:
		b, err = s.Document.encode(e.minor)
	}
	if err != nil {
		e.err = err
	}
	e.w.raw(b)
	return true
}

func (e *tEncoder) value(v reflect.Value, path string) {
	if e.err != nil {
		return
	}
	switch v.Type() {
	case typeFrameRef:
		e.tagged(path, SlotRecord)
		return
	case typeAuthority:
		e.tagged(path, SlotAuthority)
		return
	case typeRequestID:
		e.tagged(path, SlotRequest)
		return
	case typeDocument:
		e.tagged(path, SlotDocument)
		return
	case typeIntent:
		b, err := record.EncodeIntent(v.Interface().(record.Intent))
		if err != nil {
			e.err = errorf(ErrValue, "%s: %v", path, err)
		}
		e.w.raw(b)
		return
	case typeEvidence:
		frames := v.Interface().(record.Evidence).Frames
		e.w.u32(uint32(len(frames)))
		for _, f := range frames {
			e.w.u32(uint32(len(f)))
			e.w.raw(f)
		}
		return
	}
	e.generic(v, path)
}

func (e *tEncoder) generic(v reflect.Value, path string) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			e.w.u8(0)
			return
		}
		e.w.u8(1)
		e.value(v.Elem(), path)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			name := join(path, v.Type().Field(i).Name)
			if v.Type() == typeRetention && v.Type().Field(i).Name == "CheckpointAccepts" {
				e.acceptances(name)
				continue
			}
			e.value(v.Field(i), name)
		}
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			e.w.u8(uint8(v.Index(i).Uint()))
		}
	case reflect.String:
		e.w.u32(uint32(v.Len()))
		e.w.raw([]byte(v.String()))
	case reflect.Slice:
		e.w.u32(uint32(v.Len()))
		if v.Type().Elem().Kind() == reflect.Uint8 {
			e.w.raw(v.Bytes())
			return
		}
		for i := 0; i < v.Len(); i++ {
			e.value(v.Index(i), path+"["+strconv.Itoa(i)+"]")
		}
	default:
		e.scalar(v, path)
	}
}

func (e *tEncoder) scalar(v reflect.Value, path string) {
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			e.w.u8(1)
		} else {
			e.w.u8(0)
		}
	case reflect.Uint8:
		e.w.u8(uint8(v.Uint()))
	case reflect.Uint16:
		e.w.u16(uint16(v.Uint()))
	case reflect.Uint32:
		e.w.u32(uint32(v.Uint()))
	case reflect.Uint64:
		e.w.u64(v.Uint())
	case reflect.Int64:
		e.w.u64(uint64(v.Int()))
	default:
		e.err = errorf(ErrValue, "%s: unsupported schema type %s", path, v.Type())
	}
}

// decodeInherited decodes the body of an inherited kind.
func decodeInherited(r *reader, ctx *frameContext) (*Inherited, error) {
	kind := ctx.header.Kind
	inh := &Inherited{}
	if identityPrefixed(kind) {
		id := r.requestID2(ctx.header.Minor)
		inh.Identity = &id
	}
	if r.err != nil {
		return nil, r.err
	}
	inh.Body = decodeT(r, inheritedTypes[kind], ctx.header.Minor, ctx, "", false)
	if r.err != nil {
		return nil, r.err
	}
	if err := checkIdentityPrefix(inh); err != nil {
		return nil, err
	}
	return inh, nil
}

func (inh *Inherited) encode(kind, minor uint16) ([]byte, error) {
	t := reflect.TypeOf(inh.Body.Value)
	if want, ok := inheritedTypes[kind]; !ok || t != want {
		return nil, errorf(ErrValue, "body type %v for record kind %d", t, kind)
	}
	if identityPrefixed(kind) != (inh.Identity != nil) {
		return nil, errorf(ErrValue, "identity prefix presence for record kind %d", kind)
	}
	w := &writer{}
	if inh.Identity != nil {
		b, err := inh.Identity.Encode(minor)
		if err != nil {
			return nil, err
		}
		w.raw(b)
	}
	b, err := encodeT(inh.Body, minor, "")
	if err != nil {
		return nil, err
	}
	w.raw(b)
	return w.b, nil
}

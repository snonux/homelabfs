package tornwitness

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Question asks who names frame Sequence of Stream, or a later one.
type Question struct {
	Stream   record.OriginStream
	Sequence uint64
}

// streamSize is the length of a stream in canonical bytes; its position follows directly
// in every frame header and every reference.
const streamSize = 6*16 + 8

func streamBytes(s record.OriginStream) []byte {
	b := make([]byte, 0, streamSize)
	for _, id := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		b = append(b, id[:]...)
	}
	b = binary.BigEndian.AppendUint64(b, s.Epoch)
	return append(append(b, s.Origin[:]...), s.Journal[:]...)
}

var (
	streamType = reflect.TypeFor[record.OriginStream]()
	bytesType  = reflect.TypeFor[[]byte]()
)

// positions says which fields of a type with a stream of its own count frames of that
// stream. An empty list: the type names the stream and no frame. A type that is not here
// counts as naming a later frame (names.value), so a new one cannot be missed.
var positions = map[reflect.Type][]string{
	reflect.TypeFor[record.NormalRef]():           {"Sequence"},
	reflect.TypeFor[record.NormalRecord]():        {"Sequence"},
	reflect.TypeFor[record.NormalGrant]():         {},
	reflect.TypeFor[record.NormalBarrier]():       {},
	reflect.TypeFor[record.TxnSlot]():             {},
	reflect.TypeFor[record.MemoryAcceptance]():    {"DurableThrough"},
	reflect.TypeFor[record.SourceCoverage]():      {"Through"},
	reflect.TypeFor[record.NormalFrontier]():      {"Received", "Durable"},
	reflect.TypeFor[record.TornTail]():            {"Sequence"},
	reflect.TypeFor[record.LossSuffix]():          {"After"},
	reflect.TypeFor[record.PreservedCopy]():       {"Through"},
	reflect.TypeFor[record.StreamStart]():         {"Start"},
	reflect.TypeFor[record.SourceRelease]():       {"Through"},
	reflect.TypeFor[record.SnapshotFloor]():       {"Floor"},
	reflect.TypeFor[record.SourceCut]():           {"Through"},
	reflect.TypeFor[record.ArchiveRef]():          {"Last"},
	reflect.TypeFor[record.RetentionPin]():        {"From"},
	reflect.TypeFor[logicalview.Stage]():          {},
	reflect.TypeFor[logicalview.SourceFrontier](): {"Received", "Durable"},
}

// names collects what one file says about the stream of a question.
type names struct {
	q       Question
	stream  []byte
	highest uint64   // the highest frame named below q.Sequence
	found   []string // each says how a frame at or past it is named
}

func newNames(q Question) *names { return &names{q: q, stream: streamBytes(q.Stream)} }

func (n *names) at(what string, sequence uint64) {
	if sequence < n.q.Sequence {
		n.highest = max(n.highest, sequence)
		return
	}
	n.found = append(n.found, fmt.Sprintf("%s names frame %d", what, sequence))
}

// frame takes a whole normal frame. A frame that does not decode is an error.
func (n *names) frame(raw []byte) error {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	if n.mentions(raw) { // the format has every ID in its own 16 bytes
		n.value(reflect.ValueOf(r))
	}
	return nil
}

func (n *names) mentions(raw []byte) bool { return bytes.Contains(raw, n.q.Stream.Journal[:]) }

// walk takes any decoded value.
func (n *names) walk(v any) { n.value(reflect.ValueOf(v)) }

func (n *names) value(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			n.value(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		n.list(v)
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			n.value(it.Key())
			n.value(it.Value())
		}
	case reflect.Struct:
		n.structure(v)
	default: // numbers, texts and flags name no stream
	}
}

func (n *names) list(v reflect.Value) {
	if v.Type().Elem().Kind() == reflect.Uint8 {
		if v.Kind() == reflect.Slice {
			n.enclosed(v.Convert(bytesType).Bytes())
		}
		return
	}
	for i := range v.Len() {
		n.value(v.Index(i))
	}
}

func (n *names) structure(v reflect.Value) {
	t := v.Type()
	for i := range t.NumField() {
		f := v.Field(i)
		if f.Type() != streamType {
			n.value(f)
			continue
		}
		if !bytes.Equal(streamBytes(f.Interface().(record.OriginStream)), n.stream) {
			continue
		}
		counted, known := positions[t]
		if !known {
			n.found = append(n.found, fmt.Sprintf("a %s names the journal in a way that this version does not know", t))
		}
		for _, name := range counted {
			n.at("a "+t.Name(), v.FieldByName(name).Uint())
		}
	}
}

// enclosed takes bytes within a value: a frame, or something without a type here.
func (n *names) enclosed(raw []byte) {
	if n.mentions(raw) {
		n.loose("enclosed data", raw)
	}
}

// loose takes bytes that are a whole frame, or of an unknown form.
func (n *names) loose(what string, raw []byte) {
	if n.frame(raw) != nil {
		n.opaque(what, raw)
	}
}

// opaque takes bytes of an unknown form. Where the whole stream stands, the 8 bytes behind
// it count as a frame's sequence, as they are in each header and reference. Only a grant
// has the origin's own launch there: it names the stream and no frame. The journal's ID in
// any other place, or as text, counts as naming a later frame.
func (n *names) opaque(what string, raw []byte) {
	for rest := raw; ; {
		at := bytes.Index(rest, n.q.Stream.Journal[:])
		if at < 0 {
			break
		}
		end := at + len(n.q.Stream.Journal)
		if end < streamSize || !bytes.Equal(rest[end-streamSize:end], n.stream) || len(rest) < end+8 {
			n.found = append(n.found, what+" names the journal in a way that this version does not know")
			return
		}
		if !bytes.HasPrefix(rest[end:], n.q.Stream.Origin[:]) {
			n.at(what, binary.BigEndian.Uint64(rest[end:]))
		}
		rest = rest[end:]
	}
	for _, text := range journalTexts(n.q.Stream.Journal) {
		if bytes.Contains(raw, []byte(text)) {
			n.found = append(n.found, what+" names the journal as text")
			return
		}
	}
}

// journalTexts are the forms in which a text file of this software has an ID: its name,
// its digits alone, and the list of numbers that encoding/json makes of an array.
func journalTexts(id record.UUID) []string {
	list := make([]string, 0, len(id))
	for _, b := range id {
		list = append(list, strconv.Itoa(int(b)))
	}
	return []string{id.String(), strings.ReplaceAll(id.String(), "-", ""), strings.Join(list, ",")}
}

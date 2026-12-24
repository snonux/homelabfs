package tornwitness

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/vfs"
)

func id(n byte) record.UUID { return record.UUID{0: n, 6: 0x40, 8: 0x80, 15: n} }

func streamBy(origin, journal byte) record.OriginStream {
	return record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 7, Origin: id(origin), Journal: id(journal)}
}

const asked = 6

var torn = streamBy(10, 20)

func question() Question { return Question{Stream: torn, Sequence: asked} }

func encode(t *testing.T, s record.OriginStream, n uint64, payload any) []byte {
	t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n, Operation: id(90), Creator: record.Launch{Node: s.Origin, Incarnation: id(91)}, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func plainFrame(t *testing.T, s record.OriginStream, n uint64) []byte {
	t.Helper()
	if n > 1 {
		return encode(t, s, n, record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}})
	}
	return encode(t, s, n, record.OriginOpen{Segment: id(70), MaximumBytes: 1024})
}

// frontier is a frame that says that n frames of torn are durable.
func frontier(t *testing.T, s record.OriginStream, at, n uint64) []byte {
	return encode(t, s, at, record.NormalFrontier{Stream: torn, Received: n, Durable: n})
}

type disk struct {
	*vfs.Simulator
	t *testing.T
}

func newDisk(t *testing.T) disk {
	t.Helper()
	s, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return disk{s, t}
}

func (d disk) put(name string, data []byte) {
	d.t.Helper()
	parent := ""
	for _, part := range strings.Split(path.Dir(name), "/") {
		parent = path.Join(parent, part)
		if err := d.Mkdir(d.t.Context(), parent, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			d.t.Fatal(err)
		}
	}
	f, err := d.Open(d.t.Context(), name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		d.t.Fatal(err)
	}
	if _, err := f.WriteAt(d.t.Context(), data, 0); err != nil && len(data) > 0 {
		d.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		d.t.Fatal(err)
	}
}

func fileOf(tree string, s record.OriginStream, base string) string {
	return tree + strings.TrimPrefix(segment.OriginDirectory(s), "origin-v3") + "/" + base
}

func frameName(n uint64) string {
	return "s" + strings.Repeat("0", 19) + string(rune('0'+n)) + ".hfsn"
}

// copyOf puts frames 1..n of s into tree.
func (d disk) copyOf(tree string, s record.OriginStream, n uint64) {
	for i := uint64(1); i <= n; i++ {
		d.put(fileOf(tree, s, frameName(i)), plainFrame(d.t, s, i))
	}
}

func (d disk) scan(own *segment.OwnCutEnd, extra ...Extra) (Result, error) {
	return Scan(d.t.Context(), d.Simulator, question(), own, extra...)
}

func (d disk) want(why string, clear bool, own *segment.OwnCutEnd, extra ...Extra) Result {
	d.t.Helper()
	r, err := d.scan(own, extra...)
	if err != nil || r.Clear() != clear {
		d.t.Fatalf("%s: clear %v, want %v: %+v, %v", why, r.Clear(), clear, r, err)
	}
	return r
}

// refTo is a reference to frame n of the journal in question, as a record has it.
func refTo(t *testing.T, n uint64) []byte {
	t.Helper()
	raw, err := record.EncodeNormalRef(record.NormalRef{Stream: torn, Sequence: n, Creator: record.Launch{Node: torn.Origin, Incarnation: id(91)}, Kind: 1, SHA256: record.Hash{1}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// places are the ways in which a peer's disk can name the frame.
func places(peer record.OriginStream) map[string]func(*testing.T, disk) {
	whole := func(t *testing.T) []byte { return plainFrame(t, torn, asked) }
	return map[string]func(*testing.T, disk){
		"the frame itself":           func(t *testing.T, d disk) { d.put(fileOf("replica-v3", torn, frameName(asked)), whole(t)) },
		"the beginning of it":        func(t *testing.T, d disk) { d.put(fileOf("replica-v3", torn, frameName(asked)), whole(t)[:9]) },
		"nothing of it but its name": func(t *testing.T, d disk) { d.put(fileOf("replica-v3", torn, frameName(asked)), nil) },
		"the beginning, set aside": func(t *testing.T, d disk) {
			d.put("replica-v3/torn-evidence"+strings.TrimPrefix(segment.OriginDirectory(torn), "origin-v3")+"/s00000000000000000006.ab.partial", whole(t)[:9])
		},
		"a checkpoint": func(t *testing.T, d disk) {
			d.put(fileOf("origin-v3", peer, frameName(4)), frontier(t, peer, 4, asked))
		},
		"a checkpoint that was cut": func(t *testing.T, d disk) {
			raw := frontier(t, peer, 4, asked)
			d.put(fileOf("origin-v3", peer, frameName(4)), raw[:len(raw)-5])
		},
		"a quarantined frame": func(t *testing.T, d disk) { d.put(fileOf("replica-quarantine-v3", torn, "q1"), whole(t)) },
		"a gated part":        func(t *testing.T, d disk) { d.put("replica-gated-v3/part", append([]byte("head"), refTo(t, asked)...)) },
		"a spool file":        func(t *testing.T, d disk) { d.put("origin-spool-v3/tmp", refTo(t, asked+1)) },
		"an intent as text":   func(t *testing.T, d disk) { d.put("origin-reclaim-v3/reclaim-1", []byte(torn.Journal.String())) },
		"a seal over it": func(t *testing.T, d disk) {
			raw := make([]byte, 80)
			binary.BigEndian.PutUint64(raw[32:], asked)
			d.put(fileOf("replica-v3", torn, "x00000000000000000000.seal"), raw)
		},
		"a file beside the checkpoints": func(t *testing.T, d disk) { d.put("closure-v3/a/b/tmp-1", refTo(t, asked)) },
		"the journal in another place":  func(t *testing.T, d disk) { d.put("origin-spool-v3/tmp", append([]byte{1}, torn.Journal[:]...)) },
		"JSON": func(t *testing.T, d disk) {
			d.put("origin-spool-v3/tmp", []byte("["+journalTexts(torn.Journal)[2]+"]"))
		},
	}
}

// A peer that has the journal up to the frame before, and says so, names nothing. One
// frame more in any of these places is a finding.
func TestScanFindsTheFrameWhereverItIsNamed(t *testing.T) {
	peer := streamBy(11, 21)
	base := func(t *testing.T) disk {
		d := newDisk(t)
		d.copyOf("replica-v3", torn, asked-1)
		d.copyOf("origin-v3", peer, 2)
		d.put(fileOf("origin-v3", peer, frameName(3)), frontier(t, peer, 3, asked-1))
		return d
	}
	if r := base(t).want("the frames before it", true, nil); r.Held != asked-1 || r.Named != asked-1 || r.Frames != asked+2 {
		t.Fatalf("%+v", r)
	}
	for name, put := range places(peer) {
		t.Run(name, func(t *testing.T) {
			d := base(t)
			put(t, d)
			d.want(name, false, nil)
		})
	}
	d := base(t)
	d.want("a record beside the root", false, nil, Extra{Name: "book", Data: append(refTo(t, 1), refTo(t, asked)...)})
	if r := d.want("an older record beside the root", true, nil, Extra{Name: "book", Data: append(refTo(t, 1), refTo(t, 3)...)}); r.Files != uint64(asked+3) {
		t.Fatalf("%+v", r)
	}
}

// On the origin's own disk the cut end, and what an earlier run kept of it, is no finding.
// Another frame set aside is one.
func TestScanOfTheOriginsDisk(t *testing.T) {
	d := newDisk(t)
	d.copyOf("origin-v3", torn, asked-1)
	d.put(fileOf("origin-v3", torn, frameName(asked)), plainFrame(t, torn, asked)[:150])
	end, err := segment.FindOwnCutEnd(t.Context(), d.Simulator, torn, segment.OriginLimits{})
	if err != nil || end == nil {
		t.Fatalf("%+v, %v", end, err)
	}
	if r := d.want("the cut end", true, end); r.Held != asked-1 {
		t.Fatalf("%+v", r)
	}
	d.put(end.Path, end.Bytes)
	d.put(strings.TrimSuffix(end.Path, "partial")+"0123.json", []byte(StreamText(torn)))
	d.want("kept by an earlier run", true, end)
	d.want("the same disk, asked as another node's", false, nil)
	d.put(segment.TornEvidenceDirectory(torn)+"/s00000000000000000006.ff.partial", end.Bytes[:20])
	d.want("another end of the same frame", false, end)
}

// What cannot be read, decoded or placed gives no answer.
func TestScanRefusesWhatItCannotRead(t *testing.T) {
	peer := streamBy(11, 21)
	flipped := plainFrame(t, peer, 2)
	flipped[len(flipped)-1] ^= 1
	for name, put := range map[string]func(disk){
		"a bad last frame":         func(d disk) { d.put(fileOf("origin-v3", peer, frameName(2)), flipped) },
		"a cut frame within":       func(d disk) { d.put(fileOf("origin-v3", peer, frameName(1)), flipped[:100]) },
		"a gap":                    func(d disk) { d.put(fileOf("origin-v3", peer, frameName(5)), plainFrame(t, peer, 5)) },
		"a gap before a cut frame": func(d disk) { d.put(fileOf("origin-v3", peer, frameName(5)), plainFrame(t, peer, 5)[:100]) },
		"a frame of elsewhere":     func(d disk) { d.put(fileOf("origin-v3", peer, frameName(4)), plainFrame(t, peer, 5)) },
		"a trimmed journal": func(d disk) {
			d.put(fileOf("origin-v3", streamBy(11, 22), frameName(3)), plainFrame(t, streamBy(11, 22), 3))
		},
		"a seal alone": func(d disk) {
			d.put(fileOf("origin-v3", streamBy(11, 22), "x00000000000000000000.seal"), make([]byte, 80))
		},
		"a bad anchor":         func(d disk) { d.put(fileOf("origin-v3", peer, "a00000000000000000001.anchor"), []byte("no")) },
		"a foreign name":       func(d disk) { d.put(fileOf("origin-v3", peer, "notes"), nil) },
		"frames in no journal": func(d disk) { d.put("origin-v3/"+frameName(1), plainFrame(t, peer, 1)) },
		"an unknown tree":      func(d disk) { d.put("origin-v4/x", nil) },
		"a bad manifest":       func(d disk) { d.put("closure-v3/a/b/manifest-00", []byte("no")) },
		"a bad archive":        func(d disk) { d.put("closure-v3/a/b/artifact-00", []byte("HFSNARCH")) },
		"a bad claims file":    func(d disk) { d.put("closure-v3/a/b/artifact-00", []byte("HFSNCLMS")) },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDisk(t)
			d.copyOf("origin-v3", peer, 3)
			d.want("before", true, nil)
			put(d)
			if r, err := d.scan(nil); !errors.Is(err, ErrUnread) {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
	d := newDisk(t)
	d.copyOf("origin-v3", peer, 3)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Scan(ctx, d.Simulator, question(), nil); err == nil {
		t.Fatal("a scan that was stopped answers")
	}
}

// The journal in question may be trimmed: what it lost is older than the frame.
func TestScanOfATrimmedCopyOfTheJournal(t *testing.T) {
	d := newDisk(t)
	d.put(fileOf("replica-v3", torn, frameName(4)), plainFrame(t, torn, 4))
	d.want("frames 1 to 3 are gone", true, nil)
}

// Every type of a record, a manifest or a baseline that has a stream is in the table with
// fields that it has, so that a new one is looked at here before it can hide a frame.
func TestEveryTypeWithAStreamIsKnown(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var visit func(reflect.Type)
	visit = func(u reflect.Type) {
		if seen[u] {
			return
		}
		seen[u] = true
		switch u.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			visit(u.Elem())
		case reflect.Map:
			visit(u.Key())
			visit(u.Elem())
		case reflect.Struct:
			for i := range u.NumField() {
				if f := u.Field(i); f.Type == streamType {
					if _, ok := positions[u]; !ok {
						t.Errorf("%s names a stream and is not in positions", u)
					}
				} else {
					visit(f.Type)
				}
			}
		}
	}
	for _, payload := range record.NormalPayloads() {
		visit(reflect.TypeOf(payload))
	}
	for _, v := range []any{record.NormalRecord{}, record.ClosureCheckpoint{}, logicalview.RecoveryState{}, logicalview.Claim{}, baseline.Range{}} {
		visit(reflect.TypeOf(v))
	}
	for u, fields := range positions {
		if !seen[u] {
			t.Errorf("%s is in positions and in no record", u)
		}
		for _, name := range fields {
			if f, ok := u.FieldByName(name); !ok || f.Type.Kind() != reflect.Uint64 {
				t.Errorf("%s has no number %s", u, name)
			}
		}
	}
}

// Each type counts at the frame, not before it; a type that nobody listed counts always.
func TestNamesOfEachType(t *testing.T) {
	for u, fields := range positions {
		for _, field := range append([]string{""}, fields...) {
			for sequence, want := range map[uint64]bool{asked - 1: false, asked: field != ""} {
				v := reflect.New(u).Elem()
				for i := range u.NumField() {
					if u.Field(i).Type == streamType {
						v.Field(i).Set(reflect.ValueOf(torn))
					}
				}
				if field != "" {
					v.FieldByName(field).SetUint(sequence)
				}
				n := newNames(question())
				n.walk(v.Interface())
				if (len(n.found) > 0) != want {
					t.Errorf("%s.%s = %d: %q", u, field, sequence, n.found)
				}
			}
		}
	}
	n := newNames(question())
	n.walk(struct{ Of record.OriginStream }{torn})
	if len(n.found) != 1 {
		t.Errorf("an unknown type: %q", n.found)
	}
	n = newNames(question())
	n.walk([]any{map[int]*record.NormalRef{1: {Stream: torn, Sequence: asked}}, fsapi.UUID{}})
	if len(n.found) != 1 {
		t.Errorf("within a map: %q", n.found)
	}
	n = newNames(question())
	n.walk(logicalview.Dependency{Bytes: frontier(t, streamBy(11, 21), 2, asked)})
	if len(n.found) == 0 {
		t.Errorf("within bytes: %q", n.found)
	}
}

// Frames that a trim removed can have named the frame. An archive on the same disk has
// them, and it is read like the journal.
func TestScanReadsWhatATrimArchived(t *testing.T) {
	peer := streamBy(11, 21)
	for _, says := range []uint64{asked - 1, asked} {
		d := newDisk(t)
		d.put(fileOf("origin-v3", peer, "x"), nil) // makes the directory
		if err := d.Unlink(t.Context(), fileOf("origin-v3", peer, "x")); err != nil {
			t.Fatal(err)
		}
		src, err := segment.OpenRollingOriginSource(t.Context(), d.Simulator, peer, segment.OriginLimits{Instance: segment.Limits{Segments: 2}})
		if err != nil {
			t.Fatal(err)
		}
		for n, raw := range [][]byte{plainFrame(t, peer, 1), frontier(t, peer, 2, says), plainFrame(t, peer, 3)} {
			if _, err := src.Append(t.Context(), raw); err != nil {
				t.Fatalf("frame %d: %v", n+1, err)
			}
		}
		store, err := closurestore.Open(t.Context(), d.Simulator, id(1), id(5))
		if err != nil {
			t.Fatal(err)
		}
		refs, err := store.Archive(t.Context(), peer, src)
		if err := errors.Join(err, store.Close()); err != nil || len(refs) != 1 {
			t.Fatal(refs, err)
		}
		for n := uint64(1); n <= 2; n++ {
			if err := d.Unlink(t.Context(), fileOf("origin-v3", peer, frameName(n))); err != nil {
				t.Fatal(err)
			}
		}
		d.want("archived", says < asked, nil)
		if err := d.Unlink(t.Context(), closurestore.Root+"/"+id(1).String()+"/"+id(5).String()+"/artifact-"+refs[0].Artifact.Name); err != nil {
			t.Fatal(err)
		}
		if r, err := d.scan(nil); !errors.Is(err, ErrUnread) {
			t.Fatalf("without the archive: %+v, %v", r, err)
		}
	}
}

package daemoncli

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/smokeadapter/ownerlog"
)

// ownFrames are the frames of the one journal that daemon m has of its own, once the last
// change is whole.
func (x *labMounts) ownFrames(m int) [][]byte {
	x.t.Helper()
	files, err := filepath.Glob(filepath.Join(x.configs[m].ControlDir, "normal-journal/origin-v3/*/*/*/*/*/*/*/s*.hfsn"))
	if err != nil || len(files) == 0 {
		x.t.Fatalf("%q, %v", files, err)
	}
	slices.Sort(files)
	var frames [][]byte
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			x.t.Fatal(err)
		}
		frames = append(frames, raw)
	}
	return frames
}

// C's own journal says each change of both clients, as the smoke adapter reads it (package
// ownerlog), and a journal that lacks something, or has something else, says nothing.
func TestOwnerLogOfThreeDaemons(t *testing.T) {
	x := startLabMounts(t)
	file := x.create(0, "file") // slot 2: C's own first change is slot 1
	if st := x.write(2, file, "content"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	x.create(2, "other")
	at := x.auth.Volumes[0]
	want := ownerlog.Range{Stream: record.OriginStream{Cluster: x.auth.Cluster, Volume: at.Volume, Generation: at.Generation, Configuration: at.Configuration, Epoch: at.Epoch}, From: 1, To: 4}
	var frames [][]byte
	var changes []record.Mutation
	err := ownerlog.ErrNotYet
	for end := time.Now().Add(20 * time.Second); errors.Is(err, ownerlog.ErrNotYet) && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		frames = x.ownFrames(2)
		first, derr := record.DecodeNormal(frames[0])
		if derr != nil {
			t.Fatal(derr)
		}
		want.Stream.Origin = first.Stream.Origin
		changes, err = ownerlog.Changes(slices.Concat(frames...), want)
	}
	if err != nil || len(changes) != 3 {
		t.Fatalf("%d changes, %v", len(changes), err)
	}
	if w, ok := changes[1].Intent.Arguments.(record.Write); !ok || string(w.Data) != "content" {
		t.Errorf("the second is %+v", changes[1].Intent)
	}
	for i, name := range map[int]string{0: "file", 2: "other"} {
		if e := changes[i].Redo.Entries; len(e) != 1 || e[0].Name != name {
			t.Errorf("change %d has the names %+v, want %s", i, e, name)
		}
	}
	if all, err := ownerlog.Changes(slices.Concat(frames...), ownerlog.Range{Stream: want.Stream, To: 4}); err != nil || len(all) != 4 {
		t.Errorf("from the beginning: %d, %v", len(all), err)
	}

	// kindAt is the last frame of a kind.
	kindAt := func(kind uint16) int {
		for i := len(frames) - 1; i >= 0; i-- {
			if binary.BigEndian.Uint16(frames[i][12:]) == kind {
				return i
			}
		}
		t.Fatalf("no frame of kind %d", kind)
		return 0
	}
	const choice, result = record.NormalChoiceKind, record.NormalResultKind
	cut := func(at int) [][]byte { return slices.Clone(frames[:at]) }
	for name, c := range map[string]struct {
		frames [][]byte
		change func(*ownerlog.Range)
		yet    bool
		want   string
	}{
		"no frames":              {nil, nil, true, "slot 1, the one before"},
		"no choice yet":          {cut(kindAt(choice)), nil, true, "slot 4 of 4"},
		"no result yet":          {cut(kindAt(result)), nil, true, "slot 4 of 4"},
		"half a frame":           {append(cut(kindAt(result)-1), frames[kindAt(result)-1][:40]), nil, true, "ends within"},
		"a slot of nobody":       {frames, func(r *ownerlog.Range) { r.To = 5 }, true, "slot 5 of 5"},
		"a frame is missing":     {slices.Delete(slices.Clone(frames), 5, 6), nil, false, "it has the number 7"},
		"a frame twice":          {slices.Insert(slices.Clone(frames), 5, frames[4]), nil, false, "it has the number 5"},
		"one byte is another":    {append(cut(kindAt(result)), flipped(frames[kindAt(result)])), nil, false, "CRC32C"},
		"an envelope of nothing": {append(slices.Clone(frames), make([]byte, 24)), nil, false, "one of 0 bytes"},
		"A's journal":            {x.ownFrames(0), nil, false, "it is of stream"},
		"another epoch":          {frames, func(r *ownerlog.Range) { r.Stream.Epoch++ }, false, "it is of stream"},
		"another volume":         {frames, func(r *ownerlog.Range) { r.Stream.Volume[0]++ }, false, "it is of stream"},
		"no slots":               {frames, func(r *ownerlog.Range) { r.From = 4 }, false, "no slots"},
	} {
		r := want
		if c.change != nil {
			c.change(&r)
		}
		got, err := ownerlog.Changes(slices.Concat(c.frames...), r)
		if err == nil || got != nil || errors.Is(err, ownerlog.ErrNotYet) != c.yet || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %d changes, %v; want %q", name, len(got), err, c.want)
		}
	}
}

func flipped(frame []byte) []byte {
	out := slices.Clone(frame)
	out[len(out)-20] ^= 1
	return out
}

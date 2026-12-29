package smokeadapter

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The probe is content in every step, but the owner kept other bytes: no step passes.
func TestOwnerKeptOtherBytes(t *testing.T) {
	t.Parallel()
	for operation := range probeChecks {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			if operation == "L04" && os.Geteuid() != 0 {
				t.Skip("NOT TESTED: other identities need root")
			}
			m := writing(t, "")
			m.file(t, "keeps", strings.Repeat("\x00", 4096))
			r, err := m.step(t, operation)
			if err != nil || r.Success || slices.Contains(r.Checks, contentCheck[operation]) || !strings.Contains(r.Message, "f0 journal: ") || !strings.Contains(r.Message, "on the owner is no database") && !strings.Contains(r.Message, "the owner kept {") {
				t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
			}
		})
	}
}

// A name that an NFS client makes of a removed open file gets time to go, and no more than that.
func TestOwnerKeepsAnNFSName(t *testing.T) {
	t.Parallel()
	m := writing(t, "\nplain = Probe.semantics\ndef more(self):\n    plain(self)\n    open('.nfs0001', 'x').close()\nProbe.semantics = more\n")
	r, err := m.step(t, "L03")
	n := 0
	for _, s := range m.sent(t) {
		if s == "journal" {
			n++
		}
	}
	if err != nil || r.Success || !strings.Contains(r.Message, errInFlight.Error()) || n != 3 {
		t.Errorf("%d tries: %q, %v", n, r.Message, err)
	}
}

// journalOf is what the owner's script prints after L03, with the positions around that step.
func journalOf(t *testing.T) (out []byte, from, to *admin.Position, o operation) {
	t.Helper()
	m := writing(t, "")
	position := func() *admin.Position {
		var p admin.Position
		raw, err := os.ReadFile(m.path("position"))
		must(t, err)
		must(t, json.Unmarshal(raw, &p))
		return &p
	}
	from = position()
	if r, err := m.step(t, "L03"); err != nil || !r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	files, err := filepath.Glob(m.path(volumeAt, "volume/source/segments/*/*/*/*/owner/*.hfj"))
	must(t, err)
	slices.Sort(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		must(t, err)
		out = append(fmt.Appendf(out, "./a.hfj %d\n", len(raw)), raw...)
	}
	return append(out, '\n'), from, position(), m.recorded(t)
}

// frames takes a journal apart; change gets each frame and returns what comes in its place.
func frames(t *testing.T, out []byte, change func(record.Record, []byte) []byte) []byte {
	t.Helper()
	var made []byte
	for len(out) > 1 {
		data, rest, err := oneSegment(out)
		must(t, err)
		out = rest
		var kept []byte
		for len(data) != 0 {
			size := binary.BigEndian.Uint32(data[20:])
			f, err := record.Decode(data[:size])
			must(t, err)
			kept = append(kept, change(f, data[:size])...)
			data = data[size:]
		}
		made = append(fmt.Appendf(made, "./a.hfj %d\n", len(kept)), kept...)
	}
	return append(made, '\n')
}

func TestReplayRefusals(t *testing.T) {
	t.Parallel()
	out, from, to, o := journalOf(t)
	kept, err := replay(out, from, to, o)
	if err != nil || o.matches(kept) != nil {
		t.Fatalf("%v, %v, %v", kept, err, o.matches(kept))
	}
	at := func(p *admin.Position, by int) *admin.Position {
		q := *p
		q.Sequence += uint64(by)
		return &q
	}
	other := *to
	other.Volume = from.Generation
	restarted := *from
	restarted.Epoch++
	last := func(kind func(any) bool) uint64 {
		var n uint64
		frames(t, out, func(f record.Record, raw []byte) []byte {
			if kind(f.Payload) {
				n = f.Header.Sequence
			}
			return raw
		})
		return n
	}
	commit := last(func(p any) bool { _, ok := p.(record.Commit); return ok })
	write := last(func(p any) bool {
		m, ok := p.(record.Mutation)
		_, w := m.Intent.Arguments.(record.Write)
		return ok && w
	})
	// instead encodes a changed frame anew, so its own checksum is right.
	instead := func(n uint64, change func(*record.Record)) []byte {
		return frames(t, out, func(f record.Record, raw []byte) []byte {
			if f.Header.Sequence != n {
				return raw
			}
			change(&f)
			again, err := record.Encode(f)
			must(t, err)
			return again
		})
	}
	without := func(n uint64) []byte {
		return frames(t, out, func(f record.Record, raw []byte) []byte {
			if f.Header.Sequence == n {
				return nil
			}
			return raw
		})
	}
	flipped := slices.Clone(out)
	flipped[len(flipped)-40] ^= 1
	for name, tc := range map[string]struct {
		out      []byte
		from, to *admin.Position
		want     string
	}{
		"no position before":     {out, nil, to, "position went"},
		"no position after":      {out, from, nil, "position went"},
		"nothing was written":    {out, to, to, "position went"},
		"another epoch":          {out, &restarted, to, "position went"},
		"another volume":         {out, func() *admin.Position { p := *from; p.Volume = other.Volume; return &p }(), &other, "is of volume"},
		"the daemon is further":  {out, from, at(to, 1), "ends before frame"},
		"begins after its mkdir": {out, at(from, 5), to, "outside its directory"},
		"begins too early":       {without(from.Sequence + 1), from, to, "is due"},
		"a frame is missing":     {without(write), from, to, "is due"},
		"nothing arrived":        {[]byte("\n"), from, to, "ends before frame"},
		"no segment line":        {[]byte("rubbish\n\n"), from, to, "did not arrive whole"},
		"cut":                    {out[:len(out)-100], from, to, "did not arrive whole"},
		"a bit is wrong":         {flipped, from, to, "frame of the journal"},
		"another write is committed": {instead(write, func(f *record.Record) {
			m := f.Payload.(record.Mutation)
			w := m.Intent.Arguments.(record.Write)
			w.Data = []byte(strings.Repeat("x", len(w.Data)))
			m.Intent.Arguments = w
			f.Payload = m
		}), from, to, "is not in this step or another one"},
		"another commit": {instead(commit, func(f *record.Record) {
			c := f.Payload.(record.Commit)
			c.Mutation.SHA256[0] ^= 1
			f.Payload = c
		}), from, to, "is not in this step or another one"},
	} {
		t.Run(name, func(t *testing.T) {
			kept, err := replay(tc.out, tc.from, tc.to, o)
			wantRefused(t, err, tc.want)
			if kept != nil {
				t.Error(kept)
			}
		})
	}
	// The last change is the mode. Before its mutation the file has another one, and where only
	// its commit is missing the step has not ended.
	before, err := replay(out, from, at(to, int(commit)-2-int(to.Sequence)), o)
	if err != nil || before["b"].Mode != "0600" || kept["b"].Mode == "0600" {
		t.Errorf("%+v before the last mutation, %+v after it, %v", before["b"].said(), kept["b"].said(), err)
	}
	if kept, err := replay(out, from, at(to, int(commit)-1-int(to.Sequence)), o); err == nil || !strings.Contains(err.Error(), "without a commit") {
		t.Errorf("%v, %v", kept, err)
	}
	// The root is the mounted one.
	o.RootFileID++
	if kept, err := replay(out, from, to, o); err == nil || !strings.Contains(err.Error(), "outside its directory") {
		t.Errorf("%v, %v", kept, err)
	}
}

// Each difference of a file from the record is seen.
func TestMatches(t *testing.T) {
	o := operation{Files: []writtenFile{{Name: "f", Size: 1, SHA256: sum([]byte("x")), Owner: &owner{1, 2}, Mode: "0600"}}, Unpredicted: []string{"d"},
		seen: []writtenFile{{Name: "d", Size: 16, SHA256: sum([]byte("SQLite format 3\x00"))}}}
	good := func() map[string]keptFile {
		return map[string]keptFile{"f": {Size: 1, SHA256: sum([]byte("x")), Owner: owner{1, 2}, Mode: "0600", plain: true}, "d": {Size: 16, SHA256: sum([]byte("SQLite format 3\x00")), data: []byte("SQLite format 3\x00"), plain: true}}
	}
	must(t, o.matches(good()))
	for name, change := range map[string]func(map[string]keptFile, keptFile){
		"size":     func(k map[string]keptFile, f keptFile) { f.Size = 2; k["f"] = f },
		"content":  func(k map[string]keptFile, f keptFile) { f.SHA256 = sum(nil); k["f"] = f },
		"owner":    func(k map[string]keptFile, f keptFile) { f.Owner.UID = 3; k["f"] = f },
		"group":    func(k map[string]keptFile, f keptFile) { f.Owner.GID = 3; k["f"] = f },
		"mode":     func(k map[string]keptFile, f keptFile) { f.Mode = "0644"; k["f"] = f },
		"kind":     func(k map[string]keptFile, f keptFile) { f.plain = false; k["f"] = f },
		"missing":  func(k map[string]keptFile, _ keptFile) { delete(k, "f") },
		"one more": func(k map[string]keptFile, f keptFile) { k["g"] = f },
		"database": func(k map[string]keptFile, f keptFile) { k["d"] = f },
		"database that the client did not read": func(k map[string]keptFile, _ keptFile) {
			d := k["d"]
			d.SHA256 = sum(nil)
			k["d"] = d
		},
		"longer database": func(k map[string]keptFile, _ keptFile) { d := k["d"]; d.Size++; k["d"] = d },
	} {
		k := good()
		change(k, k["f"])
		if err := o.matches(k); err == nil || errors.Is(err, errInFlight) {
			t.Errorf("%s: %v", name, err)
		}
	}
	k := good()
	k[".nfs1"] = k["f"]
	if err := o.matches(k); !errors.Is(err, errInFlight) {
		t.Error(err)
	}
}

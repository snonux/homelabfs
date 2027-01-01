package diskfill

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// neverServed puts a successor on the disks of A and B: B is the sequencer, in launch 31, and C the partner. Both have the frame that they wrote before the
// commit, B also that of its launch 41, which joined since, and nobody served. It gives the input for a new disk of C: B's disk is --a, and A's is --b.
func (w *world) neverServed() Input {
	w.t.Helper()
	next := w.authority
	next.Sequencer, next.OwnerPartner = record.Launch{Node: id(nodeB), Incarnation: id(31)}, record.Launch{Node: id(nodeC), Incarnation: id(33)}
	next.Volumes = []record.NormalVolume{w.authority.Volumes[0]}
	next.Volumes[0].Epoch++
	next.FenceLineage = append([]record.Hash{w.authority.FenceLineage[0]}, record.Hash{2})
	hash := w.must(record.NormalAuthorityHash(next)).(record.Hash)
	seen := w.must(record.EncodeSeenActivation(record.SeenActivation{Attempt: id(50), Authority: hash, Manifest: record.Hash{1}, Lineage: []record.Hash{w.hash}, Revision: 9,
		Sequencer: next.Sequencer, Partner: next.OwnerPartner})).([]byte)
	for _, name := range []string{"a", "b"} {
		w.successor(name, next, hash, seen)
	}
	w.authority, w.hash = next, hash
	w.launch("b", nodeB, 31)
	w.launch("b", nodeB, 41)
	w.join("b", nodeB, 31, 1)
	w.join("b", nodeC, 33, 2)
	w.join("b", nodeB, 41, 3)
	w.has("b", under(nodeB, 31), w.frame(under(nodeB, 31), 31, 1))
	w.has("a", under(nodeB, 31), w.frame(under(nodeB, 31), 31, 1))
	in := w.newDisk()
	in.A, in.B = w.dirs["b"], w.dirs["a"]
	return in
}

func (w *world) successor(name string, next record.NormalAuthority, hash record.Hash, seen []byte) {
	w.t.Helper()
	sum := sha256.Sum256(seen)
	w.put(name, filepath.Base(normalnode.SuccessorName("/authority", hash)), w.must(record.EncodeNormalAuthority(next)).([]byte))
	w.put(name, fmt.Sprintf("authority.base-%x", hash[:]), w.base(hash))
	w.put(name, "authority.activation", append(append([]byte{}, seen...), sum[:]...))
}

// base is what the successor hash began with: the files of a volume in which nobody ever wrote. A view of it needs the journals of a whole takeover, so
// this writes the file by its format. The digest is the one that ReadBase makes of it.
func (w *world) base(hash record.Hash) []byte {
	w.t.Helper()
	files, _, err := normalnode.EmptyBaseline{MaxBytes: 1 << 20, Shared: true}.BaselineFor(w.t.Context(), w.authority)
	w.ok(err)
	f := struct {
		Successor, Digest record.Hash
		Old               []byte
		Inherited         logicalview.Inherited
	}{Successor: hash, Old: w.must(record.EncodeNormalAuthority(w.authority)).([]byte), Inherited: logicalview.Inherited{Files: files}}
	for range 2 {
		out := bytes.NewBufferString("HOMELABFS-SUCCESSOR-BASE/1\n")
		w.ok(gob.NewEncoder(out).Encode(f))
		sum := sha256.Sum256(out.Bytes())
		raw := append(out.Bytes(), sum[:]...)
		_, err := nextview.ReadBase(raw, hash)
		if err == nil {
			return raw
		}
		_, says, ok := strings.Cut(err.Error(), "it has the view ")
		if !ok {
			w.t.Fatal(err)
		}
		digest, err := hex.DecodeString(strings.Split(says, ",")[0])
		w.ok(err)
		copy(f.Digest[:], digest)
	}
	w.t.Fatal("no base")
	return nil
}

// under is the journal of a launch under that successor.
func under(node, launch byte) record.OriginStream {
	s := stream(node)
	s.Epoch, s.Journal = 8, id(launch)
	return s
}

// The partner of an authority that never served gets what the others have, and its mark says so. A stop behind any write leaves the disk shut.
func TestTheDiskOfAPartnerThatNeverServed(t *testing.T) {
	for stop := 0; ; stop++ {
		w := newWorld(t)
		in, n := w.neverServed(), 0
		p, err := w.fill(in, func(what string) error {
			if n++; n > stop {
				return fmt.Errorf("%s: %w", what, errStop)
			}
			return nil
		})
		if !p.Unserved || p.A != id(nodeB) || p.B != id(nodeA) {
			t.Fatalf("%+v, %v", p, err)
		}
		if err != nil {
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			if err := cluster.CheckNotShut(in.Control); !errors.Is(err, cluster.ErrFilling) {
				t.Fatalf("a daemon would start behind stop %d: %v", stop, err)
			}
			if _, err := w.fill(in, nil); err != nil {
				t.Fatalf("again behind stop %d: %v", stop, err)
			}
		}
		b, e := vfs.NewOS(t.Context(), filepath.Join(w.dirs["older"], journalName))
		w.ok(e)
		src, cut, e := receiver.LookAtCopy(t.Context(), b, under(nodeB, 31), w.limits)
		if e != nil || cut != nil || src.Next() != 2 {
			t.Fatalf("stop %d: the copy: %v, %v", stop, e, cut)
		}
		w.ok(b.Close())
		if told, e := cluster.FilledUnserved(in.Control); e != nil || len(told) != 1 || !told[fmt.Sprintf("%x", w.hash[:])] {
			t.Errorf("stop %d: the mark says %v, %v", stop, told, e)
		}
		if told, e := cluster.FilledUnserved(w.dirs["a"]); e != nil || len(told) != 0 {
			t.Errorf("a disk without a mark: %v, %v", told, e)
		}
		if err == nil {
			break
		}
	}
}

// What can show that it served, or hides whether it did, is refused, and nothing is written.
func TestAPartnerThatMayHaveServed(t *testing.T) {
	work := func(w *world) []byte {
		return w.encode(under(nodeB, 31), 31, 2, record.OriginSeal{Segment: id(70), First: 1, Last: 1, Bytes: 1, SHA256: record.Hash{1}})
	}
	for name, x := range map[string]struct {
		do   func(w *world, in *Input)
		want string
	}{
		"work in B's journal":                {func(w *world, _ *Input) { w.has("b", under(nodeB, 31), work(w)) }, "shows that the volume served"},
		"work in A's copy":                   {func(w *world, _ *Input) { w.has("a", under(nodeB, 31), work(w)) }, "the picture of A is too old"},
		"no frame from before":               {func(w *world, _ *Input) { w.gone("b", under(nodeB, 31)); w.gone("a", under(nodeB, 31)) }, "not known whether the volume served"},
		"B may run on":                       {func(w *world, _ *Input) { w.unjoined("b", 41) }, "may have served since that picture"},
		"A alone knows the start":            {func(w *world, _ *Input) { w.unjoined("b", 41); w.join("a", nodeB, 41, 3) }, "may have served since that picture"},
		"the disks of A and B are exchanged": {func(_ *world, in *Input) { in.A, in.B = in.B, in.A }, "has to be that of node"},
		"no --new-disk":                      {func(_ *world, in *Input) { in.NewDisk = false }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			in := w.neverServed()
			x.do(w, &in)
			before := w.files("older")
			if _, err := w.fill(in, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), x.want) {
				t.Fatalf("%v, want %q", err, x.want)
			}
			if now := w.files("older"); fmt.Sprint(now) != fmt.Sprint(before) {
				t.Errorf("it wrote: %v", now)
			}
		})
	}
}

// gone takes a journal and its copies off a disk.
func (w *world) gone(name string, s record.OriginStream) {
	w.t.Helper()
	for _, dir := range []string{segment.OriginDirectory(s), receiver.CopyDirectory(s)} {
		w.ok(os.RemoveAll(filepath.Join(w.dirs[name], journalName, dir)))
	}
}

// unjoined takes the join records of a launch off a disk.
func (w *world) unjoined(name string, launch byte) {
	w.t.Helper()
	for file := range w.files(name) {
		if strings.HasPrefix(file, "fence-join-v1/") && strings.Contains(file, id(launch).String()) {
			w.ok(os.RemoveAll(filepath.Join(w.dirs[name], file)))
		}
	}
}

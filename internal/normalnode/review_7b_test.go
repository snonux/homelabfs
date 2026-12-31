package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

func mix7b(t *testing.T, seed uint64, loss vfs.LossMode) *pairMix {
	m := &pairMix{keeping: &keeping{powerWorld: newPowerWorld(t, seed, loss)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
	look5cOn(m.powerWorld)
	return m
}

// ofA7b are the frames of A's own journal under old as a power cut leaves them, in their order.
func (k *keeping) ofA7b() (stream record.OriginStream, out [][]byte) {
	k.t.Helper()
	k.disks[roleA].Crash()
	streams, err := EarlierStreams(k.t.Context(), segment.ReadOnly(k.disks[roleA]), k.old, k.old.Sequencer.Node, record.UUID{})
	if err != nil || len(streams) > 1 {
		k.t.Fatalf("%d journals of A: %v", len(streams), err)
	}
	if len(streams) == 0 {
		return stream, nil
	}
	for raw := range review7aFiles(k.powerWorld) {
		if ref, err := record.NormalReference([]byte(raw)); err == nil && ref.Stream == streams[0] {
			out = append(out, []byte(raw))
		}
	}
	slices.SortFunc(out, func(x, y []byte) int {
		a, _ := record.NormalReference(x)
		b, _ := record.NormalReference(y)
		return int(a.Sequence) - int(b.Sequence)
	})
	return streams[0], out
}

// puts7b writes frames as the copy that role keeps.
func (k *keeping) puts7b(role int, stream record.OriginStream, frames [][]byte) {
	k.t.Helper()
	ctx, disk := k.t.Context(), k.disks[role]
	dir, at := receiver.CopyDirectory(stream), ""
	for _, part := range splitPath7b(dir) {
		at = path.Join(at, part)
		if err := disk.Mkdir(ctx, at, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			k.t.Fatal(err)
		}
	}
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			k.t.Fatal(err)
		}
		f, err := disk.Open(ctx, fmt.Sprintf("%s/s%020d.hfsn", dir, ref.Sequence), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			k.t.Fatal(err)
		}
		if _, err := f.WriteAt(ctx, raw, 0); err != nil {
			k.t.Fatal(err)
		}
		if err := errors.Join(f.Sync(ctx), f.Close(), disk.SyncDir(ctx, dir)); err != nil {
			k.t.Fatal(err)
		}
	}
}

func splitPath7b(p string) (out []string) {
	for p != "." && p != "/" && p != "" {
		out = append([]string{path.Base(p)}, out...)
		p = path.Dir(p)
	}
	return out
}

// bothAt7b is the survey as each of B and C makes it: [0] at B, [1] at C.
func (k *keeping) bothAt7b() (out [2]survey.Both, err error) {
	k.t.Helper()
	at, err := k.surveyedAt7b()
	return [2]survey.Both{at[0].Both, at[1].Both}, err
}

// surveyedAt7b is bothAt7b with the two reports.
func (k *keeping) surveyedAt7b() (out [2]bothDisks, err error) {
	k.t.Helper()
	ctx := k.t.Context()
	var sets [2]survey.Set
	var disks [2]survey.Disk
	for i, role := range []int{roleB, roleC} {
		r := k.reportOf(role)
		if _, err := k.journalsOf(role).Journal(ctx, r.own()); err != nil {
			return out, err
		}
		o, err := r.seal(ctx)
		if err != nil {
			return out, err
		}
		d, err := r.read(ctx)
		if err != nil {
			return out, err
		}
		sets[i], disks[i] = o.Set, d.disk
	}
	// asked behind S2, as the controller does: both have all by then
	merged := longest(k.t, disks[0].Journals, disks[1].Journals)
	word := func(_ context.Context, s takeover.Survey) (survey.KeptWord, error) {
		return survey.KeptWordOf(s.Authority, merged)
	}
	s := takeover.Survey{Authority: k.old, Promise: k.promise, Sets: sets[:], Excluded: []record.Launch{k.old.Sequencer}, Missing: []record.Launch{k.old.Sequencer}}
	for _, role := range []int{roleB, roleC} {
		s.Excluded = append(s.Excluded, k.launches[role][:len(k.launches[role])-1]...)
	}
	proven, err := takeover.WithoutSequencer(false, word)(ctx, s)
	if err != nil {
		return out, err
	}
	for i := range 2 {
		o := 1 - i
		said := survey.SaidOf(record.ReportSaid{Selected: disks[o].Selected, Copies: survey.EndsOfCopies(sets[i], copyEnds(k.t, merged))})
		d := disks[i]
		d.Journals = slices.Clone(merged)
		slices.Reverse(d.Journals)
		out[i].Basis, out[i].sets = survey.BasisOf(proven), [2]survey.Set{sets[i], sets[o]}
		if out[i].Disks, out[i].Reports, err = survey.Pair(k.old, d, sets[i], sets[o], said); err != nil {
			return out, err
		}
		if err := out[i].Check(k.old, k.promise); err != nil {
			return out, err
		}
	}
	return out, nil
}

// B and C have copies of A's journal, each up to some place of its own. Both make the same evidence, every answered write is in the
// history, and one with all of A's journal gives what A's disk gives. Red until slotOf knows a phase grant in a fragment.
func TestReview7bCopiesOfAsJournalUpToAnyPlace(t *testing.T) {
	for _, seed := range []uint64{0, 1} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			n, differ := 0, 0
			for at := 41 + int(seed)*5; at < 330; at += 23 {
				for turn := range 3 {
					m := mix7b(t, 9800+seed, vfs.Lose)
					m.power[roleA].at = at
					if !m.begin() {
						t.Fatal("dark")
					}
					m.works(rand.New(rand.NewPCG(seed, 7)), 8)
					m.over(t)
					stream, frames := m.ofA7b()
					rng := rand.New(rand.NewPCG(seed, uint64(100*at+turn)))
					b, c := rng.IntN(len(frames)+1), rng.IntN(len(frames)+1)
					switch turn {
					case 0:
						b, c = len(frames), 0
					case 1:
						b, c = 0, len(frames)-1
					}
					m.puts7b(roleB, stream, frames[:b])
					m.puts7b(roleC, stream, frames[:c])
					pair, err := m.bothAt7b()
					if err != nil {
						t.Fatalf("sync %d, copies %d and %d of %d: %v", at, b, c, len(frames), err)
					}
					var e [2]origintxn.Takeover
					for i := range e {
						if e[i], err = m.evidenceOf(pair[i]); err != nil {
							t.Fatalf("sync %d, copies %d and %d of %d: %v", at, b, c, len(frames), err)
						}
					}
					if !reflect.DeepEqual(e[0], e[1]) {
						t.Fatalf("sync %d, copies %d and %d: the evidence of the two nodes differs", at, b, c)
					}
					start, err := m.begins(roleC, e[1])
					if err != nil {
						t.Fatalf("sync %d, copies %d and %d of %d: %v", at, b, c, len(frames), err)
					}
					if err := m.answered(start); err != nil {
						t.Fatalf("sync %d, copies %d and %d of %d: %v", at, b, c, len(frames), err)
					}
					full, err := m.withA()
					if err != nil {
						t.Fatal(err)
					}
					n++
					if full.history.Baseline() == start.history.Baseline() {
						continue
					}
					if differ++; max(b, c) == len(frames) {
						t.Errorf("sync %d: with all of A's journal the pair has another history than with A's disk", at)
					} else if err := m.onlyLastOfA(e[1], full); err != nil {
						t.Errorf("sync %d, copies %d and %d of %d: %v", at, b, c, len(frames), err)
					}
				}
			}
			t.Logf("%d histories, %d without a last slot", n, differ)
		})
	}
}

// B wrote its whole set, and was started again before the takeover was over. The next attempt goes on from the set.
func TestReview7bASetOfALaunchThatEnded(t *testing.T) {
	m := mix7b(t, 9810, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rand.New(rand.NewPCG(5, 7)), 8)
	m.over(t)
	first, err := m.bothAt7b()
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.evidenceOf(first[0])
	if err != nil {
		t.Fatal(err)
	}
	want, err := m.begins(roleB, e)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []int{roleB, roleC} {
		m.configs[role].Journal = id(byte(211 + role))
		m.boot(role)
	}
	m.promise.Transition, m.promise.Term = id(202), m.promise.Term+1
	again, err := m.bothAt7b()
	if err != nil {
		t.Fatal(err)
	}
	if e, err = m.evidenceOf(again[1]); err != nil {
		t.Fatal(err)
	}
	got, err := m.begins(roleC, e)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.answered(got); err != nil || got.history.Baseline() != want.history.Baseline() {
		t.Fatalf("another history: %v", err)
	}
}

// Only whole journals are read. One that was trimmed has to be refused, whatever it still has: with all that lies below an agreed start
// gone, nothing in the evidence says that there was anything.
func TestReview7bATrimmedJournalIsNoWholeOne(t *testing.T) {
	k := newKeeping(t, 9820, 0, false)
	look5cOn(k.powerWorld)
	k.power[roleA].cut()
	k.net.settle()
	b, err := k.both()
	if err != nil {
		t.Fatal(err)
	}
	// B's journal, as if 50 frames were released before the set
	x := b
	x.Disks = slices.Clone(b.Disks)
	js := slices.Clone(b.Disks[0].Journals)
	for i, j := range js {
		if len(j.Frames) == 0 {
			continue
		}
		js[i].Frames = slices.Clone(j.Frames)
		for n, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			r.Sequence += 50
			if js[i].Frames[n], err = record.EncodeNormal(r); err != nil {
				t.Fatal(err)
			}
		}
		js[i].Left = nil
	}
	x.Disks[0].Journals, x.Disks[1].Journals = js, js
	x.Reports = slices.Clone(b.Reports)
	for i := range x.Disks {
		d := x.Disks[i]
		d.Statements = nil
		r, err := survey.Seal(k.old, k.promise, d)
		if err != nil || r.Disk.Unread != "" {
			t.Fatal(err, r.Disk.Unread)
		}
		x.Reports[i] = r
	}
	if x.Basis.Own != selection.OwnKept {
		t.Fatal(x.Basis)
	}
	e, err := k.evidenceOf(x)
	if err != nil {
		t.Logf("refused: %v", err)
		return
	}
	start, err := k.begins(roleB, e)
	if err == nil {
		t.Fatalf("a journal whose first frame is 51 counts as whole: the successor begins with %v", namesOf(start))
	}
	t.Logf("the recovery refuses: %v", err)
}

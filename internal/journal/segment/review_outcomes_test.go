package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 6m5: what the code before it said of random damages, one to three together. Most of them
// are right in themselves: frames that were decoded, changed and encoded again, and segments that got
// a new SEAL for their new bytes, with and without the OPEN after it. testdata/review-outcomes.txt is
// the answer of 87ad30d6 to these cases, written by this very test there with -write-review-outcomes;
// this code must not write it.
var writeOutcomes = flag.Bool("write-review-outcomes", false, "write testdata/review-outcomes.txt: only the code before 6m5 may")

const outcomesFile = "testdata/review-outcomes.txt"

// reviewStream is a journal in its directory, name by name.
type reviewStream struct {
	names []string
	raws  [][]byte
}

func (r *reviewStream) clone() *reviewStream {
	c := &reviewStream{names: slices.Clone(r.names)}
	for _, raw := range r.raws {
		c.raws = append(c.raws, slices.Clone(raw))
	}
	return c
}

func reviewFrames(raw []byte) (frames [][]byte) {
	for len(raw) >= 24 {
		n := int(binary.BigEndian.Uint32(raw[20:]))
		if n < 148 || n > len(raw) {
			break
		}
		frames, raw = append(frames, raw[:n:n]), raw[n:]
	}
	if len(raw) > 0 {
		frames = append(frames, raw)
	}
	return frames
}

// put makes a disk with the stream.
func (r *reviewStream) put(t *testing.T, s Stream) *vfs.Simulator {
	t.Helper()
	sim := simulator(t, vfs.Config{}, s)
	for i, name := range r.names {
		f, err := sim.Open(context.Background(), s.Directory()+"/"+name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil && len(r.raws[i]) > 0 {
			_, err = f.WriteAt(context.Background(), r.raws[i], 0)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return sim
}

// changeRecord changes one frame so that it is right in itself.
func changeRecord(g *rand.Rand, raw []byte) []byte {
	r, err := record.Decode(raw)
	if err != nil {
		return raw
	}
	switch g.IntN(6) {
	case 0:
		r.Header.Sequence += uint64(g.IntN(3)) - 1
	case 1:
		r.Header.Operation[9] ^= 1
	case 2:
		r.Header.Incarnation[9] ^= 1
	case 3:
		r.Header.Epoch++
	case 4:
		if p, ok := r.Payload.(record.SegmentOpen); ok {
			p.MaximumBytes = uint64(g.IntN(1400))
			r.Payload = p
		}
	default:
		switch p := r.Payload.(type) {
		case record.SegmentOpen:
			p.Segment[3] ^= 1
			r.Payload = p
		case record.SegmentSeal:
			p.FrameCount++
			r.Payload = p
		case record.HandlePin:
			p.Pin[3] ^= 1
			r.Payload = p
		}
	}
	if out, err := record.Encode(r); err == nil {
		return out
	}
	return raw
}

// reseal gives segment i a SEAL that is right for its bytes, and with chain the OPEN after it too,
// and so on to the end of the journal.
func (r *reviewStream) reseal(i int, chain bool) {
	var seal *record.FrameRef
	for ; i < len(r.raws); i++ {
		frames := reviewFrames(r.raws[i])
		if len(frames) < 2 {
			return
		}
		open, err := record.Decode(frames[0])
		p, ok := open.Payload.(record.SegmentOpen)
		if err != nil || !ok {
			return
		}
		if seal != nil {
			p.PreviousSeal = seal
			open.Payload = p
			if frames[0], err = record.Encode(open); err != nil {
				return
			}
		}
		last := len(frames) - 1
		end, err := record.Decode(frames[last])
		q, ok := end.Payload.(record.SegmentSeal)
		if err == nil && ok {
			body := bytes.Join(frames[:last], nil)
			q.ByteCount, q.FrameCount, q.ContentSHA256 = uint64(len(body)), uint64(last), sha256.Sum256(body)
			end.Payload = q
			if frames[last], err = record.Encode(end); err != nil {
				return
			}
			ref, err := record.SealReference(end, frames[last], p)
			if err != nil {
				return
			}
			seal = &ref
		}
		r.raws[i] = bytes.Join(frames, nil)
		if !chain {
			return
		}
	}
}

// harm does one random damage.
func (r *reviewStream) harm(g *rand.Rand) {
	i := g.IntN(len(r.raws))
	frames := reviewFrames(r.raws[i])
	if len(frames) == 0 {
		return
	}
	n := g.IntN(len(frames))
	switch g.IntN(12) {
	case 0, 1, 2:
		frames[n] = changeRecord(g, frames[n])
		r.raws[i] = bytes.Join(frames, nil)
	case 3, 4, 5:
		frames[n] = changeRecord(g, frames[n])
		r.raws[i] = bytes.Join(frames, nil)
		r.reseal(i, g.IntN(2) == 0)
	case 6:
		r.raws[i] = bytes.Join(slices.Delete(frames, n, n+1), nil)
	case 7:
		r.raws[i] = bytes.Join(slices.Insert(frames, n, slices.Clone(frames[g.IntN(len(frames))])), nil)
	case 8:
		r.raws[i] = r.raws[i][:g.IntN(len(r.raws[i])+1)]
	case 9:
		r.raws[i][g.IntN(len(r.raws[i]))] ^= 1 << g.IntN(8)
	case 10: // the name of a segment that is open, or closed
		r.names[i] = r.names[i][:21] + "open.hfj"
	default:
		j := g.IntN(len(r.raws))
		r.raws[i], r.raws[j] = r.raws[j], r.raws[i]
	}
}

// outcome is what a way of reading says and gives, and what it leaves on the disk.
func outcome(t *testing.T, b Backend, s Stream, err error, entries []Entry) string {
	t.Helper()
	h := sha256.New()
	if err == nil {
		for _, e := range entries {
			_, _ = fmt.Fprintf(h, "%x %x %d", e.Bytes, e.Reference.SHA256, e.Reference.Position.Sequence)
		}
	}
	d, derr := b.OpenDir(context.Background(), s.Directory())
	if derr != nil {
		t.Fatal(derr)
	}
	defer func() { _ = d.Close() }()
	var names []string
	for derr == nil {
		var page []vfs.Entry
		page, derr = d.ReadDir(context.Background(), 64)
		for _, e := range page {
			names = append(names, e.Name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		_, _ = fmt.Fprintf(h, "%s %x", name, fileBytes(t, b, s.Directory()+"/"+name))
	}
	return fmt.Sprintf("%s %T %v", hex.EncodeToString(h.Sum(nil))[:16], err, err)
}

func reviewOutcomes(t *testing.T, b Backend, s Stream, o RecoveryOptions) (string, []Entry, error) {
	var entries []Entry
	r, err := OpenReader(context.Background(), b, s, o, s.position(1))
	if err == nil {
		defer func() { _ = r.Close() }()
		for {
			e, next := r.Next(context.Background())
			if errors.Is(next, io.EOF) {
				break
			}
			if next != nil {
				err = next
				break
			}
			entries = append(entries, e)
		}
	}
	return outcome(t, b, s, err, entries), entries, err
}

func refreshOutcome(t *testing.T, b Backend, s Stream, o RecoveryOptions) string {
	var entries []Entry
	err := NewCursor(b, s, o).Refresh(context.Background(), func() { entries = nil }, func(e Entry) error { entries = append(entries, e); return nil })
	return outcome(t, b, s, err, entries)
}

// prefixOutcome is what VerifyFrames says of all but the open segment: a partner, a checkpoint and a
// takeover give it frames that no journal reader has seen.
func prefixOutcome(c *reviewStream, s Stream) string {
	var frames [][]byte
	for _, raw := range c.raws[:len(c.raws)-1] {
		frames = append(frames, reviewFrames(raw)...)
	}
	entries, err := VerifyFrames(context.Background(), s, frames)
	h := sha256.New()
	for _, e := range entries {
		_, _ = fmt.Fprintf(h, "%x %v", e.Bytes, e.Reference.Position)
		_, _ = h.Write(e.Reference.SHA256[:])
	}
	return fmt.Sprintf("%d %x %v", len(entries), h.Sum(nil)[:8], err)
}

const reviewCases = 6000

func wholeStream(t *testing.T, s Stream) *reviewStream {
	t.Helper()
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	for range 9 {
		mustAppend(t, w, s)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	names, err := discover(context.Background(), sim, s.Directory(), Limits{})
	if err != nil || len(names) < 3 {
		t.Fatal(names, err)
	}
	whole := &reviewStream{}
	for _, n := range names {
		whole.names, whole.raws = append(whole.names, n.base), append(whole.raws, fileBytes(t, sim, s.Directory()+"/"+n.base))
	}
	return whole
}

func TestReviewRandomDamagesAsBefore(t *testing.T) {
	repair := func(context.Context, Tail) error { return nil }
	var said strings.Builder
	good, bad := 0, 0
	for _, kind := range []uint8{1, 2} {
		s := testStream(kind)
		whole := wholeStream(t, s)
		for i := range reviewCases / 2 {
			g := rand.New(rand.NewPCG(uint64(i), uint64(kind)))
			c := whole.clone()
			for range 1 + g.IntN(3) {
				c.harm(g)
			}
			if slices.Sort(c.names); len(slices.Compact(slices.Clone(c.names))) != len(c.names) {
				continue
			}
			o := RecoveryOptions{}
			if i%3 == 0 {
				o.Repair = repair
			}
			two, _, err := reviewOutcomes(t, c.put(t, s), s, o)
			if err == nil {
				good++
			} else {
				bad++
			}
			line := fmt.Sprintf("%d %d: %s; pinned %s; prefix %s", kind, i, two, refreshOutcome(t, c.put(t, s), s, o), prefixOutcome(c, s))
			fmt.Fprintln(&said, strings.ReplaceAll(line, "\n", " "))
			reviewOneReading(t, line, c, s, o, two)
		}
	}
	t.Logf("%d journals were read, %d refused", good, bad)
	if good < 100 || bad < 1000 {
		t.Fatal("the damages are of one sort only")
	}
	compareOutcomes(t, said.String())
}

// compareOutcomes compares the text by the hash of each hundred lines: the lines themselves are 1 MB.
func compareOutcomes(t *testing.T, said string) {
	t.Helper()
	var sums strings.Builder
	for part := range slices.Chunk(strings.SplitAfter(said, "\n"), 100) {
		sum := sha256.Sum256([]byte(strings.Join(part, "")))
		fmt.Fprintf(&sums, "%x\n", sum[:12])
	}
	if *writeOutcomes {
		if err := errors.Join(os.MkdirAll("testdata", 0o755), os.WriteFile(outcomesFile, []byte(sums.String()), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(outcomesFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != sums.String() {
		t.Errorf("the code before 6m5 said something else; run this test there with HFS_REVIEW_OUTCOMES and compare")
	}
	if out := os.Getenv("HFS_REVIEW_OUTCOMES"); out != "" {
		if err := os.WriteFile(out, []byte(said), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

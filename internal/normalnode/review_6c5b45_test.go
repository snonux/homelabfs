package normalnode

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Independent review of task 9d5, slice 6c5b, conditions 4 and 5.

// A's copy of C's stream lost its last frame, which A confirmed, and C sends that frame no
// more: it was released on A's word, or C's disk was replaced. No slot needs the frame: it is
// a receiver checkpoint of C, behind the last closure checkpoint. Only B writes, and its copy
// is whole. The volume takes writes until A's view is full, and nothing ends that yet: a known
// limit ("How a loss ends" in docs/design/Core-client-release.md). It must stop with an answer
// that says so, and the status must name the copy and the frame. Whoever builds the way out
// finds this test red, and lets the volume take all writes.
func TestReview45LostForGoodStopsTheVolume(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprintf("a frame lost %v", drop), func(t *testing.T) {
			w := newRetireWorld(t, 9945, 3, func(c *RoleConfig) { c.Limits.Claims = 12 })
			w.disk = w.copies.disk
			w.again()
			c := w.copies.lifetime(151)
			w.fed(3)
			w.mustPass(w.p)
			stopProducer(t, w.p)
			stream := w.copies.streamOfC()
			last := w.copies.rcv.Status(stream).Through + 1
			frame, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: last, Operation: id(77), Creator: w.nodes[roleC].launch, Payload: record.NormalFrontier{Stream: c.round.own.Stream()}})
			if err != nil {
				t.Fatal(err)
			}
			if rep, err := w.copies.rcv.Ingest(t.Context(), stream.Origin, frame); err != nil || rep.Action != receiver.Appended {
				t.Fatalf("%+v, %v", rep, err)
			}
			w.copies.confirms(c)
			c = w.copies.lifetime(152) // confirms the last frame too
			w.copies.confirms(c)
			if got := w.copies.rcv.Status(stream).CheckpointThrough; got != last {
				t.Fatalf("confirmed %d", got)
			}
			if drop {
				w.copies.drops(last, last)
			}
			c = w.copies.lifetime(153)
			w.copies.confirms(c)
			_, err = c.inventory()
			t.Logf("%+v; the producer's list: %v", w.copies.rcv.Status(stream), err)
			w.again()
			const writes = 36 // more than the snapshot of the simulation has room for would end both
			for n := range writes {
				r, err := w.create(roleB, fmt.Sprint("more ", n))
				if err != nil {
					t.Fatal(err)
				}
				if code := w.code(r); drop && code == fsapi.Unavailable {
					if n < 12 {
						t.Fatalf("write %d is refused, and the view has room for 12", n)
					}
					lag, err := c.AdminReplicationLag(t.Context())
					if err != nil || len(lag.Copies) != 1 || lag.Copies[0].StreamJournal != stream.Journal.String() || lag.Copies[0].Confirmed != last || !strings.Contains(lag.Copies[0].Needs, fmt.Sprintf("frame %d again", last)) {
						t.Fatalf("the status does not say why: %+v, %v", lag.Copies, err)
					}
					return
				} else if code != fsapi.OK {
					state, _, refused := w.status()
					t.Fatalf("write %d of %d: %v; status %s %q", n, writes, code, state, refused)
				}
				if n%3 != 2 {
					continue
				}
				w.net.settle()
				if err := w.copies.feed(roleB, nil); err != nil {
					t.Fatal(err)
				}
				if err := w.closureOfA().releasePublished(); err != nil && n < 3 {
					t.Logf("release: %v", err)
				}
				if err := w.p.pass(t.Context()); err != nil && n < 3 {
					t.Logf("pass: %v", err)
				}
			}
			if drop {
				t.Fatal("a lost copy stops the volume no more; correct the design")
			}
		})
	}
}

// Without the key all_origin_retirement, or on a node that is not A, the status has a place
// for a copy that lost frames too.
func TestReview45StatusOfALostCopyWithoutTheKey(t *testing.T) {
	w := newReleaseWorld(t, 9946)
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(131)
	w.feedAll()
	w.confirms(c)
	last := uint64(len(w.journal(roleC)))
	w.drops(last, last)
	c = w.lifetime(132)
	w.confirms(c)
	if st := w.rcv.Status(w.streamOfC()); st.State != receiver.StateLost {
		t.Fatalf("%+v", st)
	}
	lag, err := c.AdminReplicationLag(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := w.streamOfC()
	want := admin.RefusedCopy{StreamOrigin: s.Origin.String(), StreamJournal: s.Journal.String(), Reason: fmt.Sprintf("it lost frames that it had: it ends at %d, confirmed was %d", last-1, last),
		Through: last - 1, Confirmed: last, Needs: fmt.Sprintf("its creator must send frame %d again; if it no longer can, nothing ends this yet", last)}
	if lag.Retirement != nil || !slices.Equal(lag.Copies, []admin.RefusedCopy{want}) || lag.CopiesOmitted != 0 {
		t.Errorf("%+v\nwant %+v", lag.Copies, want)
	}
	w.feedAll()
	if lag, err = c.AdminReplicationLag(t.Context()); err != nil || len(lag.Copies) != 1 || !strings.Contains(lag.Copies[0].Needs, "the next start") {
		t.Errorf("the frames are back: %+v, %v", lag.Copies, err)
	}
	c = w.lifetime(133)
	if lag, err = c.AdminReplicationLag(t.Context()); err != nil || len(lag.Copies) != 0 {
		t.Errorf("after the next start: %+v, %v", lag.Copies, err)
	}
}

// The status of a cut frame that waits, and of a cut seal behind which confirmed frames are
// missing, which nothing ends. The longest texts are not cut.
func TestStatusOfCutCopies(t *testing.T) {
	w := newReleaseWorld(t, 9947)
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(131)
	w.feedAll()
	w.confirms(c)
	last := uint64(len(w.journal(roleC)))
	w.drops(last-1, last)
	w.cutCopy(last - 1)
	c = w.lifetime(132)
	lag, err := c.AdminReplicationLag(t.Context())
	if err != nil || len(lag.Copies) != 1 {
		t.Fatalf("%+v, %v", lag.Copies, err)
	}
	if got := lag.Copies[0]; got.Through != last-2 || got.Confirmed != last || !got.CutFrame || !strings.Contains(got.Needs, fmt.Sprintf("send frame %d again", last-1)) {
		t.Errorf("a cut frame: %+v", got)
	}
	other := w.streamOfC()
	other.Journal = id(200) // an earlier journal of C
	seal := receiver.RefusedCopy{Stream: other, Err: fmt.Errorf("refused: %w", segment.ErrCutConfirmed)}
	got, omitted := c.adminCopies(c.round, []receiver.RefusedCopy{seal, seal, seal, seal})
	if len(got) != adminRefusedCopies || omitted != 1 || got[0].StreamJournal != other.Journal.String() || got[0].CutFrame || !strings.Contains(got[0].Needs, "neither its creator nor a restart") {
		t.Errorf("a cut seal: %+v, %d omitted", got, omitted)
	}
	for _, n := range []uint64{0, math.MaxUint64 - 1} {
		if long := lossNeeds(n, math.MaxUint64); len(long) > adminTextBytes {
			t.Errorf("%d bytes: %s", len(long), long)
		}
	}
}

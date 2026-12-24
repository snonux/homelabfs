package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Independent review of task 9d5, slice 6c5b, conditions 4 and 5.

// A's copy of C's stream lost its last frame, which A confirmed, and C sends that frame no
// more: it was released on A's word, or C's disk was replaced. No slot needs the frame: it is
// a receiver checkpoint of C, behind the last closure checkpoint. Only B writes, and its copy
// is whole. How long does the volume take writes?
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
				if code := w.code(r); code != fsapi.OK {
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
	if lag.Retirement == nil {
		t.Errorf("the status says nothing of the lost copy: %+v", lag)
	}
}

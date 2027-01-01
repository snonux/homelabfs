//go:build linux

package daemoncli

// Attacks of the review of slice 3b (docs/design/Fourth-node.md). RV_SEED repeats a run.

import (
	"context"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// reviewCuts is a lab of four whose links can each be cut, also in the middle of a write.
type reviewCuts struct {
	*wholeLab
	dir string
}

func (c reviewCuts) mark(a, b int) string {
	return filepath.Join(c.dir, strconv.Itoa(min(a, b))+"-"+strconv.Itoa(max(a, b)))
}

func (c reviewCuts) cut(a, b int, off bool) {
	if off {
		_ = os.WriteFile(c.mark(a, b), nil, 0o600)
	} else {
		_ = os.Remove(c.mark(a, b))
	}
}

func newReviewCuts(t *testing.T) *reviewCuts {
	c := &reviewCuts{dir: t.TempDir()}
	var ids [4]string
	c.wholeLab = newWholeLabWith(t, func(m int, k *Config) { ids[m] = k.NodeID }, func(o *serveOptions) {
		o.network = func(k Config, below transport.Network) transport.Network {
			for m, id := range ids {
				if k.NodeID != id {
					continue
				}
				for p := range 4 {
					if p != m {
						below = cutTo{cutNet{below, c.mark(m, p)}, netip.MustParseAddr(serveAddress(p))}
					}
				}
			}
			return below
		}
	})
	return c
}

func (c *reviewCuts) flaps(r *rand.Rand, d time.Duration) {
	ctx, cancel := context.WithTimeout(c.t.Context(), d)
	defer cancel()
	for ctx.Err() == nil {
		c.cut(3, r.IntN(3), r.IntN(5) < 2)
		time.Sleep(time.Duration(r.IntN(400)) * time.Millisecond)
	}
}

func (c *reviewCuts) isolates(m int) {
	for p := range 4 {
		if p != m {
			c.cut(m, p, true)
		}
	}
}

func (c *reviewCuts) says() {
	for m := 1; m < 4; m++ {
		c.t.Logf("client %d: %d acknowledged", m, c.p.acknowledged(m))
	}
}

func reviewSeed(t *testing.T) uint64 {
	n, err := strconv.ParseUint(os.Getenv("RV_SEED"), 10, 64)
	if err != nil {
		n = uint64(time.Now().UnixNano()) % 1000
	}
	t.Logf("seed %d", n)
	return n
}

// The links of D break and heal at random under its writes. Then A is gone at once, without a last word, and D lives behind what is cut.
func TestReviewCutsThenAIsLost(t *testing.T) {
	ofFour(t)
	r := rand.New(rand.NewPCG(reviewSeed(t), 1))
	c := newReviewCuts(t)
	c.secondDisk()
	c.p.write(1, 2, 3)
	c.flaps(r, time.Duration(2000+r.IntN(4000))*time.Millisecond)
	c.says()
	c.isolates(0)
	c.stopOne(0)
	attempt := c.begins(2)
	c.approvesEach(attempt)
	if s := c.isOver(); s.State != "FINISHED" {
		t.Fatalf("%+v", s)
	}
	c.p.ends()
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: t, s: c.serveCluster}, p: c.p}}}
	c.p.await("the first write", func() bool { return c.serves[1].node.Replication().FirstWriteWait() == nil })
	x.goesOn()
	x.kept()
}

// The same, and B is gone at once, with D. A stays.
func TestReviewCutsThenBAndDAreLost(t *testing.T) {
	ofFour(t)
	r := rand.New(rand.NewPCG(reviewSeed(t), 2))
	c := newReviewCuts(t)
	c.secondDisk()
	c.p.write(1, 2, 3)
	c.flaps(r, time.Duration(2000+r.IntN(4000))*time.Millisecond)
	if r.IntN(2) == 0 { // the last writes of D are at B only
		c.cut(3, 0, false)
		c.cut(3, 1, false)
		c.cut(3, 2, true)
		c.p.moves(3)
	}
	c.says()
	c.isolates(3)
	c.isolates(1)
	c.stopOne(1)
	c.stopOne(3)
	c.losesB()
	attempt := c.ownerStays()
	c.approvesEach(attempt)
	if s := c.isOver(); s.State != "FINISHED" {
		t.Fatalf("%+v", s)
	}
	c.p.ends()
	c.servesWithout("new")
}

// D starts again in the middle of the attempt, in the same guest or behind a stop that the broker recorded, in a new one.
func TestReviewDStartsInAnAttempt(t *testing.T) {
	for name, guest := range map[string]byte{"same guest": 0, "new guest": 9} {
		t.Run(name, func(t *testing.T) {
			ofFour(t)
			l := &coldLab{wholeLab: newWholeLabWith(t, nil)}
			l.secondDisk()
			l.p.write(1, 2, 3)
			l.root = l.p.root(2)
			l.stopOne(0)
			attempt := l.begins(2)
			l.waitsForAnyone()
			if guest == 0 {
				l.stopOne(3)
				l.startsHere(3)
			} else {
				l.goesDown(3)
				l.rises(3, guest)
			}
			time.Sleep(2 * time.Second)
			l.approvesEach(attempt)
			c := l.isOver()
			if c.State != "FINISHED" {
				t.Errorf("the first attempt: %+v", c)
				r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded")...)
				t.Logf("%+v %v", r, err)
				l.approvesEach(r.Attempt)
				if c = l.isOver(); c.State != "FINISHED" {
					t.Fatalf("the second attempt: %+v", c)
				}
			}
			l.p.ends()
			l.servesAgain()
		})
	}
}

func (l *wholeLab) waitsForAnyone() {
	l.t.Helper()
	l.p.await("an approval that is asked for", func() bool { c := l.controller(l.at); return c.Approval != nil })
}

//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// failingReader is C's view of the coordinator, which fails from call number at on.
type failingReader struct {
	*coord.Client
	calls, at atomic.Int64
	act       func()
}

func (f *failingReader) bad() error {
	if n := f.calls.Add(1); f.at.Load() != 0 && n >= f.at.Load() {
		if f.act != nil {
			f.act()
			f.act = nil
		}
		return errors.New("the test took the coordinator away")
	}
	return nil
}

func (f *failingReader) GetActivation(ctx context.Context, id record.UUID) (coord.ActivationRecord, error) {
	if err := f.bad(); err != nil {
		return coord.ActivationRecord{}, err
	}
	return f.Client.GetActivation(ctx, id)
}

func (f *failingReader) Observe(ctx context.Context, id record.UUID) (coord.Observation, error) {
	if err := f.bad(); err != nil {
		return coord.Observation{}, err
	}
	return f.Client.Observe(ctx, id)
}

func (x *labMounts) reviewBack(m *coord.Memory, o serveOptions, boot int, at int64) *failingReader {
	d := orderedConnection(x.t, m, coord.Daemon)
	f := &failingReader{Client: d}
	f.at.Store(at)
	o.grants, o.activations, o.restart = d, f, true
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", boot) }
	x.startOne(2, o)
	return f
}

func (x *labMounts) reviewGone() {
	x.stopOne(2)
	x.await("A's word", func() bool {
		log := x.logs[0].String()
		return strings.LastIndex(log, "node C is gone") > strings.LastIndex(log, "node C is back")
	})
}

// A completes the return, and C ends before it knows: at each of its last looks at the
// coordinator. The launch after that comes back, with what is on the disk.
func TestReviewCompleteAtAButNotAtC(t *testing.T) {
	x, m, o, c := cutLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "before"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	// an open write at each return
	c.arm(record.NormalChoiceKind, true)
	x.endAt(c, 0, 7, x.writeArgs(file, "during"))
	f := x.reviewBack(m, c.of(o), 8, 0)
	total := f.calls.Load()
	x.reviewServes(1, file, "during")
	t.Logf("%d looks", total)
	c.again(record.NormalChoiceKind, true)
	x.endAt(c, 0, 7, x.writeArgs(file, "third!"))
	x.reviewBack(m, c.of(o), 9, total) // the very last look fails, A has admitted
	if log := x.logs[2].String(); !strings.Contains(log, "took the coordinator away") {
		t.Fatalf("the last look did not fail: %s", log)
	}
	x.stopOne(2)
	x.back(m, c.of(o), 10)
	x.reviewServes(2, file, "third!")
}

// C's launch ends before it asks A for anything (here the coordinator fails right after the
// check of the start). A never heard of it. What do the next start and A's clients get?
func TestReviewLaunchThatNeverReachedA(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	x.reviewGone()
	x.back(m, o, 8)
	x.reviewServes(1, file, "")
	x.reviewGone()
	x.reviewBack(m, o, 9, 1)
	x.stopOne(2)

	loaded, err := loadConfig(t.Context(), configName(x.configs[2]))
	if err != nil {
		t.Fatal(err)
	}
	d := orderedConnection(t, m, coord.Daemon)
	p := o
	p.grants, p.activations, p.restart = d, d, true
	p.replicaBoot = func() string { return fmt.Sprintf("%032x", 10) }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log := &syncBuffer{}
	serve, err := startReplicationServe(ctx, loaded, slog.New(slog.NewJSONHandler(log, nil)), p)
	if err != nil {
		t.Logf("refused before it counts: %v", err)
		return
	}
	defer func() { _ = serve.node.Close() }()
	t.Errorf("the next start counts although it cannot come back:\n%s", log.String())
	if waits, st := x.reviewWaits(file, 8*o.timeout); waits {
		t.Errorf("A's client still waits after %v (limit of a return: %v)", 8*o.timeout, 6*o.timeout)
	} else {
		t.Logf("A's client: %d", st)
	}
	t.Logf("A: %s", x.logs[0].String())
}

// The most returns that there may be, and one more.
func TestReviewAllReturnsOfTheDaemon(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "before"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	for i := range transport.MaxReturns {
		x.reviewGone()
		x.back(m, o, 8+i)
		x.await(fmt.Sprintf("return %d", i+1), x.allReady)
		x.await("A's word", func() bool { return strings.Count(x.logs[0].String(), "node C is back") == i+1 })
	}
	x.goesOn(file, "before")
	x.reviewGone()
	loaded, err := loadConfig(t.Context(), configName(x.configs[2]))
	if err != nil {
		t.Fatal(err)
	}
	d := orderedConnection(t, m, coord.Daemon)
	o.grants, o.activations, o.restart = d, d, true
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 500) }
	if _, err := startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), o); err == nil || !strings.Contains(err.Error(), "that is the limit") {
		t.Fatalf("one return more: %v", err)
	}
}

// reviewServes is goesOn that a test can call again: A answers a call that a client sent
// before, and dialRPC begins with the same XID each time.
func (x *labMounts) reviewServes(round int, file []byte, want string) string {
	x.t.Helper()
	x.await("C's return", x.allReady)
	x.again("A's client", func() bool {
		x.rpc[0].xid += uint32(1000 * (round + 1))
		got, ok := x.tryRead(0, file)
		return ok && x.same(got, want)
	})
	x.dial(2)
	x.rpc[2].xid += uint32(1000 * (round + 1))
	data := ""
	for _, m := range []int{0, 2} {
		data = fmt.Sprintf("r%02dm%02d", round, m)
		if st := x.write(m, file, data); st != 0 {
			x.t.Fatalf("round %d: WRITE at %d: %d", round, m, st)
		}
		for _, r := range []int{0, 2} {
			if st, got := x.read(r, file); st != 0 || got != data {
				x.t.Fatalf("round %d: READ at daemon %d: %d %q, want %q", round, r, st, got, data)
			}
		}
	}
	return data
}

// A walk over returns: C stops at any step, with or without a torn or empty last file, or
// idle, after a sync alone, or with changes between.
func TestReviewWalkOverReturns(t *testing.T) {
	for seed := range uint64(2) { // the review ran six
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 99))
			x, m, o, c := cutLab(t)
			file := x.create(0, "file")
			if st := x.write(0, file, "before"); st != 0 {
				t.Fatalf("WRITE: %d", st)
			}
			has, writes := "before", 0
			var trace []string
			for i := range 10 {
				kind := []uint16{0, record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind, record.NormalBarrierKind}[r.IntN(5)]
				behind, tear := r.IntN(3) > 0, r.IntN(2) == 0
				data, happens := fmt.Sprintf("open%02d", i), false
				if kind == 0 {
					x.reviewGone()
				} else {
					c.again(kind, behind)
					x.endAt(c, r.IntN(2)*2, 7, x.writeArgs(file, data))
					whole := behind && !tear
					happens = kind == record.NormalResultKind || kind == record.NormalBarrierKind || kind == record.NormalChoiceKind && whole
					if behind && tear {
						reviewTear(t, x, int64(r.IntN(2)*9))
					}
				}
				if happens {
					has = data
				}
				trace = append(trace, fmt.Sprintf("kind %d behind %v tear %v", kind, behind, tear))
				x.back(m, c.of(o), 8+i)
				if log := x.logs[2].String(); strings.Contains(log, "restart driver failed") || !strings.Contains(log, "SERVING") && !strings.Contains(log, "lab NFS export ready") && x.serves[2].node.Replication().Ready() != nil && strings.Contains(log, "\"hold\":1") {
					t.Fatalf("return %d: %v\n%s", i, trace, log)
				}
				if writes < 5 && r.IntN(2) == 0 {
					has = x.reviewServes(i, file, has)
					writes++
					continue
				}
				x.await(fmt.Sprintf("return %d: %v", i, trace), x.allReady)
				x.again("A's client", func() bool {
					x.rpc[0].xid += uint32(1000 * (i + 1))
					got, ok := x.tryRead(0, file)
					return ok && x.same(got, has)
				})
				x.dial(2)
				x.rpc[2].xid += uint32(1000 * (i + 1))
				if r.IntN(2) == 0 {
					x.rpc[r.IntN(2)*2].commit(t, file)
				}
			}
			x.reviewServes(50, file, has)
		})
	}
}

// Power is cut at C right after A completed its return: A hears nothing of it and holds
// the connection of the restart. The next launch must not be lost by that.
func TestReviewPowerCutRightAfterTheReturn(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	x.reviewGone()
	f := x.reviewBack(m, o, 8, 0)
	total := f.calls.Load()
	has := x.reviewServes(1, file, "")
	x.reviewGone()
	d := orderedConnection(t, m, coord.Daemon)
	f = &failingReader{Client: d}
	f.at.Store(total)
	f.act = func() { t.Logf("%d connections of the restart are held", reviewHold(t, o.restartPort)) }
	p := o
	p.grants, p.activations, p.restart = d, f, true
	p.replicaBoot = func() string { return fmt.Sprintf("%032x", 9) }
	x.startOne(2, p)
	if log := x.logs[2].String(); !strings.Contains(log, "took the coordinator away") {
		t.Fatalf("the last look did not fail: %s", log)
	}
	x.stopOne(2)
	begin := time.Now()
	x.back(m, o, 10)
	t.Logf("the start took %v with a time limit of %v\n%s", time.Since(begin), o.timeout, x.logs[2].String())
	if strings.Contains(x.logs[2].String(), "\"reason\":\"exclusion\"") {
		t.Errorf("C's launch is lost, and with it every later one")
		return
	}
	x.reviewServes(2, file, has)
}

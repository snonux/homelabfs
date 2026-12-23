package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// faultRig is a daemon's report with a clock that the test moves.
type faultRig struct {
	s   *replicationServe
	out syncBuffer
	now time.Time
}

func newFaultRig() *faultRig {
	r := &faultRig{now: time.Unix(1000, 0)}
	r.s = &replicationServe{log: slog.New(slog.NewTextHandler(&r.out, nil))}
	r.s.faults = newFaultLog(func() time.Time { return r.now }, r.s.logFault)
	return r
}

func (r *faultRig) want(t *testing.T, text string, n int) {
	t.Helper()
	if got := strings.Count(r.out.String(), text); got != n {
		t.Fatalf("%q %d times, want %d:\n%s", text, got, n, r.out.String())
	}
}

// forget drops every memory: the lines of a daemon's start count for the limit
// of a test's own faults.
func (l *faultLog) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.faults)
}

// Two peers that are down with different errors, and another operation that
// fails too: each is logged once, however their tries mix.
func TestReportOneMemoryPerOperationAndPeer(t *testing.T) {
	r := newFaultRig()
	a, b := uuidN(1), uuidN(2)
	for range 5 {
		r.s.report("dial", a, errors.New("refused"))
		r.s.report("dial", b, errors.New("no route"))
		r.s.report("accepted session", a, errors.New("refused"))
	}
	r.want(t, "dial: refused\" peer="+a.String(), 1)
	r.want(t, "dial: no route\" peer="+b.String(), 1)
	r.want(t, "accepted session: refused", 1)
	r.want(t, "\n", 3)
}

// A success ends a fault with one line, and a fault that comes back is logged
// again. A success with one peer, or of another operation, ends no fault.
func TestReportSuccessEndsTheFault(t *testing.T) {
	r := newFaultRig()
	down := errors.New("refused")
	r.s.report("dial", uuidN(1), down)
	r.s.report("dial", uuidN(2), nil)
	r.s.report("accepted session", uuidN(1), nil)
	r.s.report("dial", uuidN(1), down)
	r.want(t, "\n", 1)
	r.s.report("dial", uuidN(1), nil)
	r.s.report("dial", uuidN(1), nil)
	r.want(t, "\n", 2)
	r.want(t, faultEnd+" operation=dial peer="+uuidN(1).String()+" suppressed_before=1\n", 1)
	r.s.report("dial", uuidN(1), down)
	r.want(t, "\n", 3)
	r.want(t, "refused", 2)
	r.s.report("dial", uuidN(1), nil)
	r.want(t, "suppressed_before=0\n", 1)
}

// faultEnd is the start of the line that ends a fault.
const faultEnd = `level=INFO msg="replication-serve fault ended"`

// yc5, N2 of batch review 7: causes beyond the limit are at least counted when
// the fault ends.
func TestReportCountsTheCausesBeyondTheLimit(t *testing.T) {
	r := newFaultRig()
	for i := range maxFaultLines {
		r.s.report("dial", uuidN(1), fmt.Errorf("cause %d", i))
	}
	for range 3 {
		r.s.report("dial", uuidN(1), errors.New("one more cause"))
	}
	r.s.report("dial", uuidN(1), nil)
	r.want(t, "one more cause", 0)
	r.want(t, "suppressed_before=3\n", 1)
}

// yc5, N1 of batch review 7: a fault that alternates with successes keeps to
// the limit of lines in each faultRepeat. No failure is lost from the counts,
// also when the last report of all is a success.
func TestReportBoundsAnAlternatingFault(t *testing.T) {
	r := newFaultRig()
	const hours, tries = 3, 3600 / 2
	for range hours * tries { // a failure and a success each two seconds
		r.s.report("dial", uuidN(1), errors.New("refused"))
		r.now = r.now.Add(time.Second)
		r.s.report("dial", uuidN(1), nil)
		r.now = r.now.Add(time.Second)
	}
	r.want(t, "refused", hours*maxFaultLines)
	r.now = r.now.Add(faultRepeat)
	r.s.report("dial", uuidN(1), nil)
	if n := strings.Count(r.out.String(), faultEnd); n > hours*(maxFaultLines+1) {
		t.Fatalf("%d ends", n)
	}
	total := hours * maxFaultLines
	for _, line := range strings.Split(r.out.String(), "\n") {
		if _, count, ok := strings.Cut(line, "suppressed_before="); ok {
			n, err := strconv.Atoi(count)
			if err != nil {
				t.Fatal(err)
			}
			total += n
		}
	}
	if total != hours*tries {
		t.Fatalf("the log has %d failures of %d:\n%s", total, hours*tries, r.out.String())
	}
	if n := len(r.s.faults.faults); n != 0 {
		t.Fatalf("%d memories after the end", n)
	}
}

// 6d5, N7 of batch review 8: short faults used up the lines of this faultRepeat.
// An outage that then lasts is still logged, once and with its end. One that is
// shorter than longFault is only counted.
func TestReportALongOutageBeyondTheLimit(t *testing.T) {
	r := newFaultRig()
	fail := func(text string, tries int) {
		for range tries {
			r.s.report("dial", uuidN(1), errors.New(text))
			r.now = r.now.Add(30 * time.Second)
		}
	}
	for range maxFaultLines {
		fail("short", 1)
		r.s.report("dial", uuidN(1), nil)
	}
	tries := int(longFault / (30 * time.Second))
	fail("shorter", tries) // the last one 30 s before longFault
	r.s.report("dial", uuidN(1), nil)
	r.want(t, "shorter", 0)
	r.want(t, faultEnd, maxFaultLines)
	fail("outage", tries)
	r.want(t, "outage", 0)
	fail("outage", 1)
	r.want(t, "outage\" peer="+uuidN(1).String()+" suppressed_before="+strconv.Itoa(2*tries), 1)
	fail("outage", tries)
	fail("another cause", 1)
	r.want(t, "\n", 2*maxFaultLines+1)
	r.s.report("dial", uuidN(1), nil)
	r.want(t, faultEnd, maxFaultLines+1)
	r.want(t, "suppressed_before="+strconv.Itoa(tries+1)+"\n", 1)
}

// 6d5, N8 of batch review 8: a success is a report too. The memory of a peer that
// worked a moment ago is not dropped for another one, nor is its open count.
func TestReportKeepsAPeerThatWorks(t *testing.T) {
	r := newFaultRig()
	for range maxFaultLines {
		r.s.report("dial", uuidN(1), errors.New("refused"))
		r.s.report("dial", uuidN(1), nil)
	}
	r.s.report("dial", uuidN(1), errors.New("refused"))
	for i := range maxFaults - 1 {
		r.s.report("dial", fsapi.UUID{1, byte(i)}, errors.New("refused"))
	}
	r.now = r.now.Add(faultRepeat / 2)
	r.s.report("dial", uuidN(1), nil)
	r.now = r.now.Add(faultRepeat / 2)
	r.s.report("dial", uuidN(2), errors.New("refused")) // needs room
	if n := len(r.s.faults.faults); n != 2 {
		t.Fatalf("%d memories, want those of the two peers", n)
	}
	r.s.report("dial", uuidN(1), nil)
	r.want(t, faultEnd+" operation=dial peer="+uuidN(1).String()+" suppressed_before=1\n", 1)
}

// yc5: a memory that got no report for faultRepeat makes room for another peer.
func TestReportForgetsSilentPeers(t *testing.T) {
	r := newFaultRig()
	for i := range maxFaults {
		r.s.report("dial", fsapi.UUID{1, byte(i)}, errors.New("refused"))
	}
	r.now = r.now.Add(faultRepeat)
	r.s.report("dial", uuidN(1), errors.New("refused"))
	if n := len(r.s.faults.faults); n != 1 {
		t.Fatalf("%d memories", n)
	}
}

// yc5, N3 of batch review 7: a step of the dial loop reports the success of the
// authority's install, of a dial, and of a session that already exists. The
// test runs the steps itself, so each report is seen alone.
func TestStepReportsSuccess(t *testing.T) {
	s := newServeCluster(t)
	var accepting sync.WaitGroup
	for m := range s.serves {
		serve := startSolo(t, s, m, defaultServeOptions, func(*Config) {})
		s.logs[m] = &syncBuffer{}
		serve.log = slog.New(slog.NewTextHandler(s.logs[m], nil))
		accepting.Go(func() { serve.acceptLoop(t.Context()) })
		t.Cleanup(accepting.Wait) // the context has ended; before startSolo's close
	}
	c, file := s.serves[2], s.configs[2].AllOriginAuthority
	ends := func(op string, want int) {
		t.Helper()
		if n := strings.Count(s.logs[2].String(), faultEnd+" operation="+op); n != want {
			t.Fatalf("%s: %d ends, want %d:\n%s", op, n, want, s.logs[2])
		}
	}
	if err := os.WriteFile(file, []byte("no authority"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.step(t.Context())
	ends("authority", 0)
	if !strings.Contains(s.logs[2].String(), `error="authority: `) {
		t.Fatalf("no authority fault:\n%s", s.logs[2])
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	a := s.install(0, 1).Sequencer.Node
	c.report("dial", a, errors.New("refused"))
	session := func() bool { _, ok := c.node.Replication().SessionWith(a); return ok }
	s.await("C's session with A", func() bool {
		for _, serve := range s.serves {
			serve.step(t.Context())
		}
		return session()
	})
	ends("authority", 1)
	ends("dial", 1) // by the dial: no step has seen the session yet
	c.report("dial", a, errors.New("refused"))
	c.step(t.Context())
	if !session() {
		t.Fatal("the session is gone")
	}
	ends("dial", 2)
}

// A lasting fault is logged again each faultRepeat, with the count.
func TestReportALastingFaultRarely(t *testing.T) {
	r := newFaultRig()
	for range 2*3600/30 + 1 { // two hours of a try each 30 s
		r.s.report("dial", uuidN(1), errors.New("refused"))
		r.now = r.now.Add(30 * time.Second)
	}
	r.want(t, "\n", 3)
	r.want(t, "suppressed_before=119", 2)
}

// Alternating causes, and errors that differ in every try, stay bounded.
func TestReportBoundsTheTexts(t *testing.T) {
	r := newFaultRig()
	for i := range 100 {
		r.s.report("dial", uuidN(1), errors.New([]string{"refused", "timeout"}[i%2]))
		r.s.report("dial", uuidN(2), fmt.Errorf("127.0.0.1:%d: reset", 40000+i))
	}
	r.want(t, "refused", 1)
	r.want(t, "timeout", 1)
	r.want(t, "reset", maxFaultLines)
}

// Peers beyond the bound share a memory for each operation.
func TestReportBoundsTheMemories(t *testing.T) {
	r := newFaultRig()
	const peers = 200
	for range 3 {
		for i := range peers {
			r.s.report("dial", fsapi.UUID{1, byte(i)}, errors.New("refused"))
		}
	}
	if n := len(r.s.faults.faults); n != maxFaults+1 {
		t.Fatalf("%d memories", n)
	}
	r.want(t, "\n", maxFaults+1)
}

// slowEnd is a log that takes a second for the line of an ended fault.
type slowEnd struct{ slog.Handler }

func (h slowEnd) Handle(ctx context.Context, r slog.Record) error {
	if r.Level == slog.LevelInfo {
		time.Sleep(time.Second)
	}
	return h.Handler.Handle(ctx, r)
}

// 6d5, N8 of batch review 8: a run that fails while its success is still being
// logged. The log has the success first; else its last word would be "listens again".
func TestServeHostAPILogsTheSuccessBeforeTheFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out syncBuffer
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runs := 0
		serveHostAPI(ctx, func(context.Context) error {
			switch runs++; runs {
			case 1:
				return errors.New("port in use")
			case 2:
				time.Sleep(csiSteady + time.Second/2)
				return errors.New("accept failed")
			}
			cancel()
			return nil
		}, slog.New(slowEnd{slog.NewTextHandler(&out, nil)}))
		time.Sleep(2 * time.Second) // of fake time: a line that nobody waited for
		var order []string
		for line := range strings.Lines(out.String()) {
			for _, text := range []string{"port in use", "listens again", "accept failed"} {
				if strings.Contains(line, text) {
					order = append(order, text)
				}
			}
		}
		if !slices.Equal(order, []string{"port in use", "listens again", "accept failed"}) {
			t.Fatalf("the order is %q:\n%s", order, out.String())
		}
	})
}

// hostAPIRun is one run of a host API: how long it lasts and how it fails.
type hostAPIRun struct {
	lasts time.Duration
	err   string
}

// The host API's failure is logged once while it lasts, also when it changes
// between two causes or the API opens its port for a moment, and again when it
// returns after the API ran.
func TestServeHostAPIReportsAFaultOnce(t *testing.T) {
	taken, dies := hostAPIRun{0, "port in use"}, hostAPIRun{time.Second, "accept failed"}
	works := hostAPIRun{csiSteady + time.Second, "accept failed"}
	for name, c := range map[string]struct {
		runs                []hostAPIRun
		taken, failed, ends int
	}{
		"lasting":     {slices.Repeat([]hostAPIRun{taken}, 20), 1, 0, 0},
		"alternating": {slices.Repeat([]hostAPIRun{taken, dies}, 20), 1, 1, 0},
		"returning":   {[]hostAPIRun{dies, dies, works, dies}, 0, 2, 1},
		"two hours":   {slices.Repeat([]hostAPIRun{taken}, 2*3600+1), 3, 0, 0},
		"unstable":    {slices.Repeat([]hostAPIRun{works}, 50), 0, maxFaultLines, maxFaultLines},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var out syncBuffer
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				runs := c.runs
				serveHostAPI(ctx, func(context.Context) error {
					if len(runs) == 0 {
						cancel()
						return nil
					}
					run := runs[0]
					runs = runs[1:]
					time.Sleep(run.lasts)
					return errors.New(run.err)
				}, slog.New(slog.NewTextHandler(&out, nil)))
				taken, failed := strings.Count(out.String(), "port in use"), strings.Count(out.String(), "accept failed")
				ends := strings.Count(out.String(), `level=INFO msg="CSI host API listens again" suppressed_before=`)
				if taken != c.taken || failed != c.failed || ends != c.ends {
					t.Fatalf("%d, %d and %d lines, want %d, %d and %d:\n%s", taken, failed, ends, c.taken, c.failed, c.ends, out.String())
				}
			})
		})
	}
}

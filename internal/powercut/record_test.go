package powercut

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// peer plays the writer's side of the line protocol against Record.
type peer struct {
	t    *testing.T
	dir  string
	out  *io.PipeWriter
	in   *bufio.Scanner
	done chan *Acks
}

func startPeer(t *testing.T, r Round) *peer {
	t.Helper()
	fromWriter, toRecorder := io.Pipe()
	fromRecorder, toWriter := io.Pipe()
	p := &peer{t: t, dir: t.TempDir(), out: toRecorder, in: bufio.NewScanner(fromRecorder), done: make(chan *Acks, 1)}
	go func() {
		a, err := Record(context.Background(), r, p.dir, fromWriter, toWriter, RecordTimes{Ready: time.Minute, Hold: time.Minute, Cut: time.Minute, Drain: 50 * time.Millisecond})
		if err != nil {
			t.Errorf("record: %v", err)
		}
		_ = fromWriter.Close()
		_ = toWriter.Close()
		p.done <- a
	}()
	return p
}

func (p *peer) say(format string, args ...any) {
	if _, err := fmt.Fprintf(p.out, format+"\n", args...); err != nil {
		p.t.Fatal(err)
	}
}

// hear reads the recorder's next line.
func (p *peer) hear() string {
	p.t.Helper()
	if !p.in.Scan() {
		p.t.Fatal("the recorder said nothing")
	}
	return p.in.Text()
}

func (p *peer) requested(within time.Duration) bool {
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(p.dir, CutRequest)); err == nil {
			return true
		}
	}
	return false
}

func twoJobs() Round {
	return Round{Run: "x", Number: 1, Jobs: []Job{
		{Name: "plain", Case: CaseWrite, Kind: KindVolume, Dir: "/x/a", MinAcks: 2},
		{Name: "commit", Case: CaseCheckpoint, Kind: KindVolume, Dir: "/x/b", MinAcks: 1, Point: checkpointPoints[0]}}}
}

// TestRecordLogsBeforeItConfirms: an acknowledgement is in the log when the
// writer hears of it; the cut is asked for only when every job is ready.
func TestRecordLogsBeforeItConfirms(t *testing.T) {
	p := startPeer(t, twoJobs())
	p.say("A plain 1")
	if got := p.hear(); got != "C plain 1" {
		t.Fatalf("%q", got)
	}
	raw, err := os.ReadFile(filepath.Join(p.dir, "acks.log"))
	if err != nil || !strings.Contains(string(raw), "A plain 1\n") {
		t.Fatalf("confirmed before it was logged: %q, %v", raw, err)
	}
	p.say("A plain 2")
	_ = p.hear()
	p.say("A commit 1")
	_ = p.hear()
	if got := p.hear(); got != "G" {
		t.Fatalf("all jobs have their acknowledgements, heard %q", got)
	}
	if p.requested(200 * time.Millisecond) {
		t.Fatal("asked for the cut before the job stood at its point")
	}
	p.say("P commit %s", checkpointPoints[0])
	if got := p.hear(); got != "R" {
		t.Fatalf("every job stands at its point, heard %q", got)
	}
	if !p.requested(time.Minute) {
		t.Fatal("no request for the cut")
	}
	p.say("A plain 3")
	_ = p.hear()
	if err := os.WriteFile(filepath.Join(p.dir, CutDone), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := <-p.done
	if a.Count["plain"] != 3 || a.Count["commit"] != 1 || !a.CutAsked || a.Ended != EndedByCut || len(a.Held) != 1 {
		t.Fatalf("%+v", a)
	}
	var kept Acks
	if err := ReadJSON(filepath.Join(p.dir, "acks.json"), &kept); err != nil || kept.Count["plain"] != 3 {
		t.Fatalf("%+v, %v", kept, err)
	}
}

// TestRecordEndsWithTheCut: the stream may end before the driver has seen that
// the machine is gone. The recorder waits for the driver and keeps the time. The clock
// is synctest's: it stands still until the recorder has seen the end of the stream, which
// on a loaded machine could otherwise come after the driver's word.
func TestRecordEndsWithTheCut(t *testing.T) {
	synctest.Test(t, recordEndsWithTheCut)
}

func recordEndsWithTheCut(t *testing.T) {
	r := twoJobs()
	r.Jobs = r.Jobs[:1]
	p := startPeer(t, r)
	p.say("A plain 1")
	_ = p.hear()
	p.say("A plain 2")
	_ = p.hear()
	_ = p.hear() // G
	_ = p.hear() // R
	if !p.requested(30 * time.Second) {
		t.Fatal("no request for the cut")
	}
	closed := time.Now().UnixMilli()
	_ = p.out.Close()
	time.Sleep(time.Second)
	gone := time.Now().UnixMilli()
	if err := os.WriteFile(filepath.Join(p.dir, CutDone), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if a := <-p.done; a.Ended != EndedByCut || a.EndedMS < closed || gone-a.EndedMS < 100 {
		t.Fatalf("closed %d, gone %d: %+v", closed, gone, a)
	}
}

// TestRecordNamesOtherEnds: a writer that ends or fails before the cut is no
// evidence, and neither is a gap in its numbers.
func TestRecordNamesOtherEnds(t *testing.T) {
	p := startPeer(t, twoJobs())
	p.say("A plain 1")
	_ = p.hear()
	_ = p.out.Close()
	if a := <-p.done; a.Ended == EndedByCut || a.CutAsked {
		t.Errorf("the writer ended: %+v", a)
	}
	for _, line := range []string{"E plain no space left", "A plain 2", "A other 1", "nonsense", "P commit elsewhere"} {
		p = startPeer(t, twoJobs())
		p.say("%s", line)
		if a := <-p.done; len(a.Errors) == 0 || a.Ended == EndedByCut || a.CutAsked {
			t.Errorf("%q: %+v", line, a)
		}
	}
}

// refusedRound records round 2 of a plan whose start job says line instead of
// standing at its point, and puts it into good evidence.
func refusedRound(t *testing.T, line string) []RoundEvidence {
	t.Helper()
	e := madeUp(12, Options{})
	p := startPeer(t, e[1].Round)
	go func() {
		for p.in.Scan() { // the confirmations
		}
	}()
	for _, j := range e[1].Round.Jobs {
		for _, k := range j.Keys() {
			for n := 1; !j.Resume && n <= j.MinAcks; n++ {
				p.say("A %s %d", k, n)
			}
		}
		if syncedPoint(j.Point) {
			p.say("S %s %d %d", j.Name, j.MinAcks, 4*j.MinAcks)
		}
		if j.Point != "" && !j.Resume {
			p.say("P %s %s", j.Name, j.Point)
		}
	}
	p.say("%s", line)
	if !p.requested(time.Minute) {
		t.Fatal("no request for the cut")
	}
	if err := os.WriteFile(filepath.Join(p.dir, CutDone), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := <-p.done
	a.Count = e[1].Acks.Count
	e[1].Acks = a
	return e
}

// TestARefusedStartFails: the start job is the first opener of a volume that
// was cut. If it is refused, the volume does not open: FAIL, also when the next
// start, after another cut, opens it. A start that rebuilt is none, but has to
// say why, and half a frame is counted as everywhere else.
func TestARefusedStartFails(t *testing.T) {
	for _, tc := range []struct{ line, start, all, why string }{
		{"N start index.db: checksum mismatch", Fail, Fail, "checksum mismatch"},
		{blockLine() + "B start " + rewrote, Pass, Pass, "block 1"},
		{"B start " + rewrote, Inconclusive, Inconclusive, "nobody looked at the block"},
		{"B start " + damaged, Inconclusive, Inconclusive, "FINDING round 2 start: " + damaged},
		{"N start", Inconclusive, Inconclusive, "FINDING round 2 start"},
		{"T start torn tail in s at 738 of 985", Pass, Pass, ""},
	} {
		vs := JudgeCuts(refusedRound(t, tc.line), Options{})
		v, all := verdictOf(t, vs, CaseStart), verdictOf(t, vs, "all")
		if v.Verdict != tc.start || all.Verdict != tc.all || !strings.Contains(strings.Join(v.Why, "\n"), tc.why) {
			t.Errorf("%q: %+v, %+v", tc.line, v, all)
		}
		if tails := strings.Join(verdictOf(t, vs, "torn tails").Why, "\n"); strings.HasPrefix(tc.line, "T") != strings.Contains(tails, "738 of 985") {
			t.Errorf("%q: %s", tc.line, tails)
		}
	}
}

// syncedLog keeps what the last sync covered.
type syncedLog struct {
	mu            sync.Mutex
	raw, onDisk   strings.Builder
	syncs, failAt int
}

func (l *syncedLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.raw.Write(b)
}

func (l *syncedLog) Sync() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.syncs++; l.syncs == l.failAt {
		return errors.New("no sync")
	}
	l.onDisk.Reset()
	l.onDisk.WriteString(l.raw.String())
	return nil
}

func (l *syncedLog) has(line string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.onDisk.String(), line+"\n")
}

// TestRecordSyncsBeforeItConfirms: a line counts, and is answered, only when it
// is on this machine's disk. A log that cannot be synced ends the round.
func TestRecordSyncsBeforeItConfirms(t *testing.T) {
	for _, failAt := range []int{0, 2} {
		log := &syncedLog{failAt: failAt}
		in, toRecorder := io.Pipe()
		fromRecorder, out := io.Pipe()
		done := make(chan *Acks, 1)
		go func() {
			done <- recordTo(t.Context(), twoJobs(), t.TempDir(), log, in, out, RecordTimes{Ready: time.Minute})
			_ = out.Close()
		}()
		heard := bufio.NewScanner(fromRecorder)
		for n := 1; n <= 3; n++ {
			if _, err := fmt.Fprintf(toRecorder, "A plain %d\n", n); err != nil {
				t.Fatal(err)
			}
			if !heard.Scan() {
				if n != failAt {
					t.Fatalf("no answer to %d", n)
				}
				break
			}
			if n == failAt || !log.has(fmt.Sprintf("A plain %d", n)) {
				t.Fatalf("%q before the line was synced", heard.Text())
			}
		}
		if failAt == 0 {
			_ = toRecorder.Close()
		}
		if a := <-done; failAt > 0 && (a.Count["plain"] != failAt-1 || len(a.Errors) != 1) {
			t.Fatalf("%+v", a)
		}
	}
}

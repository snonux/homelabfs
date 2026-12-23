package powercut

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		a, err := Record(context.Background(), r, p.dir, fromWriter, toWriter, RecordTimes{Ready: 5 * time.Second, Hold: 5 * time.Second, Cut: 5 * time.Second, Drain: 50 * time.Millisecond})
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
	if !p.requested(5 * time.Second) {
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
// the machine is gone. The recorder waits for the driver and keeps the time.
func TestRecordEndsWithTheCut(t *testing.T) {
	r := twoJobs()
	r.Jobs = r.Jobs[:1]
	p := startPeer(t, r)
	p.say("A plain 1")
	_ = p.hear()
	p.say("A plain 2")
	_ = p.hear()
	_ = p.hear()
	if !p.requested(5 * time.Second) {
		t.Fatal("no request for the cut")
	}
	_ = p.out.Close()
	time.Sleep(100 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(p.dir, CutDone), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if a := <-p.done; a.Ended != EndedByCut || a.EndedMS == 0 || time.Now().UnixMilli()-a.EndedMS < 100 {
		t.Fatalf("%+v", a)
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

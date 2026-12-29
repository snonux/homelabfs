package powercut

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Files that the recorder and the driver share in a round's directory. The
// recorder makes CutRequest when the machine may be cut; the driver makes
// CutDone when the machine is gone.
const (
	CutRequest = "cut.request"
	CutDone    = "cut.done"
)

// RecordTimes bounds a recording.
type RecordTimes struct {
	Ready time.Duration // until every key has its acknowledgements
	Hold  time.Duration // from then until every held job stands at its point
	Lead  time.Duration // from then, while the streams write, until the request
	Cut   time.Duration // from the request until the machine is gone
	Drain time.Duration // for lines still on their way when it is gone
}

// DefaultTimes are the bounds of a lab round. Ready and Hold are for a disk that
// honours flushes: until every job is ready a round writes about 130 MB in 4,000
// syncs, which take 9 to 12 minutes at 250 kB/s (docs/lab/Power-cut.md, 2).
func DefaultTimes() RecordTimes {
	return RecordTimes{Ready: 15 * time.Minute, Hold: 3 * time.Minute, Lead: 200 * time.Millisecond, Cut: 2 * time.Minute, Drain: 2 * time.Second}
}

// Times are the bounds of the round. In a start case a whole start lies between the arming and
// the point, or several, and an emulated VM takes a minute and more for one.
func (r Round) Times() RecordTimes {
	t := DefaultTimes()
	if slices.ContainsFunc(r.Jobs, func(j Job) bool { return j.Start != nil }) {
		t.Hold = startHold
	}
	return t
}

// recorder is the state of one recording.
type recorder struct {
	round Round
	dir   string
	times RecordTimes
	log   logFile
	out   io.Writer
	acks  *Acks
	jobs  map[string]Job // by key
	held  map[string]time.Time
	// blocks are the reports that wait for the line that names their start.
	blocks map[string]*BlockReport
	began  time.Time
	goAt   time.Time // zero until the points were armed
	ranAt  time.Time // zero until the streams were let go
	asked  time.Time
	gone   time.Time
}

// logFile is acks.log; a test looks at the order of its calls.
type logFile interface {
	io.Writer
	Sync() error
}

// maxBatch is how many lines one sync of the log may cover. The streams do not
// wait for an answer, so many lines can be there at once.
const maxBatch = 1024

// Record is the side of the machine that is not cut. It logs each line of the
// writer and syncs the log before it confirms the line, asks for the cut when
// every job is ready and writes acks.json, also if ctx ends the recording. A line
// in the log is an acknowledgement a client could have acted on.
func Record(ctx context.Context, r Round, dir string, in io.Reader, out io.Writer, times RecordTimes) (*Acks, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, "acks.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = log.Close() }()
	if err := syncDir(dir); err != nil {
		return nil, err
	}
	a := recordTo(ctx, r, dir, log, in, out, times)
	return a, WriteJSON(filepath.Join(dir, "acks.json"), a)
}

func recordTo(ctx context.Context, r Round, dir string, log logFile, in io.Reader, out io.Writer, times RecordTimes) *Acks {
	c := &recorder{round: r, dir: dir, times: times, log: log, out: out, jobs: map[string]Job{}, held: map[string]time.Time{},
		began: time.Now(), acks: &Acks{Count: map[string]int{}, Held: map[string]int64{}, Missed: map[string]Miss{}, Writes: map[string][]WriteFailure{}, Synced: map[string]int{}, SyncedThrough: map[string]uint64{}, Daemon: map[string]string{}},
		blocks: map[string]*BlockReport{}}
	for _, j := range r.Jobs {
		for _, k := range j.Keys() {
			c.jobs[k] = j
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.loop(ctx, lines(ctx, in))
	c.acks.Open = c.open()
	return c.acks
}

// open names the starts without an answer in a round that ends without a cut.
// A start begins when the points are armed.
func (c *recorder) open() (names []string) {
	if c.acks.CutAsked || c.goAt.IsZero() {
		return nil
	}
	for _, j := range c.round.Jobs {
		if _, missed := c.acks.Missed[j.Name]; j.starts() && !missed && c.held[j.Name].IsZero() {
			names = append(names, j.Name)
		}
	}
	return names
}

// lines reads in until it ends; the channel is then closed.
func lines(ctx context.Context, in io.Reader) <-chan string {
	ch := make(chan string, maxBatch)
	go func() {
		defer close(ch)
		for s := bufio.NewScanner(in); s.Scan(); {
			select {
			case ch <- s.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

func (c *recorder) loop(ctx context.Context, ch <-chan string) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for c.acks.Ended == "" {
		select {
		case <-ctx.Done():
			c.acks.Ended = "the recorder was stopped"
		case line, ok := <-ch:
			if !ok {
				ch = nil
				c.ended()
			} else if errs := c.batch(line, ch); len(errs) > 0 {
				for _, err := range errs {
					c.acks.Errors = append(c.acks.Errors, err.Error())
				}
				c.acks.Ended = "an error"
			}
		case <-tick.C:
		}
		c.advance()
	}
}

// ended: the writer's stream ended. Before the request that is the end of the
// round. After it the cut itself may have ended the stream, so the recorder
// goes on waiting for the driver and keeps the time for the judge.
func (c *recorder) ended() {
	c.acks.EndedMS = time.Now().UnixMilli()
	if c.asked.IsZero() {
		c.acks.Ended = "the writer ended"
	}
}

func (c *recorder) look() {
	if _, err := os.Stat(filepath.Join(c.dir, CutDone)); err == nil && c.gone.IsZero() && !c.asked.IsZero() {
		c.gone = time.Now()
	}
}

// batch logs a line of the writer and those that wait behind it, syncs the log
// once, and only then acts on them in their order.
func (c *recorder) batch(first string, ch <-chan string) (errs []error) {
	batch := []string{first}
	for more := true; more && len(batch) < maxBatch; {
		select {
		case line, ok := <-ch:
			if more = ok; ok { // the loop sees a closed channel again
				batch = append(batch, line)
			}
		default:
			more = false
		}
	}
	var b strings.Builder
	for _, line := range batch {
		fmt.Fprintf(&b, "%d %s\n", time.Now().UnixMilli(), line)
	}
	if _, err := io.WriteString(c.log, b.String()); err != nil {
		return []error{err}
	}
	if err := c.log.Sync(); err != nil {
		return []error{err}
	}
	// The first error ends the round, but what the other jobs said counts too:
	// a refused start may stand behind it, or a daemon that died.
	for _, line := range batch {
		if err := c.line(line); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// line acts on one logged line of the writer.
func (c *recorder) line(text string) error {
	f := strings.SplitN(text, " ", 3)
	if f[0] == "E" {
		return errors.New(text)
	}
	if len(f) < 2 {
		return fmt.Errorf("line %q", text)
	}
	switch i := slices.IndexFunc(c.round.Jobs, func(j Job) bool { return j.Name == f[1] }); {
	case f[0] == "D" && i >= 0 && len(f) == 3 && (f[2] == stateStarts || f[2] == stateReady):
		c.acks.Daemon[f[1]] = f[2]
	case f[0] == "W" && i >= 0 && len(f) == 3:
		what, of, _ := strings.Cut(f[2], " ")
		c.acks.Seen = append(c.acks.Seen, Seen{time.Now().UnixMilli(), what, of})
	case f[0] == "A" && len(f) == 3:
		return c.ack(f[1], f[2])
	case f[0] == "P" && len(f) == 3 && i >= 0 && c.round.Jobs[i].Point == f[2] && f[2] != "":
		c.held[f[1]] = time.Now()
	case i >= 0 && f[0] == "B" && len(f) == 3:
		c.acks.Missed[f[1]] = Miss{Why: f[2], Block: c.blocks[f[1]]}
	case i >= 0 && f[0] == "S" && len(f) == 3:
		return c.synced(f[1], f[2])
	case i >= 0 && f[0] == "K" && len(f) == 3:
		b := &BlockReport{}
		c.blocks[f[1]] = b
		return json.Unmarshal([]byte(f[2]), b)
	case i >= 0 && f[0] == "F" && len(f) == 3:
		var w WriteFailure
		err := json.Unmarshal([]byte(f[2]), &w)
		c.acks.Writes[f[1]] = append(c.acks.Writes[f[1]], w)
		return err
	case i >= 0 && (f[0] == "N" || f[0] == "T" && len(f) == 3):
		m := Miss{Torn: f[0] == "T"}
		if len(f) == 3 {
			m.Error = f[2]
		}
		c.acks.Missed[f[1]] = m
	default:
		return fmt.Errorf("line %q", text)
	}
	return nil
}

// synced keeps how far a job had synced its files: "COMMAND FRAME".
func (c *recorder) synced(name, numbers string) error {
	command, frame, _ := strings.Cut(numbers, " ")
	n, err := strconv.Atoi(command)
	if err != nil {
		return err
	}
	through, err := strconv.ParseUint(frame, 10, 64)
	c.acks.Synced[name], c.acks.SyncedThrough[name] = n, through
	return err
}

// ack counts one acknowledgement and confirms it. The numbers of a key have
// no gap: a gap would be an acknowledgement that nobody logged.
func (c *recorder) ack(key, number string) error {
	n, err := strconv.Atoi(number)
	j, known := c.jobs[key]
	if err != nil || !known || n != c.acks.Count[key]+1 {
		return fmt.Errorf("acknowledgement %q of %q follows %d", number, key, c.acks.Count[key])
	}
	c.acks.Count[key] = n
	if j.Kind == KindFrames {
		return nil
	}
	return c.send(fmt.Sprintf("C %s %d", key, n))
}

func (c *recorder) send(line string) error {
	// A writer that is gone cannot be told; its end is seen on its stream.
	_, _ = io.WriteString(c.out, line+"\n")
	return nil
}

// advance moves the round on: arm the points (G), let the streams run (R), ask
// for the cut, end.
func (c *recorder) advance() {
	now := time.Now()
	if c.acks.Ended != "" {
		return
	}
	switch {
	case c.goAt.IsZero():
		if c.ready() {
			c.goAt = now
			_ = c.send("G")
		} else if now.Sub(c.began) > c.times.Ready {
			c.acks.Ended = "too few acknowledgements in time"
		}
	case c.asked.IsZero():
		if c.ranAt.IsZero() && (c.standing() || now.Sub(c.goAt) > c.times.Hold) {
			c.ranAt = now
			_ = c.send("R")
		} else if !c.ranAt.IsZero() && now.Sub(c.ranAt) >= c.times.Lead {
			c.ask(now)
		}
	case c.gone.IsZero():
		c.look()
		if now.Sub(c.asked) > c.times.Cut {
			c.acks.Ended = "no cut in time"
		}
	case now.Sub(c.gone) > c.times.Drain:
		c.acks.Ended = EndedByCut
	}
}

func (c *recorder) ready() bool {
	for key, j := range c.jobs {
		if !j.Resume && c.acks.Count[key] < j.MinAcks {
			return false
		}
	}
	return true
}

func (c *recorder) standing() bool {
	return !slices.ContainsFunc(c.round.Jobs, func(j Job) bool {
		_, missed := c.acks.Missed[j.Name]
		return j.Point != "" && c.held[j.Name].IsZero() && !missed
	})
}

func (c *recorder) ask(now time.Time) {
	for name, at := range c.held {
		c.acks.Held[name] = now.Sub(at).Milliseconds()
	}
	for _, j := range c.round.Jobs {
		if _, missed := c.acks.Missed[j.Name]; j.Point != "" && c.held[j.Name].IsZero() && !missed {
			c.acks.Waiting = append(c.acks.Waiting, j.Name)
		}
	}
	if err := os.WriteFile(filepath.Join(c.dir, CutRequest), nil, 0o600); err != nil {
		c.acks.Errors = append(c.acks.Errors, err.Error())
		c.acks.Ended = "an error"
		return
	}
	c.asked, c.acks.CutAsked = now, true
}

// WriteJSON writes a new evidence file; an existing one is never replaced.
func WriteJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	return errors.Join(err, f.Sync(), f.Close())
}

// ReadJSON reads an evidence file and refuses fields it does not know.
func ReadJSON(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

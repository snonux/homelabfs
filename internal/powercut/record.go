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
	Cut   time.Duration // from the request until the machine is gone
	Drain time.Duration // for lines still on their way when it is gone
}

// DefaultTimes are the bounds of a lab round.
func DefaultTimes() RecordTimes {
	return RecordTimes{Ready: 4 * time.Minute, Hold: time.Minute, Cut: 2 * time.Minute, Drain: 2 * time.Second}
}

// recorder is the state of one recording.
type recorder struct {
	round  Round
	dir    string
	times  RecordTimes
	log    *os.File
	out    io.Writer
	acks   *Acks
	jobs   map[string]Job // by key
	held   map[string]time.Time
	missed map[string]bool // jobs that did not reach their point
	began  time.Time
	goAt   time.Time // zero until the points were armed
	asked  time.Time
	gone   time.Time
}

// Record is the side of the machine that is not cut. It logs each line of the
// writer before it confirms it, asks for the cut when every job is ready and
// writes acks.json. A line in the log is an acknowledgement a client could
// have acted on. The log is not synced: this machine keeps its power.
func Record(ctx context.Context, r Round, dir string, in io.Reader, out io.Writer, times RecordTimes) (*Acks, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, "acks.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = log.Close() }()
	c := &recorder{round: r, dir: dir, times: times, log: log, out: out, jobs: map[string]Job{}, held: map[string]time.Time{}, missed: map[string]bool{},
		began: time.Now(), acks: &Acks{Count: map[string]int{}, Held: map[string]int64{}}}
	for _, j := range r.Jobs {
		for _, k := range j.Keys() {
			c.jobs[k] = j
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.loop(ctx, lines(ctx, in))
	return c.acks, WriteJSON(filepath.Join(dir, "acks.json"), c.acks)
}

// lines reads in until it ends; the channel is then closed.
func lines(ctx context.Context, in io.Reader) <-chan string {
	ch := make(chan string)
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
			} else if err := c.line(line); err != nil {
				c.acks.Errors = append(c.acks.Errors, err.Error())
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

// line logs one line of the writer, then acts on it.
func (c *recorder) line(text string) error {
	if _, err := fmt.Fprintf(c.log, "%d %s\n", time.Now().UnixMilli(), text); err != nil {
		return err
	}
	f := strings.SplitN(text, " ", 3)
	if f[0] == "E" {
		return errors.New(text)
	}
	if len(f) < 2 {
		return fmt.Errorf("line %q", text)
	}
	switch i := slices.IndexFunc(c.round.Jobs, func(j Job) bool { return j.Name == f[1] }); {
	case f[0] == "A" && len(f) == 3:
		return c.ack(f[1], f[2])
	case f[0] == "P" && len(f) == 3 && i >= 0 && c.round.Jobs[i].Point == f[2] && f[2] != "":
		c.held[f[1]] = time.Now()
	case f[0] == "N" && i >= 0:
		c.missed[f[1]] = true
	default:
		return fmt.Errorf("line %q", text)
	}
	return nil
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
	if j.Kind != KindVolume {
		return nil
	}
	return c.send(fmt.Sprintf("C %s %d", key, n))
}

func (c *recorder) send(line string) error {
	// A writer that is gone cannot be told; its end is seen on its stream.
	_, _ = io.WriteString(c.out, line+"\n")
	return nil
}

// advance moves the round on: arm the points, ask for the cut, end.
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
		if c.standing() || now.Sub(c.goAt) > c.times.Hold {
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
		return j.Point != "" && c.held[j.Name].IsZero() && !c.missed[j.Name]
	})
}

func (c *recorder) ask(now time.Time) {
	for name, at := range c.held {
		c.acks.Held[name] = now.Sub(at).Milliseconds()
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

package powercut

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A reset of the guest cannot show whether bhyve honours the guest's flushes:
// what bhyve wrote to the image file stays in the host's memory. So the flush
// test counts. The guest appends n times with fsync and n times without, and
// the host counts the syncs of the image file by bhyve in both times.

// FlushEvidence is the result of one flush test (flush.json).
type FlushEvidence struct {
	// Asked is the number of appends in each part; the Done fields are how
	// many the guest finished.
	Asked       int `json:"asked"`
	SyncedDone  int `json:"synced_done"`
	ControlDone int `json:"control_done"`
	// Synced and Control are the host's counts during the two parts.
	Synced  int `json:"synced"`
	Control int `json:"control"`
	// SyncedLate and ControlLate: the guest may still have appended when the
	// trace of that part had ended, so its count may be too low.
	SyncedLate  bool `json:"synced_late,omitempty"`
	ControlLate bool `json:"control_late,omitempty"`
	// Calls is what the trace of the part with fsync saw, by the name of the
	// call. It is only there if Synced is 0, to explain that.
	Calls map[string]int `json:"calls,omitempty"`
}

// Appends writes n small frames to a new file, each with an fsync or, for the
// control, without, and returns how many it wrote. It begins none later than
// within after its start (0: no limit), so that a slow disk gives a lower
// number and no error.
func Appends(path string, n int, sync bool, pause, within time.Duration) (int, error) {
	begin := time.Now()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	const size = 4 << 10
	for i := range n {
		if within > 0 && time.Since(begin) >= within {
			return i, f.Close()
		}
		_, err := f.WriteAt(Frame(1, 0, i+1, size), int64(i)*size)
		if err == nil && sync {
			err = f.Sync()
		}
		if err != nil {
			return i, errors.Join(err, f.Close())
		}
		time.Sleep(pause)
	}
	return n, f.Close()
}

var (
	syncCall = regexp.MustCompile(`\bCALL\s+(?:fsync|fdatasync)\((0x[0-9a-f]+|\d+)\)`)
	anyCall  = regexp.MustCompile(`\bCALL\s`)
	callSum  = regexp.MustCompile(`^COUNT (\S+) (\d+)$`)
)

// CountSyncs counts the fsync and fdatasync calls on one descriptor in the
// text of kdump. A text without any system call is an error, not a zero.
func CountSyncs(in io.Reader, fd int64) (int, error) {
	calls, n := 0, 0
	s := bufio.NewScanner(in)
	for s.Scan() {
		if anyCall.MatchString(s.Text()) {
			calls++
		}
		m := syncCall.FindStringSubmatch(s.Text())
		if m == nil {
			continue
		}
		if got, err := strconv.ParseInt(m[1], 0, 64); err == nil && got == fd {
			n++
		}
	}
	if err := s.Err(); err != nil {
		return 0, err
	}
	if calls == 0 {
		return 0, errors.New("powercut: the trace holds no system call")
	}
	return n, nil
}

// CallTable reads the lines "COUNT NAME N" that power-cut-host.sh prints: how
// often bhyve made each call while it was traced. Older traces have none.
func CallTable(in io.Reader) (map[string]int, error) {
	calls := map[string]int{}
	s := bufio.NewScanner(in)
	for s.Scan() {
		if m := callSum.FindStringSubmatch(s.Text()); m != nil {
			n, err := strconv.Atoi(m[2])
			if err != nil {
				return nil, err
			}
			calls[m[1]] += n
		}
	}
	return calls, s.Err()
}

// saw is the table as text, the most frequent call first.
func saw(calls map[string]int) string {
	names := slices.SortedFunc(maps.Keys(calls), func(a, b string) int {
		return cmp.Or(cmp.Compare(calls[b], calls[a]), strings.Compare(a, b))
	})
	for i, name := range names {
		names[i] = fmt.Sprintf("%s %d", name, calls[name])
	}
	return strings.Join(names, ", ")
}

// JudgeFlush judges whether the guest's flushes become syncs of the image.
func JudgeFlush(e FlushEvidence) Verdict {
	v := Verdict{Name: "flush", Verdict: Inconclusive, Why: []string{fmt.Sprintf(
		"%d appends each: %d syncs of the image with fsync, %d without", e.Asked, e.Synced, e.Control)}}
	if e.Synced == 0 && len(e.Calls) > 0 {
		v.Why = append(v.Why, "with fsync the trace saw these calls instead: "+saw(e.Calls))
	}
	switch {
	case e.Asked < 100 || e.SyncedDone != e.Asked || e.ControlDone != e.Asked:
		v.Why = append(v.Why, fmt.Sprintf("the guest finished %d and %d of %d appends, 100 needed", e.SyncedDone, e.ControlDone, e.Asked))
	case e.SyncedLate || e.ControlLate:
		v.Why = append(v.Why, "a trace may have ended before the appends, so its count may be too low")
	case e.Synced < e.Asked/10:
		v.Verdict = Fail
	case e.Control > e.Asked/10:
		v.Why = append(v.Why, "the control has syncs too, so the count tells nothing")
	case e.Synced >= e.Asked:
		v.Verdict = Pass
	default:
		v.Why = append(v.Why, "fewer syncs than requests")
	}
	return v
}

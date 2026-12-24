package smokeadapter

// Attacks on the comparison with the owner's journal: more segments than are copied, segments
// that grow, get their closed name or go while they are copied, and frames without a commit.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// segmentsOnDisk writes the frames of a journal as n segments with the names that the daemon gives.
func segmentsOnDisk(t *testing.T, out []byte, n int) (host string, names []string) {
	t.Helper()
	var all [][]byte
	var numbers []uint64
	frames(t, out, func(f record.Record, raw []byte) []byte {
		all, numbers = append(all, raw), append(numbers, f.Header.Sequence)
		return nil
	})
	host = t.TempDir()
	dir := filepath.Join(host, "volume/source/segments/v/r/n/e00000000000000000001/owner")
	must(t, os.MkdirAll(dir, 0o700))
	for i := range n {
		from, to := i*len(all)/n, (i+1)*len(all)/n
		var data []byte
		for _, f := range all[from:to] {
			data = append(data, f...)
		}
		name := fmt.Sprintf("%020d-%020d.hfj", numbers[from], numbers[to-1])
		if i == n-1 {
			name = fmt.Sprintf("%020d-open.hfj", numbers[from])
		}
		names = append(names, filepath.Join(dir, name))
		must(t, os.WriteFile(names[i], data, 0o600))
	}
	return host, names
}

// copied runs the owner's script; before is sh that runs right before the call number at of wc
// (or head, sort).
func copied(t *testing.T, host, program string, at int, before string) (string, error) {
	t.Helper()
	bin := t.TempDir()
	if program != "" {
		must(t, writeProgram(bin+"/"+program, fmt.Sprintf(`#!/bin/sh
n=$(cat %[1]s/n 2>/dev/null || echo 0); echo $((n+1)) >%[1]s/n
if [ "$n" = %[2]d ]; then :; %[3]s
fi
PATH=/usr/bin:/bin exec %[4]s "$@"
`, bin, at, before, program)))
	}
	c, err := script{name: "journal", body: journalBody, args: []string{host, strconv.Itoa(maxJournal)}}.command()
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, "sh", "-c", c.line)
	run.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	raw, err := run.Output()
	said, last := lastLine(string(raw))
	if last != plainTag+" journal done" {
		return "", fmt.Errorf("%w: %.200q", err, last)
	}
	return said, nil
}

func TestJournalCopyAttacks(t *testing.T) {
	t.Parallel()
	out, from, to, o := journalOf(t)
	judge := func(said string) error {
		kept, err := replay([]byte(said), from, to, o)
		if err == nil {
			err = o.matches(kept)
		}
		return err
	}
	// Whole in one to three segments; over more than three the beginning is missed.
	for n := 1; n <= 6; n++ {
		host, _ := segmentsOnDisk(t, out, n)
		said, err := copied(t, host, "", 0, "")
		must(t, err)
		switch err := judge(said); {
		case n <= 3 && err != nil:
			t.Errorf("%d segments: %v", n, err)
		case n > 3 && (err == nil || !strings.Contains(err.Error(), "is due")):
			t.Errorf("%d segments: %v", n, err)
		}
	}
	// What comes at each moment of the copy. "good" says whether the step may still pass.
	for name, tc := range map[string]struct {
		program string
		before  string // %[1]s the oldest segment, %[2]s the open one, %[3]s its closed name
		good    bool
	}{
		"grows before its size":        {"wc", `printf garbage >>'%[2]s'`, true},
		"grows after its size":         {"head", `printf garbage >>'%[2]s'`, true},
		"the oldest goes before":       {"wc", `unlink '%[1]s' 2>/dev/null`, false},
		"the oldest goes after":        {"head", `unlink '%[1]s' 2>/dev/null`, false},
		"gets shorter after its size":  {"head", `truncate -s 200 '%[2]s'`, false},
		"gets its closed name before":  {"wc", `mv '%[2]s' '%[3]s' 2>/dev/null`, false},
		"gets its closed name between": {"head", `mv '%[2]s' '%[3]s' 2>/dev/null`, false},
	} {
		for at := range 3 {
			host, names := segmentsOnDisk(t, out, 3)
			open := names[2]
			said, err := copied(t, host, tc.program, at, fmt.Sprintf(tc.before, names[0], open, strings.Replace(open, "open", fmt.Sprintf("%020d", to.Sequence), 1)))
			if err != nil && !strings.Contains(err.Error(), "failed: whole segment") {
				t.Errorf("%s, call %d: no last words: %v", name, at, err)
			}
			// The first two calls of wc come before the one for the open segment.
			if err == nil && (at == 0 && strings.HasPrefix(name, "the oldest goes") || at < 2 && strings.HasPrefix(name, "gets its closed name")) {
				t.Errorf("%s: the script did not see it", name)
			}
			if err == nil {
				err = judge(said)
			}
			if tc.good && err != nil {
				t.Errorf("%s, call %d: %v", name, at, err)
			}
			if !tc.good && err == nil {
				t.Logf("%s, call %d: whole all the same", name, at)
			} else if !tc.good {
				t.Logf("%s, call %d: %v", name, at, err)
			}
		}
	}
}

// Each frame in turn is the last that the daemon's position names, and each is taken away: no
// state but the last one passes, and none that is not whole.
func TestReplayAtEachPosition(t *testing.T) {
	t.Parallel()
	out, from, to, o := journalOf(t)
	kinds := map[uint64]string{}
	frames(t, out, func(f record.Record, raw []byte) []byte {
		kinds[f.Header.Sequence] = fmt.Sprintf("%T", f.Payload)
		return raw
	})
	var pass, open []string
	for n := from.Sequence + 1; n <= to.Sequence; n++ {
		at := *to
		at.Sequence = n
		kept, err := replay(out, from, &at, o)
		if err == nil && o.matches(kept) == nil {
			pass = append(pass, fmt.Sprintf("%d %s", n, kinds[n]))
			if kinds[n] == "record.Mutation" {
				open = append(open, strconv.FormatUint(n, 10))
			}
		}
		without := frames(t, out, func(f record.Record, raw []byte) []byte {
			if f.Header.Sequence == n {
				return nil
			}
			return raw
		})
		if kept, err := replay(without, from, to, o); err == nil {
			t.Errorf("without frame %d (%s): %v", n, kinds[n], kept)
		}
	}
	if len(open) != 0 || len(pass) == 0 {
		t.Errorf("with an open mutation the record is met at %q, in all at %q", open, pass)
	}
	t.Logf("frames %d to %d; the record is met at %q; with an open mutation at %q", from.Sequence+1, to.Sequence, pass, open)
}

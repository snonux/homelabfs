//go:build linux

package daemoncli

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// afterSighup gives answers to a daemon that an operator started with SIGHUP after the one
// automatic restart was used, and says whether another one is allowed now.
func afterSighup(t *testing.T, r *csiRig, broken func(*supervisor), answers ...answer) (allowed bool, log string) {
	t.Helper()
	name := filepath.Join(r.file.Dir, killedFile)
	put(t, name, []byte(`{"format_version":1,"verdict":"restarted"}`))
	s, said := inProcess(t, r)
	defer s.rec.close()
	s.judges, s.used = true, true
	if broken != nil {
		broken(s)
	}
	d := &child{s: s, ready: true, arms: true}
	for _, a := range answers {
		d.answered(t.Context(), a)
	}
	_, err := os.Lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if gone := err != nil; gone == s.used || gone == d.arms {
		t.Errorf("the file is gone: %t, but used %t and arms %t", gone, s.used, d.arms)
	}
	return !s.used, said.String()
}

func says(a csihostapi.Answer) answer { return answer{csi: &admin.NFSCSI{Answer: string(a)}} }

// TestSighupArmsOnlyWhatIsSettled (review 3 of mc5, C1): SIGHUP allows another automatic restart, and
// ends the alarm, once its daemon serves or if no stage is recorded. It never does while a stage is
// recorded that is not served, whatever its state, or while the records cannot be read.
func TestSighupArmsOnlyWhatIsSettled(t *testing.T) {
	without := keyOnRig(t)
	with := fakeRig(t, true)
	if stages, err := readStages(t.Context(), with.file.Dir); err != nil || len(stages) != 1 {
		t.Fatal(stages, err)
	}
	busy := func(s *supervisor) { s.records.busy.Store(true) }
	elsewhere := func(s *supervisor) { s.elsewhere = true }
	bad := says(csihostapi.AnswerRefusing)
	bad.err = errors.New("a worker that hangs")
	for what, c := range map[string]struct {
		r      *csiRig
		broken func(*supervisor)
		a      answer
		want   bool
	}{
		"no stage, IO":                      {without, nil, says(csihostapi.AnswerRefusing), true},
		"no stage, JUKEBOX":                 {without, nil, says(csihostapi.AnswerWaiting), true},
		"no stage, a bad answer":            {without, nil, bad, false},
		"no stage, no answer":               {without, nil, answer{err: errors.New("none")}, false},
		"no stage, a daemon that is older":  {without, nil, says(csihostapi.AnswerNone), false},
		"no stage, an answer of tomorrow":   {without, nil, says("tomorrow"), false},
		"the records' disk hangs":           {without, busy, says(csihostapi.AnswerRefusing), false},
		"the records may be somewhere else": {without, elsewhere, says(csihostapi.AnswerRefusing), false},
		"a stage, served":                   {with, nil, says(csihostapi.AnswerServing), true},
		"a stage, IO":                       {with, nil, says(csihostapi.AnswerRefusing), false},
		"a stage, JUKEBOX":                  {with, nil, says(csihostapi.AnswerWaiting), false},
	} {
		t.Run(what, func(t *testing.T) {
			got, log := afterSighup(t, c.r, c.broken, c.a, c.a)
			if got != c.want {
				t.Errorf("another restart is allowed: %t\n%s", got, log)
			}
			if n := strings.Count(log, "until it is known whether a stage is recorded"); n != 0 != (c.broken != nil) || n > 1 {
				t.Errorf("said %d times that the records cannot be read:\n%s", n, log)
			}
		})
	}
	// A later answer is looked at again: the stage has ended, or is served.
	if got, log := afterSighup(t, with, nil, says(csihostapi.AnswerWaiting), says(csihostapi.AnswerServing)); !got {
		t.Error("a stage that is served in the end:", log)
	}
}

// TestSighupArmsNotWithDamagedRecords: records that are there and say nothing count as a stage.
func TestSighupArmsNotWithDamagedRecords(t *testing.T) {
	r := keyOnRig(t)
	put(t, filepath.Join(r.file.Dir, "records", "records"), []byte("{"))
	if got, log := afterSighup(t, r, nil, says(csihostapi.AnswerRefusing)); got || !strings.Contains(log, "stays spent") {
		t.Errorf("allowed %t:\n%s", got, log)
	}
}

// TestSighupArmsNotForAStageThatEnds: a stage counts until its record is gone, in every state.
func TestSighupArmsNotForAStageThatEnds(t *testing.T) {
	r := fakeRig(t, true)
	name := filepath.Join(r.file.Dir, "records", "records")
	head, body, _ := strings.Cut(string(get(t, name)), "\n")
	magic := head[:len(head)-2*sha256.Size]
	for _, state := range []csirecord.State{csirecord.Closing, csirecord.Releasing} {
		ends := strings.Replace(body, `"State":"staged","End":""`, `"State":"`+string(state)+`","End":"unmounted"`, 1)
		put(t, name, fmt.Appendf(nil, "%s%x\n%s", magic, sha256.Sum256([]byte(ends)), ends))
		if stages, err := readStages(t.Context(), r.file.Dir); err != nil || len(stages) != 1 || stages[0].State != state {
			t.Fatal("fixture:", stages, err)
		}
		if got, log := afterSighup(t, r, nil, says(csihostapi.AnswerRefusing)); got {
			t.Error(state, "another restart is allowed:", log)
		}
	}
}

// TestSpentWithAKeySwitchedOnLater (review 3, C2, one way further): the key was off when this
// supervisor began, so it looked at no killed.json. An operator's SIGHUP finds it on.
func TestSpentWithAKeySwitchedOnLater(t *testing.T) {
	r := keyOnRig(t)
	put(t, filepath.Join(r.file.Dir, killedFile), []byte(spentText))
	s, _ := inProcess(t, r)
	s.c.NFSRestartAfterKill = false
	if s.remember(); s.used {
		t.Fatal("fixture: the key is off")
	}
	if err := s.prepare(t.Context()); err != nil || !s.used {
		t.Errorf("the restart is spent, no daemon serves, and the alarm says 0: %v", err)
	}
}

// TestSpentIsInRecall: both looks of remember failed, and only the last one before the start works.
func TestSpentIsInRecall(t *testing.T) {
	r := keyOnRig(t)
	for text, starts := range map[string]bool{restartedText: true, spentText: false} {
		put(t, filepath.Join(r.file.Dir, killedFile), []byte(text))
		s, _ := inProcess(t, r)
		s.judges = true
		if err := s.recall(); (err == nil) != starts || !s.used {
			t.Errorf("%s: %v, used %t", text, err, s.used)
		}
		s.rec.close()
	}
}

// TestRefusingSaysWhatSigusr1Does (review 3, N2): with the key an operator reads that the signal was
// taken, since killed.json does not name it. Without the key nothing is new.
func TestRefusingSaysWhatSigusr1Does(t *testing.T) {
	for _, on := range []bool{true, false} {
		s, log := inProcess(t, keyOnRig(t))
		s.judges, s.reason = on, "failmode=continue"
		stopped, done := (&refusal{s: s}).signal(t.Context(), syscall.SIGUSR1)
		if stopped || done || strings.Contains(log.String(), "SIGUSR1 changes nothing") != on {
			t.Errorf("the key %t: stopped %t, done %t:\n%s", on, stopped, done, log)
		}
	}
}

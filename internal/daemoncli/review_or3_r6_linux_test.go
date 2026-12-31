package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

// rvReal is the operator with the real commands at the old directories, where the author's test has its own statements and marks.
type rvReal struct {
	*operator
	dirs  []Config
	files []string
	n     int
}

func newRvReal(x *rolling) *rvReal {
	r := &rvReal{operator: newOperator(x)}
	r.stated()
	return r
}

// stated is rollback-state at all directories so far and at those that the configurations name now.
func (r *rvReal) stated() {
	r.t.Helper()
	for m, c := range r.configs {
		r.unlocked(m)
		r.dirs = append(r.dirs, c)
	}
	r.again()
}

func (r *rvReal) again() {
	r.t.Helper()
	r.files, r.n = nil, r.n+1
	for i, c := range r.dirs {
		name := r.file("real-" + itoa(r.n) + "-" + itoa(i))
		says, err := r.ran("rollback-state", "--config", configName(c), "--set", r.received.Cut.Set.String(), "--out", name)
		if err != nil {
			r.t.Fatalf("directory %d: %v", i, err)
		}
		r.t.Logf("directory %d: %v", i, says)
		r.files = append(r.files, name)
	}
	r.statements = r.files
}

func (r *rvReal) at(w map[string]any) string {
	r.t.Helper()
	command := strings.Fields(w["command"].(string))
	if command[0] == "rollback-install" {
		return r.does(w)
	}
	order := w["order"].(string)
	for i, name := range r.files {
		all, err := readStatements([]string{name})
		if err != nil {
			r.t.Fatal(err)
		}
		if h, err := all[0].Digest(); err != nil || hexHash(h) != w["statement"] {
			continue
		}
		r.says(command[0], "--config", configName(r.dirs[i]), "--order", order, "--out", order+".done")
		return order + ".done"
	}
	r.t.Fatalf("%v is for no directory", w)
	return ""
}

func (r *rvReal) goesTo(plan, dir, stop string) {
	r.t.Helper()
	var answers []string
	for range 10 {
		says, err := r.runs(plan, dir, answers...)
		if err != nil {
			r.t.Fatal(err)
		}
		if says["committed"] == true {
			r.committed()
			return
		}
		answers = nil
		for _, x := range says["waits_for"].([]any) {
			w := x.(map[string]any)
			if stop != "" && strings.HasSuffix(w["command"].(string), stop) {
				return
			}
			answers = append(answers, r.at(w))
		}
	}
	r.t.Fatal("no end")
}

func TestRvTheWholeWayWithTheRealCommands(t *testing.T) {
	for name, stop := range map[string]string{"once": "-", "again before L3": "rollback-shut", "again before L5": "--view", "again before the record": "--record", "again before the authority": "--authority", "again behind the commit": ""} {
		t.Run(name, func(t *testing.T) {
			x := newRolling(t)
			r := newRvReal(x)
			r.checked("report")
			x.ordered = true
			x.fresh(0x61, nil)
			says, err := r.plans("report", "plan")
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("slots %v, lost %v", says["slots_lost_at_most"], says["lost_frames"])
			first := says["transition"].(string)
			r.approves("plan")
			if stop == "-" {
				r.goesTo("plan", "run", "")
			} else {
				r.goesTo("plan", "run", stop)
				x.stop()
				r.stated()
				r.checked("report-2")
				x.fresh(0x71, nil)
				if _, err := r.plans("report-2", "plan-2", "--supersede", first); err != nil {
					t.Fatal(err)
				}
				r.approves("plan-2")
				r.goesTo("plan-2", "run-2", "")
			}
			x.forms()
			x.makes(1, 2)
			x.has(1, 2)
		})
	}
}

// The volume of a rollback formed, served and was taken over. Then it goes back to the same set once more.
func TestRvOnceMoreBehindATakeover(t *testing.T) {
	x := newRolling(t)
	r := newRvReal(x)
	r.checked("report")
	x.ordered = true
	x.fresh(0x61, nil)
	says, err := r.plans("report", "plan")
	if err != nil {
		t.Fatal(err)
	}
	first := says["transition"].(string)
	r.approves("plan")
	r.goesTo("plan", "run", "")
	served := hexHash(r.hash)
	x.forms()
	x.makes(1, 2)
	x.has(1, 2)
	x.takes(0xc2)
	x.floors()
	x.takenOver()
	x.has(2)
	x.stop()
	r.stated()
	r.checked("report-2")
	x.fresh(0x71, nil)
	if _, err := r.plans("report-2", "plan-1", "--supersede", first); err == nil {
		t.Fatal("without --served")
	} else {
		t.Log(err)
	}
	now, err := x.p.ctl.GetActivation(t.Context(), x.next.Volumes[0].Volume)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.plans("report-2", "plan-1", "--supersede", first, "--served", served); err == nil || !strings.Contains(err.Error(), now.Activation.Authority) {
		t.Fatalf("without a word for the successor: %v", err)
	}
	says, err = r.plans("report-2", "plan-2", "--supersede", first, "--served", served, "--served", now.Activation.Authority)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("slots %v, lost %v", says["slots_lost_at_most"], says["lost_frames"])
	r.approves("plan-2")
	r.goesTo("plan-2", "run-2", "")
	x.forms()
	active, err := x.p.ctl.GetActivation(t.Context(), x.next.Volumes[0].Volume)
	if err != nil || active.Activation.Authority != hexHash(x.hash) {
		t.Fatalf("%+v, %v", active, err)
	}
}

// A new daemon starts again between the last step of its node and the commit. Its order is answered, so the run commits an authority of a launch
// that is gone. Nothing may serve under it, and the way of the runbook has to lead out.
func TestRvANewDaemonStartsAgainBeforeTheCommit(t *testing.T) {
	x := newRolling(t)
	r := newRvReal(x)
	r.checked("report")
	x.ordered = true
	x.fresh(0x61, nil)
	says, err := r.plans("report", "plan")
	if err != nil {
		t.Fatal(err)
	}
	first := says["transition"].(string)
	r.approves("plan")
	r.goesTo("plan", "run", "--authority")
	says, err = r.runs("plan", "run")
	if err != nil {
		t.Fatal(err)
	}
	var answers []string
	for _, w := range says["waits_for"].([]any) {
		answers = append(answers, r.at(w.(map[string]any)))
	}
	x.stopOne(0)
	opts := x.opts() // as with --ordered-formation-dir the start is refused
	func() {
		defer func() {
			if e := recover(); e != nil {
				t.Logf("the start: %v", e)
			}
		}()
		x.startOne(0, opts)
	}()
	says, err = r.runs("plan", "run", answers...)
	t.Logf("the run: %v, %v", says, err)
	time.Sleep(8 * time.Second)
	for m, s := range x.serves {
		held, ok := s.node.Held()
		t.Logf("daemon %d: installed %t, first write %v, held %t %v", m, s.node.Replication().Installed(), s.node.Replication().FirstWriteWait(), ok, held.Err)
	}
	if x.allReady() {
		t.Error("all are ready under an authority of a launch that is gone")
	}
	x.stop()
	r.stated()
	r.checked("report-2")
	x.fresh(0x71, nil)
	if _, err := r.plans("report-2", "plan-2", "--supersede", first); err != nil {
		t.Fatal(err)
	}
	r.approves("plan-2")
	r.goesTo("plan-2", "run-2", "")
	x.forms()
}

// The node died without its note of the ends, and the journal that it wrote itself is gone.
func TestRvTheOwnJournalIsGone(t *testing.T) {
	x := newRolling(t)
	x.unlocked(1)
	root := filepath.Join(x.configs[1].ControlDir, "normal-journal")
	before := x.state(1)
	if err := errors.Join(os.Remove(filepath.Join(x.configs[1].ControlDir, endsFile)), os.RemoveAll(filepath.Join(root, "origin-v3"))); err != nil {
		t.Fatal(err)
	}
	raw, err := x.at(1, "rollback-state")
	if err != nil {
		t.Logf("refused: %v", err)
		return
	}
	s, err := rollback.DecodeStatement(raw)
	t.Errorf("a statement with %d journals where there were %d, and no word: %v", len(s.Streams), len(before.Streams), err)
}

// The rollback is committed and never forms: A is lost first. B and C take the volume over and serve. No directory has a committed.json, and the
// plan of the runbook's "begin again" says nothing of the writes that were made since.
const rvWrites = 20

func TestRvATakeoverOfARestoredVolumeThatNeverFormed(t *testing.T) {
	x := newRolling(t)
	r := newRvReal(x)
	r.checked("report")
	x.ordered = true
	x.fresh(0x61, nil)
	says, err := r.plans("report", "plan")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the first plan: %v slots", says["slots_lost_at_most"])
	first := says["transition"].(string)
	r.approves("plan")
	r.goesTo("plan", "run", "")
	for m := range x.configs {
		x.p.await("daemon "+itoa(m)+" to install", func() bool { return x.serves[m].node.Replication().Installed() })
	}
	time.Sleep(3 * time.Second)
	x.floors()
	x.takenOver()
	x.makes(rvWrites, 2)
	x.stop()
	r.stated()
	for m := range x.configs {
		journal := openRoot(t, filepath.Join(x.configs[m].ControlDir, "normal-journal"))
		for i := range x.configs {
			streams, err := segment.OriginStreams(t.Context(), journal, x.before.Cluster, x.before.Volumes[0].Volume, x.node(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, stream := range streams {
				var slots []uint64
				for _, raw := range x.s.frames(journal, stream) {
					f, err := record.DecodeNormal(raw)
					if err != nil {
						t.Fatal(err)
					}
					if g, ok := f.Payload.(record.NormalGrant); ok {
						slots = append(slots, g.Slot.Serial)
					}
				}
				t.Logf("node %d, stream of node %d, epoch %d: grants of slots %v", m, i, stream.Epoch, slots)
			}
		}
	}
	statements, err := readStatements(r.files)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range statements {
		t.Logf("directory %d: committed %x, slots %v, %d authorities", i, s.Committed, s.Slots, len(s.Authorities))
	}
	r.checked("report-2")
	x.fresh(0x71, nil)
	says, err = r.plans("report-2", "plan-2", "--supersede", first)
	if err == nil && says["slots_lost_at_most"].(float64) < rvWrites {
		t.Errorf("%d writes were acknowledged since, and the plan says that at most %v slots are lost", rvWrites, says["slots_lost_at_most"])
	}
	if err == nil {
		t.Errorf("the successor served, and a plan that only begins again was made without --served: %v slots", says["slots_lost_at_most"])
	} else {
		t.Log(err)
	}
}

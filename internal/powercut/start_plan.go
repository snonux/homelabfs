package powercut

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
)

// The start cases: cuts of the real daemon in a start without a sync of each object, in a
// clean stop, in the removal of old workspaces, and when trim is set later
// (docs/lab/Power-cut-starts.md). They are rounds of their own, with the recorder, the
// record of the cut and the unsynced control stream of every other round.
//
//   - Each case but the last has one volume, which goes on from round to round. The plan says
//     what it holds, so the state after the cut is known without a word from the guest. A
//     volume with trim can never again be one that ran without it, so there each round has
//     its own.
//   - The daemon is the real one, without a hook. This process looks at what it does: a
//     file that appears, a count of them, a commit of its index. At a point that must not
//     pass it stops the daemon with SIGSTOP and looks again.
//   - A round that missed its point says so, and does not count.

// KindStart is the kind of the job; there is one in a round.
const KindStart = "old-workspaces"

// startJob is its name.
const startJob = "old"

// The cases are numbered as in the review that asks for them. startCounter is case 2 on a
// dataset with sync=disabled: it must lose acknowledged bytes, and the judge must say FAIL.
const (
	startReplay = 1 + iota
	startAfterLast
	startStop
	startRemoval
	startTrim
	startCounter
	startCases = startTrim
)

// Where a round of them is cut.
const (
	pointReplay  = "start.replay"    // held: in the replay, before LAST
	pointLast    = "start.last"      // held: LAST names the new workspace
	pointServed  = "start.served"    // it runs, so long after LAST
	pointCommit  = "stop.committed"  // held: a commit of the stop is written, STOPPED is not
	pointStopped = "stop.stopped"    // so long after STOPPED
	pointRemoval = "removal"         // held: a part of the old workspace is gone
	pointFirst   = "trim.first"      // so long after REUSE, in the first start with trim
	pointRedo    = "trim.next-start" // held: in the next start, before it is ready
	pointNext    = "trim.next"       // so long after that start wrote REUSE again
)

// What a stretch of commands does.
const (
	modeBase   = "base"   // files of one byte
	modeMake   = "make"   // new files, each with a write
	modeChange = "change" // writes and renames of files that are there: no new object
)

// Where the quota of the dataset is lowered to what is used, in a round of the removal.
const (
	quotaRemoval = "removal" // once LAST names the new workspace, so the removal is at the quota
	quotaReplay  = "replay"  // near the end of the replay, so its index and LAST are too
)

const (
	// startFiles are the files of a new volume. More make a longer replay, but a volume without trim
	// takes 14,336 operations and then no change any more (docs/NFS-guest-path.md, 2c5). A file
	// takes 4 when it is made and 2 each time that all are compared, and a round compares twice:
	// with 300 files cases 1 and 4 were full in round 12 (runs r6 and r7). mostFiles last 12 rounds.
	startFiles, mostFiles, startRounds = 200, 250, 12
	// tailOps change files after the copy of the journal that is put back later. They make no
	// object, so only an index can say that they were there.
	tailOps = 4
	// startSpread is how far the cuts of a case are spread.
	startSpread = 10_000
)

// Stretch is a number of commands of one mode.
type Stretch struct {
	Mode string `json:"mode"`
	N    int    `json:"n"`
}

// StartPlan is what a start case has beyond a job.
type StartPlan struct {
	Case int `json:"case"`
	// Past is what the volume holds before the round; the first of it are its first files.
	Past []Stretch `json:"past"`
	// Mode is what the round writes.
	Mode string `json:"mode"`
	// PauseMS lies between the round's beginning and the start, AfterMS between what the
	// point waits for and the cut.
	PauseMS int `json:"pause_ms"`
	AfterMS int `json:"after_ms"`
	// Part is the percentage of the replay or the removal at which it is held.
	Part int `json:"part"`
	// Quota is where the quota falls to what is used and Slack bytes.
	Quota string `json:"quota"`
	Slack int64  `json:"slack"`
}

// removes says that the daemon has the key remove_old_workspaces.
func (p StartPlan) removes() bool { return p.Case != startTrim }

// exchanged says that an older journal is put in place before the real one comes back.
func (p StartPlan) exchanged() bool {
	return p.Case == startAfterLast || p.Case == startStop || p.Case == startCounter
}

// spread is the i-th of 12 steps from 0 to startSpread.
func spread(i int) int { return i % 12 * startSpread / 11 }

// startPlanOf is round n of a case, for a volume with that past. Neighbouring rounds are far
// apart, so that a run that ends early is spread too.
func startPlanOf(c, n int, past []Stretch) (p StartPlan, point string) {
	i := (n - 1) * 5 % 12
	p = StartPlan{Case: c, Past: past, Mode: modeMake, PauseMS: spread(i)}
	if n%2 == 0 {
		p.Mode = modeChange
	}
	switch c {
	case startReplay:
		point, p.Part = pointReplay, 5+(n-1)*7%12*8
	case startAfterLast:
		point, p.PauseMS, p.AfterMS = pointServed, 0, spread(i)
		if n == 1 {
			point = pointLast
		}
	case startCounter:
		point, p.PauseMS, p.AfterMS = pointServed, 0, 2000
	case startStop:
		point, p.Mode = pointCommit, modeChange
		if n%2 == 0 {
			point, p.PauseMS, p.AfterMS = pointStopped, 0, (n/2-1)%6*startSpread/5
		}
	case startRemoval:
		point, p.Part = pointRemoval, (n-1)*7%12*8
		if n%2 == 0 {
			// 64 KiB, so that the quota refuses the first step too.
			p.Quota, p.Slack = quotaRemoval, []int64{0, 64 << 10, 0}[n/4%3]
			if n%4 == 0 {
				p.Quota, p.Slack = quotaReplay, []int64{4 << 20, 256 << 10, 1 << 20}[n/4%3]
			}
		}
	case startTrim:
		point = trimPoint(&p, n)
	}
	if past == nil {
		p.Past = []Stretch{{modeBase, 2 * startFiles}, {modeChange, tailOps}}
	}
	return p, point
}

func trimPoint(p *StartPlan, n int) string {
	switch {
	case n%2 == 1:
		p.PauseMS, p.AfterMS = 0, n/2*5%6*startSpread/5
		return pointFirst
	case n%4 == 2:
		return pointRedo
	}
	p.PauseMS, p.AfterMS = 0, (n/4-1)%3*startSpread/2
	return pointNext
}

// PlanStart is round n of a start case. before is the evidence of the round before it, nil
// for the first: what that one found is what this one goes on from.
func PlanStart(run, root string, c, n int, before *RoundEvidence) (Round, error) {
	return PlanStartFiles(run, root, c, n, 0, before)
}

// PlanStartFiles is PlanStart with so many files in a new volume; 0: startFiles.
func PlanStartFiles(run, root string, c, n, files int, before *RoundEvidence) (Round, error) {
	if c < startReplay || c > startCounter {
		return Round{}, fmt.Errorf("powercut: start case %d", c)
	}
	if files > mostFiles || n > startRounds {
		return Round{}, fmt.Errorf("powercut: round %d with %d files: a volume's history lasts %d rounds with at most %d files", n, files, startRounds, mostFiles)
	}
	var past []Stretch
	place := fmt.Sprintf("c%d", c)
	if c == startTrim {
		place = fmt.Sprintf("c%d/r%02d", c, n)
	} else if n > 1 {
		if before == nil {
			return Round{}, fmt.Errorf("powercut: round %d needs the one before it", n)
		}
		var err error
		if past, err = before.leaves(c, n); err != nil {
			return Round{}, err
		}
	}
	p, point := startPlanOf(c, n, past)
	if past == nil && files > 0 {
		p.Past[0].N = 2 * files
	}
	r := Round{Run: run, Number: n}
	r.Jobs = []Job{
		{Name: startJob, Case: startCase(c), Kind: KindStart, Dir: filepath.Join(root, "starts", place, "v"), Seed: seedOf(run, 0, 100+c), Point: point, Start: &p},
		{Name: "control", Case: CaseControl, Kind: KindFrames, Dir: filepath.Join(root, "frames", fmt.Sprintf("s%d-%02d-control", c, n)), Seed: seedOf(run, n, 100+c),
			FrameBytes: 4 << 10, Streams: 1, NoSync: true, MinAcks: frameAcks},
	}
	return r, nil
}

// ReadStartRound reads what PlanStart needs of the round in dir.
func ReadStartRound(dir string) (*RoundEvidence, error) {
	e := &RoundEvidence{}
	if err := ReadJSON(filepath.Join(dir, "round.json"), &e.Round); err != nil {
		return nil, err
	}
	return e, ReadJSON(filepath.Join(dir, "verify.json"), &e.Results)
}

// startCase names a case in its verdict.
func startCase(c int) string { return fmt.Sprintf("start-%d", c) }

// leaves is what the volume holds after the round: its past, what the cut left of the
// commands of the round, and what the tool wrote after it.
func (e RoundEvidence) leaves(c, n int) ([]Stretch, error) {
	i := slices.IndexFunc(e.Round.Jobs, func(j Job) bool { return j.Start != nil })
	if i < 0 || e.Round.Jobs[i].Start.Case != c || e.Round.Number != n-1 {
		return nil, fmt.Errorf("powercut: the round before is not round %d of start case %d", n-1, c)
	}
	k := slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == startJob })
	if k < 0 || !keeps(e.Results[k], e.Results[k].Logged) {
		return nil, errors.New("powercut: the round before did not find its volume whole")
	}
	p := e.Round.Jobs[i].Start
	return append(slices.Clone(p.Past), Stretch{p.Mode, e.Results[k].At}, Stretch{modeChange, tailOps}), nil
}

// startScript gives the commands of the stretches. The same seed and stretches give the
// same commands.
type startScript struct {
	rng   *rand.Rand
	model map[string][]byte
	names []string // the files, a renamed one in its old place
	last  string   // made and not written yet
	next  int
}

// script is the script behind the past of the volume.
func (p StartPlan) script(seed uint64) *startScript {
	s := &startScript{rng: rand.New(rand.NewPCG(seed, 0x57a7)), model: map[string][]byte{}}
	for _, x := range p.Past {
		s.run(x)
	}
	return s
}

func (s *startScript) run(x Stretch) {
	for range x.N {
		s.Next(x.Mode)
	}
}

// Next is the next command, which the model then holds.
func (s *startScript) Next(mode string) Op {
	o := s.choose(mode)
	o.applyTo(s.model)
	return o
}

func (s *startScript) choose(mode string) Op {
	fresh := func() string { s.next++; return fmt.Sprintf("f%06d", s.next) }
	if mode != modeChange {
		if s.last == "" {
			s.last = fresh()
			s.names = append(s.names, s.last)
			return Op{Kind: "create", Name: s.last}
		}
		o := Op{Kind: "write", Name: s.last, Data: make([]byte, 1)}
		if mode == modeMake {
			o.Data = make([]byte, 1+s.rng.IntN(600))
		}
		s.last = ""
		fill(s.rng, o.Data)
		return o
	}
	i := s.rng.IntN(len(s.names))
	name := s.names[i]
	if s.rng.IntN(4) == 0 {
		o := Op{Kind: "rename", Name: name, To: fresh()}
		if s.names[i] = o.To; s.last == name {
			s.last = o.To
		}
		return o
	}
	o := Op{Kind: "write", Name: name, Data: make([]byte, 1+s.rng.IntN(600)), Off: int64(s.rng.IntN(len(s.model[name]) + 1))}
	fill(s.rng, o.Data)
	return o
}

// find says after how many commands of the round the volume has the state got, as FindState
// does. The script then stands there.
func (p StartPlan) find(seed uint64, logged int, got map[string][]byte) (s *startScript, at int, outcome, why string) {
	s = p.script(seed)
	s.run(Stretch{p.Mode, logged})
	why = diff(got, s.model)
	for at = logged; at <= logged+Window; at++ {
		if diff(got, s.model) == "" {
			return s, at, OutcomeOK, ""
		}
		s.Next(p.Mode)
	}
	if len(why) > 600 {
		why = why[:600] + " and more"
	}
	s = p.script(seed)
	for at = range logged {
		if len(got) == len(s.model) && diff(got, s.model) == "" {
			return s, at, OutcomeLost, why
		}
		s.Next(p.Mode)
	}
	return s, -1, OutcomeWrong, why
}

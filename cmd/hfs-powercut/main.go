// Command hfs-powercut is the tool of the power-cut test (task o55). It is a
// lab tool: it only uses new directories, writes synthetic data and is part of
// no daemon. docs/lab/Power-cut.md says how tools/lab/power-cut-window.sh
// drives it.
//
//	workstation: plan, plan-start, record, logged, flush-count, judge, judge-start
//	guest:       init, volumes, write, verify, verify-left, appends, fill-init, fill,
//	             fill-verify, bench-init, bench, j0
//
// Exit status of judge and judge-start: 0 PASS, 1 FAIL, 4 INCONCLUSIVE. Every other error is 2.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/powercut"
)

// options are the flags of all subcommands; each uses the few it needs.
type options struct {
	run, root, round, acks, out, dir, kind, attempt, syncedTrace, controlTrace string
	number, logged, n, segments, repeats, syncedDone, controlDone, seed        int
	fd, bytes                                                                  int64
	before, startCases                                                         string
	start, files                                                               int
	trim, undo, trimmed, daemon, nosync, drop, syncedLate, controlLate         bool
	within                                                                     time.Duration
	args                                                                       []string
}

type command func(context.Context, options) error

var commands = map[string]command{
	"plan": plan, "plan-start": planStart, "judge-start": judgeStart, "record": record, "logged": logged, "flush-count": flushCount, "judge": judge,
	"init": initRound, "volumes": volumes, "write": write, "verify": verify, "verify-left": verifyLeft, "appends": appends,
	"fill-init": fillInit, "fill": fill, "fill-verify": fillVerify, "bench-init": benchInit, "bench": bench, "j0": j0,
}

func main() {
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: hfs-powercut COMMAND [flags]; see docs/lab/Power-cut.md")
		os.Exit(2)
	}
	o, err := parse(os.Args[1], os.Args[2:])
	if err == nil {
		err = commands[os.Args[1]](context.Background(), o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hfs-powercut:", err)
		os.Exit(2)
	}
}

func parse(name string, args []string) (options, error) {
	var o options
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.StringVar(&o.run, "run", "", "run name")
	f.StringVar(&o.root, "root", "", "the run's directory in the guest")
	f.StringVar(&o.round, "round", "", "round.json")
	f.StringVar(&o.acks, "acks", "", "acks.json")
	f.StringVar(&o.out, "out", "", "directory of the evidence")
	f.StringVar(&o.dir, "dir", "", "new directory or file of this step")
	f.StringVar(&o.kind, "kind", "", "workload: payload or index")
	f.StringVar(&o.attempt, "attempt", "", "attempt.json of fill")
	f.StringVar(&o.syncedTrace, "synced", "", "kdump text of the appends with fsync")
	f.StringVar(&o.controlTrace, "control", "", "kdump text of the appends without")
	f.StringVar(&o.before, "before", "", "folder of the round before, for plan-start; empty for the first")
	f.StringVar(&o.startCases, "cases", "", "start cases that judge-start must find, as 1,2; empty: those that are there")
	f.IntVar(&o.start, "case", 0, "start case, 1 to 5; 6 is the counter-test")
	f.IntVar(&o.files, "files", 0, "files of a start case's new volume; 0: as many as the case wants")
	f.IntVar(&o.number, "number", 0, "round number, from 1")
	f.IntVar(&o.logged, "logged", 0, "what the round before acknowledged for its left volume")
	f.IntVar(&o.n, "n", 0, "how many")
	f.IntVar(&o.segments, "segments", 64, "journal segments")
	f.IntVar(&o.repeats, "repeats", 5, "repeats")
	f.IntVar(&o.syncedDone, "synced-done", 0, "appends the guest finished with fsync")
	f.IntVar(&o.controlDone, "control-done", 0, "appends the guest finished without")
	f.BoolVar(&o.syncedLate, "synced-late", false, "the trace may have ended before the appends with fsync")
	f.BoolVar(&o.controlLate, "control-late", false, "the trace may have ended before the appends without")
	f.DurationVar(&o.within, "within", 0, "begin no append later than this; 0: no limit")
	f.Int64Var(&o.fd, "fd", -1, "bhyve's descriptor of the image file")
	f.Int64Var(&o.bytes, "bytes", 1<<30, "journal bytes")
	f.IntVar(&o.seed, "seed", 0, "number of the attempt of fill, from 1; with the run it gives the seed and the filler")
	f.BoolVar(&o.trim, "trim", false, "with the trim cases (opt-in)")
	f.BoolVar(&o.undo, "undo", false, "with the undo case (opt-in)")
	f.BoolVar(&o.trimmed, "trimmed", false, "with the start of a trimmed volume, in place of the plain start case, and a first trim (opt-in)")
	f.BoolVar(&o.daemon, "daemon", false, "with the real daemon and its trim key (opt-in; homelabfs beside this tool)")
	f.BoolVar(&o.nosync, "nosync", false, "without fsync")
	f.BoolVar(&o.drop, "drop-clean-frames", false, "remove frame files that hold nothing but whole frames")
	err := f.Parse(args)
	o.args = f.Args()
	return o, err
}

// show prints a result as JSON; the driver keeps it as evidence.
func show(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", " ")
	return e.Encode(v)
}

func readRound(o options) (powercut.Round, error) {
	var r powercut.Round
	if err := powercut.ReadJSON(o.round, &r); err != nil {
		return r, err
	}
	return r, r.Validate()
}

func (o options) cases() powercut.Options {
	return powercut.Options{Trim: o.trim, Undo: o.undo, Trimmed: o.trimmed, Daemon: o.daemon}
}

func plan(_ context.Context, o options) error {
	r := powercut.PlanRound(o.run, o.root, o.number, o.logged, o.cases())
	if err := errors.Join(r.Validate(), r.Supported()); err != nil {
		return err
	}
	return show(r)
}

// planStart plans a round of a start case behind what the round before found.
func planStart(_ context.Context, o options) error {
	var before *powercut.RoundEvidence
	if o.before != "" {
		var err error
		if before, err = powercut.ReadStartRound(o.before); err != nil {
			return err
		}
	}
	r, err := powercut.PlanStartFiles(o.run, o.root, o.start, o.number, o.files, before)
	if err = errors.Join(err, r.Validate()); err != nil {
		return err
	}
	return show(r)
}

// record runs the writer's command (ssh to the guest) and records it. The
// command is killed at the end: after a cut it only waits for a dead peer. SIGTERM
// ends the recording only: the driver sends it when a cut hit nothing, and what the
// writer said until then must still be judged.
func record(ctx context.Context, o options) error {
	recording, stop := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer stop()
	r, err := readRound(o)
	if err != nil {
		return err
	}
	if len(o.args) == 0 {
		return fmt.Errorf("record needs the writer's command")
	}
	cmd := exec.CommandContext(ctx, o.args[0], o.args[1:]...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	a, err := powercut.Record(recording, r, o.out, out, in, r.Times())
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err != nil {
		return err
	}
	fmt.Printf("asked for the cut: %v, held: %d, ended: %s %s\n", a.CutAsked, len(a.Held), a.Ended, strings.Join(a.Errors, "; "))
	return nil
}

// logged prints what the round acknowledged for the volume that it leaves to
// the next round.
func logged(_ context.Context, o options) error {
	r, a, err := readBoth(o)
	if err != nil {
		return err
	}
	for _, j := range r.Jobs {
		if j.Left {
			fmt.Println(a.Count[j.Name])
			return nil
		}
	}
	return fmt.Errorf("the round leaves no volume")
}

func flushCount(_ context.Context, o options) error {
	if o.fd < 0 {
		return fmt.Errorf("flush-count needs -fd")
	}
	count := func(path string) (int, error) {
		f, err := os.Open(path)
		if err != nil {
			return 0, err
		}
		defer func() { _ = f.Close() }()
		return powercut.CountSyncs(f, o.fd)
	}
	synced, err := count(o.syncedTrace)
	if err != nil {
		return err
	}
	control, err := count(o.controlTrace)
	if err != nil {
		return err
	}
	e := powercut.FlushEvidence{Asked: o.n, SyncedDone: o.syncedDone, ControlDone: o.controlDone, Synced: synced, Control: control,
		SyncedLate: o.syncedLate, ControlLate: o.controlLate}
	if synced == 0 {
		f, err := os.Open(o.syncedTrace)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		if e.Calls, err = powercut.CallTable(f); err != nil {
			return err
		}
	}
	return show(e)
}

func judge(_ context.Context, o options) error {
	vs, err := powercut.JudgeAll(o.args, o.cases())
	if err != nil {
		return err
	}
	if len(o.args) == 0 {
		return fmt.Errorf("judge needs a folder of evidence")
	}
	return tell(vs)
}

func judgeStart(_ context.Context, o options) error {
	if len(o.args) != 1 {
		return fmt.Errorf("judge-start needs the folder of one run")
	}
	var asked []int
	for _, c := range strings.FieldsFunc(o.startCases, func(r rune) bool { return r == ',' }) {
		n, err := strconv.Atoi(c)
		if err != nil {
			return err
		}
		asked = append(asked, n)
	}
	vs, err := powercut.JudgeStartRun(o.args[0], asked)
	if err != nil {
		return err
	}
	return tell(vs)
}

// tell prints the verdicts and ends with the status of the last one.
func tell(vs []powercut.Verdict) error {
	for _, v := range vs {
		fmt.Printf("%s %s\n", v.Verdict, v.Name)
		for _, w := range v.Why {
			fmt.Printf("  %s\n", w)
		}
	}
	switch vs[len(vs)-1].Verdict {
	case powercut.Pass:
		return nil
	case powercut.Fail:
		os.Exit(1)
	}
	os.Exit(4)
	return nil
}

func initRound(ctx context.Context, o options) error {
	r, err := readRound(o)
	if err != nil {
		return err
	}
	return powercut.Init(ctx, r)
}

// volumes prints the directories of the round's new volumes, for the script
// that mounts a dataset over their empty workspaces.
func volumes(_ context.Context, o options) error {
	r, err := readRound(o)
	if err != nil {
		return err
	}
	for _, j := range r.Jobs {
		if j.Kind == powercut.KindVolume && !j.Resume {
			fmt.Println(j.Dir)
		}
	}
	return nil
}

func write(ctx context.Context, o options) error {
	r, err := readRound(o)
	if err != nil {
		return err
	}
	return powercut.Write(ctx, r, os.Stdin, os.Stdout)
}

// readBoth reads the plan of a round and what was logged in it.
func readBoth(o options) (r powercut.Round, a powercut.Acks, err error) {
	if r, err = readRound(o); err == nil {
		err = powercut.ReadJSON(o.acks, &a)
	}
	return r, a, err
}

func verifyLeft(ctx context.Context, o options) error {
	r, a, err := readBoth(o)
	if err != nil {
		return err
	}
	res, err := powercut.VerifyLeft(ctx, r, &a)
	if err != nil {
		return err
	}
	return show(res)
}

func verify(ctx context.Context, o options) error {
	r, a, err := readBoth(o)
	if err != nil {
		return err
	}
	res, err := powercut.Verify(ctx, r, &a)
	if err != nil {
		return err
	}
	if err := show(res); err != nil || !o.drop {
		return err
	}
	for _, x := range res {
		i := slices.IndexFunc(r.Jobs, func(j powercut.Job) bool { return j.Name == x.Job })
		if j := r.Jobs[i]; j.Kind == powercut.KindFrames && x.Clean() {
			if err := os.RemoveAll(j.Dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func appends(_ context.Context, o options) error {
	n, err := powercut.Appends(o.dir, o.n, !o.nosync, 20*time.Millisecond, o.within)
	fmt.Println(n)
	return err
}

func fillInit(ctx context.Context, o options) error { return powercut.BenchInit(ctx, o.dir) }

// fullJob is the volume of one attempt of the full case.
func (o options) fullJob() (powercut.Job, error) {
	if o.run == "" || o.seed < 1 {
		return powercut.Job{}, fmt.Errorf("fill needs -run and -seed")
	}
	return powercut.FullJob(o.dir, o.run, o.seed), nil
}

func fill(ctx context.Context, o options) error {
	j, err := o.fullJob()
	if err != nil {
		return err
	}
	a, err := powercut.FillExisting(ctx, j)
	if err != nil {
		return err
	}
	return show(a)
}

func fillVerify(ctx context.Context, o options) error {
	j, err := o.fullJob()
	if err != nil {
		return err
	}
	var a powercut.FullAttempt
	if err := powercut.ReadJSON(o.attempt, &a); err != nil {
		return err
	}
	r := powercut.VerifyFull(ctx, j, a)
	a.Result = &r
	return show(a)
}

func benchInit(ctx context.Context, o options) error { return powercut.BenchInit(ctx, o.dir) }

func bench(ctx context.Context, o options) error {
	r, err := powercut.Bench(ctx, o.dir, o.kind, o.n)
	if err != nil {
		return err
	}
	return show(r)
}

func j0(ctx context.Context, o options) error {
	r, err := powercut.SyncTimes(ctx, o.dir, o.segments, o.bytes, o.repeats)
	if err != nil {
		return err
	}
	return show(r)
}

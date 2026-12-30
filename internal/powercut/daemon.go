package powercut

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The daemon job: the real homelabfs serves a new disposable volume of the round with
// "trim": true, and this process is its NFS client in the same machine. Nothing in the
// daemon is changed for it, so there is no point at which it can be held: it is cut while
// it runs. What the job waits for is seen from outside, in the files of the journal.
//
// The key stands only in the config.json that initDaemon writes into the round's own
// directory.

const (
	// daemonTrimmed: a trim has unlinked the beginning of the journal, and the client
	// writes on until the cut.
	daemonTrimmed = "daemon.trimmed"
	// daemonStarts: from then on the daemon is killed as soon as it is ready and has
	// taken a few writes, and started again, so that the cut falls into a start or close
	// to one. The last D line says which; the judge wants some of the first kind.
	daemonStarts = "daemon.starts"
	// cycleWrites give the next start something to redo.
	cycleWrites = 3

	daemonReady = 2 * time.Minute
	endWait     = 10 * time.Second
	// daemonBudget: the journal may hold four times this, and the daemon trims at a
	// part of that. The script's file has 4 MiB.
	daemonBudget = 8 << 20
)

// daemonEnv is the program and its two addresses. They lie on lo0 of the guest
// (power-cut-guest.sh adds them for the time of a boot), so nothing listens on a network:
// nfs-serve refuses 127.0.0.1 and wants a client that is not itself.
type daemonEnv struct {
	program        string
	listen, client string
	// reserved: the daemon takes only source ports below 1024. The stand-in of the
	// tests, which need no root, takes all.
	reserved bool
}

var daemonHere = func() (daemonEnv, error) {
	self, err := os.Executable()
	return daemonEnv{program: filepath.Join(filepath.Dir(self), "homelabfs"), listen: "10.254.254.1:20490", client: "10.254.254.2", reserved: true}, err
}

func daemonConfig(dir string) string { return filepath.Join(dir, "config.json") }

// daemonVolume is the volume_dir, which has the journal in source, as nfsdev has it.
func daemonVolume(dir string) string { return filepath.Join(dir, "volume") }

// initDaemon makes node, configuration and volume with the daemon's own commands.
func initDaemon(ctx context.Context, dir string) error {
	return initDaemonWith(ctx, dir, filepath.Join(dir, "control"), daemonBudget, map[string]any{"trim": true})
}

// initDaemonWith is initDaemon with another budget and other keys. control is the daemon's
// control_dir; if it is not in dir, a link there leads to it.
func initDaemonWith(ctx context.Context, dir, control string, budget int, keys map[string]any) error {
	env, err := daemonHere()
	if err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	if inside := filepath.Join(dir, "control"); inside != control {
		if err := os.Symlink(control, inside); err != nil {
			return err
		}
	}
	out, err := env.run(ctx, "node-init", "--control", control)
	if err != nil {
		return err
	}
	var node struct {
		ID string `json:"node_id"`
	}
	if err := json.Unmarshal(out, &node); err != nil {
		return fmt.Errorf("node-init said %q: %w", out, err)
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6], id[8] = id[6]&15|64, id[8]&63|128
	config := map[string]any{"format_version": 1, "node_id": node.ID, "volume_id": fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		"control_dir": control, "volume_dir": daemonVolume(dir), "mountpoint": filepath.Join(dir, "mount"),
		"nfs_listen": env.listen, "nfs_client": env.client, "nfs_logical_bytes": budget}
	maps.Copy(config, keys)
	if err := WriteJSON(daemonConfig(dir), config); err != nil {
		return err
	}
	_, err = env.run(ctx, "volume-init", "--config", daemonConfig(dir), "--disposable-validation")
	return err
}

// run runs a command of the daemon that ends by itself.
func (d daemonEnv) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, daemonReady)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.program, args...)
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("homelabfs %s: %w: %s", args[0], err, strings.TrimSpace(errs.String()))
	}
	return out, nil
}

// served is a running nfs-serve and the client of its volume.
type served struct {
	cmd    *exec.Cmd
	client *nfsClient
	exited chan struct{}
	err    error // of the process, once exited is closed
}

// serveDaemon starts nfs-serve and returns when it serves. What it logs goes to
// daemon.log in dir; if it ends early, its last lines are the error.
func serveDaemon(dir string, started func(*served)) (*served, error) {
	return serveDaemonWith(dir, true, daemonReady, started)
}

// serveDaemonWith is serveDaemon for a configuration with the key trim or without. limit is how
// long the start may take.
func serveDaemonWith(dir string, trim bool, limit time.Duration, started func(*served)) (*served, error) {
	env, err := daemonHere()
	if err != nil {
		return nil, err
	}
	if err := removeStaleSocket(dir); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, "daemon.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	tail := &lastBytes{}
	d := &served{exited: make(chan struct{})}
	d.cmd = exec.Command(env.program, "nfs-serve", "--config", daemonConfig(dir), "--disposable-validation")
	d.cmd.Stderr = io.MultiWriter(tail, log) // in this order: a log that is full takes no reason away
	out, err := d.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := d.cmd.Start(); err != nil {
		return nil, err
	}
	ready := make(chan string, 1)
	go d.follow(out, log, ready)
	if started != nil {
		started(d)
	}
	if err := d.wait(ready, tail, trim, limit); err != nil {
		return nil, err
	}
	if d.client, err = dialNFS(env.listen, netip.MustParseAddr(env.client), env.reserved); err != nil {
		d.kill()
		return nil, err
	}
	return d, nil
}

// follow reads what the daemon says until it ends. It says more after its first line,
// and a pipe that nobody reads would kill it there.
func (d *served) follow(out io.Reader, log io.WriteCloser, ready chan<- string) {
	lines := bufio.NewReader(out)
	line, _ := lines.ReadString('\n')
	ready <- line
	_, _ = io.Copy(log, lines)
	d.err = d.cmd.Wait()
	_ = log.Close()
	close(d.exited)
}

// wait returns when the daemon has said that it serves, and that it trims or not.
func (d *served) wait(ready <-chan string, tail *lastBytes, trim bool, limit time.Duration) error {
	select {
	case line := <-ready:
		var r struct {
			Trim bool `json:"trim"`
		}
		if line == "" {
			<-d.exited
			return fmt.Errorf("the daemon did not start: %v: %s", d.err, tail)
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil || r.Trim != trim {
			d.kill()
			return fmt.Errorf("the daemon's ready line does not say that it trims (want %v): %q", trim, line)
		}
	case <-time.After(limit):
		d.kill()
		return fmt.Errorf("the daemon was not ready after %v: %s", limit, tail)
	}
	return nil
}

// removeStaleSocket does what the operator does after a crash (Administration.md, "Socket
// and authentication"): a daemon that lost its power leaves its admin socket, no start
// takes that name again, and none removes it. A socket that something answers stays.
func removeStaleSocket(dir string) error {
	names, err := filepath.Glob(filepath.Join(dir, "control", "admin-*.sock"))
	for _, name := range names {
		c, dialed := net.Dial("unix", name)
		if dialed == nil {
			return errors.Join(c.Close(), fmt.Errorf("a daemon still answers at %s", name))
		}
		if !errors.Is(dialed, syscall.ECONNREFUSED) {
			return dialed
		}
		err = errors.Join(err, os.Remove(name))
	}
	return err
}

// kill is SIGKILL: the daemon says nothing to its volume.
func (d *served) kill() {
	_ = d.cmd.Process.Kill()
	<-d.exited
	if d.client != nil {
		d.client.close()
	}
}

// stop is the clean end, SIGTERM.
func (d *served) stop() error {
	d.client.close()
	if err := d.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	return d.end()
}

// end waits for a daemon that has its SIGTERM.
func (d *served) end() error {
	select {
	case <-d.exited:
		return d.err
	case <-time.After(daemonReady):
		d.kill()
		return fmt.Errorf("the daemon did not stop within %v", daemonReady)
	}
}

// lastBytes keeps the end of what is written to it.
type lastBytes struct{ b []byte }

func (l *lastBytes) Write(p []byte) (int, error) {
	l.b = append(l.b, p...)
	l.b = l.b[max(0, len(l.b)-2000):]
	return len(p), nil
}
func (l *lastBytes) String() string { return strings.TrimSpace(string(l.b)) }

// endDaemons kills what still runs: the recorder is gone, and a daemon that outlives this
// process would hold its volume. It holds that until it is dead, so this waits for it.
func (w *writer) endDaemons() {
	w.mu.Lock()
	var ending []*served
	for d := range w.served {
		_ = d.cmd.Process.Kill()
		ending = append(ending, d)
	}
	w.mu.Unlock()
	late := time.After(endWait)
	for _, d := range ending {
		select {
		case <-d.exited:
		case <-late:
			return // a process that a kill does not end waits for its disk
		}
	}
}

// serve starts the daemon of the job and tells the recorder when.
func (w *writer) serve(j Job) (*served, error) {
	return w.serveWith(j, true, daemonReady, nil)
}

// serveWith is serve for a configuration with the key trim or without. began gets the
// process as soon as it runs.
func (w *writer) serveWith(j Job, trim bool, limit time.Duration, began func(*served)) (*served, error) {
	w.say("D %s %s", j.Name, stateStarts)
	d, err := serveDaemonWith(j.Dir, trim, limit, func(d *served) {
		if began != nil {
			defer began(d)
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.served == nil {
			w.served = map[*served]bool{}
		}
		w.served[d] = true
		if w.ended {
			_ = d.cmd.Process.Kill()
		}
	})
	if err == nil {
		w.say("D %s %s", j.Name, stateReady)
	}
	return d, err
}

func (w *writer) killServed(d *served) {
	d.kill()
	w.mu.Lock()
	delete(w.served, d)
	w.mu.Unlock()
}

// daemon writes through the daemon until the cut. Once every job is ready and the
// journal has lost its beginning, it stands at its point.
func (w *writer) daemon(_ context.Context, j Job) error {
	d, err := w.serve(j)
	if err != nil {
		return err
	}
	s, held, since := j.script(), false, 0
	for n := 1; n <= maxOps; n++ {
		if !w.admit(j.Name, n) {
			return nil
		}
		began := time.Now()
		if err := d.client.run(s.Next()); err != nil {
			err = fmt.Errorf(commandFailed+"%d: %w", n, err)
			if held {
				err = fmt.Errorf("%s: %w", behindPoint, err)
			}
			return err
		}
		w.say("A %s %d", j.Name, n)
		if since++; held && j.Point == daemonStarts && since >= cycleWrites {
			w.killServed(d)
			if d, err = w.serve(j); err != nil {
				w.miss(j, fmt.Errorf("the start after a kill behind command %d: %w", n, err))
				return nil
			}
			since = 0
		}
		if held || n < j.MinAcks {
			continue
		}
		select {
		case <-w.armed:
		case <-time.After(tick(n, time.Since(began))):
			continue
		}
		first, err := firstFrame(daemonVolume(j.Dir))
		if err != nil {
			return err
		}
		if held = first > 1; held {
			w.say("P %s %s", j.Name, j.Point)
		}
	}
	return fmt.Errorf(neverCut+" %d commands", maxOps)
}

// How the errors of a daemon job begin. A cut ends the writer without a word, so a
// command that failed did so while the machine ran, and the fault is the daemon's; no other
// rule would see it, as the volume may open later. That holds before the job's point too,
// where the first trim runs.
const (
	commandFailed = "command "
	behindPoint   = "behind its point" // then the command
	neverCut      = "no cut within"    // says nothing of the daemon
)

// diedByItself reads the errors of the job's daemon. fault is a command that failed. unknown
// is any other one, as that of its first start: it can be the set-up, or the daemon.
func (e RoundEvidence) diedByItself(job Job) (fault, unknown string) {
	if e.Acks == nil || job.Kind != KindDaemon {
		return "", ""
	}
	for _, text := range e.Acks.Errors {
		why, ok := strings.CutPrefix(text, "E "+job.Name+" ")
		why = strings.TrimPrefix(why, behindPoint+": ")
		switch {
		case !ok || strings.HasPrefix(why, neverCut):
		case strings.HasPrefix(why, commandFailed):
			return why, ""
		default:
			unknown = why
		}
	}
	return "", unknown
}

// What a D line says of the daemon.
const (
	stateStarts = "starts"
	stateReady  = "ready"
)

// neverTrimmed is why the volume of a daemon job is no sample.
const neverTrimmed = "the journal still has its beginning after the cut"

// errUntrimmed: the job asks for a volume whose journal has lost its beginning.
var errUntrimmed = errors.New("this round cannot test the start of a trimmed volume")

// firstFrame is the number of the first frame that the journal of a volume still has.
func firstFrame(dir string) (uint64, error) {
	files, err := journalFiles(dir)
	// A trim can unlink a file while the directory is read.
	for i := 0; errors.Is(err, os.ErrNotExist) && i < 10; i++ {
		files, err = journalFiles(dir)
	}
	if err != nil || len(files) == 0 {
		return 0, errors.Join(err, fmt.Errorf("no journal in %s", dir))
	}
	number, _, _ := strings.Cut(filepath.Base(files[0]), "-")
	return strconv.ParseUint(number, 10, 64)
}

// tornText is the refusal of half a frame in the daemon's log (segment.TornTail).
var tornText = regexp.MustCompile(`incomplete journal tail (\S+) at (\d+) of (\d+)`)

// verifyDaemon starts the daemon on what the cut left, compares the volume with the
// script, writes on, stops cleanly and starts once more. Half a frame at the journal's end
// is cut off with the daemon's own command; the snapshot of the round keeps it.
func verifyDaemon(ctx context.Context, j Job, logged int) Result {
	r := Result{Job: j.Name, Outcome: OutcomeRefused, Logged: logged, At: -1}
	err := r.checkDaemon(j)
	if err != nil {
		if m := tornText.FindStringSubmatch(err.Error()); m != nil {
			r.Tail = &Tail{File: m[1]}
			r.Tail.At, _ = strconv.ParseInt(m[2], 10, 64)
			r.Tail.Size, _ = strconv.ParseInt(m[3], 10, 64)
			refusal := err
			if err = repairTail(ctx, j.Dir); err == nil {
				err = r.checkDaemon(j)
			}
			if err != nil {
				err = errors.Join(refusal, err)
			} else if r.Outcome == OutcomeOK {
				r.Outcome = OutcomeTorn
			}
		}
	}
	if err != nil {
		r.Outcome, r.Error = OutcomeRefused, strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	return r
}

// planDigest is the line of the dry run that has to be confirmed.
var planDigest = regexp.MustCompile(`(?m)^plan: +(\S+)$`)

func repairTail(ctx context.Context, dir string) error {
	env, err := daemonHere()
	if err != nil {
		return err
	}
	args := []string{"volume-repair-tail", "--config", daemonConfig(dir), "--disposable-validation"}
	out, err := env.run(ctx, args...)
	if err != nil {
		return err
	}
	m := planDigest.FindSubmatch(out)
	if m == nil {
		return fmt.Errorf("volume-repair-tail gave no plan: %q", out)
	}
	_, err = env.run(ctx, append(args, "--confirm", string(m[1]))...)
	return err
}

// checkDaemon fills in what verifyVolume's check does. The volume is the daemon's, so how
// its two starts took the kept store is read from what each of them logged.
func (r *Result) checkDaemon(j Job) error {
	r.Reused, r.Fallback, r.Block, r.Unverified, r.Unmeasured = false, "", nil, 0, ""
	first, err := firstFrame(daemonVolume(j.Dir))
	if err != nil {
		return err
	}
	if first <= 1 {
		r.unmeasured(neverTrimmed)
	}
	from, sized := logEnd(j.Dir)
	want, err := r.recovered(j)
	r.took(startSaid(j.Dir, from, sized))
	if err != nil || r.Outcome != OutcomeOK {
		return err
	}
	from, sized = logEnd(j.Dir)
	err = startedAgain(j, want)
	r.tookAgain(startSaid(j.Dir, from, sized))
	return err
}

// recovered starts the daemon on what the cut left, finds the volume's state, runs further
// commands and stops it. It returns what the volume has to hold then.
func (r *Result) recovered(j Job) (map[string][]byte, error) {
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		return nil, err
	}
	got, err := d.client.snapshot()
	if err != nil {
		d.kill()
		return nil, err
	}
	r.At, r.Outcome, r.Error = FindState(j.script(), r.Logged, got)
	if r.Outcome != OutcomeOK {
		_ = d.stop()
		return nil, nil
	}
	s := j.script()
	for range r.At {
		s.Next()
	}
	for i := range after {
		if err := d.client.run(s.Next()); err != nil {
			d.kill()
			return nil, fmt.Errorf("command %d after the recovery: %w", i+1, err)
		}
	}
	if err := d.stop(); err != nil {
		return nil, fmt.Errorf("stop after the recovery: %w", err)
	}
	return s.Model(), nil
}

// startedAgain starts the recovered and cleanly stopped volume once more.
func startedAgain(j Job, want map[string][]byte) error {
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		return fmt.Errorf("second start: %w", err)
	}
	got, err := d.client.snapshot()
	if err == nil {
		if x := diff(got, want); x != "" {
			err = fmt.Errorf("second start: %s", x)
		}
	}
	return errors.Join(err, d.stop())
}

// startLine is what the daemon logs once per start about its kept store
// (Service.logStart in internal/fsservice/reuse.go), whole, behind the time of Go's log. A
// line of another form is not read: it says nothing then.
var startLine = regexp.MustCompile(`^(?:\d{4}/\d\d/\d\d \d\d:\d\d:\d\d )?fsservice: start: reuse reused=(true|false) refused=("(?:[^"\\]|\\.)*") ` +
	`fallbacks=\d+ redo_unverified=(\d+) last_redo_unverified=\d+ records=\[.*\]$`)

const (
	// maxStartLog is far more than one start and a few commands log.
	maxStartLog = 16 << 20
	// silentStart: the volume is no sample then, and a finding (daemonSilent).
	silentStart = "unmeasured: the daemon's log does not say how it took the kept store"
	// notReused goes into Fallback, which has no harmless reason of these words. The volume
	// had served before its cut, so it had a store to keep.
	notReused = "the start did not reuse the store and did not say why"
	// unseenBlock: the log names the block of a refusal, not what stood in it.
	unseenBlock = "the daemon's log does not say what stood in it"
)

// storeTaken is what one start said about its kept store.
type storeTaken struct {
	reused     bool
	refused    string
	unverified uint64
}

// fallback is why the start did not reuse its store ("" if it did).
func (s storeTaken) fallback() string {
	if s.refused == "" && !s.reused {
		return notReused
	}
	return s.refused
}

// logEnd is where the log of the next start begins: the writer's starts from before the cut
// are in the same file.
func logEnd(dir string) (int64, error) {
	info, err := os.Stat(filepath.Join(dir, "daemon.log"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// startSaid reads what the one start said whose log begins at from; sized is the error of
// logEnd. The daemon must have ended: until then its last lines may be on their way.
func startSaid(dir string, from int64, sized error) (storeTaken, error) {
	if sized != nil {
		return storeTaken{}, sized
	}
	f, err := os.Open(filepath.Join(dir, "daemon.log"))
	if err != nil {
		return storeTaken{}, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.NewSectionReader(f, from, maxStartLog+1))
	if err != nil {
		return storeTaken{}, err
	}
	if len(raw) > maxStartLog {
		return storeTaken{}, fmt.Errorf("more than %d bytes", maxStartLog)
	}
	return parseStart(string(raw))
}

// parseStart finds the one start line. None, two, or one with a number that is none is an
// error.
func parseStart(log string) (s storeTaken, err error) {
	var found [][]string
	for line := range strings.Lines(log) {
		if m := startLine.FindStringSubmatch(strings.TrimSuffix(line, "\n")); m != nil {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		return s, fmt.Errorf("%d start lines", len(found))
	}
	s.reused = found[0][1] == "true"
	if s.refused, err = strconv.Unquote(found[0][2]); err != nil {
		return storeTaken{}, fmt.Errorf("its reason: %w", err)
	}
	if s.unverified, err = strconv.ParseUint(found[0][3], 10, 64); err != nil {
		return storeTaken{}, err
	}
	return s, nil
}

// unmeasured adds a reason why the volume is no sample.
func (r *Result) unmeasured(why string) {
	r.Unmeasured = strings.TrimPrefix(r.Unmeasured+"; "+why, "; ")
}

// took notes how the first start after the cut took the store. A block that it refused is
// named but not looked at: that would open the volume's store beside the daemon. So
// Block says that it is not decided, which excuses nothing.
func (r *Result) took(s storeTaken, err error) {
	if err != nil {
		r.unmeasured(fmt.Sprintf("%s: %v", silentStart, err))
		return
	}
	r.Reused, r.Fallback, r.Unverified = s.reused, s.fallback(), s.unverified
	// Without a workspace examine reads the numbers of the reason and no file.
	if r.Block = examine(Job{}, "", s.refused, false); r.Block != nil {
		r.Block.Error = unseenBlock
	}
}

// tookAgain notes the start after the clean stop, as again does: nothing excuses a rebuild.
func (r *Result) tookAgain(s storeTaken, err error) {
	if err != nil {
		r.unmeasured(fmt.Sprintf("after a clean stop: %s: %v", silentStart, err))
		return
	}
	if why := s.fallback(); why != "" {
		r.Fallback = strings.TrimPrefix(r.Fallback+"; after a clean stop: "+why, "; ")
	}
}

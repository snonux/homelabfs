package powercut

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/oldspace"
)

// The writer's side of a start case: it starts the daemon, sees what it does, and says so in
// W lines, which the recorder keeps with its own time.

const (
	// startBudget lets the journal grow through 12 rounds; a daemon with trim drops nothing of it.
	startBudget = 64 << 20
	// startTries: a point that lasts some milliseconds can be missed. Nothing is cut then, so the
	// daemon is stopped cleanly and the start is made again.
	startTries = 6
	// settled is how long a daemon that got SIGSTOP may take until its last system call is over.
	settled = 50 * time.Millisecond
	// startPace is between two commands: the more there are, the longer each later start, and the
	// more of the volume's history is used (mostFiles). At 20 ms case 2 was full in round 10 on a
	// fast machine; the emulated VMs took 100 ms and more for one command anyway.
	startPace = 100 * time.Millisecond
	// pointWait ends a wait for something that never comes, startReady a start that does not end, and
	// startHold a round that does not come to its point. They are no times at which anything is cut:
	// an emulated VM takes a minute and more for what a real one does in seconds.
	pointWait  = 10 * time.Minute
	startReady = 10 * time.Minute
	startHold  = 14 * time.Minute // below the 15 minutes after which power-cut-vm.sh gives up
	closePoll  = 100 * time.Microsecond
)

// The words of a W line.
const (
	seenFound    = "found"    // what lay in the workspaces before a start, a Look as JSON
	seenStarting = "starting" // the new workspace is there, with its marker
	seenLast     = "last"     // LAST names it
	seenServes   = "serves"
	seenHeld     = "held" // the daemon stands, and how far it is
	seenStopping = "stopping"
	seenCommit   = "committed"
	seenStopped  = "stopped"
	seenQuota    = "quota" // the quota fell, to so many bytes
	seenRemoval  = "removal"
	seenReuse    = "reuse"
	seenWhole    = "untrimmed"
	seenKilled   = "killed"
	seenMissed   = "missed"
	seenRefused  = "refused"     // the start was, and why
	seenStays    = "last-stayed" // the daemon serves and LAST is as before, and its log says why
)

// missedPoint says that the daemon was faster than this process.
type missedPoint struct{ why string }

func (m missedPoint) Error() string { return m.why }

// startRun is one start case in the writer.
type startRun struct {
	w      *writer
	j      Job
	p      StartPlan
	s      *startScript
	n      int // commands so far
	before Look
	id     string // the workspace of the start
	from   int64  // where the daemon's log begins

	d     *served
	ready chan struct{} // closed when the start has ended, with err
	err   error
	quota bool
	told  bool // the daemon has its SIGTERM
}

func (w *writer) startCase(j Job) error {
	r := &startRun{w: w, j: j, p: *j.Start, s: j.Start.script(j.Seed)}
	<-w.armed
	time.Sleep(time.Duration(r.p.PauseMS) * time.Millisecond)
	points := map[string]func() error{pointReplay: r.replay, pointLast: r.afterLast, pointServed: r.afterLast, pointCommit: r.stopping,
		pointStopped: r.stopping, pointRemoval: r.removal, pointFirst: r.firstTrim, pointRedo: r.nextStart, pointNext: r.nextTrim}
	attempt := points[j.Point]
	if attempt == nil {
		return fmt.Errorf("no point %q", j.Point)
	}
	for try := 1; ; try++ {
		var m missedPoint
		err := attempt()
		if !errors.As(err, &m) {
			return err
		}
		r.saw(seenMissed, m.why)
		if err := r.settle(); err != nil {
			return err
		}
		if try == startTries {
			w.say("N %s missed %d times: %s", j.Name, try, m.why)
			return nil
		}
	}
}

func (r *startRun) saw(what, of string) { r.w.say("W %s %s %s", r.j.Name, what, oneLine(of)) }

func oneLine(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), "\n", "; ") }

// stand says that the round may be cut, and waits for that.
func (r *startRun) stand() error {
	r.w.say("P %s %s", r.j.Name, r.j.Point)
	select {}
}

// launch starts the daemon and returns while it starts.
func (r *startRun) launch(trim bool) (err error) {
	if r.before, err = lookAt(r.j.Dir); err != nil {
		return err
	}
	found, err := json.Marshal(r.before)
	if err != nil {
		return err
	}
	r.saw(seenFound, string(found))
	if r.from, err = logEnd(r.j.Dir); err != nil {
		return err
	}
	began, ready := make(chan *served, 1), make(chan struct{})
	r.id, r.err, r.ready, r.told = "", nil, ready, false
	go func() {
		_, r.err = r.w.serveWith(r.j, trim, startReady, func(d *served) { began <- d })
		close(ready)
	}()
	select {
	case r.d = <-began:
		return nil
	case <-ready:
		return r.err
	}
}

func (r *startRun) isReady() bool {
	select {
	case <-r.ready:
		return true
	default:
		return false
	}
}

func (r *startRun) serving() error {
	<-r.ready
	if r.err == nil {
		r.saw(seenServes, r.id)
	}
	return r.err
}

// until waits for what the daemon does. A start that ends in an error ends the wait.
func (r *startRun) until(what string, poll time.Duration, is func() (bool, error)) error {
	for end := time.Now().Add(pointWait); ; time.Sleep(poll) {
		if ok, err := is(); ok || err != nil {
			return err
		}
		if r.isReady() && r.err != nil {
			return r.err
		}
		if time.Now().After(end) {
			return missedPoint{fmt.Sprintf("%s did not come in %v", what, pointWait)}
		}
	}
}

// started waits for the workspace of this start.
func (r *startRun) started() error {
	err := r.until("a new workspace", closePoll, func() (bool, error) {
		r.id = fresh(r.j.Dir, r.before)
		return r.id != "" && (has(r.j.Dir, r.id, oldspace.Starting) || has(r.j.Dir, r.id, oldspace.Marker)), nil
	})
	if err == nil {
		r.saw(seenStarting, r.id)
	}
	return err
}

func (r *startRun) named() bool {
	last, err := lastOf(r.j.Dir)
	return err == nil && last == r.id
}

// hold stops the daemon. What passed says must not have happened yet, seen once it stands.
func (r *startRun) hold(far string, passed func() string) error {
	if err := r.d.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		return missedPoint{"the daemon had ended: " + err.Error()}
	}
	time.Sleep(settled)
	if why := passed(); why != "" {
		return missedPoint{why}
	}
	r.saw(seenHeld, far)
	return nil
}

func (r *startRun) goOn() { _ = r.d.cmd.Process.Signal(syscall.SIGCONT) }

// settle brings the volume to a clean stop after a point was missed.
func (r *startRun) settle() error {
	r.goOn()
	<-r.ready
	if r.quota {
		if err := quotaOf(r.j.Dir, -1); err != nil {
			return err
		}
		r.quota = false
	}
	if r.err != nil {
		return r.err
	}
	if r.told {
		// No second SIGTERM: the daemon can be reaped by now, which is "process already
		// finished", or so near its end that it takes signals no more and dies of it.
		return r.d.end()
	}
	select {
	case <-r.d.exited:
		r.d.client.close()
		return r.d.err
	default:
		return r.d.stop()
	}
}

// op runs the next command. False: nobody listens any more.
func (r *startRun) op() (bool, error) {
	if !r.w.admit(r.j.Name, r.n+1) {
		return false, nil
	}
	if err := r.d.client.run(r.s.Next(r.p.Mode)); err != nil {
		return false, fmt.Errorf(commandFailed+"%d: %w", r.n+1, err)
	}
	r.n++
	r.w.say("A %s %d", r.j.Name, r.n)
	return true, nil
}

func (r *startRun) ops(n int) error {
	for range n {
		if ok, err := r.op(); !ok {
			return errors.Join(err, errors.New("the round ended"))
		}
	}
	return nil
}

// writeOn writes until the cut, for which it stands AfterMS behind from.
func (r *startRun) writeOn(from time.Time) error {
	for stood := false; r.n < maxOps; time.Sleep(startPace) {
		if !stood && time.Since(from) >= time.Duration(r.p.AfterMS)*time.Millisecond {
			stood = true
			r.w.say("P %s %s", r.j.Name, r.j.Point)
		}
		if ok, err := r.op(); !ok {
			return err
		}
	}
	return fmt.Errorf(neverCut+" %d commands", maxOps)
}

// replay holds the start when it has made a part of the objects that the workspace before has.
func (r *startRun) replay() error {
	if err := r.launch(false); err != nil {
		return err
	}
	if err := r.started(); err != nil {
		return err
	}
	all, _ := objects(r.j.Dir, r.before.Last)
	made := 0
	passed := func() string {
		if r.named() || !has(r.j.Dir, r.id, oldspace.Starting) {
			return "LAST named the workspace already"
		}
		return ""
	}
	if err := r.until("the replay", closePoll, func() (bool, error) {
		if why := passed(); why != "" {
			return false, missedPoint{why}
		}
		made, _ = objects(r.j.Dir, r.id)
		return made*100 >= all*r.p.Part, nil
	}); err != nil {
		return err
	}
	if err := r.hold(fmt.Sprintf("%d of %d objects", made, all), passed); err != nil {
		return err
	}
	return r.stand()
}

func (r *startRun) afterLast() error {
	if err := r.launch(false); err != nil {
		return err
	}
	if err := r.started(); err != nil {
		return err
	}
	if err := r.until("LAST", closePoll, func() (bool, error) { return r.named(), nil }); err != nil {
		return err
	}
	from := time.Now()
	r.saw(seenLast, r.id)
	if r.j.Point == pointLast {
		if err := r.hold("LAST names it", func() string { return "" }); err != nil {
			return err
		}
		return r.stand()
	}
	if err := r.serving(); err != nil {
		return err
	}
	return r.writeOn(from)
}

// stopping writes, stops the daemon cleanly and stands in that stop or behind it.
func (r *startRun) stopping() error {
	if err := errors.Join(r.launch(false), r.started()); err != nil {
		return err
	}
	if err := r.serving(); err != nil {
		return err
	}
	if err := r.ops(6); err != nil {
		return err
	}
	if r.j.Point == pointStopped { // its index is synced with these last ones too
		if err := keepOlder(r.j.Dir, r.d); err != nil {
			return err
		}
	}
	if err := r.ops(tailOps); err != nil {
		return err
	}
	head := indexHead(r.j.Dir, r.id)
	r.d.client.close()
	r.saw(seenStopping, r.id)
	r.told = true
	if err := r.d.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	return r.inStop(head)
}

// inStop stands behind STOPPED, or behind a commit that head, the index from before the stop,
// does not have.
func (r *startRun) inStop(head []byte) error {
	done := func() string {
		if has(r.j.Dir, r.id, oldspace.Stopped) {
			return "STOPPED was there already"
		}
		return ""
	}
	if r.j.Point == pointStopped {
		if err := r.until("STOPPED", closePoll, func() (bool, error) { return done() != "", nil }); err != nil {
			return err
		}
		r.saw(seenStopped, r.id)
		time.Sleep(time.Duration(r.p.AfterMS) * time.Millisecond)
		return r.stand()
	}
	// Some milliseconds lie between this commit and STOPPED, so no sleep.
	if err := r.until("the commit of the stop", 0, func() (bool, error) {
		if why := done(); why != "" {
			return false, missedPoint{why}
		}
		return indexCommitted(r.j.Dir, r.id, head), nil
	}); err != nil {
		return err
	}
	if err := r.hold("a commit of the stop is written, STOPPED is not there", done); err != nil {
		return err
	}
	r.saw(seenCommit, r.id)
	return r.stand()
}

// removal holds the daemon when a part of the old workspace is gone.
func (r *startRun) removal() error {
	if err := errors.Join(r.launch(false), r.started()); err != nil {
		return err
	}
	old := r.before.Last
	_, all := objects(r.j.Dir, old)
	if err := r.lowQuota(old); err != nil {
		if r.isReady() && r.err != nil {
			r.saw(seenRefused, r.err.Error())
			return r.stand()
		}
		return err
	}
	left := all
	gone := func() string {
		if !has(r.j.Dir, old) {
			return "the workspace was gone already"
		}
		return ""
	}
	err := r.until("the removal", closePoll, func() (bool, error) {
		if why := r.lastStayed(old); why != "" {
			r.saw(seenStays, why)
			return false, r.stand()
		}
		if why := gone(); why != "" {
			return false, missedPoint{why}
		}
		_, left = objects(r.j.Dir, old)
		return has(r.j.Dir, old) && (has(r.j.Dir, old, oldspace.Removing) || !has(r.j.Dir, old, "progress")) && (all-left)*100 >= all*r.p.Part, nil
	})
	if r.p.Quota != "" && r.isReady() && r.err != nil {
		r.saw(seenRefused, r.err.Error())
		return r.stand()
	}
	if err != nil {
		return err
	}
	if err := r.hold(fmt.Sprintf("%d of %d groups of objects are gone", all-left, all), gone); err != nil {
		return err
	}
	r.saw(seenRemoval, old)
	return r.stand()
}

// lastStayed is what the log says of a start that serves although LAST could not name its
// workspace: such a daemon removes nothing.
func (r *startRun) lastStayed(old string) string {
	if r.p.Quota == "" || !r.isReady() || r.err != nil {
		return ""
	}
	if last, err := lastOf(r.j.Dir); err != nil || last != old {
		return ""
	}
	for _, line := range r.log() {
		if strings.Contains(line, "LAST cannot name the present one") || strings.Contains(line, "goes on without its marker") {
			return line
		}
	}
	return ""
}

func (r *startRun) log() []string { return logOf(r.j.Dir, r.from) }

// lowQuota lowers the quota of the volume's dataset where the plan wants it, while the daemon
// stands.
func (r *startRun) lowQuota(old string) error {
	if r.p.Quota == "" {
		return nil
	}
	all, _ := objects(r.j.Dir, old)
	what := "the end of the replay"
	if r.p.Quota == quotaRemoval {
		what = "LAST"
	}
	if err := r.until(what, closePoll, func() (bool, error) {
		n, _ := objects(r.j.Dir, r.id)
		return r.named() || r.p.Quota == quotaReplay && n*100 >= all*90, nil
	}); err != nil {
		return err
	}
	if err := r.hold(what, func() string {
		if r.p.Quota == quotaReplay && r.named() {
			return "LAST named the workspace before the quota fell"
		}
		return ""
	}); err != nil {
		return err
	}
	r.quota = true
	if err := quotaOf(r.j.Dir, r.p.Slack); err != nil {
		return err
	}
	r.saw(seenQuota, strconv.FormatInt(r.p.Slack, 10)+" bytes above what is used")
	r.goOn()
	return nil
}

// quotaOf lowers the quota of the dataset of dir to what it uses and slack bytes, or takes it
// away (slack < 0). A test has no ZFS.
var quotaOf = func(dir string, slack int64) error {
	zfs := func(args ...string) (string, error) {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, oneLine(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	set, err := zfs("zfs", "list", "-H", "-o", "name", dir)
	if err != nil {
		return err
	}
	if slack < 0 {
		_, err = zfs("zfs", "set", "quota=none", set)
		return err
	}
	pool, _, _ := strings.Cut(set, "/")
	if _, err = zfs("zpool", "sync", pool); err != nil { // else what is used is that of some seconds ago
		return err
	}
	used, err := zfs("zfs", "get", "-Hp", "-o", "value", "used", set)
	if err != nil {
		return err
	}
	n, err := strconv.ParseInt(used, 10, 64)
	if err != nil {
		return err
	}
	_, err = zfs("zfs", "set", fmt.Sprintf("quota=%d", n+slack), set)
	return err
}

// firstTrim is the first start with trim of a volume that ran without it.
func (r *startRun) firstTrim() error {
	if now, err := lookAt(r.j.Dir); err != nil {
		return err
	} else if now.First == 1 && now.Reuse == "" {
		r.saw(seenWhole, "the journal has its beginning, and there is no REUSE")
	}
	if err := setTrim(r.j.Dir, true); err != nil {
		return err
	}
	return r.reuse(0)
}

// reuse starts the daemon with trim, waits for a REUSE that is not the file old, and stands
// behind it.
func (r *startRun) reuse(old uint64) error {
	if err := r.launch(true); err != nil {
		return err
	}
	pointer := filepath.Join(workspacesOf(r.j.Dir), keptstore.Pointer)
	if err := r.until("REUSE", closePoll, func() (bool, error) { n := inode(pointer); return n != 0 && n != old, nil }); err != nil {
		return err
	}
	from := time.Now()
	raw, err := os.ReadFile(pointer)
	if err != nil {
		return err
	}
	r.saw(seenReuse, string(raw))
	if r.p.AfterMS == 0 {
		if err := r.hold("REUSE is written", func() string { return "" }); err != nil {
			return err
		}
		return r.stand()
	}
	if err := r.serving(); err != nil {
		return err
	}
	return r.writeOn(from)
}

// trimmed serves with trim and takes a few commands.
func (r *startRun) trimmed() error {
	if err := errors.Join(setTrim(r.j.Dir, true), r.launch(true)); err != nil {
		return err
	}
	if err := r.serving(); err != nil {
		return err
	}
	return r.ops(6)
}

// nextStart kills a daemon with trim, so that the next one has something to redo in the
// store that it takes, and holds that one in its start.
func (r *startRun) nextStart() error {
	if err := r.trimmed(); err != nil {
		return err
	}
	kept, err := lookAt(r.j.Dir)
	if err != nil {
		return err
	}
	r.w.killServed(r.d)
	r.saw(seenKilled, kept.Reuse)
	head := indexHead(r.j.Dir, kept.Reuse)
	if err := r.launch(true); err != nil {
		return err
	}
	ready := func() string {
		if r.isReady() {
			return "the start was over"
		}
		return ""
	}
	if err := r.until("a commit of the start", 0, func() (bool, error) {
		if why := ready(); why != "" && r.err == nil {
			return false, missedPoint{why}
		}
		return indexCommitted(r.j.Dir, kept.Reuse, head), nil
	}); err != nil {
		return err
	}
	if err := r.hold("the start wrote into the kept index, and is not ready", ready); err != nil {
		return err
	}
	return r.stand()
}

func (r *startRun) nextTrim() error {
	if err := r.trimmed(); err != nil {
		return err
	}
	if err := r.d.stop(); err != nil {
		return err
	}
	return r.reuse(inode(filepath.Join(workspacesOf(r.j.Dir), keptstore.Pointer)))
}

// setTrim writes the key into the configuration of the daemon in dir.
func setTrim(dir string, on bool) error {
	raw, err := os.ReadFile(daemonConfig(dir))
	if err != nil {
		return err
	}
	var c map[string]any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&c); err != nil {
		return err
	}
	delete(c, "trim")
	if on {
		c["trim"] = true
	}
	return writeOver(daemonConfig(dir), c)
}

// initStart makes the volume of a case before its first round: its files, a workspace
// without a marker, which is evidence that no start may ever remove, and a journal that
// lacks the last commands.
func initStart(ctx context.Context, round int, j Job) error {
	if round > 1 && j.Start.Case != startTrim {
		_, err := os.Stat(j.Dir)
		return err
	}
	keys := map[string]any{}
	if j.Start.removes() {
		keys["remove_old_workspaces"] = true
	}
	if err := initDaemonWith(ctx, j.Dir, beside(j.Dir, "control"), startBudget, keys); err != nil {
		return err
	}
	if err := os.Symlink(beside(j.Dir, "log"), filepath.Join(j.Dir, "daemon.log")); err != nil {
		return err
	}
	p := *j.Start
	files, tail := p.Past[:len(p.Past)-1], p.Past[len(p.Past)-1]
	p.Past = nil
	s := p.script(j.Seed)
	if err := runDaemon(j.Dir, func(d *served) error {
		for _, x := range files {
			if err := s.write(d, x); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	last, err := lastOf(j.Dir)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(workspacesOf(j.Dir), last, oldspace.Stopped)); err != nil {
		return err
	}
	return runDaemon(j.Dir, func(d *served) error { return s.tail(j, d, tail) })
}

// beside is where the daemon's log and its control_dir lie: outside the dataset whose quota a round
// lowers, as the lab guests have a dataset for the control_dir too. On that one the log ended where the
// daemon met the quota, and why it was refused was lost (run r3); and the daemon found no room for its
// admin socket, so the start was refused before the removal, which the round had to cut, began (r5).
func beside(dir, what string) string { return filepath.Dir(dir) + "." + what }

// runDaemon runs a daemon without trim for use, and stops it cleanly.
func runDaemon(dir string, use func(*served) error) error {
	d, err := serveDaemonWith(dir, false, startReady, nil)
	if err != nil {
		return err
	}
	return errors.Join(use(d), d.stop())
}

func (s *startScript) write(d *served, x Stretch) error {
	for i := range x.N {
		if err := d.client.run(s.Next(x.Mode)); err != nil {
			return fmt.Errorf(commandFailed+"%d: %w", i+1, err)
		}
	}
	return nil
}

// tail keeps a copy of the journal, if the case puts one back, and then runs commands that
// the copy does not have.
func (s *startScript) tail(j Job, d *served, x Stretch) error {
	if j.Start.exchanged() {
		if err := keepOlder(j.Dir, d); err != nil {
			return err
		}
	}
	return s.write(d, x)
}

// olderJournal is the copy that is put in place of the journal.
func olderJournal(dir string) string { return filepath.Join(dir, "older") }

// olderSince has the number of the start that ran while the copy was made. That workspace and
// every later one knows more than the copy, an earlier one does not.
func olderSince(dir string) string { return olderJournal(dir) + ".since" }

// writeOver replaces a file by v, durably. A leftover of a cut is no hindrance.
func writeOver(path string, v any) error {
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := WriteJSON(tmp, v); err != nil {
		return err
	}
	return errors.Join(os.Rename(tmp, path), syncDir(filepath.Dir(path)))
}

// keepOlder copies the journal while the daemon stands, durably. The copy before it stays under
// another name.
func keepOlder(dir string, d *served) error {
	if err := setAside(olderJournal(dir)); err != nil {
		return err
	}
	if err := d.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		return err
	}
	time.Sleep(settled)
	id, err := lastOf(dir)
	if err != nil {
		return err
	}
	since, err := numberOf(filepath.Join(workspacesOf(dir), id, oldspace.Marker))
	if err != nil {
		return err
	}
	if err := writeOver(olderSince(dir), since); err != nil {
		return err
	}
	err = os.CopyFS(olderJournal(dir), os.DirFS(filepath.Join(daemonVolume(dir), "source")))
	err = errors.Join(err, d.cmd.Process.Signal(syscall.SIGCONT))
	if err != nil {
		return err
	}
	return errors.Join(private(olderJournal(dir)), syncTree(olderJournal(dir)), syncDir(dir))
}

// setAside renames path, if it is there, to the first name behind it that is free.
func setAside(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for i := 1; ; i++ {
		to := fmt.Sprintf("%s-%02d", path, i)
		if _, err := os.Lstat(to); errors.Is(err, os.ErrNotExist) {
			return os.Rename(path, to)
		}
	}
}

func syncTree(dir string) error {
	return filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return syncDir(p) // it opens and syncs, a file too
	})
}

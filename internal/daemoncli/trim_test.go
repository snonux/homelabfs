package daemoncli

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/keptstore"
	"golang.org/x/sys/unix"
)

// Task rc5: the trim key through the daemon's own open (trim.go).

// trimVolume is an initialized volume of the local profile.
func trimVolume(t *testing.T) Config {
	t.Helper()
	c, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	return c
}

// openTrimVolume waits a moment for the volume's lock. The parallel tests start
// children, and one that was forked while this volume was open holds a copy of the
// closed lock until its exec is done.
func openTrimVolume(t *testing.T, c Config) *localService {
	t.Helper()
	return openVolumeWith(t, c, serviceConfig)
}

func openVolumeWith(t *testing.T, c Config, config func(volumeIdentity) (fsservice.Config, error)) *localService {
	t.Helper()
	l, err := openLocalWith(t.Context(), c, config)
	for end := time.Now().Add(5 * time.Second); errors.Is(err, unix.EWOULDBLOCK) && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
		l, err = openLocalWith(t.Context(), c, config)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.close() })
	return l
}

func closeTrimVolume(t *testing.T, l *localService) {
	t.Helper()
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
}

// numbered opens or makes the file that holds the number of its last write.
func numbered(t *testing.T, l *localService, create bool) fsapi.OpenHandle {
	t.Helper()
	root := l.service.FrontendInfo().Root
	if create {
		return send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "kept", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}).Handle
	}
	o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "kept"}).Attr.Object
	return send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
}

func writeNumber(t *testing.T, l *localService, h fsapi.OpenHandle, i uint64) {
	t.Helper()
	send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: binary.BigEndian.AppendUint64(nil, i)})
}

func readNumber(t *testing.T, l *localService, h fsapi.OpenHandle) uint64 {
	t.Helper()
	return binary.BigEndian.Uint64(send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 8}).Data)
}

// ranWithoutTrim is a volume whose history is almost full: 1,700 writes are
// 3,400 of the 3,584 frames at which growing commands stop.
func ranWithoutTrim(t *testing.T) (Config, uint64) {
	t.Helper()
	return ranOnce.copy(t, func() (Config, uint64) { return runWithoutTrim(t, serviceConfig, 1700) })
}

var ranOnce savedVolume

func runWithoutTrim(t *testing.T, config func(volumeIdentity) (fsservice.Config, error), writes uint64) (Config, uint64) {
	t.Helper()
	c := trimVolume(t)
	l := openVolumeWith(t, c, config)
	h := numbered(t, l, true)
	for i := uint64(1); i <= writes; i++ {
		writeNumber(t, l, h, i)
	}
	closeTrimVolume(t, l)
	return c, writes
}

// writeUntilTrim writes on from last until a trim dropped segments.
func writeUntilTrim(t *testing.T, l *localService, h fsapi.OpenHandle, last uint64) uint64 {
	t.Helper()
	for end := last + 3000; l.service.Trim().Trims == 0; {
		if last++; last > end {
			t.Fatalf("no trim: %+v", l.service.Trim())
		}
		writeNumber(t, l, h, last)
	}
	return last
}

func pointerOf(t *testing.T, c Config) string {
	t.Helper()
	name, err := keptstore.Read(workspacesDir(c))
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func firstSegment(t *testing.T, c Config) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "*.hfj"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	return files[0]
}

// TestTrimOffIsToday: without the key a start makes a new workspace, replays
// into it, leaves no pointer, and reuses, paces and trims nothing.
func TestTrimOffIsToday(t *testing.T) {
	t.Parallel()
	c, last := ranWithoutTrim(t)
	first := firstSegment(t, c)
	for starts := 2; starts < 4; starts++ {
		l := openTrimVolume(t, c)
		if l.start != (keptStart{}) || l.service.Trim().Enabled || l.service.Reuse().Enabled {
			t.Fatalf("start %+v, trim %+v, reuse %+v", l.start, l.service.Trim(), l.service.Reuse())
		}
		h := numbered(t, l, false)
		if got := readNumber(t, l, h); got != last {
			t.Fatalf("read %d, want %d", got, last)
		}
		last++
		writeNumber(t, l, h, last)
		closeTrimVolume(t, l)
		entries, err := os.ReadDir(workspacesDir(c))
		if err != nil || len(entries) != starts || pointerOf(t, c) != "" {
			t.Fatalf("after start %d: %v, %v", starts, entries, err)
		}
	}
	if firstSegment(t, c) != first {
		t.Fatal("the first segment is gone")
	}
}

// TestTrimOnAndOff: over a long history without Trim, on, off and on again. Off
// after a trim goes on from the kept workspace and drops nothing.
func TestTrimOnAndOff(t *testing.T) {
	t.Parallel()
	c, last := ranWithoutTrim(t)
	genesis := firstSegment(t, c)
	c.Trim = true
	l := openTrimVolume(t, c)
	last = writeUntilTrim(t, l, numbered(t, l, false), last)
	closeTrimVolume(t, l)
	kept := pointerOf(t, c)
	if kept == "" || firstSegment(t, c) == genesis {
		t.Fatalf("pointer %q, first segment %s", kept, firstSegment(t, c))
	}
	for _, on := range []bool{false, false, true} {
		c.Trim = on
		first := firstSegment(t, c)
		l := openTrimVolume(t, c)
		if l.start != (keptStart{reuse: true, trim: on, kept: kept}) || !l.service.Reuse().Reused || l.service.Trim().Enabled != on {
			t.Fatalf("trim=%v: start %+v, reuse %+v, trim %+v", on, l.start, l.service.Reuse(), l.service.Trim())
		}
		h := numbered(t, l, false)
		if got := readNumber(t, l, h); got != last {
			t.Fatalf("trim=%v: read %d, want %d", on, got, last)
		}
		for range 200 {
			last++
			writeNumber(t, l, h, last)
		}
		closeTrimVolume(t, l)
		if !on && firstSegment(t, c) != first {
			t.Fatal("trim is off, and a segment was dropped")
		}
	}
}

// TestTrimOffBeforeFirstTrim: a key that was on for a while, and dropped
// nothing, leaves no trace: the next start without it is today's. The key can
// come back, and builds a new workspace.
func TestTrimOffBeforeFirstTrim(t *testing.T) {
	c := trimVolume(t)
	c.Trim = true
	l := openTrimVolume(t, c)
	h := numbered(t, l, true)
	writeNumber(t, l, h, 1)
	closeTrimVolume(t, l)
	kept := pointerOf(t, c)
	if kept == "" {
		t.Fatal("no pointer")
	}
	c.Trim = false
	l = openTrimVolume(t, c)
	if l.start != (keptStart{forget: true}) || l.service.Reuse().Enabled || pointerOf(t, c) != "" {
		t.Fatalf("start %+v, pointer %q", l.start, pointerOf(t, c))
	}
	writeNumber(t, l, numbered(t, l, false), 2)
	closeTrimVolume(t, l)
	if _, err := os.Stat(filepath.Join(workspacesDir(c), kept)); err != nil {
		t.Fatalf("the workspace has to stay: %v", err)
	}
	c.Trim = true
	l = openTrimVolume(t, c)
	if got := readNumber(t, l, numbered(t, l, false)); got != 2 || pointerOf(t, c) == kept {
		t.Fatalf("read %d, pointer %q", got, pointerOf(t, c))
	}
}

const (
	trimChildEnv  = "HFS_RC5_CHILD"
	trimChildExit = 79
)

type trimChild struct {
	Config Config
	At     failpoint.Name
	Nth    uint64
	Last   uint64
	Small  bool // with smallHistory
}

func (c trimChild) limits() func(volumeIdentity) (fsservice.Config, error) {
	if c.Small {
		return smallHistory
	}
	return serviceConfig
}

// copyVolume is the volume of c in a directory of its own.
func copyVolume(t *testing.T, c Config) Config {
	t.Helper()
	base := filepath.Join(shortBase(t), "c")
	if out, err := exec.Command("cp", "-a", filepath.Dir(c.VolumeDir), base).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c.ControlDir, c.VolumeDir, c.Mountpoint = filepath.Join(base, "control"), filepath.Join(base, "volume"), filepath.Join(base, "mount")
	return c
}

// killTrimming runs the volume with the key on in a child that dies at a point,
// and returns the last write that the child had acknowledged.
func killTrimming(t *testing.T, spec trimChild) uint64 {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestTrimChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), trimChildEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != trimChildExit {
		t.Fatalf("the child did not die at hit %d of %s: %v\n%s", spec.Nth, spec.At, err, out)
	}
	last := spec.Last
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan(); {
		_, _ = fmt.Sscanf(lines.Text(), "acknowledged %d", &last)
	}
	return last
}

// TestTrimKilledAtEachStep: the first trim of a volume that ran for long
// without the key is killed at each of its steps, from the pointer on. Both ways
// to start again, with the key and without, serve every acknowledged write. The
// steps do not depend on the history's size, so it is small unless HFS_RC5_LONG=1.
func TestTrimKilledAtEachStep(t *testing.T) {
	t.Parallel()
	small := trimChild{Small: !rc5Long()}
	writes := uint64(1700)
	if small.Small {
		writes /= 4
	}
	c, last := runWithoutTrim(t, small.limits(), writes)
	c.Trim = true
	for _, at := range []failpoint.Name{failpoint.NFSDevReusePointer, failpoint.StorageCut, failpoint.StorageCommitFlushed, failpoint.StorageCommitFloorChosen,
		failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread,
		failpoint.StorageTrimBeforeUnlink, failpoint.StorageTrimUnlinked, failpoint.StorageTrimDirSynced} {
		hits := []uint64{1, 2, 4, 5} // the first trim comes with the third checkpoint, in the small history with the fourth
		if at == failpoint.NFSDevReusePointer {
			hits = hits[:1]
		}
		for _, nth := range hits {
			t.Run(fmt.Sprintf("%s/%d", at, nth), func(t *testing.T) {
				t.Parallel()
				killed := copyVolume(t, c)
				done := killTrimming(t, trimChild{Config: killed, At: at, Nth: nth, Last: last, Small: small.Small})
				off := copyVolume(t, killed)
				off.Trim = false
				for _, next := range []Config{killed, off} {
					requireServesAfterKill(t, next, small.limits(), done)
				}
			})
		}
	}
}

// TestTrimKilledHalfFrame: the daemon's volume is killed with the key on after it
// trimmed, and half a frame is behind its last one. No start takes it; the command
// repairs it, and then it starts with the key and without.
func TestTrimKilledHalfFrame(t *testing.T) {
	c, last := ranWithoutTrim(t)
	c.Trim = true
	done := killTrimming(t, trimChild{Config: c, At: failpoint.StorageTrimDirSynced, Nth: 2, Last: last})
	halfFrame(t, c, 1<<20)
	requireTrimmed(t, c)
	off := c
	off.Trim = false
	for _, next := range []Config{c, off} {
		if l, err := openLocal(t.Context(), next); err == nil {
			t.Fatal(errors.Join(errors.New("started over half a frame"), l.close()))
		} else if !strings.Contains(err.Error(), fsservice.TailRunbook) {
			t.Fatalf("trim=%v: %v", next.Trim, err)
		}
	}
	store := storeBytes(t, c)
	config := writtenConfig(t, filepath.Join(filepath.Dir(c.VolumeDir), "config.json"), c)
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	said, err := repairTailCLI(t, config, planDigest(t, plan))
	if err != nil || !strings.HasPrefix(said, "done: ") {
		t.Fatalf("%s, %v", said, err)
	}
	requireSameStore(t, c, store)
	off = copyVolume(t, c)
	off.Trim = false
	requireAfterKill(t, c, done)
	requireAfterKill(t, off, done)
}

func requireAfterKill(t *testing.T, c Config, done uint64) {
	t.Helper()
	requireServesAfterKill(t, c, serviceConfig, done)
}

func requireServesAfterKill(t *testing.T, c Config, config func(volumeIdentity) (fsservice.Config, error), done uint64) {
	t.Helper()
	l := openVolumeWith(t, c, config)
	h := numbered(t, l, false)
	got := readNumber(t, l, h)
	if got != done && got != done+1 { // one more may be journaled and not answered
		t.Fatalf("trim=%v: read %d, and %d was acknowledged", c.Trim, got, done)
	}
	if c.Trim {
		got = writeUntilTrim(t, l, h, got)
	} else if l.service.Trim().Enabled || l.start.reuse == l.start.forget && l.start != (keptStart{}) {
		t.Fatalf("start %+v without the key", l.start)
	}
	closeTrimVolume(t, l)
	l = openVolumeWith(t, c, config)
	if again := readNumber(t, l, numbered(t, l, false)); again != got {
		t.Fatalf("trim=%v: read %d after a clean stop, want %d", c.Trim, again, got)
	}
}

// TestTrimChild is the child of killTrimming and does nothing in a normal run.
// Death inside a write to the journal could tear the frame, which is another
// task's case (9c5), so it dies between two writes, or while one waits for the
// very commit that is held.
func TestTrimChild(t *testing.T) {
	raw := os.Getenv(trimChildEnv)
	if raw == "" {
		t.Skip("child: run only by TestTrimKilledAtEachStep")
	}
	var spec trimChild
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	at, err := ctl.Enable(spec.At, failpoint.Rule{Action: failpoint.Block, Nth: spec.Nth})
	if err != nil {
		t.Fatal(err)
	}
	trimFailpoints = reg
	go func() {
		<-at.Triggered()
		time.Sleep(300 * time.Millisecond)
		os.Exit(trimChildExit)
	}()
	l := openVolumeWith(t, spec.Config, spec.limits())
	h := numbered(t, l, false)
	for i := spec.Last + 1; i < spec.Last+5000; i++ {
		select {
		case <-at.Triggered():
			os.Exit(trimChildExit)
		default:
		}
		writeNumber(t, l, h, i)
		_, _ = fmt.Printf("acknowledged %d\n", i)
	}
}

// TestTrimRefusesReplication: trim and replication exclude each other at the
// configuration's check, also for the data of an earlier replication, and once
// more where the start would trim.
func TestTrimRefusesReplication(t *testing.T) {
	c := trimVolume(t)
	config := filepath.Join(filepath.Dir(c.VolumeDir), "config.json")
	refused := func(name string, c Config, want string, load func() error) {
		t.Helper()
		writeAllOrigin(t, config, c)
		if err := load(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	check := func() error { _, err := loadConfig(t.Context(), config); return err }

	both := c
	both.Trim, both.AllOrigin, both.AllOriginAuthority = true, true, filepath.Join(c.ControlDir, "authority")
	for _, onDisk := range []int{0, 1, 3} {
		refused("both keys", both, "trim and all_origin exclude each other", func() error { _, err := loadConfigMode(t.Context(), config, onDisk); return err })
	}
	for _, name := range []string{"normal-journal", "incarnations"} {
		dir := filepath.Join(c.ControlDir, name)
		if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil { // an empty one is none (N8)
			t.Fatal(err)
		}
		on := c
		on.Trim = true
		refused(name, on, dir+" holds the data of a replication", check)
		if _, err := loadConfigMode(t.Context(), config, 1); err != nil {
			t.Errorf("status is refused too: %v", err)
		}
		if _, err := openLocal(t.Context(), on); err == nil || !strings.Contains(err.Error(), dir+" holds the data") {
			t.Errorf("the start with %s: %v", name, err)
		}
		writeAllOrigin(t, config, c)
		if err := check(); err != nil {
			t.Errorf("without the key %s is refused: %v", name, err)
		}
		if err := errors.Join(os.Remove(filepath.Join(dir, "data")), os.Remove(dir)); err != nil {
			t.Fatal(err)
		}
	}
	on := c
	on.Trim = true
	closeTrimVolume(t, openTrimVolume(t, on))
	both.Trim = false
	refused("a volume that ran with trim", both, "this volume ran with trim", check)
	writeAllOrigin(t, config, on)
	if _, err := OpenControlled(t.Context(), config, controlledTestLimits()); !errors.Is(err, errTrimControlled) {
		t.Errorf("controlled: %v", err)
	}
}

func controlledTestLimits() fsservice.Limits {
	return fsservice.Limits{LogicalBytes: 4 << 20, Queue: 1, IOBytes: 1, Handles: 1, Lookups: 1, Reservations: 1, Locks: 1}
}

// TestNFSServeShowsTrim: nfs-serve reads the same key, alone and under CSI, and
// its ready line and log say so only when it is on.
func TestNFSServeShowsTrim(t *testing.T) {
	withTestLoopback(t)
	shown := func(config string, on bool) {
		t.Helper()
		ready, log := serveOnce(t, config)
		if value, named := ready["trim"]; named != on || on && value != true {
			t.Errorf("set to %v, the ready line is %v", on, ready)
		}
		if strings.Contains(log, `"trim"`) != on {
			t.Errorf("set to %v, the log is %s", on, log)
		}
	}
	for _, on := range []bool{false, true} {
		c, config := nfsFixture(t, func(c *Config) { loopbackNFS(t, "127.0.0.1")(c); c.Trim = on })
		shown(config, on)
		if (pointerOf(t, c) != "") != on {
			t.Errorf("set to %v, the pointer is %q", on, pointerOf(t, c))
		}
	}
	r := newCSIRig(t)
	r.init()
	for _, on := range []bool{false, true} {
		r.c.Trim = on
		writeAllOrigin(t, r.config, r.c)
		shown(r.config, on)
	}
}
